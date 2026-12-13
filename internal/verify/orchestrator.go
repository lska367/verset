package verify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/config"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/vcs/jjengine"
)

const (
	defaultDebounceWindowSec = 20
	defaultSandboxTimeout    = 10 * time.Minute
)

// TriggerRequest triggers or coalesces a verification run for a specific ChangeRevision.
type TriggerRequest struct {
	RepoID              string
	StackID             string
	JJChangeID          string
	RevisionID          string
	IntentID            *string
	AgentRunID          *string
	RunnerKind          RunnerKind
	TargetSuite         string
	Command             []string
	ImageOrModuleRef    string
	EnvVars             map[string]string
	NetworkMode         NetworkMode
	EgressAllowlist     []string
	CPUCores            float64
	MemoryMB            int
	Timeout             time.Duration
	WorkspaceDir        string // Optional pre-exported clean workspace; defaults to jjengine.ExportTreeSnapshot.
	TriggeredByUserID      *string
	TriggeredByAgentID     *string
	TriggeredByTokenID     string
	MaxConcurrentSandboxes int
	Claims                 *domain.TokenClaims
	TaintedOrigin       bool
	Async               bool
	AutoRetryFlaky      bool
	ForceBypassDebounce bool
	AffectedPathsOnly   bool
	ClientIP            string
	RequestID           string
}

// TriggerResult summarizes either a newly queued/completed bundle or a debounced hit.
type TriggerResult struct {
	BundleID            string                    `json:"bundle_id"`
	Status              domain.VerificationStatus `json:"status"`
	RunnerKind          RunnerKind                `json:"runner_kind"`
	TreeSHA             string                    `json:"tree_sha"`
	CoalescedByDebounce bool                      `json:"coalesced_by_debounce"`
	RemainingRuns       int                       `json:"remaining_runs"`
	Bundle              *domain.VerificationBundle `json:"bundle,omitempty"`
}

// IngestArtifactInput allows external CI callbacks to upload inline artifacts alongside results.
type IngestArtifactInput struct {
	Kind     string
	MimeType string
	Content  []byte
	URI      string
}

// IngestRequest updates an external or pending VerificationBundle from a signed CI callback.
type IngestRequest struct {
	BundleID          string
	CallbackToken     string
	Status            domain.VerificationStatus
	EnvironmentDigest string
	ExitCode          *int
	DurationMS        *int64
	TestsTotal        int
	TestsPassed       int
	TestsFailed       int
	TestsSkipped      int
	CoverageDeltaPct  *float64
	FailedTests       []FailedTestDetail
	StaticChecks      []StaticCheckResult
	FlakyTestNames    []string
	Stdout            []byte
	Stderr            []byte
	Artifacts         []IngestArtifactInput
	SARIFJSON         json.RawMessage
	CoberturaXML      string
	Diagnostics       []domain.DiagnosticAnnotation
	CoverageReport    *domain.CoverageReport
	ExternalRunURL    *string
	StartedAt         *string
	FinishedAt        *string
}

// IngestPayload is an alias for IngestRequest for callers using payload naming.
type IngestPayload = IngestRequest

// OrchestratorConfig configures verification defaults, webhook wiring, cryptographic attestation,
// and concurrent sandbox quota enforcement.
type OrchestratorConfig struct {
	DefaultRunner          string
	DefaultEgressPolicy    domain.NetworkPolicy
	DefaultEgressAllowlist []string
	BaseURL                string
	DefaultWebhookURL      string
	WebhookSecret          string
	AttestationSigner      *AttestationSigner
	QuotaStore             domain.QuotaStore
}

// OrchestratorOption configures Orchestrator dependencies.
type OrchestratorOption func(*Orchestrator)

// WithOrchestratorConfig applies structured OrchestratorConfig overrides.
func WithOrchestratorConfig(oc OrchestratorConfig) OrchestratorOption {
	return func(o *Orchestrator) {
		if strings.TrimSpace(oc.DefaultRunner) != "" {
			o.defaultRunner = strings.TrimSpace(oc.DefaultRunner)
		}
		if oc.DefaultEgressPolicy != "" {
			o.defaultEgressPolicy = oc.DefaultEgressPolicy
		}
		if len(oc.DefaultEgressAllowlist) > 0 {
			o.defaultEgressAllowlist = append([]string(nil), oc.DefaultEgressAllowlist...)
		}
		if strings.TrimSpace(oc.BaseURL) != "" {
			o.baseURL = strings.TrimRight(strings.TrimSpace(oc.BaseURL), "/")
		}
		if strings.TrimSpace(oc.DefaultWebhookURL) != "" {
			o.defaultWebhookURL = strings.TrimSpace(oc.DefaultWebhookURL)
		}
		if strings.TrimSpace(oc.WebhookSecret) != "" {
			o.webhookSecret = strings.TrimSpace(oc.WebhookSecret)
		}
		if oc.AttestationSigner != nil {
			o.signer = oc.AttestationSigner
		}
		if oc.QuotaStore != nil {
			o.quotaStore = oc.QuotaStore
		}
	}
}

// WithDefaultRunner overrides the default runner when TriggerRequest.RunnerKind is empty.
func WithDefaultRunner(runner RunnerKind) OrchestratorOption {
	return func(o *Orchestrator) {
		if strings.TrimSpace(string(runner)) != "" {
			o.defaultRunner = strings.TrimSpace(string(runner))
		}
	}
}

// WithDefaultEgressPolicy overrides the default egress policy and optional allowlist.
func WithDefaultEgressPolicy(policy domain.NetworkPolicy, allowlist []string) OrchestratorOption {
	return func(o *Orchestrator) {
		if policy != "" {
			o.defaultEgressPolicy = policy
		}
		if allowlist != nil {
			o.defaultEgressAllowlist = append([]string(nil), allowlist...)
		}
	}
}

// WithBaseURL configures the control-plane base URL used for external webhook callbacks.
func WithBaseURL(baseURL string) OrchestratorOption {
	return func(o *Orchestrator) {
		o.baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	}
}

// WithWebhookConfig sets the default external webhook endpoint URL and persistent signing secret.
func WithWebhookConfig(defaultURL, secret string) OrchestratorOption {
	return func(o *Orchestrator) {
		if strings.TrimSpace(defaultURL) != "" {
			o.defaultWebhookURL = strings.TrimSpace(defaultURL)
		}
		if strings.TrimSpace(secret) != "" {
			o.webhookSecret = strings.TrimSpace(secret)
		}
	}
}

// WithAttestationSigner wires an Ed25519 in-toto DSSE v1 signer for automatic bundle attestation.
func WithAttestationSigner(signer *AttestationSigner) OrchestratorOption {
	return func(o *Orchestrator) {
		o.signer = signer
	}
}

// WithQuotaStore wires a domain.QuotaStore for max_concurrent_sandboxes enforcement.
func WithQuotaStore(qs domain.QuotaStore) OrchestratorOption {
	return func(o *Orchestrator) {
		o.quotaStore = qs
	}
}

