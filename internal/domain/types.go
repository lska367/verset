package domain

import (
	"encoding/json"
	"fmt"
	"slices"
)

// SSHPublicKey represents an entry in users.ssh_public_keys_json.
type SSHPublicKey struct {
	ID                string `json:"id"`
	Title             string `json:"title"`
	FingerprintSHA256 string `json:"fingerprint_sha256"`
	PublicKey         string `json:"public_key"`
	CreatedAt         string `json:"created_at"`
}

// RepoPolicy represents the typed configuration parsed from repositories.policy_json.
type RepoPolicy struct {
	AllowOperatorApproveAgent     bool     `json:"allow_operator_approve_agent"`
	AllowHumanSelfApprove         bool     `json:"allow_human_self_approve"`
	RequirePlanGate               bool     `json:"require_plan_gate"`
	RequireVerification           bool     `json:"require_verification"`
	RequireHITLUntaintBeforeWrite bool     `json:"require_hitl_untaint_before_write"`
	AllowCleanAgentsMDEdit        bool     `json:"allow_clean_agents_md_edit"`
	SensitivePathGlobs            []string `json:"sensitive_path_globs,omitempty"`
	ProtectedBranches             []string `json:"protected_branches,omitempty"`
	DebounceWindowSec             int      `json:"debounce_window_sec"`
	ReadDenyPathGlobs             []string `json:"read_deny_path_globs,omitempty"`
	SecretScanPushEnabled         *bool    `json:"secret_scan_push_enabled,omitempty"`
	RequireAttestationOnMerge     bool     `json:"require_attestation_on_merge,omitempty"`
	RequireCodeOwners             bool     `json:"require_codeowners,omitempty"`
}

// EffectiveSecretScanPush resolves whether push secret scanning is active for this
// repository, falling back to globalDefault when SecretScanPushEnabled is nil.
func (p RepoPolicy) EffectiveSecretScanPush(globalDefault bool) bool {
	if p.SecretScanPushEnabled != nil {
		return *p.SecretScanPushEnabled
	}
	return globalDefault
}

// DefaultRepoPolicy returns the canonical default repository policy for Phase 1 (v0.1).
func DefaultRepoPolicy() RepoPolicy {
	return RepoPolicy{
		AllowOperatorApproveAgent:     true,
		AllowHumanSelfApprove:         false,
		RequirePlanGate:               true,
		RequireVerification:           true,
		RequireHITLUntaintBeforeWrite: false,
		AllowCleanAgentsMDEdit:        false,
		DebounceWindowSec:             20,
	}
}

// ParseRepoPolicy decodes policy_json into RepoPolicy, starting from DefaultRepoPolicy
// so omitted JSON fields retain their safe defaults.
func ParseRepoPolicy(raw string) (RepoPolicy, error) {
	p := DefaultRepoPolicy()
	if raw == "" || raw == "{}" {
		return p, nil
	}
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return RepoPolicy{}, fmt.Errorf("%w: parse repo policy_json: %v", ErrInvalidInput, err)
	}
	return p, nil
}

// EgressPolicy represents capability_tokens.egress_policy_json.
type EgressPolicy struct {
	Mode      string   `json:"mode"`
	Allowlist []string `json:"allowlist"`
}

// DefaultEgressPolicy returns the fail-closed default egress policy.
func DefaultEgressPolicy() EgressPolicy {
	return EgressPolicy{
		Mode:      "deny_all",
		Allowlist: []string{},
	}
}

// VerificationArtifact represents an entry in verification_bundles.artifacts_json.
type VerificationArtifact struct {
	Kind       string `json:"kind"`
	BlobSHA256 string `json:"blob_sha256"`
	SizeBytes  int64  `json:"size_bytes"`
	MimeType   string `json:"mime_type"`
	URI        string `json:"uri"`
}

// DiagnosticAnnotation represents a structured compiler, linter, test, or SAST finding
// anchored to a source file and line range in a VerificationBundle.
type DiagnosticAnnotation struct {
	Path      string             `json:"path"`
	StartLine int                `json:"start_line"`
	EndLine   int                `json:"end_line,omitempty"`
	Column    int                `json:"column,omitempty"`
	Severity  DiagnosticSeverity `json:"severity"`
	Code      string             `json:"code,omitempty"`
	Source    string             `json:"source,omitempty"`
	Message   string             `json:"message"`
}

// FileCoverage captures per-file line coverage metrics inside a CoverageReport.
type FileCoverage struct {
	Path              string  `json:"path"`
	LinesTotal        int     `json:"lines_total"`
	LinesCovered      int     `json:"lines_covered"`
	LineRatePct       float64 `json:"line_rate_pct"`
	UncoveredLines    []int   `json:"uncovered_lines,omitempty"`
	ChangedLinesTotal int     `json:"changed_lines_total,omitempty"`
	ChangedCovered    int     `json:"changed_covered,omitempty"`
}

