package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"

	"github.com/verset-dev/verset/internal/auth"
	"github.com/verset-dev/verset/internal/domain"
)

const (
	// Verset-specific MCP JSON-RPC error codes defined in 03-mcp-and-api-contracts.md.
	CodeInvalidRequest             int64 = -32600
	CodeInvalidParams              int64 = -32602
	CodeForbiddenCrossRepo         int64 = -32003
	CodePolicyTaintBlocked         int64 = -32004
	CodePlanApprovalRequired       int64 = -32005
	CodePathScopeDenied            int64 = -32006
	CodeBudgetExceeded             int64 = -32007
	CodeConflict                   int64 = -32009
	CodeUnsupportedProtocolVersion int64 = -32022
)

// TrustTier distinguishes trusted local control-plane data from untrusted external content.
type TrustTier string

const (
	TrustTierTrustedLocal      TrustTier = "trusted_local"
	TrustTierUntrustedExternal TrustTier = "untrusted_external"
)

// ContextProvider decouples internal/mcp from internal/context/repomap to avoid package cycles
// and allow parallel development across M3 waves.
type ContextProvider interface {
	GetRepoMap(ctx context.Context, req RepoMapRequest) (*RepoMapResult, error)
	SearchLexical(ctx context.Context, req LexicalSearchRequest) (*LexicalSearchResult, error)
	ReadAgentsMD(ctx context.Context, repoID, ref, subpath string, maxTokens int) (*AgentsMDResult, error)
}

// RepoMapRequest specifies inputs for generating a personalized PageRank compressed Repo Map.
type RepoMapRequest struct {
	RepoID      string   `json:"repo_id"`
	Ref         string   `json:"ref,omitempty"`
	FocusPaths  []string `json:"focus_paths,omitempty"`
	SymbolHints []string `json:"symbol_hints,omitempty"`
	MaxTokens   int      `json:"max_tokens,omitempty"`
}

// RepoMapSymbol describes a single extracted symbol inside a RepoMapFileEntry.
type RepoMapSymbol struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Signature string `json:"signature"`
	Line      int    `json:"line"`
}

// RepoMapFileEntry describes ranked symbols for a single source file.
type RepoMapFileEntry struct {
	Path      string          `json:"path"`
	Language  string          `json:"language"`
	RankScore float64         `json:"rank_score"`
	Symbols   []RepoMapSymbol `json:"symbols"`
}

// RepoMapResult matches the structured output of `repo_map_get` and `repomap` resources.
type RepoMapResult struct {
	SnapshotID      string             `json:"snapshot_id"`
	TreeSHA         string             `json:"tree_sha"`
	CacheHit        bool               `json:"cache_hit"`
	EstimatedTokens int                `json:"estimated_tokens"`
	MaxTokens       int                `json:"max_tokens"`
	Truncated       bool               `json:"truncated"`
	OmittedFiles    int                `json:"omitted_files"`
	RepoMapText     string             `json:"repo_map_text"`
	Entries         []RepoMapFileEntry `json:"entries"`
}

// LexicalSearchRequest specifies RE2 lexical search parameters inside a repository snapshot.
type LexicalSearchRequest struct {
	RepoID        string   `json:"repo_id"`
	Query         string   `json:"query"`
	IsRegex       bool     `json:"is_regex,omitempty"`
	CaseSensitive bool     `json:"case_sensitive"`
	Ref           string   `json:"ref,omitempty"`
	PathGlobs     []string `json:"path_globs,omitempty"`
	MaxResults    int      `json:"max_results,omitempty"`
	MaxTokens     int      `json:"max_tokens,omitempty"`
}

// LexicalMatch represents a single bounded matching line inside a snapshot tree.
type LexicalMatch struct {
	Path      string `json:"path"`
	Line      int    `json:"line"`
	Snippet   string `json:"snippet"`
	TrustTier string `json:"trust_tier"`
}

