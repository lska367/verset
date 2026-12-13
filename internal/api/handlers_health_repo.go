package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/vcs/jjengine"
	"github.com/lska367/verset/internal/vcs/mirror"
)

var validSlugRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

type repoResponse struct {
	*domain.Repository
	Policy domain.RepoPolicy `json:"policy"`
}

func makeRepoResponse(repo *domain.Repository) repoResponse {
	pol, err := repo.Policy()
	if err != nil {
		pol = domain.DefaultRepoPolicy()
	}
	return repoResponse{
		Repository: repo,
		Policy:     pol,
	}
}

func (s *Router) handleHealthz(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	status := "ok"
	httpStatus := http.StatusOK
	sqliteWAL := "wal"
	if err := s.store.Ping(ctx); err != nil {
		status = "degraded"
		sqliteWAL = "error"
		httpStatus = http.StatusServiceUnavailable
	}

	var schemaVersion int64
	if sv, ok := s.store.(interface {
		SchemaVersion(context.Context) (int64, error)
	}); ok {
		if ver, err := sv.SchemaVersion(ctx); err == nil {
			schemaVersion = ver
		}
	}

	var gitVersion, jjVersion string
	if engSvc, ok := s.engine.(*jjengine.Service); ok {
		gitVersion = engSvc.GitVersion()
		jjVersion = engSvc.JJVersion()
	} else if s.cfg != nil {
		if bins, err := jjengine.ResolveBinaries(ctx, s.cfg); err == nil {
			gitVersion = bins.GitVersion
			jjVersion = bins.JJVersion
		}
	}

	writeJSON(w, httpStatus, map[string]any{
		"status":         status,
		"service":        "verset",
		"schema_version": schemaVersion,
		"sqlite_wal":     sqliteWAL,
		"git_version":    gitVersion,
		"jj_version":     jjVersion,
		"timestamp":      domain.FormatUTC(s.nowFn()),
	})
}

type createRepoRequest struct {
	OwnerSlug                 string                `json:"owner_slug"`
	OrgSlug                   string                `json:"org_slug"`
	OrgID                     *string               `json:"org_id"`
	Name                      string                `json:"name"`
	Description               string                `json:"description"`
	Visibility                domain.RepoVisibility `json:"visibility"`
	DefaultBranch             string                `json:"default_branch"`
	Policy                    map[string]any        `json:"policy"`
	MirrorEnabled             bool                  `json:"mirror_enabled"`
	MirrorUpstreamURL         *string               `json:"mirror_upstream_url"`
	MirrorProvider            string                `json:"mirror_provider"`
	MirrorUpstreamTrunkBranch string                `json:"mirror_upstream_trunk_branch"`
	MirrorAuthKind            domain.MirrorAuthKind `json:"mirror_auth_kind"`
	MirrorAuthRef             *string               `json:"mirror_auth_ref"`
	MirrorAuthCredentialRef   *string               `json:"mirror_auth_credential_ref"`
	MirrorWebhookSecretRef    string                `json:"mirror_webhook_secret_ref"`
	MirrorIntervalSec         int                   `json:"mirror_interval_sec"`
	MirrorSyncIntervalSec     int                   `json:"mirror_sync_interval_sec"`
	MirrorBidirectional       bool                  `json:"mirror_bidirectional"`
	MirrorRemoteAPIBase       string                `json:"mirror_remote_api_base"`
}