// CoverageReport captures aggregate and per-file coverage results for a VerificationBundle.
type CoverageReport struct {
	Format          string         `json:"format,omitempty"`
	TotalLines      int            `json:"total_lines"`
	CoveredLines    int            `json:"covered_lines"`
	LineRatePct     float64        `json:"line_rate_pct"`
	BaseLineRatePct *float64       `json:"base_line_rate_pct,omitempty"`
	DeltaPct        *float64       `json:"delta_pct,omitempty"`
	Files           []FileCoverage `json:"files,omitempty"`
}

// 1. User maps to the `users` table.
type User struct {
	ID                string   `json:"id"`
	Username          string   `json:"username"`
	Email             string   `json:"email"`
	DisplayName       string   `json:"display_name"`
	PasswordHash      *string  `json:"-"`
	Role              UserRole `json:"role"`
	IsActive          bool     `json:"is_active"`
	SSHPublicKeysJSON string   `json:"ssh_public_keys_json"`
	CreatedAt         string   `json:"created_at"`
	UpdatedAt         string   `json:"updated_at"`
}

// 2. AgentIdentity maps to the `agent_identities` table.
type AgentIdentity struct {
	ID            string    `json:"id"`
	OwnerUserID   *string   `json:"owner_user_id,omitempty"`
	Slug          string    `json:"slug"`
	DisplayName   string    `json:"display_name"`
	AgentKind     AgentKind `json:"agent_kind"`
	RuntimeFamily string    `json:"runtime_family"`
	DefaultModel  *string   `json:"default_model,omitempty"`
	AgentCardJSON string    `json:"agent_card_json"`
	PublicKeyPEM  *string   `json:"public_key_pem,omitempty"`
	IsActive      bool      `json:"is_active"`
	CreatedAt     string    `json:"created_at"`
	UpdatedAt     string    `json:"updated_at"`
}

// 3. Repository maps to the `repositories` table.
type Repository struct {
	ID                 string           `json:"id"`
	OwnerID            string           `json:"owner_id"`
	OwnerSlug          string           `json:"owner_slug"`
	Name               string           `json:"name"`
	Description        string           `json:"description"`
	Visibility         RepoVisibility   `json:"visibility"`
	DefaultBranch      string           `json:"default_branch"`
	StorageRelPath     string           `json:"storage_rel_path"`
	AgentsMDSHA256     *string          `json:"agents_md_sha256,omitempty"`
	AgentsMDCached     string           `json:"agents_md_cached"`
	PolicyJSON         string           `json:"policy_json"`
	MirrorEnabled      bool             `json:"mirror_enabled"`
	MirrorUpstreamURL  *string          `json:"mirror_upstream_url,omitempty"`
	MirrorAuthKind     MirrorAuthKind   `json:"mirror_auth_kind"`
	MirrorAuthRef      *string          `json:"mirror_auth_ref,omitempty"`
	MirrorIntervalSec  int              `json:"mirror_interval_sec"`
	MirrorLastSyncedAt *string          `json:"mirror_last_synced_at,omitempty"`
	MirrorLastStatus   MirrorSyncStatus `json:"mirror_last_status"`
	MirrorLastError    *string          `json:"mirror_last_error,omitempty"`
	HeadCommitSHA             *string          `json:"head_commit_sha,omitempty"`
	JJLastOpID                *string          `json:"jj_last_op_id,omitempty"`
	IsArchived                bool             `json:"is_archived"`
	OrgID                     *string          `json:"org_id,omitempty"`
	MirrorProvider            string           `json:"mirror_provider,omitempty"`
	MirrorUpstreamTrunkBranch string           `json:"mirror_upstream_trunk_branch,omitempty"`
	MirrorWebhookSecretRef    string           `json:"mirror_webhook_secret_ref,omitempty"`
	MirrorBidirectional       bool             `json:"mirror_bidirectional,omitempty"`
	MirrorRemoteAPIBase       string           `json:"mirror_remote_api_base,omitempty"`
	CreatedAt                 string           `json:"created_at"`
	UpdatedAt                 string           `json:"updated_at"`
}

// Slug returns the canonical "{owner_slug}/{name}" identifier.
func (r *Repository) Slug() string {
	return r.OwnerSlug + "/" + r.Name
}

// Policy parses PolicyJSON into a typed RepoPolicy.
func (r *Repository) Policy() (RepoPolicy, error) {
	return ParseRepoPolicy(r.PolicyJSON)
}

