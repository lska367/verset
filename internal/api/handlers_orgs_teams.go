package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/domain"
)

func (s *Router) resolveOrgParam(ctx context.Context, raw string) (*domain.Organization, error) {
	if s.orgStore == nil {
		return nil, fmt.Errorf("%w: organization store unavailable", domain.ErrInvalidInput)
	}
	param := strings.TrimSpace(raw)
	if param == "" {
		return nil, fmt.Errorf("%w: organization slug or id is required", domain.ErrInvalidInput)
	}
	org, err := s.orgStore.GetOrganizationBySlug(ctx, param)
	if err == nil {
		return org, nil
	}
	if errors.Is(err, domain.ErrNotFound) {
		return s.orgStore.GetOrganizationByID(ctx, param)
	}
	return nil, err
}

func (s *Router) resolveTeamParam(ctx context.Context, orgID, raw string) (*domain.Team, error) {
	if s.teamStore == nil {
		return nil, fmt.Errorf("%w: team store unavailable", domain.ErrInvalidInput)
	}
	param := strings.TrimSpace(raw)
	if param == "" {
		return nil, fmt.Errorf("%w: team slug or id is required", domain.ErrInvalidInput)
	}
	team, err := s.teamStore.GetTeamBySlug(ctx, orgID, param)
	if err == nil {
		return team, nil
	}
	if errors.Is(err, domain.ErrNotFound) {
		t, idErr := s.teamStore.GetTeamByID(ctx, param)
		if idErr != nil {
			return nil, idErr
		}
		if t.OrgID != orgID {
			return nil, domain.ErrNotFound
		}
		return t, nil
	}
	return nil, err
}

func (s *Router) orgMemberRole(ctx context.Context, orgID, userID string) (domain.OrgRole, bool, error) {
	if s.orgStore == nil {
		return "", false, nil
	}
	m, err := s.orgStore.GetOrgMember(ctx, orgID, userID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return "", false, nil
		}
		return "", false, err
	}
	return m.Role, true, nil
}

func (s *Router) canViewOrg(ctx context.Context, user *domain.User, orgID string) bool {
	if user == nil || !user.IsActive {
		return false
	}
	if user.Role == domain.UserRoleAdmin {
		return true
	}
	_, ok, err := s.orgMemberRole(ctx, orgID, user.ID)
	return err == nil && ok
}

func (s *Router) canManageOrg(ctx context.Context, user *domain.User, orgID string) bool {
	if user == nil || !user.IsActive || user.Role == domain.UserRoleViewer {
		return false
	}
	if user.Role == domain.UserRoleAdmin {
		return true
	}
	role, ok, err := s.orgMemberRole(ctx, orgID, user.ID)
	return err == nil && ok && (role == domain.OrgRoleOwner || role == domain.OrgRoleMaintainer)
}

func (s *Router) isOrgOwner(ctx context.Context, user *domain.User, orgID string) bool {
	if user == nil || !user.IsActive || user.Role == domain.UserRoleViewer {
		return false
	}
	if user.Role == domain.UserRoleAdmin {
		return true
	}
	role, ok, err := s.orgMemberRole(ctx, orgID, user.ID)
	return err == nil && ok && role == domain.OrgRoleOwner
}

func (s *Router) canManageTeam(ctx context.Context, user *domain.User, orgID, teamID string) bool {
	if s.canManageOrg(ctx, user, orgID) {
		return true
	}
	if user == nil || !user.IsActive || user.Role == domain.UserRoleViewer || s.teamStore == nil {
		return false
	}
	members, err := s.teamStore.ListTeamMembers(ctx, teamID)
	if err != nil {
		return false
	}
	for _, m := range members {
		if m.UserID == user.ID && m.Role == domain.TeamRoleMaintainer {
			return true
		}
	}
	return false
}

// --- Organizations ---

