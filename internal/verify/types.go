// Package verify implements Verset's unified verification plane abstractions, v0.1 runtime
// adapters (rootless_container, dagger, external_webhook), debounce & quota orchestration,
// taint-aware downgrades, and lightweight flaky-test detection.
package verify

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lska367/verset/internal/config"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/vcs/jjengine"
)

// RunnerKind mirrors verification_bundles.runner_kind canonical values for v0.1
// and reserves forward compatibility with Phase 2 microVM runners.
type RunnerKind string

const (
	RunnerRootlessContainer RunnerKind = "rootless_container"
	RunnerDagger            RunnerKind = "dagger"
	RunnerExternalWebhook   RunnerKind = "external_webhook"
)

// Valid reports whether k is a supported v0.1 runner kind.
func (k RunnerKind) Valid() bool {
	switch k {
	case RunnerRootlessContainer, RunnerDagger, RunnerExternalWebhook:
		return true
	default:
		return false
	}
}

// ToDomain converts verify.RunnerKind to domain.RunnerKind.
func (k RunnerKind) ToDomain() domain.RunnerKind {
	return domain.RunnerKind(k)
}

// NetworkMode governs sandbox outbound egress policy.
type NetworkMode string

const (
	NetworkNone           NetworkMode = "none"
	NetworkAllowlistProxy NetworkMode = "allowlist_proxy"
)

// Valid reports whether m is a supported sandbox network policy.
func (m NetworkMode) Valid() bool {
	return m == NetworkNone || m == NetworkAllowlistProxy
}

// ToDomain converts verify.NetworkMode to domain.NetworkPolicy.
func (m NetworkMode) ToDomain() domain.NetworkPolicy {
	if m == NetworkAllowlistProxy {
		return domain.NetworkPolicyAllowlistProxy
	}
	return domain.NetworkPolicyNone
}

// NetworkModeFromDomain converts domain.NetworkPolicy to verify.NetworkMode.
func NetworkModeFromDomain(p domain.NetworkPolicy) NetworkMode {
	if p == domain.NetworkPolicyAllowlistProxy {
		return NetworkAllowlistProxy
	}
	return NetworkNone
}

// ParseConfigEgressPolicy maps VERSET_VERIFY_EGRESS_POLICY strings ("deny_all", "none", "allowlist",
// "allowlist_proxy") into domain.NetworkPolicy, failing closed to domain.NetworkPolicyNone.
func ParseConfigEgressPolicy(raw string) domain.NetworkPolicy {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "allowlist", "allowlist_proxy":
		return domain.NetworkPolicyAllowlistProxy
	default:
		return domain.NetworkPolicyNone
	}
}

// SandboxSpec defines an isolated verification run against a clean exported tree_sha workspace.
type SandboxSpec struct {
	RunID            string            `json:"run_id"`
	RepoID           string            `json:"repo_id"`
	StackID          string            `json:"stack_id"`
	JJChangeID       string            `json:"jj_change_id"`
	RevisionID       string            `json:"revision_id"`
	TreeSHA          string            `json:"tree_sha"`
	WorkspaceDir     string            `json:"workspace_dir"`
	ImageOrModuleRef string            `json:"image_or_module_ref"`
	Command          []string          `json:"command"`
	EnvVars          map[string]string `json:"env_vars"`
	NetworkMode      NetworkMode       `json:"network_mode"`
	EgressAllowlist  []string          `json:"egress_allowlist,omitempty"`
	CPUCores         float64           `json:"cpu_cores"`
	MemoryMB         int               `json:"memory_mb"`
	Timeout          time.Duration     `json:"timeout"`
	TaintedOrigin    bool              `json:"tainted_origin"`
}

// ProviderCapabilities advertises runtime features supported by a SandboxProvider implementation.
type ProviderCapabilities struct {
	SupportsSnapshots    bool `json:"supports_snapshots"`
	SupportsHardwareIsol bool `json:"supports_hardware_isolation"`
	SupportsDaggerCache  bool `json:"supports_dagger_cache"`
	IsAsyncWebhook       bool `json:"is_async_webhook"`
}

// SandboxLease identifies an active prepared sandbox environment.
type SandboxLease struct {
	LeaseID     string     `json:"lease_id"`
	Kind        RunnerKind `json:"kind"`
	Environment string     `json:"environment_digest"`
	CreatedAt   time.Time  `json:"created_at"`
}