// 4. Intent maps to the `intents` table.
type Intent struct {
	ID                     string           `json:"id"`
	RepoID                 string           `json:"repo_id"`
	SequenceNo             int64            `json:"sequence_no"`
	Title                  string           `json:"title"`
	SpecMarkdown           string           `json:"spec_markdown"`
	OriginKind             IntentOriginKind `json:"origin_kind"`
	ExternalRef            *string          `json:"external_ref,omitempty"`
	Status                 IntentStatus     `json:"status"`
	PlanMarkdown           string           `json:"plan_markdown"`
	PlanStructuredJSON     string           `json:"plan_structured_json"`
	PlanDigestSHA256       *string          `json:"plan_digest_sha256,omitempty"`
	PlanVersion            int              `json:"plan_version"`
	CreatedByUserID        string           `json:"created_by_user_id"`
	AssignedAgentID        *string          `json:"assigned_agent_id,omitempty"`
	PlanProposedByAgentID  *string          `json:"plan_proposed_by_agent_id,omitempty"`
	PlanProposedAt         *string          `json:"plan_proposed_at,omitempty"`
	PlanApprovedByUserID   *string          `json:"plan_approved_by_user_id,omitempty"`
	PlanApprovedAt         *string          `json:"plan_approved_at,omitempty"`
	AcceptanceCriteriaJSON string           `json:"acceptance_criteria_json"`
	IsTainted              bool             `json:"is_tainted"`
	CompletedAt            *string          `json:"completed_at,omitempty"`
	CreatedAt              string           `json:"created_at"`
	UpdatedAt              string           `json:"updated_at"`
}

// 5. CapabilityToken maps to the `capability_tokens` table.
type CapabilityToken struct {
	ID                     string       `json:"id"`
	TokenKind              TokenKind    `json:"token_kind"`
	TokenPrefix            TokenPrefix  `json:"token_prefix"`
	TokenHint              string       `json:"token_hint"`
	TokenHash              string       `json:"-"`
	OperatorID             string       `json:"operator_id"`
	AgentIdentityID        *string      `json:"agent_identity_id,omitempty"`
	RepoID                 *string      `json:"repo_id,omitempty"`
	IntentID               *string      `json:"intent_id,omitempty"`
	Scopes                 []Scope      `json:"scopes"`
	WritePathGlobs         []string     `json:"write_path_globs"`
	DenyPathGlobs          []string     `json:"deny_path_globs"`
	AllowedBranches        []string     `json:"allowed_branches"`
	EgressPolicy           EgressPolicy `json:"egress_policy"`
	MaxCostUSD             *float64     `json:"max_cost_usd,omitempty"`
	MaxTokens              *int64       `json:"max_tokens,omitempty"`
	MaxVerificationRuns    *int         `json:"max_verification_runs,omitempty"`
	MaxConcurrentSandboxes int          `json:"max_concurrent_sandboxes"`
	TaintState             TaintState   `json:"taint_state"`
	TaintedAt              *string      `json:"tainted_at,omitempty"`
	TaintReason            *string      `json:"taint_reason,omitempty"`
	ExpiresAt              string       `json:"expires_at"`
	RevokedAt              *string      `json:"revoked_at,omitempty"`
	LastUsedAt             *string      `json:"last_used_at,omitempty"`
	CreatedAt              string       `json:"created_at"`
}

// HasScope reports whether the token grants the given Scope.
func (t *CapabilityToken) HasScope(scope Scope) bool {
	return slices.Contains(t.Scopes, scope)
}

// ToClaims projects a persisted CapabilityToken into runtime TokenClaims.
func (t *CapabilityToken) ToClaims(repoSlug string) TokenClaims {
	scopes := make([]string, len(t.Scopes))
	for i, s := range t.Scopes {
		scopes[i] = string(s)
	}
	var agentID string
	if t.AgentIdentityID != nil {
		agentID = *t.AgentIdentityID
	}
	var repoID string
	if t.RepoID != nil {
		repoID = *t.RepoID
	}
	var taintReason string
	if t.TaintReason != nil {
		taintReason = *t.TaintReason
	}
	return TokenClaims{
		TokenID:             t.ID,
		TokenKind:           t.TokenKind,
		OperatorID:          t.OperatorID,
		AgentIdentityID:     agentID,
		RepoID:              repoID,
		RepoSlug:            repoSlug,
		IntentID:            t.IntentID,
		Scopes:              scopes,
		PathGlobs:           slices.Clone(t.WritePathGlobs),
		DenyPathGlobs:       slices.Clone(t.DenyPathGlobs),
		AllowedBranches:     slices.Clone(t.AllowedBranches),
		MaxTokenBudget:      t.MaxTokens,
		MaxCostUSD:          t.MaxCostUSD,
		MaxVerificationRuns: t.MaxVerificationRuns,
		TaintState:          t.TaintState,
		TaintReason:         taintReason,
		ExpiresAt:           t.ExpiresAt,
	}
}

