package sqlite

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lska367/verset/internal/config"
	"github.com/lska367/verset/internal/domain"
)

var (
	// ErrBlobCorrupted indicates on-disk blob content failed SHA-256 verification.
	ErrBlobCorrupted = fmt.Errorf("%w: blob sha256 verification failed", domain.ErrConflict)
)

// BlobStore implements domain.BlobStore using content-addressed SHA-256 sharded storage
// under $VERSET_DATA_DIR/blobs/sha256/<ab>/<cd>/<sha256> with atomic temp-file writes.
type BlobStore struct {
	blobsSHA256Dir string
	tmpUploadsDir  string
}

var _ domain.BlobStore = (*BlobStore)(nil)

// NewBlobStore constructs a BlobStore rooted at dataDir ($VERSET_DATA_DIR).
func NewBlobStore(dataDir string) (*BlobStore, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, fmt.Errorf("%w: dataDir must not be empty", domain.ErrInvalidInput)
	}
	blobsDir := filepath.Join(dataDir, "blobs", "sha256")
	tmpDir := filepath.Join(dataDir, "tmp", "uploads")
	if err := os.MkdirAll(blobsDir, 0o750); err != nil {
		return nil, fmt.Errorf("blobstore: create blobs dir: %w", err)
	}
	if err := os.MkdirAll(tmpDir, 0o750); err != nil {
		return nil, fmt.Errorf("blobstore: create tmp uploads dir: %w", err)
	}
	return &BlobStore{
		blobsSHA256Dir: blobsDir,
		tmpUploadsDir:  tmpDir,
	}, nil
}

// NewBlobStoreFromConfig constructs a BlobStore from config.Config.
func NewBlobStoreFromConfig(cfg *config.Config) (*BlobStore, error) {
	if cfg == nil {
		return nil, fmt.Errorf("%w: nil config", domain.ErrInvalidInput)
	}
	if err := cfg.EnsureDataDirs(); err != nil {
		return nil, fmt.Errorf("blobstore: ensure data dirs: %w", err)
	}
	return NewBlobStore(cfg.DataDir)
}

func validateSHA256Hex(digest string) error {
	if len(digest) != 64 {
		return fmt.Errorf("%w: sha256 digest must be 64 lowercase hex characters", domain.ErrInvalidInput)
	}
	for i := 0; i < len(digest); i++ {
		c := digest[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return fmt.Errorf("%w: invalid sha256 hex character at index %d", domain.ErrInvalidInput, i)
		}
	}
	return nil
}

func (b *BlobStore) blobPath(sha256Hex string) (string, error) {
	if err := validateSHA256Hex(sha256Hex); err != nil {
		return "", err
	}
	return filepath.Join(b.blobsSHA256Dir, sha256Hex[0:2], sha256Hex[2:4], sha256Hex), nil
}

