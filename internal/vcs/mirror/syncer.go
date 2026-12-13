// Package mirror implements Verset's isolated upstream Git Mirror Bridge and background scheduler.
//
// Network `git fetch` executes strictly without holding jjengine's per-repo write lock into
// the isolated namespace refs/mirrors/upstream/*. Only after fetch succeeds does mirror
// invoke jjengine.Engine.ImportMirrorRefs to safely fast-forward trunk inside the write lock.
package mirror

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/lska367/verset/internal/config"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/vcs/jjengine"
)

var (
	// ErrMirrorDisabled indicates mirroring is disabled or missing an upstream URL on the repository.
	ErrMirrorDisabled = errors.New("mirror: repository mirroring is disabled or missing upstream URL")
	// ErrInvalidMirrorAuth indicates invalid or missing upstream mirror authentication settings.
	ErrInvalidMirrorAuth = errors.New("mirror: invalid mirror authentication configuration")
)

const (
	// SyncStatusOK indicates the mirror fetch and trunk alignment completed without divergence or errors.
	SyncStatusOK = "ok"
	// SyncStatusDiverged indicates upstream trunk diverged from local trunk and local trunk was preserved.
	SyncStatusDiverged = "diverged"
	// SyncStatusError indicates fetch or local import failed due to an operational or auth error.
	SyncStatusError = "error"

	defaultFetchTimeout = 2 * time.Minute
	redactedPlaceholder = "***REDACTED***"
)

