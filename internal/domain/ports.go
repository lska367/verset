package domain

import (
	"context"
	"io"
)

// ReviewEligibilityParams specifies inputs to the Author/Approver isolation SQL check.
type ReviewEligibilityParams struct {
	ChangeID                  string
	ReviewerUserID            string
	ReviewerAgentID           *string
	Decision                  ReviewDecisionValue
	AllowOperatorApproveAgent bool
	AllowHumanSelfApprove     bool
	RequiresIndependentHuman  bool
	AcknowledgeTaintedOrigin  bool
}

// MergeGateParams specifies inputs to the stack-level merge gate evaluation query.
type MergeGateParams struct {
	StackID                   string
	AllowOperatorApproveAgent bool
	AllowHumanSelfApprove     bool
	RequiresIndependentHuman  bool
	RequireVerification       bool
	RequirePlanGate           bool
}

// UserStore manages human users and their SSH key metadata.
type UserStore interface {
	CreateUser(ctx context.Context, user *User) error
	GetUserByID(ctx context.Context, id string) (*User, error)
	GetUserByUsername(ctx context.Context, username string) (*User, error)
	GetUserByEmail(ctx context.Context, email string) (*User, error)
	GetUserBySSHKeyFingerprint(ctx context.Context, fingerprint string) (*User, error)
	UpdateUser(ctx context.Context, user *User) error
}

// AgentIdentityStore manages registered first-class agent identities.
type AgentIdentityStore interface {
	CreateAgentIdentity(ctx context.Context, agent *AgentIdentity) error
	GetAgentIdentityByID(ctx context.Context, id string) (*AgentIdentity, error)
	GetAgentIdentityBySlug(ctx context.Context, slug string) (*AgentIdentity, error)
	ListAgentIdentities(ctx context.Context, ownerUserID *string, activeOnly bool) ([]AgentIdentity, error)
}

// TokenStore manages scoped capability tokens (vsc_*) and human CLI PATs (vsp_*).
type TokenStore interface {
	CreateToken(ctx context.Context, token *CapabilityToken) error
	GetTokenByID(ctx context.Context, id string) (*CapabilityToken, error)
	GetTokenByHash(ctx context.Context, tokenHash string) (*CapabilityToken, error)
	ListTokensByRepo(ctx context.Context, repoID string) ([]CapabilityToken, error)
	MarkTokenUsed(ctx context.Context, id string, usedAt string) error
	MarkTokenTainted(ctx context.Context, id string, state TaintState, reason string, taintedAt string) error
	UntaintToken(ctx context.Context, id string) error
	RevokeToken(ctx context.Context, id string, revokedAt string) error
	RevokeTokensByIntent(ctx context.Context, intentID string, revokedAt string) error
	UpdateTokenPlanUnlock(ctx context.Context, id string, scopes []Scope, writeGlobs []string) error
}

// RepositoryStore manages repository metadata, policy configuration, and mirror state.
type RepositoryStore interface {
	CreateRepository(ctx context.Context, repo *Repository) error
	GetRepositoryByID(ctx context.Context, id string) (*Repository, error)
	GetRepositoryBySlug(ctx context.Context, ownerSlug, name string) (*Repository, error)
	ListRepositories(ctx context.Context, cursor string, limit int) ([]Repository, string, error)
	UpdateRepository(ctx context.Context, repo *Repository) error
}

// IntentStore manages Intent/Spec records and HITL-1 Plan Gate snapshots.
type IntentStore interface {
	CreateIntent(ctx context.Context, intent *Intent) error
	GetIntentByID(ctx context.Context, id string) (*Intent, error)
	ListIntentsByRepo(ctx context.Context, repoID string, status *IntentStatus, cursor string, limit int) ([]Intent, string, error)
	UpdateIntent(ctx context.Context, intent *Intent) error
}