// PutBlob streams r to a temporary file under $VERSET_DATA_DIR/tmp/uploads, computes SHA-256,
// fsyncs, and atomically renames into $VERSET_DATA_DIR/blobs/sha256/<ab>/<cd>/<sha256>.
func (b *BlobStore) PutBlob(ctx context.Context, r io.Reader) (string, int64, error) {
	if r == nil {
		return "", 0, fmt.Errorf("%w: nil reader", domain.ErrInvalidInput)
	}
	if err := ctx.Err(); err != nil {
		return "", 0, err
	}
	if err := os.MkdirAll(b.tmpUploadsDir, 0o750); err != nil {
		return "", 0, fmt.Errorf("blobstore: ensure tmp uploads dir: %w", err)
	}

	tmpFile, err := os.CreateTemp(b.tmpUploadsDir, "blob-*.part")
	if err != nil {
		return "", 0, fmt.Errorf("blobstore: create temp file: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	cr := &contextReader{ctx: ctx, r: io.TeeReader(r, hasher)}
	sizeBytes, err := io.Copy(tmpFile, cr)
	if err != nil {
		return "", 0, fmt.Errorf("blobstore: stream blob: %w", err)
	}
	if err := tmpFile.Sync(); err != nil {
		return "", 0, fmt.Errorf("blobstore: fsync temp blob: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return "", 0, fmt.Errorf("blobstore: close temp blob: %w", err)
	}

	digest := hex.EncodeToString(hasher.Sum(nil))
	dstPath, err := b.blobPath(digest)
	if err != nil {
		return "", 0, err
	}

	if info, statErr := os.Stat(dstPath); statErr == nil {
		// Content-addressed deduplication hit; discard duplicate staging file.
		return digest, info.Size(), nil
	} else if !os.IsNotExist(statErr) {
		return "", 0, fmt.Errorf("blobstore: stat target blob: %w", statErr)
	}

	if err := os.MkdirAll(filepath.Dir(dstPath), 0o750); err != nil {
		return "", 0, fmt.Errorf("blobstore: create shard dir: %w", err)
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		// Handle benign concurrent race where another writer placed the exact same digest.
		if info, statErr := os.Stat(dstPath); statErr == nil {
			return digest, info.Size(), nil
		}
		return "", 0, fmt.Errorf("blobstore: atomic rename: %w", err)
	}
	_ = os.Chmod(dstPath, 0o640)
	cleanup = false
	return digest, sizeBytes, nil
}

// OpenBlob opens an immutable blob by SHA-256 hex digest and wraps the returned reader
// with streaming SHA-256 integrity verification (returning ErrBlobCorrupted at EOF on tampering).
func (b *BlobStore) OpenBlob(ctx context.Context, sha256Hex string) (io.ReadCloser, int64, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	dstPath, err := b.blobPath(sha256Hex)
	if err != nil {
		return nil, 0, err
	}
	f, err := os.Open(dstPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, 0, domain.ErrNotFound
		}
		return nil, 0, fmt.Errorf("blobstore: open blob: %w", err)
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, fmt.Errorf("blobstore: stat blob: %w", err)
	}
	return &verifyingBlobReader{
		f:        f,
		hasher:   sha256.New(),
		expected: sha256Hex,
	}, info.Size(), nil
}

// StatBlob checks whether a content-addressed blob exists and returns its byte length.
func (b *BlobStore) StatBlob(ctx context.Context, sha256Hex string) (bool, int64, error) {
	if err := ctx.Err(); err != nil {
		return false, 0, err
	}
	dstPath, err := b.blobPath(sha256Hex)
	if err != nil {
		return false, 0, err
	}
	info, err := os.Stat(dstPath)
	if err != nil {
		if os.IsNotExist(err) {
			return false, 0, nil
		}
		return false, 0, fmt.Errorf("blobstore: stat blob: %w", err)
	}
	return true, info.Size(), nil
}

// ReferencedBlobDigests queries the active SHA-256 index across agent_runs,
// verification_bundles (stdout, stderr, attestation, artifacts_json), context_snapshots,
// release_assets, and releases attestations.
func (s *Store) ReferencedBlobDigests(ctx context.Context) (map[string]struct{}, error) {
	rows, err := s.r().QueryContext(ctx, `
		SELECT DISTINCT sha256 FROM (
			SELECT trajectory_blob_sha256 AS sha256
			FROM agent_runs
			WHERE trajectory_blob_sha256 IS NOT NULL

			UNION ALL

			SELECT stdout_blob_sha256 AS sha256
			FROM verification_bundles
			WHERE stdout_blob_sha256 IS NOT NULL

			UNION ALL

			SELECT stderr_blob_sha256 AS sha256
			FROM verification_bundles
			WHERE stderr_blob_sha256 IS NOT NULL

			UNION ALL

			SELECT attestation_blob_sha256 AS sha256
			FROM verification_bundles
			WHERE attestation_blob_sha256 IS NOT NULL

			UNION ALL

			SELECT json_extract(j.value, '$.blob_sha256') AS sha256
			FROM verification_bundles vb, json_each(vb.artifacts_json) j
			WHERE json_extract(j.value, '$.blob_sha256') IS NOT NULL

			UNION ALL

			SELECT snapshot_blob_sha256 AS sha256
			FROM context_snapshots
			WHERE snapshot_blob_sha256 IS NOT NULL

			UNION ALL

			SELECT blob_sha256 AS sha256
			FROM release_assets
			WHERE blob_sha256 IS NOT NULL AND blob_sha256 != ''

			UNION ALL

			SELECT attestation_blob_sha256 AS sha256
			FROM releases
			WHERE attestation_blob_sha256 IS NOT NULL AND attestation_blob_sha256 != ''
		)`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	refs := make(map[string]struct{})
	for rows.Next() {
		var digest string
		if err := rows.Scan(&digest); err != nil {
			return nil, mapErr(err)
		}
		refs[digest] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return refs, nil
}

// GCUnreferencedBlobs removes orphaned blob files older than gracePeriod that are not
// referenced by any row in SQLite.
func (b *BlobStore) GCUnreferencedBlobs(ctx context.Context, store *Store, gracePeriod time.Duration) (int, error) {
	if store == nil {
		return 0, fmt.Errorf("%w: nil store", domain.ErrInvalidInput)
	}
	refs, err := store.ReferencedBlobDigests(ctx)
	if err != nil {
		return 0, err
	}
	cutoff := time.Now().Add(-gracePeriod)
	deleted := 0

	err = filepath.WalkDir(b.blobsSHA256Dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if err := validateSHA256Hex(name); err != nil {
			return nil
		}
		if _, keep := refs[name]; keep {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if gracePeriod > 0 && info.ModTime().After(cutoff) {
			return nil
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		deleted++
		return nil
	})
	if err != nil {
		return deleted, fmt.Errorf("blobstore: gc walk: %w", err)
	}
	return deleted, nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

type verifyingBlobReader struct {
	f        *os.File
	hasher   hash.Hash
	expected string
	verified bool
}

func (v *verifyingBlobReader) Read(p []byte) (int, error) {
	n, err := v.f.Read(p)
	if n > 0 {
		_, _ = v.hasher.Write(p[:n])
	}
	if errors.Is(err, io.EOF) && !v.verified {
		v.verified = true
		actual := hex.EncodeToString(v.hasher.Sum(nil))
		if actual != v.expected {
			return n, fmt.Errorf("%w: expected %s, got %s", ErrBlobCorrupted, v.expected, actual)
		}
	}
	return n, err
}

func (v *verifyingBlobReader) Close() error {
	return v.f.Close()
}
