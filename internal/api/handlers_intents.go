package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/verset-dev/verset/internal/auth"
	"github.com/verset-dev/verset/internal/domain"
	"github.com/verset-dev/verset/internal/hitl"
)

type createIntentHTTPRequest struct {
	Title                  string                  `json:"title"`
	SpecMarkdown           string                  `json:"spec_markdown"`
	OriginKind             domain.IntentOriginKind `json:"origin_kind"`
	ExternalRef            *string                 `json:"external_ref"`
	AssignedAgentID        *string                 `json:"assigned_agent_id"`
	AcceptanceCriteriaJSON string                  `json:"acceptance_criteria_json"`
	AcceptanceCriteria     any                     `json:"acceptance_criteria"`
	TrustTier              domain.TrustTier        `json:"trust_tier"`
	UntrustedSource        string                  `json:"untrusted_source"`
	IsTainted              bool                    `json:"is_tainted"`
}

func (s *Router) handleCreateIntent(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)

	var req createIntentHTTPRequest
	if err := decodeJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	acceptanceJSON := strings.TrimSpace(req.AcceptanceCriteriaJSON)
	if acceptanceJSON == "" && req.AcceptanceCriteria != nil {
		acceptanceJSON = mustMarshalJSONObject(req.AcceptanceCriteria)
	}

	createReq := hitl.CreateIntentRequest{
		RepoID:                 repo.ID,
		Title:                  req.Title,
		SpecMarkdown:           req.SpecMarkdown,
		OriginKind:             req.OriginKind,
		ExternalRef:            req.ExternalRef,
		AssignedAgentID:        strPtrOpt(req.AssignedAgentID),
		AcceptanceCriteriaJSON: acceptanceJSON,
		TrustTier:              req.TrustTier,
		UntrustedSource:        req.UntrustedSource,
		IsTainted:              req.IsTainted,
		Meta: hitl.ActorMeta{
			ClientIP:  clientIP(r),
			RequestID: auth.RequestIDFromContext(ctx),
		},
	}
	if act.IsAgent {
		createReq.ActorClaims = act.Claims
		createReq.CreatedByUserID = act.Claims.OperatorID
	} else if act.User != nil {
		createReq.CreatedByUserID = act.User.ID
		createReq.ActorClaims = act.Claims
	}

	intent, err := s.hitl.CreateIntent(ctx, createReq)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, intent)
}

func (s *Router) handleListIntents(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	cursor, limit, err := parsePagination(r)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	var statusPtr *domain.IntentStatus
	if rawStatus := strings.TrimSpace(r.URL.Query().Get("status")); rawStatus != "" {
		st := domain.IntentStatus(rawStatus)
		if !st.Valid() {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid intent status filter")
			return
		}
		statusPtr = &st
	}

	intents, nextCursor, err := s.store.ListIntentsByRepo(ctx, repo.ID, statusPtr, cursor, limit)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newPageResponse(intents, nextCursor))
}

