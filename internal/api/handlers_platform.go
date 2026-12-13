package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/lska367/verset/internal/context/repomap"
	"github.com/lska367/verset/internal/domain"
)

const (
	maxGlobalSearchLimit   = 50
	maxCodeSearchRepoFanIn = 15
)

type repoSummaryResponse struct {
	domain.RepositorySummary
	Policy domain.RepoPolicy `json:"policy"`
}

type repoListResponse struct {
	Items        []repoSummaryResponse `json:"items"`
	Repositories []repoSummaryResponse `json:"repositories"`
	NextCursor   *string               `json:"next_cursor"`
}

func makeRepoSummaryResponse(summary domain.RepositorySummary) repoSummaryResponse {
	pol, err := summary.Repository.Policy()
	if err != nil {
		pol = domain.DefaultRepoPolicy()
	}
	return repoSummaryResponse{
		RepositorySummary: summary,
		Policy:            pol,
	}
}

func makeRepoSummaryResponseFromRepo(repo *domain.Repository, ownerUsername string) repoSummaryResponse {
	pol, err := repo.Policy()
	if err != nil {
		pol = domain.DefaultRepoPolicy()
	}
	return repoSummaryResponse{
		RepositorySummary: domain.RepositorySummary{
			Repository:    *repo,
			OwnerUsername: ownerUsername,
		},
		Policy: pol,
	}
}

func newRepoListResponse(items []repoSummaryResponse, nextCursor string) repoListResponse {
	if items == nil {
		items = []repoSummaryResponse{}
	}
	var next *string
	if strings.TrimSpace(nextCursor) != "" {
		c := strings.TrimSpace(nextCursor)
		next = &c
	}
	return repoListResponse{
		Items:        items,
		Repositories: items,
		NextCursor:   next,
	}
}

func redactUserSummaries(users []domain.UserSummary, caller *domain.User) []domain.UserSummary {
	if users == nil {
		return []domain.UserSummary{}
	}
	isAdmin := caller != nil && caller.Role == domain.UserRoleAdmin
	callerID := ""
	if caller != nil {
		callerID = caller.ID
	}
	out := make([]domain.UserSummary, len(users))
	for i, u := range users {
		if !isAdmin && u.ID != callerID {
			u.Email = ""
		}
		out[i] = u
	}
	return out
}

// --- Global Platform Search (GET /api/v1/search) ---

// GlobalCodeSearchHit represents a single lexical code match returned by GET /api/v1/search.
type GlobalCodeSearchHit struct {
	RepoID     string `json:"repo_id"`
	RepoSlug   string `json:"repo_slug"`
	Path       string `json:"path"`
	LineNumber int    `json:"line_number"`
	Line       string `json:"line"`
	Ref        string `json:"ref"`
}

// GlobalSearchCounts reports result counts per entity category in GET /api/v1/search.
type GlobalSearchCounts struct {
	Repos   int `json:"repos"`
	Code    int `json:"code"`
	Stacks  int `json:"stacks"`
	Intents int `json:"intents"`
	Orgs    int `json:"orgs"`
	Users   int `json:"users"`
}

// GlobalSearchResponse is the unified response envelope for GET /api/v1/search.
type GlobalSearchResponse struct {
	Query         string                       `json:"query"`
	Counts        GlobalSearchCounts           `json:"counts"`
	Repositories  []repoSummaryResponse        `json:"repositories"`
	Code          []GlobalCodeSearchHit        `json:"code"`
	Stacks        []domain.StackSearchHit      `json:"stacks"`
	Intents       []domain.IntentSearchHit     `json:"intents"`
	Organizations []domain.OrganizationSummary `json:"organizations"`
	Users         []domain.UserSummary         `json:"users"`
}