// WithTokenService wires *auth.TokenService for capability token refresh, taint, and quota checks.
func WithTokenService(tokens *auth.TokenService) OrchestratorOption {
	return func(o *Orchestrator) {
		o.tokens = tokens
	}
}

// WithFlakyDetector overrides the default FlakyDetector.
func WithFlakyDetector(detector *FlakyDetector) OrchestratorOption {
	return func(o *Orchestrator) {
		if detector != nil {
			o.flaky = detector
		}
	}
}

// WithClock overrides current UTC time generation (useful for debounce unit tests).
func WithClock(fn func() time.Time) OrchestratorOption {
	return func(o *Orchestrator) {
		if fn != nil {
			o.nowFn = fn
		}
	}
}

// Orchestrator coordinates verification triggers, 20-second debounce, quota enforcement,
// taint downgrade/blocking, sandbox adapter execution, flaky analysis, attestation signing, and callback ingestion.
type Orchestrator struct {
	cfg                    *config.Config
	store                  domain.Store
	quotaStore             domain.QuotaStore
	blobs                  domain.BlobStore
	engine                 jjengine.Engine
	tokens                 *auth.TokenService
	flaky                  *FlakyDetector
	signer                 *AttestationSigner
	defaultRunner          string
	defaultEgressPolicy    domain.NetworkPolicy
	defaultEgressAllowlist []string
	baseURL                string
	defaultWebhookURL      string
	webhookSecret          string
	providers              map[RunnerKind]SandboxProvider
	webhook                *ExternalWebhookProvider
	nowFn                  func() time.Time

	wg sync.WaitGroup
}

// NewOrchestrator constructs a verification Orchestrator with registered SandboxProviders.
// When providers is nil, default rootless_container, dagger, and external_webhook adapters are registered.
func NewOrchestrator(
	cfg *config.Config,
	store domain.Store,
	blobs domain.BlobStore,
	engine jjengine.Engine,
	providers map[RunnerKind]SandboxProvider,
	opts ...OrchestratorOption,
) *Orchestrator {
	o := &Orchestrator{
		cfg:                 cfg,
		store:               store,
		blobs:               blobs,
		engine:              engine,
		flaky:               NewFlakyDetector(defaultFlakyLookback),
		defaultEgressPolicy: domain.NetworkPolicyNone,
		providers:           make(map[RunnerKind]SandboxProvider),
		nowFn:               func() time.Time { return time.Now().UTC() },
	}
	if cfg != nil {
		o.defaultRunner = strings.TrimSpace(cfg.VerifyRunner)
		o.defaultEgressPolicy = ParseConfigEgressPolicy(cfg.VerifyEgressPolicy)
		if len(cfg.VerifyEgressAllowlist) > 0 {
			o.defaultEgressAllowlist = append([]string(nil), cfg.VerifyEgressAllowlist...)
		}
		o.baseURL = strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
		o.defaultWebhookURL = strings.TrimSpace(cfg.VerifyWebhookURL)
		o.webhookSecret = strings.TrimSpace(cfg.VerifyWebhookSecret)
	}
	for _, opt := range opts {
		if opt != nil {
			opt(o)
		}
	}
	if o.quotaStore == nil && store != nil {
		if qs, ok := store.(domain.QuotaStore); ok {
			o.quotaStore = qs
		}
	}
	if len(providers) == 0 {
		o.providers[RunnerRootlessContainer] = NewRootlessContainerProvider(blobs, WithContainerEngine(engine), WithContainerConfig(cfg))
		o.providers[RunnerDagger] = NewDaggerProvider(blobs, WithDaggerEngine(engine), WithDaggerConfig(cfg))
		var whOpts []WebhookOption
		if o.defaultWebhookURL != "" {
			whOpts = append(whOpts, WithWebhookURL(o.defaultWebhookURL))
		}
		if o.baseURL != "" {
			whOpts = append(whOpts, WithCallbackBaseURL(o.baseURL))
		}
		if o.webhookSecret != "" {
			whOpts = append(whOpts, WithWebhookSecret(o.webhookSecret))
		}
		wh := NewExternalWebhookProvider(blobs, whOpts...)
		o.providers[RunnerExternalWebhook] = wh
		o.webhook = wh
	} else {
		for k, p := range providers {
			if p == nil {
				continue
			}
			o.providers[k] = p
			if wh, ok := p.(*ExternalWebhookProvider); ok {
				wh.setDefaultsIfEmpty(o.baseURL, o.defaultWebhookURL)
				o.webhook = wh
			}
		}
	}
	return o
}

// AttestationSigner returns the configured in-toto DSSE signer, or nil if attestation signing is disabled.
func (o *Orchestrator) AttestationSigner() *AttestationSigner {
	return o.signer
}

// Provider returns the registered SandboxProvider for kind, if present.
func (o *Orchestrator) Provider(kind RunnerKind) (SandboxProvider, bool) {
	p, ok := o.providers[kind]
	return p, ok
}

// VerifyCallbackToken checks an external webhook callback token without consuming it.
func (o *Orchestrator) VerifyCallbackToken(bundleID, token string) bool {
	if o.webhook == nil {
		return false
	}
	return o.webhook.VerifyCallbackToken(bundleID, token)
}

