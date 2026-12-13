package jjengine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lska367/verset/internal/config"
	"github.com/lska367/verset/internal/domain"
)

// PostMutationFunc is invoked asynchronously after a write transaction releases the repo lock,
// enabling downstream RepoMap refreshes or debounced verification runs.
type PostMutationFunc func(ctx context.Context, repoID, refOrBranch, commitSHA, treeSHA string)

// Option configures optional behaviors on the jjengine Service.
type Option func(*Service)

// WithHookBinary overrides the executable invoked by Git server-side hooks (defaults to os.Executable()).
func WithHookBinary(path string) Option {
	return func(s *Service) {
		if strings.TrimSpace(path) != "" {
			s.hookBin = path
		}
	}
}

// WithCommandTimeout sets the default per-subprocess execution timeout.
func WithCommandTimeout(d time.Duration) Option {
	return func(s *Service) {
		if d > 0 {
			s.cmdTimeout = d
		}
	}
}

// WithLeaseTTL sets the watchdog lease duration for cross-hook git push transactions.
func WithLeaseTTL(d time.Duration) Option {
	return func(s *Service) {
		if d > 0 {
			s.leaseTTL = d
		}
	}
}

// WithPostMutationHook registers a post-commit notification callback invoked after releasing RepoWriteLock.
func WithPostMutationHook(fn PostMutationFunc) Option {
	return func(s *Service) {
		s.onPostMutation = fn
	}
}

// Service implements Engine using isolated per-repo Git Bare + non-colocated jj storage
// and a domain.Store metadata backend.
type Service struct {
	cfg            *config.Config
	store          domain.Store
	gitBin         string
	gitVersion     string
	jjBin          string
	jjVersion      string
	hookBin        string
	cmdTimeout     time.Duration
	leaseTTL       time.Duration
	locks          *RepoLockManager
	onPostMutation PostMutationFunc
}

var _ Engine = (*Service)(nil)

// NewEngine validates git/jj binaries and constructs a jjengine Service.
func NewEngine(ctx context.Context, cfg *config.Config, store domain.Store, opts ...Option) (*Service, error) {
	if cfg == nil {
		return nil, fmt.Errorf("%w: nil config", domain.ErrInvalidInput)
	}
	if store == nil {
		return nil, fmt.Errorf("%w: nil domain.Store", domain.ErrInvalidInput)
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrInvalidInput, err)
	}
	if err := cfg.EnsureDataDirs(); err != nil {
		return nil, err
	}

	bins, err := ResolveBinaries(ctx, cfg)
	if err != nil {
		return nil, err
	}

	exePath, _ := os.Executable()
	if exePath == "" {
		exePath = "verset"
	}

	s := &Service{
		cfg:        cfg,
		store:      store,
		gitBin:     bins.GitBin,
		gitVersion: bins.GitVersion,
		jjBin:      bins.JJBin,
		jjVersion:  bins.JJVersion,
		hookBin:    exePath,
		cmdTimeout: defaultCommandTimeout,
		leaseTTL:   30 * time.Second,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	s.locks = NewRepoLockManager(cfg.ReposDir(), s.leaseTTL)
	return s, nil
}

// GitVersion returns the resolved system git semantic version string.
func (s *Service) GitVersion() string { return s.gitVersion }

// JJVersion returns the resolved jj semantic version string.
func (s *Service) JJVersion() string { return s.jjVersion }

// GitBin returns the resolved absolute git binary path.
func (s *Service) GitBin() string { return s.gitBin }

// Store returns the backing domain.Store used by the VCS engine.
func (s *Service) Store() domain.Store { return s.store }

// ActivePushLeaseCount reports currently leased push locks (useful for diagnostics and tests).
func (s *Service) ActivePushLeaseCount() int { return s.locks.activeLeaseCount() }

type repoLayout struct {
	repoID         string
	baseDir        string
	lockPath       string
	journalPath    string
	gitDir         string
	jjDir          string
	jjConfigPath   string
	jjXDGDir       string
	jjHomeDir      string
	workspacesRoot string
}

