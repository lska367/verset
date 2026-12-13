package sqlite

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"

	"github.com/lska367/verset/internal/config"
	"github.com/lska367/verset/internal/domain"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Options configures opening the SQLite WAL Store directly without a full config.Config.
type Options struct {
	DBPath        string
	BackupsDir    string
	BusyTimeoutMS int
}

// Store implements domain.Store backed by SQLite in WAL mode with isolated
// single-writer and concurrent query_only reader pools.
type Store struct {
	writer        *sql.DB
	reader        *sql.DB
	tx            *sql.Tx
	savepointSeq  int
	dbPath        string
	backupsDir    string
	busyTimeoutMS int
}

var (
	_ domain.Store         = (*Store)(nil)
	_ domain.ExtendedStore = (*Store)(nil)
)

// Open initializes directories via cfg.EnsureDataDirs, opens the SQLite WAL pools,
// and prepares the store for migrations and domain queries.
func Open(ctx context.Context, cfg *config.Config) (*Store, error) {
	if cfg == nil {
		return nil, fmt.Errorf("%w: nil config", domain.ErrInvalidInput)
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrInvalidInput, err)
	}
	if err := cfg.EnsureDataDirs(); err != nil {
		return nil, fmt.Errorf("sqlite: ensure data dirs: %w", err)
	}
	return OpenWithOptions(ctx, Options{
		DBPath:        cfg.DBPath(),
		BackupsDir:    cfg.BackupsDir(),
		BusyTimeoutMS: cfg.SQLiteBusyTimeoutMS,
	})
}

// OpenWithOptions opens a file-backed SQLite store with WAL mode, foreign keys,
// busy_timeout, normal sync, memory temp_store, and a 16 MiB cache cap.
func OpenWithOptions(ctx context.Context, opts Options) (*Store, error) {
	if strings.TrimSpace(opts.DBPath) == "" {
		return nil, fmt.Errorf("%w: empty DBPath", domain.ErrInvalidInput)
	}
	if opts.BusyTimeoutMS <= 0 {
		opts.BusyTimeoutMS = config.DefaultSQLiteBusyTimeoutMS
	}
	if err := os.MkdirAll(filepath.Dir(opts.DBPath), 0o750); err != nil {
		return nil, fmt.Errorf("sqlite: create db parent dir: %w", err)
	}

	writerDSN := buildDSN(opts.DBPath, opts.BusyTimeoutMS, false)
	writer, err := sql.Open("sqlite", writerDSN)
	if err != nil {
		return nil, fmt.Errorf("sqlite: open writer pool: %w", err)
	}
	writer.SetMaxOpenConns(1)
	writer.SetMaxIdleConns(1)
	writer.SetConnMaxLifetime(0)

	if err := writer.PingContext(ctx); err != nil {
		_ = writer.Close()
		return nil, fmt.Errorf("sqlite: ping writer pool: %w", err)
	}

	// Non-transactional connection setup: journal_mode=WAL cannot run inside a goose transaction.
	var journalMode string
	if err := writer.QueryRowContext(ctx, "PRAGMA journal_mode = WAL;").Scan(&journalMode); err != nil {
		_ = writer.Close()
		return nil, fmt.Errorf("sqlite: enable WAL mode: %w", err)
	}
	if !strings.EqualFold(journalMode, "wal") {
		_ = writer.Close()
		return nil, fmt.Errorf("sqlite: expected WAL journal_mode, got %q", journalMode)
	}
	if _, err := writer.ExecContext(ctx, "PRAGMA wal_autocheckpoint = 1000;"); err != nil {
		_ = writer.Close()
		return nil, fmt.Errorf("sqlite: set wal_autocheckpoint: %w", err)
	}
	var fkEnabled int
	if err := writer.QueryRowContext(ctx, "PRAGMA foreign_keys;").Scan(&fkEnabled); err != nil || fkEnabled != 1 {
		_ = writer.Close()
		return nil, fmt.Errorf("sqlite: verify foreign_keys=ON failed (val=%d, err=%v)", fkEnabled, err)
	}

	readerDSN := buildDSN(opts.DBPath, opts.BusyTimeoutMS, true)
	reader, err := sql.Open("sqlite", readerDSN)
	if err != nil {
		_ = writer.Close()
		return nil, fmt.Errorf("sqlite: open reader pool: %w", err)
	}
	maxReaders := runtime.NumCPU()
	if maxReaders < 4 {
		maxReaders = 4
	}
	if maxReaders > 8 {
		maxReaders = 8
	}
	reader.SetMaxOpenConns(maxReaders)
	reader.SetMaxIdleConns(maxReaders)
	reader.SetConnMaxLifetime(0)

	if err := reader.PingContext(ctx); err != nil {
		_ = reader.Close()
		_ = writer.Close()
		return nil, fmt.Errorf("sqlite: ping reader pool: %w", err)
	}

	return &Store{
		writer:        writer,
		reader:        reader,
		dbPath:        opts.DBPath,
		backupsDir:    opts.BackupsDir,
		busyTimeoutMS: opts.BusyTimeoutMS,
	}, nil
}

func buildDSN(dbPath string, busyTimeoutMS int, readOnly bool) string {
	q := url.Values{}
	q.Add("_pragma", "foreign_keys(ON)")
	q.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", busyTimeoutMS))
	q.Add("_pragma", "synchronous(NORMAL)")
	q.Add("_pragma", "temp_store(MEMORY)")
	q.Add("_pragma", "cache_size(-16384)")
	if readOnly {
		q.Add("_pragma", "query_only(ON)")
	}
	u := url.URL{
		Scheme:   "file",
		Path:     filepath.ToSlash(dbPath),
		RawQuery: q.Encode(),
	}
	return u.String()
}

