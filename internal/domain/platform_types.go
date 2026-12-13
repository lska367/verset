package domain

// RepoListFilter specifies RBAC-scoped filtering, search, sorting, and pagination
// criteria for ListRepositoriesWithSummary.
type RepoListFilter struct {
	UserID        string
	IsAdmin       bool
	Query         string
	Visibility    RepoVisibility
	OrgSlug       string
	OrgID         string
	OwnerUsername string
	OwnerID       string
	Archived      *bool
	Sort          string // "updated" (default) | "name" | "stacks"
	Limit         int
	Offset        int
}

// RepositorySummary enriches Repository with owner/organization labels and live platform telemetry counts.
type RepositorySummary struct {
	Repository
	OwnerUsername       string `json:"owner_username"`
	OrgSlug             string `json:"org_slug,omitempty"`
	OrgDisplayName      string `json:"org_display_name,omitempty"`
	OpenStacksCount     int    `json:"open_stacks_count"`
	PendingIntentsCount int    `json:"pending_intents_count"`
	ActiveTokensCount   int    `json:"active_tokens_count"`
	TaintedTokensCount  int    `json:"tainted_tokens_count"`
	ReleasesCount       int    `json:"releases_count"`
	CollaboratorCount   int    `json:"collaborator_count"`
}

// StackSearchHit represents a cross-repository ChangeStack search match.
type StackSearchHit struct {
	ChangeStack
	RepoSlug         string `json:"repo_slug"`
	OwnerUsername    string `json:"owner_username"`
	OperatorUsername string `json:"operator_username,omitempty"`
	ChangeCount      int    `json:"change_count"`
}

// IntentSearchHit represents a cross-repository Intent search match.
type IntentSearchHit struct {
	Intent
	RepoSlug          string `json:"repo_slug"`
	LinkedStacksCount int    `json:"linked_stacks_count"`
}

// OrganizationSummary enriches Organization with membership, team, repository counts, and caller role.
type OrganizationSummary struct {
	Organization
	MemberCount int     `json:"member_count"`
	TeamCount   int     `json:"team_count"`
	RepoCount   int     `json:"repo_count"`
	MyRole      OrgRole `json:"my_role,omitempty"`
}

// UserSummary represents a safe people-directory view of a human user.
// It never includes password hashes or raw SSH key material.
type UserSummary struct {
	ID              string   `json:"id"`
	Username        string   `json:"username"`
	Email           string   `json:"email,omitempty"`
	DisplayName     string   `json:"display_name"`
	Role            UserRole `json:"role"`
	IsActive        bool     `json:"is_active"`
	Status          string   `json:"status"` // "active" | "disabled"
	SSHKeyCount     int      `json:"ssh_key_count"`
	OwnedReposCount int      `json:"owned_repos_count"`
	OrgCount        int      `json:"org_count"`
	CreatedAt       string   `json:"created_at"`
	UpdatedAt       string   `json:"updated_at"`
}

// OrganizationMembershipView summarizes a user's membership in an organization.
type OrganizationMembershipView struct {
	OrgID       string  `json:"org_id"`
	Slug        string  `json:"slug"`
	DisplayName string  `json:"display_name"`
	Description string  `json:"description"`
	Role        OrgRole `json:"role"`
	MemberCount int     `json:"member_count"`
	RepoCount   int     `json:"repo_count"`
	JoinedAt    string  `json:"joined_at"`
}

