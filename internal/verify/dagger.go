package verify

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lska367/verset/internal/config"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/vcs/jjengine"
)

const (
	defaultDaggerTimeout = 15 * time.Minute
)

var (
	daggerHitRatioRe = regexp.MustCompile(`(?i)dagger_cache_hit_ratio[=:]\s*([0-9]+(?:\.[0-9]+)?)`)
	daggerStepRe     = regexp.MustCompile(`(?i)(?:^|\s)\[(?:[0-9]+/[0-9]+\s+)?(CACHED|DONE)\]|(?:\bCACHED\b)`)
)

// DaggerOption configures DaggerProvider.
type DaggerOption func(*DaggerProvider)

// WithDaggerBinary overrides the `dagger` CLI path (useful in tests or pinned deployments).
func WithDaggerBinary(bin string) DaggerOption {
	return func(p *DaggerProvider) {
		if strings.TrimSpace(bin) != "" {
			p.bin = strings.TrimSpace(bin)
		}
	}
}

// WithDaggerEngine sets jjengine.Engine for automatic clean tree_sha snapshot exports.
func WithDaggerEngine(engine jjengine.Engine) DaggerOption {
	return func(p *DaggerProvider) {
		p.engine = engine
	}
}

// WithDaggerConfig sets global Config so workspace containment guards can verify $VERSET_DATA_DIR.
func WithDaggerConfig(cfg *config.Config) DaggerOption {
	return func(p *DaggerProvider) {
		p.cfg = cfg
	}
}

type daggerLeaseState struct {
	lease        *SandboxLease
	workspaceDir string
	managedDir   bool
	moduleRef    string
	artifacts    []ArtifactBlob
}

// DaggerProvider implements SandboxProvider via controlled `dagger call` execution with
// BuildKit DAG cache hit extraction and strict secret blocking on tainted sessions.
type DaggerProvider struct {
	bin    string
	cfg    *config.Config
	blobs  domain.BlobStore
	engine jjengine.Engine

	mu     sync.Mutex
	leases map[string]*daggerLeaseState
}

var _ SandboxProvider = (*DaggerProvider)(nil)

// NewDaggerProvider constructs a controlled Dagger CLI sandbox adapter.
func NewDaggerProvider(blobs domain.BlobStore, opts ...DaggerOption) *DaggerProvider {
	p := &DaggerProvider{
		bin:    "dagger",
		blobs:  blobs,
		leases: make(map[string]*daggerLeaseState),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	if p.bin == "dagger" {
		if resolved, err := exec.LookPath("dagger"); err == nil {
			p.bin = resolved
		}
	}
	return p
}

func (p *DaggerProvider) Kind() RunnerKind { return RunnerDagger }

func (p *DaggerProvider) Capabilities() ProviderCapabilities {
	return ProviderCapabilities{SupportsDaggerCache: true}
}

// Prepare ensures a clean exported tree_sha workspace with zero .git/.jj metadata.
func (p *DaggerProvider) Prepare(ctx context.Context, spec SandboxSpec) (*SandboxLease, error) {
	wsDir, managed, err := EnsureSafeWorkspace(ctx, p.engine, p.cfg, spec)
	if err != nil {
		return nil, err
	}
	modRef := strings.TrimSpace(spec.ImageOrModuleRef)
	if modRef == "" {
		modRef = "."
	}
	if strings.HasPrefix(modRef, "-") || strings.ContainsAny(modRef, "\x00\r\n") {
		if managed {
			_ = os.RemoveAll(wsDir)
		}
		return nil, fmt.Errorf("%w: invalid dagger module ref %q", domain.ErrInvalidInput, modRef)
	}

	lease := &SandboxLease{
		LeaseID:     domain.MustNewID(),
		Kind:        RunnerDagger,
		Environment: "dagger:" + modRef,
		CreatedAt:   time.Now().UTC(),
	}
	p.mu.Lock()
	p.leases[lease.LeaseID] = &daggerLeaseState{
		lease:        lease,
		workspaceDir: wsDir,
		managedDir:   managed,
		moduleRef:    modRef,
	}
	p.mu.Unlock()
	return lease, nil
}

// Execute invokes `dagger call` inside the clean snapshot directory, extracts BuildKit cache hit ratio,
// and blocks secret injection or outbound publish steps when TaintedOrigin is true.
func (p *DaggerProvider) Execute(ctx context.Context, lease *SandboxLease, spec SandboxSpec) (*ExecResult, error) {
	if lease == nil {
		return nil, fmt.Errorf("%w: nil sandbox lease", domain.ErrInvalidInput)
	}
	p.mu.Lock()
	state, ok := p.leases[lease.LeaseID]
	p.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%w: unknown dagger lease %s", domain.ErrNotFound, lease.LeaseID)
	}

	if spec.TaintedOrigin {
		for _, arg := range spec.Command {
			low := strings.ToLower(strings.TrimSpace(arg))
			if strings.HasPrefix(low, "--secret") || strings.Contains(low, "secret:") ||
				low == "publish" || low == "push" || strings.HasPrefix(low, "--token") {
				return nil, fmt.Errorf("%w: tainted session cannot pass secret flags or outbound publish args (%q) to dagger", domain.ErrTaintedForbidden, arg)
			}
		}
	}

	args := buildDaggerArgs(state.moduleRef, spec)
	timeout := spec.Timeout
	if timeout <= 0 {
		timeout = defaultDaggerTimeout
	}
	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(execCtx, p.bin, args...)
	cmd.Dir = state.workspaceDir
	cmd.Env = buildDaggerEnv(spec.EnvVars, spec.TaintedOrigin)

	var stdoutBuf, stderrBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf

	start := time.Now()
	runErr := cmd.Run()
	duration := time.Since(start)

	exitCode := 0
	timedOut := false
	if runErr != nil {
		if errors.Is(execCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			timedOut = true
			exitCode = 124
		} else {
			var exitErr *exec.ExitError
			if errors.As(runErr, &exitErr) {
				exitCode = exitErr.ExitCode()
			} else {
				return nil, fmt.Errorf("verify: execute dagger (%s): %w", p.bin, runErr)
			}
		}
	}

	stdoutSHA, stderrSHA, stdoutSize, stderrSize, artifacts, blobErr := PersistLogBlobs(ctx, p.blobs, stdoutBuf.Bytes(), stderrBuf.Bytes())
	if blobErr != nil {
		return nil, blobErr
	}
	if reportArts := collectWorkspaceReportArtifacts(ctx, p.blobs, state.workspaceDir); len(reportArts) > 0 {
		artifacts = append(artifacts, reportArts...)
	}

	p.mu.Lock()
	if cur, exists := p.leases[lease.LeaseID]; exists {
		cur.artifacts = artifacts
	}
	p.mu.Unlock()

	cacheHit := parseDaggerCacheHit(stdoutBuf.String(), stderrBuf.String())
	return &ExecResult{
		ExitCode:          exitCode,
		Duration:          duration,
		EnvironmentDigest: state.lease.Environment,
		DaggerCacheHit:    cacheHit,
		StdoutBlobSHA256:  stdoutSHA,
		StdoutSizeBytes:   stdoutSize,
		StderrBlobSHA256:  stderrSHA,
		StderrSizeBytes:   stderrSize,
		TimedOut:          timedOut,
	}, nil
}

