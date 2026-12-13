package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/lska367/verset/internal/domain"
)

const (
	stackColumnsAliased = `
		cs.id, cs.repo_id, cs.intent_id, cs.sequence_no, cs.title, cs.description, cs.target_branch,
		cs.base_commit_sha, cs.status, cs.source_kind, cs.source_ref, cs.operator_id, cs.agent_identity_id,
		cs.is_selected, cs.rank, cs.head_jj_change_id, cs.merge_commit_sha, cs.merged_by_user_id,
		cs.merged_at, cs.closed_at, cs.created_at, cs.updated_at`

	intentColumnsAliased = `
		i.id, i.repo_id, i.sequence_no, i.title, i.spec_markdown, i.origin_kind, i.external_ref,
		i.status, i.plan_markdown, i.plan_structured_json, i.plan_digest_sha256, i.plan_version,
		i.created_by_user_id, i.assigned_agent_id, i.plan_proposed_by_agent_id, i.plan_proposed_at,
		i.plan_approved_by_user_id, i.plan_approved_at, i.acceptance_criteria_json,
		i.is_tainted, i.completed_at, i.created_at, i.updated_at`

	agentRunColumnsAliased = `
		arun.id, arun.repo_id, arun.intent_id, arun.stack_id, arun.change_id, arun.operator_id, arun.agent_identity_id,
		arun.capability_token_id, arun.otel_trace_id, arun.otel_root_span_id, arun.gen_ai_provider,
		arun.gen_ai_request_model, arun.gen_ai_response_model, arun.status, arun.input_tokens, arun.output_tokens,
		arun.cache_read_tokens, arun.cost_usd, arun.duration_ms, arun.prompt_digest_sha256, arun.trajectory_format,
		arun.trajectory_blob_sha256, arun.trajectory_size_bytes, arun.agent_trace_json, arun.summary_text,
		arun.error_message, arun.started_at, arun.ended_at, arun.created_at, arun.updated_at`

	auditEventColumnsAliased = `
		ae.id, ae.repo_id, ae.actor_user_id, ae.actor_agent_id, ae.capability_token_id,
		ae.event_type, ae.severity, ae.resource_type, ae.resource_id, ae.outcome,
		ae.client_ip, ae.request_id, ae.metadata_json, ae.created_at`
)

// accessibleReposCTE builds the canonical RBAC CTE named `accessible_repos(id)` matching
// ListRepositoriesAccessibleByUser and GetEffectiveRepoPermission exactly.
func accessibleReposCTE(userID string, isAdmin bool) (string, []any) {
	if isAdmin {
		return `WITH accessible_repos AS (SELECT id FROM repositories)`, nil
	}
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return `WITH accessible_repos AS (SELECT id FROM repositories WHERE visibility = 'public')`, nil
	}
	cte := `
		WITH RECURSIVE user_teams(team_id) AS (
			SELECT team_id FROM team_members WHERE user_id = ?
			UNION
			SELECT t.parent_team_id
			FROM teams t
			JOIN user_teams ut ON t.team_id = ut.team_id
			WHERE t.parent_team_id IS NOT NULL
		),
		accessible_repos AS (
			SELECT r.id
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
		)`
	return cte, []any{uid, uid, uid, uid}
}

func likeContainsPattern(raw string) string {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	repl := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + repl.Replace(trimmed) + "%"
}

func clampPlatformLimit(limit, def, max int) int {
	if limit <= 0 {
		return def
	}
	if limit > max {
		return max
	}
	return limit
}

