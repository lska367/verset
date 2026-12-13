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

// UserAdminStore extends UserStore with administrative listing, deletion, and credential updates.
type UserAdminStore interface {
	ListUsers(ctx context.Context, cursor string, limit int) ([]User, string, error)
	DeleteUser(ctx context.Context, userID string) error
	UpdateUserPasswordHash(ctx context.Context, userID string, passwordHash *string, updatedAt string) error
	UpdateUserSSHKeys(ctx context.Context, userID string, sshPublicKeysJSON string, updatedAt string) error
}

// SessionStore manages browser/cookie user login sessions.
type SessionStore interface {
	CreateSession(ctx context.Context, session *UserSession) error
	GetSessionByID(ctx context.Context, sessionID string) (*UserSession, error)
	GetSessionByTokenHash(ctx context.Context, tokenHash string) (*UserSession, error)
	ListSessionsByUser(ctx context.Context, userID string) ([]UserSession, error)
	RevokeSession(ctx context.Context, sessionID string, revokedAt string) error
	RevokeAllUserSessions(ctx context.Context, userID string, revokedAt string) error
	DeleteExpiredSessions(ctx context.Context, nowUTC string) (int64, error)
}

// AgentAdminStore extends AgentIdentityStore with mutation support.
type AgentAdminStore interface {
	UpdateAgentIdentity(ctx context.Context, agent *AgentIdentity) error
}

// OrganizationStore manages organizations and organization memberships.
type OrganizationStore interface {
	CreateOrganization(ctx context.Context, org *Organization) error
	GetOrganizationByID(ctx context.Context, orgID string) (*Organization, error)
	GetOrganizationBySlug(ctx context.Context, slug string) (*Organization, error)
	ListOrganizations(ctx context.Context, cursor string, limit int) ([]Organization, string, error)
	ListOrganizationsForUser(ctx context.Context, userID string) ([]Organization, error)
	UpdateOrganization(ctx context.Context, org *Organization) error
	DeleteOrganization(ctx context.Context, orgID string) error

	UpsertOrgMember(ctx context.Context, member *OrgMember) error
	GetOrgMember(ctx context.Context, orgID, userID string) (*OrgMember, error)
	ListOrgMembers(ctx context.Context, orgID string) ([]OrgMember, error)
	RemoveOrgMember(ctx context.Context, orgID, userID string) error
}

// TeamStore manages organization teams and team memberships.
type TeamStore interface {
	CreateTeam(ctx context.Context, team *Team) error
	GetTeamByID(ctx context.Context, teamID string) (*Team, error)
	GetTeamBySlug(ctx context.Context, orgID, slug string) (*Team, error)
	ListTeamsByOrg(ctx context.Context, orgID string) ([]Team, error)
	UpdateTeam(ctx context.Context, team *Team) error
	DeleteTeam(ctx context.Context, teamID string) error

	UpsertTeamMember(ctx context.Context, member *TeamMember) error
	ListTeamMembers(ctx context.Context, teamID string) ([]TeamMember, error)
	ListTeamsForUser(ctx context.Context, orgID, userID string) ([]Team, error)
	RemoveTeamMember(ctx context.Context, teamID, userID string) error
}

// RepoAccessStore manages repository collaborators, team grants, and effective RBAC computation.
type RepoAccessStore interface {
	UpsertRepoCollaborator(ctx context.Context, collab *RepoCollaborator) error
	GetRepoCollaborator(ctx context.Context, repoID, userID string) (*RepoCollaborator, error)
	ListRepoCollaborators(ctx context.Context, repoID string) ([]RepoCollaborator, error)
	RemoveRepoCollaborator(ctx context.Context, repoID, userID string) error

	UpsertRepoTeamAccess(ctx context.Context, access *RepoTeamAccess) error
	ListRepoTeams(ctx context.Context, repoID string) ([]RepoTeamAccess, error)
	RemoveRepoTeamAccess(ctx context.Context, repoID, teamID string) error

	GetEffectiveRepoPermission(ctx context.Context, repoID, userID string) (RepoPermission, error)
}

// RepositoryAdminStore extends RepositoryStore with deletion and RBAC-filtered listing.
type RepositoryAdminStore interface {
	DeleteRepository(ctx context.Context, id string) error
	ListRepositoriesAccessibleByUser(ctx context.Context, userID string, isAdmin bool) ([]Repository, error)
}