// Trigger enforces capability authorization, taint rules, 20-second debounce, and quota,
// creates a pending VerificationBundle, and executes via the selected SandboxProvider.
func (o *Orchestrator) Trigger(ctx context.Context, req TriggerRequest) (*TriggerResult, error) {
	if o.store == nil || o.blobs == nil {
		return nil, fmt.Errorf("%w: orchestrator requires store and blob store", domain.ErrInvalidInput)
	}
	if !domain.ValidateUUIDv7(req.StackID) || strings.TrimSpace(req.JJChangeID) == "" {
		return nil, fmt.Errorf("%w: valid stack_id and jj_change_id are required", domain.ErrInvalidInput)
	}

	runnerKind := req.RunnerKind
	if runnerKind == "" {
		if dr := strings.TrimSpace(o.defaultRunner); dr != "" {
			runnerKind = RunnerKind(dr)
		} else {
			runnerKind = RunnerRootlessContainer
		}
	}
	if !runnerKind.Valid() {
		return nil, fmt.Errorf("%w: invalid runner_kind %q", domain.ErrInvalidInput, runnerKind)
	}
	provider, ok := o.providers[runnerKind]
	if !ok || provider == nil {
		return nil, fmt.Errorf("%w: no sandbox provider registered for %q", domain.ErrNotFound, runnerKind)
	}

	targetSuite := strings.TrimSpace(req.TargetSuite)
	if targetSuite == "" {
		targetSuite = "default"
	}

	stack, err := o.store.GetStackByID(ctx, req.StackID)
	if err != nil {
		return nil, err
	}
	if req.RepoID != "" && stack.RepoID != req.RepoID {
		return nil, fmt.Errorf("%w: stack %s does not belong to repo %s", domain.ErrForbidden, stack.ID, req.RepoID)
	}
	repo, err := o.store.GetRepositoryByID(ctx, stack.RepoID)
	if err != nil {
		return nil, err
	}
	policy, err := repo.Policy()
	if err != nil {
		return nil, err
	}
	change, err := o.store.GetChangeByJJID(ctx, stack.RepoID, req.JJChangeID)
	if err != nil {
		return nil, err
	}
	if change.StackID != stack.ID {
		return nil, fmt.Errorf("%w: jj_change_id %q does not belong to stack %s", domain.ErrInvalidInput, req.JJChangeID, stack.ID)
	}

	revID := strings.TrimSpace(req.RevisionID)
	if revID == "" {
		if change.CurrentRevisionID == nil || *change.CurrentRevisionID == "" {
			return nil, fmt.Errorf("%w: change %s has no active revision", domain.ErrInvalidInput, change.ID)
		}
		revID = *change.CurrentRevisionID
	}
	rev, err := o.store.GetChangeRevisionByID(ctx, revID)
	if err != nil {
		return nil, err
	}
	if rev.ChangeID != change.ID {
		return nil, fmt.Errorf("%w: revision %s does not belong to change %s", domain.ErrInvalidInput, revID, change.ID)
	}

	tokenID := strings.TrimSpace(req.TriggeredByTokenID)
	if tokenID == "" && req.Claims != nil {
		tokenID = strings.TrimSpace(req.Claims.TokenID)
	}
	var tokRec *domain.CapabilityToken
	if tokenID != "" {
		if loaded, tErr := o.store.GetTokenByID(ctx, tokenID); tErr == nil && loaded != nil {
			tokRec = loaded
		}
	}

	tainted := req.TaintedOrigin || change.TaintedOrigin || rev.TaintedOrigin || (req.Claims != nil && req.Claims.IsTainted())
	netMode := req.NetworkMode
	if netMode == "" {
		netMode = NetworkModeFromDomain(o.defaultEgressPolicy)
		// If default policy was allowlist_proxy and DB token is already tainted, downgrade cleanly before auth.
		if tokRec != nil && tokRec.TaintState.IsTainted() {
			tainted = true
		}
	}
	if tainted || netMode != NetworkAllowlistProxy {
		netMode = NetworkNone
	}

	allowlist := sanitizeAllowlist(req.EgressAllowlist)
	if len(allowlist) == 0 {
		allowlist = sanitizeAllowlist(o.defaultEgressAllowlist)
	}
	if tainted {
		allowlist = nil
	}
	if netMode == NetworkAllowlistProxy && len(allowlist) == 0 {
		// Fail closed when allowlist_proxy is selected without any allowlist rules.
		netMode = NetworkNone
	}

	if req.Claims != nil {
		if o.tokens != nil {
			authErr := o.tokens.AuthorizeToolOrAction(ctx, req.Claims, auth.ActionAuthRequest{
				Action:       auth.ActionTriggerVerification,
				TargetRepoID: stack.RepoID,
				RunnerKind:   runnerKind.ToDomain(),
				NetworkMode:  netMode.ToDomain(),
				ClientIP:     req.ClientIP,
				RequestID:    req.RequestID,
			})
			tainted = tainted || req.Claims.IsTainted()
			if authErr != nil {
				if !errors.Is(authErr, domain.ErrBudgetExceeded) && !errors.Is(authErr, domain.ErrQuotaSandboxExceeded) {
					return nil, authErr
				}
				if coalesced, ok := o.tryCoalesce(ctx, req.Claims, change, rev, stack, targetSuite, req.ForceBypassDebounce, policy.DebounceWindowSec); ok {
					return coalesced, nil
				}
				return nil, authErr
			}
		} else {
			if tainted && runnerKind == RunnerExternalWebhook {
				o.recordTaintBlockedAudit(ctx, stack.RepoID, req)
				return nil, fmt.Errorf("%w: external_webhook is forbidden on tainted sessions", domain.ErrTaintedForbidden)
			}
			if rem := o.remainingRuns(ctx, req.Claims); rem <= 0 {
				if coalesced, ok := o.tryCoalesce(ctx, req.Claims, change, rev, stack, targetSuite, req.ForceBypassDebounce, policy.DebounceWindowSec); ok {
					return coalesced, nil
				}
				return nil, fmt.Errorf("%w: verification run quota exhausted", domain.ErrBudgetExceeded)
			}
		}
	} else if tainted && runnerKind == RunnerExternalWebhook {
		o.recordTaintBlockedAudit(ctx, stack.RepoID, req)
		return nil, fmt.Errorf("%w: external_webhook is forbidden on tainted sessions", domain.ErrTaintedForbidden)
	}

	if tainted {
		netMode = NetworkNone
		allowlist = nil
	}

	if coalesced, ok := o.tryCoalesce(ctx, req.Claims, change, rev, stack, targetSuite, req.ForceBypassDebounce, policy.DebounceWindowSec); ok {
		return coalesced, nil
	}

	// Enforce concurrent sandbox limit when configured on request or capability token.
	maxConcurrent := req.MaxConcurrentSandboxes
	if maxConcurrent <= 0 && tokRec != nil && tokRec.MaxConcurrentSandboxes > 0 {
		maxConcurrent = tokRec.MaxConcurrentSandboxes
	}
	if tokenID != "" && maxConcurrent > 0 && o.quotaStore != nil {
		active, qErr := o.quotaStore.CountActiveVerificationsForToken(ctx, tokenID)
		if qErr != nil {
			return nil, qErr
		}
		if active >= maxConcurrent {
			o.recordSandboxQuotaAudit(ctx, stack.RepoID, tokenID, req, active, maxConcurrent)
			return nil, fmt.Errorf("%w: token %s already has %d/%d active sandboxes", domain.ErrQuotaSandboxExceeded, tokenID, active, maxConcurrent)
		}
	}

	cmd := append([]string(nil), req.Command...)
	if len(cmd) == 0 {
		cmd = []string{"verset-verify", "--suite=" + targetSuite}
	}
	summaryJSON, _ := json.Marshal(BundleSummaryMeta{
		TargetSuite:       targetSuite,
		AffectedPathsOnly: req.AffectedPathsOnly,
	})
	nowStr := domain.FormatUTC(o.nowFn())
	intentID := req.IntentID
	if intentID == nil {
		intentID = stack.IntentID
	}
	userID := req.TriggeredByUserID
	agentID := req.TriggeredByAgentID
	if req.Claims != nil {
		if userID == nil && req.Claims.OperatorID != "" {
			u := req.Claims.OperatorID
			userID = &u
		}
		if agentID == nil && req.Claims.AgentIdentityID != "" {
			a := req.Claims.AgentIdentityID
			agentID = &a
		}
	}

	bundleID := domain.MustNewID()
	bundle := &domain.VerificationBundle{
		ID:                 bundleID,
		RepoID:             stack.RepoID,
		StackID:            stack.ID,
		ChangeID:           change.ID,
		ChangeRevisionID:   rev.ID,
		IntentID:           intentID,
		AgentRunID:         req.AgentRunID,
		CommitSHA:          rev.CommitSHA,
		TreeSHA:            rev.TreeSHA,
		RunnerKind:         runnerKind.ToDomain(),
		Status:             domain.VerificationPending,
		TriggeredByUserID:  userID,
		TriggeredByAgentID: agentID,
		TriggeredByTokenID: nonEmptyPtr(tokenID),
		EnvironmentDigest:  "pending",
		NetworkPolicy:      netMode.ToDomain(),
		Command:            cmd,
		FlakyTests:         []string{},
		SASTSummaryJSON:    string(summaryJSON),
		Artifacts:          []domain.VerificationArtifact{},
		AttestationFormat:  domain.AttestationNone,
		CreatedAt:          nowStr,
		UpdatedAt:          nowStr,
	}
	if err := o.store.CreateVerificationBundle(ctx, bundle); err != nil {
		return nil, err
	}

	o.appendTriggerAudit(ctx, stack.RepoID, bundleID, userID, agentID, tokenID, runnerKind, req, targetSuite)

	spec := SandboxSpec{
		RunID:            bundleID,
		RepoID:           stack.RepoID,
		StackID:          stack.ID,
		JJChangeID:       change.JJChangeID,
		RevisionID:       rev.ID,
		TreeSHA:          rev.TreeSHA,
		WorkspaceDir:     req.WorkspaceDir,
		ImageOrModuleRef: req.ImageOrModuleRef,
		Command:          cmd,
		EnvVars:          req.EnvVars,
		NetworkMode:      netMode,
		EgressAllowlist:  allowlist,
		CPUCores:         req.CPUCores,
		MemoryMB:         req.MemoryMB,
		Timeout:          req.Timeout,
		TaintedOrigin:    tainted,
	}

	if req.Async {
		asyncBundle := cloneVerificationBundle(bundle)
		returnBundle := cloneVerificationBundle(bundle)
		asyncSpec := cloneSandboxSpec(spec)
		remaining := o.remainingRuns(ctx, req.Claims)

		o.wg.Add(1)
		go func() {
			defer o.wg.Done()
			execCtx, cancel := context.WithTimeout(context.Background(), resolveExecTimeout(asyncSpec.Timeout))
			defer cancel()
			_, _ = o.runProviderLifecycle(execCtx, provider, asyncBundle, asyncSpec, targetSuite, req.AffectedPathsOnly, req.AutoRetryFlaky)
		}()
		return &TriggerResult{
			BundleID:            returnBundle.ID,
			Status:              returnBundle.Status,
			RunnerKind:          runnerKind,
			TreeSHA:             returnBundle.TreeSHA,
			CoalescedByDebounce: false,
			RemainingRuns:       remaining,
			Bundle:              returnBundle,
		}, nil
	}

	updated, execErr := o.runProviderLifecycle(ctx, provider, bundle, spec, targetSuite, req.AffectedPathsOnly, req.AutoRetryFlaky)
	if execErr != nil {
		return &TriggerResult{
			BundleID:      bundle.ID,
			Status:        bundle.Status,
			RunnerKind:    runnerKind,
			TreeSHA:       bundle.TreeSHA,
			RemainingRuns: o.remainingRuns(ctx, req.Claims),
			Bundle:        bundle,
		}, execErr
	}
	return &TriggerResult{
		BundleID:            updated.ID,
		Status:              updated.Status,
		RunnerKind:          runnerKind,
		TreeSHA:             updated.TreeSHA,
		CoalescedByDebounce: false,
		RemainingRuns:       o.remainingRuns(ctx, req.Claims),
		Bundle:              updated,
	}, nil
}