func (s *Router) handleListOrgs(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.orgStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "organization store is not available")
		return
	}
	act, _ := actorFromContext(ctx)
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human user required")
		return
	}

	cursor, limit, err := parsePagination(r)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	isAdmin := act.User.Role == domain.UserRoleAdmin

	if s.platformStore != nil {
		var summaries []domain.OrganizationSummary
		if q != "" {
			summaries, err = s.platformStore.SearchOrganizations(ctx, act.User.ID, isAdmin, q, limit)
		} else {
			summaries, err = s.platformStore.ListOrganizationsSummary(ctx, act.User.ID, isAdmin)
		}
		if err != nil {
			mapAndWriteError(w, r, err)
			return
		}
		if q == "" && len(summaries) > limit {
			summaries = summaries[:limit]
		}
		writeJSON(w, http.StatusOK, newPageResponse(summaries, ""))
		return
	}

	if isAdmin {
		orgs, nextCursor, err := s.orgStore.ListOrganizations(ctx, cursor, limit)
		if err != nil {
			mapAndWriteError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, newPageResponse(orgs, nextCursor))
		return
	}
	orgs, err := s.orgStore.ListOrganizationsForUser(ctx, act.User.ID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newPageResponse(orgs, ""))
}

type createOrgRequest struct {
	Slug        string `json:"slug"`
	DisplayName string `json:"display_name"`
	Description string `json:"description"`
	PolicyJSON  string `json:"policy_json"`
	Policy      any    `json:"policy"`
}

func (s *Router) handleCreateOrg(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.orgStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "organization store is not available")
		return
	}
	act, _ := actorFromContext(ctx)
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human user required")
		return
	}
	var req createOrgRequest
	if err := decodeJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	slug := strings.TrimSpace(req.Slug)
	if !validSlugRe.MatchString(slug) || strings.Contains(slug, "..") {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid organization slug")
		return
	}
	displayName := strings.TrimSpace(req.DisplayName)
	if displayName == "" {
		displayName = slug
	}
	policyJSON := strings.TrimSpace(req.PolicyJSON)
	if policyJSON == "" && req.Policy != nil {
		policyJSON = mustMarshalJSONObject(req.Policy)
	}
	if policyJSON == "" {
		policyJSON = "{}"
	}
	if !json.Valid([]byte(policyJSON)) {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "policy_json must be valid JSON")
		return
	}

	now := domain.FormatUTC(s.nowFn())
	org := &domain.Organization{
		OrgID:           domain.MustNewID(),
		Slug:            slug,
		DisplayName:     displayName,
		Description:     strings.TrimSpace(req.Description),
		PolicyJSON:      policyJSON,
		CreatedByUserID: act.User.ID,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := s.orgStore.CreateOrganization(ctx, org); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	// Automatically register creator as organization owner.
	if err := s.orgStore.UpsertOrgMember(ctx, &domain.OrgMember{
		OrgID:     org.OrgID,
		UserID:    act.User.ID,
		Role:      domain.OrgRoleOwner,
		CreatedAt: now,
	}); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	_ = s.store.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:           domain.MustNewID(),
		ActorUserID:  &act.User.ID,
		EventType:    "org.created",
		Severity:     domain.AuditSeverityInfo,
		ResourceType: "organization",
		ResourceID:   &org.OrgID,
		Outcome:      domain.AuditOutcomeSucceeded,
		ClientIP:     strPtrIfNonEmpty(clientIP(r)),
		RequestID:    strPtrIfNonEmpty(auth.RequestIDFromContext(ctx)),
		MetadataJSON: mustMarshalJSONObject(map[string]any{"slug": org.Slug}),
		CreatedAt:    now,
	})
	writeJSON(w, http.StatusCreated, org)
}

func (s *Router) handleGetOrg(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.orgStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "organization store is not available")
		return
	}
	act, _ := actorFromContext(ctx)
	org, err := s.resolveOrgParam(ctx, chi.URLParam(r, "org"))
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if !s.canViewOrg(ctx, act.User, org.OrgID) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "not a member of this organization")
		return
	}
	if s.platformStore != nil {
		if summary, sErr := s.platformStore.GetOrganizationSummaryBySlug(ctx, org.Slug, act.User.ID, act.User.Role == domain.UserRoleAdmin); sErr == nil && summary != nil {
			writeJSON(w, http.StatusOK, summary)
			return
		}
	}
	writeJSON(w, http.StatusOK, org)
}

type patchOrgRequest struct {
	DisplayName *string `json:"display_name"`
	Description *string `json:"description"`
	PolicyJSON  *string `json:"policy_json"`
	Policy      any     `json:"policy"`
}