func (s *Service) repoPaths(repoID string) (repoLayout, error) {
	if err := validateRepoID(repoID); err != nil {
		return repoLayout{}, err
	}
	baseDir := filepath.Join(s.cfg.ReposDir(), repoID)
	return repoLayout{
		repoID:         repoID,
		baseDir:        baseDir,
		lockPath:       filepath.Join(baseDir, ".repo.lock"),
		journalPath:    filepath.Join(baseDir, "tx_journal.json"),
		gitDir:         filepath.Join(baseDir, "repo.git"),
		jjDir:          filepath.Join(baseDir, "jj"),
		jjConfigPath:   filepath.Join(baseDir, "jj.config.toml"),
		jjXDGDir:       filepath.Join(baseDir, ".jj_xdg"),
		jjHomeDir:      filepath.Join(baseDir, ".jj_home"),
		workspacesRoot: filepath.Join(s.cfg.TmpDir(), "workspaces"),
	}, nil
}

func validateRepoID(repoID string) error {
	if repoID == "" || strings.ContainsAny(repoID, "/\\ \t\r\n") || strings.Contains(repoID, "..") {
		return fmt.Errorf("%w: invalid repo_id %q", domain.ErrInvalidInput, repoID)
	}
	return nil
}

func (s *Service) ensureRepoConfig(ctx context.Context, paths repoLayout, defaultBranch string) error {
	if err := s.validateBranchName(ctx, defaultBranch); err != nil {
		return err
	}
	if err := os.MkdirAll(paths.jjXDGDir, 0o750); err != nil {
		return err
	}
	if err := os.MkdirAll(paths.jjHomeDir, 0o750); err != nil {
		return err
	}
	if err := os.MkdirAll(paths.workspacesRoot, 0o750); err != nil {
		return err
	}
	trunkExpr := fmt.Sprintf("coalesce(present(%q), root())", defaultBranch)
	content := fmt.Sprintf(`# Managed by Verset jjengine; do not edit manually.
[user]
name = "verset-engine"
email = "vcs@verset.local"

[ui]
paginate = "never"
color = "never"
log-word-wrap = false

[git]
write-change-id-header = true
abandon-unreachable-commits = false

[revset-aliases]
"trunk()" = %q
"immutable_heads()" = "trunk() | tags()"
`, trunkExpr)
	return atomicWriteFile(paths.jjConfigPath, []byte(content), 0o640)
}

func (s *Service) appendAuditEvent(ctx context.Context, st domain.Store, ev domain.AuditEvent) {
	if ev.ID == "" {
		ev.ID = domain.MustNewID()
	}
	if ev.CreatedAt == "" {
		ev.CreatedAt = domain.NowUTC()
	}
	if ev.MetadataJSON == "" {
		ev.MetadataJSON = "{}"
	}
	if err := st.AppendAuditEvent(ctx, &ev); err != nil && ev.CapabilityTokenID != nil {
		// Retry without FK link if caller passed a synthetic or already-purged token ID.
		ev.CapabilityTokenID = nil
		_ = st.AppendAuditEvent(ctx, &ev)
	}
}

func marshalAuditMeta(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func (s *Service) notifyPostMutation(repoID, refOrBranch, commitSHA, treeSHA string) {
	if s.onPostMutation != nil {
		go s.onPostMutation(context.Background(), repoID, refOrBranch, commitSHA, treeSHA)
	}
}

func (s *Service) transitionIntentInProgressTx(ctx context.Context, tx domain.Store, intentID *string, now string) error {
	if intentID == nil || *intentID == "" {
		return nil
	}
	intent, err := tx.GetIntentByID(ctx, *intentID)
	if err != nil || intent == nil {
		return nil
	}
	if intent.Status == domain.IntentPlanApproved && domain.CanTransitionIntent(intent.Status, domain.IntentInProgress) {
		intent.Status = domain.IntentInProgress
		intent.UpdatedAt = now
		return tx.UpdateIntent(ctx, intent)
	}
	return nil
}

func (s *Service) recordKeepRef(ctx context.Context, paths repoLayout, revisionID, commitSHA string) error {
	return s.gitUpdateRef(ctx, paths.gitDir, "refs/verset/keep/"+revisionID, commitSHA)
}

func splitCommitTitleAndBody(msg string) (string, string) {
	trimmed := strings.TrimRight(msg, "\r\n")
	if trimmed == "" {
		return "(no title)", ""
	}
	idx := strings.IndexByte(trimmed, '\n')
	if idx < 0 {
		return strings.TrimSpace(trimmed), ""
	}
	title := strings.TrimSpace(trimmed[:idx])
	body := strings.TrimSpace(trimmed[idx+1:])
	if title == "" {
		title = "(no title)"
	}
	return title, body
}