func (o *Orchestrator) runProviderLifecycle(
	ctx context.Context,
	provider SandboxProvider,
	bundle *domain.VerificationBundle,
	spec SandboxSpec,
	targetSuite string,
	affectedPathsOnly bool,
	autoRetryFlaky bool,
) (*domain.VerificationBundle, error) {
	started := o.nowFn()
	startedStr := domain.FormatUTC(started)

	lease, err := provider.Prepare(ctx, spec)
	if err != nil {
		o.markBundleInfraFailed(ctx, bundle, targetSuite, affectedPathsOnly, startedStr, err)
		return bundle, err
	}
	defer func() { _ = provider.Destroy(context.Background(), lease) }()

	// External webhooks return asynchronously via IngestBundle; keep bundle pending cleanly.
	if provider.Capabilities().IsAsyncWebhook {
		res, execErr := provider.Execute(ctx, lease, spec)
		if execErr != nil {
			o.markBundleInfraFailed(ctx, bundle, targetSuite, affectedPathsOnly, startedStr, execErr)
			return bundle, execErr
		}
		bundle.StartedAt = &startedStr
		bundle.EnvironmentDigest = res.EnvironmentDigest
		bundle.ExternalRunURL = res.ExternalRunURL
		bundle.StdoutBlobSHA256 = nonEmptyPtr(res.StdoutBlobSHA256)
		bundle.StdoutSizeBytes = res.StdoutSizeBytes
		bundle.StderrBlobSHA256 = nonEmptyPtr(res.StderrBlobSHA256)
		bundle.StderrSizeBytes = res.StderrSizeBytes
		bundle.UpdatedAt = domain.FormatUTC(o.nowFn())
		if uErr := o.store.UpdateVerificationBundleStatus(ctx, bundle); uErr != nil {
			return bundle, uErr
		}
		return bundle, nil
	}

	res, execErr := provider.Execute(ctx, lease, spec)
	if execErr != nil {
		o.markBundleInfraFailed(ctx, bundle, targetSuite, affectedPathsOnly, startedStr, execErr)
		return bundle, execErr
	}

	retried := 0
	if autoRetryFlaky && res.ExitCode != 0 && !res.TimedOut {
		retried = 1
		retryRes, retryErr := provider.Execute(ctx, lease, spec)
		if retryErr == nil {
			res = retryRes
		}
	}

	collected, _ := provider.CollectArtifacts(ctx, lease)
	finished := o.nowFn()
	finishedStr := domain.FormatUTC(finished)
	durMS := finished.Sub(started).Milliseconds()
	if durMS < 0 {
		durMS = 0
	}

	passed := res.ExitCode == 0 && !res.TimedOut
	assess := o.flaky.Evaluate(
		ctx,
		o.store,
		bundle.RepoID,
		bundle.ID,
		bundle.ChangeID,
		bundle.TreeSHA,
		targetSuite,
		passed,
		retried,
		nil,
	)

	var domainArtifacts []domain.VerificationArtifact
	for _, a := range collected {
		domainArtifacts = append(domainArtifacts, domain.VerificationArtifact{
			Kind:       a.Kind,
			BlobSHA256: a.SHA256,
			SizeBytes:  a.SizeBytes,
			MimeType:   a.MimeType,
			URI:        "verset://blobs/sha256/" + a.SHA256,
		})
	}
	if domainArtifacts == nil {
		domainArtifacts = []domain.VerificationArtifact{}
	}

	parsedDiags, parsedCov := o.parseReportArtifacts(ctx, collected)
	staticChecks := SummarizeDiagnosticsAsStaticChecks(parsedDiags)
	covDeltaPayload, covDeltaPct := o.resolveCoverageMetrics(ctx, bundle, parsedCov, nil)

	meta := BundleSummaryMeta{
		TargetSuite:       targetSuite,
		AffectedPathsOnly: affectedPathsOnly,
		DaggerCacheHit:    res.DaggerCacheHit,
		TestSummary: &TestSummaryPayload{
			Total:          1,
			Passed:         boolToCount(passed),
			Failed:         boolToCount(!passed),
			AffectedSubset: affectedPathsOnly,
		},
		CoverageDelta: covDeltaPayload,
		StaticChecks:  staticChecks,
		Flaky:         &assess.Report,
	}
	metaRaw, _ := json.Marshal(meta)

	exitCode := res.ExitCode
	bundle.Status = assess.RecommendedStatus
	bundle.EnvironmentDigest = res.EnvironmentDigest
	bundle.DaggerCacheHit = res.DaggerCacheHit != nil && *res.DaggerCacheHit > 0
	bundle.ExitCode = &exitCode
	bundle.DurationMS = &durMS
	bundle.TestsTotal = 1
	bundle.TestsPassed = boolToCount(passed)
	bundle.TestsFailed = boolToCount(!passed)
	bundle.CoverageDeltaPct = covDeltaPct
	bundle.FlakyTests = nonNilSlice(assess.FlakyTestNames)
	bundle.SASTSummaryJSON = string(metaRaw)
	bundle.StdoutBlobSHA256 = nonEmptyPtr(res.StdoutBlobSHA256)
	bundle.StdoutSizeBytes = res.StdoutSizeBytes
	bundle.StderrBlobSHA256 = nonEmptyPtr(res.StderrBlobSHA256)
	bundle.StderrSizeBytes = res.StderrSizeBytes
	bundle.Artifacts = domainArtifacts
	bundle.Diagnostics = parsedDiags
	bundle.CoverageReport = parsedCov
	bundle.StartedAt = &startedStr
	bundle.FinishedAt = &finishedStr
	bundle.UpdatedAt = finishedStr

	if err := o.attachAttestation(ctx, bundle, spec.JJChangeID); err != nil {
		return bundle, err
	}

	if err := o.store.UpdateVerificationBundleStatus(ctx, bundle); err != nil {
		return bundle, err
	}
	o.appendCompletedAudit(ctx, bundle, "verify.completed")
	return bundle, nil
}

