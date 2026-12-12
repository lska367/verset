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

	"github.com/verset-dev/verset/internal/domain"
	"github.com/verset-dev/verset/internal/vcs/jjengine"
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
	OwnerSlug         string                 `json:"owner_slug"`
	Name              string                 `json:"name"`
	Description       string                 `json:"description"`
	Visibility        domain.RepoVisibility  `json:"visibility"`
	DefaultBranch     string                 `json:"default_branch"`
	Policy            map[string]any         `json:"policy"`
	MirrorEnabled     bool                   `json:"mirror_enabled"`
	MirrorUpstreamURL *string                `json:"mirror_upstream_url"`
	MirrorAuthKind    domain.MirrorAuthKind  `json:"mirror_auth_kind"`
	MirrorAuthRef     *string                `json:"mirror_auth_ref"`
	MirrorIntervalSec int                    `json:"mirror_interval_sec"`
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
	if ownerSlug != "" && ownerSlug != act.User.Username {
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

	if existing, err := s.store.GetRepositoryBySlug(ctx, owner.Username, name); err == nil && existing != nil {
		writeProblem(w, r, http.StatusConflict, "CONFLICT", fmt.Sprintf("repository %s/%s already exists", owner.Username, name))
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
	interval := req.MirrorIntervalSec
	if interval <= 0 {
		interval = 300
	}
	repo := &domain.Repository{
		ID:                repoID,
		OwnerID:           owner.ID,
		OwnerSlug:         owner.Username,
		Name:              name,
		Description:       strings.TrimSpace(req.Description),
		Visibility:        vis,
		DefaultBranch:     branch,
		StorageRelPath:    "repos/" + repoID,
		AgentsMDCached:    "",
		PolicyJSON:        string(policyBytes),
		MirrorEnabled:     req.MirrorEnabled,
		MirrorUpstreamURL: strPtrOpt(req.MirrorUpstreamURL),
		MirrorAuthKind:    authKind,
		MirrorAuthRef:     strPtrOpt(req.MirrorAuthRef),
		MirrorIntervalSec: interval,
		MirrorLastStatus:  domain.MirrorSyncNever,
		CreatedAt:         now,
		UpdatedAt:         now,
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
		RequestID:    strPtrIfNonEmpty(r.Header.Get("X-Request-ID")),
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
			writeJSON(w, http.StatusOK, newPageResponse([]repoResponse{}, ""))
			return
		}
		repo, err := s.store.GetRepositoryByID(ctx, act.Claims.RepoID)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				writeJSON(w, http.StatusOK, newPageResponse([]repoResponse{}, ""))
				return
			}
			mapAndWriteError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, newPageResponse([]repoResponse{makeRepoResponse(repo)}, ""))
		return
	}

	cursor, limit, err := parsePagination(r)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	repos, nextCursor, err := s.store.ListRepositories(ctx, cursor, limit)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	items := make([]repoResponse, 0, len(repos))
	for i := range repos {
		rp := repos[i]
		if act.User != nil && act.User.Role != domain.UserRoleAdmin &&
			rp.Visibility == domain.VisibilityPrivate && rp.OwnerID != act.User.ID {
			continue
		}
		items = append(items, makeRepoResponse(&rp))
	}
	writeJSON(w, http.StatusOK, newPageResponse(items, nextCursor))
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
	if !canAdministerRepo(act.User, repo) {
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
		RequestID:    strPtrIfNonEmpty(r.Header.Get("X-Request-ID")),
		MetadataJSON: updated.PolicyJSON,
		CreatedAt:    updated.UpdatedAt,
	})

	writeJSON(w, http.StatusOK, makeRepoResponse(&updated))
}

type updateMirrorRequest struct {
	MirrorEnabled       *bool                 `json:"mirror_enabled"`
	Enabled             *bool                 `json:"enabled"`
	MirrorUpstreamURL   *string               `json:"mirror_upstream_url"`
	UpstreamURL         *string               `json:"upstream_url"`
	MirrorAuthKind      domain.MirrorAuthKind `json:"mirror_auth_kind"`
	AuthKind            domain.MirrorAuthKind `json:"auth_kind"`
	MirrorAuthRef       *string               `json:"mirror_auth_ref"`
	AuthCredentialRef   *string               `json:"auth_credential_ref"`
	MirrorIntervalSec   int                   `json:"mirror_interval_sec"`
	SyncInterval        string                `json:"sync_interval"`
	Provider            string                `json:"provider"`
	UpstreamTrunkBranch string                `json:"upstream_trunk_branch"`
	WebhookSecretRef    *string               `json:"webhook_secret_ref"`
}

func (s *Router) handleUpdateMirror(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if !canAdministerRepo(act.User, repo) {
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

	authRef := strPtrOpt(req.MirrorAuthRef)
	if authRef == nil {
		authRef = strPtrOpt(req.AuthCredentialRef)
	}

	intervalSec := req.MirrorIntervalSec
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
	updated.UpdatedAt = domain.FormatUTC(s.nowFn())

	if err := s.store.UpdateRepository(ctx, &updated); err != nil {
		mapAndWriteError(w, r, err)
		return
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
	if !canAdministerRepo(act.User, repo) {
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