// QuotaStore exposes PAT listing and token/repo quota accounting helpers.
type QuotaStore interface {
	ListUserPATs(ctx context.Context, userID string) ([]CapabilityToken, error)
	SumAgentRunCostForToken(ctx context.Context, tokenID string) (float64, error)
	CountActiveVerificationsForToken(ctx context.Context, tokenID string) (int, error)
	CountActiveVerificationsForRepo(ctx context.Context, repoID string) (int, error)
}

// ChangeWorkflowStore extends ChangeStore and ReviewStore with stack lifecycle,
// Best-of-N selection, outdated-comment tracking, and applied suggestion tracking.
type ChangeWorkflowStore interface {
	UpdateChangeStackStatus(ctx context.Context, stackID string, newStatus StackStatus, updatedAt string) error
	SelectBestOfNStack(ctx context.Context, repoID, intentID, stackID string, rank *int) error
	UpdateChangeStackRank(ctx context.Context, stackID string, rank *int, updatedAt string) error
	GetReviewCommentByID(ctx context.Context, commentID string) (*ReviewComment, error)
	MarkCommentsOutdatedForChange(ctx context.Context, changeID string, affectedPaths []string) (int64, error)
	UpdateCommentSuggestionApplied(ctx context.Context, commentID, revID string) error
}

// VerificationAttestationStore extends VerificationStore with attestation lookups.
type VerificationAttestationStore interface {
	GetLatestPassedVerificationWithAttestation(ctx context.Context, changeID, treeSHA string) (*VerificationBundle, error)
}

// ReleaseStore manages immutable/mutable releases and content-addressed release assets.
type ReleaseStore interface {
	CreateRelease(ctx context.Context, rel *Release) error
	GetReleaseByID(ctx context.Context, releaseID string) (*Release, error)
	GetReleaseByTag(ctx context.Context, repoID, tagName string) (*Release, error)
	ListReleasesByRepo(ctx context.Context, repoID string, cursor string, limit int) ([]Release, string, error)
	UpdateRelease(ctx context.Context, rel *Release) error
	DeleteRelease(ctx context.Context, releaseID string) error
	LockReleaseImmutable(ctx context.Context, releaseID, attestationBlobSHA256 string) error
	IsTagLockedImmutable(ctx context.Context, repoID, tagName string) (bool, error)

	CreateReleaseAsset(ctx context.Context, asset *ReleaseAsset) error
	GetReleaseAssetByID(ctx context.Context, assetID string) (*ReleaseAsset, error)
	ListReleaseAssets(ctx context.Context, releaseID string) ([]ReleaseAsset, error)
	DeleteReleaseAsset(ctx context.Context, assetID string) error
	IncrementReleaseAssetDownloads(ctx context.Context, assetID string) error
}

// WebhookStore manages outbound webhooks and delivery logs.
type WebhookStore interface {
	CreateOutboundWebhook(ctx context.Context, wh *OutboundWebhook) error
	GetOutboundWebhookByID(ctx context.Context, webhookID string) (*OutboundWebhook, error)
	ListOutboundWebhooksByRepo(ctx context.Context, repoID string, activeOnly bool) ([]OutboundWebhook, error)
	UpdateOutboundWebhook(ctx context.Context, wh *OutboundWebhook) error
	DeleteOutboundWebhook(ctx context.Context, webhookID string) error

	CreateWebhookDelivery(ctx context.Context, del *WebhookDelivery) error
	GetWebhookDeliveryByID(ctx context.Context, deliveryID string) (*WebhookDelivery, error)
	ListWebhookDeliveries(ctx context.Context, webhookID string, limit int) ([]WebhookDelivery, error)
	UpdateWebhookDelivery(ctx context.Context, del *WebhookDelivery) error
}

// NotificationStore manages user inbox notifications.
type NotificationStore interface {
	CreateNotification(ctx context.Context, n *Notification) error
	GetNotificationByID(ctx context.Context, notificationID string) (*Notification, error)
	ListNotificationsByUser(ctx context.Context, userID string, unreadOnly bool, cursor string, limit int) ([]Notification, string, error)
	MarkNotificationRead(ctx context.Context, notificationID, userID, readAt string) error
	MarkAllNotificationsRead(ctx context.Context, userID, readAt string) (int64, error)
	CountUnreadNotifications(ctx context.Context, userID string) (int, error)
	DeleteNotification(ctx context.Context, notificationID, userID string) error
}