// IngestResult is an alias for IngestBundle supporting callers using IngestPayload/IngestResult naming.
func (o *Orchestrator) IngestResult(ctx context.Context, req IngestPayload) (*domain.VerificationBundle, error) {
	return o.IngestBundle(ctx, req)
}

// IngestBundle validates an external callback token (if provided) and updates a pending bundle
// with final verification metrics, blobs, SARIF/Cobertura reports, Flaky classification, and DSSE attestation.
func (o *Orchestrator) IngestBundle(ctx context.Context, req IngestRequest) (*domain.VerificationBundle, error) {
	if o.store == nil || o.blobs == nil {
		return nil, fmt.Errorf("%w: orchestrator requires store and blob store", domain.ErrInvalidInput)
	}
	if !domain.ValidateUUIDv7(req.BundleID) {
		return nil, fmt.Errorf("%w: invalid bundle_id", domain.ErrInvalidInput)
	}
	if !req.Status.Valid() || req.Status == domain.VerificationPending {
		return nil, fmt.Errorf("%w: ingest status must be passed, failed, or flaky", domain.ErrInvalidInput)
	}

	bundle, err := o.store.GetVerificationBundleByID(ctx, req.BundleID)
	if err != nil {
		return nil, err
	}
	if req.CallbackToken != "" || (bundle.RunnerKind == domain.RunnerExternalWebhook && o.webhook != nil) {
		if o.webhook == nil {
			return nil, fmt.Errorf("%w: webhook callback verifier unavailable", domain.ErrTokenInvalid)
		}
		if err := o.webhook.ConsumeCallbackToken(bundle.ID, bundle.RepoID, req.CallbackToken); err != nil {
			return nil, err
		}
	}

	// Parse optional inline SARIF 2.1.0 and Cobertura XML payloads before mutating blobs/DB.
	var diagnostics []domain.DiagnosticAnnotation
	if len(req.Diagnostics) > 0 {
		diagnostics = append(diagnostics, req.Diagnostics...)
	}
	sarifRaw := bytes.TrimSpace(req.SARIFJSON)
	if len(sarifRaw) > 0 && !bytes.Equal(sarifRaw, []byte("null")) {
		parsed, pErr := ParseSARIF(sarifRaw)
		if pErr != nil {
			return nil, pErr
		}
		diagnostics = append(diagnostics, parsed...)
	}

	var covReport *domain.CoverageReport
	if req.CoverageReport != nil {
		cp := cloneCoverageReport(req.CoverageReport)
		covReport = cp
	}
	coberturaTrimmed := strings.TrimSpace(req.CoberturaXML)
	if coberturaTrimmed != "" {
		parsed, pErr := ParseCobertura([]byte(coberturaTrimmed))
		if pErr != nil {
			return nil, pErr
		}
		covReport = parsed
	}

	nowStr := domain.FormatUTC(o.nowFn())
	stdoutSHA, stderrSHA := bundle.StdoutBlobSHA256, bundle.StderrBlobSHA256
	stdoutSize, stderrSize := bundle.StdoutSizeBytes, bundle.StderrSizeBytes
	var domainArtifacts []domain.VerificationArtifact

	if len(req.Stdout) > 0 || len(req.Stderr) > 0 {
		outH, errH, outSz, errSz, logArts, pErr := PersistLogBlobs(ctx, o.blobs, req.Stdout, req.Stderr)
		if pErr != nil {
			return nil, pErr
		}
		if len(req.Stdout) > 0 {
			stdoutSHA = &outH
			stdoutSize = outSz
		}
		if len(req.Stderr) > 0 {
			stderrSHA = &errH
			stderrSize = errSz
		}
		for _, a := range logArts {
			if (a.Kind == "stdout_log" && len(req.Stdout) > 0) || (a.Kind == "stderr_log" && len(req.Stderr) > 0) {
				domainArtifacts = append(domainArtifacts, domain.VerificationArtifact{
					Kind:       a.Kind,
					BlobSHA256: a.SHA256,
					SizeBytes:  a.SizeBytes,
					MimeType:   a.MimeType,
					URI:        "verset://blobs/sha256/" + a.SHA256,
				})
			}
		}
	}

	if len(sarifRaw) > 0 && !bytes.Equal(sarifRaw, []byte("null")) {
		sha, sz, pErr := o.blobs.PutBlob(ctx, bytes.NewReader(sarifRaw))
		if pErr != nil {
			return nil, pErr
		}
		domainArtifacts = append(domainArtifacts, domain.VerificationArtifact{
			Kind:       ArtifactKindSARIF,
			BlobSHA256: sha,
			SizeBytes:  sz,
			MimeType:   "application/sarif+json",
			URI:        "verset://blobs/sha256/" + sha,
		})
	}
	if coberturaTrimmed != "" {
		sha, sz, pErr := o.blobs.PutBlob(ctx, strings.NewReader(coberturaTrimmed))
		if pErr != nil {
			return nil, pErr
		}
		domainArtifacts = append(domainArtifacts, domain.VerificationArtifact{
			Kind:       ArtifactKindCobertura,
			BlobSHA256: sha,
			SizeBytes:  sz,
			MimeType:   "application/xml",
			URI:        "verset://blobs/sha256/" + sha,
		})
	}

	for _, art := range req.Artifacts {
		sha, sz, pErr := o.blobs.PutBlob(ctx, bytes.NewReader(art.Content))
		if pErr != nil {
			return nil, pErr
		}
		uri := art.URI
		if uri == "" {
			uri = "verset://blobs/sha256/" + sha
		}
		mime := art.MimeType
		if mime == "" {
			mime = "application/octet-stream"
		}
		domainArtifacts = append(domainArtifacts, domain.VerificationArtifact{
			Kind:       art.Kind,
			BlobSHA256: sha,
			SizeBytes:  sz,
			MimeType:   mime,
			URI:        uri,
		})

		// Auto-parse uploaded SARIF/Cobertura artifacts when inline payloads were not supplied.
		if isSARIFArtifact(art.Kind, mime) && len(sarifRaw) == 0 && len(art.Content) > 0 {
			if parsed, err := ParseSARIF(art.Content); err == nil {
				diagnostics = append(diagnostics, parsed...)
			}
		}
		if isCoberturaArtifact(art.Kind, mime) && covReport == nil && len(art.Content) > 0 {
			if parsed, err := ParseCobertura(art.Content); err == nil {
				covReport = parsed
			}
		}
	}
	if domainArtifacts == nil {
		domainArtifacts = []domain.VerificationArtifact{}
	}

	suite := ExtractSuite(bundle)
	currentPassed := req.Status == domain.VerificationPassed || req.Status == domain.VerificationFlaky
	assess := o.flaky.Evaluate(
		ctx,
		o.store,
		bundle.RepoID,
		bundle.ID,
		bundle.ChangeID,
		bundle.TreeSHA,
		suite,
		currentPassed,
		0,
		req.FailedTests,
	)
	finalStatus := assess.RecommendedStatus
	if req.Status == domain.VerificationFlaky {
		finalStatus = domain.VerificationFlaky
		assess.Report.IsFlaky = true
	}

	flakyNames := mergeUniqueStrings(req.FlakyTestNames, assess.FlakyTestNames)
	assess.Report.FlakyTestNames = flakyNames

	staticChecks := req.StaticChecks
	if len(staticChecks) == 0 && len(diagnostics) > 0 {
		staticChecks = SummarizeDiagnosticsAsStaticChecks(diagnostics)
	}
	covDeltaPayload, effectiveCovDelta := o.resolveCoverageMetrics(ctx, bundle, covReport, req.CoverageDeltaPct)

	meta := BundleSummaryMeta{
		TargetSuite: suite,
		TestSummary: &TestSummaryPayload{
			Total:       req.TestsTotal,
			Passed:      req.TestsPassed,
			Failed:      req.TestsFailed,
			Skipped:     req.TestsSkipped,
			FailedTests: req.FailedTests,
		},
		CoverageDelta: covDeltaPayload,
		StaticChecks:  staticChecks,
		Flaky:         &assess.Report,
	}
	metaRaw, _ := json.Marshal(meta)

	if strings.TrimSpace(req.EnvironmentDigest) != "" {
		bundle.EnvironmentDigest = strings.TrimSpace(req.EnvironmentDigest)
	}
	bundle.Status = finalStatus
	if req.ExitCode != nil {
		bundle.ExitCode = req.ExitCode
	}
	if req.DurationMS != nil {
		bundle.DurationMS = req.DurationMS
	}
	bundle.TestsTotal = req.TestsTotal
	bundle.TestsPassed = req.TestsPassed
	bundle.TestsFailed = req.TestsFailed
	bundle.TestsSkipped = req.TestsSkipped
	bundle.CoverageDeltaPct = effectiveCovDelta
	bundle.FlakyTests = nonNilSlice(flakyNames)
	bundle.SASTSummaryJSON = string(metaRaw)
	bundle.StdoutBlobSHA256 = stdoutSHA
	bundle.StdoutSizeBytes = stdoutSize
	bundle.StderrBlobSHA256 = stderrSHA
	bundle.StderrSizeBytes = stderrSize
	bundle.Artifacts = domainArtifacts
	bundle.Diagnostics = diagnostics
	bundle.CoverageReport = covReport
	if req.ExternalRunURL != nil {
		bundle.ExternalRunURL = req.ExternalRunURL
	}
	if req.StartedAt != nil {
		bundle.StartedAt = req.StartedAt
	} else if bundle.StartedAt == nil {
		bundle.StartedAt = &nowStr
	}
	if req.FinishedAt != nil {
		bundle.FinishedAt = req.FinishedAt
	} else {
		bundle.FinishedAt = &nowStr
	}
	bundle.UpdatedAt = nowStr

	if err := o.attachAttestation(ctx, bundle, ""); err != nil {
		return nil, err
	}

	if err := o.store.UpdateVerificationBundleStatus(ctx, bundle); err != nil {
		return nil, err
	}
	o.appendCompletedAudit(ctx, bundle, "verify.ingested")
	return bundle, nil
}