// ExecResult holds the execution metrics and content-addressed output blobs of one sandbox run.
type ExecResult struct {
	ExitCode          int           `json:"exit_code"`
	Duration          time.Duration `json:"duration"`
	EnvironmentDigest string        `json:"environment_digest"`
	DaggerCacheHit    *float64      `json:"dagger_cache_hit,omitempty"`
	StdoutBlobSHA256  string        `json:"stdout_blob_sha256"`
	StdoutSizeBytes   int64         `json:"stdout_size_bytes"`
	StderrBlobSHA256  string        `json:"stderr_blob_sha256"`
	StderrSizeBytes   int64         `json:"stderr_size_bytes"`
	ExternalRunURL    *string       `json:"external_run_url,omitempty"`
	TimedOut          bool          `json:"timed_out"`
}

// ArtifactBlob identifies one verification output blob produced by an execution lease.
type ArtifactBlob struct {
	Kind      string `json:"kind"` // stdout_log | stderr_log | junit_xml | coverage_lcov | screenshot | benchmark_json
	SHA256    string `json:"blob_sha256"`
	SizeBytes int64  `json:"size_bytes"`
	MimeType  string `json:"mime_type"`
}

// SandboxProvider is the core runtime abstraction shared across v0.1 adapters and Phase 2 microVMs.
type SandboxProvider interface {
	Kind() RunnerKind
	Capabilities() ProviderCapabilities
	Prepare(ctx context.Context, spec SandboxSpec) (*SandboxLease, error)
	Execute(ctx context.Context, lease *SandboxLease, spec SandboxSpec) (*ExecResult, error)
	CollectArtifacts(ctx context.Context, lease *SandboxLease) ([]ArtifactBlob, error)
	Destroy(ctx context.Context, lease *SandboxLease) error
}

// SnapshotRef captures Phase 2 Firecracker / Kata memory & disk snapshot references.
type SnapshotRef struct {
	SnapshotID   string `json:"snapshot_id"`
	StatePath    string `json:"snapshot_path"`
	MemFilePath  string `json:"mem_file_path"`
	RootfsDigest string `json:"rootfs_digest"`
}

// SnapshotCapableProvider is reserved for Phase 2 Firecracker / Kata microVM snapshot warm-start providers.
type SnapshotCapableProvider interface {
	SandboxProvider
	Pause(ctx context.Context, lease *SandboxLease) error
	CreateSnapshot(ctx context.Context, lease *SandboxLease, diff bool) (*SnapshotRef, error)
	LoadSnapshot(ctx context.Context, snap SnapshotRef, spec SandboxSpec) (*SandboxLease, error)
	Resume(ctx context.Context, lease *SandboxLease) error
}

// FailedTestDetail summarizes a failed test entry in BundlePayload.
type FailedTestDetail struct {
	Name    string `json:"name"`
	File    string `json:"file,omitempty"`
	Line    int    `json:"line,omitempty"`
	Message string `json:"message"`
}

// TestSummaryPayload aligns with 03-mcp-and-api-contracts.md §3.4.1 test_summary.
type TestSummaryPayload struct {
	Total             int                `json:"total"`
	Passed            int                `json:"passed"`
	Failed            int                `json:"failed"`
	Skipped           int                `json:"skipped"`
	AffectedSubset    bool               `json:"affected_subset_only"`
	FailedTests       []FailedTestDetail `json:"failed_tests,omitempty"`
}

// CoverageDeltaPayload aligns with §3.4.1 coverage_delta.
type CoverageDeltaPayload struct {
	Available     bool     `json:"available"`
	LinePctBefore *float64 `json:"line_pct_before"`
	LinePctAfter  *float64 `json:"line_pct_after"`
	DeltaPct      *float64 `json:"delta_pct"`
}

// StaticCheckResult represents a static analyzer status entry in §3.4.1.
type StaticCheckResult struct {
	Tool          string `json:"tool"`
	Status        string `json:"status"`
	FindingsCount int    `json:"findings_count"`
}

// FlakyReportPayload aligns with §3.4.1 flaky detection metadata.
type FlakyReportPayload struct {
	IsFlaky            bool     `json:"is_flaky"`
	FlakyConfidence    float64  `json:"flaky_confidence"`
	RetriedCount       int      `json:"retried_count"`
	FlakyTestNames     []string `json:"flaky_test_names,omitempty"`
	HistoricalPassRate *float64 `json:"historical_pass_rate"`
}

