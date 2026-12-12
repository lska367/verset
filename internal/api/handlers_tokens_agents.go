package api

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/verset-dev/verset/internal/auth"
	"github.com/verset-dev/verset/internal/domain"
)

type createAgentRequest struct {
	Slug          string           `json:"slug"`
	DisplayName   string           `json:"display_name"`
	AgentKind     domain.AgentKind `json:"agent_kind"`
	RuntimeFamily string           `json:"runtime_family"`
	DefaultModel  *string          `json:"default_model"`
	AgentCardJSON string           `json:"agent_card_json"`
	AgentCard     any              `json:"agent_card"`
	PublicKeyPEM  *string          `json:"public_key_pem"`
}

func (s *Router) handleCreateAgent(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	act, _ := actorFromContext(ctx)
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human user required")
		return
	}

	var req createAgentRequest
	if err := decodeJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	slug := strings.TrimSpace(req.Slug)
	if !validSlugRe.MatchString(slug) {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid agent slug")
		return
	}
	displayName := strings.TrimSpace(req.DisplayName)
	if displayName == "" {
		displayName = slug
	}
	kind := req.AgentKind
	if kind == "" {
		kind = domain.AgentKindLocalCLI
	}
	if !kind.Valid() {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid agent_kind")
		return
	}
	runtimeFamily := strings.TrimSpace(req.RuntimeFamily)
	if runtimeFamily == "" {
		runtimeFamily = "custom"
	}

	if existing, err := s.store.GetAgentIdentityBySlug(ctx, slug); err == nil && existing != nil {
		writeProblem(w, r, http.StatusConflict, "CONFLICT", fmt.Sprintf("agent slug %q already exists", slug))
		return
	} else if err != nil && !errors.Is(err, domain.ErrNotFound) {
		mapAndWriteError(w, r, err)
		return
	}

	cardJSON := strings.TrimSpace(req.AgentCardJSON)
	if cardJSON == "" && req.AgentCard != nil {
		cardJSON = mustMarshalJSONObject(req.AgentCard)
	}
	if cardJSON == "" {
		cardJSON = "{}"
	}

	now := domain.FormatUTC(s.nowFn())
	ownerID := act.User.ID
	agent := &domain.AgentIdentity{
		ID:            domain.MustNewID(),
		OwnerUserID:   &ownerID,
		Slug:          slug,
		DisplayName:   displayName,
		AgentKind:     kind,
		RuntimeFamily: runtimeFamily,
		DefaultModel:  strPtrOpt(req.DefaultModel),
		AgentCardJSON: cardJSON,
		PublicKeyPEM:  strPtrOpt(req.PublicKeyPEM),
		IsActive:      true,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := s.store.CreateAgentIdentity(ctx, agent); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, agent)
}

func (s *Router) handleListAgents(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	act, _ := actorFromContext(ctx)

	if act.IsAgent && act.Claims != nil {
		if act.Claims.AgentIdentityID == "" {
			writeJSON(w, http.StatusOK, newPageResponse([]domain.AgentIdentity{}, ""))
			return
		}
		ag, err := s.store.GetAgentIdentityByID(ctx, act.Claims.AgentIdentityID)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				writeJSON(w, http.StatusOK, newPageResponse([]domain.AgentIdentity{}, ""))
				return
			}
			mapAndWriteError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, newPageResponse([]domain.AgentIdentity{*ag}, ""))
		return
	}

	var ownerFilter *string
	if ownerParam := strings.TrimSpace(r.URL.Query().Get("owner_user_id")); ownerParam != "" {
		ownerFilter = &ownerParam
	}
	activeOnly := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("active_only")), "true")
	agents, err := s.store.ListAgentIdentities(ctx, ownerFilter, activeOnly)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newPageResponse(agents, ""))
}

type mintTokenHTTPRequest struct {
	TokenKind              domain.TokenKind     `json:"token_kind"`
	AgentIdentityID        *string              `json:"agent_identity_id"`
	IntentID               *string              `json:"intent_id"`
	Scopes                 []domain.Scope       `json:"scopes"`
	WritePathGlobs         []string             `json:"write_path_globs"`
	PathGlobs              []string             `json:"path_globs"`
	DenyPathGlobs          []string             `json:"deny_path_globs"`
	AllowedBranches        []string             `json:"allowed_branches"`
	EgressPolicy           *domain.EgressPolicy `json:"egress_policy"`
	MaxCostUSD             *float64             `json:"max_cost_usd"`
	MaxTokens              *int64               `json:"max_tokens"`
	MaxTokenBudget         *int64               `json:"max_token_budget"`
	MaxVerificationRuns    *int                 `json:"max_verification_runs"`
	MaxConcurrentSandboxes int                  `json:"max_concurrent_sandboxes"`
	TTLSeconds             int64                `json:"ttl_seconds"`
	TTL                    string               `json:"ttl"`
}