// Shutdown waits for all asynchronous sandbox runs to complete or ctx to expire.
func (o *Orchestrator) Shutdown(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		o.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (o *Orchestrator) markBundleInfraFailed(ctx context.Context, bundle *domain.VerificationBundle, targetSuite string, affectedPathsOnly bool, startedStr string, cause error) {
	persistCtx := ctx
	if persistCtx.Err() != nil {
		var cancel context.CancelFunc
		persistCtx, cancel = context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
	}
	finishedStr := domain.FormatUTC(o.nowFn())
	exitCode := 1
	durMS := int64(0)
	var errMsg string
	if cause != nil {
		errMsg = cause.Error()
	}
	metaRaw, _ := json.Marshal(BundleSummaryMeta{
		TargetSuite:       targetSuite,
		AffectedPathsOnly: affectedPathsOnly,
		TestSummary: &TestSummaryPayload{
			Total:  1,
			Failed: 1,
			FailedTests: []FailedTestDetail{{
				Name:    "sandbox_execution",
				Message: errMsg,
			}},
		},
		CoverageDelta: &CoverageDeltaPayload{Available: false},
		Flaky:         &FlakyReportPayload{},
	})
	if outH, errH, outSz, errSz, _, bErr := PersistLogBlobs(persistCtx, o.blobs, nil, []byte(errMsg+"\n")); bErr == nil {
		bundle.StdoutBlobSHA256 = &outH
		bundle.StdoutSizeBytes = outSz
		bundle.StderrBlobSHA256 = &errH
		bundle.StderrSizeBytes = errSz
	}
	bundle.Status = domain.VerificationFailed
	bundle.ExitCode = &exitCode
	bundle.DurationMS = &durMS
	bundle.TestsTotal = 1
	bundle.TestsFailed = 1
	bundle.SASTSummaryJSON = string(metaRaw)
	bundle.StartedAt = &startedStr
	bundle.FinishedAt = &finishedStr
	bundle.UpdatedAt = finishedStr
	_ = o.store.UpdateVerificationBundleStatus(persistCtx, bundle)
}

func (o *Orchestrator) tryCoalesce(
	ctx context.Context,
	claims *domain.TokenClaims,
	change *domain.Change,
	rev *domain.ChangeRevision,
	stack *domain.ChangeStack,
	targetSuite string,
	forceBypass bool,
	debounceWindowSec int,
) (*TriggerResult, bool) {
	if forceBypass {
		return nil, false
	}
	if debounceWindowSec <= 0 {
		debounceWindowSec = defaultDebounceWindowSec
	}
	bundles, err := o.store.ListVerificationBundlesByChange(ctx, change.ID)
	if err != nil {
		return nil, false
	}
	now := o.nowFn()
	for i := range bundles {
		b := &bundles[i]
		if b.StackID != stack.ID || b.TreeSHA != rev.TreeSHA {
			continue
		}
		if ExtractSuite(b) != targetSuite {
			continue
		}
		if b.Status == domain.VerificationPending {
			return &TriggerResult{
				BundleID:            b.ID,
				Status:              b.Status,
				RunnerKind:          RunnerKind(b.RunnerKind),
				TreeSHA:             b.TreeSHA,
				CoalescedByDebounce: true,
				RemainingRuns:       o.remainingRuns(ctx, claims),
				Bundle:              b,
			}, true
		}
		if b.Status == domain.VerificationPassed || b.Status == domain.VerificationFlaky {
			if createdAt, parseErr := domain.ParseUTC(b.CreatedAt); parseErr == nil {
				if now.Sub(createdAt) <= time.Duration(debounceWindowSec)*time.Second {
					return &TriggerResult{
						BundleID:            b.ID,
						Status:              b.Status,
						RunnerKind:          RunnerKind(b.RunnerKind),
						TreeSHA:             b.TreeSHA,
						CoalescedByDebounce: true,
						RemainingRuns:       o.remainingRuns(ctx, claims),
						Bundle:              b,
					}, true
				}
			}
		}
	}
	return nil, false
}

func (o *Orchestrator) remainingRuns(ctx context.Context, claims *domain.TokenClaims) int {
	if claims == nil || claims.MaxVerificationRuns == nil {
		return 9999
	}
	used, err := o.store.CountVerificationRunsByToken(ctx, claims.TokenID)
	if err != nil {
		return *claims.MaxVerificationRuns
	}
	rem := *claims.MaxVerificationRuns - used
	if rem < 0 {
		return 0
	}
	return rem
}

func (o *Orchestrator) appendTriggerAudit(ctx context.Context, repoID, bundleID string, userID, agentID *string, tokenID string, runnerKind RunnerKind, req TriggerRequest, targetSuite string) {
	tokID := nonEmptyPtr(tokenID)
	metaRaw, _ := json.Marshal(map[string]any{
		"target_suite":        targetSuite,
		"affected_paths_only": req.AffectedPathsOnly,
		"runner_kind":         runnerKind,
	})
	_ = o.store.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:                domain.MustNewID(),
		RepoID:            &repoID,
		ActorUserID:       userID,
		ActorAgentID:      agentID,
		CapabilityTokenID: tokID,
		EventType:         "verify.triggered",
		Severity:          domain.AuditSeverityInfo,
		ResourceType:      "verification_bundle",
		ResourceID:        &bundleID,
		Outcome:           domain.AuditOutcomeSucceeded,
		ClientIP:          nonEmptyPtr(req.ClientIP),
		RequestID:         nonEmptyPtr(req.RequestID),
		MetadataJSON:      string(metaRaw),
		CreatedAt:         domain.FormatUTC(o.nowFn()),
	})
}