// BundleArtifactPayload represents one artifact entry in §3.4.1.
type BundleArtifactPayload struct {
	Kind      string `json:"kind"`
	SHA256    string `json:"blob_sha256"`
	SizeBytes int64  `json:"size_bytes"`
	MimeType  string `json:"mime_type"`
	URI       string `json:"uri"`
}

// BundlePayload implements the canonical VerificationBundle JSON Schema (03 §3.4.1),
// preserving nullable exit_code, duration_ms, started_at, and finished_at in pending state.
type BundlePayload struct {
	ID                  string                    `json:"id"`
	RepoID              string                    `json:"repo_id"`
	StackID             string                    `json:"stack_id"`
	JJChangeID          string                    `json:"jj_change_id"`
	RevisionID          string                    `json:"revision_id"`
	TreeSHA             string                    `json:"tree_sha"`
	IntentID            *string                   `json:"intent_id"`
	AgentRunID          *string                   `json:"agent_run_id"`
	RunnerKind          RunnerKind                `json:"runner_kind"`
	Status              domain.VerificationStatus `json:"status"`
	EnvironmentDigest   string                    `json:"environment_digest"`
	DaggerCacheHitRatio *float64                  `json:"dagger_cache_hit_ratio"`
	NetworkPolicy       NetworkMode               `json:"network_policy"`
	Command             []string                  `json:"command"`
	ExitCode            *int                      `json:"exit_code"`
	DurationMS          *int64                    `json:"duration_ms"`
	StartedAt           *string                   `json:"started_at"`
	FinishedAt          *string                   `json:"finished_at"`
	TestSummary         TestSummaryPayload        `json:"test_summary"`
	CoverageDelta       CoverageDeltaPayload      `json:"coverage_delta"`
	StaticChecks        []StaticCheckResult       `json:"static_checks,omitempty"`
	Flaky               FlakyReportPayload        `json:"flaky"`
	Artifacts           []BundleArtifactPayload        `json:"artifacts"`
	Diagnostics         []domain.DiagnosticAnnotation  `json:"diagnostics,omitempty"`
	CoverageReport      *domain.CoverageReport         `json:"coverage_report,omitempty"`
	AttestationFormat   domain.AttestationFormat       `json:"attestation_format"`
	AttestationBlobSHA  *string                        `json:"attestation_blob_sha256"`
}

// EnsureSafeWorkspace validates spec.WorkspaceDir or exports a clean snapshot of spec.TreeSHA
// strictly outside $VERSET_DATA_DIR with zero .git/ or .jj/ repository metadata.
func EnsureSafeWorkspace(ctx context.Context, engine jjengine.Engine, cfg *config.Config, spec SandboxSpec) (wsDir string, managed bool, err error) {
	if strings.TrimSpace(spec.WorkspaceDir) != "" {
		cleaned := filepath.Clean(spec.WorkspaceDir)
		info, statErr := os.Stat(cleaned)
		if statErr != nil || !info.IsDir() {
			return "", false, fmt.Errorf("%w: workspace directory %q missing or not a directory", domain.ErrInvalidInput, spec.WorkspaceDir)
		}
		if err := assertNoControlPlaneLeak(cleaned, cfg); err != nil {
			return "", false, err
		}
		return cleaned, false, nil
	}

	if engine == nil {
		return "", false, fmt.Errorf("%w: workspace_dir is empty and jjengine is not configured", domain.ErrInvalidInput)
	}
	if strings.TrimSpace(spec.RepoID) == "" || strings.TrimSpace(spec.TreeSHA) == "" {
		return "", false, fmt.Errorf("%w: repo_id and tree_sha are required to export sandbox tree", domain.ErrInvalidInput)
	}

	tmpDir, err := os.MkdirTemp("", "verset-verify-*")
	if err != nil {
		return "", false, fmt.Errorf("verify: create sandbox export dir: %w", err)
	}
	if err := engine.ExportTreeSnapshot(ctx, spec.RepoID, spec.TreeSHA, tmpDir); err != nil {
		_ = os.RemoveAll(tmpDir)
		return "", false, fmt.Errorf("verify: export clean tree snapshot: %w", err)
	}
	if err := assertNoControlPlaneLeak(tmpDir, cfg); err != nil {
		_ = os.RemoveAll(tmpDir)
		return "", false, err
	}
	return tmpDir, true, nil
}