func (s *Router) handleCreateRepository(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	act, _ := actorFromContext(ctx)
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human user required")
		return
	}

	var req createRepoRequest
	if err := decodeJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	name := strings.TrimSpace(req.Name)
	name = strings.TrimSuffix(name, ".git")
	if !validSlugRe.MatchString(name) || strings.Contains(name, "..") {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid repository name")
		return
	}

	owner := act.User
	ownerSlug := strings.TrimSpace(req.OwnerSlug)
	orgSlug := strings.TrimSpace(req.OrgSlug)
	orgIDPtr := strPtrOpt(req.OrgID)
	finalOwnerSlug := owner.Username

	if orgIDPtr != nil {
		if s.orgStore == nil {
			writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "organization store is not available")
			return
		}
		org, err := s.orgStore.GetOrganizationByID(ctx, *orgIDPtr)
		if err != nil {
			mapAndWriteError(w, r, err)
			return
		}
		if orgSlug != "" && !strings.EqualFold(org.Slug, orgSlug) {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "org_id and org_slug refer to different organizations")
			return
		}
		if !s.canManageOrg(ctx, act.User, org.OrgID) {
			writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "organization owner or maintainer privileges required to create repositories in this organization")
			return
		}
		finalOwnerSlug = org.Slug
	} else if orgSlug != "" {
		if s.orgStore == nil {
			writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "organization store is not available")
			return
		}
		org, err := s.orgStore.GetOrganizationBySlug(ctx, orgSlug)
		if err != nil {
			mapAndWriteError(w, r, err)
			return
		}
		if !s.canManageOrg(ctx, act.User, org.OrgID) {
			writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "organization owner or maintainer privileges required to create repositories in this organization")
			return
		}
		orgIDPtr = &org.OrgID
		finalOwnerSlug = org.Slug
	} else if ownerSlug != "" && ownerSlug != act.User.Username {
		// Allow creating under an organization slug if actor manages that org.
		if s.orgStore != nil {
			if org, orgErr := s.orgStore.GetOrganizationBySlug(ctx, ownerSlug); orgErr == nil && org != nil {
				if !s.canManageOrg(ctx, act.User, org.OrgID) {
					writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "organization owner or maintainer privileges required to create repositories in this organization")
					return
				}
				orgIDPtr = &org.OrgID
				finalOwnerSlug = org.Slug
			}
		}
		if orgIDPtr == nil {
			if act.User.Role != domain.UserRoleAdmin {
				writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "only admins can create repositories under another owner_slug")
				return
			}
			targetOwner, err := s.store.GetUserByUsername(ctx, ownerSlug)
			if err != nil {
				mapAndWriteError(w, r, err)
				return
			}
			owner = targetOwner
			finalOwnerSlug = targetOwner.Username
		}
	}

	vis := req.Visibility
	if vis == "" {
		vis = domain.VisibilityPrivate
	}
	if !vis.Valid() {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid visibility")
		return
	}

	branch := strings.TrimSpace(req.DefaultBranch)
	if branch == "" {
		branch = "main"
	}

	authKind := req.MirrorAuthKind
	if authKind == "" {
		authKind = domain.MirrorAuthNone
	}
	if !authKind.Valid() {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid mirror_auth_kind")
		return
	}
	authRef := strPtrOpt(req.MirrorAuthRef)
	if authRef == nil {
		authRef = strPtrOpt(req.MirrorAuthCredentialRef)
	}
	if req.MirrorEnabled && (req.MirrorUpstreamURL == nil || strings.TrimSpace(*req.MirrorUpstreamURL) == "") {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "mirror_upstream_url is required when mirror_enabled is true")
		return
	}

	pol := domain.DefaultRepoPolicy()
	if len(req.Policy) > 0 {
		merged, err := mergeRepoPolicyMap(pol, req.Policy)
		if err != nil {
			mapAndWriteError(w, r, err)
			return
		}
		pol = merged
	}
	policyBytes, _ := json.Marshal(pol)

	if existing, err := s.store.GetRepositoryBySlug(ctx, finalOwnerSlug, name); err == nil && existing != nil {
		writeProblem(w, r, http.StatusConflict, "CONFLICT", fmt.Sprintf("repository %s/%s already exists", finalOwnerSlug, name))
		return
	} else if err != nil && !errors.Is(err, domain.ErrNotFound) {
		mapAndWriteError(w, r, err)
		return
	}

	repoID := domain.MustNewID()
	if err := s.engine.InitRepo(ctx, repoID, branch); err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	now := domain.FormatUTC(s.nowFn())
	interval := req.MirrorSyncIntervalSec
	if interval <= 0 {
		interval = req.MirrorIntervalSec
	}
	if interval <= 0 {
		interval = 300
	}
	repo := &domain.Repository{
		ID:                        repoID,
		OwnerID:                   owner.ID,
		OwnerSlug:                 finalOwnerSlug,
		OrgID:                     orgIDPtr,
		Name:                      name,
		Description:               strings.TrimSpace(req.Description),
		Visibility:                vis,
		DefaultBranch:             branch,
		StorageRelPath:            "repos/" + repoID,
		AgentsMDCached:            "",
		PolicyJSON:                string(policyBytes),
		MirrorEnabled:             req.MirrorEnabled,
		MirrorUpstreamURL:         strPtrOpt(req.MirrorUpstreamURL),
		MirrorProvider:            strings.ToLower(strings.TrimSpace(req.MirrorProvider)),
		MirrorUpstreamTrunkBranch: strings.TrimSpace(req.MirrorUpstreamTrunkBranch),
		MirrorAuthKind:            authKind,
		MirrorAuthRef:             authRef,
		MirrorWebhookSecretRef:    strings.TrimSpace(req.MirrorWebhookSecretRef),
		MirrorIntervalSec:         interval,
		MirrorBidirectional:       req.MirrorBidirectional,
		MirrorRemoteAPIBase:       strings.TrimSpace(req.MirrorRemoteAPIBase),
		MirrorLastStatus:          domain.MirrorSyncNever,
		CreatedAt:                 now,
		UpdatedAt:                 now,
	}

	if err := s.store.CreateRepository(ctx, repo); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	created, err := s.store.GetRepositoryByID(ctx, repoID)
	if err == nil && created != nil {
		repo = created
	}

	_ = s.store.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:           domain.MustNewID(),
		RepoID:       &repo.ID,
		ActorUserID:  &act.User.ID,
		EventType:    "repo.created",
		Severity:     domain.AuditSeverityInfo,
		ResourceType: "repository",
		ResourceID:   &repo.ID,
		Outcome:      domain.AuditOutcomeSucceeded,
		ClientIP:     strPtrIfNonEmpty(clientIP(r)),
		RequestID:    strPtrIfNonEmpty(auth.RequestIDFromContext(ctx)),
		MetadataJSON: mustMarshalJSONObject(map[string]any{"slug": repo.Slug(), "visibility": repo.Visibility}),
		CreatedAt:    now,
	})

	writeJSON(w, http.StatusCreated, makeRepoResponse(repo))
}