func (o *Orchestrator) recordSandboxQuotaAudit(ctx context.Context, repoID, tokenID string, req TriggerRequest, active, limit int) {
	metaRaw, _ := json.Marshal(map[string]any{
		"quota_kind": "max_concurrent_sandboxes",
		"active":     active,
		"limit":      limit,
	})
	_ = o.store.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:                domain.MustNewID(),
		RepoID:            &repoID,
		ActorUserID:       req.TriggeredByUserID,
		ActorAgentID:      req.TriggeredByAgentID,
		CapabilityTokenID: nonEmptyPtr(tokenID),
		EventType:         "verify.quota_exceeded",
		Severity:          domain.AuditSeverityWarning,
		ResourceType:      "verification_bundle",
		Outcome:           domain.AuditOutcomeDenied,
		ClientIP:          nonEmptyPtr(req.ClientIP),
		RequestID:         nonEmptyPtr(req.RequestID),
		MetadataJSON:      string(metaRaw),
		CreatedAt:         domain.FormatUTC(o.nowFn()),
	})
}

func (o *Orchestrator) attachAttestation(ctx context.Context, bundle *domain.VerificationBundle, changeIDHint string) error {
	if o.signer == nil || o.blobs == nil || bundle == nil {
		return nil
	}
	var repo *domain.Repository
	if o.store != nil {
		if r, err := o.store.GetRepositoryByID(ctx, bundle.RepoID); err == nil {
			repo = r
		}
	}
	changeRef := strings.TrimSpace(changeIDHint)
	if changeRef == "" && o.store != nil {
		if ch, err := o.store.GetChangeByID(ctx, bundle.ChangeID); err == nil && ch != nil && strings.TrimSpace(ch.JJChangeID) != "" {
			changeRef = ch.JJChangeID
		}
	}
	if changeRef == "" {
		changeRef = bundle.ChangeID
	}

	envelope, err := o.signer.SignVerificationBundle(repo, bundle, changeRef, bundle.TreeSHA)
	if err != nil {
		return fmt.Errorf("verify: sign verification bundle attestation: %w", err)
	}
	sha, _, err := o.blobs.PutBlob(ctx, bytes.NewReader(envelope))
	if err != nil {
		return fmt.Errorf("verify: persist verification attestation blob: %w", err)
	}
	bundle.AttestationFormat = domain.AttestationInTotoDSSEV1
	bundle.AttestationBlobSHA256 = &sha
	return nil
}

func (o *Orchestrator) parseReportArtifacts(ctx context.Context, collected []ArtifactBlob) ([]domain.DiagnosticAnnotation, *domain.CoverageReport) {
	if o.blobs == nil || len(collected) == 0 {
		return nil, nil
	}
	var (
		diagnostics []domain.DiagnosticAnnotation
		covReport   *domain.CoverageReport
	)
	for _, a := range collected {
		if strings.TrimSpace(a.SHA256) == "" {
			continue
		}
		isSARIF := isSARIFArtifact(a.Kind, a.MimeType)
		isCob := isCoberturaArtifact(a.Kind, a.MimeType)
		if !isSARIF && !isCob {
			continue
		}
		rc, _, err := o.blobs.OpenBlob(ctx, a.SHA256)
		if err != nil {
			continue
		}
		raw, rErr := io.ReadAll(io.LimitReader(rc, maxWorkspaceReportBytes))
		_ = rc.Close()
		if rErr != nil || len(raw) == 0 {
			continue
		}
		if isSARIF {
			if parsed, pErr := ParseSARIF(raw); pErr == nil {
				diagnostics = append(diagnostics, parsed...)
			}
		}
		if isCob && covReport == nil {
			if parsed, pErr := ParseCobertura(raw); pErr == nil {
				covReport = parsed
			}
		}
	}
	return diagnostics, covReport
}

