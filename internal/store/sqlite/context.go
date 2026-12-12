package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/verset-dev/verset/internal/domain"
)

const contextSnapshotColumns = `
	id, repo_id, branch_name, commit_sha, tree_sha, index_kind, status,
	token_budget, token_count, file_count, symbol_count, summary_inline,
	snapshot_blob_sha256, snapshot_size_bytes, build_duration_ms, error_message, created_at`

func scanContextSnapshot(sc rowScanner) (*domain.ContextSnapshot, error) {
	var (
		cs       domain.ContextSnapshot
		kind     string
		status   string
		blobSHA  sql.NullString
		errMsg   sql.NullString
	)
	err := sc.Scan(
		&cs.ID,
		&cs.RepoID,
		&cs.BranchName,
		&cs.CommitSHA,
		&cs.TreeSHA,
		&kind,
		&status,
		&cs.TokenBudget,
		&cs.TokenCount,
		&cs.FileCount,
		&cs.SymbolCount,
		&cs.SummaryInline,
		&blobSHA,
		&cs.SnapshotSizeBytes,
		&cs.BuildDurationMS,
		&errMsg,
		&cs.CreatedAt,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	cs.IndexKind = domain.ContextIndexKind(kind)
	cs.Status = domain.ContextSnapshotStatus(status)
	cs.SnapshotBlobSHA256 = strPtr(blobSHA)
	cs.ErrorMessage = strPtr(errMsg)
	return &cs, nil
}

// UpsertContextSnapshot inserts or updates a ContextSnapshot keyed by (repo_id, tree_sha, index_kind),
// updating snap.ID to the persisted row ID via standard RETURNING.
func (s *Store) UpsertContextSnapshot(ctx context.Context, snap *domain.ContextSnapshot) error {
	if snap == nil || strings.TrimSpace(snap.ID) == "" || strings.TrimSpace(snap.RepoID) == "" ||
		strings.TrimSpace(snap.CommitSHA) == "" || strings.TrimSpace(snap.TreeSHA) == "" {
		return fmt.Errorf("%w: context snapshot id, repo_id, commit_sha, and tree_sha are required", domain.ErrInvalidInput)
	}
	if !snap.IndexKind.Valid() || !snap.Status.Valid() {
		return fmt.Errorf("%w: invalid context snapshot enum", domain.ErrInvalidInput)
	}
	branch := snap.BranchName
	if strings.TrimSpace(branch) == "" {
		branch = "main"
	}

	err := s.w().QueryRowContext(ctx, `
		INSERT INTO context_snapshots (
			id, repo_id, branch_name, commit_sha, tree_sha, index_kind, status,
			token_budget, token_count, file_count, symbol_count, summary_inline,
			snapshot_blob_sha256, snapshot_size_bytes, build_duration_ms, error_message, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (repo_id, tree_sha, index_kind) DO UPDATE SET
			branch_name = excluded.branch_name,
			commit_sha = excluded.commit_sha,
			status = excluded.status,
			token_budget = excluded.token_budget,
			token_count = excluded.token_count,
			file_count = excluded.file_count,
			symbol_count = excluded.symbol_count,
			summary_inline = excluded.summary_inline,
			snapshot_blob_sha256 = excluded.snapshot_blob_sha256,
			snapshot_size_bytes = excluded.snapshot_size_bytes,
			build_duration_ms = excluded.build_duration_ms,
			error_message = excluded.error_message
		RETURNING id`,
		snap.ID,
		snap.RepoID,
		branch,
		snap.CommitSHA,
		snap.TreeSHA,
		string(snap.IndexKind),
		string(snap.Status),
		snap.TokenBudget,
		snap.TokenCount,
		snap.FileCount,
		snap.SymbolCount,
		snap.SummaryInline,
		nullStr(snap.SnapshotBlobSHA256),
		snap.SnapshotSizeBytes,
		snap.BuildDurationMS,
		nullStr(snap.ErrorMessage),
		snap.CreatedAt,
	).Scan(&snap.ID)
	return mapErr(err)
}

// GetContextSnapshot fetches a ContextSnapshot by exact (repo_id, tree_sha, index_kind).
func (s *Store) GetContextSnapshot(ctx context.Context, repoID, treeSHA string, kind domain.ContextIndexKind) (*domain.ContextSnapshot, error) {
	if !kind.Valid() {
		return nil, fmt.Errorf("%w: invalid index_kind %q", domain.ErrInvalidInput, kind)
	}
	row := s.r().QueryRowContext(ctx, `
		SELECT `+contextSnapshotColumns+`
		FROM context_snapshots
		WHERE repo_id = ? AND tree_sha = ? AND index_kind = ?`,
		repoID, treeSHA, string(kind),
	)
	return scanContextSnapshot(row)
}

// GetLatestContextSnapshot fetches the most recent ContextSnapshot for a repo, branch, and kind.
func (s *Store) GetLatestContextSnapshot(ctx context.Context, repoID, branchName string, kind domain.ContextIndexKind) (*domain.ContextSnapshot, error) {
	if !kind.Valid() {
		return nil, fmt.Errorf("%w: invalid index_kind %q", domain.ErrInvalidInput, kind)
	}
	row := s.r().QueryRowContext(ctx, `
		SELECT `+contextSnapshotColumns+`
		FROM context_snapshots
		WHERE repo_id = ? AND branch_name = ? AND index_kind = ?
		ORDER BY created_at DESC, id DESC
		LIMIT 1`,
		repoID, branchName, string(kind),
	)
	return scanContextSnapshot(row)
}