func (s *Router) handleListRepositories(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	act, _ := actorFromContext(ctx)

	// Zero-Trust Boundary 1: agent vsc_ tokens are strictly single-repo bound and
	// must never enumerate other private/internal repositories.
	if act.IsAgent && act.Claims != nil {
		if act.Claims.RepoID == "" {
			writeJSON(w, http.StatusOK, newRepoListResponse([]repoSummaryResponse{}, ""))
			return
		}
		repo, err := s.store.GetRepositoryByID(ctx, act.Claims.RepoID)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				writeJSON(w, http.StatusOK, newRepoListResponse([]repoSummaryResponse{}, ""))
				return
			}
			mapAndWriteError(w, r, err)
			return
		}
		ownerUsername := repo.OwnerSlug
		if u, uErr := s.store.GetUserByID(ctx, repo.OwnerID); uErr == nil && u != nil {
			ownerUsername = u.Username
		}
		item := makeRepoSummaryResponseFromRepo(repo, ownerUsername)
		writeJSON(w, http.StatusOK, newRepoListResponse([]repoSummaryResponse{item}, ""))
		return
	}

	cursor, limit, err := parsePagination(r)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	q := r.URL.Query()
	queryText := strings.TrimSpace(q.Get("q"))
	orgSlug := strings.TrimSpace(q.Get("org"))
	ownerUsername := strings.TrimSpace(q.Get("owner"))
	sortKey := strings.ToLower(strings.TrimSpace(q.Get("sort")))
	if sortKey != "" && sortKey != "updated" && sortKey != "name" && sortKey != "stacks" {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid sort parameter (must be updated, name, or stacks)")
		return
	}

	var visFilter domain.RepoVisibility
	if rawVis := strings.ToLower(strings.TrimSpace(q.Get("visibility"))); rawVis != "" {
		v := domain.RepoVisibility(rawVis)
		if !v.Valid() {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid visibility filter (must be public, internal, or private)")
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

	offset := 0
	if rawOff := strings.TrimSpace(q.Get("offset")); rawOff != "" {
		n, pErr := strconv.Atoi(rawOff)
		if pErr != nil || n < 0 {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid offset parameter")
			return
		}
		offset = n
	}

	if s.platformStore != nil {
		var userID string
		var isAdmin bool
		if act.User != nil {
			userID = act.User.ID
			isAdmin = act.User.Role == domain.UserRoleAdmin
		}

		fetchLimit := limit + 1
		fetchOffset := offset
		if cursor != "" && offset == 0 {
			fetchLimit = 200
		}

		summaries, err := s.platformStore.ListRepositoriesWithSummary(ctx, domain.RepoListFilter{
			UserID:        userID,
			IsAdmin:       isAdmin,
			Query:         queryText,
			Visibility:    visFilter,
			OrgSlug:       orgSlug,
			OwnerUsername: ownerUsername,
			Archived:      archivedFilter,
			Sort:          sortKey,
			Limit:         fetchLimit,
			Offset:        fetchOffset,
		})
		if err != nil {
			mapAndWriteError(w, r, err)
			return
		}

		nextCursor := ""
		if cursor != "" && offset == 0 {
			startIdx := len(summaries)
			for i, rp := range summaries {
				if rp.ID < cursor {
					startIdx = i
					break
				}
			}
			endIdx := startIdx + limit
			if endIdx < len(summaries) {
				nextCursor = summaries[endIdx-1].ID
			} else {
				endIdx = len(summaries)
			}
			summaries = summaries[startIdx:endIdx]
		} else if len(summaries) > limit {
			summaries = summaries[:limit]
			nextCursor = summaries[limit-1].ID
		}

		items := make([]repoSummaryResponse, 0, len(summaries))
		for _, rp := range summaries {
			items = append(items, makeRepoSummaryResponse(rp))
		}
		writeJSON(w, http.StatusOK, newRepoListResponse(items, nextCursor))
		return
	}

	if s.repoAdmin != nil && act.User != nil {
		accessible, err := s.repoAdmin.ListRepositoriesAccessibleByUser(ctx, act.User.ID, act.User.Role == domain.UserRoleAdmin)
		if err != nil {
			mapAndWriteError(w, r, err)
			return
		}
		startIdx := 0
		if cursor != "" {
			startIdx = len(accessible)
			for i, rp := range accessible {
				if rp.ID < cursor {
					startIdx = i
					break
				}
			}
		}
		endIdx := startIdx + limit
		nextCursor := ""
		if endIdx < len(accessible) {
			nextCursor = accessible[endIdx-1].ID
		} else {
			endIdx = len(accessible)
		}
		items := make([]repoSummaryResponse, 0, endIdx-startIdx)
		for i := startIdx; i < endIdx; i++ {
			rp := accessible[i]
			items = append(items, makeRepoSummaryResponseFromRepo(&rp, rp.OwnerSlug))
		}
		writeJSON(w, http.StatusOK, newRepoListResponse(items, nextCursor))
		return
	}

	repos, nextCursor, err := s.store.ListRepositories(ctx, cursor, limit)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	items := make([]repoSummaryResponse, 0, len(repos))
	for i := range repos {
		rp := repos[i]
		if act.User != nil && act.User.Role != domain.UserRoleAdmin &&
			rp.Visibility == domain.VisibilityPrivate && rp.OwnerID != act.User.ID {
			continue
		}
		items = append(items, makeRepoSummaryResponseFromRepo(&rp, rp.OwnerSlug))
	}
	writeJSON(w, http.StatusOK, newRepoListResponse(items, nextCursor))
}

func (s *Router) handleGetRepository(w http.ResponseWriter, r *http.Request) {
	repo, ok := repoFromContext(r.Context())
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	writeJSON(w, http.StatusOK, makeRepoResponse(repo))
}

func (s *Router) handlePatchRepository(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(r.Context())
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if !s.canAdministerRepo(ctx, act, repo) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "only repository owner or admin can update repository settings")
		return
	}

	var raw map[string]any
	if err := decodeJSON(w, r, &raw, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	updated := *repo
	if desc, ok := raw["description"].(string); ok {
		updated.Description = strings.TrimSpace(desc)
	}
	if visRaw, ok := raw["visibility"].(string); ok && strings.TrimSpace(visRaw) != "" {
		vis := domain.RepoVisibility(strings.TrimSpace(visRaw))
		if !vis.Valid() {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid visibility")
			return
		}
		updated.Visibility = vis
	}
	if br, ok := raw["default_branch"].(string); ok && strings.TrimSpace(br) != "" {
		updated.DefaultBranch = strings.TrimSpace(br)
	}
	if archived, ok := raw["is_archived"].(bool); ok {
		updated.IsArchived = archived
	}

	curPol, err := updated.Policy()
	if err != nil {
		curPol = domain.DefaultRepoPolicy()
	}
	// Accept either {"policy": {...}} (web workbench) or direct top-level policy fields.
	if polObj, ok := raw["policy"].(map[string]any); ok {
		curPol, err = mergeRepoPolicyMap(curPol, polObj)
		if err != nil {
			mapAndWriteError(w, r, err)
			return
		}
	} else {
		curPol, err = mergeRepoPolicyMap(curPol, raw)
		if err != nil {
			mapAndWriteError(w, r, err)
			return
		}
	}
	polBytes, _ := json.Marshal(curPol)
	updated.PolicyJSON = string(polBytes)
	updated.UpdatedAt = domain.FormatUTC(s.nowFn())

	if err := s.store.UpdateRepository(ctx, &updated); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	refreshed, err := s.store.GetRepositoryByID(ctx, repo.ID)
	if err == nil && refreshed != nil {
		updated = *refreshed
	}

	_ = s.store.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:           domain.MustNewID(),
		RepoID:       &updated.ID,
		ActorUserID:  strPtrIfNonEmpty(act.UserID()),
		EventType:    "repo.policy_updated",
		Severity:     domain.AuditSeverityInfo,
		ResourceType: "repository",
		ResourceID:   &updated.ID,
		Outcome:      domain.AuditOutcomeSucceeded,
		ClientIP:     strPtrIfNonEmpty(clientIP(r)),
		RequestID:    strPtrIfNonEmpty(auth.RequestIDFromContext(ctx)),
		MetadataJSON: updated.PolicyJSON,
		CreatedAt:    updated.UpdatedAt,
	})

	writeJSON(w, http.StatusOK, makeRepoResponse(&updated))
}