func assertNoControlPlaneLeak(wsDir string, cfg *config.Config) error {
	absWS, err := filepath.Abs(wsDir)
	if err != nil {
		return fmt.Errorf("%w: invalid workspace path %q", domain.ErrInvalidInput, wsDir)
	}
	for _, forbiddenSub := range []string{".git", ".jj"} {
		if _, stErr := os.Stat(filepath.Join(absWS, forbiddenSub)); stErr == nil {
			return fmt.Errorf("%w: sandbox workspace %q must never contain %s metadata", domain.ErrPathDenied, absWS, forbiddenSub)
		}
	}
	if cfg != nil && strings.TrimSpace(cfg.DataDir) != "" {
		if absData, dErr := filepath.Abs(cfg.DataDir); dErr == nil {
			rel, rErr := filepath.Rel(absData, absWS)
			if rErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return fmt.Errorf("%w: sandbox workspace %q must not live inside VERSET_DATA_DIR (%q)", domain.ErrPathDenied, absWS, absData)
			}
		}
	}
	return nil
}

// FilterEnvVars strips control-plane/host loader variables unconditionally, and removes
// credential/secret-bearing variables whenever tainted is true.
func FilterEnvVars(raw map[string]string, tainted bool) map[string]string {
	out := make(map[string]string)
	for k, v := range raw {
		key := strings.TrimSpace(k)
		if key == "" || strings.ContainsAny(key, "=\x00\r\n") || strings.ContainsRune(v, 0) {
			continue
		}
		upper := strings.ToUpper(key)
		if isAlwaysBlockedEnv(upper) {
			continue
		}
		if tainted && isSensitiveEnvKey(upper) {
			continue
		}
		out[key] = v
	}
	return out
}

func isAlwaysBlockedEnv(upper string) bool {
	if strings.HasPrefix(upper, "VERSET_") ||
		strings.HasPrefix(upper, "LD_") ||
		strings.HasPrefix(upper, "DYLD_") ||
		strings.HasPrefix(upper, "GIT_") ||
		strings.HasPrefix(upper, "JJ_") {
		return true
	}
	switch upper {
	case "BASH_ENV", "ENV", "CDPATH", "IFS":
		return true
	default:
		return false
	}
}

func isSensitiveEnvKey(upper string) bool {
	for _, needle := range []string{"SECRET", "TOKEN", "PASSWORD", "PASSWD", "CREDENTIAL", "PRIVATE_KEY", "API_KEY", "ACCESS_KEY", "AUTH"} {
		if strings.Contains(upper, needle) {
			return true
		}
	}
	for _, prefix := range []string{"AWS_", "GCP_", "GOOGLE_", "AZURE_", "GITHUB_", "GITLAB_", "NPM_", "PYPI_", "DOCKER_", "SSH_", "DAGGER_CLOUD"} {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	return false
}

// PersistLogBlobs writes stdout & stderr buffers to content-addressed BlobStore.
func PersistLogBlobs(ctx context.Context, blobs domain.BlobStore, stdout, stderr []byte) (stdoutSHA, stderrSHA string, outSize, errSize int64, artifacts []ArtifactBlob, err error) {
	if blobs == nil {
		return "", "", 0, 0, nil, fmt.Errorf("%w: blob store is required", domain.ErrInvalidInput)
	}
	stdoutSHA, outSize, err = blobs.PutBlob(ctx, bytes.NewReader(stdout))
	if err != nil {
		return "", "", 0, 0, nil, fmt.Errorf("verify: persist stdout blob: %w", err)
	}
	stderrSHA, errSize, err = blobs.PutBlob(ctx, bytes.NewReader(stderr))
	if err != nil {
		return "", "", 0, 0, nil, fmt.Errorf("verify: persist stderr blob: %w", err)
	}
	artifacts = []ArtifactBlob{
		{Kind: "stdout_log", SHA256: stdoutSHA, SizeBytes: outSize, MimeType: "text/plain; charset=utf-8"},
		{Kind: "stderr_log", SHA256: stderrSHA, SizeBytes: errSize, MimeType: "text/plain; charset=utf-8"},
	}
	return stdoutSHA, stderrSHA, outSize, errSize, artifacts, nil
}