// LexicalSearchResult matches the structured output of `code_search_lexical`.
type LexicalSearchResult struct {
	TreeSHA              string         `json:"tree_sha"`
	EstimatedTokens      int            `json:"estimated_tokens"`
	Truncated            bool           `json:"truncated"`
	TotalMatchesEstimate int            `json:"total_matches_estimate"`
	Matches              []LexicalMatch `json:"matches"`
}

// AgentsMDResult carries AGENTS.md content resolved from a repository tree or monorepo subpath.
type AgentsMDResult struct {
	Content         string    `json:"content"`
	Path            string    `json:"path"`
	TreeSHA         string    `json:"tree_sha"`
	TrustTier       TrustTier `json:"trust_tier"`
	EstimatedTokens int       `json:"estimated_tokens"`
	Truncated       bool      `json:"truncated"`
}

// ExternalContextProvider retrieves untrusted external metadata (such as mirror PRs/issues).
type ExternalContextProvider interface {
	GetExternalContext(ctx context.Context, repo *domain.Repository, sourceKind, externalID string) (*ExternalContextResult, error)
}

// ExternalContextResult carries external Forge content always classified as untrusted_external.
type ExternalContextResult struct {
	SourceKind  string            `json:"source_kind"`
	ExternalID  string            `json:"external_id"`
	TrustTier   TrustTier         `json:"trust_tier"`
	Title       string            `json:"title"`
	Body        string            `json:"body"`
	ExternalRef *string           `json:"external_ref,omitempty"`
	Metadata    map[string]string `json:"metadata,omitempty"`
	UpdatedAt   string            `json:"updated_at"`
}

// VerificationTriggerRequest triggers or debounces a sandbox verification run.
type VerificationTriggerRequest struct {
	RepoID              string
	StackID             string
	JJChangeID          string
	RevisionID          string
	RunnerKind          domain.RunnerKind
	TargetSuite         string
	AffectedPathsOnly   bool
	ForceBypassDebounce bool
	ClientIP            string
	RequestID           string
}

// VerificationTriggerResult returns the triggered or coalesced bundle summary.
type VerificationTriggerResult struct {
	BundleID            string                    `json:"bundle_id"`
	Status              domain.VerificationStatus `json:"status"`
	RunnerKind          domain.RunnerKind         `json:"runner_kind"`
	TreeSHA             string                    `json:"tree_sha"`
	CoalescedByDebounce bool                      `json:"coalesced_by_debounce"`
	RemainingRuns       int                       `json:"remaining_runs"`
}

// VerificationTriggerer abstracts M3 queued/pending bundle scheduling and M4 live sandbox dispatch.
type VerificationTriggerer interface {
	TriggerVerification(ctx context.Context, claims *domain.TokenClaims, req VerificationTriggerRequest) (*VerificationTriggerResult, error)
}

// DefaultExternalContextProvider reads external_* intents stored in the repository database.
type DefaultExternalContextProvider struct {
	store domain.Store
}

// NewDefaultExternalContextProvider constructs a DefaultExternalContextProvider.
func NewDefaultExternalContextProvider(store domain.Store) *DefaultExternalContextProvider {
	return &DefaultExternalContextProvider{store: store}
}

