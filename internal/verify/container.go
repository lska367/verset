package verify

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/lska367/verset/internal/config"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/vcs/jjengine"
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

// WithContainerProxyBindAddr overrides the bind address for ephemeral allowlist proxies (default "127.0.0.1:0").
func WithContainerProxyBindAddr(addr string) ContainerOption {
	return func(p *RootlessContainerProvider) {
		if strings.TrimSpace(addr) != "" {
			p.proxyBindAddr = strings.TrimSpace(addr)
		}
	}
}

// WithContainerProxyHost overrides the hostname advertised to containers in HTTP_PROXY/HTTPS_PROXY
// (e.g., "host.containers.internal" or "10.0.2.2" for rootless slirp4netns). Defaults to the bound proxy host.
func WithContainerProxyHost(host string) ContainerOption {
	return func(p *RootlessContainerProvider) {
		p.proxyAdvertiseHost = strings.TrimSpace(host)
	}
}

// WithContainerProxyNetwork overrides the container `--network=...` value used when an active
// allowlist proxy is running.
func WithContainerProxyNetwork(networkArg string) ContainerOption {
	return func(p *RootlessContainerProvider) {
		p.proxyNetwork = strings.TrimSpace(networkArg)
	}
}

// WithContainerProxyOptions appends custom EgressProxyOption values to ephemeral proxies.
func WithContainerProxyOptions(opts ...EgressProxyOption) ContainerOption {
	return func(p *RootlessContainerProvider) {
		p.proxyOpts = append(p.proxyOpts, opts...)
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
	bin                string
	cfg                *config.Config
	blobs              domain.BlobStore
	engine             jjengine.Engine
	defaultImage       string
	roCacheDir         string
	proxyBindAddr      string
	proxyAdvertiseHost string
	proxyNetwork       string
	proxyOpts          []EgressProxyOption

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

	var (
		activeProxy  *EgressAllowlistProxy
		proxyURL     string
		egressNotice string
	)
	if spec.NetworkMode == NetworkAllowlistProxy {
		switch {
		case spec.TaintedOrigin:
			// Sticky Lethal Trifecta downgrade: tainted sessions always fail closed with --network=none.
			egressNotice = "[verset] egress allowlist_proxy denied: tainted origin; enforced --network=none\n"
		case len(sanitizeAllowlist(spec.EgressAllowlist)) == 0:
			// Never omit --network=none when allowlist is empty: fail closed.
			egressNotice = "[verset] egress allowlist_proxy denied: empty egress allowlist; enforced --network=none\n"
		default:
			opts := make([]EgressProxyOption, 0, len(p.proxyOpts)+1)
			if p.proxyBindAddr != "" {
				opts = append(opts, WithEgressBindAddr(p.proxyBindAddr))
			}
			opts = append(opts, p.proxyOpts...)
			proxy, err := NewEgressAllowlistProxy(spec.EgressAllowlist, opts...)
			if err != nil {
				return nil, fmt.Errorf("verify: egress allowlist proxy unavailable (fail-closed): %w", err)
			}
			if err := proxy.Start(); err != nil {
				return nil, fmt.Errorf("verify: egress allowlist proxy unavailable (fail-closed): %w", err)
			}
			activeProxy = proxy
			defer func() { _ = activeProxy.Close() }()
			proxyURL = p.resolveContainerProxyURL(activeProxy)
		}
	}

	args := p.buildHardenedArgs(state, spec, proxyURL)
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

	if activeProxy != nil {
		_ = activeProxy.Close()
		if denied := activeProxy.DeniedCount(); denied > 0 {
			egressNotice += fmt.Sprintf("[verset] egress proxy denied %d request(s): %s\n", denied, strings.Join(activeProxy.DeniedTargets(), ", "))
		}
	}
	if egressNotice != "" {
		stderrBuf.WriteString(egressNotice)
	}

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
	if reportArts := collectWorkspaceReportArtifacts(ctx, p.blobs, state.workspaceDir); len(reportArts) > 0 {
		artifacts = append(artifacts, reportArts...)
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

func (p *RootlessContainerProvider) resolveContainerProxyURL(proxy *EgressAllowlistProxy) string {
	if proxy == nil {
		return ""
	}
	addr := proxy.Addr()
	if addr == "" {
		return ""
	}
	if p.proxyAdvertiseHost != "" {
		if _, port, err := net.SplitHostPort(addr); err == nil && port != "" {
			return "http://" + net.JoinHostPort(p.proxyAdvertiseHost, port)
		}
	}
	return proxy.ProxyURL()
}

func (p *RootlessContainerProvider) buildHardenedArgs(state *containerLeaseState, spec SandboxSpec, activeProxyURL string) []string {
	cpus := spec.CPUCores
	if cpus <= 0 {
		cpus = defaultContainerCPUs
	}
	memMB := spec.MemoryMB
	if memMB <= 0 {
		memMB = defaultContainerMemMB
	}

	// Fail-closed invariant: NEVER omit --network=none unless allowlist_proxy is explicitly
	// requested, the session is NOT tainted, allowlist is non-empty, AND an active proxy is running.
	proxyURL := strings.TrimSpace(activeProxyURL)
	effectiveNet := NetworkNone
	if spec.NetworkMode == NetworkAllowlistProxy &&
		!spec.TaintedOrigin &&
		len(sanitizeAllowlist(spec.EgressAllowlist)) > 0 &&
		proxyURL != "" {
		effectiveNet = NetworkAllowlistProxy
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
	} else {
		// Restrict container networking cleanly to reach the ephemeral host allowlist proxy.
		if p.proxyNetwork != "" {
			args = append(args, "--network="+p.proxyNetwork)
		} else if strings.Contains(strings.ToLower(filepath.Base(p.bin)), "docker") {
			args = append(args, "--add-host=host.docker.internal:host-gateway")
		} else {
			args = append(args, "--network=slirp4netns:allow_host_loopback=true")
		}
	}

	args = append(args, "-v", state.workspaceDir+":/workspace:rw", "-w", "/workspace")
	if p.roCacheDir != "" {
		cleanCache := filepath.Clean(p.roCacheDir)
		args = append(args, "-v", cleanCache+":/cache:ro")
	}

	filteredEnv := FilterEnvVars(spec.EnvVars, spec.TaintedOrigin)
	// Strip any caller-provided proxy variables so the sandbox cannot override Verset egress policy.
	for _, proxyKey := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "all_proxy", "no_proxy"} {
		delete(filteredEnv, proxyKey)
	}
	if _, hasHome := filteredEnv["HOME"]; !hasHome {
		filteredEnv["HOME"] = "/tmp"
	}
	if spec.TaintedOrigin {
		filteredEnv["VERSET_TAINTED_ORIGIN"] = "1"
	}
	if effectiveNet == NetworkAllowlistProxy {
		filteredEnv["HTTP_PROXY"] = proxyURL
		filteredEnv["HTTPS_PROXY"] = proxyURL
		filteredEnv["http_proxy"] = proxyURL
		filteredEnv["https_proxy"] = proxyURL
		filteredEnv["NO_PROXY"] = "localhost,127.0.0.1,::1"
		filteredEnv["no_proxy"] = "localhost,127.0.0.1,::1"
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
