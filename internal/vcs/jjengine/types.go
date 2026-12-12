// Package jjengine implements Verset's controlled server-side Git Bare + Jujutsu (jj)
// concurrent VCS engine. Every repository mutation is serialized behind a two-level
// per-repo write mutex (in-process cancelable lock + OS flock) and follows the strict
// lock-ordering invariant:
//
//	RepoWriteLock -> tx_journal.json -> git/jj disk ops -> short SQLite tx -> release lock.
package jjengine

import (
	"context"
	"errors"

	"github.com/verset-dev/verset/internal/domain"
)

var (
	// ErrLockTimeout indicates acquiring the per-repository write lock timed out or was canceled.
	ErrLockTimeout = errors.New("jjengine: repository write lock timeout or canceled")
	// ErrVersionUnsupported indicates the system git or jj binary does not meet minimum version requirements.
	ErrVersionUnsupported = errors.New("jjengine: git or jj binary version unsupported")
	// ErrBranchProtected indicates an attempt to directly push or delete a protected branch or tag.
	ErrBranchProtected = errors.New("jjengine: target branch or ref is protected")
	// ErrRevisionConflict indicates an optimistic concurrency conflict against expected_base_revision_id.
	ErrRevisionConflict = errors.New("jjengine: expected base revision does not match current revision")
	// ErrMergeConflict indicates merging or rebasing a ChangeStack onto trunk produced unresolved conflicts.
	ErrMergeConflict = errors.New("jjengine: rebase or merge produced conflicts")
	// ErrMergeGateFailed indicates one or more MergeGate checks failed prior to merging a stack.
	ErrMergeGateFailed = errors.New("jjengine: stack merge gate checks failed")
	// ErrMirrorDiverged indicates the upstream mirror trunk diverged from local trunk and cannot fast-forward.
	ErrMirrorDiverged = errors.New("jjengine: upstream mirror trunk diverged from local trunk")
	// ErrSymlinkEscape indicates a commit or patch introduced a symlink escaping the repository root.
	ErrSymlinkEscape = errors.New("jjengine: symlink target escapes repository root")
	// ErrPushLeaseNotFound indicates a referenced push lease does not exist or has already expired.
	ErrPushLeaseNotFound = errors.New("jjengine: push lease not found or expired")
)

const (
	// MaxFileDiffBytes caps per-file unified diff payload size returned by GetDiff (512 KiB).
	MaxFileDiffBytes = 512 * 1024

	// ZeroOID is the 40-hex null Git object ID used in ref creation/deletion hooks.
	ZeroOID = "0000000000000000000000000000000000000000"
)

// Engine defines all controlled Git Bare + jj operations exposed to gitgw, mirror, mcp, and hitl.
// No package outside jjengine may directly mutate files inside $VERSET_DATA_DIR/repos/<repo_id>/.
type Engine interface {
	InitRepo(ctx context.Context, repoID, defaultBranch string) error

	BeginPushLease(ctx context.Context, req PushLeaseRequest) (*PushLease, error)
	ValidatePushObjects(ctx context.Context, lease *PushLease, updates []RefUpdate) error
	CommitPushLease(ctx context.Context, lease *PushLease, updates []RefUpdate) (*ImportResult, error)
	AbortPushLease(ctx context.Context, pushTxID string) error

	ApplyPatch(ctx context.Context, req ApplyPatchRequest) (*ApplyPatchResult, error)
	MergeStack(ctx context.Context, req MergeStackRequest) (*MergeStackResult, error)

	GetDiff(ctx context.Context, repoID, baseCommitSHA, headCommitSHA string) (*UnifiedDiffResult, error)
	ExportTreeSnapshot(ctx context.Context, repoID, treeSHA, destDir string) error
	ImportMirrorRefs(ctx context.Context, req MirrorImportRequest) (*MirrorImportResult, error)
	ComputeStackRebaseStatus(ctx context.Context, repoID string) ([]StackRebaseStatus, error)
	ReconcileOnStartup(ctx context.Context) error
}

// RefUpdate represents a single Git reference update parsed from pre-receive/post-receive/proc-receive.
type RefUpdate struct {
	OldOID  string `json:"old_oid"`
	NewOID  string `json:"new_oid"`
	RefName string `json:"ref_name"`
}

// PushLeaseRequest opens a serialized push transaction across git-receive-pack hooks.
type PushLeaseRequest struct {
	RepoID          string
	OperatorID      string
	AgentIdentityID *string
	TokenClaims     *domain.TokenClaims
	PushOptions     map[string]string
	QuarantineDir   string
	AlternateDirs   string
	ClientIP        *string
	RequestID       *string
}

// PushLease represents an active per-repository write lock held across pre-receive -> post-receive.
type PushLease struct {
	PushTxID        string
	RepoID          string
	OperatorID      string
	AgentIdentityID *string
	TokenClaims     *domain.TokenClaims
	PushOptions     map[string]string
	QuarantineDir   string
	AlternateDirs   string
	ClientIP        *string
	RequestID       *string
	AcquiredAt      string
	ExpiresAt       string
}

// ImportResult summarizes stacks and revisions synchronized into SQLite from a Git push.
type ImportResult struct {
	Stacks []ImportedStack `json:"stacks"`
	JJOpID string          `json:"jj_op_id"`
}

