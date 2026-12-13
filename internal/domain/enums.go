package domain

import "slices"

// IntentStatus represents the lifecycle state of an Intent/Spec.
type IntentStatus string

const (
	IntentDraft        IntentStatus = "draft"
	IntentPlanPending  IntentStatus = "plan_pending"
	IntentPlanApproved IntentStatus = "plan_approved"
	IntentInProgress   IntentStatus = "in_progress"
	IntentCompleted    IntentStatus = "completed"
	IntentAbandoned    IntentStatus = "abandoned"
)

func (s IntentStatus) Valid() bool {
	switch s {
	case IntentDraft, IntentPlanPending, IntentPlanApproved, IntentInProgress, IntentCompleted, IntentAbandoned:
		return true
	default:
		return false
	}
}

// StackStatus represents the lifecycle state of a ChangeStack.
type StackStatus string

const (
	StackOpen    StackStatus = "open"
	StackMerging StackStatus = "merging"
	StackMerged  StackStatus = "merged"
	StackClosed  StackStatus = "closed"
)

func (s StackStatus) Valid() bool {
	switch s {
	case StackOpen, StackMerging, StackMerged, StackClosed:
		return true
	default:
		return false
	}
}

// ConflictState indicates whether a Change or ChangeRevision currently carries Jujutsu conflicts.
type ConflictState string

const (
	ConflictClean      ConflictState = "clean"
	ConflictConflicted ConflictState = "conflicted"
)

func (c ConflictState) Valid() bool {
	return c == ConflictClean || c == ConflictConflicted
}

// ReviewState tracks the review lifecycle of a Change.
type ReviewState string

const (
	ReviewPending          ReviewState = "pending"
	ReviewChangesRequested ReviewState = "changes_requested"
	ReviewApproved         ReviewState = "approved"
	ReviewMerged           ReviewState = "merged"
)

func (r ReviewState) Valid() bool {
	switch r {
	case ReviewPending, ReviewChangesRequested, ReviewApproved, ReviewMerged:
		return true
	default:
		return false
	}
}

// VerificationStatus tracks the execution verdict of a VerificationBundle.
type VerificationStatus string

const (
	VerificationPending VerificationStatus = "pending"
	VerificationPassed  VerificationStatus = "passed"
	VerificationFailed  VerificationStatus = "failed"
	VerificationFlaky   VerificationStatus = "flaky"
)

func (v VerificationStatus) Valid() bool {
	switch v {
	case VerificationPending, VerificationPassed, VerificationFailed, VerificationFlaky:
		return true
	default:
		return false
	}
}

// RunnerKind identifies the verification sandbox adapter.
type RunnerKind string

const (
	RunnerRootlessContainer RunnerKind = "rootless_container"
	RunnerDagger            RunnerKind = "dagger"
	RunnerExternalWebhook   RunnerKind = "external_webhook"
)

func (r RunnerKind) Valid() bool {
	switch r {
	case RunnerRootlessContainer, RunnerDagger, RunnerExternalWebhook:
		return true
	default:
		return false
	}
}

// UserRole identifies the authorization role of a human user.
type UserRole string

const (
	UserRoleAdmin  UserRole = "admin"
	UserRoleMember UserRole = "member"
	UserRoleViewer UserRole = "viewer"
)

func (u UserRole) Valid() bool {
	switch u {
	case UserRoleAdmin, UserRoleMember, UserRoleViewer:
		return true
	default:
		return false
	}
}

// AgentKind classifies registered first-class agent identities.
type AgentKind string

const (
	AgentKindLocalCLI    AgentKind = "local_cli"
	AgentKindIDEAgent    AgentKind = "ide_agent"
	AgentKindCloudRunner AgentKind = "cloud_runner"
	AgentKindReviewBot   AgentKind = "review_bot"
	AgentKindHealer      AgentKind = "healer"
	AgentKindExternalA2A AgentKind = "external_a2a"
)

func (a AgentKind) Valid() bool {
	switch a {
	case AgentKindLocalCLI, AgentKindIDEAgent, AgentKindCloudRunner, AgentKindReviewBot, AgentKindHealer, AgentKindExternalA2A:
		return true
	default:
		return false
	}
}

// TokenKind distinguishes scoped agent capability tokens from human CLI PATs.
type TokenKind string

const (
	TokenKindAgentCapability TokenKind = "agent_capability"
	TokenKindHumanCLIPAT     TokenKind = "human_cli_pat"
)

func (t TokenKind) Valid() bool {
	return t == TokenKindAgentCapability || t == TokenKindHumanCLIPAT
}