func (s *Router) handlePatchOrg(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.orgStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "organization store is not available")
		return
	}
	act, _ := actorFromContext(ctx)
	org, err := s.resolveOrgParam(ctx, chi.URLParam(r, "org"))
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if !s.canManageOrg(ctx, act.User, org.OrgID) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "organization owner or maintainer privileges required")
		return
	}
	var req patchOrgRequest
	if err := decodeJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if req.DisplayName != nil {
		dn := strings.TrimSpace(*req.DisplayName)
		if dn == "" {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "display_name cannot be empty")
			return
		}
		org.DisplayName = dn
	}
	if req.Description != nil {
		org.Description = strings.TrimSpace(*req.Description)
	}
	if req.PolicyJSON != nil {
		raw := strings.TrimSpace(*req.PolicyJSON)
		if raw == "" {
			raw = "{}"
		}
		if !json.Valid([]byte(raw)) {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "policy_json must be valid JSON")
			return
		}
		org.PolicyJSON = raw
	} else if req.Policy != nil {
		org.PolicyJSON = mustMarshalJSONObject(req.Policy)
	}
	org.UpdatedAt = domain.FormatUTC(s.nowFn())
	if err := s.orgStore.UpdateOrganization(ctx, org); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, org)
}

func (s *Router) handleDeleteOrg(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.orgStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "organization store is not available")
		return
	}
	act, _ := actorFromContext(ctx)
	org, err := s.resolveOrgParam(ctx, chi.URLParam(r, "org"))
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if !s.isOrgOwner(ctx, act.User, org.OrgID) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "organization owner or global admin required to delete organization")
		return
	}
	if err := s.orgStore.DeleteOrganization(ctx, org.OrgID); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"deleted": true,
		"org_id":  org.OrgID,
		"slug":    org.Slug,
	})
}

// --- Organization Members ---

func (s *Router) handleListOrgMembers(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.orgStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "organization store is not available")
		return
	}
	act, _ := actorFromContext(ctx)
	org, err := s.resolveOrgParam(ctx, chi.URLParam(r, "org"))
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if !s.canViewOrg(ctx, act.User, org.OrgID) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "not a member of this organization")
		return
	}
	members, err := s.orgStore.ListOrgMembers(ctx, org.OrgID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newPageResponse(members, ""))
}

type upsertOrgMemberRequest struct {
	UserID string         `json:"user_id"`
	Role   domain.OrgRole `json:"role"`
}

func (s *Router) handleUpsertOrgMember(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.orgStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "organization store is not available")
		return
	}
	act, _ := actorFromContext(ctx)
	org, err := s.resolveOrgParam(ctx, chi.URLParam(r, "org"))
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if !s.canManageOrg(ctx, act.User, org.OrgID) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "organization owner or maintainer privileges required")
		return
	}

	var req upsertOrgMemberRequest
	if err := decodeOptionalJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	userID := strings.TrimSpace(chi.URLParam(r, "user_id"))
	if userID == "" {
		userID = strings.TrimSpace(req.UserID)
	}
	if userID == "" {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "user_id is required")
		return
	}
	role := req.Role
	if role == "" {
		role = domain.OrgRoleMember
	}
	if !role.Valid() {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid organization role (must be owner, maintainer, or member)")
		return
	}
	if role == domain.OrgRoleOwner && !s.isOrgOwner(ctx, act.User, org.OrgID) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "only organization owners or global admins can assign owner role")
		return
	}
	if _, err := s.store.GetUserByID(ctx, userID); err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	member := &domain.OrgMember{
		OrgID:     org.OrgID,
		UserID:    userID,
		Role:      role,
		CreatedAt: domain.FormatUTC(s.nowFn()),
	}
	if err := s.orgStore.UpsertOrgMember(ctx, member); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, member)
}

func (s *Router) handleRemoveOrgMember(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.orgStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "organization store is not available")
		return
	}
	act, _ := actorFromContext(ctx)
	org, err := s.resolveOrgParam(ctx, chi.URLParam(r, "org"))
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	userID := strings.TrimSpace(chi.URLParam(r, "user_id"))
	if act.User == nil || (act.User.ID != userID && !s.canManageOrg(ctx, act.User, org.OrgID)) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "organization owner or maintainer privileges required")
		return
	}
	if err := s.orgStore.RemoveOrgMember(ctx, org.OrgID, userID); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"removed": true,
		"org_id":  org.OrgID,
		"user_id": userID,
	})
}

// --- Organization Teams ---

