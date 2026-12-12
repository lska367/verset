package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/verset-dev/verset/internal/domain"
)

const repoColumns = `
	id, owner_id, owner_slug, name, description, visibility, default_branch,
	storage_rel_path, agents_md_sha256, agents_md_cached, policy_json,
	mirror_enabled, mirror_upstream_url, mirror_auth_kind, mirror_auth_ref,
	mirror_interval_sec, mirror_last_synced_at, mirror_last_status, mirror_last_error,
	head_commit_sha, jj_last_op_id, is_archived, created_at, updated_at`

func scanRepository(sc rowScanner) (*domain.Repository, error) {
	var (
		r                  domain.Repository
		visibility         string
		agentsMDSHA        sql.NullString
		mirrorEnabled      int
		mirrorURL          sql.NullString
		mirrorAuthKind     string
		mirrorAuthRef      sql.NullString
		mirrorLastSyncedAt sql.NullString
		mirrorLastStatus   string
		mirrorLastError    sql.NullString
		headCommitSHA      sql.NullString
		jjLastOpID         sql.NullString
		isArchived         int
	)
	err := sc.Scan(
		&r.ID,
		&r.OwnerID,
		&r.OwnerSlug,
		&r.Name,
		&r.Description,
		&visibility,
		&r.DefaultBranch,
		&r.StorageRelPath,
		&agentsMDSHA,
		&r.AgentsMDCached,
		&r.PolicyJSON,
		&mirrorEnabled,
		&mirrorURL,
		&mirrorAuthKind,
		&mirrorAuthRef,
		&r.MirrorIntervalSec,
		&mirrorLastSyncedAt,
		&mirrorLastStatus,
		&mirrorLastError,
		&headCommitSHA,
		&jjLastOpID,
		&isArchived,
		&r.CreatedAt,
		&r.UpdatedAt,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	r.Visibility = domain.RepoVisibility(visibility)
	r.AgentsMDSHA256 = strPtr(agentsMDSHA)
	r.MirrorEnabled = mirrorEnabled == 1
	r.MirrorUpstreamURL = strPtr(mirrorURL)
	r.MirrorAuthKind = domain.MirrorAuthKind(mirrorAuthKind)
	r.MirrorAuthRef = strPtr(mirrorAuthRef)
	r.MirrorLastSyncedAt = strPtr(mirrorLastSyncedAt)
	r.MirrorLastStatus = domain.MirrorSyncStatus(mirrorLastStatus)
	r.MirrorLastError = strPtr(mirrorLastError)
	r.HeadCommitSHA = strPtr(headCommitSHA)
	r.JJLastOpID = strPtr(jjLastOpID)
	r.IsArchived = isArchived == 1
	return &r, nil
}

// CreateRepository persists a new repository record.
func (s *Store) CreateRepository(ctx context.Context, repo *domain.Repository) error {
	if repo == nil || strings.TrimSpace(repo.ID) == "" || strings.TrimSpace(repo.OwnerID) == "" ||
		strings.TrimSpace(repo.OwnerSlug) == "" || strings.TrimSpace(repo.Name) == "" || strings.TrimSpace(repo.StorageRelPath) == "" {
		return fmt.Errorf("%w: repository id, owner_id, owner_slug, name, and storage_rel_path are required", domain.ErrInvalidInput)
	}
	if !repo.Visibility.Valid() || !repo.MirrorAuthKind.Valid() || !repo.MirrorLastStatus.Valid() {
		return fmt.Errorf("%w: invalid repository enum", domain.ErrInvalidInput)
	}
	defaultBranch := repo.DefaultBranch
	if strings.TrimSpace(defaultBranch) == "" {
		defaultBranch = "main"
	}
	_, err := s.w().ExecContext(ctx, `
		INSERT INTO repositories (
			id, owner_id, owner_slug, name, description, visibility, default_branch,
			storage_rel_path, agents_md_sha256, agents_md_cached, policy_json,
			mirror_enabled, mirror_upstream_url, mirror_auth_kind, mirror_auth_ref,
			mirror_interval_sec, mirror_last_synced_at, mirror_last_status, mirror_last_error,
			head_commit_sha, jj_last_op_id, is_archived, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		repo.ID,
		repo.OwnerID,
		repo.OwnerSlug,
		repo.Name,
		repo.Description,
		string(repo.Visibility),
		defaultBranch,
		repo.StorageRelPath,
		nullStr(repo.AgentsMDSHA256),
		repo.AgentsMDCached,
		defaultJSONObject(repo.PolicyJSON),
		boolToInt(repo.MirrorEnabled),
		nullStr(repo.MirrorUpstreamURL),
		string(repo.MirrorAuthKind),
		nullStr(repo.MirrorAuthRef),
		repo.MirrorIntervalSec,
		nullStr(repo.MirrorLastSyncedAt),
		string(repo.MirrorLastStatus),
		nullStr(repo.MirrorLastError),
		nullStr(repo.HeadCommitSHA),
		nullStr(repo.JJLastOpID),
		boolToInt(repo.IsArchived),
		repo.CreatedAt,
		repo.UpdatedAt,
	)
	return mapErr(err)
}

// GetRepositoryByID fetches a repository by UUIDv7 ID.
func (s *Store) GetRepositoryByID(ctx context.Context, id string) (*domain.Repository, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+repoColumns+` FROM repositories WHERE id = ?`, id)
	return scanRepository(row)
}

// GetRepositoryBySlug fetches a repository by "{owner_slug}" and "{name}".
func (s *Store) GetRepositoryBySlug(ctx context.Context, ownerSlug, name string) (*domain.Repository, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+repoColumns+` FROM repositories WHERE owner_slug = ? AND name = ?`, ownerSlug, name)
	return scanRepository(row)
}

// ListRepositories returns cursor-paginated repositories ordered newest-first by UUIDv7 ID.
func (s *Store) ListRepositories(ctx context.Context, cursor string, limit int) ([]domain.Repository, string, error) {
	lim := clampLimit(limit)
	var (
		rows *sql.Rows
		err  error
	)
	if cursor != "" {
		rows, err = s.r().QueryContext(ctx, `
			SELECT `+repoColumns+`
			FROM repositories
			WHERE id < ?
			ORDER BY id DESC
			LIMIT ?`, cursor, lim+1)
	} else {
		rows, err = s.r().QueryContext(ctx, `
			SELECT `+repoColumns+`
			FROM repositories
			ORDER BY id DESC
			LIMIT ?`, lim+1)
	}
	if err != nil {
		return nil, "", mapErr(err)
	}
	defer rows.Close()

	var items []domain.Repository
	for rows.Next() {
		item, err := scanRepository(rows)
		if err != nil {
			return nil, "", err
		}
		items = append(items, *item)
	}
	if err := rows.Err(); err != nil {
		return nil, "", mapErr(err)
	}

	nextCursor := ""
	if len(items) > lim {
		items = items[:lim]
		nextCursor = items[lim-1].ID
	}
	return items, nextCursor, nil
}

// UpdateRepository updates mutable repository metadata, mirror state, head SHA, and jj_last_op_id.
func (s *Store) UpdateRepository(ctx context.Context, repo *domain.Repository) error {
	if repo == nil || strings.TrimSpace(repo.ID) == "" {
		return fmt.Errorf("%w: repository id is required", domain.ErrInvalidInput)
	}
	if !repo.Visibility.Valid() || !repo.MirrorAuthKind.Valid() || !repo.MirrorLastStatus.Valid() {
		return fmt.Errorf("%w: invalid repository enum", domain.ErrInvalidInput)
	}
	res, err := s.w().ExecContext(ctx, `
		UPDATE repositories SET
			owner_id = ?,
			owner_slug = ?,
			name = ?,
			description = ?,
			visibility = ?,
			default_branch = ?,
			storage_rel_path = ?,
			agents_md_sha256 = ?,
			agents_md_cached = ?,
			policy_json = ?,
			mirror_enabled = ?,
			mirror_upstream_url = ?,
			mirror_auth_kind = ?,
			mirror_auth_ref = ?,
			mirror_interval_sec = ?,
			mirror_last_synced_at = ?,
			mirror_last_status = ?,
			mirror_last_error = ?,
			head_commit_sha = ?,
			jj_last_op_id = ?,
			is_archived = ?,
			updated_at = ?
		WHERE id = ?`,
		repo.OwnerID,
		repo.OwnerSlug,
		repo.Name,
		repo.Description,
		string(repo.Visibility),
		repo.DefaultBranch,
		repo.StorageRelPath,
		nullStr(repo.AgentsMDSHA256),
		repo.AgentsMDCached,
		defaultJSONObject(repo.PolicyJSON),
		boolToInt(repo.MirrorEnabled),
		nullStr(repo.MirrorUpstreamURL),
		string(repo.MirrorAuthKind),
		nullStr(repo.MirrorAuthRef),
		repo.MirrorIntervalSec,
		nullStr(repo.MirrorLastSyncedAt),
		string(repo.MirrorLastStatus),
		nullStr(repo.MirrorLastError),
		nullStr(repo.HeadCommitSHA),
		nullStr(repo.JJLastOpID),
		boolToInt(repo.IsArchived),
		repo.UpdatedAt,
		repo.ID,
	)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}