func (s *Router) handleDeleteRepository(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if !s.canAdministerRepo(ctx, act, repo) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "only repository owner or admin can delete repository")
		return
	}
	if s.repoAdmin == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "repository administration store is not available")
		return
	}

	repoID := repo.ID
	repoSlug := repo.Slug()
	if err := s.repoAdmin.DeleteRepository(ctx, repoID); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	_ = s.store.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:           domain.MustNewID(),
		RepoID:       nil,
		ActorUserID:  strPtrIfNonEmpty(act.UserID()),
		EventType:    "repo.deleted",
		Severity:     domain.AuditSeverityWarning,
		ResourceType: "repository",
		ResourceID:   &repoID,
		Outcome:      domain.AuditOutcomeSucceeded,
		ClientIP:     strPtrIfNonEmpty(clientIP(r)),
		RequestID:    strPtrIfNonEmpty(auth.RequestIDFromContext(ctx)),
		MetadataJSON: mustMarshalJSONObject(map[string]any{"repo_id": repoID, "slug": repoSlug}),
		CreatedAt:    domain.FormatUTC(s.nowFn()),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"deleted": true,
		"repo_id": repoID,
		"slug":    repoSlug,
	})
}

type updateMirrorRequest struct {
	MirrorEnabled             *bool                 `json:"mirror_enabled"`
	Enabled                   *bool                 `json:"enabled"`
	MirrorUpstreamURL         *string               `json:"mirror_upstream_url"`
	UpstreamURL               *string               `json:"upstream_url"`
	MirrorProvider            *string               `json:"mirror_provider"`
	Provider                  *string               `json:"provider"`
	MirrorUpstreamTrunkBranch *string               `json:"mirror_upstream_trunk_branch"`
	UpstreamTrunkBranch       *string               `json:"upstream_trunk_branch"`
	MirrorAuthKind            domain.MirrorAuthKind `json:"mirror_auth_kind"`
	AuthKind                  domain.MirrorAuthKind `json:"auth_kind"`
	MirrorAuthRef             *string               `json:"mirror_auth_ref"`
	MirrorAuthCredentialRef   *string               `json:"mirror_auth_credential_ref"`
	AuthCredentialRef         *string               `json:"auth_credential_ref"`
	MirrorWebhookSecretRef    *string               `json:"mirror_webhook_secret_ref"`
	WebhookSecretRef          *string               `json:"webhook_secret_ref"`
	MirrorIntervalSec         int                   `json:"mirror_interval_sec"`
	MirrorSyncIntervalSec     int                   `json:"mirror_sync_interval_sec"`
	SyncInterval              string                `json:"sync_interval"`
	MirrorBidirectional       *bool                 `json:"mirror_bidirectional"`
	Bidirectional             *bool                 `json:"bidirectional"`
	MirrorRemoteAPIBase       *string               `json:"mirror_remote_api_base"`
	RemoteAPIBase             *string               `json:"remote_api_base"`
}