func (o *Orchestrator) resolveCoverageMetrics(
	ctx context.Context,
	bundle *domain.VerificationBundle,
	covReport *domain.CoverageReport,
	explicitDelta *float64,
) (*CoverageDeltaPayload, *float64) {
	if covReport == nil {
		return &CoverageDeltaPayload{
			Available: explicitDelta != nil,
			DeltaPct:  explicitDelta,
		}, explicitDelta
	}

	after := covReport.LineRatePct
	var before *float64
	if covReport.BaseLineRatePct != nil {
		b := *covReport.BaseLineRatePct
		before = &b
	} else if o.store != nil && bundle != nil {
		if prev := o.findBaselineCoveragePct(ctx, bundle); prev != nil {
			before = prev
			covReport.BaseLineRatePct = prev
		}
	}

	var delta *float64
	if explicitDelta != nil {
		d := *explicitDelta
		delta = &d
		covReport.DeltaPct = &d
	} else if covReport.DeltaPct != nil {
		d := *covReport.DeltaPct
		delta = &d
	} else if before != nil {
		d := math.Round((after-*before)*100) / 100
		delta = &d
		covReport.DeltaPct = &d
	}

	return &CoverageDeltaPayload{
		Available:     true,
		LinePctBefore: before,
		LinePctAfter:  &after,
		DeltaPct:      delta,
	}, delta
}

func (o *Orchestrator) findBaselineCoveragePct(ctx context.Context, current *domain.VerificationBundle) *float64 {
	if o.store == nil || current == nil || current.ChangeID == "" {
		return nil
	}
	prior, err := o.store.ListVerificationBundlesByChange(ctx, current.ChangeID)
	if err != nil {
		return nil
	}
	for _, b := range prior {
		if b.ID == current.ID || b.Status == domain.VerificationPending {
			continue
		}
		if b.CoverageReport != nil {
			pct := b.CoverageReport.LineRatePct
			return &pct
		}
	}
	return nil
}

func (o *Orchestrator) appendCompletedAudit(ctx context.Context, bundle *domain.VerificationBundle, eventType string) {
	outcome := domain.AuditOutcomeSucceeded
	if bundle.Status == domain.VerificationFailed {
		outcome = domain.AuditOutcomeFailed
	}
	metaRaw, _ := json.Marshal(map[string]any{
		"status":      bundle.Status,
		"runner_kind": bundle.RunnerKind,
		"tree_sha":    bundle.TreeSHA,
	})
	_ = o.store.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:           domain.MustNewID(),
		RepoID:       &bundle.RepoID,
		ActorUserID:  bundle.TriggeredByUserID,
		ActorAgentID: bundle.TriggeredByAgentID,
		EventType:    eventType,
		Severity:     domain.AuditSeverityInfo,
		ResourceType: "verification_bundle",
		ResourceID:   &bundle.ID,
		Outcome:      outcome,
		MetadataJSON: string(metaRaw),
		CreatedAt:    domain.FormatUTC(o.nowFn()),
	})
}

func (o *Orchestrator) recordTaintBlockedAudit(ctx context.Context, repoID string, req TriggerRequest) {
	var tokID *string
	if req.Claims != nil && req.Claims.TokenID != "" {
		id := req.Claims.TokenID
		tokID = &id
	}
	_ = o.store.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:                domain.MustNewID(),
		RepoID:            &repoID,
		ActorUserID:       req.TriggeredByUserID,
		ActorAgentID:      req.TriggeredByAgentID,
		CapabilityTokenID: tokID,
		EventType:         "verify.tainted_blocked",
		Severity:          domain.AuditSeveritySecurityBlock,
		ResourceType:      "verification_bundle",
		Outcome:           domain.AuditOutcomeDenied,
		ClientIP:          nonEmptyPtr(req.ClientIP),
		RequestID:         nonEmptyPtr(req.RequestID),
		MetadataJSON:      `{"runner_kind":"external_webhook","reason":"tainted_origin"}`,
		CreatedAt:         domain.FormatUTC(o.nowFn()),
	})
}

func resolveExecTimeout(reqTimeout time.Duration) time.Duration {
	if reqTimeout > 0 {
		return reqTimeout + 5*time.Second
	}
	return defaultSandboxTimeout
}

func cloneVerificationBundle(b *domain.VerificationBundle) *domain.VerificationBundle {
	if b == nil {
		return nil
	}
	cp := *b
	if b.Command != nil {
		cp.Command = append([]string(nil), b.Command...)
	}
	if b.FlakyTests != nil {
		cp.FlakyTests = append([]string(nil), b.FlakyTests...)
	}
	if b.Artifacts != nil {
		cp.Artifacts = append([]domain.VerificationArtifact(nil), b.Artifacts...)
	}
	if b.Diagnostics != nil {
		cp.Diagnostics = append([]domain.DiagnosticAnnotation(nil), b.Diagnostics...)
	}
	if b.CoverageReport != nil {
		cp.CoverageReport = cloneCoverageReport(b.CoverageReport)
	}
	return &cp
}

func cloneCoverageReport(cr *domain.CoverageReport) *domain.CoverageReport {
	if cr == nil {
		return nil
	}
	cp := *cr
	if cr.BaseLineRatePct != nil {
		v := *cr.BaseLineRatePct
		cp.BaseLineRatePct = &v
	}
	if cr.DeltaPct != nil {
		v := *cr.DeltaPct
		cp.DeltaPct = &v
	}
	if cr.Files != nil {
		cp.Files = make([]domain.FileCoverage, len(cr.Files))
		for i, f := range cr.Files {
			fc := f
			if f.UncoveredLines != nil {
				fc.UncoveredLines = append([]int(nil), f.UncoveredLines...)
			}
			cp.Files[i] = fc
		}
	}
	return &cp
}

func cloneSandboxSpec(spec SandboxSpec) SandboxSpec {
	cp := spec
	if spec.Command != nil {
		cp.Command = append([]string(nil), spec.Command...)
	}
	if spec.EgressAllowlist != nil {
		cp.EgressAllowlist = append([]string(nil), spec.EgressAllowlist...)
	}
	if spec.EnvVars != nil {
		cp.EnvVars = make(map[string]string, len(spec.EnvVars))
		for k, v := range spec.EnvVars {
			cp.EnvVars[k] = v
		}
	}
	return cp
}

func boolToCount(b bool) int {
	if b {
		return 1
	}
	return 0
}

func nonNilSlice(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func nonEmptyPtr(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	c := s
	return &c
}

var _ = os.Stat
