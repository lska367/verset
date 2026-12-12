package verify

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/verset-dev/verset/internal/config"
	"github.com/verset-dev/verset/internal/domain"
	"github.com/verset-dev/verset/internal/vcs/jjengine"
)

const (
	defaultContainerImage   = "docker.io/library/golang:1.26-alpine"
	defaultContainerCPUs    = 2.0
	defaultContainerMemMB   = 1024
	defaultContainerTimeout = 10 * time.Minute
)

// ContainerOption configures RootlessContainerProvider.
type ContainerOption func(*RootlessContainerProvider)

// WithContainerBinary overrides the container CLI executable (`podman` or `docker`).
func WithContainerBinary(bin string) ContainerOption {
	return func(p *RootlessContainerProvider) {
		if strings.TrimSpace(bin) != "" {
			p.bin = strings.TrimSpace(bin)
		}
	}
}

// WithContainerEngine sets jjengine.Engine for automatic clean tree_sha snapshot exports.
func WithContainerEngine(engine jjengine.Engine) ContainerOption {
	return func(p *RootlessContainerProvider) {
		p.engine = engine
	}
}

// WithContainerConfig passes global Config so workspace safety guards can check $VERSET_DATA_DIR.
func WithContainerConfig(cfg *config.Config) ContainerOption {
	return func(p *RootlessContainerProvider) {
		p.cfg = cfg
	}
}

// WithContainerDefaultImage overrides the fallback OCI image when SandboxSpec.ImageOrModuleRef is empty.
func WithContainerDefaultImage(img string) ContainerOption {
	return func(p *RootlessContainerProvider) {
		if strings.TrimSpace(img) != "" {
			p.defaultImage = strings.TrimSpace(img)
		}
	}
}

// WithContainerReadOnlyCacheDir mounts an optional language dependency cache directory strictly read-only.
func WithContainerReadOnlyCacheDir(hostDir string) ContainerOption {
	return func(p *RootlessContainerProvider) {
		p.roCacheDir = strings.TrimSpace(hostDir)
	}
}

type containerLeaseState struct {
	lease        *SandboxLease
	workspaceDir string
	managedDir   bool
	image        string
	artifacts    []ArtifactBlob
}

// RootlessContainerProvider implements SandboxProvider using Rootless Podman or Docker CLI
// with strict rootfs, tmpfs, capability-drop, PID/memory/CPU, and default network=none isolation.
type RootlessContainerProvider struct {
	bin          string
	cfg          *config.Config
	blobs        domain.BlobStore
	engine       jjengine.Engine
	defaultImage string
	roCacheDir   string

	mu     sync.Mutex
	leases map[string]*containerLeaseState
}

var _ SandboxProvider = (*RootlessContainerProvider)(nil)