// 6. ChangeStack maps to the `change_stacks` table.
type ChangeStack struct {
	ID              string          `json:"id"`
	RepoID          string          `json:"repo_id"`
	IntentID        *string         `json:"intent_id,omitempty"`
	SequenceNo      int64           `json:"sequence_no"`
	Title           string          `json:"title"`
	Description     string          `json:"description"`
	TargetBranch    string          `json:"target_branch"`
	BaseCommitSHA   string          `json:"base_commit_sha"`
	Status          StackStatus     `json:"status"`
	SourceKind      StackSourceKind `json:"source_kind"`
	SourceRef       *string         `json:"source_ref,omitempty"`
	OperatorID      string          `json:"operator_id"`
	AgentIdentityID *string         `json:"agent_identity_id,omitempty"`
	IsSelected      bool            `json:"is_selected"`
	Rank            *int            `json:"rank,omitempty"`
	HeadJJChangeID  *string         `json:"head_jj_change_id,omitempty"`
	MergeCommitSHA  *string         `json:"merge_commit_sha,omitempty"`
	MergedByUserID  *string         `json:"merged_by_user_id,omitempty"`
	MergedAt        *string         `json:"merged_at,omitempty"`
	ClosedAt        *string         `json:"closed_at,omitempty"`
	CreatedAt       string          `json:"created_at"`
	UpdatedAt       string          `json:"updated_at"`
}

// 7. Change maps to the `changes` table.
type Change struct {
	ID                       string             `json:"id"`
	RepoID                   string             `json:"repo_id"`
	StackID                  string             `json:"stack_id"`
	JJChangeID               string             `json:"jj_change_id"`
	ParentChangeID           *string            `json:"parent_change_id,omitempty"`
	Position                 int                `json:"position"`
	Title                    string             `json:"title"`
	Description              string             `json:"description"`
	CurrentRevisionID        *string            `json:"current_revision_id,omitempty"`
	CurrentRevisionNo        int                `json:"current_revision_no"`
	CurrentCommitSHA         string             `json:"current_commit_sha"`
	CurrentTreeSHA           string             `json:"current_tree_sha"`
	ConflictState            ConflictState      `json:"conflict_state"`
	ConflictPaths            []string           `json:"conflict_paths"`
	ReviewState              ReviewState        `json:"review_state"`
	LatestVerificationStatus VerificationStatus `json:"latest_verification_status"`
	OperatorID               string             `json:"operator_id"`
	AgentIdentityID          *string            `json:"agent_identity_id,omitempty"`
	TaintedOrigin            bool               `json:"tainted_origin"`
	Additions                int                `json:"additions"`
	Deletions                int                `json:"deletions"`
	FilesChanged             int                `json:"files_changed"`
	MergedAt                 *string            `json:"merged_at,omitempty"`
	CreatedAt                string             `json:"created_at"`
	UpdatedAt                string             `json:"updated_at"`
}

// 8. AgentRun maps to the `agent_runs` table.
type AgentRun struct {
	ID                   string           `json:"id"`
	RepoID               string           `json:"repo_id"`
	IntentID             *string          `json:"intent_id,omitempty"`
	StackID              *string          `json:"stack_id,omitempty"`
	ChangeID             *string          `json:"change_id,omitempty"`
	OperatorID           string           `json:"operator_id"`
	AgentIdentityID      string           `json:"agent_identity_id"`
	CapabilityTokenID    *string          `json:"capability_token_id,omitempty"`
	OTelTraceID          *string          `json:"otel_trace_id,omitempty"`
	OTelRootSpanID       *string          `json:"otel_root_span_id,omitempty"`
	GenAIProvider        string           `json:"gen_ai_provider"`
	GenAIRequestModel    string           `json:"gen_ai_request_model"`
	GenAIResponseModel   *string          `json:"gen_ai_response_model,omitempty"`
	Status               AgentRunStatus   `json:"status"`
	InputTokens          int64            `json:"input_tokens"`
	OutputTokens         int64            `json:"output_tokens"`
	CacheReadTokens      int64            `json:"cache_read_tokens"`
	CostUSD              float64          `json:"cost_usd"`
	DurationMS           int64            `json:"duration_ms"`
	PromptDigestSHA256   *string          `json:"prompt_digest_sha256,omitempty"`
	TrajectoryFormat     TrajectoryFormat `json:"trajectory_format"`
	TrajectoryBlobSHA256 *string          `json:"trajectory_blob_sha256,omitempty"`
	TrajectorySizeBytes  int64            `json:"trajectory_size_bytes"`
	AgentTraceJSON       string           `json:"agent_trace_json"`
	SummaryText          string           `json:"summary_text"`
	ErrorMessage         *string          `json:"error_message,omitempty"`
	StartedAt            string           `json:"started_at"`
	EndedAt              *string          `json:"ended_at,omitempty"`
	CreatedAt            string           `json:"created_at"`
	UpdatedAt            string           `json:"updated_at"`
}