func (s *Router) handleUpdateMirror(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if !s.canAdministerRepo(ctx, act, repo) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "only repository owner or admin can configure mirror")
		return
	}

	var req updateMirrorRequest
	if err := decodeJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	var mirrorEnabled bool
	if req.MirrorEnabled != nil {
		mirrorEnabled = *req.MirrorEnabled
	} else if req.Enabled != nil {
		mirrorEnabled = *req.Enabled
	}

	upstreamURL := strPtrOpt(req.MirrorUpstreamURL)
	if upstreamURL == nil {
		upstreamURL = strPtrOpt(req.UpstreamURL)
	}

	authKind := req.MirrorAuthKind
	if authKind == "" {
		authKind = req.AuthKind
	}
	if authKind == "" {
		authKind = domain.MirrorAuthNone
	}
	if !authKind.Valid() {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid mirror_auth_kind")
		return
	}

	authRef := strPtrOpt(req.MirrorAuthCredentialRef)
	if authRef == nil {
		authRef = strPtrOpt(req.MirrorAuthRef)
	}
	if authRef == nil {
		authRef = strPtrOpt(req.AuthCredentialRef)
	}

	intervalSec := req.MirrorSyncIntervalSec
	if intervalSec <= 0 {
		intervalSec = req.MirrorIntervalSec
	}
	if intervalSec <= 0 && strings.TrimSpace(req.SyncInterval) != "" {
		rawInterval := strings.TrimSpace(req.SyncInterval)
		if secInt, err := strconv.Atoi(rawInterval); err == nil {
			intervalSec = secInt
		} else if dur, dErr := time.ParseDuration(rawInterval); dErr == nil && dur > 0 {
			intervalSec = int(dur.Seconds())
			if intervalSec < 1 {
				intervalSec = 1
			}
		} else {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid sync_interval duration")
			return
		}
	}

	if mirrorEnabled && upstreamURL == nil {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "mirror_upstream_url is required when mirror_enabled is true")
		return
	}
	if authKind != domain.MirrorAuthNone && authRef == nil {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "mirror_auth_ref is required for non-empty mirror_auth_kind")
		return
	}
	if authKind == domain.MirrorAuthHTTPSTokenEnv && authRef != nil {
		ref := strings.TrimSpace(*authRef)
		if strings.ContainsAny(ref, ":/@ \t\r\n") {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "https_token_env requires an environment variable name, not a plaintext secret")
			return
		}
	}

	updated := *repo
	updated.MirrorEnabled = mirrorEnabled
	updated.MirrorUpstreamURL = upstreamURL
	updated.MirrorAuthKind = authKind
	updated.MirrorAuthRef = authRef
	if intervalSec > 0 {
		updated.MirrorIntervalSec = intervalSec
	}

	// Persist all G7 mirror metadata fields without silently dropping any field.
	if req.MirrorProvider != nil {
		updated.MirrorProvider = strings.ToLower(strings.TrimSpace(*req.MirrorProvider))
	} else if req.Provider != nil {
		updated.MirrorProvider = strings.ToLower(strings.TrimSpace(*req.Provider))
	}
	if req.MirrorUpstreamTrunkBranch != nil {
		updated.MirrorUpstreamTrunkBranch = strings.TrimSpace(*req.MirrorUpstreamTrunkBranch)
	} else if req.UpstreamTrunkBranch != nil {
		updated.MirrorUpstreamTrunkBranch = strings.TrimSpace(*req.UpstreamTrunkBranch)
	}
	if req.MirrorWebhookSecretRef != nil {
		updated.MirrorWebhookSecretRef = strings.TrimSpace(*req.MirrorWebhookSecretRef)
	} else if req.WebhookSecretRef != nil {
		updated.MirrorWebhookSecretRef = strings.TrimSpace(*req.WebhookSecretRef)
	}
	if req.MirrorBidirectional != nil {
		updated.MirrorBidirectional = *req.MirrorBidirectional
	} else if req.Bidirectional != nil {
		updated.MirrorBidirectional = *req.Bidirectional
	}
	if req.MirrorRemoteAPIBase != nil {
		updated.MirrorRemoteAPIBase = strings.TrimSpace(*req.MirrorRemoteAPIBase)
	} else if req.RemoteAPIBase != nil {
		updated.MirrorRemoteAPIBase = strings.TrimSpace(*req.RemoteAPIBase)
	}

	updated.UpdatedAt = domain.FormatUTC(s.nowFn())

	if err := s.store.UpdateRepository(ctx, &updated); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if refreshed, rErr := s.store.GetRepositoryByID(ctx, repo.ID); rErr == nil && refreshed != nil {
		updated = *refreshed
	}
	writeJSON(w, http.StatusOK, makeRepoResponse(&updated))
}