func (s *Router) handleListOrgTeams(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.orgStore == nil || s.teamStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "team store is not available")
		return
	}
	act, _ := actorFromContext(ctx)
	org, err := s.resolveOrgParam(ctx, chi.URLParam(r, "org"))
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if !s.canViewOrg(ctx, act.User, org.OrgID) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "not a member of this organization")
		return
	}
	teams, err := s.teamStore.ListTeamsByOrg(ctx, org.OrgID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newPageResponse(teams, ""))
}

type createTeamRequest struct {
	Slug         string  `json:"slug"`
	Name         string  `json:"name"`
	Description  string  `json:"description"`
	ParentTeamID *string `json:"parent_team_id"`
}

func (s *Router) handleCreateOrgTeam(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.orgStore == nil || s.teamStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "team store is not available")
		return
	}
	act, _ := actorFromContext(ctx)
	org, err := s.resolveOrgParam(ctx, chi.URLParam(r, "org"))
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if !s.canManageOrg(ctx, act.User, org.OrgID) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "organization owner or maintainer privileges required")
		return
	}

	var req createTeamRequest
	if err := decodeJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	slug := strings.TrimSpace(req.Slug)
	if !validSlugRe.MatchString(slug) || strings.Contains(slug, "..") {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid team slug")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = slug
	}
	parentID := strPtrOpt(req.ParentTeamID)
	if parentID != nil {
		parent, pErr := s.teamStore.GetTeamByID(ctx, *parentID)
		if pErr != nil {
			mapAndWriteError(w, r, pErr)
			return
		}
		if parent.OrgID != org.OrgID {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "parent_team_id must belong to the same organization")
			return
		}
	}

	now := domain.FormatUTC(s.nowFn())
	team := &domain.Team{
		TeamID:       domain.MustNewID(),
		OrgID:        org.OrgID,
		Slug:         slug,
		Name:         name,
		Description:  strings.TrimSpace(req.Description),
		ParentTeamID: parentID,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := s.teamStore.CreateTeam(ctx, team); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, team)
}

func (s *Router) handleGetOrgTeam(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.orgStore == nil || s.teamStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "team store is not available")
		return
	}
	act, _ := actorFromContext(ctx)
	org, err := s.resolveOrgParam(ctx, chi.URLParam(r, "org"))
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if !s.canViewOrg(ctx, act.User, org.OrgID) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "not a member of this organization")
		return
	}
	team, err := s.resolveTeamParam(ctx, org.OrgID, chi.URLParam(r, "team"))
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, team)
}

type patchTeamRequest struct {
	Name         *string `json:"name"`
	Description  *string `json:"description"`
	ParentTeamID *string `json:"parent_team_id"`
}

func (s *Router) handlePatchOrgTeam(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.orgStore == nil || s.teamStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "team store is not available")
		return
	}
	act, _ := actorFromContext(ctx)
	org, err := s.resolveOrgParam(ctx, chi.URLParam(r, "org"))
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	team, err := s.resolveTeamParam(ctx, org.OrgID, chi.URLParam(r, "team"))
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if !s.canManageTeam(ctx, act.User, org.OrgID, team.TeamID) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "organization or team maintainer privileges required")
		return
	}
	var req patchTeamRequest
	if err := decodeJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if req.Name != nil {
		n := strings.TrimSpace(*req.Name)
		if n == "" {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "team name cannot be empty")
			return
		}
		team.Name = n
	}
	if req.Description != nil {
		team.Description = strings.TrimSpace(*req.Description)
	}
	if req.ParentTeamID != nil {
		pid := strPtrOpt(req.ParentTeamID)
		if pid != nil {
			if *pid == team.TeamID {
				writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "team cannot be its own parent")
				return
			}
			parent, pErr := s.teamStore.GetTeamByID(ctx, *pid)
			if pErr != nil {
				mapAndWriteError(w, r, pErr)
				return
			}
			if parent.OrgID != org.OrgID {
				writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "parent_team_id must belong to the same organization")
				return
			}
		}
		team.ParentTeamID = pid
	}
	team.UpdatedAt = domain.FormatUTC(s.nowFn())
	if err := s.teamStore.UpdateTeam(ctx, team); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, team)
}

func (s *Router) handleDeleteOrgTeam(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.orgStore == nil || s.teamStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "team store is not available")
		return
	}
	act, _ := actorFromContext(ctx)
	org, err := s.resolveOrgParam(ctx, chi.URLParam(r, "org"))
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if !s.canManageOrg(ctx, act.User, org.OrgID) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "organization owner or maintainer privileges required")
		return
	}
	team, err := s.resolveTeamParam(ctx, org.OrgID, chi.URLParam(r, "team"))
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if err := s.teamStore.DeleteTeam(ctx, team.TeamID); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"deleted": true,
		"team_id": team.TeamID,
		"slug":    team.Slug,
	})
}