// 9. ChangeRevision maps to the `change_revisions` table.
type ChangeRevision struct {
	ID               string        `json:"id"`
	RepoID           string        `json:"repo_id"`
	ChangeID         string        `json:"change_id"`
	RevisionNo       int           `json:"revision_no"`
	CommitSHA        string        `json:"commit_sha"`
	TreeSHA          string        `json:"tree_sha"`
	ParentCommitSHAs []string      `json:"parent_commit_shas"`
	JJOpID           *string       `json:"jj_op_id,omitempty"`
	OperatorID       string        `json:"operator_id"`
	AgentIdentityID  *string       `json:"agent_identity_id,omitempty"`
	AgentRunID       *string       `json:"agent_run_id,omitempty"`
	ChangeSource     ChangeSource  `json:"change_source"`
	ConflictState    ConflictState `json:"conflict_state"`
	IsDivergent      bool          `json:"is_divergent"`
	TaintedOrigin    bool          `json:"tainted_origin"`
	CommitMessage    string        `json:"commit_message"`
	TouchedPaths     []string      `json:"touched_paths"`
	ProvenanceJSON   string        `json:"provenance_json"`
	CreatedAt        string        `json:"created_at"`
}

// 10. ReviewDecision maps to the `review_decisions` table.
type ReviewDecision struct {
	ID                       string              `json:"id"`
	RepoID                   string              `json:"repo_id"`
	ChangeID                 string              `json:"change_id"`
	ChangeRevisionID         string              `json:"change_revision_id"`
	ReviewerUserID           string              `json:"reviewer_user_id"`
	ReviewerAgentID          *string             `json:"reviewer_agent_id,omitempty"`
	Decision                 ReviewDecisionValue `json:"decision"`
	ApprovedTreeSHA          string              `json:"approved_tree_sha"`
	AcknowledgeTaintedOrigin bool                `json:"acknowledge_tainted_origin"`
	Body                     string              `json:"body"`
	IsSuperseded             bool                `json:"is_superseded"`
	CreatedAt                string              `json:"created_at"`
	UpdatedAt                string              `json:"updated_at"`
}

// 11. ReviewComment maps to the `review_comments` table.
type ReviewComment struct {
	ID               string          `json:"id"`
	RepoID           string          `json:"repo_id"`
	ChangeID         string          `json:"change_id"`
	ChangeRevisionID string          `json:"change_revision_id"`
	ParentCommentID  *string         `json:"parent_comment_id,omitempty"`
	AuthorUserID     string          `json:"author_user_id"`
	AuthorAgentID    *string         `json:"author_agent_id,omitempty"`
	FilePath         *string         `json:"file_path,omitempty"`
	LineStart        *int            `json:"line_start,omitempty"`
	LineEnd          *int            `json:"line_end,omitempty"`
	Side             *CommentSide    `json:"side,omitempty"`
	AnchorHunkHash   *string         `json:"anchor_hunk_hash,omitempty"`
	BodyMarkdown     string          `json:"body_markdown"`
	Severity         CommentSeverity `json:"severity"`
	Status           CommentStatus   `json:"status"`
	ResolvedByUserID       *string         `json:"resolved_by_user_id,omitempty"`
	ResolvedAt             *string         `json:"resolved_at,omitempty"`
	SuggestedPatch         string          `json:"suggested_patch,omitempty"`
	SuggestionAppliedRevID string          `json:"suggestion_applied_rev_id,omitempty"`
	CreatedAt              string          `json:"created_at"`
	UpdatedAt              string          `json:"updated_at"`
}

// 12. VerificationBundle maps to the `verification_bundles` table.
type VerificationBundle struct {
	ID                    string                 `json:"id"`
	RepoID                string                 `json:"repo_id"`
	StackID               string                 `json:"stack_id"`
	ChangeID              string                 `json:"change_id"`
	ChangeRevisionID      string                 `json:"change_revision_id"`
	IntentID              *string                `json:"intent_id,omitempty"`
	AgentRunID            *string                `json:"agent_run_id,omitempty"`
	CommitSHA             string                 `json:"commit_sha"`
	TreeSHA               string                 `json:"tree_sha"`
	RunnerKind            RunnerKind             `json:"runner_kind"`
	Status                VerificationStatus     `json:"status"`
	TriggeredByUserID     *string                `json:"triggered_by_user_id,omitempty"`
	TriggeredByAgentID    *string                `json:"triggered_by_agent_id,omitempty"`
	TriggeredByTokenID    *string                `json:"triggered_by_token_id,omitempty"`
	EnvironmentDigest     string                 `json:"environment_digest"`
	NetworkPolicy         NetworkPolicy          `json:"network_policy"`
	Command               []string               `json:"command"`
	DaggerCacheHit        bool                   `json:"dagger_cache_hit"`
	ExitCode              *int                   `json:"exit_code,omitempty"`
	DurationMS            *int64                 `json:"duration_ms,omitempty"`
	TestsTotal            int                    `json:"tests_total"`
	TestsPassed           int                    `json:"tests_passed"`
	TestsFailed           int                    `json:"tests_failed"`
	TestsSkipped          int                    `json:"tests_skipped"`
	CoverageDeltaPct      *float64               `json:"coverage_delta_pct,omitempty"`
	FlakyTests            []string               `json:"flaky_tests"`
	SASTSummaryJSON       string                 `json:"sast_summary_json"`
	StdoutBlobSHA256      *string                `json:"stdout_blob_sha256,omitempty"`
	StdoutSizeBytes       int64                  `json:"stdout_size_bytes"`
	StderrBlobSHA256      *string                `json:"stderr_blob_sha256,omitempty"`
	StderrSizeBytes       int64                  `json:"stderr_size_bytes"`
	Artifacts             []VerificationArtifact `json:"artifacts"`
	AttestationFormat     AttestationFormat      `json:"attestation_format"`
	AttestationBlobSHA256 *string                `json:"attestation_blob_sha256,omitempty"`
	ExternalRunURL        *string                `json:"external_run_url,omitempty"`
	Diagnostics           []DiagnosticAnnotation `json:"diagnostics,omitempty"`
	CoverageReport        *CoverageReport        `json:"coverage_report,omitempty"`
	StartedAt             *string                `json:"started_at,omitempty"`
	FinishedAt            *string                `json:"finished_at,omitempty"`
	CreatedAt             string                 `json:"created_at"`
	UpdatedAt             string                 `json:"updated_at"`
}