// TokenPrefix defines the canonical bearer token prefixes.
type TokenPrefix string

const (
	TokenPrefixAgentCapability TokenPrefix = "vsc_"
	TokenPrefixHumanCLIPAT     TokenPrefix = "vsp_"
)

func (p TokenPrefix) Valid() bool {
	return p == TokenPrefixAgentCapability || p == TokenPrefixHumanCLIPAT
}

// TaintState models sticky Lethal-Trifecta taint tracking on capability tokens.
type TaintState string

const (
	TaintClean       TaintState = "clean"
	TaintTainted     TaintState = "tainted"
	TaintQuarantined TaintState = "quarantined"
)

func (t TaintState) Valid() bool {
	return t == TaintClean || t == TaintTainted || t == TaintQuarantined
}

// IsTainted reports whether the state represents a tainted or quarantined session.
func (t TaintState) IsTainted() bool {
	return t != TaintClean
}

// ReviewDecisionValue captures allowed review decision outcomes.
type ReviewDecisionValue string

const (
	ReviewDecisionApproved         ReviewDecisionValue = "approved"
	ReviewDecisionChangesRequested ReviewDecisionValue = "changes_requested"
	ReviewDecisionCommented        ReviewDecisionValue = "commented"
)

func (d ReviewDecisionValue) Valid() bool {
	switch d {
	case ReviewDecisionApproved, ReviewDecisionChangesRequested, ReviewDecisionCommented:
		return true
	default:
		return false
	}
}

// PlanDecisionValue captures allowed HITL-1 plan gate decisions.
type PlanDecisionValue string

const (
	PlanDecisionApprove         PlanDecisionValue = "approve"
	PlanDecisionRequestRevision PlanDecisionValue = "request_revision"
	PlanDecisionAbandon         PlanDecisionValue = "abandon"
)

func (d PlanDecisionValue) Valid() bool {
	switch d {
	case PlanDecisionApprove, PlanDecisionRequestRevision, PlanDecisionAbandon:
		return true
	default:
		return false
	}
}

// Scope represents a fine-grained capability token permission scope.
type Scope string

const (
	ScopeReadRepo            Scope = "read:repo"
	ScopeReadExternalContext Scope = "read:external_context"
	ScopeWriteIntentPlan     Scope = "write:intent_plan"
	ScopeWriteChanges        Scope = "write:changes"
	ScopeExecVerify          Scope = "exec:verify"
	ScopeWriteTelemetry      Scope = "write:telemetry"
	ScopeWriteReviewFeedback Scope = "write:review_feedback"
)

func (s Scope) Valid() bool {
	switch s {
	case ScopeReadRepo,
		ScopeReadExternalContext,
		ScopeWriteIntentPlan,
		ScopeWriteChanges,
		ScopeExecVerify,
		ScopeWriteTelemetry,
		ScopeWriteReviewFeedback:
		return true
	default:
		return false
	}
}

// TrustTier distinguishes trusted local content from untrusted external inputs.
type TrustTier string

const (
	TrustTierTrustedLocal      TrustTier = "trusted_local"
	TrustTierUntrustedExternal TrustTier = "untrusted_external"
)

func (t TrustTier) Valid() bool {
	return t == TrustTierTrustedLocal || t == TrustTierUntrustedExternal
}

// RepoVisibility defines repository access visibility.
type RepoVisibility string

const (
	VisibilityPublic   RepoVisibility = "public"
	VisibilityInternal RepoVisibility = "internal"
	VisibilityPrivate  RepoVisibility = "private"
)

func (v RepoVisibility) Valid() bool {
	switch v {
	case VisibilityPublic, VisibilityInternal, VisibilityPrivate:
		return true
	default:
		return false
	}
}

// MirrorAuthKind defines upstream mirror authentication mechanism.
type MirrorAuthKind string

const (
	MirrorAuthNone          MirrorAuthKind = "none"
	MirrorAuthHTTPSTokenEnv MirrorAuthKind = "https_token_env"
	MirrorAuthSSHKeyPath    MirrorAuthKind = "ssh_key_path"
)

func (m MirrorAuthKind) Valid() bool {
	switch m {
	case MirrorAuthNone, MirrorAuthHTTPSTokenEnv, MirrorAuthSSHKeyPath:
		return true
	default:
		return false
	}
}

// MirrorSyncStatus records the latest upstream mirror synchronization outcome.
type MirrorSyncStatus string