// --- Team Members ---

func (s *Router) handleListTeamMembers(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.orgStore == nil || s.teamStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "team store is not available")
		return
	}
	act, _ := actorFromContext(ctx)
	org, err := s.resolveOrgParam(ctx, chi.URLParam(r, "org"))
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if !s.canViewOrg(ctx, act.User, org.OrgID) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "not a member of this organization")
		return
	}
	team, err := s.resolveTeamParam(ctx, org.OrgID, chi.URLParam(r, "team"))
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	members, err := s.teamStore.ListTeamMembers(ctx, team.TeamID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newPageResponse(members, ""))
}

type upsertTeamMemberRequest struct {
	UserID string          `json:"user_id"`
	Role   domain.TeamRole `json:"role"`
}

func (s *Router) handleUpsertTeamMember(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.orgStore == nil || s.teamStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "team store is not available")
		return
	}
	act, _ := actorFromContext(ctx)
	org, err := s.resolveOrgParam(ctx, chi.URLParam(r, "org"))
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	team, err := s.resolveTeamParam(ctx, org.OrgID, chi.URLParam(r, "team"))
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if !s.canManageTeam(ctx, act.User, org.OrgID, team.TeamID) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "organization or team maintainer privileges required")
		return
	}
	var req upsertTeamMemberRequest
	if err := decodeOptionalJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	userID := strings.TrimSpace(chi.URLParam(r, "user_id"))
	if userID == "" {
		userID = strings.TrimSpace(req.UserID)
	}
	if userID == "" {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "user_id is required")
		return
	}
	role := req.Role
	if role == "" {
		role = domain.TeamRoleMember
	}
	if !role.Valid() {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid team role (must be maintainer or member)")
		return
	}
	if _, err := s.store.GetUserByID(ctx, userID); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	member := &domain.TeamMember{
		TeamID:    team.TeamID,
		UserID:    userID,
		Role:      role,
		CreatedAt: domain.FormatUTC(s.nowFn()),
	}
	if err := s.teamStore.UpsertTeamMember(ctx, member); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, member)
}

func (s *Router) handleRemoveTeamMember(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.orgStore == nil || s.teamStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "team store is not available")
		return
	}
	act, _ := actorFromContext(ctx)
	org, err := s.resolveOrgParam(ctx, chi.URLParam(r, "org"))
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	team, err := s.resolveTeamParam(ctx, org.OrgID, chi.URLParam(r, "team"))
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	userID := strings.TrimSpace(chi.URLParam(r, "user_id"))
	if act.User == nil || (act.User.ID != userID && !s.canManageTeam(ctx, act.User, org.OrgID, team.TeamID)) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "organization or team maintainer privileges required")
		return
	}
	if err := s.teamStore.RemoveTeamMember(ctx, team.TeamID, userID); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"removed": true,
		"team_id": team.TeamID,
		"user_id": userID,
	})
}

// --- Repository Collaborators & Repository Teams ---

func (s *Router) handleListRepoCollaborators(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	if s.repoAccess == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "repository access store is not available")
		return
	}
	collabs, err := s.repoAccess.ListRepoCollaborators(ctx, repo.ID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newPageResponse(collabs, ""))
}

type upsertCollaboratorRequest struct {
	UserID     string                `json:"user_id"`
	Permission domain.RepoPermission `json:"permission"`
}