func scanRepositorySummary(sc rowScanner) (*domain.RepositorySummary, error) {
	var (
		rs                  domain.RepositorySummary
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
		&rs.ID,
		&rs.OwnerID,
		&rs.OwnerSlug,
		&rs.Name,
		&rs.Description,
		&visibility,
		&rs.DefaultBranch,
		&rs.StorageRelPath,
		&agentsMDSHA,
		&rs.AgentsMDCached,
		&rs.PolicyJSON,
		&mirrorEnabled,
		&mirrorURL,
		&mirrorAuthKind,
		&mirrorAuthRef,
		&rs.MirrorIntervalSec,
		&mirrorLastSyncedAt,
		&mirrorLastStatus,
		&mirrorLastError,
		&headCommitSHA,
		&jjLastOpID,
		&isArchived,
		&orgID,
		&rs.MirrorProvider,
		&rs.MirrorUpstreamTrunkBranch,
		&rs.MirrorWebhookSecretRef,
		&mirrorBidirectional,
		&rs.MirrorRemoteAPIBase,
		&rs.CreatedAt,
		&rs.UpdatedAt,
		&rs.OwnerUsername,
		&rs.OrgSlug,
		&rs.OrgDisplayName,
		&rs.OpenStacksCount,
		&rs.PendingIntentsCount,
		&rs.ActiveTokensCount,
		&rs.TaintedTokensCount,
		&rs.ReleasesCount,
		&rs.CollaboratorCount,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	rs.Visibility = domain.RepoVisibility(visibility)
	rs.AgentsMDSHA256 = strPtr(agentsMDSHA)
	rs.MirrorEnabled = mirrorEnabled == 1
	rs.MirrorUpstreamURL = strPtr(mirrorURL)
	rs.MirrorAuthKind = domain.MirrorAuthKind(mirrorAuthKind)
	rs.MirrorAuthRef = strPtr(mirrorAuthRef)
	rs.MirrorLastSyncedAt = strPtr(mirrorLastSyncedAt)
	rs.MirrorLastStatus = domain.MirrorSyncStatus(mirrorLastStatus)
	rs.MirrorLastError = strPtr(mirrorLastError)
	rs.HeadCommitSHA = strPtr(headCommitSHA)
	rs.JJLastOpID = strPtr(jjLastOpID)
	rs.IsArchived = isArchived == 1
	rs.OrgID = strPtr(orgID)
	rs.MirrorBidirectional = mirrorBidirectional == 1
	return &rs, nil
}

// ListRepositoriesWithSummary lists RBAC-accessible repositories enriched with owner/org
// metadata and live stack, intent, token, release, and collaborator counts.
func (s *Store) ListRepositoriesWithSummary(ctx context.Context, filter domain.RepoListFilter) ([]domain.RepositorySummary, error) {
	if filter.Visibility != "" && !filter.Visibility.Valid() {
		return nil, fmt.Errorf("%w: invalid visibility %q", domain.ErrInvalidInput, filter.Visibility)
	}
	sortKey := strings.ToLower(strings.TrimSpace(filter.Sort))
	var orderClause string
	switch sortKey {
	case "", "updated":
		orderClause = "ORDER BY r.updated_at DESC, r.id DESC"
	case "name":
		orderClause = "ORDER BY LOWER(r.owner_slug) ASC, LOWER(r.name) ASC, r.id DESC"
	case "stacks":
		orderClause = "ORDER BY open_stacks_count DESC, r.updated_at DESC, r.id DESC"
	default:
		return nil, fmt.Errorf("%w: invalid sort %q (must be updated, name, or stacks)", domain.ErrInvalidInput, filter.Sort)
	}

	limit := clampPlatformLimit(filter.Limit, defaultListLimit, 200)
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	cte, args := accessibleReposCTE(filter.UserID, filter.IsAdmin)
	now := domain.NowUTC()
	args = append(args, now, now)

	var clauses []string
	if q := strings.TrimSpace(filter.Query); q != "" {
		pat := likeContainsPattern(q)
		clauses = append(clauses, `(
			LOWER(r.owner_slug) LIKE ? ESCAPE '\'
			OR LOWER(r.name) LIKE ? ESCAPE '\'
			OR LOWER(r.owner_slug || '/' || r.name) LIKE ? ESCAPE '\'
			OR LOWER(r.description) LIKE ? ESCAPE '\'
			OR LOWER(u.username) LIKE ? ESCAPE '\'
			OR LOWER(COALESCE(o.slug, '')) LIKE ? ESCAPE '\'
			OR LOWER(COALESCE(o.display_name, '')) LIKE ? ESCAPE '\'
		)`)
		args = append(args, pat, pat, pat, pat, pat, pat, pat)
	}
	if filter.Visibility != "" {
		clauses = append(clauses, `r.visibility = ?`)
		args = append(args, string(filter.Visibility))
	}
	if orgSlug := strings.TrimSpace(filter.OrgSlug); orgSlug != "" {
		clauses = append(clauses, `LOWER(COALESCE(o.slug, '')) = LOWER(?)`)
		args = append(args, orgSlug)
	}
	if orgID := strings.TrimSpace(filter.OrgID); orgID != "" {
		clauses = append(clauses, `r.org_id = ?`)
		args = append(args, orgID)
	}
	if ownerUsername := strings.TrimSpace(filter.OwnerUsername); ownerUsername != "" {
		clauses = append(clauses, `(LOWER(u.username) = LOWER(?) OR LOWER(r.owner_slug) = LOWER(?))`)
		args = append(args, ownerUsername, ownerUsername)
	}
	if ownerID := strings.TrimSpace(filter.OwnerID); ownerID != "" {
		clauses = append(clauses, `r.owner_id = ?`)
		args = append(args, ownerID)
	}
	if filter.Archived != nil {
		clauses = append(clauses, `r.is_archived = ?`)
		args = append(args, boolToInt(*filter.Archived))
	}

	whereSQL := ""
	if len(clauses) > 0 {
		whereSQL = " WHERE " + strings.Join(clauses, " AND ")
	}

	query := cte + `
		SELECT
			` + repoColumnsAliased + `,
			u.username,
			COALESCE(o.slug, ''),
			COALESCE(o.display_name, ''),
			(SELECT COUNT(1) FROM change_stacks cs WHERE cs.repo_id = r.id AND cs.status = 'open') AS open_stacks_count,
			(SELECT COUNT(1) FROM intents i WHERE i.repo_id = r.id AND i.status IN ('draft', 'plan_pending')) AS pending_intents_count,
			(SELECT COUNT(1) FROM capability_tokens ct WHERE ct.repo_id = r.id AND ct.token_kind = 'agent_capability' AND ct.revoked_at IS NULL AND ct.expires_at > ?) AS active_tokens_count,
			(SELECT COUNT(1) FROM capability_tokens ct WHERE ct.repo_id = r.id AND ct.token_kind = 'agent_capability' AND ct.revoked_at IS NULL AND ct.expires_at > ? AND ct.taint_state != 'clean') AS tainted_tokens_count,
			(SELECT COUNT(1) FROM releases rel WHERE rel.repo_id = r.id) AS releases_count,
			(SELECT COUNT(1) FROM repository_collaborators rc WHERE rc.repo_id = r.id) AS collaborator_count
		FROM repositories r
		JOIN accessible_repos ar ON ar.id = r.id
		JOIN users u ON u.id = r.owner_id
		LEFT JOIN organizations o ON o.org_id = r.org_id` + whereSQL + `
		` + orderClause + `
		LIMIT ? OFFSET ?`
	args = append(args, limit, offset)

	rows, err := s.r().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	out := make([]domain.RepositorySummary, 0)
	for rows.Next() {
		item, err := scanRepositorySummary(rows)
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

// SearchStacksAccessible searches ChangeStacks across RBAC-accessible repositories by stack
// title, description, target branch, or member change titles.
func (s *Store) SearchStacksAccessible(ctx context.Context, userID string, isAdmin bool, query string, limit int) ([]domain.StackSearchHit, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return []domain.StackSearchHit{}, nil
	}
	lim := clampPlatformLimit(limit, defaultListLimit, maxListLimit)
	cte, args := accessibleReposCTE(userID, isAdmin)
	pat := likeContainsPattern(q)
	args = append(args, pat, pat, pat, pat, lim)

	sqlQuery := cte + `
		SELECT
			` + stackColumnsAliased + `,
			r.owner_slug || '/' || r.name AS repo_slug,
			owner_u.username AS owner_username,
			op_u.username AS operator_username,
			(SELECT COUNT(1) FROM changes ch WHERE ch.stack_id = cs.id) AS change_count
		FROM change_stacks cs
		JOIN repositories r ON r.id = cs.repo_id
		JOIN accessible_repos ar ON ar.id = r.id
		JOIN users owner_u ON owner_u.id = r.owner_id
		JOIN users op_u ON op_u.id = cs.operator_id
		WHERE (
			LOWER(cs.title) LIKE ? ESCAPE '\'
			OR LOWER(cs.description) LIKE ? ESCAPE '\'
			OR LOWER(cs.target_branch) LIKE ? ESCAPE '\'
			OR EXISTS (
				SELECT 1 FROM changes ch
				WHERE ch.stack_id = cs.id AND LOWER(ch.title) LIKE ? ESCAPE '\'
			)
		)
		ORDER BY cs.updated_at DESC, cs.id DESC
		LIMIT ?`

	rows, err := s.r().QueryContext(ctx, sqlQuery, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	out := make([]domain.StackSearchHit, 0)
	for rows.Next() {
		var (
			hit            domain.StackSearchHit
			intentID       sql.NullString
			status         string
			sourceKind     string
			sourceRef      sql.NullString
			agentID        sql.NullString
			isSelected     int
			rank           sql.NullInt64
			headJJChangeID sql.NullString
			mergeCommit    sql.NullString
			mergedBy       sql.NullString
			mergedAt       sql.NullString
			closedAt       sql.NullString
		)
		if err := rows.Scan(
			&hit.ID,
			&hit.RepoID,
			&intentID,
			&hit.SequenceNo,
			&hit.Title,
			&hit.Description,
			&hit.TargetBranch,
			&hit.BaseCommitSHA,
			&status,
			&sourceKind,
			&sourceRef,
			&hit.OperatorID,
			&agentID,
			&isSelected,
			&rank,
			&headJJChangeID,
			&mergeCommit,
			&mergedBy,
			&mergedAt,
			&closedAt,
			&hit.CreatedAt,
			&hit.UpdatedAt,
			&hit.RepoSlug,
			&hit.OwnerUsername,
			&hit.OperatorUsername,
			&hit.ChangeCount,
		); err != nil {
			return nil, mapErr(err)
		}
		hit.IntentID = strPtr(intentID)
		hit.Status = domain.StackStatus(status)
		hit.SourceKind = domain.StackSourceKind(sourceKind)
		hit.SourceRef = strPtr(sourceRef)
		hit.AgentIdentityID = strPtr(agentID)
		hit.IsSelected = isSelected == 1
		hit.Rank = intPtr(rank)
		hit.HeadJJChangeID = strPtr(headJJChangeID)
		hit.MergeCommitSHA = strPtr(mergeCommit)
		hit.MergedByUserID = strPtr(mergedBy)
		hit.MergedAt = strPtr(mergedAt)
		hit.ClosedAt = strPtr(closedAt)
		out = append(out, hit)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

// SearchIntentsAccessible searches Intents across RBAC-accessible repositories by title,
// spec_markdown, or status.
func (s *Store) SearchIntentsAccessible(ctx context.Context, userID string, isAdmin bool, query string, limit int) ([]domain.IntentSearchHit, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return []domain.IntentSearchHit{}, nil
	}
	lim := clampPlatformLimit(limit, defaultListLimit, maxListLimit)
	cte, args := accessibleReposCTE(userID, isAdmin)
	pat := likeContainsPattern(q)
	args = append(args, pat, pat, pat, lim)

	sqlQuery := cte + `
		SELECT
			` + intentColumnsAliased + `,
			r.owner_slug || '/' || r.name AS repo_slug,
			(SELECT COUNT(1) FROM change_stacks cs WHERE cs.intent_id = i.id) AS linked_stacks_count
		FROM intents i
		JOIN repositories r ON r.id = i.repo_id
		JOIN accessible_repos ar ON ar.id = r.id
		WHERE (
			LOWER(i.title) LIKE ? ESCAPE '\'
			OR LOWER(i.spec_markdown) LIKE ? ESCAPE '\'
			OR LOWER(i.status) LIKE ? ESCAPE '\'
		)
		ORDER BY i.updated_at DESC, i.id DESC
		LIMIT ?`

	rows, err := s.r().QueryContext(ctx, sqlQuery, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	out := make([]domain.IntentSearchHit, 0)
	for rows.Next() {
		item, err := scanIntentWithRepoSlug(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, domain.IntentSearchHit{
			Intent:            item.Intent,
			RepoSlug:          item.RepoSlug,
			LinkedStacksCount: item.LinkedStacksCount,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

func scanIntentWithRepoSlug(sc rowScanner) (*domain.MissionIntentItem, error) {
	var (
		item          domain.MissionIntentItem
		originKind    string
		externalRef   sql.NullString
		status        string
		planDigest    sql.NullString
		assignedAgent sql.NullString
		proposedAgent sql.NullString
		proposedAt    sql.NullString
		approvedUser  sql.NullString
		approvedAt    sql.NullString
		isTainted     int
		completedAt   sql.NullString
	)
	err := sc.Scan(
		&item.ID,
		&item.RepoID,
		&item.SequenceNo,
		&item.Title,
		&item.SpecMarkdown,
		&originKind,
		&externalRef,
		&status,
		&item.PlanMarkdown,
		&item.PlanStructuredJSON,
		&planDigest,
		&item.PlanVersion,
		&item.CreatedByUserID,
		&assignedAgent,
		&proposedAgent,
		&proposedAt,
		&approvedUser,
		&approvedAt,
		&item.AcceptanceCriteriaJSON,
		&isTainted,
		&completedAt,
		&item.CreatedAt,
		&item.UpdatedAt,
		&item.RepoSlug,
		&item.LinkedStacksCount,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	item.OriginKind = domain.IntentOriginKind(originKind)
	item.ExternalRef = strPtr(externalRef)
	item.Status = domain.IntentStatus(status)
	item.PlanDigestSHA256 = strPtr(planDigest)
	item.AssignedAgentID = strPtr(assignedAgent)
	item.PlanProposedByAgentID = strPtr(proposedAgent)
	item.PlanProposedAt = strPtr(proposedAt)
	item.PlanApprovedByUserID = strPtr(approvedUser)
	item.PlanApprovedAt = strPtr(approvedAt)
	item.IsTainted = isTainted == 1
	item.CompletedAt = strPtr(completedAt)
	return &item, nil
}

func scanOrganizationSummary(sc rowScanner) (*domain.OrganizationSummary, error) {
	var (
		os     domain.OrganizationSummary
		myRole string
	)
	err := sc.Scan(
		&os.OrgID,
		&os.Slug,
		&os.DisplayName,
		&os.Description,
		&os.PolicyJSON,
		&os.CreatedByUserID,
		&os.CreatedAt,
		&os.UpdatedAt,
		&os.MemberCount,
		&os.TeamCount,
		&os.RepoCount,
		&myRole,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	os.MyRole = domain.OrgRole(myRole)
	return &os, nil
}

// SearchOrganizations searches organizations visible to the caller (all for admins, member orgs
// for non-admins) and enriches each result with member, team, accessible repo counts, and my_role.
func (s *Store) SearchOrganizations(ctx context.Context, userID string, isAdmin bool, query string, limit int) ([]domain.OrganizationSummary, error) {
	uid := strings.TrimSpace(userID)
	if !isAdmin && uid == "" {
		return []domain.OrganizationSummary{}, nil
	}
	lim := clampPlatformLimit(limit, defaultListLimit, maxListLimit)
	cte, args := accessibleReposCTE(uid, isAdmin)
	args = append(args, uid)

	var clauses []string
	if !isAdmin {
		clauses = append(clauses, `EXISTS (SELECT 1 FROM organization_members om WHERE om.org_id = o.org_id AND om.user_id = ?)`)
		args = append(args, uid)
	}
	if q := strings.TrimSpace(query); q != "" {
		pat := likeContainsPattern(q)
		clauses = append(clauses, `(LOWER(o.slug) LIKE ? ESCAPE '\' OR LOWER(o.display_name) LIKE ? ESCAPE '\' OR LOWER(o.description) LIKE ? ESCAPE '\')`)
		args = append(args, pat, pat, pat)
	}
	whereSQL := ""
	if len(clauses) > 0 {
		whereSQL = " WHERE " + strings.Join(clauses, " AND ")
	}
	args = append(args, lim)

	sqlQuery := cte + `
		SELECT
			o.org_id, o.slug, o.display_name, o.description, o.policy_json,
			o.created_by_user_id, o.created_at, o.updated_at,
			(SELECT COUNT(1) FROM organization_members om WHERE om.org_id = o.org_id) AS member_count,
			(SELECT COUNT(1) FROM teams t WHERE t.org_id = o.org_id) AS team_count,
			(SELECT COUNT(1) FROM repositories r JOIN accessible_repos ar ON ar.id = r.id WHERE r.org_id = o.org_id) AS repo_count,
			COALESCE((SELECT om.role FROM organization_members om WHERE om.org_id = o.org_id AND om.user_id = ?), '') AS my_role
		FROM organizations o` + whereSQL + `
		ORDER BY LOWER(o.slug) ASC, o.org_id DESC
		LIMIT ?`

	rows, err := s.r().QueryContext(ctx, sqlQuery, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	out := make([]domain.OrganizationSummary, 0)
	for rows.Next() {
		item, err := scanOrganizationSummary(rows)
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

// ListOrganizationsSummary returns all organizations visible to the caller enriched with
// member, team, accessible repo counts, and caller role.
func (s *Store) ListOrganizationsSummary(ctx context.Context, userID string, isAdmin bool) ([]domain.OrganizationSummary, error) {
	return s.SearchOrganizations(ctx, userID, isAdmin, "", maxListLimit)
}

// GetOrganizationSummaryBySlug fetches an organization summary by slug (or org_id fallback)
// with accessible repo counts and caller role.
func (s *Store) GetOrganizationSummaryBySlug(ctx context.Context, slug, userID string, isAdmin bool) (*domain.OrganizationSummary, error) {
	target := strings.TrimSpace(slug)
	if target == "" {
		return nil, fmt.Errorf("%w: organization slug is required", domain.ErrInvalidInput)
	}
	uid := strings.TrimSpace(userID)
	cte, args := accessibleReposCTE(uid, isAdmin)
	args = append(args, uid, target, target)

	row := s.r().QueryRowContext(ctx, cte+`
		SELECT
			o.org_id, o.slug, o.display_name, o.description, o.policy_json,
			o.created_by_user_id, o.created_at, o.updated_at,
			(SELECT COUNT(1) FROM organization_members om WHERE om.org_id = o.org_id) AS member_count,
			(SELECT COUNT(1) FROM teams t WHERE t.org_id = o.org_id) AS team_count,
			(SELECT COUNT(1) FROM repositories r JOIN accessible_repos ar ON ar.id = r.id WHERE r.org_id = o.org_id) AS repo_count,
			COALESCE((SELECT om.role FROM organization_members om WHERE om.org_id = o.org_id AND om.user_id = ?), '') AS my_role
		FROM organizations o
		WHERE o.slug = ? OR o.org_id = ?
		LIMIT 1`, args...)
	return scanOrganizationSummary(row)
}

// ListRepositoriesByOrg returns repositories belonging to orgID that are accessible to (userID, isAdmin).
func (s *Store) ListRepositoriesByOrg(ctx context.Context, orgID, userID string, isAdmin bool) ([]domain.RepositorySummary, error) {
	if strings.TrimSpace(orgID) == "" {
		return nil, fmt.Errorf("%w: org_id is required", domain.ErrInvalidInput)
	}
	return s.ListRepositoriesWithSummary(ctx, domain.RepoListFilter{
		UserID:  userID,
		IsAdmin: isAdmin,
		OrgID:   strings.TrimSpace(orgID),
		Sort:    "updated",
		Limit:   maxListLimit,
	})
}

// SearchUsers returns safe people-directory entries filtered by query (username/display_name),
// role, and active status. Never selects or exposes password_hash.
func (s *Store) SearchUsers(ctx context.Context, query string, role string, status string, limit int) ([]domain.UserSummary, error) {
	lim := clampPlatformLimit(limit, defaultListLimit, maxListLimit)
	var (
		clauses []string
		args    []any
	)
	if q := strings.TrimSpace(query); q != "" {
		pat := likeContainsPattern(q)
		clauses = append(clauses, `(LOWER(u.username) LIKE ? ESCAPE '\' OR LOWER(u.display_name) LIKE ? ESCAPE '\')`)
		args = append(args, pat, pat)
	}
	if r := strings.ToLower(strings.TrimSpace(role)); r != "" {
		ur := domain.UserRole(r)
		if !ur.Valid() {
			return nil, fmt.Errorf("%w: invalid user role %q", domain.ErrInvalidInput, role)
		}
		clauses = append(clauses, `u.role = ?`)
		args = append(args, string(ur))
	}
	if st := strings.ToLower(strings.TrimSpace(status)); st != "" {
		switch st {
		case "active":
			clauses = append(clauses, `u.is_active = 1`)
		case "disabled", "inactive":
			clauses = append(clauses, `u.is_active = 0`)
		default:
			return nil, fmt.Errorf("%w: invalid user status %q (must be active or disabled)", domain.ErrInvalidInput, status)
		}
	}

	whereSQL := ""
	if len(clauses) > 0 {
		whereSQL = " WHERE " + strings.Join(clauses, " AND ")
	}
	args = append(args, lim)

	sqlQuery := `
		SELECT
			u.id,
			u.username,
			u.email,
			u.display_name,
			u.role,
			u.is_active,
			CASE
				WHEN json_valid(u.ssh_public_keys_json) AND json_type(u.ssh_public_keys_json) = 'array'
				THEN json_array_length(u.ssh_public_keys_json)
				ELSE 0
			END AS ssh_key_count,
			(SELECT COUNT(1) FROM repositories r WHERE r.owner_id = u.id) AS owned_repos_count,
			(SELECT COUNT(1) FROM organization_members om WHERE om.user_id = u.id) AS org_count,
			u.created_at,
			u.updated_at
		FROM users u` + whereSQL + `
		ORDER BY LOWER(u.username) ASC, u.id ASC
		LIMIT ?`

	rows, err := s.r().QueryContext(ctx, sqlQuery, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	out := make([]domain.UserSummary, 0)
	for rows.Next() {
		var (
			u        domain.UserSummary
			roleRaw  string
			isActive int
		)
		if err := rows.Scan(
			&u.ID,
			&u.Username,
			&u.Email,
			&u.DisplayName,
			&roleRaw,
			&isActive,
			&u.SSHKeyCount,
			&u.OwnedReposCount,
			&u.OrgCount,
			&u.CreatedAt,
			&u.UpdatedAt,
		); err != nil {
			return nil, mapErr(err)
		}
		u.Role = domain.UserRole(roleRaw)
		u.IsActive = isActive == 1
		if u.IsActive {
			u.Status = "active"
		} else {
			u.Status = "disabled"
		}
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

// GetUserByUsernameOrID fetches a user by UUIDv7 ID or unique username.
func (s *Store) GetUserByUsernameOrID(ctx context.Context, idOrUsername string) (*domain.User, error) {
	key := strings.TrimSpace(idOrUsername)
	if key == "" {
		return nil, domain.ErrNotFound
	}
	row := s.r().QueryRowContext(ctx, `
		SELECT `+userColumns+`
		FROM users
		WHERE id = ? OR username = ?
		LIMIT 1`, key, key)
	return scanUser(row)
}

// ListOrganizationMembershipsForUser lists organizations that userID belongs to along with
// role, member count, repo count, and join timestamp.
func (s *Store) ListOrganizationMembershipsForUser(ctx context.Context, userID string) ([]domain.OrganizationMembershipView, error) {
	rows, err := s.r().QueryContext(ctx, `
		SELECT
			o.org_id,
			o.slug,
			o.display_name,
			o.description,
			om.role,
			(SELECT COUNT(1) FROM organization_members om2 WHERE om2.org_id = o.org_id) AS member_count,
			(SELECT COUNT(1) FROM repositories r WHERE r.org_id = o.org_id) AS repo_count,
			om.created_at
		FROM organization_members om
		JOIN organizations o ON o.org_id = om.org_id
		WHERE om.user_id = ?
		ORDER BY LOWER(o.slug) ASC`, userID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	out := make([]domain.OrganizationMembershipView, 0)
	for rows.Next() {
		var (
			v       domain.OrganizationMembershipView
			roleRaw string
		)
		if err := rows.Scan(
			&v.OrgID,
			&v.Slug,
			&v.DisplayName,
			&v.Description,
			&roleRaw,
			&v.MemberCount,
			&v.RepoCount,
			&v.JoinedAt,
		); err != nil {
			return nil, mapErr(err)
		}
		v.Role = domain.OrgRole(roleRaw)
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

// ListTeamMembershipsForUser lists all teams across organizations that userID belongs to.
func (s *Store) ListTeamMembershipsForUser(ctx context.Context, userID string) ([]domain.TeamMembershipView, error) {
	rows, err := s.r().QueryContext(ctx, `
		SELECT
			t.team_id,
			t.org_id,
			o.slug,
			t.slug,
			t.name,
			t.description,
			tm.role,
			tm.created_at
		FROM team_members tm
		JOIN teams t ON t.team_id = tm.team_id
		JOIN organizations o ON o.org_id = t.org_id
		WHERE tm.user_id = ?
		ORDER BY LOWER(o.slug) ASC, LOWER(t.slug) ASC`, userID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	out := make([]domain.TeamMembershipView, 0)
	for rows.Next() {
		var (
			v       domain.TeamMembershipView
			roleRaw string
		)
		if err := rows.Scan(
			&v.TeamID,
			&v.OrgID,
			&v.OrgSlug,
			&v.Slug,
			&v.Name,
			&v.Description,
			&roleRaw,
			&v.JoinedAt,
		); err != nil {
			return nil, mapErr(err)
		}
		v.Role = domain.TeamRole(roleRaw)
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

// ListRepoAgentRuns lists recent AgentRuns across a repository ordered newest-first.
func (s *Store) ListRepoAgentRuns(ctx context.Context, repoID string, limit int) ([]domain.AgentRun, error) {
	lim := clampPlatformLimit(limit, 50, 200)
	rows, err := s.r().QueryContext(ctx, `
		SELECT `+agentRunColumns+`
		FROM agent_runs
		WHERE repo_id = ?
		ORDER BY started_at DESC, id DESC
		LIMIT ?`, repoID, lim)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	out := make([]domain.AgentRun, 0)
	for rows.Next() {
		item, err := scanAgentRun(rows)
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

// ListRepoVerificationBundles lists recent VerificationBundles across a repository newest-first.
func (s *Store) ListRepoVerificationBundles(ctx context.Context, repoID string, limit int) ([]domain.VerificationBundle, error) {
	lim := clampPlatformLimit(limit, 50, 200)
	rows, err := s.r().QueryContext(ctx, `
		SELECT `+verificationBundleColumns+`
		FROM verification_bundles
		WHERE repo_id = ?
		ORDER BY created_at DESC, id DESC
		LIMIT ?`, repoID, lim)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	out := make([]domain.VerificationBundle, 0)
	for rows.Next() {
		item, err := scanVerificationBundle(rows)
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

// ListPendingPlanIntentsAccessible returns plan_pending and draft intents across RBAC-accessible repos.
func (s *Store) ListPendingPlanIntentsAccessible(ctx context.Context, userID string, isAdmin bool, limit int) ([]domain.MissionIntentItem, error) {
	lim := clampPlatformLimit(limit, 25, maxListLimit)
	cte, args := accessibleReposCTE(userID, isAdmin)
	args = append(args, lim)

	rows, err := s.r().QueryContext(ctx, cte+`
		SELECT
			`+intentColumnsAliased+`,
			r.owner_slug || '/' || r.name AS repo_slug,
			(SELECT COUNT(1) FROM change_stacks cs WHERE cs.intent_id = i.id) AS linked_stacks_count
		FROM intents i
		JOIN repositories r ON r.id = i.repo_id
		JOIN accessible_repos ar ON ar.id = r.id
		WHERE i.status IN ('plan_pending', 'draft')
		ORDER BY CASE WHEN i.status = 'plan_pending' THEN 0 ELSE 1 END ASC, i.updated_at DESC, i.id DESC
		LIMIT ?`, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	out := make([]domain.MissionIntentItem, 0)
	for rows.Next() {
		item, err := scanIntentWithRepoSlug(rows)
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

// ListPendingReviewStacksAccessible returns open ChangeStacks across RBAC-accessible repos
// enriched with change/approval/verification/conflict/taint aggregates.
func (s *Store) ListPendingReviewStacksAccessible(ctx context.Context, userID string, isAdmin bool, limit int) ([]domain.MissionStackItem, error) {
	lim := clampPlatformLimit(limit, 25, maxListLimit)
	cte, args := accessibleReposCTE(userID, isAdmin)
	args = append(args, lim)

	rows, err := s.r().QueryContext(ctx, cte+`
		SELECT
			`+stackColumnsAliased+`,
			r.owner_slug || '/' || r.name AS repo_slug,
			(SELECT COUNT(1) FROM changes ch WHERE ch.stack_id = cs.id) AS change_count,
			(SELECT COUNT(1) FROM changes ch WHERE ch.stack_id = cs.id AND ch.review_state = 'approved') AS approved_count,
			(SELECT COUNT(1) FROM changes ch WHERE ch.stack_id = cs.id AND ch.latest_verification_status = 'passed') AS verified_passed_count,
			COALESCE((SELECT MAX(CASE WHEN ch.conflict_state = 'conflicted' THEN 1 ELSE 0 END) FROM changes ch WHERE ch.stack_id = cs.id), 0) AS has_conflicts,
			COALESCE((SELECT MAX(CASE WHEN ch.tainted_origin = 1 THEN 1 ELSE 0 END) FROM changes ch WHERE ch.stack_id = cs.id), 0) AS tainted,
			COALESCE(i.title, '') AS intent_title
		FROM change_stacks cs
		JOIN repositories r ON r.id = cs.repo_id
		JOIN accessible_repos ar ON ar.id = r.id
		LEFT JOIN intents i ON i.id = cs.intent_id
		WHERE cs.status = 'open'
		ORDER BY cs.updated_at DESC, cs.id DESC
		LIMIT ?`, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	out := make([]domain.MissionStackItem, 0)
	for rows.Next() {
		var (
			item           domain.MissionStackItem
			intentID       sql.NullString
			status         string
			sourceKind     string
			sourceRef      sql.NullString
			agentID        sql.NullString
			isSelected     int
			rank           sql.NullInt64
			headJJChangeID sql.NullString
			mergeCommit    sql.NullString
			mergedBy       sql.NullString
			mergedAt       sql.NullString
			closedAt       sql.NullString
			hasConflicts   int
			tainted        int
		)
		if err := rows.Scan(
			&item.ID,
			&item.RepoID,
			&intentID,
			&item.SequenceNo,
			&item.Title,
			&item.Description,
			&item.TargetBranch,
			&item.BaseCommitSHA,
			&status,
			&sourceKind,
			&sourceRef,
			&item.OperatorID,
			&agentID,
			&isSelected,
			&rank,
			&headJJChangeID,
			&mergeCommit,
			&mergedBy,
			&mergedAt,
			&closedAt,
			&item.CreatedAt,
			&item.UpdatedAt,
			&item.RepoSlug,
			&item.ChangeCount,
			&item.ApprovedCount,
			&item.VerifiedPassedCount,
			&hasConflicts,
			&tainted,
			&item.IntentTitle,
		); err != nil {
			return nil, mapErr(err)
		}
		item.IntentID = strPtr(intentID)
		item.Status = domain.StackStatus(status)
		item.SourceKind = domain.StackSourceKind(sourceKind)
		item.SourceRef = strPtr(sourceRef)
		item.AgentIdentityID = strPtr(agentID)
		item.IsSelected = isSelected == 1
		item.Rank = intPtr(rank)
		item.HeadJJChangeID = strPtr(headJJChangeID)
		item.MergeCommitSHA = strPtr(mergeCommit)
		item.MergedByUserID = strPtr(mergedBy)
		item.MergedAt = strPtr(mergedAt)
		item.ClosedAt = strPtr(closedAt)
		item.HasConflicts = hasConflicts == 1
		item.Tainted = tainted == 1
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

// ListActiveCapabilityTokensAccessible returns active (non-revoked, non-expired) vsc_ agent
// capability tokens across RBAC-accessible repositories along with spent token/cost telemetry.
// Never reads or exposes token_hash.
func (s *Store) ListActiveCapabilityTokensAccessible(ctx context.Context, userID string, isAdmin bool, limit int) ([]domain.MissionTokenItem, error) {
	lim := clampPlatformLimit(limit, 25, maxListLimit)
	cte, args := accessibleReposCTE(userID, isAdmin)
	now := domain.NowUTC()
	args = append(args, now, lim)

	rows, err := s.r().QueryContext(ctx, cte+`
		SELECT
			ct.id,
			ct.token_hint,
			ct.repo_id,
			r.owner_slug || '/' || r.name AS repo_slug,
			ct.intent_id,
			COALESCE(ct.agent_identity_id, ''),
			COALESCE(ai.display_name, ''),
			COALESCE(ai.slug, ''),
			ct.operator_id,
			u.username,
			ct.scopes_json,
			COALESCE((SELECT SUM(arun.cost_usd) FROM agent_runs arun WHERE arun.capability_token_id = ct.id), 0.0) AS spent_cost_usd,
			COALESCE((SELECT SUM(arun.input_tokens + arun.output_tokens) FROM agent_runs arun WHERE arun.capability_token_id = ct.id), 0) AS used_tokens,
			ct.max_tokens,
			ct.max_cost_usd,
			ct.taint_state,
			ct.tainted_at,
			ct.taint_reason,
			ct.expires_at,
			ct.last_used_at,
			ct.created_at
		FROM capability_tokens ct
		JOIN repositories r ON r.id = ct.repo_id
		JOIN accessible_repos ar ON ar.id = r.id
		JOIN users u ON u.id = ct.operator_id
		LEFT JOIN agent_identities ai ON ai.id = ct.agent_identity_id
		WHERE ct.token_kind = 'agent_capability'
		  AND ct.revoked_at IS NULL
		  AND ct.expires_at > ?
		ORDER BY CASE WHEN ct.taint_state != 'clean' THEN 0 ELSE 1 END ASC, ct.created_at DESC, ct.id DESC
		LIMIT ?`, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	out := make([]domain.MissionTokenItem, 0)
	for rows.Next() {
		var (
			item        domain.MissionTokenItem
			intentID    sql.NullString
			scopesRaw   string
			maxTokens   sql.NullInt64
			maxCost     sql.NullFloat64
			taintState  string
			taintedAt   sql.NullString
			taintReason sql.NullString
			lastUsedAt  sql.NullString
		)
		if err := rows.Scan(
			&item.ID,
			&item.TokenHint,
			&item.RepoID,
			&item.RepoSlug,
			&intentID,
			&item.AgentIdentityID,
			&item.AgentName,
			&item.AgentSlug,
			&item.OperatorID,
			&item.OperatorUsername,
			&scopesRaw,
			&item.SpentCostUSD,
			&item.UsedTokens,
			&maxTokens,
			&maxCost,
			&taintState,
			&taintedAt,
			&taintReason,
			&item.ExpiresAt,
			&lastUsedAt,
			&item.CreatedAt,
		); err != nil {
			return nil, mapErr(err)
		}
		item.IntentID = strPtr(intentID)
		item.MaxTokens = int64Ptr(maxTokens)
		item.MaxCostUSD = float64Ptr(maxCost)
		item.TaintState = domain.TaintState(taintState)
		item.TaintedAt = strPtr(taintedAt)
		item.TaintReason = strPtr(taintReason)
		item.LastUsedAt = strPtr(lastUsedAt)
		var scopeStrs []string
		if err := unmarshalJSONSlice(scopesRaw, &scopeStrs); err != nil {
			return nil, err
		}
		item.Scopes = make([]domain.Scope, len(scopeStrs))
		for i, sc := range scopeStrs {
			item.Scopes[i] = domain.Scope(sc)
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

// ListRecentAgentRunsAccessible returns recent AgentRuns across RBAC-accessible repositories.
func (s *Store) ListRecentAgentRunsAccessible(ctx context.Context, userID string, isAdmin bool, limit int) ([]domain.MissionAgentRunItem, error) {
	lim := clampPlatformLimit(limit, 25, maxListLimit)
	cte, args := accessibleReposCTE(userID, isAdmin)
	args = append(args, lim)

	rows, err := s.r().QueryContext(ctx, cte+`
		SELECT
			`+agentRunColumnsAliased+`,
			r.owner_slug || '/' || r.name AS repo_slug,
			COALESCE(ai.display_name, '') AS agent_name,
			COALESCE(ai.slug, '') AS agent_slug
		FROM agent_runs arun
		JOIN repositories r ON r.id = arun.repo_id
		JOIN accessible_repos ar ON ar.id = r.id
		LEFT JOIN agent_identities ai ON ai.id = arun.agent_identity_id
		ORDER BY arun.started_at DESC, arun.id DESC
		LIMIT ?`, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	out := make([]domain.MissionAgentRunItem, 0)
	for rows.Next() {
		var (
			item         domain.MissionAgentRunItem
			intentID     sql.NullString
			stackID      sql.NullString
			changeID     sql.NullString
			tokenID      sql.NullString
			traceID      sql.NullString
			rootSpanID   sql.NullString
			respModel    sql.NullString
			status       string
			promptDigest sql.NullString
			trajFmt      string
			trajBlob     sql.NullString
			errMsg       sql.NullString
			endedAt      sql.NullString
		)
		if err := rows.Scan(
			&item.ID,
			&item.RepoID,
			&intentID,
			&stackID,
			&changeID,
			&item.OperatorID,
			&item.AgentIdentityID,
			&tokenID,
			&traceID,
			&rootSpanID,
			&item.GenAIProvider,
			&item.GenAIRequestModel,
			&respModel,
			&status,
			&item.InputTokens,
			&item.OutputTokens,
			&item.CacheReadTokens,
			&item.CostUSD,
			&item.DurationMS,
			&promptDigest,
			&trajFmt,
			&trajBlob,
			&item.TrajectorySizeBytes,
			&item.AgentTraceJSON,
			&item.SummaryText,
			&errMsg,
			&item.StartedAt,
			&endedAt,
			&item.CreatedAt,
			&item.UpdatedAt,
			&item.RepoSlug,
			&item.AgentName,
			&item.AgentSlug,
		); err != nil {
			return nil, mapErr(err)
		}
		item.IntentID = strPtr(intentID)
		item.StackID = strPtr(stackID)
		item.ChangeID = strPtr(changeID)
		item.CapabilityTokenID = strPtr(tokenID)
		item.OTelTraceID = strPtr(traceID)
		item.OTelRootSpanID = strPtr(rootSpanID)
		item.GenAIResponseModel = strPtr(respModel)
		item.Status = domain.AgentRunStatus(status)
		item.PromptDigestSHA256 = strPtr(promptDigest)
		item.TrajectoryFormat = domain.TrajectoryFormat(trajFmt)
		item.TrajectoryBlobSHA256 = strPtr(trajBlob)
		item.ErrorMessage = strPtr(errMsg)
		item.EndedAt = strPtr(endedAt)
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

// ListRecentAuditEventsAccessible returns recent audit events scoped strictly to repositories
// accessible to the caller (plus the caller's own repo-less events; admins see all).
func (s *Store) ListRecentAuditEventsAccessible(ctx context.Context, userID string, isAdmin bool, limit int) ([]domain.AuditEvent, error) {
	lim := clampPlatformLimit(limit, 25, maxListLimit)
	var (
		rows *sql.Rows
		err  error
	)
	switch {
	case isAdmin:
		rows, err = s.r().QueryContext(ctx, `
			SELECT `+auditEventColumns+`
			FROM audit_events
			ORDER BY id DESC
			LIMIT ?`, lim)
	case strings.TrimSpace(userID) == "":
		return []domain.AuditEvent{}, nil
	default:
		uid := strings.TrimSpace(userID)
		cte, args := accessibleReposCTE(uid, false)
		args = append(args, uid, lim)
		rows, err = s.r().QueryContext(ctx, cte+`
			SELECT `+auditEventColumnsAliased+`
			FROM audit_events ae
			WHERE (ae.repo_id IS NOT NULL AND EXISTS (SELECT 1 FROM accessible_repos ar WHERE ar.id = ae.repo_id))
			   OR (ae.repo_id IS NULL AND ae.actor_user_id = ?)
			ORDER BY ae.id DESC
			LIMIT ?`, args...)
	}
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	out := make([]domain.AuditEvent, 0)
	for rows.Next() {
		ev, err := scanAuditEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *ev)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

// GetMissionControlMetrics computes RBAC-filtered operational metrics for Coding Agent Mission Control.
func (s *Store) GetMissionControlMetrics(ctx context.Context, userID string, isAdmin bool) (*domain.MissionControlSummary, error) {
	uid := strings.TrimSpace(userID)
	nowTime := time.Now().UTC()
	now := domain.FormatUTC(nowTime)
	since24h := domain.FormatUTC(nowTime.Add(-24 * time.Hour))

	cte, args := accessibleReposCTE(uid, isAdmin)

	var orgCountExpr string
	if isAdmin {
		orgCountExpr = `(SELECT COUNT(1) FROM organizations)`
	} else if uid != "" {
		orgCountExpr = `(SELECT COUNT(1) FROM organization_members WHERE user_id = ?)`
		args = append(args, uid)
	} else {
		orgCountExpr = `0`
	}

	args = append(args,
		now,      // active_vsc_tokens
		now,      // tainted_tokens
		since24h, // runs_24h
		since24h, // tokens_24h
		since24h, // cost_24h_usd
		since24h, // verifications_passed_24h
		since24h, // verifications_failed_24h
	)

	var m domain.MissionControlSummary
	err := s.r().QueryRowContext(ctx, cte+`
		SELECT
			(SELECT COUNT(1) FROM accessible_repos) AS total_repos,
			`+orgCountExpr+` AS total_orgs,
			(SELECT COUNT(1) FROM agent_identities WHERE is_active = 1) AS active_agents,
			(SELECT COUNT(1) FROM capability_tokens ct JOIN accessible_repos ar ON ar.id = ct.repo_id
			 WHERE ct.token_kind = 'agent_capability' AND ct.revoked_at IS NULL AND ct.expires_at > ?) AS active_vsc_tokens,
			(SELECT COUNT(1) FROM capability_tokens ct JOIN accessible_repos ar ON ar.id = ct.repo_id
			 WHERE ct.token_kind = 'agent_capability' AND ct.revoked_at IS NULL AND ct.expires_at > ? AND ct.taint_state != 'clean') AS tainted_tokens,
			(SELECT COUNT(1) FROM intents i JOIN accessible_repos ar ON ar.id = i.repo_id
			 WHERE i.status = 'plan_pending') AS pending_hitl1,
			(SELECT COUNT(1) FROM change_stacks cs JOIN accessible_repos ar ON ar.id = cs.repo_id
			 WHERE cs.status = 'open') AS pending_hitl2,
			(SELECT COUNT(1) FROM agent_runs arun JOIN accessible_repos ar ON ar.id = arun.repo_id
			 WHERE arun.started_at >= ?) AS runs_24h,
			(SELECT COALESCE(SUM(arun.input_tokens + arun.output_tokens), 0) FROM agent_runs arun JOIN accessible_repos ar ON ar.id = arun.repo_id
			 WHERE arun.started_at >= ?) AS tokens_24h,
			(SELECT COALESCE(SUM(arun.cost_usd), 0.0) FROM agent_runs arun JOIN accessible_repos ar ON ar.id = arun.repo_id
			 WHERE arun.started_at >= ?) AS cost_24h_usd,
			(SELECT COUNT(1) FROM verification_bundles vb JOIN accessible_repos ar ON ar.id = vb.repo_id
			 WHERE vb.created_at >= ? AND vb.status = 'passed') AS verifications_passed_24h,
			(SELECT COUNT(1) FROM verification_bundles vb JOIN accessible_repos ar ON ar.id = vb.repo_id
			 WHERE vb.created_at >= ? AND vb.status = 'failed') AS verifications_failed_24h`,
		args...,
	).Scan(
		&m.TotalRepos,
		&m.TotalOrgs,
		&m.ActiveAgents,
		&m.ActiveVSCTokens,
		&m.TaintedTokens,
		&m.PendingHITL1,
		&m.PendingHITL2,
		&m.Runs24h,
		&m.Tokens24h,
		&m.Cost24hUSD,
		&m.VerificationsPassed24h,
		&m.VerificationsFailed24h,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	return &m, nil
}

// CompareIntentStacks aggregates side-by-side quality, verification, SARIF, coverage, DSSE
// attestation, review, and agent telemetry metrics for every candidate stack linked to intentID.
func (s *Store) CompareIntentStacks(ctx context.Context, repoID, intentID string) ([]domain.BestOfNCandidate, error) {
	if strings.TrimSpace(repoID) == "" || strings.TrimSpace(intentID) == "" {
		return nil, fmt.Errorf("%w: repo_id and intent_id are required", domain.ErrInvalidInput)
	}
	intent, err := s.GetIntentByID(ctx, intentID)
	if err != nil {
		return nil, err
	}
	if intent.RepoID != repoID {
		return nil, domain.ErrNotFound
	}

	stacks, err := s.ListStacksByIntent(ctx, intentID)
	if err != nil {
		return nil, err
	}

	candidates := make([]domain.BestOfNCandidate, 0, len(stacks))
	for _, st := range stacks {
		if st.RepoID != repoID {
			continue
		}
		changes, err := s.ListChangesByStack(ctx, st.ID)
		if err != nil {
			return nil, err
		}

		cand := domain.BestOfNCandidate{
			Stack:        st,
			ChangeCount:  len(changes),
			VerifyStatus: domain.VerificationPending,
			AgentModels:  []string{},
		}

		var (
			hasFailed    bool
			hasFlaky     bool
			hasPending   bool
			passedCount  int
			dsseAllValid = len(changes) > 0
			hasAnyBundle bool

			covWeightedLines  int
			covWeightedSum    float64
			covSimpleCount    int
			covSimpleSum      float64
			covDeltaCount     int
			covDeltaSum       float64
		)

		for _, ch := range changes {
			cand.TotalAdditions += ch.Additions
			cand.TotalDeletions += ch.Deletions
			if ch.ConflictState == domain.ConflictConflicted {
				cand.HasConflicts = true
			}
			if ch.TaintedOrigin {
				cand.Tainted = true
			}

			// Active (non-superseded) review decisions on current tree_sha.
			decisions, err := s.ListReviewDecisionsByChange(ctx, ch.ID)
			if err != nil {
				return nil, err
			}
			for _, d := range decisions {
				if d.IsSuperseded {
					continue
				}
				if ch.CurrentTreeSHA != "" && d.ApprovedTreeSHA != ch.CurrentTreeSHA {
					continue
				}
				switch d.Decision {
				case domain.ReviewDecisionApproved:
					cand.ReviewsApproved++
				case domain.ReviewDecisionChangesRequested:
					cand.ReviewsChangesRequested++
				}
			}

			// Latest verification bundle for (change_id, current_tree_sha), falling back to latest for change.
			var bundle *domain.VerificationBundle
			if ch.CurrentTreeSHA != "" {
				b, bErr := s.GetLatestVerificationBundle(ctx, ch.ID, ch.CurrentTreeSHA)
				if bErr == nil {
					bundle = b
				} else if !errors.Is(bErr, domain.ErrNotFound) {
					return nil, bErr
				}
			}
			if bundle == nil {
				bList, bErr := s.ListVerificationBundlesByChange(ctx, ch.ID)
				if bErr != nil {
					return nil, bErr
				}
				if len(bList) > 0 {
					bundle = &bList[0]
				}
			}

			if bundle == nil {
				hasPending = true
				dsseAllValid = false
				continue
			}

			hasAnyBundle = true
			switch bundle.Status {
			case domain.VerificationFailed:
				hasFailed = true
			case domain.VerificationFlaky:
				hasFlaky = true
			case domain.VerificationPassed:
				passedCount++
			default:
				hasPending = true
			}

			cand.TestsPassed += bundle.TestsPassed
			cand.TestsFailed += bundle.TestsFailed

			if bundle.CoverageReport != nil {
				if bundle.CoverageReport.TotalLines > 0 {
					covWeightedLines += bundle.CoverageReport.TotalLines
					covWeightedSum += bundle.CoverageReport.LineRatePct * float64(bundle.CoverageReport.TotalLines)
				} else {
					covSimpleCount++
					covSimpleSum += bundle.CoverageReport.LineRatePct
				}
				if bundle.CoverageReport.DeltaPct != nil {
					covDeltaCount++
					covDeltaSum += *bundle.CoverageReport.DeltaPct
				} else if bundle.CoverageDeltaPct != nil {
					covDeltaCount++
					covDeltaSum += *bundle.CoverageDeltaPct
				}
			} else if bundle.CoverageDeltaPct != nil {
				covDeltaCount++
				covDeltaSum += *bundle.CoverageDeltaPct
			}

			for _, diag := range bundle.Diagnostics {
				switch diag.Severity {
				case domain.DiagnosticSeverityError:
					cand.SARIFErrors++
				case domain.DiagnosticSeverityWarning:
					cand.SARIFWarnings++
				}
			}

			if bundle.Status != domain.VerificationPassed ||
				bundle.AttestationFormat != domain.AttestationInTotoDSSEV1 ||
				bundle.AttestationBlobSHA256 == nil ||
				strings.TrimSpace(*bundle.AttestationBlobSHA256) == "" {
				dsseAllValid = false
			}
		}

		switch {
		case hasFailed:
			cand.VerifyStatus = domain.VerificationFailed
		case hasFlaky:
			cand.VerifyStatus = domain.VerificationFlaky
		case len(changes) > 0 && passedCount == len(changes) && !hasPending:
			cand.VerifyStatus = domain.VerificationPassed
		default:
			cand.VerifyStatus = domain.VerificationPending
		}

		if hasAnyBundle && dsseAllValid {
			cand.DSSEVerified = true
		}

		if covWeightedLines > 0 {
			rate := covWeightedSum / float64(covWeightedLines)
			cand.CoverageLineRate = &rate
		} else if covSimpleCount > 0 {
			rate := covSimpleSum / float64(covSimpleCount)
			cand.CoverageLineRate = &rate
		}
		if covDeltaCount > 0 {
			delta := covDeltaSum / float64(covDeltaCount)
			cand.CoverageDelta = &delta
		}

		// Aggregate agent runs linked to this stack or any of its changes.
		runRows, err := s.r().QueryContext(ctx, `
			SELECT DISTINCT `+agentRunColumns+`
			FROM agent_runs
			WHERE repo_id = ?
			  AND (
			      stack_id = ?
			      OR change_id IN (SELECT id FROM changes WHERE stack_id = ?)
			  )
			ORDER BY started_at ASC, id ASC`, repoID, st.ID, st.ID)
		if err != nil {
			return nil, mapErr(err)
		}
		modelSet := make(map[string]struct{})
		for runRows.Next() {
			run, rErr := scanAgentRun(runRows)
			if rErr != nil {
				runRows.Close()
				return nil, rErr
			}
			cand.TotalTokens += run.InputTokens + run.OutputTokens
			cand.TotalCostUSD += run.CostUSD
			cand.DurationMS += run.DurationMS

			model := strings.TrimSpace(run.GenAIRequestModel)
			if run.GenAIResponseModel != nil && strings.TrimSpace(*run.GenAIResponseModel) != "" {
				model = strings.TrimSpace(*run.GenAIResponseModel)
			}
			if model != "" && !strings.EqualFold(model, "unknown") {
				modelSet[model] = struct{}{}
			}
		}
		if rErr := runRows.Err(); rErr != nil {
			runRows.Close()
			return nil, mapErr(rErr)
		}
		runRows.Close()

		if len(modelSet) > 0 {
			models := make([]string, 0, len(modelSet))
			for m := range modelSet {
				models = append(models, m)
			}
			sort.Strings(models)
			cand.AgentModels = models
		}

		candidates = append(candidates, cand)
	}

	return candidates, nil
}