const (
	MirrorSyncNever   MirrorSyncStatus = "never"
	MirrorSyncSyncing MirrorSyncStatus = "syncing"
	MirrorSyncOK      MirrorSyncStatus = "ok"
	MirrorSyncFailed  MirrorSyncStatus = "failed"
)

func (m MirrorSyncStatus) Valid() bool {
	switch m {
	case MirrorSyncNever, MirrorSyncSyncing, MirrorSyncOK, MirrorSyncFailed:
		return true
	default:
		return false
	}
}

// IntentOriginKind indicates how an Intent was created.
type IntentOriginKind string

const (
	IntentOriginWebUI           IntentOriginKind = "web_ui"
	IntentOriginMCP             IntentOriginKind = "mcp"
	IntentOriginExternalIssue   IntentOriginKind = "external_issue"
	IntentOriginSpecFile        IntentOriginKind = "spec_file"
	IntentOriginImplicitGitPush IntentOriginKind = "implicit_git_push"
)

func (o IntentOriginKind) Valid() bool {
	switch o {
	case IntentOriginWebUI, IntentOriginMCP, IntentOriginExternalIssue, IntentOriginSpecFile, IntentOriginImplicitGitPush:
		return true
	default:
		return false
	}
}

// StackSourceKind identifies the origin protocol of a ChangeStack.
type StackSourceKind string

const (
	StackSourceGitPush StackSourceKind = "git_push"
	StackSourceAGit    StackSourceKind = "agit"
	StackSourceJJSync  StackSourceKind = "jj_sync"
	StackSourceMCP     StackSourceKind = "mcp"
	StackSourceMirror  StackSourceKind = "mirror"
)

func (s StackSourceKind) Valid() bool {
	switch s {
	case StackSourceGitPush, StackSourceAGit, StackSourceJJSync, StackSourceMCP, StackSourceMirror:
		return true
	default:
		return false
	}
}

// AgentRunStatus records the execution state of an AgentRun.
type AgentRunStatus string

const (
	AgentRunPlanning    AgentRunStatus = "planning"
	AgentRunRunning     AgentRunStatus = "running"
	AgentRunWaitingHITL AgentRunStatus = "waiting_hitl"
	AgentRunCompleted   AgentRunStatus = "completed"
	AgentRunFailed      AgentRunStatus = "failed"
	AgentRunAborted     AgentRunStatus = "aborted"
)

func (s AgentRunStatus) Valid() bool {
	switch s {
	case AgentRunPlanning, AgentRunRunning, AgentRunWaitingHITL, AgentRunCompleted, AgentRunFailed, AgentRunAborted:
		return true
	default:
		return false
	}
}

// TrajectoryFormat specifies the serialized trajectory payload format.
type TrajectoryFormat string

const (
	TrajectoryOTelGenAIJSONL TrajectoryFormat = "otel_genai_jsonl"
	TrajectoryAgentTraceJSON TrajectoryFormat = "agent_trace_json"
	TrajectoryRawText        TrajectoryFormat = "raw_text"
)

func (f TrajectoryFormat) Valid() bool {
	switch f {
	case TrajectoryOTelGenAIJSONL, TrajectoryAgentTraceJSON, TrajectoryRawText:
		return true
	default:
		return false
	}
}

// ChangeSource identifies how a ChangeRevision was produced.
type ChangeSource string

const (
	ChangeSourceGitPush      ChangeSource = "git_push"
	ChangeSourceAGit         ChangeSource = "agit"
	ChangeSourceJJSync       ChangeSource = "jj_sync"
	ChangeSourceMCP          ChangeSource = "mcp"
	ChangeSourceServerRebase ChangeSource = "server_rebase"
	ChangeSourceMirrorSync   ChangeSource = "mirror_sync"
)

func (c ChangeSource) Valid() bool {
	switch c {
	case ChangeSourceGitPush, ChangeSourceAGit, ChangeSourceJJSync, ChangeSourceMCP, ChangeSourceServerRebase, ChangeSourceMirrorSync:
		return true
	default:
		return false
	}
}

// CommentSide indicates which diff side a line-anchored review comment targets.
type CommentSide string

const (
	CommentSideBase CommentSide = "base"
	CommentSideHead CommentSide = "head"
)

func (s CommentSide) Valid() bool {
	return s == CommentSideBase || s == CommentSideHead
}

// CommentSeverity classifies review comment impact.
type CommentSeverity string

const (
	CommentSeverityInfo       CommentSeverity = "info"
	CommentSeveritySuggestion CommentSeverity = "suggestion"
	CommentSeverityBlocking   CommentSeverity = "blocking"
)