func (s *Router) handleUpsertRepoCollaborator(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if !s.canAdministerRepo(ctx, act, repo) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "only repository admin or owner can manage collaborators")
		return
	}
	if s.repoAccess == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "repository access store is not available")
		return
	}

	var req upsertCollaboratorRequest
	if err := decodeOptionalJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	userID := strings.TrimSpace(chi.URLParam(r, "user_id"))
	if userID == "" {
		userID = strings.TrimSpace(req.UserID)
	}
	if userID == "" {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "user_id is required")
		return
	}
	perm := req.Permission
	if perm == "" {
		perm = domain.RepoPermissionWrite
	}
	if !perm.Valid() {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid repository permission (read, triage, write, maintain, admin)")
		return
	}
	if _, err := s.store.GetUserByID(ctx, userID); err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	now := domain.FormatUTC(s.nowFn())
	collab := &domain.RepoCollaborator{
		RepoID:     repo.ID,
		UserID:     userID,
		Permission: perm,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := s.repoAccess.UpsertRepoCollaborator(ctx, collab); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	_ = s.store.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:           domain.MustNewID(),
		RepoID:       &repo.ID,
		ActorUserID:  strPtrIfNonEmpty(act.UserID()),
		EventType:    "repo.collaborator_upserted",
		Severity:     domain.AuditSeverityInfo,
		ResourceType: "repository_collaborator",
		ResourceID:   &userID,
		Outcome:      domain.AuditOutcomeSucceeded,
		ClientIP:     strPtrIfNonEmpty(clientIP(r)),
		RequestID:    strPtrIfNonEmpty(auth.RequestIDFromContext(ctx)),
		MetadataJSON: mustMarshalJSONObject(map[string]any{"user_id": userID, "permission": perm}),
		CreatedAt:    now,
	})
	writeJSON(w, http.StatusOK, collab)
}

func (s *Router) handleRemoveRepoCollaborator(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if !s.canAdministerRepo(ctx, act, repo) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "only repository admin or owner can remove collaborators")
		return
	}
	if s.repoAccess == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "repository access store is not available")
		return
	}
	userID := strings.TrimSpace(chi.URLParam(r, "user_id"))
	if err := s.repoAccess.RemoveRepoCollaborator(ctx, repo.ID, userID); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	_ = s.store.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:           domain.MustNewID(),
		RepoID:       &repo.ID,
		ActorUserID:  strPtrIfNonEmpty(act.UserID()),
		EventType:    "repo.collaborator_removed",
		Severity:     domain.AuditSeverityInfo,
		ResourceType: "repository_collaborator",
		ResourceID:   &userID,
		Outcome:      domain.AuditOutcomeSucceeded,
		ClientIP:     strPtrIfNonEmpty(clientIP(r)),
		RequestID:    strPtrIfNonEmpty(auth.RequestIDFromContext(ctx)),
		MetadataJSON: mustMarshalJSONObject(map[string]any{"user_id": userID}),
		CreatedAt:    domain.FormatUTC(s.nowFn()),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"removed": true,
		"repo_id": repo.ID,
		"user_id": userID,
	})
}

func (s *Router) handleListRepoTeams(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	if s.repoAccess == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "repository access store is not available")
		return
	}
	teams, err := s.repoAccess.ListRepoTeams(ctx, repo.ID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newPageResponse(teams, ""))
}

type upsertRepoTeamRequest struct {
	TeamID     string                `json:"team_id"`
	Permission domain.RepoPermission `json:"permission"`
}

func (s *Router) handleUpsertRepoTeam(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if !s.canAdministerRepo(ctx, act, repo) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "only repository admin or owner can manage repository teams")
		return
	}
	if s.repoAccess == nil || s.teamStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "repository team store is not available")
		return
	}

	var req upsertRepoTeamRequest
	if err := decodeOptionalJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	teamID := strings.TrimSpace(chi.URLParam(r, "team_id"))
	if teamID == "" {
		teamID = strings.TrimSpace(req.TeamID)
	}
	if teamID == "" {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "team_id is required")
		return
	}
	perm := req.Permission
	if perm == "" {
		perm = domain.RepoPermissionRead
	}
	if !perm.Valid() {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid repository permission (read, triage, write, maintain, admin)")
		return
	}
	if _, err := s.teamStore.GetTeamByID(ctx, teamID); err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	now := domain.FormatUTC(s.nowFn())
	access := &domain.RepoTeamAccess{
		RepoID:     repo.ID,
		TeamID:     teamID,
		Permission: perm,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := s.repoAccess.UpsertRepoTeamAccess(ctx, access); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, access)
}

func (s *Router) handleRemoveRepoTeam(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if !s.canAdministerRepo(ctx, act, repo) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "only repository admin or owner can remove repository teams")
		return
	}
	if s.repoAccess == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "repository access store is not available")
		return
	}
	teamID := strings.TrimSpace(chi.URLParam(r, "team_id"))
	if err := s.repoAccess.RemoveRepoTeamAccess(ctx, repo.ID, teamID); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"removed": true,
		"repo_id": repo.ID,
		"team_id": teamID,
	})
}