func (s *Router) handleSyncMirror(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if !s.canAdministerRepo(ctx, act, repo) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "only repository owner or admin can trigger mirror sync")
		return
	}
	if s.mirror == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "mirror syncer is not configured")
		return
	}
	res, err := s.mirror.SyncRepo(ctx, repo.ID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

type pushMirrorRequest struct {
	Mode              string `json:"mode"` // "trunk" (default) | "stack"
	StackID           string `json:"stack_id"`
	Title             string `json:"title"`
	Body              string `json:"body"`
	CommitStatus      string `json:"commit_status"`
	StatusContext     string `json:"status_context"`
	StatusDescription string `json:"status_description"`
	TargetURL         string `json:"target_url"`
	Draft             bool   `json:"draft"`
}

func (s *Router) handlePushMirror(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if !s.canAdministerRepo(ctx, act, repo) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "only repository owner or admin can trigger bidirectional mirror push")
		return
	}
	if s.mirror == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "mirror syncer is not configured")
		return
	}

	var req pushMirrorRequest
	if err := decodeOptionalJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	stackID := strings.TrimSpace(req.StackID)
	if stackID != "" || strings.EqualFold(strings.TrimSpace(req.Mode), "stack") {
		if stackID == "" {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "stack_id is required when mode is stack")
			return
		}
		stack, err := s.store.GetStackByID(ctx, stackID)
		if err != nil {
			mapAndWriteError(w, r, err)
			return
		}
		if stack.RepoID != repo.ID {
			writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "stack not found in repository")
			return
		}
		changes, err := s.store.ListChangesByStack(ctx, stack.ID)
		if err != nil {
			mapAndWriteError(w, r, err)
			return
		}
		summary := &mirror.UpstreamSyncSummary{
			Title:             strings.TrimSpace(req.Title),
			Body:              strings.TrimSpace(req.Body),
			CommitStatus:      strings.TrimSpace(req.CommitStatus),
			StatusContext:     strings.TrimSpace(req.StatusContext),
			StatusDescription: strings.TrimSpace(req.StatusDescription),
			TargetURL:         strings.TrimSpace(req.TargetURL),
			Draft:             req.Draft,
		}
		res, err := s.mirror.SyncStackToUpstream(ctx, repo, stack, changes, summary)
		if err != nil {
			mapAndWriteError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
		return
	}

	if err := s.mirror.PushTrunk(ctx, repo); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	upstreamBranch := strings.TrimSpace(repo.MirrorUpstreamTrunkBranch)
	if upstreamBranch == "" {
		upstreamBranch = repo.DefaultBranch
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pushed":          true,
		"local_branch":    repo.DefaultBranch,
		"upstream_branch": upstreamBranch,
	})
}