func (s CommentSeverity) Valid() bool {
	switch s {
	case CommentSeverityInfo, CommentSeveritySuggestion, CommentSeverityBlocking:
		return true
	default:
		return false
	}
}

// CommentStatus tracks review comment resolution state.
type CommentStatus string

const (
	CommentStatusOpen     CommentStatus = "open"
	CommentStatusResolved CommentStatus = "resolved"
	CommentStatusOutdated CommentStatus = "outdated"
)

func (s CommentStatus) Valid() bool {
	switch s {
	case CommentStatusOpen, CommentStatusResolved, CommentStatusOutdated:
		return true
	default:
		return false
	}
}

// NetworkPolicy specifies sandbox outbound network policy.
type NetworkPolicy string

const (
	NetworkPolicyNone           NetworkPolicy = "none"
	NetworkPolicyAllowlistProxy NetworkPolicy = "allowlist_proxy"
)

func (n NetworkPolicy) Valid() bool {
	return n == NetworkPolicyNone || n == NetworkPolicyAllowlistProxy
}

// AttestationFormat identifies verification bundle cryptographic attestation formats.
type AttestationFormat string

const (
	AttestationNone         AttestationFormat = "none"
	AttestationInTotoDSSEV1 AttestationFormat = "in-toto-dsse-v1"
)

func (a AttestationFormat) Valid() bool {
	return a == AttestationNone || a == AttestationInTotoDSSEV1
}

// ContextIndexKind identifies the type of persisted code intelligence snapshot.
type ContextIndexKind string

const (
	ContextIndexTreeSitterRepoMap ContextIndexKind = "tree_sitter_repomap"
	ContextIndexRepoMemory        ContextIndexKind = "repo_memory"
	ContextIndexSCIPGraph         ContextIndexKind = "scip_graph"
	ContextIndexZoektShard        ContextIndexKind = "zoekt_shard"
)

func (k ContextIndexKind) Valid() bool {
	switch k {
	case ContextIndexTreeSitterRepoMap, ContextIndexRepoMemory, ContextIndexSCIPGraph, ContextIndexZoektShard:
		return true
	default:
		return false
	}
}

// ContextSnapshotStatus tracks build readiness of a ContextSnapshot.
type ContextSnapshotStatus string

const (
	ContextSnapshotBuilding ContextSnapshotStatus = "building"
	ContextSnapshotReady    ContextSnapshotStatus = "ready"
	ContextSnapshotFailed   ContextSnapshotStatus = "failed"
	ContextSnapshotStale    ContextSnapshotStatus = "stale"
)

func (s ContextSnapshotStatus) Valid() bool {
	switch s {
	case ContextSnapshotBuilding, ContextSnapshotReady, ContextSnapshotFailed, ContextSnapshotStale:
		return true
	default:
		return false
	}
}

// AuditSeverity categorizes audit ledger entries.
type AuditSeverity string

const (
	AuditSeverityInfo          AuditSeverity = "info"
	AuditSeverityWarning       AuditSeverity = "warning"
	AuditSeveritySecurityBlock AuditSeverity = "security_block"
	AuditSeverityCritical      AuditSeverity = "critical"
)

func (s AuditSeverity) Valid() bool {
	switch s {
	case AuditSeverityInfo, AuditSeverityWarning, AuditSeveritySecurityBlock, AuditSeverityCritical:
		return true
	default:
		return false
	}
}

// AuditOutcome records the disposition of an audited operation.
type AuditOutcome string

const (
	AuditOutcomeAllowed   AuditOutcome = "allowed"
	AuditOutcomeDenied    AuditOutcome = "denied"
	AuditOutcomeSucceeded AuditOutcome = "succeeded"
	AuditOutcomeFailed    AuditOutcome = "failed"
)

func (o AuditOutcome) Valid() bool {
	switch o {
	case AuditOutcomeAllowed, AuditOutcomeDenied, AuditOutcomeSucceeded, AuditOutcomeFailed:
		return true
	default:
		return false
	}
}

// OrgRole classifies a user's role within an Organization.
type OrgRole string

const (
	OrgRoleOwner      OrgRole = "owner"
	OrgRoleMaintainer OrgRole = "maintainer"
	OrgRoleMember     OrgRole = "member"
)

func (r OrgRole) Valid() bool {
	switch r {
	case OrgRoleOwner, OrgRoleMaintainer, OrgRoleMember:
		return true
	default:
		return false
	}
}

// TeamRole classifies a user's role within an Organization Team.
type TeamRole string

const (
	TeamRoleMaintainer TeamRole = "maintainer"
	TeamRoleMember     TeamRole = "member"
)