// GetExternalContext locates external PR/Issue records bound to repo and tags them untrusted_external.
func (p *DefaultExternalContextProvider) GetExternalContext(ctx context.Context, repo *domain.Repository, sourceKind, externalID string) (*ExternalContextResult, error) {
	if p == nil || p.store == nil || repo == nil {
		return nil, fmt.Errorf("%w: external context provider not initialized", domain.ErrInvalidInput)
	}
	sourceKind = strings.TrimSpace(sourceKind)
	externalID = strings.TrimSpace(externalID)
	if sourceKind == "" || externalID == "" {
		return nil, fmt.Errorf("%w: source_kind and external_id are required", domain.ErrInvalidInput)
	}

	candidates := []string{
		externalID,
		sourceKind + ":" + externalID,
		sourceKind + "/" + externalID,
		sourceKind + "#" + externalID,
	}

	var cursor string
	for page := 0; page < 10; page++ {
		intents, next, err := p.store.ListIntentsByRepo(ctx, repo.ID, nil, cursor, 100)
		if err != nil {
			return nil, err
		}
		for i := range intents {
			in := &intents[i]
			matched := in.ID == externalID
			if !matched && in.ExternalRef != nil {
				ext := strings.TrimSpace(*in.ExternalRef)
				for _, cand := range candidates {
					if ext == cand {
						matched = true
						break
					}
				}
			}
			if !matched {
				continue
			}
			// Only external_issue / spec_file / explicit ExternalRef / tainted intents expose via external resource.
			if !in.IsTainted && in.OriginKind != domain.IntentOriginExternalIssue && in.ExternalRef == nil {
				continue
			}
			meta := map[string]string{
				"origin_kind": string(in.OriginKind),
				"intent_id":   in.ID,
			}
			return &ExternalContextResult{
				SourceKind:  sourceKind,
				ExternalID:  externalID,
				TrustTier:   TrustTierUntrustedExternal,
				Title:       in.Title,
				Body:        in.SpecMarkdown,
				ExternalRef: in.ExternalRef,
				Metadata:    meta,
				UpdatedAt:   in.UpdatedAt,
			}, nil
		}
		if next == "" {
			break
		}
		cursor = next
	}
	return nil, fmt.Errorf("%w: external context %s/%s not found", domain.ErrNotFound, sourceKind, externalID)
}

// DefaultVerificationTriggerer enforces taint/quota/debounce rules and records pending
// VerificationBundle records in SQLite (ready for M4 sandbox runners to execute).
type DefaultVerificationTriggerer struct {
	store  domain.Store
	tokens *auth.TokenService
	clock  func() time.Time
}

// NewDefaultVerificationTriggerer constructs a DefaultVerificationTriggerer.
func NewDefaultVerificationTriggerer(store domain.Store, tokens *auth.TokenService) *DefaultVerificationTriggerer {
	return &DefaultVerificationTriggerer{
		store:  store,
		tokens: tokens,
		clock:  func() time.Time { return time.Now().UTC() },
	}
}

type suiteMetadata struct {
	TargetSuite       string `json:"target_suite,omitempty"`
	AffectedPathsOnly bool   `json:"affected_paths_only"`
}