// IdempotencyStore manages cached idempotency responses.
type IdempotencyStore interface {
	CreateIdempotencyRecord(ctx context.Context, rec *IdempotencyRecord) error
	GetIdempotencyRecord(ctx context.Context, cacheKey string) (*IdempotencyRecord, error)
	UpsertIdempotencyRecord(ctx context.Context, rec *IdempotencyRecord) error
	DeleteExpiredIdempotencyRecords(ctx context.Context, nowUTC string) (int64, error)
}

// RepoMemoryStore manages structured per-repository persistent memory entries.
type RepoMemoryStore interface {
	UpsertRepoMemoryEntry(ctx context.Context, entry *RepoMemoryEntry) error
	GetRepoMemoryEntry(ctx context.Context, repoID, key string) (*RepoMemoryEntry, error)
	ListRepoMemoryEntries(ctx context.Context, repoID string, category string) ([]RepoMemoryEntry, error)
	DeleteRepoMemoryEntry(ctx context.Context, repoID, key string) error
}

// GlobalAuditStore extends AuditStore with cross-repository filtered queries.
type GlobalAuditStore interface {
	ListGlobalAuditEvents(ctx context.Context, filter AuditEventFilter) ([]AuditEvent, string, error)
}

// PlatformQueryStore exposes RBAC-filtered multi-page platform read models:
// repository directory summaries, global search, organization/people profiles,
// Coding Agent Mission Control telemetry, and Best-of-N candidate comparisons.
type PlatformQueryStore interface {
	ListRepositoriesWithSummary(ctx context.Context, filter RepoListFilter) ([]RepositorySummary, error)
	SearchStacksAccessible(ctx context.Context, userID string, isAdmin bool, query string, limit int) ([]StackSearchHit, error)
	SearchIntentsAccessible(ctx context.Context, userID string, isAdmin bool, query string, limit int) ([]IntentSearchHit, error)
	SearchOrganizations(ctx context.Context, userID string, isAdmin bool, query string, limit int) ([]OrganizationSummary, error)
	SearchUsers(ctx context.Context, query string, role string, status string, limit int) ([]UserSummary, error)

	ListOrganizationsSummary(ctx context.Context, userID string, isAdmin bool) ([]OrganizationSummary, error)
	GetOrganizationSummaryBySlug(ctx context.Context, slug, userID string, isAdmin bool) (*OrganizationSummary, error)
	ListRepositoriesByOrg(ctx context.Context, orgID, userID string, isAdmin bool) ([]RepositorySummary, error)
	GetUserByUsernameOrID(ctx context.Context, idOrUsername string) (*User, error)
	ListOrganizationMembershipsForUser(ctx context.Context, userID string) ([]OrganizationMembershipView, error)
	ListTeamMembershipsForUser(ctx context.Context, userID string) ([]TeamMembershipView, error)

	ListRepoAgentRuns(ctx context.Context, repoID string, limit int) ([]AgentRun, error)
	ListRepoVerificationBundles(ctx context.Context, repoID string, limit int) ([]VerificationBundle, error)
	ListPendingPlanIntentsAccessible(ctx context.Context, userID string, isAdmin bool, limit int) ([]MissionIntentItem, error)
	ListPendingReviewStacksAccessible(ctx context.Context, userID string, isAdmin bool, limit int) ([]MissionStackItem, error)
	ListActiveCapabilityTokensAccessible(ctx context.Context, userID string, isAdmin bool, limit int) ([]MissionTokenItem, error)
	ListRecentAgentRunsAccessible(ctx context.Context, userID string, isAdmin bool, limit int) ([]MissionAgentRunItem, error)
	ListRecentAuditEventsAccessible(ctx context.Context, userID string, isAdmin bool, limit int) ([]AuditEvent, error)
	GetMissionControlMetrics(ctx context.Context, userID string, isAdmin bool) (*MissionControlSummary, error)

	CompareIntentStacks(ctx context.Context, repoID, intentID string) ([]BestOfNCandidate, error)
}

// ExtendedStore aggregates the backwards-compatible Store with all Phase 2/3 feature stores.
type ExtendedStore interface {
	Store
	UserAdminStore
	SessionStore
	AgentAdminStore
	OrganizationStore
	TeamStore
	RepoAccessStore
	RepositoryAdminStore
	QuotaStore
	ChangeWorkflowStore
	VerificationAttestationStore
	ReleaseStore
	WebhookStore
	NotificationStore
	IdempotencyStore
	RepoMemoryStore
	GlobalAuditStore
	PlatformQueryStore
}