func (r TeamRole) Valid() bool {
	switch r {
	case TeamRoleMaintainer, TeamRoleMember:
		return true
	default:
		return false
	}
}

// RepoPermission represents the ordered repository access permission level.
type RepoPermission string

const (
	RepoPermissionNone     RepoPermission = ""
	RepoPermissionRead     RepoPermission = "read"
	RepoPermissionTriage   RepoPermission = "triage"
	RepoPermissionWrite    RepoPermission = "write"
	RepoPermissionMaintain RepoPermission = "maintain"
	RepoPermissionAdmin    RepoPermission = "admin"
)

// Valid reports whether p is a valid persisted repository permission (excludes RepoPermissionNone).
func (p RepoPermission) Valid() bool {
	switch p {
	case RepoPermissionRead, RepoPermissionTriage, RepoPermissionWrite, RepoPermissionMaintain, RepoPermissionAdmin:
		return true
	default:
		return false
	}
}

// Rank returns the ordinal rank of a RepoPermission (0=none, 1=read .. 5=admin).
func (p RepoPermission) Rank() int {
	switch p {
	case RepoPermissionRead:
		return 1
	case RepoPermissionTriage:
		return 2
	case RepoPermissionWrite:
		return 3
	case RepoPermissionMaintain:
		return 4
	case RepoPermissionAdmin:
		return 5
	default:
		return 0
	}
}

// AtLeast reports whether p satisfies or exceeds the required RepoPermission level.
func (p RepoPermission) AtLeast(required RepoPermission) bool {
	return p.Rank() >= required.Rank()
}

// MaxRepoPermission returns the higher-ranked of two repository permissions.
func MaxRepoPermission(a, b RepoPermission) RepoPermission {
	if b.Rank() > a.Rank() {
		return b
	}
	return a
}

// OrgRoleToRepoPermission maps an organization membership role to its baseline
// repository permission on organization-owned repositories.
func OrgRoleToRepoPermission(role OrgRole) RepoPermission {
	switch role {
	case OrgRoleOwner:
		return RepoPermissionAdmin
	case OrgRoleMaintainer:
		return RepoPermissionMaintain
	case OrgRoleMember:
		return RepoPermissionRead
	default:
		return RepoPermissionNone
	}
}

// DiagnosticSeverity classifies a structured verification diagnostic finding.
type DiagnosticSeverity string

const (
	DiagnosticSeverityError   DiagnosticSeverity = "error"
	DiagnosticSeverityWarning DiagnosticSeverity = "warning"
	DiagnosticSeverityNotice  DiagnosticSeverity = "notice"
	DiagnosticSeverityInfo    DiagnosticSeverity = "info"
)

func (s DiagnosticSeverity) Valid() bool {
	switch s {
	case DiagnosticSeverityError, DiagnosticSeverityWarning, DiagnosticSeverityNotice, DiagnosticSeverityInfo:
		return true
	default:
		return false
	}
}

// DefaultCapabilityScopes lists the default scopes assigned to newly issued capability tokens.
var DefaultCapabilityScopes = []Scope{
	ScopeReadRepo,
	ScopeWriteChanges,
}

// DefaultDenyPathGlobs lists repository paths protected from agent writes by default.
var DefaultDenyPathGlobs = []string{
	".git/**",
	".jj/**",
	".verset/**",
	".forge/**",
	".github/workflows/**",
	".gitlab-ci.yml",
	"AGENTS.md",
}

// TaintedExtraDenyPathGlobs lists additional build and policy files unconditionally blocked
// when a capability token session is tainted or quarantined.
var TaintedExtraDenyPathGlobs = []string{
	"**/AGENTS.md",
	"Makefile",
	"**/Makefile",
	"Dockerfile",
	"Dockerfile.*",
	"**/Dockerfile",
	"**/Dockerfile.*",
	"Taskfile.yml",
	"**/Taskfile.yml",
}

// CloneDefaultCapabilityScopes returns a copy of DefaultCapabilityScopes.
func CloneDefaultCapabilityScopes() []Scope {
	return slices.Clone(DefaultCapabilityScopes)
}

// CloneDefaultDenyPathGlobs returns a copy of DefaultDenyPathGlobs.
func CloneDefaultDenyPathGlobs() []string {
	return slices.Clone(DefaultDenyPathGlobs)
}

// CloneTaintedExtraDenyPathGlobs returns a copy of TaintedExtraDenyPathGlobs.
func CloneTaintedExtraDenyPathGlobs() []string {
	return slices.Clone(TaintedExtraDenyPathGlobs)
}