// 13. ContextSnapshot maps to the `context_snapshots` table.
type ContextSnapshot struct {
	ID                 string                `json:"id"`
	RepoID             string                `json:"repo_id"`
	BranchName         string                `json:"branch_name"`
	CommitSHA          string                `json:"commit_sha"`
	TreeSHA            string                `json:"tree_sha"`
	IndexKind          ContextIndexKind      `json:"index_kind"`
	Status             ContextSnapshotStatus `json:"status"`
	TokenBudget        int                   `json:"token_budget"`
	TokenCount         int                   `json:"token_count"`
	FileCount          int                   `json:"file_count"`
	SymbolCount        int                   `json:"symbol_count"`
	SummaryInline      string                `json:"summary_inline"`
	SnapshotBlobSHA256 *string               `json:"snapshot_blob_sha256,omitempty"`
	SnapshotSizeBytes  int64                 `json:"snapshot_size_bytes"`
	BuildDurationMS    int64                 `json:"build_duration_ms"`
	ErrorMessage       *string               `json:"error_message,omitempty"`
	CreatedAt          string                `json:"created_at"`
}

// 14. AuditEvent maps to the `audit_events` append-only table.
type AuditEvent struct {
	ID                string        `json:"id"`
	RepoID            *string       `json:"repo_id,omitempty"`
	ActorUserID       *string       `json:"actor_user_id,omitempty"`
	ActorAgentID      *string       `json:"actor_agent_id,omitempty"`
	CapabilityTokenID *string       `json:"capability_token_id,omitempty"`
	EventType         string        `json:"event_type"`
	Severity          AuditSeverity `json:"severity"`
	ResourceType      string        `json:"resource_type"`
	ResourceID        *string       `json:"resource_id,omitempty"`
	Outcome           AuditOutcome  `json:"outcome"`
	ClientIP          *string       `json:"client_ip,omitempty"`
	RequestID         *string       `json:"request_id,omitempty"`
	MetadataJSON      string        `json:"metadata_json"`
	CreatedAt         string        `json:"created_at"`
}

// TokenClaims represents the authenticated request context derived from a capability token or PAT.
// Nil MaxTokenBudget, MaxCostUSD, or MaxVerificationRuns indicate no configured limit.
type TokenClaims struct {
	TokenID             string     `json:"token_id"`
	TokenKind           TokenKind  `json:"token_kind"`
	OperatorID          string     `json:"operator_id"`
	AgentIdentityID     string     `json:"agent_identity_id,omitempty"`
	RepoID              string     `json:"repo_id,omitempty"`
	RepoSlug            string     `json:"repo_slug,omitempty"`
	IntentID            *string    `json:"intent_id,omitempty"`
	Scopes              []string   `json:"scopes"`
	PathGlobs           []string   `json:"path_globs"`
	DenyPathGlobs       []string   `json:"deny_path_globs"`
	AllowedBranches     []string   `json:"allowed_branches,omitempty"`
	MaxTokenBudget      *int64     `json:"max_token_budget,omitempty"`
	MaxCostUSD          *float64   `json:"max_cost_usd,omitempty"`
	MaxVerificationRuns *int       `json:"max_verification_runs,omitempty"`
	TaintState          TaintState `json:"taint_state"`
	TaintReason         string     `json:"taint_reason,omitempty"`
	ExpiresAt           string     `json:"expires_at"`
}

// IsTainted reports whether the token session is tainted or quarantined.
func (c TokenClaims) IsTainted() bool {
	return c.TaintState.IsTainted()
}

// HasScope reports whether the claims include the given scope.
func (c TokenClaims) HasScope(scope Scope) bool {
	return slices.Contains(c.Scopes, string(scope))
}

// ReviewEligibilityVerdict enumerates the outcomes of the Author/Approver isolation check.
type ReviewEligibilityVerdict string