func (s *Router) handleMintToken(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human operator required")
		return
	}

	var req mintTokenHTTPRequest
	if err := decodeJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	writeGlobs := req.WritePathGlobs
	if writeGlobs == nil {
		writeGlobs = req.PathGlobs
	}
	maxTokens := req.MaxTokens
	if maxTokens == nil {
		maxTokens = req.MaxTokenBudget
	}
	var ttl time.Duration
	if req.TTLSeconds > 0 {
		ttl = time.Duration(req.TTLSeconds) * time.Second
	} else if strings.TrimSpace(req.TTL) != "" {
		parsed, err := time.ParseDuration(strings.TrimSpace(req.TTL))
		if err != nil || parsed <= 0 {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid ttl duration")
			return
		}
		ttl = parsed
	}

	repoID := repo.ID
	res, err := s.tokens.MintCapabilityToken(ctx, auth.MintTokenRequest{
		TokenKind:              req.TokenKind,
		OperatorID:             act.User.ID,
		AgentIdentityID:        strPtrOpt(req.AgentIdentityID),
		RepoID:                 &repoID,
		IntentID:               strPtrOpt(req.IntentID),
		Scopes:                 req.Scopes,
		WritePathGlobs:         writeGlobs,
		DenyPathGlobs:          req.DenyPathGlobs,
		AllowedBranches:        req.AllowedBranches,
		EgressPolicy:           req.EgressPolicy,
		MaxCostUSD:             req.MaxCostUSD,
		MaxTokens:              maxTokens,
		MaxVerificationRuns:    req.MaxVerificationRuns,
		MaxConcurrentSandboxes: req.MaxConcurrentSandboxes,
		TTL:                    ttl,
		Audit: auth.AuditMeta{
			ClientIP:  clientIP(r),
			RequestID: auth.RequestIDFromContext(ctx),
		},
	})
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"token_id":          res.Token.ID,
		"plaintext_token":   res.PlaintextToken,
		"token_hint":        res.Token.TokenHint,
		"operator_id":       res.Token.OperatorID,
		"agent_identity_id": res.Token.AgentIdentityID,
		"repo_id":           res.Token.RepoID,
		"intent_id":         res.Token.IntentID,
		"taint_state":       res.Token.TaintState,
		"expires_at":        res.Token.ExpiresAt,
		"created_at":        res.Token.CreatedAt,
		"token":             res.Token,
	})
}

func (s *Router) handleListTokens(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	tokens, err := s.store.ListTokensByRepo(ctx, repo.ID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	act, _ := actorFromContext(ctx)
	if act.User != nil && act.User.Role != domain.UserRoleAdmin && repo.OwnerID != act.User.ID {
		filtered := make([]domain.CapabilityToken, 0, len(tokens))
		for _, tok := range tokens {
			if tok.OperatorID == act.User.ID {
				filtered = append(filtered, tok)
			}
		}
		tokens = filtered
	}
	writeJSON(w, http.StatusOK, newPageResponse(tokens, ""))
}

func (s *Router) handleRevokeToken(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human operator required")
		return
	}
	tokenID := strings.TrimSpace(chi.URLParam(r, "token_id"))
	tok, err := s.store.GetTokenByID(ctx, tokenID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if tok.RepoID == nil || *tok.RepoID != repo.ID {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "token not found in repository")
		return
	}
	if err := s.tokens.RevokeToken(ctx, act.User.ID, tokenID, auth.AuditMeta{
		ClientIP:  clientIP(r),
		RequestID: auth.RequestIDFromContext(ctx),
	}); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"revoked":  true,
		"token_id": tokenID,
	})
}

type untaintTokenRequest struct {
	Justification string `json:"justification"`
	Reason        string `json:"reason"`
}

func (s *Router) handleUntaintToken(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human operator required")
		return
	}
	tokenID := strings.TrimSpace(chi.URLParam(r, "token_id"))
	tok, err := s.store.GetTokenByID(ctx, tokenID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if tok.RepoID == nil || *tok.RepoID != repo.ID {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "token not found in repository")
		return
	}

	var req untaintTokenRequest
	if err := decodeJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	justification := firstNonEmpty(req.Justification, req.Reason)
	if err := s.tokens.UntaintByHuman(ctx, act.User.ID, tokenID, justification, auth.AuditMeta{
		ClientIP:  clientIP(r),
		RequestID: auth.RequestIDFromContext(ctx),
	}); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	refreshed, err := s.store.GetTokenByID(ctx, tokenID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"untainted": true,
		"token":     refreshed,
	})
}