// ImportedStack captures a single ChangeStack and its ordered Changes/ChangeRevisions created or updated on push.
type ImportedStack struct {
	Stack     *domain.ChangeStack     `json:"stack"`
	Changes   []domain.Change         `json:"changes"`
	Revisions []domain.ChangeRevision `json:"revisions"`
	ReviewURL string                  `json:"review_url"`
	SourceRef string                  `json:"source_ref"`
	ExportRef string                  `json:"export_ref"`
}

// FileOp describes an explicit file operation sent to ApplyPatch when PatchMode == "file_ops".
type FileOp struct {
	Op       string `json:"op"` // "upsert" | "delete" | "rename"
	Path     string `json:"path"`
	FromPath string `json:"from_path,omitempty"`
	Content  string `json:"content,omitempty"`
}

// ApplyPatchRequest models a controlled MCP/UI mutation against a Change or new stack node.
type ApplyPatchRequest struct {
	RepoID                 string
	IntentID               *string
	StackID                *string
	TargetJJChangeID       *string
	ParentJJChangeID       *string
	InsertAfterJJChangeID  *string
	InsertBeforeJJChangeID *string
	ExpectedBaseRevisionID *string
	Title                  string
	Description            string
	PatchMode              string // "unified_diff" | "file_ops"
	UnifiedDiff            string
	FileOps                []FileOp
	Claims                 *domain.TokenClaims
	OperatorID             string
	AgentIdentityID        *string
	AgentRunID             *string
	RequestID              *string
}

// ApplyPatchResult returns the updated or newly created ChangeRevision and any rebased descendants.
type ApplyPatchResult struct {
	StackID                    string               `json:"stack_id"`
	ChangeID                   string               `json:"change_id"`
	JJChangeID                 string               `json:"jj_change_id"`
	RevisionID                 string               `json:"revision_id"`
	RevisionNo                 int                  `json:"revision_no"`
	CommitSHA                  string               `json:"commit_sha"`
	TreeSHA                    string               `json:"tree_sha"`
	ConflictState              domain.ConflictState `json:"conflict_state"`
	ConflictPaths              []string             `json:"conflict_paths,omitempty"`
	RebasedDescendantChangeIDs []string             `json:"rebased_descendant_change_ids"`
	TaintedOrigin              bool                 `json:"tainted_origin"`
	JJOpID                     string               `json:"jj_op_id"`
}

// MergeStackRequest requests serial trunk-locked rebase and merge of an open ChangeStack.
type MergeStackRequest struct {
	RepoID                     string
	StackID                    string
	MergedByUserID             string
	ThroughJJChangeID          *string
	RequireCleanRebaseReverify bool
	RequestID                  *string
}

// MergeStackResult records the merged trunk commit and updated JJ operation state.
type MergeStackResult struct {
	StackID           string   `json:"stack_id"`
	MergeCommitSHA    string   `json:"merge_commit_sha"`
	MergedJJChangeIDs []string `json:"merged_jj_change_ids"`
	TrunkBranch       string   `json:"trunk_branch"`
	JJOpID            string   `json:"jj_op_id"`
}

// UnifiedDiffResult holds bounded per-file unified diffs between two Git commits.
type UnifiedDiffResult struct {
	BaseCommitSHA string     `json:"base_commit_sha"`
	HeadCommitSHA string     `json:"head_commit_sha"`
	Files         []DiffFile `json:"files"`
}

// DiffFile describes the diff of a single changed file, truncated at MaxFileDiffBytes if oversized.
type DiffFile struct {
	Path        string `json:"path"`
	OldPath     string `json:"old_path,omitempty"`
	ChangeType  string `json:"change_type"` // "added" | "modified" | "deleted" | "renamed"
	Additions   int    `json:"additions"`
	Deletions   int    `json:"deletions"`
	UnifiedDiff string `json:"unified_diff"`
	Truncated   bool   `json:"truncated"`
}

// MirrorImportRequest triggers lock-protected fast-forward trunk alignment from isolated mirror refs.
type MirrorImportRequest struct {
	RepoID           string
	UpstreamTrunkRef string // Defaults to "refs/mirrors/upstream/heads/<default_branch>"
	RequestID        *string
}

// MirrorImportResult summarizes the outcome of fast-forwarding trunk from upstream mirror refs.
type MirrorImportResult struct {
	Updated        bool                `json:"updated"`
	Diverged       bool                `json:"diverged"`
	OldHeadSHA     string              `json:"old_head_sha"`
	NewHeadSHA     string              `json:"new_head_sha"`
	JJOpID         string              `json:"jj_op_id"`
	AffectedStacks []StackRebaseStatus `json:"affected_stacks"`
}

// StackRebaseStatus dynamically reports whether an open ChangeStack trails the current trunk head.
type StackRebaseStatus struct {
	StackID          string `json:"stack_id"`
	NeedsRebase      bool   `json:"needs_rebase"`
	BehindTrunkCount int    `json:"behind_trunk_count"`
	BaseCommitSHA    string `json:"base_commit_sha"`
	TrunkHeadSHA     string `json:"trunk_head_sha"`
}

// JJCommitInfo holds parsed NDJSON fields from `jj log -T ...`.
type JJCommitInfo struct {
	CommitID    string   `json:"commit_id"`
	ChangeID    string   `json:"change_id"`
	Parents     []string `json:"parents"`
	Conflict    bool     `json:"conflict"`
	Empty       bool     `json:"empty"`
	Description string   `json:"description"`
	Author      struct {
		Name      string `json:"name"`
		Email     string `json:"email"`
		Timestamp string `json:"timestamp"`
	} `json:"author"`
	Bookmarks []string `json:"bookmarks"`
}