// ChangeStore manages ChangeStacks, Changes, and immutable ChangeRevisions.
type ChangeStore interface {
	CreateStack(ctx context.Context, stack *ChangeStack) error
	GetStackByID(ctx context.Context, id string) (*ChangeStack, error)
	GetOpenStackBySourceRef(ctx context.Context, repoID, sourceRef string) (*ChangeStack, error)
	ListStacksByRepo(ctx context.Context, repoID string, status *StackStatus, cursor string, limit int) ([]ChangeStack, string, error)
	ListStacksByIntent(ctx context.Context, intentID string) ([]ChangeStack, error)
	UpdateStack(ctx context.Context, stack *ChangeStack) error

	CreateChange(ctx context.Context, change *Change) error
	GetChangeByID(ctx context.Context, id string) (*Change, error)
	GetChangeByJJID(ctx context.Context, repoID, jjChangeID string) (*Change, error)
	ListChangesByStack(ctx context.Context, stackID string) ([]Change, error)
	UpdateChange(ctx context.Context, change *Change) error

	CreateChangeRevision(ctx context.Context, rev *ChangeRevision) error
	GetChangeRevisionByID(ctx context.Context, id string) (*ChangeRevision, error)
	ListChangeRevisions(ctx context.Context, changeID string) ([]ChangeRevision, error)
}

// ReviewStore manages review decisions, line-anchored comments, isolation checks, and merge gates.
type ReviewStore interface {
	CheckReviewEligibility(ctx context.Context, params ReviewEligibilityParams) (*ReviewEligibilityResult, error)
	SubmitReviewDecision(ctx context.Context, decision *ReviewDecision, newReviewState ReviewState) error
	ListReviewDecisionsByChange(ctx context.Context, changeID string) ([]ReviewDecision, error)

	CreateReviewComment(ctx context.Context, comment *ReviewComment) error
	ListReviewCommentsByChange(ctx context.Context, changeID string) ([]ReviewComment, error)
	ResolveReviewComment(ctx context.Context, commentID, resolvedByUserID, resolvedAt string) error

	EvaluateMergeGate(ctx context.Context, params MergeGateParams) (*MergeGateResult, error)
}

// AgentRunStore manages OTel GenAI / Agent Trace execution records.
type AgentRunStore interface {
	CreateAgentRun(ctx context.Context, run *AgentRun) error
	GetAgentRunByID(ctx context.Context, id string) (*AgentRun, error)
	ListAgentRunsByChange(ctx context.Context, changeID string) ([]AgentRun, error)
	SumTokenUsageByCapabilityToken(ctx context.Context, tokenID string) (inputTokens int64, outputTokens int64, costUSD float64, err error)
}

// VerificationStore manages reproducible VerificationBundles tied to (change_id, tree_sha).
type VerificationStore interface {
	CreateVerificationBundle(ctx context.Context, bundle *VerificationBundle) error
	GetVerificationBundleByID(ctx context.Context, id string) (*VerificationBundle, error)
	GetLatestVerificationBundle(ctx context.Context, changeID, treeSHA string) (*VerificationBundle, error)
	ListVerificationBundlesByChange(ctx context.Context, changeID string) ([]VerificationBundle, error)
	UpdateVerificationBundleStatus(ctx context.Context, bundle *VerificationBundle) error
	CountVerificationRunsByToken(ctx context.Context, tokenID string) (int, error)
}

// ContextStore manages incremental code intelligence snapshots such as Tree-sitter Repo Maps.
type ContextStore interface {
	UpsertContextSnapshot(ctx context.Context, snap *ContextSnapshot) error
	GetContextSnapshot(ctx context.Context, repoID, treeSHA string, kind ContextIndexKind) (*ContextSnapshot, error)
	GetLatestContextSnapshot(ctx context.Context, repoID, branchName string, kind ContextIndexKind) (*ContextSnapshot, error)
}

// AuditStore manages append-only security and collaboration audit events.
type AuditStore interface {
	AppendAuditEvent(ctx context.Context, event *AuditEvent) error
	ListAuditEventsByRepo(ctx context.Context, repoID string, cursor string, limit int) ([]AuditEvent, string, error)
}

// BlobStore manages content-addressed immutable SHA-256 blobs on disk.
type BlobStore interface {
	PutBlob(ctx context.Context, r io.Reader) (sha256Hex string, sizeBytes int64, err error)
	OpenBlob(ctx context.Context, sha256Hex string) (io.ReadCloser, int64, error)
	StatBlob(ctx context.Context, sha256Hex string) (exists bool, sizeBytes int64, err error)
}

// Store aggregates all transactional relational domain stores without exposing SQL dialect details.
type Store interface {
	UserStore
	AgentIdentityStore
	TokenStore
	RepositoryStore
	IntentStore
	ChangeStore
	ReviewStore
	AgentRunStore
	VerificationStore
	ContextStore
	AuditStore

	WithTx(ctx context.Context, fn func(tx Store) error) error
	Ping(ctx context.Context) error
	Close() error
}