// NewRootlessContainerProvider constructs a hardened rootless container sandbox adapter.
func NewRootlessContainerProvider(blobs domain.BlobStore, opts ...ContainerOption) *RootlessContainerProvider {
	p := &RootlessContainerProvider{
		blobs:        blobs,
		defaultImage: defaultContainerImage,
		leases:       make(map[string]*containerLeaseState),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	if p.bin == "" {
		if resolved, err := exec.LookPath("podman"); err == nil {
			p.bin = resolved
		} else if resolved, err := exec.LookPath("docker"); err == nil {
			p.bin = resolved
		} else {
			p.bin = "podman"
		}
	}
	return p
}

func (p *RootlessContainerProvider) Kind() RunnerKind { return RunnerRootlessContainer }

func (p *RootlessContainerProvider) Capabilities() ProviderCapabilities {
	return ProviderCapabilities{}
}

// Prepare validates or exports the clean tree_sha workspace and allocates a SandboxLease.
func (p *RootlessContainerProvider) Prepare(ctx context.Context, spec SandboxSpec) (*SandboxLease, error) {
	if len(spec.Command) == 0 {
		return nil, fmt.Errorf("%w: sandbox command is required", domain.ErrInvalidInput)
	}
	wsDir, managed, err := EnsureSafeWorkspace(ctx, p.engine, p.cfg, spec)
	if err != nil {
		return nil, err
	}

	image := strings.TrimSpace(spec.ImageOrModuleRef)
	if image == "" {
		image = p.defaultImage
	}
	if strings.HasPrefix(image, "-") || strings.ContainsAny(image, "\x00\r\n") {
		if managed {
			_ = os.RemoveAll(wsDir)
		}
		return nil, fmt.Errorf("%w: invalid container image %q", domain.ErrInvalidInput, image)
	}

	lease := &SandboxLease{
		LeaseID:     domain.MustNewID(),
		Kind:        RunnerRootlessContainer,
		Environment: image,
		CreatedAt:   time.Now().UTC(),
	}
	p.mu.Lock()
	p.leases[lease.LeaseID] = &containerLeaseState{
		lease:        lease,
		workspaceDir: wsDir,
		managedDir:   managed,
		image:        image,
	}
	p.mu.Unlock()
	return lease, nil
}

// Execute runs spec inside a hardened rootless container and persists stdout/stderr into BlobStore.
func (p *RootlessContainerProvider) Execute(ctx context.Context, lease *SandboxLease, spec SandboxSpec) (*ExecResult, error) {
	if lease == nil {
		return nil, fmt.Errorf("%w: nil sandbox lease", domain.ErrInvalidInput)
	}
	p.mu.Lock()
	state, ok := p.leases[lease.LeaseID]
	p.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%w: unknown container lease %s", domain.ErrNotFound, lease.LeaseID)
	}
	if len(spec.Command) == 0 {
		return nil, fmt.Errorf("%w: sandbox command is required", domain.ErrInvalidInput)
	}

	args := p.buildHardenedArgs(state, spec)
	timeout := spec.Timeout
	if timeout <= 0 {
		timeout = defaultContainerTimeout
	}
	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(execCtx, p.bin, args...)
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
				return nil, fmt.Errorf("verify: execute container runtime (%s): %w", p.bin, runErr)
			}
		}
	}

	stdoutSHA, stderrSHA, stdoutSize, stderrSize, artifacts, blobErr := PersistLogBlobs(ctx, p.blobs, stdoutBuf.Bytes(), stderrBuf.Bytes())
	if blobErr != nil {
		return nil, blobErr
	}

	p.mu.Lock()
	if cur, exists := p.leases[lease.LeaseID]; exists {
		cur.artifacts = artifacts
	}
	p.mu.Unlock()

	return &ExecResult{
		ExitCode:          exitCode,
		Duration:          duration,
		EnvironmentDigest: state.image,
		StdoutBlobSHA256:  stdoutSHA,
		StdoutSizeBytes:   stdoutSize,
		StderrBlobSHA256:  stderrSHA,
		StderrSizeBytes:   stderrSize,
		TimedOut:          timedOut,
	}, nil
}

func (p *RootlessContainerProvider) buildHardenedArgs(state *containerLeaseState, spec SandboxSpec) []string {
	cpus := spec.CPUCores
	if cpus <= 0 {
		cpus = defaultContainerCPUs
	}
	memMB := spec.MemoryMB
	if memMB <= 0 {
		memMB = defaultContainerMemMB
	}

	effectiveNet := spec.NetworkMode
	if effectiveNet == "" || spec.TaintedOrigin || effectiveNet != NetworkAllowlistProxy {
		effectiveNet = NetworkNone
	}

	args := []string{
		"run",
		"--rm",
		"--read-only",
		"--tmpfs", "/tmp:rw,noexec,nosuid,size=512m",
		"--cap-drop=ALL",
		"--security-opt=no-new-privileges",
		"--pids-limit=256",
		fmt.Sprintf("--memory=%dm", memMB),
		fmt.Sprintf("--cpus=%.2f", cpus),
	}
	if effectiveNet == NetworkNone {
		args = append(args, "--network=none")
	}

	args = append(args, "-v", state.workspaceDir+":/workspace:rw", "-w", "/workspace")
	if p.roCacheDir != "" {
		cleanCache := filepath.Clean(p.roCacheDir)
		args = append(args, "-v", cleanCache+":/cache:ro")
	}

	filteredEnv := FilterEnvVars(spec.EnvVars, spec.TaintedOrigin)
	if _, hasHome := filteredEnv["HOME"]; !hasHome {
		filteredEnv["HOME"] = "/tmp"
	}
	if spec.TaintedOrigin {
		filteredEnv["VERSET_TAINTED_ORIGIN"] = "1"
	}

	keys := make([]string, 0, len(filteredEnv))
	for k := range filteredEnv {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "-e", k+"="+filteredEnv[k])
	}

	args = append(args, state.image)
	args = append(args, spec.Command...)
	return args
}

// CollectArtifacts returns content-addressed log and artifact references collected during Execute.
func (p *RootlessContainerProvider) CollectArtifacts(ctx context.Context, lease *SandboxLease) ([]ArtifactBlob, error) {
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
		return nil, fmt.Errorf("%w: unknown container lease %s", domain.ErrNotFound, lease.LeaseID)
	}
	return out, nil
}

// Destroy releases lease state and deletes any ephemeral exported tree snapshot directory.
func (p *RootlessContainerProvider) Destroy(ctx context.Context, lease *SandboxLease) error {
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