func buildDaggerArgs(moduleRef string, spec SandboxSpec) []string {
	args := []string{"call", "--progress=plain", "--source=."}
	if moduleRef != "" && moduleRef != "." {
		args = []string{"call", "--progress=plain", "-m", moduleRef, "--source=."}
	}
	if len(spec.Command) == 0 {
		args = append(args, "test")
		return args
	}
	// If caller provided full `dagger ...` subcommand or bare `call` args, avoid double `call`.
	first := strings.TrimSpace(spec.Command[0])
	if first == "call" || first == "run" || first == "functions" {
		return append([]string(nil), spec.Command...)
	}
	return append(args, spec.Command...)
}

func buildDaggerEnv(raw map[string]string, tainted bool) []string {
	var env []string
	// Preserve minimal host PATH / HOME / TMPDIR for local dagger CLI execution without leaking secrets.
	for _, baseKey := range []string{"PATH", "HOME", "TMPDIR", "XDG_CACHE_HOME", "DOCKER_HOST", "CONTAINER_HOST"} {
		if tainted && isSensitiveEnvKey(baseKey) {
			continue
		}
		if v, ok := os.LookupEnv(baseKey); ok {
			env = append(env, baseKey+"="+v)
		}
	}
	env = append(env, "DAGGER_NO_NAG=1", "LC_ALL=C")
	filtered := FilterEnvVars(raw, tainted)
	for k, v := range filtered {
		env = append(env, k+"="+v)
	}
	if tainted {
		env = append(env, "VERSET_TAINTED_ORIGIN=1")
	}
	return env
}

func parseDaggerCacheHit(stdout, stderr string) *float64 {
	combined := stdout + "\n" + stderr
	if m := daggerHitRatioRe.FindStringSubmatch(combined); len(m) == 2 {
		if val, err := strconv.ParseFloat(m[1], 64); err == nil && val >= 0 && val <= 1 {
			return &val
		}
	}
	lines := strings.Split(combined, "\n")
	var cached, total int
	for _, line := range lines {
		m := daggerStepRe.FindStringSubmatch(line)
		if len(m) == 0 {
			continue
		}
		total++
		if strings.Contains(strings.ToUpper(line), "CACHED") {
			cached++
		}
	}
	if total == 0 {
		return nil
	}
	ratio := float64(cached) / float64(total)
	return &ratio
}

func (p *DaggerProvider) CollectArtifacts(ctx context.Context, lease *SandboxLease) ([]ArtifactBlob, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if lease == nil {
		return nil, fmt.Errorf("%w: nil sandbox lease", domain.ErrInvalidInput)
	}
	p.mu.Lock()
	state, ok := p.leases[lease.LeaseID]
	var out []ArtifactBlob
	if ok {
		out = append([]ArtifactBlob(nil), state.artifacts...)
	}
	p.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%w: unknown dagger lease %s", domain.ErrNotFound, lease.LeaseID)
	}
	return out, nil
}

func (p *DaggerProvider) Destroy(ctx context.Context, lease *SandboxLease) error {
	_ = ctx
	if lease == nil {
		return nil
	}
	p.mu.Lock()
	state, ok := p.leases[lease.LeaseID]
	if ok {
		delete(p.leases, lease.LeaseID)
	}
	p.mu.Unlock()
	if ok && state.managedDir && state.workspaceDir != "" {
		return os.RemoveAll(state.workspaceDir)
	}
	return nil
}