// TeamMembershipView summarizes a user's membership in an organization team.
type TeamMembershipView struct {
	TeamID      string   `json:"team_id"`
	OrgID       string   `json:"org_id"`
	OrgSlug     string   `json:"org_slug"`
	Slug        string   `json:"slug"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Role        TeamRole `json:"role"`
	JoinedAt    string   `json:"joined_at"`
}

// MissionIntentItem represents a pending HITL-1 plan gate or draft intent across accessible repos.
type MissionIntentItem struct {
	Intent
	RepoSlug          string `json:"repo_slug"`
	LinkedStacksCount int    `json:"linked_stacks_count"`
}

// MissionStackItem represents an open HITL-2 review stack across accessible repos.
type MissionStackItem struct {
	ChangeStack
	RepoSlug            string `json:"repo_slug"`
	ChangeCount         int    `json:"change_count"`
	ApprovedCount       int    `json:"approved_count"`
	VerifiedPassedCount int    `json:"verified_passed_count"`
	HasConflicts        bool   `json:"has_conflicts"`
	Tainted             bool   `json:"tainted"`
	IntentTitle         string `json:"intent_title,omitempty"`
}

// MissionTokenItem represents an active (non-revoked, non-expired) vsc_ agent capability token
// with accumulated cost/token telemetry. It never exposes token_hash.
type MissionTokenItem struct {
	ID               string     `json:"id"`
	TokenHint        string     `json:"token_hint"`
	RepoID           string     `json:"repo_id"`
	RepoSlug         string     `json:"repo_slug"`
	IntentID         *string    `json:"intent_id,omitempty"`
	AgentIdentityID  string     `json:"agent_identity_id"`
	AgentName        string     `json:"agent_name"`
	AgentSlug        string     `json:"agent_slug"`
	OperatorID       string     `json:"operator_id"`
	OperatorUsername string     `json:"operator_username"`
	Scopes           []Scope    `json:"scopes"`
	SpentCostUSD     float64    `json:"spent_cost_usd"`
	UsedTokens       int64      `json:"used_tokens"`
	MaxTokens        *int64     `json:"max_tokens,omitempty"`
	MaxCostUSD       *float64   `json:"max_cost_usd,omitempty"`
	TaintState       TaintState `json:"taint_state"`
	TaintedAt        *string    `json:"tainted_at,omitempty"`
	TaintReason      *string    `json:"taint_reason,omitempty"`
	ExpiresAt        string     `json:"expires_at"`
	LastUsedAt       *string    `json:"last_used_at,omitempty"`
	CreatedAt        string     `json:"created_at"`
}

// MissionAgentRunItem enriches AgentRun with repository slug and agent display metadata.
type MissionAgentRunItem struct {
	AgentRun
	RepoSlug  string `json:"repo_slug"`
	AgentName string `json:"agent_name"`
	AgentSlug string `json:"agent_slug"`
}

// MissionControlSummary aggregates RBAC-scoped operational metrics for Coding Agent Mission Control.
type MissionControlSummary struct {
	TotalRepos             int     `json:"total_repos"`
	TotalOrgs              int     `json:"total_orgs"`
	ActiveAgents           int     `json:"active_agents"`
	ActiveVSCTokens        int     `json:"active_vsc_tokens"`
	TaintedTokens          int     `json:"tainted_tokens"`
	PendingHITL1           int     `json:"pending_hitl1"`
	PendingHITL2           int     `json:"pending_hitl2"`
	Runs24h                int     `json:"runs_24h"`
	Tokens24h              int64   `json:"tokens_24h"`
	Cost24hUSD             float64 `json:"cost_24h_usd"`
	VerificationsPassed24h int     `json:"verifications_passed_24h"`
	VerificationsFailed24h int     `json:"verifications_failed_24h"`
}

// BestOfNCandidate summarizes a candidate ChangeStack linked to an Intent for side-by-side comparison.
type BestOfNCandidate struct {
	Stack                   ChangeStack        `json:"stack"`
	ChangeCount             int                `json:"change_count"`
	TotalAdditions          int                `json:"total_additions"`
	TotalDeletions          int                `json:"total_deletions"`
	HasConflicts            bool               `json:"has_conflicts"`
	Tainted                 bool               `json:"tainted"`
	ReviewsApproved         int                `json:"reviews_approved"`
	ReviewsChangesRequested int                `json:"reviews_changes_requested"`
	VerifyStatus            VerificationStatus `json:"verify_status"`
	TestsPassed             int                `json:"tests_passed"`
	TestsFailed             int                `json:"tests_failed"`
	CoverageLineRate        *float64           `json:"coverage_line_rate,omitempty"`
	CoverageDelta           *float64           `json:"coverage_delta,omitempty"`
	SARIFErrors             int                `json:"sarif_errors"`
	SARIFWarnings           int                `json:"sarif_warnings"`
	DSSEVerified            bool               `json:"dsse_verified"`
	TotalTokens             int64              `json:"total_tokens"`
	TotalCostUSD            float64            `json:"total_cost_usd"`
	DurationMS              int64              `json:"duration_ms"`
	AgentModels             []string           `json:"agent_models"`
}
