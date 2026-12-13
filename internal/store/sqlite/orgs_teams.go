package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/lska367/verset/internal/domain"
)

const orgColumns = `
	org_id, slug, display_name, description, policy_json,
	created_by_user_id, created_at, updated_at`

func scanOrganization(sc rowScanner) (*domain.Organization, error) {
	var o domain.Organization
	err := sc.Scan(
		&o.OrgID,
		&o.Slug,
		&o.DisplayName,
		&o.Description,
		&o.PolicyJSON,
		&o.CreatedByUserID,
		&o.CreatedAt,
		&o.UpdatedAt,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	return &o, nil
}

// CreateOrganization creates a new organization namespace.
func (s *Store) CreateOrganization(ctx context.Context, org *domain.Organization) error {
	if org == nil ||
		strings.TrimSpace(org.OrgID) == "" ||
		strings.TrimSpace(org.Slug) == "" ||
		strings.TrimSpace(org.DisplayName) == "" ||
		strings.TrimSpace(org.CreatedByUserID) == "" {
		return fmt.Errorf("%w: org_id, slug, display_name, and created_by_user_id are required", domain.ErrInvalidInput)
	}
	_, err := s.w().ExecContext(ctx, `
		INSERT INTO organizations (
			org_id, slug, display_name, description, policy_json,
			created_by_user_id, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		org.OrgID,
		org.Slug,
		org.DisplayName,
		org.Description,
		defaultJSONObject(org.PolicyJSON),
		org.CreatedByUserID,
		org.CreatedAt,
		org.UpdatedAt,
	)
	return mapErr(err)
}

// GetOrganizationByID retrieves an organization by org_id.
func (s *Store) GetOrganizationByID(ctx context.Context, orgID string) (*domain.Organization, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+orgColumns+` FROM organizations WHERE org_id = ?`, orgID)
	return scanOrganization(row)
}

// GetOrganizationBySlug retrieves an organization by unique slug.
func (s *Store) GetOrganizationBySlug(ctx context.Context, slug string) (*domain.Organization, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+orgColumns+` FROM organizations WHERE slug = ?`, slug)
	return scanOrganization(row)
}

// ListOrganizations lists organizations newest-first with UUIDv7 keyset pagination.
func (s *Store) ListOrganizations(ctx context.Context, cursor string, limit int) ([]domain.Organization, string, error) {
	lim := clampLimit(limit)
	var (
		rows *sql.Rows
		err  error
	)
	if cursor != "" {
		rows, err = s.r().QueryContext(ctx, `
			SELECT `+orgColumns+`
			FROM organizations
			WHERE org_id < ?
			ORDER BY org_id DESC
			LIMIT ?`, cursor, lim+1)
	} else {
		rows, err = s.r().QueryContext(ctx, `
			SELECT `+orgColumns+`
			FROM organizations
			ORDER BY org_id DESC
			LIMIT ?`, lim+1)
	}
	if err != nil {
		return nil, "", mapErr(err)
	}
	defer rows.Close()

	var items []domain.Organization
	for rows.Next() {
		item, err := scanOrganization(rows)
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
		nextCursor = items[lim-1].OrgID
	}
	return items, nextCursor, nil
}

// ListOrganizationsForUser lists organizations that userID belongs to.
func (s *Store) ListOrganizationsForUser(ctx context.Context, userID string) ([]domain.Organization, error) {
	rows, err := s.r().QueryContext(ctx, `
		SELECT o.org_id, o.slug, o.display_name, o.description, o.policy_json,
		       o.created_by_user_id, o.created_at, o.updated_at
		FROM organizations o
		JOIN organization_members om ON om.org_id = o.org_id
		WHERE om.user_id = ?
		ORDER BY o.slug ASC`, userID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []domain.Organization
	for rows.Next() {
		item, err := scanOrganization(rows)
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

// UpdateOrganization updates mutable organization metadata and policy_json.
func (s *Store) UpdateOrganization(ctx context.Context, org *domain.Organization) error {
	if org == nil || strings.TrimSpace(org.OrgID) == "" || strings.TrimSpace(org.Slug) == "" || strings.TrimSpace(org.DisplayName) == "" {
		return fmt.Errorf("%w: org_id, slug, and display_name are required", domain.ErrInvalidInput)
	}
	updatedAt := org.UpdatedAt
	if strings.TrimSpace(updatedAt) == "" {
		updatedAt = domain.NowUTC()
	}
	res, err := s.w().ExecContext(ctx, `
		UPDATE organizations SET
			slug = ?,
			display_name = ?,
			description = ?,
			policy_json = ?,
			updated_at = ?
		WHERE org_id = ?`,
		org.Slug,
		org.DisplayName,
		org.Description,
		defaultJSONObject(org.PolicyJSON),
		updatedAt,
		org.OrgID,
	)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}

// DeleteOrganization deletes an organization by org_id (cascading members and teams; setting repositories.org_id NULL).
func (s *Store) DeleteOrganization(ctx context.Context, orgID string) error {
	if strings.TrimSpace(orgID) == "" {
		return fmt.Errorf("%w: org_id is required", domain.ErrInvalidInput)
	}
	res, err := s.w().ExecContext(ctx, `DELETE FROM organizations WHERE org_id = ?`, orgID)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}

// UpsertOrgMember adds or updates a user's membership role in an organization.
func (s *Store) UpsertOrgMember(ctx context.Context, member *domain.OrgMember) error {
	if member == nil || strings.TrimSpace(member.OrgID) == "" || strings.TrimSpace(member.UserID) == "" {
		return fmt.Errorf("%w: org_id and user_id are required", domain.ErrInvalidInput)
	}
	if !member.Role.Valid() {
		return fmt.Errorf("%w: invalid org role %q", domain.ErrInvalidInput, member.Role)
	}
	createdAt := member.CreatedAt
	if strings.TrimSpace(createdAt) == "" {
		createdAt = domain.NowUTC()
	}
	_, err := s.w().ExecContext(ctx, `
		INSERT INTO organization_members (org_id, user_id, role, created_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT (org_id, user_id) DO UPDATE SET
			role = excluded.role`,
		member.OrgID, member.UserID, string(member.Role), createdAt,
	)
	return mapErr(err)
}

// GetOrgMember fetches a single user's membership in orgID.
func (s *Store) GetOrgMember(ctx context.Context, orgID, userID string) (*domain.OrgMember, error) {
	var (
		m    domain.OrgMember
		role string
	)
	err := s.r().QueryRowContext(ctx, `
		SELECT org_id, user_id, role, created_at
		FROM organization_members
		WHERE org_id = ? AND user_id = ?`, orgID, userID,
	).Scan(&m.OrgID, &m.UserID, &role, &m.CreatedAt)
	if err != nil {
		return nil, mapErr(err)
	}
	m.Role = domain.OrgRole(role)
	return &m, nil
}

// ListOrgMembers lists all members of an organization.
func (s *Store) ListOrgMembers(ctx context.Context, orgID string) ([]domain.OrgMember, error) {
	rows, err := s.r().QueryContext(ctx, `
		SELECT org_id, user_id, role, created_at
		FROM organization_members
		WHERE org_id = ?
		ORDER BY created_at ASC, user_id ASC`, orgID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []domain.OrgMember
	for rows.Next() {
		var (
			m    domain.OrgMember
			role string
		)
		if err := rows.Scan(&m.OrgID, &m.UserID, &role, &m.CreatedAt); err != nil {
			return nil, mapErr(err)
		}
		m.Role = domain.OrgRole(role)
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

// RemoveOrgMember removes a user from an organization.
func (s *Store) RemoveOrgMember(ctx context.Context, orgID, userID string) error {
	res, err := s.w().ExecContext(ctx, `
		DELETE FROM organization_members WHERE org_id = ? AND user_id = ?`,
		orgID, userID,
	)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}

const teamColumns = `
	team_id, org_id, slug, name, description, parent_team_id, created_at, updated_at`

func scanTeam(sc rowScanner) (*domain.Team, error) {
	var (
		t            domain.Team
		parentTeamID sql.NullString
	)
	err := sc.Scan(
		&t.TeamID,
		&t.OrgID,
		&t.Slug,
		&t.Name,
		&t.Description,
		&parentTeamID,
		&t.CreatedAt,
		&t.UpdatedAt,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	t.ParentTeamID = strPtr(parentTeamID)
	return &t, nil
}

// CreateTeam creates a team inside an organization.
func (s *Store) CreateTeam(ctx context.Context, team *domain.Team) error {
	if team == nil ||
		strings.TrimSpace(team.TeamID) == "" ||
		strings.TrimSpace(team.OrgID) == "" ||
		strings.TrimSpace(team.Slug) == "" ||
		strings.TrimSpace(team.Name) == "" {
		return fmt.Errorf("%w: team_id, org_id, slug, and name are required", domain.ErrInvalidInput)
	}
	if team.ParentTeamID != nil && *team.ParentTeamID == team.TeamID {
		return fmt.Errorf("%w: team cannot be its own parent", domain.ErrInvalidInput)
	}
	_, err := s.w().ExecContext(ctx, `
		INSERT INTO teams (
			team_id, org_id, slug, name, description, parent_team_id, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		team.TeamID,
		team.OrgID,
		team.Slug,
		team.Name,
		team.Description,
		nullStr(team.ParentTeamID),
		team.CreatedAt,
		team.UpdatedAt,
	)
	return mapErr(err)
}

// GetTeamByID fetches a team by team_id.
func (s *Store) GetTeamByID(ctx context.Context, teamID string) (*domain.Team, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+teamColumns+` FROM teams WHERE team_id = ?`, teamID)
	return scanTeam(row)
}

// GetTeamBySlug fetches a team by (org_id, slug).
func (s *Store) GetTeamBySlug(ctx context.Context, orgID, slug string) (*domain.Team, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+teamColumns+` FROM teams WHERE org_id = ? AND slug = ?`, orgID, slug)
	return scanTeam(row)
}

// ListTeamsByOrg lists all teams belonging to orgID ordered by slug.
func (s *Store) ListTeamsByOrg(ctx context.Context, orgID string) ([]domain.Team, error) {
	rows, err := s.r().QueryContext(ctx, `
		SELECT `+teamColumns+`
		FROM teams
		WHERE org_id = ?
		ORDER BY slug ASC`, orgID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []domain.Team
	for rows.Next() {
		item, err := scanTeam(rows)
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

// UpdateTeam updates mutable fields on a team.
func (s *Store) UpdateTeam(ctx context.Context, team *domain.Team) error {
	if team == nil || strings.TrimSpace(team.TeamID) == "" || strings.TrimSpace(team.Slug) == "" || strings.TrimSpace(team.Name) == "" {
		return fmt.Errorf("%w: team_id, slug, and name are required", domain.ErrInvalidInput)
	}
	if team.ParentTeamID != nil && *team.ParentTeamID == team.TeamID {
		return fmt.Errorf("%w: team cannot be its own parent", domain.ErrInvalidInput)
	}
	updatedAt := team.UpdatedAt
	if strings.TrimSpace(updatedAt) == "" {
		updatedAt = domain.NowUTC()
	}
	res, err := s.w().ExecContext(ctx, `
		UPDATE teams SET
			slug = ?,
			name = ?,
			description = ?,
			parent_team_id = ?,
			updated_at = ?
		WHERE team_id = ?`,
		team.Slug,
		team.Name,
		team.Description,
		nullStr(team.ParentTeamID),
		updatedAt,
		team.TeamID,
	)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}

// DeleteTeam deletes a team by team_id.
func (s *Store) DeleteTeam(ctx context.Context, teamID string) error {
	if strings.TrimSpace(teamID) == "" {
		return fmt.Errorf("%w: team_id is required", domain.ErrInvalidInput)
	}
	res, err := s.w().ExecContext(ctx, `DELETE FROM teams WHERE team_id = ?`, teamID)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}

// UpsertTeamMember adds or updates a user's membership role in a team.
func (s *Store) UpsertTeamMember(ctx context.Context, member *domain.TeamMember) error {
	if member == nil || strings.TrimSpace(member.TeamID) == "" || strings.TrimSpace(member.UserID) == "" {
		return fmt.Errorf("%w: team_id and user_id are required", domain.ErrInvalidInput)
	}
	if !member.Role.Valid() {
		return fmt.Errorf("%w: invalid team role %q", domain.ErrInvalidInput, member.Role)
	}
	createdAt := member.CreatedAt
	if strings.TrimSpace(createdAt) == "" {
		createdAt = domain.NowUTC()
	}
	_, err := s.w().ExecContext(ctx, `
		INSERT INTO team_members (team_id, user_id, role, created_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT (team_id, user_id) DO UPDATE SET
			role = excluded.role`,
		member.TeamID, member.UserID, string(member.Role), createdAt,
	)
	return mapErr(err)
}

// ListTeamMembers lists all members of a team.
func (s *Store) ListTeamMembers(ctx context.Context, teamID string) ([]domain.TeamMember, error) {
	rows, err := s.r().QueryContext(ctx, `
		SELECT team_id, user_id, role, created_at
		FROM team_members
		WHERE team_id = ?
		ORDER BY created_at ASC, user_id ASC`, teamID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []domain.TeamMember
	for rows.Next() {
		var (
			tm   domain.TeamMember
			role string
		)
		if err := rows.Scan(&tm.TeamID, &tm.UserID, &role, &tm.CreatedAt); err != nil {
			return nil, mapErr(err)
		}
		tm.Role = domain.TeamRole(role)
		out = append(out, tm)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

// ListTeamsForUser lists teams within orgID (or across all orgs when orgID is empty) that userID belongs to.
func (s *Store) ListTeamsForUser(ctx context.Context, orgID, userID string) ([]domain.Team, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if strings.TrimSpace(orgID) != "" {
		rows, err = s.r().QueryContext(ctx, `
			SELECT t.team_id, t.org_id, t.slug, t.name, t.description, t.parent_team_id, t.created_at, t.updated_at
			FROM teams t
			JOIN team_members tm ON tm.team_id = t.team_id
			WHERE t.org_id = ? AND tm.user_id = ?
			ORDER BY t.slug ASC`, orgID, userID)
	} else {
		rows, err = s.r().QueryContext(ctx, `
			SELECT t.team_id, t.org_id, t.slug, t.name, t.description, t.parent_team_id, t.created_at, t.updated_at
			FROM teams t
			JOIN team_members tm ON tm.team_id = t.team_id
			WHERE tm.user_id = ?
			ORDER BY t.org_id ASC, t.slug ASC`, userID)
	}
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []domain.Team
	for rows.Next() {
		item, err := scanTeam(rows)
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

// RemoveTeamMember removes a user from a team.
func (s *Store) RemoveTeamMember(ctx context.Context, teamID, userID string) error {
	res, err := s.w().ExecContext(ctx, `
		DELETE FROM team_members WHERE team_id = ? AND user_id = ?`,
		teamID, userID,
	)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}

// UpsertRepoCollaborator grants or updates a direct user permission on a repository.
func (s *Store) UpsertRepoCollaborator(ctx context.Context, collab *domain.RepoCollaborator) error {
	if collab == nil || strings.TrimSpace(collab.RepoID) == "" || strings.TrimSpace(collab.UserID) == "" {
		return fmt.Errorf("%w: repo_id and user_id are required", domain.ErrInvalidInput)
	}
	if !collab.Permission.Valid() {
		return fmt.Errorf("%w: invalid repo permission %q", domain.ErrInvalidInput, collab.Permission)
	}
	now := domain.NowUTC()
	createdAt := collab.CreatedAt
	if strings.TrimSpace(createdAt) == "" {
		createdAt = now
	}
	updatedAt := collab.UpdatedAt
	if strings.TrimSpace(updatedAt) == "" {
		updatedAt = now
	}
	_, err := s.w().ExecContext(ctx, `
		INSERT INTO repository_collaborators (repo_id, user_id, permission, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (repo_id, user_id) DO UPDATE SET
			permission = excluded.permission,
			updated_at = excluded.updated_at`,
		collab.RepoID, collab.UserID, string(collab.Permission), createdAt, updatedAt,
	)
	return mapErr(err)
}

// GetRepoCollaborator fetches a direct collaborator grant on a repository.
func (s *Store) GetRepoCollaborator(ctx context.Context, repoID, userID string) (*domain.RepoCollaborator, error) {
	var (
		c    domain.RepoCollaborator
		perm string
	)
	err := s.r().QueryRowContext(ctx, `
		SELECT repo_id, user_id, permission, created_at, updated_at
		FROM repository_collaborators
		WHERE repo_id = ? AND user_id = ?`, repoID, userID,
	).Scan(&c.RepoID, &c.UserID, &perm, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return nil, mapErr(err)
	}
	c.Permission = domain.RepoPermission(perm)
	return &c, nil
}

// ListRepoCollaborators lists all direct user collaborators on a repository.
func (s *Store) ListRepoCollaborators(ctx context.Context, repoID string) ([]domain.RepoCollaborator, error) {
	rows, err := s.r().QueryContext(ctx, `
		SELECT repo_id, user_id, permission, created_at, updated_at
		FROM repository_collaborators
		WHERE repo_id = ?
		ORDER BY created_at ASC, user_id ASC`, repoID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []domain.RepoCollaborator
	for rows.Next() {
		var (
			c    domain.RepoCollaborator
			perm string
		)
		if err := rows.Scan(&c.RepoID, &c.UserID, &perm, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, mapErr(err)
		}
		c.Permission = domain.RepoPermission(perm)
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

// RemoveRepoCollaborator revokes a direct user collaborator grant on a repository.
func (s *Store) RemoveRepoCollaborator(ctx context.Context, repoID, userID string) error {
	res, err := s.w().ExecContext(ctx, `
		DELETE FROM repository_collaborators WHERE repo_id = ? AND user_id = ?`,
		repoID, userID,
	)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}

// UpsertRepoTeamAccess grants or updates a team's permission on a repository.
func (s *Store) UpsertRepoTeamAccess(ctx context.Context, access *domain.RepoTeamAccess) error {
	if access == nil || strings.TrimSpace(access.RepoID) == "" || strings.TrimSpace(access.TeamID) == "" {
		return fmt.Errorf("%w: repo_id and team_id are required", domain.ErrInvalidInput)
	}
	if !access.Permission.Valid() {
		return fmt.Errorf("%w: invalid repo permission %q", domain.ErrInvalidInput, access.Permission)
	}
	now := domain.NowUTC()
	createdAt := access.CreatedAt
	if strings.TrimSpace(createdAt) == "" {
		createdAt = now
	}
	updatedAt := access.UpdatedAt
	if strings.TrimSpace(updatedAt) == "" {
		updatedAt = now
	}
	_, err := s.w().ExecContext(ctx, `
		INSERT INTO repository_teams (repo_id, team_id, permission, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (repo_id, team_id) DO UPDATE SET
			permission = excluded.permission,
			updated_at = excluded.updated_at`,
		access.RepoID, access.TeamID, string(access.Permission), createdAt, updatedAt,
	)
	return mapErr(err)
}

// ListRepoTeams lists all team permission grants on a repository.
func (s *Store) ListRepoTeams(ctx context.Context, repoID string) ([]domain.RepoTeamAccess, error) {
	rows, err := s.r().QueryContext(ctx, `
		SELECT repo_id, team_id, permission, created_at, updated_at
		FROM repository_teams
		WHERE repo_id = ?
		ORDER BY created_at ASC, team_id ASC`, repoID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []domain.RepoTeamAccess
	for rows.Next() {
		var (
			rt   domain.RepoTeamAccess
			perm string
		)
		if err := rows.Scan(&rt.RepoID, &rt.TeamID, &perm, &rt.CreatedAt, &rt.UpdatedAt); err != nil {
			return nil, mapErr(err)
		}
		rt.Permission = domain.RepoPermission(perm)
		out = append(out, rt)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

// RemoveRepoTeamAccess revokes a team's permission grant on a repository.
func (s *Store) RemoveRepoTeamAccess(ctx context.Context, repoID, teamID string) error {
	res, err := s.w().ExecContext(ctx, `
		DELETE FROM repository_teams WHERE repo_id = ? AND team_id = ?`,
		repoID, teamID,
	)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}

// GetEffectiveRepoPermission computes the maximum effective repository permission for userID
// across: repository ownership, direct collaborator grant, team memberships (including inherited
// ancestor teams), owning organization membership role (owner->admin, maintainer->maintain,
// member->read), and repository visibility (public/internal -> read).
// Returns domain.ErrNotFound if repoID does not exist, and domain.RepoPermissionNone ("") if
// the user has no access.
func (s *Store) GetEffectiveRepoPermission(ctx context.Context, repoID, userID string) (domain.RepoPermission, error) {
	if strings.TrimSpace(repoID) == "" {
		return domain.RepoPermissionNone, fmt.Errorf("%w: repo_id is required", domain.ErrInvalidInput)
	}

	var (
		ownerID    string
		orgID      sql.NullString
		visibility string
	)
	err := s.r().QueryRowContext(ctx, `
		SELECT owner_id, org_id, visibility
		FROM repositories
		WHERE id = ?`, repoID,
	).Scan(&ownerID, &orgID, &visibility)
	if err != nil {
		return domain.RepoPermissionNone, mapErr(err)
	}

	effective := domain.RepoPermissionNone
	vis := domain.RepoVisibility(visibility)
	if vis == domain.VisibilityPublic {
		effective = domain.RepoPermissionRead
	}
	if strings.TrimSpace(userID) == "" {
		return effective, nil
	}
	if vis == domain.VisibilityInternal {
		effective = domain.MaxRepoPermission(effective, domain.RepoPermissionRead)
	}
	if ownerID == userID {
		return domain.RepoPermissionAdmin, nil
	}

	// 1. Direct collaborator permission.
	var directPerm string
	if err := s.r().QueryRowContext(ctx, `
		SELECT permission FROM repository_collaborators
		WHERE repo_id = ? AND user_id = ?`, repoID, userID,
	).Scan(&directPerm); err == nil {
		effective = domain.MaxRepoPermission(effective, domain.RepoPermission(directPerm))
	} else if err != sql.ErrNoRows {
		return domain.RepoPermissionNone, mapErr(err)
	}

	// 2. Team memberships (including ancestor team hierarchy).
	rows, err := s.r().QueryContext(ctx, `
		WITH RECURSIVE user_teams(team_id) AS (
			SELECT team_id FROM team_members WHERE user_id = ?
			UNION
			SELECT t.parent_team_id
			FROM teams t
			JOIN user_teams ut ON t.team_id = ut.team_id
			WHERE t.parent_team_id IS NOT NULL
		)
		SELECT rt.permission
		FROM repository_teams rt
		JOIN user_teams ut ON ut.team_id = rt.team_id
		WHERE rt.repo_id = ?`, userID, repoID)
	if err != nil {
		return domain.RepoPermissionNone, mapErr(err)
	}
	defer rows.Close()
	for rows.Next() {
		var teamPerm string
		if err := rows.Scan(&teamPerm); err != nil {
			return domain.RepoPermissionNone, mapErr(err)
		}
		effective = domain.MaxRepoPermission(effective, domain.RepoPermission(teamPerm))
	}
	if err := rows.Err(); err != nil {
		return domain.RepoPermissionNone, mapErr(err)
	}

	// 3. Owning organization membership role.
	if orgID.Valid && orgID.String != "" {
		var orgRole string
		if err := s.r().QueryRowContext(ctx, `
			SELECT role FROM organization_members
			WHERE org_id = ? AND user_id = ?`, orgID.String, userID,
		).Scan(&orgRole); err == nil {
			effective = domain.MaxRepoPermission(effective, domain.OrgRoleToRepoPermission(domain.OrgRole(orgRole)))
		} else if err != sql.ErrNoRows {
			return domain.RepoPermissionNone, mapErr(err)
		}
	}

	return effective, nil
}
