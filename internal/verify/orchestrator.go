package verify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/verset-dev/verset/internal/auth"
	"github.com/verset-dev/verset/internal/config"
	"github.com/verset-dev/verset/internal/domain"
	"github.com/verset-dev/verset/internal/vcs/jjengine"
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
	TriggeredByUserID   *string
	TriggeredByAgentID  *string
	Claims              *domain.TokenClaims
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
	BundleID         string
	CallbackToken    string
	Status           domain.VerificationStatus
	EnvironmentDigest string
	ExitCode         *int
	DurationMS       *int64
	TestsTotal       int
	TestsPassed      int
	TestsFailed      int
	TestsSkipped     int
	CoverageDeltaPct *float64
	FailedTests      []FailedTestDetail
	StaticChecks     []StaticCheckResult
	FlakyTestNames   []string
	Stdout           []byte
	Stderr           []byte
	Artifacts        []IngestArtifactInput
	ExternalRunURL   *string
	StartedAt        *string
	FinishedAt       *string
}

// OrchestratorOption configures Orchestrator dependencies.
type OrchestratorOption func(*Orchestrator)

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
// taint downgrade/blocking, sandbox adapter execution, flaky analysis, and callback ingestion.
type Orchestrator struct {
	cfg       *config.Config
	store     domain.Store
	blobs     domain.BlobStore
	engine    jjengine.Engine
	tokens    *auth.TokenService
	flaky     *FlakyDetector
	providers map[RunnerKind]SandboxProvider
	webhook   *ExternalWebhookProvider
	nowFn     func() time.Time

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
		cfg:       cfg,
		store:     store,
		blobs:     blobs,
		engine:    engine,
		flaky:     NewFlakyDetector(defaultFlakyLookback),
		providers: make(map[RunnerKind]SandboxProvider),
		nowFn:     func() time.Time { return time.Now().UTC() },
	}
	for _, opt := range opts {
		if opt != nil {
			opt(o)
		}
	}
	if len(providers) == 0 {
		o.providers[RunnerRootlessContainer] = NewRootlessContainerProvider(blobs, WithContainerEngine(engine), WithContainerConfig(cfg))
		o.providers[RunnerDagger] = NewDaggerProvider(blobs, WithDaggerEngine(engine), WithDaggerConfig(cfg))
		wh := NewExternalWebhookProvider(blobs)
		o.providers[RunnerExternalWebhook] = wh
		o.webhook = wh
	} else {
		for k, p := range providers {
			if p == nil {
				continue
			}
			o.providers[k] = p
			if wh, ok := p.(*ExternalWebhookProvider); ok {
				o.webhook = wh
			}
		}
	}
	return o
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
		runnerKind = RunnerRootlessContainer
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

	tainted := req.TaintedOrigin || change.TaintedOrigin || rev.TaintedOrigin || (req.Claims != nil && req.Claims.IsTainted())
	netMode := req.NetworkMode
	if netMode == "" || tainted || netMode != NetworkAllowlistProxy {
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
				if !errors.Is(authErr, domain.ErrBudgetExceeded) {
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
	}

	if coalesced, ok := o.tryCoalesce(ctx, req.Claims, change, rev, stack, targetSuite, req.ForceBypassDebounce, policy.DebounceWindowSec); ok {
		return coalesced, nil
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

	o.appendTriggerAudit(ctx, stack.RepoID, bundleID, userID, agentID, req, targetSuite)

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
		EgressAllowlist:  req.EgressAllowlist,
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
		CoverageDelta: &CoverageDeltaPayload{Available: false},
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
	bundle.FlakyTests = nonNilSlice(assess.FlakyTestNames)
	bundle.SASTSummaryJSON = string(metaRaw)
	bundle.StdoutBlobSHA256 = nonEmptyPtr(res.StdoutBlobSHA256)
	bundle.StdoutSizeBytes = res.StdoutSizeBytes
	bundle.StderrBlobSHA256 = nonEmptyPtr(res.StderrBlobSHA256)
	bundle.StderrSizeBytes = res.StderrSizeBytes
	bundle.Artifacts = domainArtifacts
	bundle.StartedAt = &startedStr
	bundle.FinishedAt = &finishedStr
	bundle.UpdatedAt = finishedStr

	if err := o.store.UpdateVerificationBundleStatus(ctx, bundle); err != nil {
		return bundle, err
	}
	o.appendCompletedAudit(ctx, bundle, "verify.completed")
	return bundle, nil
}

// IngestBundle validates an external callback token (if provided) and updates a pending bundle
// with final verification metrics, blobs, and Flaky classification.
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

	meta := BundleSummaryMeta{
		TargetSuite: suite,
		TestSummary: &TestSummaryPayload{
			Total:       req.TestsTotal,
			Passed:      req.TestsPassed,
			Failed:      req.TestsFailed,
			Skipped:     req.TestsSkipped,
			FailedTests: req.FailedTests,
		},
		CoverageDelta: &CoverageDeltaPayload{
			Available: req.CoverageDeltaPct != nil,
			DeltaPct:  req.CoverageDeltaPct,
		},
		StaticChecks: req.StaticChecks,
		Flaky:        &assess.Report,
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
	bundle.CoverageDeltaPct = req.CoverageDeltaPct
	bundle.FlakyTests = nonNilSlice(flakyNames)
	bundle.SASTSummaryJSON = string(metaRaw)
	bundle.StdoutBlobSHA256 = stdoutSHA
	bundle.StdoutSizeBytes = stdoutSize
	bundle.StderrBlobSHA256 = stderrSHA
	bundle.StderrSizeBytes = stderrSize
	bundle.Artifacts = domainArtifacts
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

func (o *Orchestrator) appendTriggerAudit(ctx context.Context, repoID, bundleID string, userID, agentID *string, req TriggerRequest, targetSuite string) {
	var tokID *string
	if req.Claims != nil && req.Claims.TokenID != "" {
		id := req.Claims.TokenID
		tokID = &id
	}
	metaRaw, _ := json.Marshal(map[string]any{
		"target_suite":        targetSuite,
		"affected_paths_only": req.AffectedPathsOnly,
		"runner_kind":         req.RunnerKind,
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