const (
	ReviewEligibilityAllow                              ReviewEligibilityVerdict = "ALLOW"
	ReviewEligibilityDenyAgentApprovalForbidden         ReviewEligibilityVerdict = "DENY_AGENT_APPROVAL_FORBIDDEN"
	ReviewEligibilityDenySameAgentSelfReview            ReviewEligibilityVerdict = "DENY_SAME_AGENT_SELF_REVIEW"
	ReviewEligibilityDenyHumanSelfApproval              ReviewEligibilityVerdict = "DENY_HUMAN_SELF_APPROVAL"
	ReviewEligibilityDenyTaintedOriginAckRequired       ReviewEligibilityVerdict = "DENY_TAINTED_ORIGIN_ACK_REQUIRED"
	ReviewEligibilityDenyRequiresIndependentHumanApprover ReviewEligibilityVerdict = "DENY_REQUIRES_INDEPENDENT_HUMAN_APPROVER"
)

// ReviewEligibilityResult holds the verdict returned by the pre-write Author/Approver check.
type ReviewEligibilityResult struct {
	ChangeID string                   `json:"change_id"`
	Verdict  ReviewEligibilityVerdict `json:"eligibility_verdict"`
}

// Allowed reports whether the review submission is permitted.
func (r ReviewEligibilityResult) Allowed() bool {
	return r.Verdict == ReviewEligibilityAllow
}

// MergeGateChangeCheck captures per-change merge gate evaluation flags for a ChangeStack.
type MergeGateChangeCheck struct {
	ChangeID                    string        `json:"change_id"`
	Position                    int           `json:"position"`
	JJChangeID                  string        `json:"jj_change_id"`
	ConflictState               ConflictState `json:"conflict_state"`
	IsConflictClean             bool          `json:"is_conflict_clean"`
	HasValidHumanApproval       bool          `json:"has_valid_human_approval"`
	NoBlockingChangesRequested  bool          `json:"no_blocking_changes_requested"`
	NoOpenBlockingComments      bool          `json:"no_open_blocking_comments"`
	HasLatestPassedVerification bool          `json:"has_latest_passed_verification"`
	IntentGateSatisfied         bool          `json:"intent_gate_satisfied"`
}

// Passed reports whether every merge gate check succeeded for this change.
func (c MergeGateChangeCheck) Passed() bool {
	return c.IsConflictClean &&
		c.HasValidHumanApproval &&
		c.NoBlockingChangesRequested &&
		c.NoOpenBlockingComments &&
		c.HasLatestPassedVerification &&
		c.IntentGateSatisfied
}

// MergeGateResult aggregates stack-level merge readiness across all ordered changes.
type MergeGateResult struct {
	StackID string                 `json:"stack_id"`
	Passed  bool                   `json:"passed"`
	Changes []MergeGateChangeCheck `json:"changes"`
}

// 15. UserSession maps to the `user_sessions` table.
type UserSession struct {
	SessionID string  `json:"session_id"`
	UserID    string  `json:"user_id"`
	TokenHash string  `json:"-"`
	CSRFToken string  `json:"csrf_token"`
	UserAgent string  `json:"user_agent"`
	IPAddr    string  `json:"ip_addr"`
	ExpiresAt string  `json:"expires_at"`
	RevokedAt *string `json:"revoked_at,omitempty"`
	CreatedAt string  `json:"created_at"`
}