func mergeRepoPolicyMap(base domain.RepoPolicy, m map[string]any) (domain.RepoPolicy, error) {
	out := base
	// Support both canonical allow_operator_approve_agent and doc alias allow_operator_approve_agent_change.
	if v, ok := m["allow_operator_approve_agent"].(bool); ok {
		out.AllowOperatorApproveAgent = v
	} else if v, ok := m["allow_operator_approve_agent_change"].(bool); ok {
		out.AllowOperatorApproveAgent = v
	}
	if v, ok := m["allow_human_self_approve"].(bool); ok {
		out.AllowHumanSelfApprove = v
	}
	if v, ok := m["require_plan_gate"].(bool); ok {
		out.RequirePlanGate = v
	}
	if v, ok := m["require_verification"].(bool); ok {
		out.RequireVerification = v
	}
	if v, ok := m["require_hitl_untaint_before_write"].(bool); ok {
		out.RequireHITLUntaintBeforeWrite = v
	}
	if v, ok := m["allow_clean_agents_md_edit"].(bool); ok {
		out.AllowCleanAgentsMDEdit = v
	}
	if v, ok := m["require_attestation_on_merge"].(bool); ok {
		out.RequireAttestationOnMerge = v
	}
	if v, ok := m["require_codeowners"].(bool); ok {
		out.RequireCodeOwners = v
	}
	if v, exists := m["secret_scan_push_enabled"]; exists {
		if v == nil {
			out.SecretScanPushEnabled = nil
		} else if b, ok := v.(bool); ok {
			out.SecretScanPushEnabled = &b
		} else {
			return domain.RepoPolicy{}, fmt.Errorf("%w: secret_scan_push_enabled must be boolean or null", domain.ErrInvalidInput)
		}
	}
	if v, ok := m["debounce_window_sec"]; ok {
		switch num := v.(type) {
		case float64:
			if num < 0 {
				return domain.RepoPolicy{}, fmt.Errorf("%w: debounce_window_sec cannot be negative", domain.ErrInvalidInput)
			}
			out.DebounceWindowSec = int(num)
		case int:
			if num < 0 {
				return domain.RepoPolicy{}, fmt.Errorf("%w: debounce_window_sec cannot be negative", domain.ErrInvalidInput)
			}
			out.DebounceWindowSec = num
		}
	}
	if v, ok := m["sensitive_path_globs"]; ok {
		globs, err := anyToStringSlice(v, "sensitive_path_globs")
		if err != nil {
			return domain.RepoPolicy{}, err
		}
		out.SensitivePathGlobs = globs
	}
	if v, ok := m["protected_branches"]; ok {
		branches, err := anyToStringSlice(v, "protected_branches")
		if err != nil {
			return domain.RepoPolicy{}, err
		}
		out.ProtectedBranches = branches
	}
	if v, ok := m["read_deny_path_globs"]; ok {
		globs, err := anyToStringSlice(v, "read_deny_path_globs")
		if err != nil {
			return domain.RepoPolicy{}, err
		}
		out.ReadDenyPathGlobs = globs
	}
	return out, nil
}

func anyToStringSlice(v any, field string) ([]string, error) {
	if v == nil {
		return nil, nil
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("%w: %s must be an array of strings", domain.ErrInvalidInput, field)
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		s, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("%w: %s entries must be strings", domain.ErrInvalidInput, field)
		}
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out, nil
}

func canAdministerRepo(user *domain.User, repo *domain.Repository) bool {
	if user == nil || repo == nil || !user.IsActive {
		return false
	}
	return user.Role == domain.UserRoleAdmin || repo.OwnerID == user.ID
}

func strPtrOpt(p *string) *string {
	if p == nil {
		return nil
	}
	return strPtrIfNonEmpty(*p)
}