// TriggerVerification enforces zero-trust taint rules, debounces repeated triggers for the same
// (stack_id, jj_change_id, tree_sha, target_suite), checks quota, and persists a pending bundle.
func (t *DefaultVerificationTriggerer) TriggerVerification(ctx context.Context, claims *domain.TokenClaims, req VerificationTriggerRequest) (*VerificationTriggerResult, error) {
	if claims == nil {
		return nil, newMCPError(CodeForbiddenCrossRepo, "UNAUTHORIZED", "missing token claims", nil)
	}
	if !domain.ValidateUUIDv7(req.StackID) || strings.TrimSpace(req.JJChangeID) == "" {
		return nil, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "valid stack_id and jj_change_id are required", nil)
	}
	runnerKind := req.RunnerKind
	if runnerKind == "" {
		runnerKind = domain.RunnerRootlessContainer
	}
	if !runnerKind.Valid() {
		return nil, newMCPError(CodeInvalidParams, "INVALID_PARAMS", fmt.Sprintf("invalid runner_kind %q", runnerKind), nil)
	}
	targetSuite := strings.TrimSpace(req.TargetSuite)
	if targetSuite == "" {
		targetSuite = "default"
	}
	if len(targetSuite) > 128 {
		return nil, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "target_suite exceeds 128 characters", nil)
	}

	stack, err := t.store.GetStackByID(ctx, req.StackID)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	if stack.RepoID != claims.RepoID {
		return nil, newMCPError(CodeForbiddenCrossRepo, "FORBIDDEN_CROSS_REPO",
			fmt.Sprintf("stack %s belongs to another repository", stack.ID), map[string]any{"stack_id": stack.ID})
	}
	repo, err := t.store.GetRepositoryByID(ctx, stack.RepoID)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	policy, err := repo.Policy()
	if err != nil {
		return nil, mapDomainErr(err)
	}

	change, err := t.store.GetChangeByJJID(ctx, stack.RepoID, req.JJChangeID)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	if change.StackID != stack.ID {
		return nil, newMCPError(CodeInvalidParams, "INVALID_PARAMS",
			fmt.Sprintf("jj_change_id %q does not belong to stack %s", req.JJChangeID, stack.ID), nil)
	}

	revID := strings.TrimSpace(req.RevisionID)
	if revID == "" {
		if change.CurrentRevisionID == nil || *change.CurrentRevisionID == "" {
			return nil, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "change has no active revision", nil)
		}
		revID = *change.CurrentRevisionID
	}
	rev, err := t.store.GetChangeRevisionByID(ctx, revID)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	if rev.ChangeID != change.ID {
		return nil, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "revision_id does not belong to target change", nil)
	}

	// Enforce scope, quarantine, and external_webhook taint block BEFORE checking debounce so
	// forbidden outbound actions can never coalesce cleanly.
	networkMode := domain.NetworkPolicyNone
	if err := t.tokens.AuthorizeToolOrAction(ctx, claims, auth.ActionAuthRequest{
		Action:       auth.ActionTriggerVerification,
		TargetRepoID: stack.RepoID,
		RunnerKind:   runnerKind,
		NetworkMode:  networkMode,
		ClientIP:     req.ClientIP,
		RequestID:    req.RequestID,
	}); err != nil {
		// Note: AuthorizeToolOrAction checks quota AFTER taint checks; handle quota cleanly if coalesced below.
		if !errors.Is(err, domain.ErrBudgetExceeded) {
			return nil, mapDomainErr(err)
		}
		// Only permit continuing past ErrBudgetExceeded if this call coalesces into an existing run.
		if coalesced, ok := t.tryCoalesce(ctx, claims, change, rev, stack, targetSuite, req.ForceBypassDebounce, policy.DebounceWindowSec); ok {
			return coalesced, nil
		}
		return nil, mapDomainErr(err)
	}

	if coalesced, ok := t.tryCoalesce(ctx, claims, change, rev, stack, targetSuite, req.ForceBypassDebounce, policy.DebounceWindowSec); ok {
		return coalesced, nil
	}

	metaBytes, _ := json.Marshal(suiteMetadata{
		TargetSuite:       targetSuite,
		AffectedPathsOnly: req.AffectedPathsOnly,
	})
	now := domain.FormatUTC(t.clock())
	bundleID := domain.MustNewID()
	agentID := claims.AgentIdentityID
	var agentIDPtr *string
	if agentID != "" {
		agentIDPtr = &agentID
	}
	opID := claims.OperatorID
	intentID := stack.IntentID
	if intentID == nil {
		intentID = claims.IntentID
	}

	bundle := &domain.VerificationBundle{
		ID:                 bundleID,
		RepoID:             stack.RepoID,
		StackID:            stack.ID,
		ChangeID:           change.ID,
		ChangeRevisionID:   rev.ID,
		IntentID:           intentID,
		CommitSHA:          rev.CommitSHA,
		TreeSHA:            rev.TreeSHA,
		RunnerKind:         runnerKind,
		Status:             domain.VerificationPending,
		TriggeredByUserID:  &opID,
		TriggeredByAgentID: agentIDPtr,
		EnvironmentDigest:  "pending",
		NetworkPolicy:      networkMode,
		Command:            []string{"verset-verify", "--suite=" + targetSuite},
		FlakyTests:         []string{},
		SASTSummaryJSON:    string(metaBytes),
		Artifacts:          []domain.VerificationArtifact{},
		AttestationFormat:  domain.AttestationNone,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	if err := t.store.CreateVerificationBundle(ctx, bundle); err != nil {
		return nil, mapDomainErr(err)
	}

	_ = t.store.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:                domain.MustNewID(),
		RepoID:            &stack.RepoID,
		ActorUserID:       &opID,
		ActorAgentID:      agentIDPtr,
		CapabilityTokenID: optionalStrPtr(claims.TokenID),
		EventType:         "verify.triggered",
		Severity:          domain.AuditSeverityInfo,
		ResourceType:      "verification_bundle",
		ResourceID:        &bundle.ID,
		Outcome:           domain.AuditOutcomeSucceeded,
		ClientIP:          optionalStrPtr(req.ClientIP),
		RequestID:         optionalStrPtr(req.RequestID),
		MetadataJSON:      string(metaBytes),
		CreatedAt:         now,
	})

	remaining := t.remainingRuns(ctx, claims)
	return &VerificationTriggerResult{
		BundleID:            bundle.ID,
		Status:              bundle.Status,
		RunnerKind:          bundle.RunnerKind,
		TreeSHA:             bundle.TreeSHA,
		CoalescedByDebounce: false,
		RemainingRuns:       remaining,
	}, nil
}