func (s *Router) handleGetIntent(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	intentID := strings.TrimSpace(chi.URLParam(r, "intent_id"))

	intent, err := s.store.GetIntentByID(ctx, intentID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if intent.RepoID != repo.ID {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "intent not found in repository")
		return
	}

	// Zero-Trust Boundary 2: propagate sticky taint when an agent token reads a tainted intent.
	if act.IsAgent && act.Claims != nil && intent.IsTainted && !act.Claims.IsTainted() {
		reason := "read_untrusted:intent:" + intent.ID
		_ = s.tokens.MarkTainted(ctx, act.Claims.TokenID, domain.TaintTainted, reason, auth.AuditMeta{
			ClientIP:  clientIP(r),
			RequestID: auth.RequestIDFromContext(ctx),
		})
	}

	stacks, err := s.store.ListStacksByIntent(ctx, intent.ID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if stacks == nil {
		stacks = []domain.ChangeStack{}
	}

	type intentAlias domain.Intent
	alias := intentAlias(*intent)
	writeJSON(w, http.StatusOK, struct {
		*intentAlias
		Intent *domain.Intent       `json:"intent"`
		Stacks []domain.ChangeStack `json:"stacks"`
	}{
		intentAlias: &alias,
		Intent:      intent,
		Stacks:      stacks,
	})
}

type proposePlanChangeItem struct {
	Order           int      `json:"order"`
	Title           string   `json:"title"`
	Rationale       string   `json:"rationale"`
	Files           []string `json:"files"`
	DependsOnOrders []int    `json:"depends_on_orders,omitempty"`
}

type proposePlanTestStrategy struct {
	Commands      []string `json:"commands"`
	ExpectedRisks []string `json:"expected_risks,omitempty"`
}

type proposePlanHTTPRequest struct {
	PlanMarkdown           string                   `json:"plan_markdown"`
	PlanStructuredJSON     string                   `json:"plan_structured_json"`
	PlanStructured         any                      `json:"plan_structured"`
	AcceptanceCriteriaJSON *string                  `json:"acceptance_criteria_json"`
	AcceptanceCriteria     any                      `json:"acceptance_criteria"`
	ActorAgentID           *string                  `json:"actor_agent_id"`
	Summary                string                   `json:"summary"`
	PlannedChanges         []proposePlanChangeItem  `json:"planned_changes"`
	TargetPathGlobs        []string                 `json:"target_path_globs"`
	TestStrategy           *proposePlanTestStrategy `json:"test_strategy"`
}

func (s *Router) handleProposePlan(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	intentID := strings.TrimSpace(chi.URLParam(r, "intent_id"))

	existing, err := s.store.GetIntentByID(ctx, intentID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if existing.RepoID != repo.ID {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "intent not found in repository")
		return
	}

	var req proposePlanHTTPRequest
	if err := decodeJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	structuredJSON := strings.TrimSpace(req.PlanStructuredJSON)
	if structuredJSON == "" && req.PlanStructured != nil {
		b, mErr := json.Marshal(req.PlanStructured)
		if mErr == nil {
			structuredJSON = string(b)
		}
	}
	hasFlatPlan := strings.TrimSpace(req.Summary) != "" ||
		len(req.PlannedChanges) > 0 ||
		len(req.TargetPathGlobs) > 0 ||
		req.TestStrategy != nil
	if structuredJSON == "" && hasFlatPlan {
		flatStruct := map[string]any{
			"summary":           strings.TrimSpace(req.Summary),
			"planned_changes":   req.PlannedChanges,
			"target_path_globs": req.TargetPathGlobs,
		}
		if req.TestStrategy != nil {
			flatStruct["test_strategy"] = req.TestStrategy
		}
		if b, mErr := json.Marshal(flatStruct); mErr == nil {
			structuredJSON = string(b)
		}
	}

	planMarkdown := strings.TrimSpace(req.PlanMarkdown)
	if planMarkdown == "" && (strings.TrimSpace(req.Summary) != "" || len(req.PlannedChanges) > 0) {
		planMarkdown = renderFlatPlanMarkdown(req)
	}

	accPtr := req.AcceptanceCriteriaJSON
	if accPtr == nil && req.AcceptanceCriteria != nil {
		sVal := mustMarshalJSONObject(req.AcceptanceCriteria)
		accPtr = &sVal
	}

	proposeReq := hitl.ProposePlanRequest{
		IntentID:               intentID,
		PlanMarkdown:           planMarkdown,
		PlanStructuredJSON:     structuredJSON,
		AcceptanceCriteriaJSON: accPtr,
		ActorAgentID:           strPtrOpt(req.ActorAgentID),
		Meta: hitl.ActorMeta{
			ClientIP:  clientIP(r),
			RequestID: auth.RequestIDFromContext(ctx),
		},
	}
	if act.IsAgent {
		proposeReq.ActorClaims = act.Claims
		proposeReq.ActorUserID = act.Claims.OperatorID
	} else if act.User != nil {
		proposeReq.ActorUserID = act.User.ID
		proposeReq.ActorClaims = act.Claims
	}

	updated, err := s.hitl.ProposePlan(ctx, proposeReq)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

type planDecisionHTTPRequest struct {
	Decision          domain.PlanDecisionValue `json:"decision"`
	PlanVersion       int                      `json:"plan_version"`
	Comment           string                   `json:"comment"`
	GrantTokenUnlock  bool                     `json:"grant_token_unlock"`
	TokenIDToUnlock   *string                  `json:"token_id_to_unlock"`
	ApprovedPathGlobs []string                 `json:"approved_path_globs"`
}

func (s *Router) handlePlanDecision(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human approver required")
		return
	}
	intentID := strings.TrimSpace(chi.URLParam(r, "intent_id"))

	var req planDecisionHTTPRequest
	if err := decodeJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	res, err := s.hitl.DecidePlan(ctx, hitl.PlanDecisionRequest{
		RepoID:            repo.ID,
		IntentID:          intentID,
		ActorUserID:       act.User.ID,
		ActorClaims:       act.Claims,
		Decision:          req.Decision,
		PlanVersion:       req.PlanVersion,
		Comment:           req.Comment,
		GrantTokenUnlock:  req.GrantTokenUnlock,
		TokenIDToUnlock:   strPtrOpt(req.TokenIDToUnlock),
		ApprovedPathGlobs: req.ApprovedPathGlobs,
		Meta: hitl.ActorMeta{
			ClientIP:  clientIP(r),
			RequestID: auth.RequestIDFromContext(ctx),
		},
	})
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func renderFlatPlanMarkdown(req proposePlanHTTPRequest) string {
	var b strings.Builder
	if summary := strings.TrimSpace(req.Summary); summary != "" {
		b.WriteString("## Summary\n\n")
		b.WriteString(summary)
		b.WriteString("\n")
	}
	if len(req.PlannedChanges) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("## Planned Changes\n")
		for idx, ch := range req.PlannedChanges {
			ord := ch.Order
			if ord <= 0 {
				ord = idx + 1
			}
			b.WriteString(fmt.Sprintf("- **%d. %s**", ord, strings.TrimSpace(ch.Title)))
			if rat := strings.TrimSpace(ch.Rationale); rat != "" {
				b.WriteString(" — " + rat)
			}
			if len(ch.Files) > 0 {
				b.WriteString(" (`" + strings.Join(ch.Files, "`, `") + "`)")
			}
			b.WriteString("\n")
		}
	}
	if len(req.TargetPathGlobs) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("## Target Path Globs\n")
		for _, g := range req.TargetPathGlobs {
			if trimmed := strings.TrimSpace(g); trimmed != "" {
				b.WriteString("- `" + trimmed + "`\n")
			}
		}
	}
	if req.TestStrategy != nil && len(req.TestStrategy.Commands) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("## Test Strategy\n")
		for _, cmd := range req.TestStrategy.Commands {
			if trimmed := strings.TrimSpace(cmd); trimmed != "" {
				b.WriteString("- `" + trimmed + "`\n")
			}
		}
	}
	return strings.TrimSpace(b.String())
}