// 16. Organization maps to the `organizations` table.
type Organization struct {
	OrgID           string `json:"org_id"`
	Slug            string `json:"slug"`
	DisplayName     string `json:"display_name"`
	Description     string `json:"description"`
	PolicyJSON      string `json:"policy_json"`
	CreatedByUserID string `json:"created_by_user_id"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
}

// 17. OrgMember maps to the `organization_members` table.
type OrgMember struct {
	OrgID     string  `json:"org_id"`
	UserID    string  `json:"user_id"`
	Role      OrgRole `json:"role"`
	CreatedAt string  `json:"created_at"`
}

// 18. Team maps to the `teams` table.
type Team struct {
	TeamID       string  `json:"team_id"`
	OrgID        string  `json:"org_id"`
	Slug         string  `json:"slug"`
	Name         string  `json:"name"`
	Description  string  `json:"description"`
	ParentTeamID *string `json:"parent_team_id,omitempty"`
	CreatedAt    string  `json:"created_at"`
	UpdatedAt    string  `json:"updated_at"`
}

// 19. TeamMember maps to the `team_members` table.
type TeamMember struct {
	TeamID    string   `json:"team_id"`
	UserID    string   `json:"user_id"`
	Role      TeamRole `json:"role"`
	CreatedAt string   `json:"created_at"`
}

// 20. RepoCollaborator maps to the `repository_collaborators` table.
type RepoCollaborator struct {
	RepoID     string         `json:"repo_id"`
	UserID     string         `json:"user_id"`
	Permission RepoPermission `json:"permission"`
	CreatedAt  string         `json:"created_at"`
	UpdatedAt  string         `json:"updated_at"`
}

// 21. RepoTeamAccess maps to the `repository_teams` table.
type RepoTeamAccess struct {
	RepoID     string         `json:"repo_id"`
	TeamID     string         `json:"team_id"`
	Permission RepoPermission `json:"permission"`
	CreatedAt  string         `json:"created_at"`
	UpdatedAt  string         `json:"updated_at"`
}

// 22. Release maps to the `releases` table.
type Release struct {
	ReleaseID             string  `json:"release_id"`
	RepoID                string  `json:"repo_id"`
	TagName               string  `json:"tag_name"`
	TargetCommitish       string  `json:"target_commitish"`
	Name                  string  `json:"name"`
	BodyMarkdown          string  `json:"body_markdown"`
	IsDraft               bool    `json:"is_draft"`
	IsPrerelease          bool    `json:"is_prerelease"`
	IsImmutable           bool    `json:"is_immutable"`
	AttestationBlobSHA256 string  `json:"attestation_blob_sha256,omitempty"`
	CreatedByUserID       string  `json:"created_by_user_id"`
	PublishedAt           *string `json:"published_at,omitempty"`
	CreatedAt             string  `json:"created_at"`
	UpdatedAt             string  `json:"updated_at"`
}

// 23. ReleaseAsset maps to the `release_assets` table.
type ReleaseAsset struct {
	AssetID       string `json:"asset_id"`
	ReleaseID     string `json:"release_id"`
	RepoID        string `json:"repo_id"`
	Name          string `json:"name"`
	ContentType   string `json:"content_type"`
	SizeBytes     int64  `json:"size_bytes"`
	BlobSHA256    string `json:"blob_sha256"`
	DownloadCount int64  `json:"download_count"`
	CreatedAt     string `json:"created_at"`
}

// 24. OutboundWebhook maps to the `outbound_webhooks` table.
type OutboundWebhook struct {
	WebhookID       string   `json:"webhook_id"`
	RepoID          string   `json:"repo_id"`
	URL             string   `json:"url"`
	Secret          string   `json:"-"`
	Events          []string `json:"events"`
	IsActive        bool     `json:"is_active"`
	CreatedByUserID string   `json:"created_by_user_id"`
	CreatedAt       string   `json:"created_at"`
	UpdatedAt       string   `json:"updated_at"`
}

// 25. WebhookDelivery maps to the `webhook_deliveries` table.
type WebhookDelivery struct {
	DeliveryID   string  `json:"delivery_id"`
	WebhookID    string  `json:"webhook_id"`
	RepoID       string  `json:"repo_id"`
	EventType    string  `json:"event_type"`
	PayloadJSON  string  `json:"payload_json"`
	StatusCode   int     `json:"status_code"`
	ResponseBody string  `json:"response_body"`
	AttemptCount int     `json:"attempt_count"`
	DeliveredAt  *string `json:"delivered_at,omitempty"`
	ErrorMessage string  `json:"error_message,omitempty"`
	CreatedAt    string  `json:"created_at"`
}

// 26. Notification maps to the `notifications` table.
type Notification struct {
	NotificationID string  `json:"notification_id"`
	UserID         string  `json:"user_id"`
	RepoID         *string `json:"repo_id,omitempty"`
	Kind           string  `json:"kind"`
	Title          string  `json:"title"`
	Body           string  `json:"body"`
	TargetType     string  `json:"target_type"`
	TargetID       string  `json:"target_id"`
	IsRead         bool    `json:"is_read"`
	ReadAt         *string `json:"read_at,omitempty"`
	CreatedAt      string  `json:"created_at"`
}

// 27. IdempotencyRecord maps to the `idempotency_records` table.
type IdempotencyRecord struct {
	CacheKey     string `json:"cache_key"`
	Method       string `json:"method"`
	Path         string `json:"path"`
	RequestHash  string `json:"request_hash"`
	StatusCode   int    `json:"status_code"`
	ContentType  string `json:"content_type"`
	ResponseBody []byte `json:"response_body"`
	ExpiresAt    string `json:"expires_at"`
	CreatedAt    string `json:"created_at"`
}

// 28. RepoMemoryEntry maps to the `repo_memory_entries` table.
type RepoMemoryEntry struct {
	MemoryID    string `json:"memory_id"`
	RepoID      string `json:"repo_id"`
	Key         string `json:"key"`
	Category    string `json:"category"`
	Content     string `json:"content"`
	SourceRunID string `json:"source_run_id,omitempty"`
	UpdatedBy   string `json:"updated_by,omitempty"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

// AuditEventFilter defines query criteria for ListGlobalAuditEvents.
type AuditEventFilter struct {
	RepoID       string
	ActorUserID  string
	ActorAgentID string
	EventType    string
	Severity     AuditSeverity
	Outcome      AuditOutcome
	ResourceType string
	ResourceID   string
	Since        string
	Until        string
	Cursor       string
	Limit        int
}