func (t *DefaultVerificationTriggerer) tryCoalesce(
	ctx context.Context,
	claims *domain.TokenClaims,
	change *domain.Change,
	rev *domain.ChangeRevision,
	stack *domain.ChangeStack,
	targetSuite string,
	forceBypass bool,
	debounceWindowSec int,
) (*VerificationTriggerResult, bool) {
	if forceBypass {
		return nil, false
	}
	bundles, err := t.store.ListVerificationBundlesByChange(ctx, change.ID)
	if err != nil {
		return nil, false
	}
	if debounceWindowSec <= 0 {
		debounceWindowSec = 20
	}
	now := t.clock().UTC()
	for i := range bundles {
		b := &bundles[i]
		if b.StackID != stack.ID || b.TreeSHA != rev.TreeSHA {
			continue
		}
		if extractBundleSuite(b) != targetSuite {
			continue
		}
		if b.Status == domain.VerificationPending {
			return &VerificationTriggerResult{
				BundleID:            b.ID,
				Status:              b.Status,
				RunnerKind:          b.RunnerKind,
				TreeSHA:             b.TreeSHA,
				CoalescedByDebounce: true,
				RemainingRuns:       t.remainingRuns(ctx, claims),
			}, true
		}
		if b.Status == domain.VerificationPassed {
			if createdAt, parseErr := domain.ParseUTC(b.CreatedAt); parseErr == nil {
				if now.Sub(createdAt) <= time.Duration(debounceWindowSec)*time.Second {
					return &VerificationTriggerResult{
						BundleID:            b.ID,
						Status:              b.Status,
						RunnerKind:          b.RunnerKind,
						TreeSHA:             b.TreeSHA,
						CoalescedByDebounce: true,
						RemainingRuns:       t.remainingRuns(ctx, claims),
					}, true
				}
			}
		}
	}
	return nil, false
}

func (t *DefaultVerificationTriggerer) remainingRuns(ctx context.Context, claims *domain.TokenClaims) int {
	if claims == nil || claims.MaxVerificationRuns == nil {
		return 9999
	}
	used, err := t.store.CountVerificationRunsByToken(ctx, claims.TokenID)
	if err != nil {
		return *claims.MaxVerificationRuns
	}
	rem := *claims.MaxVerificationRuns - used
	if rem < 0 {
		return 0
	}
	return rem
}