func (s *Store) gooseProvider() (*goose.Provider, error) {
	sub, err := fs.Sub(migrationsFS, "migrations")
	if err != nil {
		return nil, fmt.Errorf("sqlite: sub migrations fs: %w", err)
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, s.writer, sub)
	if err != nil {
		return nil, fmt.Errorf("sqlite: init goose provider: %w", err)
	}
	return p, nil
}

// Migrate runs embedded forward migrations via goose, taking a pre-migration
// VACUUM INTO hot backup when upgrading an existing schema and checking FK integrity.
func (s *Store) Migrate(ctx context.Context) error {
	if s.tx != nil {
		return errors.New("sqlite: Migrate cannot be called inside a transaction")
	}
	p, err := s.gooseProvider()
	if err != nil {
		return err
	}

	hasPending, err := p.HasPending(ctx)
	if err != nil {
		return fmt.Errorf("sqlite: check pending migrations: %w", err)
	}
	if hasPending && s.backupsDir != "" {
		curVer, verErr := p.GetDBVersion(ctx)
		if verErr == nil && curVer > 0 {
			if err := s.backupBeforeMigrate(ctx, curVer); err != nil {
				return err
			}
		}
	}

	if _, err := p.Up(ctx); err != nil {
		return fmt.Errorf("sqlite: apply migrations: %w", err)
	}

	// Verify foreign key integrity post-migration.
	rows, err := s.writer.QueryContext(ctx, "PRAGMA foreign_key_check;")
	if err != nil {
		return fmt.Errorf("sqlite: foreign_key_check: %w", err)
	}
	defer rows.Close()
	if rows.Next() {
		return errors.New("sqlite: foreign_key_check failed after migration")
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("sqlite: foreign_key_check iterate: %w", err)
	}
	return nil
}

func (s *Store) backupBeforeMigrate(ctx context.Context, curVer int64) error {
	if err := os.MkdirAll(s.backupsDir, 0o750); err != nil {
		return fmt.Errorf("sqlite: create backups dir: %w", err)
	}
	stamp := time.Now().UTC().Format("20060102T150405.000000Z")
	backupPath := filepath.Join(s.backupsDir, fmt.Sprintf("verset-pre-migrate-v%d-%s.db", curVer, stamp))
	escaped := strings.ReplaceAll(backupPath, "'", "''")
	if _, err := s.writer.ExecContext(ctx, fmt.Sprintf("VACUUM INTO '%s';", escaped)); err != nil {
		return fmt.Errorf("sqlite: pre-migrate backup: %w", err)
	}
	return nil
}

// SchemaVersion returns the highest applied goose migration version.
func (s *Store) SchemaVersion(ctx context.Context) (int64, error) {
	p, err := s.gooseProvider()
	if err != nil {
		return 0, err
	}
	ver, err := p.GetDBVersion(ctx)
	if err != nil {
		return 0, fmt.Errorf("sqlite: get schema version: %w", err)
	}
	return ver, nil
}

// WithTx executes fn inside a serialized SQLite write transaction (or SAVEPOINT if nested).
func (s *Store) WithTx(ctx context.Context, fn func(tx domain.Store) error) error {
	if s.tx != nil {
		s.savepointSeq++
		sp := fmt.Sprintf("sp_verset_%d", s.savepointSeq)
		if _, err := s.tx.ExecContext(ctx, "SAVEPOINT "+sp); err != nil {
			return fmt.Errorf("sqlite: savepoint %s: %w", sp, err)
		}
		committed := false
		defer func() {
			if !committed {
				_, _ = s.tx.ExecContext(context.Background(), "ROLLBACK TO SAVEPOINT "+sp)
				_, _ = s.tx.ExecContext(context.Background(), "RELEASE SAVEPOINT "+sp)
			}
		}()
		if err := fn(s); err != nil {
			return err
		}
		if _, err := s.tx.ExecContext(ctx, "RELEASE SAVEPOINT "+sp); err != nil {
			return fmt.Errorf("sqlite: release savepoint %s: %w", sp, err)
		}
		committed = true
		return nil
	}

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("sqlite: begin tx: %w", err)
	}
	txStore := &Store{
		writer:        s.writer,
		reader:        s.reader,
		tx:            tx,
		dbPath:        s.dbPath,
		backupsDir:    s.backupsDir,
		busyTimeoutMS: s.busyTimeoutMS,
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if err := fn(txStore); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("sqlite: commit tx: %w", err)
	}
	committed = true
	return nil
}

// Ping verifies both writer and reader pools are reachable.
func (s *Store) Ping(ctx context.Context) error {
	if err := s.writer.PingContext(ctx); err != nil {
		return fmt.Errorf("sqlite: ping writer: %w", err)
	}
	if err := s.reader.PingContext(ctx); err != nil {
		return fmt.Errorf("sqlite: ping reader: %w", err)
	}
	return nil
}

// Close closes both reader and writer SQLite connection pools.
func (s *Store) Close() error {
	if s.tx != nil {
		return errors.New("sqlite: cannot Close from inside a transaction")
	}
	var errs []error
	if s.reader != nil {
		if err := s.reader.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if s.writer != nil {
		if err := s.writer.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

type queryExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *Store) w() queryExecer {
	if s.tx != nil {
		return s.tx
	}
	return s.writer
}

func (s *Store) r() queryExecer {
	if s.tx != nil {
		return s.tx
	}
	return s.reader
}