func (s *Router) handleGlobalSearch(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.platformStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "platform search store is not available")
		return
	}
	act, _ := actorFromContext(ctx)

	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) > 256 {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "search query exceeds 256 byte limit")
		return
	}

	searchType := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("type")))
	if searchType == "" {
		searchType = "all"
	}
	switch searchType {
	case "all", "repos", "code", "stacks", "intents", "orgs", "users":
	case "repositories":
		searchType = "repos"
	case "organizations":
		searchType = "orgs"
	default:
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid search type (must be all, repos, code, stacks, intents, orgs, or users)")
		return
	}

	var visFilter domain.RepoVisibility
	if rawVis := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("visibility"))); rawVis != "" {
		v := domain.RepoVisibility(rawVis)
		if !v.Valid() {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid visibility filter (must be public, internal, or private)")
			return
		}
		visFilter = v
	}
	orgFilter := strings.TrimSpace(r.URL.Query().Get("org"))

	limit := defaultPageLimit
	if rawLim := strings.TrimSpace(r.URL.Query().Get("limit")); rawLim != "" {
		n, err := strconv.Atoi(rawLim)
		if err != nil || n < 1 {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid limit parameter")
			return
		}
		if n > maxGlobalSearchLimit {
			n = maxGlobalSearchLimit
		}
		limit = n
	}

	resp := GlobalSearchResponse{
		Query:         q,
		Repositories:  []repoSummaryResponse{},
		Code:          []GlobalCodeSearchHit{},
		Stacks:        []domain.StackSearchHit{},
		Intents:       []domain.IntentSearchHit{},
		Organizations: []domain.OrganizationSummary{},
		Users:         []domain.UserSummary{},
	}
	if q == "" {
		writeJSON(w, http.StatusOK, resp)
		return
	}

	// Zero-Trust Boundary 1: single-repo agent capability tokens (vsc_) may ONLY search
	// within their bound repository and never enumerate orgs, users, or other repositories.
	if act.IsAgent && act.Claims != nil {
		if err := s.populateAgentGlobalSearch(ctx, act, q, searchType, visFilter, orgFilter, limit, &resp); err != nil {
			mapAndWriteError(w, r, err)
			return
		}
		resp.Counts = GlobalSearchCounts{
			Repos:   len(resp.Repositories),
			Code:    len(resp.Code),
			Stacks:  len(resp.Stacks),
			Intents: len(resp.Intents),
			Orgs:    len(resp.Organizations),
			Users:   len(resp.Users),
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}

	var userID string
	var isAdmin bool
	if act.User != nil {
		userID = act.User.ID
		isAdmin = act.User.Role == domain.UserRoleAdmin
	}

	// Precompute allowed repo IDs when org or visibility filters narrow stacks/intents.
	var allowedRepoIDs map[string]struct{}
	if (visFilter != "" || orgFilter != "") && (searchType == "all" || searchType == "stacks" || searchType == "intents") {
		scopedRepos, err := s.platformStore.ListRepositoriesWithSummary(ctx, domain.RepoListFilter{
			UserID:     userID,
			IsAdmin:    isAdmin,
			Visibility: visFilter,
			OrgSlug:    orgFilter,
			Sort:       "updated",
			Limit:      200,
		})
		if err != nil {
			mapAndWriteError(w, r, err)
			return
		}
		allowedRepoIDs = make(map[string]struct{}, len(scopedRepos))
		for _, rp := range scopedRepos {
			allowedRepoIDs[rp.ID] = struct{}{}
		}
	}

	if searchType == "all" || searchType == "repos" {
		repos, err := s.platformStore.ListRepositoriesWithSummary(ctx, domain.RepoListFilter{
			UserID:     userID,
			IsAdmin:    isAdmin,
			Query:      q,
			Visibility: visFilter,
			OrgSlug:    orgFilter,
			Sort:       "updated",
			Limit:      limit,
		})
		if err != nil {
			mapAndWriteError(w, r, err)
			return
		}
		for _, rp := range repos {
			resp.Repositories = append(resp.Repositories, makeRepoSummaryResponse(rp))
		}
	}

	if (searchType == "all" || searchType == "code") && s.repoMap != nil {
		candidateRepos, err := s.platformStore.ListRepositoriesWithSummary(ctx, domain.RepoListFilter{
			UserID:     userID,
			IsAdmin:    isAdmin,
			Visibility: visFilter,
			OrgSlug:    orgFilter,
			Sort:       "updated",
			Limit:      maxCodeSearchRepoFanIn,
		})
		if err != nil {
			mapAndWriteError(w, r, err)
			return
		}
		resp.Code = s.fanOutCodeSearch(ctx, candidateRepos, q, limit)
	}

	if searchType == "all" || searchType == "stacks" {
		fetchLimit := limit
		if allowedRepoIDs != nil {
			fetchLimit = maxGlobalSearchLimit
		}
		stacks, err := s.platformStore.SearchStacksAccessible(ctx, userID, isAdmin, q, fetchLimit)
		if err != nil {
			mapAndWriteError(w, r, err)
			return
		}
		for _, st := range stacks {
			if allowedRepoIDs != nil {
				if _, ok := allowedRepoIDs[st.RepoID]; !ok {
					continue
				}
			}
			resp.Stacks = append(resp.Stacks, st)
			if len(resp.Stacks) >= limit {
				break
			}
		}
	}

	if searchType == "all" || searchType == "intents" {
		fetchLimit := limit
		if allowedRepoIDs != nil {
			fetchLimit = maxGlobalSearchLimit
		}
		intents, err := s.platformStore.SearchIntentsAccessible(ctx, userID, isAdmin, q, fetchLimit)
		if err != nil {
			mapAndWriteError(w, r, err)
			return
		}
		for _, in := range intents {
			if allowedRepoIDs != nil {
				if _, ok := allowedRepoIDs[in.RepoID]; !ok {
					continue
				}
			}
			resp.Intents = append(resp.Intents, in)
			if len(resp.Intents) >= limit {
				break
			}
		}
	}

	if (searchType == "all" || searchType == "orgs") && act.User != nil {
		orgs, err := s.platformStore.SearchOrganizations(ctx, userID, isAdmin, q, limit)
		if err != nil {
			mapAndWriteError(w, r, err)
			return
		}
		if orgs != nil {
			resp.Organizations = orgs
		}
	}

	if (searchType == "all" || searchType == "users") && act.User != nil {
		users, err := s.platformStore.SearchUsers(ctx, q, "", "", limit)
		if err != nil {
			mapAndWriteError(w, r, err)
			return
		}
		resp.Users = redactUserSummaries(users, act.User)
	}

	resp.Counts = GlobalSearchCounts{
		Repos:   len(resp.Repositories),
		Code:    len(resp.Code),
		Stacks:  len(resp.Stacks),
		Intents: len(resp.Intents),
		Orgs:    len(resp.Organizations),
		Users:   len(resp.Users),
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Router) populateAgentGlobalSearch(
	ctx context.Context,
	act Actor,
	q string,
	searchType string,
	visFilter domain.RepoVisibility,
	orgFilter string,
	limit int,
	resp *GlobalSearchResponse,
) error {
	if act.Claims == nil || strings.TrimSpace(act.Claims.RepoID) == "" {
		return nil
	}
	repo, err := s.store.GetRepositoryByID(ctx, act.Claims.RepoID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		return err
	}
	if visFilter != "" && repo.Visibility != visFilter {
		return nil
	}
	var orgSlug string
	if repo.OrgID != nil && s.orgStore != nil {
		if org, oErr := s.orgStore.GetOrganizationByID(ctx, *repo.OrgID); oErr == nil && org != nil {
			orgSlug = org.Slug
		}
	}
	if orgFilter != "" && !strings.EqualFold(orgSlug, orgFilter) {
		return nil
	}
	ownerUsername := repo.OwnerSlug
	if owner, uErr := s.store.GetUserByID(ctx, repo.OwnerID); uErr == nil && owner != nil {
		ownerUsername = owner.Username
	}
	summary := domain.RepositorySummary{
		Repository:    *repo,
		OwnerUsername: ownerUsername,
		OrgSlug:       orgSlug,
	}

	qLower := strings.ToLower(q)
	if searchType == "all" || searchType == "repos" {
		if strings.Contains(strings.ToLower(repo.Slug()), qLower) ||
			strings.Contains(strings.ToLower(repo.Description), qLower) ||
			strings.Contains(strings.ToLower(ownerUsername), qLower) {
			resp.Repositories = append(resp.Repositories, makeRepoSummaryResponse(summary))
		}
	}
	if (searchType == "all" || searchType == "code") && s.repoMap != nil {
		resp.Code = s.fanOutCodeSearch(ctx, []domain.RepositorySummary{summary}, q, limit)
	}
	if searchType == "all" || searchType == "stacks" {
		// Use isAdmin=true ONLY to query the DB, then strictly filter to bound repo.ID.
		stacks, err := s.platformStore.SearchStacksAccessible(ctx, "", true, q, maxGlobalSearchLimit)
		if err != nil {
			return err
		}
		for _, st := range stacks {
			if st.RepoID == repo.ID {
				resp.Stacks = append(resp.Stacks, st)
				if len(resp.Stacks) >= limit {
					break
				}
			}
		}
	}
	if searchType == "all" || searchType == "intents" {
		intents, err := s.platformStore.SearchIntentsAccessible(ctx, "", true, q, maxGlobalSearchLimit)
		if err != nil {
			return err
		}
		for _, in := range intents {
			if in.RepoID == repo.ID {
				resp.Intents = append(resp.Intents, in)
				if len(resp.Intents) >= limit {
					break
				}
			}
		}
	}
	return nil
}

func (s *Router) fanOutCodeSearch(ctx context.Context, repos []domain.RepositorySummary, query string, limit int) []GlobalCodeSearchHit {
	hits := make([]GlobalCodeSearchHit, 0)
	if s.repoMap == nil || len(repos) == 0 || limit <= 0 {
		return hits
	}
	for i := range repos {
		if len(hits) >= limit {
			break
		}
		rp := repos[i]
		ref := strings.TrimSpace(rp.DefaultBranch)
		if ref == "" {
			ref = "main"
		}
		pol, _ := rp.Policy()
		remaining := limit - len(hits)
		res, err := s.repoMap.SearchLexical(ctx, repomap.LexicalSearchRequest{
			RepoID:            rp.ID,
			Query:             query,
			Ref:               ref,
			ReadDenyPathGlobs: pol.ReadDenyPathGlobs,
			MaxResults:        remaining,
		})
		if err != nil || res == nil {
			// Skip uninitialized or empty repositories gracefully without failing global search.
			continue
		}
		slug := rp.Slug()
		for _, m := range res.Matches {
			hits = append(hits, GlobalCodeSearchHit{
				RepoID:     rp.ID,
				RepoSlug:   slug,
				Path:       m.Path,
				LineNumber: m.Line,
				Line:       m.Snippet,
				Ref:        ref,
			})
			if len(hits) >= limit {
				break
			}
		}
	}
	return hits
}

// --- Coding Agent Mission Control (GET /api/v1/mission-control) ---

// MissionControlResponse is the RBAC-scoped Coding Agent Mission Control dashboard payload.
type MissionControlResponse struct {
	Summary                *domain.MissionControlSummary `json:"summary"`
	PendingPlanIntents     []domain.MissionIntentItem    `json:"pending_plan_intents"`
	PendingReviewStacks    []domain.MissionStackItem     `json:"pending_review_stacks"`
	ActiveCapabilityTokens []domain.MissionTokenItem     `json:"active_capability_tokens"`
	RecentAgentRuns        []domain.MissionAgentRunItem  `json:"recent_agent_runs"`
	RegisteredAgents       []domain.AgentIdentity        `json:"registered_agents"`
	RecentAuditEvents      []domain.AuditEvent           `json:"recent_audit_events"`
}

func (s *Router) handleMissionControl(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.platformStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "mission control store is not available")
		return
	}
	act, _ := actorFromContext(ctx)
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human user required")
		return
	}

	limit := 25
	if rawLim := strings.TrimSpace(r.URL.Query().Get("limit")); rawLim != "" {
		n, err := strconv.Atoi(rawLim)
		if err != nil || n < 1 {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid limit parameter")
			return
		}
		if n > maxPageLimit {
			n = maxPageLimit
		}
		limit = n
	}

	userID := act.User.ID
	isAdmin := act.User.Role == domain.UserRoleAdmin

	summary, err := s.platformStore.GetMissionControlMetrics(ctx, userID, isAdmin)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	pendingIntents, err := s.platformStore.ListPendingPlanIntentsAccessible(ctx, userID, isAdmin, limit)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	pendingStacks, err := s.platformStore.ListPendingReviewStacksAccessible(ctx, userID, isAdmin, limit)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	activeTokens, err := s.platformStore.ListActiveCapabilityTokensAccessible(ctx, userID, isAdmin, limit)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	recentRuns, err := s.platformStore.ListRecentAgentRunsAccessible(ctx, userID, isAdmin, limit)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	agents, err := s.store.ListAgentIdentities(ctx, nil, false)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	recentAudits, err := s.platformStore.ListRecentAuditEventsAccessible(ctx, userID, isAdmin, limit)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	if pendingIntents == nil {
		pendingIntents = []domain.MissionIntentItem{}
	}
	if pendingStacks == nil {
		pendingStacks = []domain.MissionStackItem{}
	}
	if activeTokens == nil {
		activeTokens = []domain.MissionTokenItem{}
	}
	if recentRuns == nil {
		recentRuns = []domain.MissionAgentRunItem{}
	}
	if agents == nil {
		agents = []domain.AgentIdentity{}
	}
	if recentAudits == nil {
		recentAudits = []domain.AuditEvent{}
	}

	writeJSON(w, http.StatusOK, MissionControlResponse{
		Summary:                summary,
		PendingPlanIntents:     pendingIntents,
		PendingReviewStacks:    pendingStacks,
		ActiveCapabilityTokens: activeTokens,
		RecentAgentRuns:        recentRuns,
		RegisteredAgents:       agents,
		RecentAuditEvents:      recentAudits,
	})
}