func extractBundleSuite(b *domain.VerificationBundle) string {
	var meta suiteMetadata
	if b.SASTSummaryJSON != "" && json.Unmarshal([]byte(b.SASTSummaryJSON), &meta) == nil && meta.TargetSuite != "" {
		return meta.TargetSuite
	}
	for _, arg := range b.Command {
		if strings.HasPrefix(arg, "--suite=") {
			return strings.TrimPrefix(arg, "--suite=")
		}
	}
	return "default"
}

// estimateTokens computes deterministic token estimates using ceil(utf8_bytes / 3.5).
func estimateTokens(s string) int {
	n := len(s)
	if n == 0 {
		return 0
	}
	return (n*2 + 6) / 7
}

// truncateToTokens trims s along valid UTF-8 rune boundaries so estimateTokens(out) <= maxTokens.
func truncateToTokens(s string, maxTokens int) (out string, est int, truncated bool) {
	if maxTokens <= 0 {
		return "", 0, len(s) > 0
	}
	if est := estimateTokens(s); est <= maxTokens {
		return s, est, false
	}
	maxBytes := (maxTokens * 7) / 2
	if maxBytes > len(s) {
		maxBytes = len(s)
	}
	for maxBytes > 0 && !utf8.RuneStart(s[maxBytes]) {
		maxBytes--
	}
	out = s[:maxBytes]
	return out, estimateTokens(out), true
}

func newMCPError(code int64, slug, message string, details map[string]any) *jsonrpc.Error {
	payload := map[string]any{
		"code":    slug,
		"message": message,
	}
	if len(details) > 0 {
		payload["details"] = details
	}
	raw, _ := json.Marshal(payload)
	return &jsonrpc.Error{
		Code:    code,
		Message: fmt.Sprintf("%s: %s", slug, message),
		Data:    raw,
	}
}

func mapDomainErr(err error) *jsonrpc.Error {
	if err == nil {
		return nil
	}
	var rpcErr *jsonrpc.Error
	if errors.As(err, &rpcErr) {
		return rpcErr
	}
	switch {
	case errors.Is(err, domain.ErrTaintedForbidden):
		return newMCPError(CodePolicyTaintBlocked, "POLICY_TAINT_BLOCKED", err.Error(), nil)
	case errors.Is(err, domain.ErrPathDenied):
		return newMCPError(CodePathScopeDenied, "PATH_SCOPE_DENIED", err.Error(), nil)
	case errors.Is(err, domain.ErrInvalidTransition):
		return newMCPError(CodePlanApprovalRequired, "PLAN_APPROVAL_REQUIRED", err.Error(), nil)
	case errors.Is(err, domain.ErrBudgetExceeded):
		return newMCPError(CodeBudgetExceeded, "BUDGET_EXCEEDED", err.Error(), nil)
	case errors.Is(err, domain.ErrForbidden):
		msg := err.Error()
		if strings.Contains(msg, "cannot access repo") || strings.Contains(msg, "belongs to another repo") || strings.Contains(msg, "does not belong to repo") || strings.Contains(msg, "cross_repo") {
			return newMCPError(CodeForbiddenCrossRepo, "FORBIDDEN_CROSS_REPO", msg, nil)
		}
		if strings.Contains(msg, "plan_approved") || strings.Contains(msg, "plan gate") {
			return newMCPError(CodePlanApprovalRequired, "PLAN_APPROVAL_REQUIRED", msg, nil)
		}
		return newMCPError(CodePolicyTaintBlocked, "FORBIDDEN", msg, nil)
	case errors.Is(err, domain.ErrConflict):
		return newMCPError(CodeConflict, "CONFLICT", err.Error(), nil)
	case errors.Is(err, domain.ErrInvalidInput):
		return newMCPError(CodeInvalidParams, "INVALID_PARAMS", err.Error(), nil)
	case errors.Is(err, domain.ErrNotFound):
		return newMCPError(CodeInvalidParams, "NOT_FOUND", err.Error(), nil)
	default:
		return newMCPError(CodeInvalidParams, "INTERNAL_ERROR", err.Error(), nil)
	}
}