var (
	validEnvVarName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	scpRemoteRegex  = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9.-]+:[^/\0\r\n].*$`)
)

// SyncResult summarizes one upstream mirror synchronization attempt.
// Note that repositories.mirror_last_status in SQLite uses canonical domain.MirrorSyncStatus
// ('never' | 'syncing' | 'ok' | 'failed'), while Status provides finer sync-level classification
// ('ok' | 'diverged' | 'error').
type SyncResult struct {
	RepoID         string                       `json:"repo_id"`
	Status         string                       `json:"status"`
	DBStatus       domain.MirrorSyncStatus      `json:"db_status"`
	Updated        bool                         `json:"updated"`
	Diverged       bool                         `json:"diverged"`
	OldHeadSHA     string                       `json:"old_head_sha"`
	NewHeadSHA     string                       `json:"new_head_sha"`
	JJOpID         string                       `json:"jj_op_id,omitempty"`
	AffectedStacks []jjengine.StackRebaseStatus `json:"affected_stacks"`
	ErrorMessage   string                       `json:"error_message,omitempty"`
	SyncedAt       string                       `json:"synced_at"`
	DurationMS     int64                        `json:"duration_ms"`
}

// Option configures optional Syncer behaviors.
type Option func(*Syncer)

// WithFetchTimeout sets the maximum duration for each upstream `git fetch` invocation.
func WithFetchTimeout(d time.Duration) Option {
	return func(s *Syncer) {
		if d > 0 {
			s.fetchTimeout = d
		}
	}
}

// WithKnownHostsPath sets a custom UserKnownHostsFile for SSH upstream fetches.
func WithKnownHostsPath(path string) Option {
	return func(s *Syncer) {
		s.knownHostsPath = strings.TrimSpace(path)
	}
}

// WithGetenvFunc overrides os.Getenv when resolving `https_token_env` credentials.
func WithGetenvFunc(fn func(string) string) Option {
	return func(s *Syncer) {
		if fn != nil {
			s.getenv = fn
		}
	}
}

// WithHTTPClient overrides the HTTP client used for upstream provider REST API writebacks.
func WithHTTPClient(client *http.Client) Option {
	return func(s *Syncer) {
		if client != nil {
			s.httpClient = client
		}
	}
}

type inflightCall struct {
	done   chan struct{}
	res    *SyncResult
	err    error
	cancel context.CancelFunc
	mu     sync.Mutex
	waiters int
}

// Syncer performs lock-free upstream fetches, credential isolation, and controlled trunk imports.
type Syncer struct {
	cfg            *config.Config
	store          domain.Store
	engine         jjengine.Engine
	gitBin         string
	fetchTimeout   time.Duration
	knownHostsPath string
	getenv         func(string) string
	httpClient     *http.Client

	flightMu sync.Mutex
	flights  map[string]*inflightCall
}

// NewSyncer constructs a mirror Syncer backed by cfg, store, and engine.
func NewSyncer(cfg *config.Config, store domain.Store, engine jjengine.Engine, opts ...Option) *Syncer {
	gitBin := config.DefaultGitBin
	if cfg != nil && strings.TrimSpace(cfg.GitBin) != "" {
		gitBin = strings.TrimSpace(cfg.GitBin)
	}
	s := &Syncer{
		cfg:          cfg,
		store:        store,
		engine:       engine,
		gitBin:       gitBin,
		fetchTimeout: defaultFetchTimeout,
		getenv:       os.Getenv,
		httpClient:   &http.Client{Timeout: 30 * time.Second},
		flights:      make(map[string]*inflightCall),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	if resolved, err := exec.LookPath(s.gitBin); err == nil {
		s.gitBin = resolved
	}
	return s
}

// IsInFlight reports whether a mirror sync is currently active for repoID.
func (s *Syncer) IsInFlight(repoID string) bool {
	s.flightMu.Lock()
	_, ok := s.flights[repoID]
	s.flightMu.Unlock()
	return ok
}

// SyncRepo executes or joins a single-flight upstream mirror synchronization for repoID.
// Network fetch executes without holding jjengine's RepoWriteLock into refs/mirrors/upstream/*,
// followed by lock-protected trunk fast-forward via ImportMirrorRefs.
func (s *Syncer) SyncRepo(ctx context.Context, repoID string) (*SyncResult, error) {
	if s.cfg == nil || s.store == nil || s.engine == nil {
		return nil, fmt.Errorf("%w: mirror syncer missing required dependencies", domain.ErrInvalidInput)
	}
	repoID = strings.TrimSpace(repoID)
	if repoID == "" {
		return nil, fmt.Errorf("%w: empty repo_id", domain.ErrInvalidInput)
	}

	s.flightMu.Lock()
	if existing, ok := s.flights[repoID]; ok {
		existing.mu.Lock()
		existing.waiters++
		existing.mu.Unlock()
		s.flightMu.Unlock()
		return s.awaitFlight(ctx, existing)
	}

	execCtx, cancel := context.WithCancel(context.Background())
	call := &inflightCall{
		done:    make(chan struct{}),
		cancel:  cancel,
		waiters: 1,
	}
	s.flights[repoID] = call
	s.flightMu.Unlock()

	go func() {
		defer func() {
			cancel()
			s.flightMu.Lock()
			if cur, ok := s.flights[repoID]; ok && cur == call {
				delete(s.flights, repoID)
			}
			s.flightMu.Unlock()
			close(call.done)
		}()
		call.res, call.err = s.executeSync(execCtx, repoID)
	}()

	return s.awaitFlight(ctx, call)
}

func (s *Syncer) awaitFlight(ctx context.Context, call *inflightCall) (*SyncResult, error) {
	select {
	case <-call.done:
		return call.res, call.err
	case <-ctx.Done():
		call.mu.Lock()
		call.waiters--
		shouldCancel := call.waiters <= 0
		call.mu.Unlock()
		if shouldCancel {
			call.cancel()
			<-call.done
		}
		return nil, ctx.Err()
	}
}

func (s *Syncer) executeSync(ctx context.Context, repoID string) (*SyncResult, error) {
	start := time.Now()
	now := domain.NowUTC()

	repo, err := s.store.GetRepositoryByID(ctx, repoID)
	if err != nil {
		return nil, err
	}
	if !repo.MirrorEnabled || repo.MirrorUpstreamURL == nil || strings.TrimSpace(*repo.MirrorUpstreamURL) == "" {
		return nil, ErrMirrorDisabled
	}

	upstreamURL, err := validateUpstreamURL(*repo.MirrorUpstreamURL)
	if err != nil {
		sanitized := sanitizeMirrorError(err.Error(), upstreamURL, "")
		s.recordFetchFailure(ctx, repoID, sanitized)
		return &SyncResult{
			RepoID:       repoID,
			Status:       SyncStatusError,
			DBStatus:     domain.MirrorSyncFailed,
			ErrorMessage: sanitized,
			SyncedAt:     domain.NowUTC(),
			DurationMS:   time.Since(start).Milliseconds(),
		}, fmt.Errorf("%w: %s", domain.ErrInvalidInput, sanitized)
	}

	gitDir := filepath.Join(s.cfg.ReposDir(), repo.ID, "repo.git")
	if info, statErr := os.Stat(gitDir); statErr != nil || !info.IsDir() {
		msg := fmt.Sprintf("bare repository directory missing for repo %s", repo.ID)
		s.recordFetchFailure(ctx, repoID, msg)
		return &SyncResult{
			RepoID:       repoID,
			Status:       SyncStatusError,
			DBStatus:     domain.MirrorSyncFailed,
			ErrorMessage: msg,
			SyncedAt:     domain.NowUTC(),
			DurationMS:   time.Since(start).Milliseconds(),
		}, fmt.Errorf("%w: %s", domain.ErrNotFound, msg)
	}

	authEnv, secretToScrub, cleanupAuth, authErr := s.prepareFetchAuth(repo)
	if cleanupAuth != nil {
		defer cleanupAuth()
	}
	if authErr != nil {
		sanitized := sanitizeMirrorError(authErr.Error(), upstreamURL, secretToScrub)
		s.recordFetchFailure(ctx, repoID, sanitized)
		return &SyncResult{
			RepoID:       repoID,
			Status:       SyncStatusError,
			DBStatus:     domain.MirrorSyncFailed,
			ErrorMessage: sanitized,
			SyncedAt:     domain.NowUTC(),
			DurationMS:   time.Since(start).Milliseconds(),
		}, fmt.Errorf("%w: %s", ErrInvalidMirrorAuth, sanitized)
	}

	// Perform lock-free network fetch strictly into refs/mirrors/upstream/*.
	fetchCtx, cancelFetch := context.WithTimeout(ctx, s.fetchTimeout)
	defer cancelFetch()

	if err := s.runIsolatedFetch(fetchCtx, gitDir, upstreamURL, authEnv); err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, ctx.Err()
		}
		sanitized := sanitizeMirrorError(err.Error(), upstreamURL, secretToScrub)
		s.recordFetchFailure(ctx, repoID, sanitized)
		return &SyncResult{
			RepoID:       repoID,
			Status:       SyncStatusError,
			DBStatus:     domain.MirrorSyncFailed,
			ErrorMessage: sanitized,
			SyncedAt:     domain.NowUTC(),
			DurationMS:   time.Since(start).Milliseconds(),
		}, fmt.Errorf("mirror: upstream fetch failed: %s", sanitized)
	}

	// Lock-protected fast-forward & jj import happens inside jjengine.ImportMirrorRefs.
	upstreamTrunkRef := ""
	if strings.TrimSpace(repo.MirrorUpstreamTrunkBranch) != "" {
		upstreamTrunkRef = "refs/mirrors/upstream/heads/" + strings.TrimSpace(repo.MirrorUpstreamTrunkBranch)
	}
	impRes, impErr := s.engine.ImportMirrorRefs(ctx, jjengine.MirrorImportRequest{
		RepoID:           repo.ID,
		UpstreamTrunkRef: upstreamTrunkRef,
	})
	if impErr != nil {
		if errors.Is(impErr, jjengine.ErrMirrorDiverged) {
			oldHead := ""
			newHead := ""
			if impRes != nil {
				oldHead = impRes.OldHeadSHA
				newHead = impRes.NewHeadSHA
			}
			errMsg := fmt.Sprintf("MIRROR_TRUNK_DIVERGED: local %s diverged from upstream", repo.DefaultBranch)
			return &SyncResult{
				RepoID:         repo.ID,
				Status:         SyncStatusDiverged,
				DBStatus:       domain.MirrorSyncFailed,
				Updated:        false,
				Diverged:       true,
				OldHeadSHA:     oldHead,
				NewHeadSHA:     newHead,
				AffectedStacks: []jjengine.StackRebaseStatus{},
				ErrorMessage:   errMsg,
				SyncedAt:       now,
				DurationMS:     time.Since(start).Milliseconds(),
			}, impErr
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, ctx.Err()
		}
		sanitized := sanitizeMirrorError(impErr.Error(), upstreamURL, secretToScrub)
		s.recordFetchFailure(ctx, repoID, sanitized)
		return &SyncResult{
			RepoID:       repo.ID,
			Status:       SyncStatusError,
			DBStatus:     domain.MirrorSyncFailed,
			ErrorMessage: sanitized,
			SyncedAt:     domain.NowUTC(),
			DurationMS:   time.Since(start).Milliseconds(),
		}, impErr
	}

	stacks := impRes.AffectedStacks
	if stacks == nil {
		stacks = []jjengine.StackRebaseStatus{}
	}
	return &SyncResult{
		RepoID:         repo.ID,
		Status:         SyncStatusOK,
		DBStatus:       domain.MirrorSyncOK,
		Updated:        impRes.Updated,
		Diverged:       false,
		OldHeadSHA:     impRes.OldHeadSHA,
		NewHeadSHA:     impRes.NewHeadSHA,
		JJOpID:         impRes.JJOpID,
		AffectedStacks: stacks,
		SyncedAt:       domain.NowUTC(),
		DurationMS:     time.Since(start).Milliseconds(),
	}, nil
}

func (s *Syncer) runIsolatedFetch(ctx context.Context, gitDir, upstreamURL string, authEnv []string) error {
	args := []string{
		"-C", gitDir,
		"-c", "protocol.ext.allow=never",
		"fetch",
		"--prune",
		"--no-tags",
		"--no-write-fetch-head",
		"--",
		upstreamURL,
		"+refs/heads/*:refs/mirrors/upstream/heads/*",
		"+refs/tags/*:refs/mirrors/upstream/tags/*",
	}
	cmd := exec.CommandContext(ctx, s.gitBin, args...)
	cmd.Env = buildCleanGitEnv(authEnv)

	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return errors.New(msg)
	}
	return nil
}

func (s *Syncer) prepareFetchAuth(repo *domain.Repository) (extraEnv []string, secret string, cleanup func(), err error) {
	switch repo.MirrorAuthKind {
	case "", domain.MirrorAuthNone:
		return []string{"GIT_TERMINAL_PROMPT=0"}, "", nil, nil

	case domain.MirrorAuthHTTPSTokenEnv:
		if repo.MirrorAuthRef == nil || strings.TrimSpace(*repo.MirrorAuthRef) == "" {
			return nil, "", nil, errors.New("mirror_auth_ref env var name is required for https_token_env")
		}
		envName := strings.TrimSpace(*repo.MirrorAuthRef)
		if !validEnvVarName.MatchString(envName) {
			return nil, "", nil, fmt.Errorf("mirror_auth_ref %q must be a valid environment variable name, not a raw credential", envName)
		}
		token := s.getenv(envName)
		if strings.TrimSpace(token) == "" {
			return nil, "", nil, fmt.Errorf("environment variable %q for mirror credential is unset or empty", envName)
		}

		tmpDir := s.cfg.TmpDir()
		if mkErr := os.MkdirAll(tmpDir, 0o750); mkErr != nil {
			return nil, token, nil, fmt.Errorf("create tmp dir for askpass: %w", mkErr)
		}
		scriptFile, crErr := os.CreateTemp(tmpDir, "verset-askpass-*.sh")
		if crErr != nil {
			return nil, token, nil, fmt.Errorf("create askpass helper: %w", crErr)
		}
		scriptPath := scriptFile.Name()
		cleanupFn := func() { _ = os.Remove(scriptPath) }

		// Deliver credential strictly via process env & stdin prompt; never embed secret in argv/files.
		scriptBody := "#!/bin/sh\ncase \"$1\" in\n*Username*|*username*) printf '%s\\n' 'x-access-token' ;;\n*) printf '%s\\n' \"$VERSET_MIRROR_TOKEN\" ;;\nesac\n"
		if _, wErr := scriptFile.WriteString(scriptBody); wErr != nil {
			_ = scriptFile.Close()
			cleanupFn()
			return nil, token, nil, fmt.Errorf("write askpass helper: %w", wErr)
		}
		if chErr := scriptFile.Chmod(0o700); chErr != nil {
			_ = scriptFile.Close()
			cleanupFn()
			return nil, token, nil, fmt.Errorf("chmod askpass helper: %w", chErr)
		}
		if clErr := scriptFile.Close(); clErr != nil {
			cleanupFn()
			return nil, token, nil, fmt.Errorf("close askpass helper: %w", clErr)
		}

		env := []string{
			"GIT_TERMINAL_PROMPT=0",
			"GIT_ASKPASS=" + scriptPath,
			"SSH_ASKPASS=" + scriptPath,
			"VERSET_MIRROR_TOKEN=" + token,
		}
		return env, token, cleanupFn, nil

	case domain.MirrorAuthSSHKeyPath:
		if repo.MirrorAuthRef == nil || strings.TrimSpace(*repo.MirrorAuthRef) == "" {
			return nil, "", nil, errors.New("mirror_auth_ref SSH key path is required for ssh_key_path")
		}
		keyPath := strings.TrimSpace(*repo.MirrorAuthRef)
		if strings.ContainsAny(keyPath, "\x00\r\n") {
			return nil, "", nil, errors.New("ssh_key_path contains invalid control characters")
		}
		info, statErr := os.Stat(keyPath)
		if statErr != nil || info.IsDir() {
			return nil, "", nil, fmt.Errorf("ssh key file %q is inaccessible", keyPath)
		}

		sshCmd := fmt.Sprintf(
			"ssh -i %s -o IdentitiesOnly=yes -o BatchMode=yes -o StrictHostKeyChecking=accept-new",
			posixShellQuote(keyPath),
		)
		if s.knownHostsPath != "" {
			sshCmd += " -o UserKnownHostsFile=" + posixShellQuote(s.knownHostsPath)
		}
		return []string{
			"GIT_TERMINAL_PROMPT=0",
			"GIT_SSH_COMMAND=" + sshCmd,
		}, "", nil, nil

	default:
		return nil, "", nil, fmt.Errorf("unsupported mirror_auth_kind %q", repo.MirrorAuthKind)
	}
}

func (s *Syncer) recordFetchFailure(ctx context.Context, repoID, sanitizedErr string) {
	persistCtx := ctx
	if persistCtx.Err() != nil {
		// Mirror sync state/audit should not remain stuck in transient state if parent ctx was canceled mid-error.
		var cancel context.CancelFunc
		persistCtx, cancel = context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
	}

	now := domain.NowUTC()
	_ = s.store.WithTx(persistCtx, func(tx domain.Store) error {
		latest, err := tx.GetRepositoryByID(persistCtx, repoID)
		if err != nil {
			return err
		}
		latest.MirrorLastSyncedAt = &now
		latest.MirrorLastStatus = domain.MirrorSyncFailed
		latest.MirrorLastError = &sanitizedErr
		latest.UpdatedAt = now
		if err := tx.UpdateRepository(persistCtx, latest); err != nil {
			return err
		}
		ev := domain.AuditEvent{
			ID:           domain.MustNewID(),
			RepoID:       &repoID,
			EventType:    "vcs.mirror_fetch_failed",
			Severity:     domain.AuditSeverityWarning,
			ResourceType: "repository",
			ResourceID:   &repoID,
			Outcome:      domain.AuditOutcomeFailed,
			MetadataJSON: fmt.Sprintf(`{"error":%q}`, sanitizedErr),
			CreatedAt:    now,
		}
		_ = tx.AppendAuditEvent(persistCtx, &ev)
		return nil
	})
}

func validateUpstreamURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("empty upstream URL")
	}
	if strings.HasPrefix(trimmed, "-") {
		return "", errors.New("upstream URL must not begin with '-'")
	}
	if strings.ContainsAny(trimmed, "\x00\r\n") {
		return "", errors.New("upstream URL contains invalid characters")
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "ext::") {
		return "", errors.New("ext:: protocol is forbidden")
	}

	if scpRemoteRegex.MatchString(trimmed) {
		return trimmed, nil
	}
	if filepath.IsAbs(trimmed) {
		return trimmed, nil
	}

	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid upstream URL: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "https", "http", "ssh", "git", "file":
		return trimmed, nil
	default:
		return "", fmt.Errorf("unsupported upstream URL scheme %q", u.Scheme)
	}
}

func sanitizeMirrorError(rawErr, upstreamURL, secret string) string {
	out := strings.TrimSpace(rawErr)
	if secret != "" {
		out = strings.ReplaceAll(out, secret, redactedPlaceholder)
	}
	if upstreamURL != "" {
		if u, err := url.Parse(upstreamURL); err == nil && u.User != nil {
			if pw, hasPW := u.User.Password(); hasPW && pw != "" {
				out = strings.ReplaceAll(out, pw, redactedPlaceholder)
			}
			redactedUserURL := *u
			redactedUserURL.User = url.User(redactedPlaceholder)
			out = strings.ReplaceAll(out, upstreamURL, redactedUserURL.String())
		}
	}
	// Redact common Bearer / Basic header patterns if echoed by git HTTP trace/stderr.
	for _, prefix := range []string{"Bearer ", "Basic ", "Authorization: "} {
		if idx := strings.Index(out, prefix); idx >= 0 {
			rest := out[idx+len(prefix):]
			end := strings.IndexAny(rest, " \t\r\n\"'")
			if end < 0 {
				out = out[:idx+len(prefix)] + redactedPlaceholder
			} else {
				out = out[:idx+len(prefix)] + redactedPlaceholder + rest[end:]
			}
		}
	}
	const maxErrLen = 1024
	if len(out) > maxErrLen {
		out = out[:maxErrLen] + "...(truncated)"
	}
	return out
}

func buildCleanGitEnv(extra []string) []string {
	var env []string
	for _, kv := range os.Environ() {
		key, _, found := strings.Cut(kv, "=")
		if !found {
			continue
		}
		if strings.HasPrefix(key, "GIT_") || strings.HasPrefix(key, "VERSET_MIRROR_TOKEN") || key == "SSH_ASKPASS" {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "LC_ALL=C", "LANG=C")
	return append(env, extra...)
}

func posixShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}
