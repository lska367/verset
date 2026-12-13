package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/lska367/verset/internal/domain"
)

const repoColumns = `
	id, owner_id, owner_slug, name, description, visibility, default_branch,
	storage_rel_path, agents_md_sha256, agents_md_cached, policy_json,
	mirror_enabled, mirror_upstream_url, mirror_auth_kind, mirror_auth_ref,
	mirror_interval_sec, mirror_last_synced_at, mirror_last_status, mirror_last_error,
	head_commit_sha, jj_last_op_id, is_archived,
	org_id, mirror_provider, mirror_upstream_trunk_branch,
	mirror_webhook_secret_ref, mirror_bidirectional, mirror_remote_api_base,
	created_at, updated_at`

const repoColumnsAliased = `
	r.id, r.owner_id, r.owner_slug, r.name, r.description, r.visibility, r.default_branch,
	r.storage_rel_path, r.agents_md_sha256, r.agents_md_cached, r.policy_json,
	r.mirror_enabled, r.mirror_upstream_url, r.mirror_auth_kind, r.mirror_auth_ref,
	r.mirror_interval_sec, r.mirror_last_synced_at, r.mirror_last_status, r.mirror_last_error,
	r.head_commit_sha, r.jj_last_op_id, r.is_archived,
	r.org_id, r.mirror_provider, r.mirror_upstream_trunk_branch,
	r.mirror_webhook_secret_ref, r.mirror_bidirectional, r.mirror_remote_api_base,
	r.created_at, r.updated_at`

func scanRepository(sc rowScanner) (*domain.Repository, error) {
	var (
		r                   domain.Repository
		visibility          string
		agentsMDSHA         sql.NullString
		mirrorEnabled       int
		mirrorURL           sql.NullString
		mirrorAuthKind      string
		mirrorAuthRef       sql.NullString
		mirrorLastSyncedAt  sql.NullString
		mirrorLastStatus    string
		mirrorLastError     sql.NullString
		headCommitSHA       sql.NullString
		jjLastOpID          sql.NullString
		isArchived          int
		orgID               sql.NullString
		mirrorBidirectional int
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
		&orgID,
		&r.MirrorProvider,
		&r.MirrorUpstreamTrunkBranch,
		&r.MirrorWebhookSecretRef,
		&mirrorBidirectional,
		&r.MirrorRemoteAPIBase,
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
	r.OrgID = strPtr(orgID)
	r.MirrorBidirectional = mirrorBidirectional == 1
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
			head_commit_sha, jj_last_op_id, is_archived,
			org_id, mirror_provider, mirror_upstream_trunk_branch,
			mirror_webhook_secret_ref, mirror_bidirectional, mirror_remote_api_base,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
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
		nullStr(repo.OrgID),
		repo.MirrorProvider,
		repo.MirrorUpstreamTrunkBranch,
		repo.MirrorWebhookSecretRef,
		boolToInt(repo.MirrorBidirectional),
		repo.MirrorRemoteAPIBase,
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
			org_id = ?,
			mirror_provider = ?,
			mirror_upstream_trunk_branch = ?,
			mirror_webhook_secret_ref = ?,
			mirror_bidirectional = ?,
			mirror_remote_api_base = ?,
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
		nullStr(repo.OrgID),
		repo.MirrorProvider,
		repo.MirrorUpstreamTrunkBranch,
		repo.MirrorWebhookSecretRef,
		boolToInt(repo.MirrorBidirectional),
		repo.MirrorRemoteAPIBase,
		repo.UpdatedAt,
		repo.ID,
	)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}

// DeleteRepository removes a repository record by UUIDv7 ID (cascading dependent records).
func (s *Store) DeleteRepository(ctx context.Context, id string) error {
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("%w: repository id is required", domain.ErrInvalidInput)
	}
	res, err := s.w().ExecContext(ctx, `DELETE FROM repositories WHERE id = ?`, id)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}

// ListRepositoriesAccessibleByUser lists all repositories visible to userID ordered newest-first.
// When isAdmin is true, all repositories are returned. When userID is empty and not admin, only
// public repositories are returned. Otherwise, returns public, internal, owned, direct collaborator,
// team-granted (including ancestor teams), and owning-organization member repositories.
func (s *Store) ListRepositoriesAccessibleByUser(ctx context.Context, userID string, isAdmin bool) ([]domain.Repository, error) {
	var (
		rows *sql.Rows
		err  error
	)
	switch {
	case isAdmin:
		rows, err = s.r().QueryContext(ctx, `SELECT `+repoColumns+` FROM repositories ORDER BY id DESC`)
	case strings.TrimSpace(userID) == "":
		rows, err = s.r().QueryContext(ctx, `SELECT `+repoColumns+` FROM repositories WHERE visibility = 'public' ORDER BY id DESC`)
	default:
		rows, err = s.r().QueryContext(ctx, `
			WITH RECURSIVE user_teams(team_id) AS (
				SELECT team_id FROM team_members WHERE user_id = ?
				UNION
				SELECT t.parent_team_id
				FROM teams t
				JOIN user_teams ut ON t.team_id = ut.team_id
				WHERE t.parent_team_id IS NOT NULL
			)
			SELECT `+repoColumnsAliased+`
			FROM repositories r
			WHERE r.visibility IN ('public', 'internal')
			   OR r.owner_id = ?
			   OR EXISTS (
			       SELECT 1 FROM repository_collaborators rc
			       WHERE rc.repo_id = r.id AND rc.user_id = ?
			   )
			   OR EXISTS (
			       SELECT 1 FROM repository_teams rt
			       JOIN user_teams ut ON ut.team_id = rt.team_id
			       WHERE rt.repo_id = r.id
			   )
			   OR (
			       r.org_id IS NOT NULL AND EXISTS (
			           SELECT 1 FROM organization_members om
			           WHERE om.org_id = r.org_id AND om.user_id = ?
			       )
			   )
			ORDER BY r.id DESC`,
			userID, userID, userID, userID,
		)
	}
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []domain.Repository
	for rows.Next() {
		item, err := scanRepository(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *item)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}