// --- User Profile Directory (GET /api/v1/users/{user_id}/profile) ---

// UserProfileResponse is the safe, RBAC-filtered profile payload for a human user.
type UserProfileResponse struct {
	User          domain.UserSummary                  `json:"user"`
	SSHKeyCount   int                                 `json:"ssh_key_count"`
	Organizations []domain.OrganizationMembershipView `json:"organizations"`
	Teams         []domain.TeamMembershipView         `json:"teams"`
	Repositories  []repoSummaryResponse               `json:"repositories"`
}

func (s *Router) handleGetUserProfile(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.platformStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "platform profile store is not available")
		return
	}
	act, _ := actorFromContext(ctx)
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human user required")
		return
	}

	idOrUsername := strings.TrimSpace(chi.URLParam(r, "user_id"))
	target, err := s.platformStore.GetUserByUsernameOrID(ctx, idOrUsername)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	isAdmin := act.User.Role == domain.UserRoleAdmin
	orgs, err := s.platformStore.ListOrganizationMembershipsForUser(ctx, target.ID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	teams, err := s.platformStore.ListTeamMembershipsForUser(ctx, target.ID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	// Strictly filter repositories by the CALLER's RBAC so private repos are NEVER leaked.
	accessibleOwned, err := s.platformStore.ListRepositoriesWithSummary(ctx, domain.RepoListFilter{
		UserID:  act.User.ID,
		IsAdmin: isAdmin,
		OwnerID: target.ID,
		Sort:    "updated",
		Limit:   maxPageLimit,
	})
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	sshKeyCount := len(parseUserSSHKeys(target.SSHPublicKeysJSON))
	status := "disabled"
	if target.IsActive {
		status = "active"
	}
	email := ""
	if isAdmin || act.User.ID == target.ID {
		email = target.Email
	}

	repoItems := make([]repoSummaryResponse, 0, len(accessibleOwned))
	for _, rp := range accessibleOwned {
		repoItems = append(repoItems, makeRepoSummaryResponse(rp))
	}
	if orgs == nil {
		orgs = []domain.OrganizationMembershipView{}
	}
	if teams == nil {
		teams = []domain.TeamMembershipView{}
	}

	writeJSON(w, http.StatusOK, UserProfileResponse{
		User: domain.UserSummary{
			ID:              target.ID,
			Username:        target.Username,
			Email:           email,
			DisplayName:     target.DisplayName,
			Role:            target.Role,
			IsActive:        target.IsActive,
			Status:          status,
			SSHKeyCount:     sshKeyCount,
			OwnedReposCount: len(repoItems),
			OrgCount:        len(orgs),
			CreatedAt:       target.CreatedAt,
			UpdatedAt:       target.UpdatedAt,
		},
		SSHKeyCount:   sshKeyCount,
		Organizations: orgs,
		Teams:         teams,
		Repositories:  repoItems,
	})
}

// --- Organization Repositories (GET /api/v1/orgs/{org}/repositories) ---

func (s *Router) handleListOrgRepositories(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.orgStore == nil || s.platformStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "organization repository store is not available")
		return
	}
	act, _ := actorFromContext(ctx)
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human user required")
		return
	}

	org, err := s.resolveOrgParam(ctx, chi.URLParam(r, "org"))
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if !s.canViewOrg(ctx, act.User, org.OrgID) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "not a member of this organization")
		return
	}

	q := r.URL.Query()
	queryText := strings.TrimSpace(q.Get("q"))
	sortKey := strings.TrimSpace(q.Get("sort"))

	var visFilter domain.RepoVisibility
	if rawVis := strings.ToLower(strings.TrimSpace(q.Get("visibility"))); rawVis != "" {
		v := domain.RepoVisibility(rawVis)
		if !v.Valid() {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid visibility filter")
			return
		}
		visFilter = v
	}

	var archivedFilter *bool
	if rawArch := strings.ToLower(strings.TrimSpace(q.Get("archived"))); rawArch != "" {
		switch rawArch {
		case "true", "1":
			b := true
			archivedFilter = &b
		case "false", "0":
			b := false
			archivedFilter = &b
		default:
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid archived filter (must be true or false)")
			return
		}
	}

	var summaries []domain.RepositorySummary
	if queryText == "" && visFilter == "" && archivedFilter == nil && sortKey == "" {
		summaries, err = s.platformStore.ListRepositoriesByOrg(ctx, org.OrgID, act.User.ID, act.User.Role == domain.UserRoleAdmin)
	} else {
		summaries, err = s.platformStore.ListRepositoriesWithSummary(ctx, domain.RepoListFilter{
			UserID:     act.User.ID,
			IsAdmin:    act.User.Role == domain.UserRoleAdmin,
			OrgID:      org.OrgID,
			Query:      queryText,
			Visibility: visFilter,
			Archived:   archivedFilter,
			Sort:       sortKey,
			Limit:      maxPageLimit,
		})
	}
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	items := make([]repoSummaryResponse, 0, len(summaries))
	for _, rp := range summaries {
		items = append(items, makeRepoSummaryResponse(rp))
	}
	writeJSON(w, http.StatusOK, newRepoListResponse(items, ""))
}
