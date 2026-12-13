package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/config"
	"github.com/lska367/verset/internal/context/repomap"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/vcs/jjengine"
)

func boolPtr(v bool) *bool { return &v }

func (s *Service) registerReadTools(srv *sdkmcp.Server) {
	sdkmcp.AddTool(srv, &sdkmcp.Tool{
		Name:        "intent_get",
		Title:       "Get Intent & HITL-1 Plan Gate Status",
		Description: "Reads the Intent/Spec, acceptance criteria, HITL-1 plan approval status, and allowed path globs bound to this capability session.",
		Annotations: &sdkmcp.ToolAnnotations{
			Title:           "Get Intent",
			ReadOnlyHint:    true,
			DestructiveHint: boolPtr(false),
			IdempotentHint:  true,
			OpenWorldHint:   boolPtr(false),
		},
	}, s.toolIntentGet)

	sdkmcp.AddTool(srv, &sdkmcp.Tool{
		Name:        "intent_propose_plan",
		Title:       "Propose Change Plan for HITL-1 Approval",
		Description: "Submits a structured plan and requested minimal target_path_globs, advancing the Intent into plan_pending for human HITL-1 approval.",
		Annotations: &sdkmcp.ToolAnnotations{
			Title:           "Propose Intent Plan",
			ReadOnlyHint:    false,
			DestructiveHint: boolPtr(false),
			IdempotentHint:  false,
			OpenWorldHint:   boolPtr(false),
		},
	}, s.toolIntentProposePlan)

	sdkmcp.AddTool(srv, &sdkmcp.Tool{
		Name:        "repo_map_get",
		Title:       "Get Personalized Repo Map",
		Description: "Returns a compressed symbol skeleton map ranked with Personalized PageRank within a strict 256-2048 token budget.",
		Annotations: &sdkmcp.ToolAnnotations{
			Title:           "Get Repo Map",
			ReadOnlyHint:    true,
			DestructiveHint: boolPtr(false),
			IdempotentHint:  true,
			OpenWorldHint:   boolPtr(false),
		},
	}, s.toolRepoMapGet)

	sdkmcp.AddTool(srv, &sdkmcp.Tool{
		Name:        "code_search_lexical",
		Title:       "RE2 Lexical Code Search",
		Description: "Searches repository files at a snapshot using linear-time RE2 regex/text matching bounded by 50 results and 4096 tokens.",
		Annotations: &sdkmcp.ToolAnnotations{
			Title:           "Lexical Code Search",
			ReadOnlyHint:    true,
			DestructiveHint: boolPtr(false),
			IdempotentHint:  true,
			OpenWorldHint:   boolPtr(false),
		},
	}, s.toolCodeSearchLexical)

	sdkmcp.AddTool(srv, &sdkmcp.Tool{
		Name:        "change_stack_get",
		Title:       "Get ChangeStack Graph & Verification Summary",
		Description: "Retrieves ChangeStack graphs, stable jj_change_id nodes, dynamic behind-trunk rebase status, conflict state, and verification state.",
		Annotations: &sdkmcp.ToolAnnotations{
			Title:           "Get ChangeStack",
			ReadOnlyHint:    true,
			DestructiveHint: boolPtr(false),
			IdempotentHint:  true,
			OpenWorldHint:   boolPtr(false),
		},
	}, s.toolChangeStackGet)

	sdkmcp.AddTool(srv, &sdkmcp.Tool{
		Name:        "file_read",
		Title:       "Read Repository File at Snapshot Ref",
		Description: "Reads bounded file content from a repository snapshot ref while strictly enforcing repo read_deny_path_globs and max_bytes limits.",
		Annotations: &sdkmcp.ToolAnnotations{
			Title:           "Read File",
			ReadOnlyHint:    true,
			DestructiveHint: boolPtr(false),
			IdempotentHint:  true,
			OpenWorldHint:   boolPtr(false),
		},
	}, s.toolFileRead)

	sdkmcp.AddTool(srv, &sdkmcp.Tool{
		Name:        "codeowners_get",
		Title:       "Get Matched CODEOWNERS for File Paths",
		Description: "Evaluates repository CODEOWNERS rules for target file paths and returns per-path and deduplicated required owners.",
		Annotations: &sdkmcp.ToolAnnotations{
			Title:           "Get CODEOWNERS",
			ReadOnlyHint:    true,
			DestructiveHint: boolPtr(false),
			IdempotentHint:  true,
			OpenWorldHint:   boolPtr(false),
		},
	}, s.toolCodeOwnersGet)

	sdkmcp.AddTool(srv, &sdkmcp.Tool{
		Name:        "repo_memory_get",
		Title:       "Get Repository Persistent Memory Entries",
		Description: "Retrieves a specific key or lists structured repo_memory entries for the bound repository.",
		Annotations: &sdkmcp.ToolAnnotations{
			Title:           "Get Repo Memory",
			ReadOnlyHint:    true,
			DestructiveHint: boolPtr(false),
			IdempotentHint:  true,
			OpenWorldHint:   boolPtr(false),
		},
	}, s.toolRepoMemoryGet)
}

// --- Tool 1: intent_get ---

type IntentGetInput struct {
	IntentID    *string `json:"intent_id,omitempty" jsonschema:"Optional UUIDv7 intent ID; defaults to capability token intent_id"`
	IncludePlan *bool   `json:"include_plan,omitempty" jsonschema:"Whether to include the structured HITL-1 plan snapshot"`
}

type ApprovedPlanView struct {
	PlanVersion          int      `json:"plan_version"`
	Summary              string   `json:"summary"`
	TargetFiles          []string `json:"target_files"`
	VerificationCommands []string `json:"verification_commands"`
	ApprovedByUserID     *string  `json:"approved_by_user_id"`
	ApprovedAt           *string  `json:"approved_at"`
}

type IntentGetOutput struct {
	IntentID           string              `json:"intent_id"`
	RepoID             string              `json:"repo_id"`
	Title              string              `json:"title"`
	Description        string              `json:"description"`
	Status             domain.IntentStatus `json:"status"`
	TrustTier          TrustTier           `json:"trust_tier"`
	AcceptanceCriteria []string            `json:"acceptance_criteria"`
	ApprovedPlan       *ApprovedPlanView   `json:"approved_plan"`
	AllowedPathGlobs   []string            `json:"allowed_path_globs"`
	UpdatedAt          string              `json:"updated_at"`
}

func (s *Service) toolIntentGet(ctx context.Context, _ *sdkmcp.CallToolRequest, in IntentGetInput) (*sdkmcp.CallToolResult, IntentGetOutput, error) {
	ctxClaims, ok := auth.ClaimsFromContext(ctx)
	if !ok || ctxClaims == nil {
		return nil, IntentGetOutput{}, newMCPError(CodeForbiddenCrossRepo, "UNAUTHORIZED", "missing token claims", nil)
	}

	targetIntentID := ""
	if in.IntentID != nil && strings.TrimSpace(*in.IntentID) != "" {
		targetIntentID = strings.TrimSpace(*in.IntentID)
	} else if ctxClaims.IntentID != nil && strings.TrimSpace(*ctxClaims.IntentID) != "" {
		targetIntentID = strings.TrimSpace(*ctxClaims.IntentID)
	}
	if !domain.ValidateUUIDv7(targetIntentID) {
		return nil, IntentGetOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "valid UUIDv7 intent_id is required", nil)
	}

	claims, repo, rpcErr := s.requireFreshClaims(ctx, auth.ActionReadRepo, domain.ScopeReadRepo, "", targetIntentID, "", nil)
	if rpcErr != nil {
		return nil, IntentGetOutput{}, rpcErr
	}

	intent, err := s.store.GetIntentByID(ctx, targetIntentID)
	if err != nil {
		return nil, IntentGetOutput{}, mapDomainErr(err)
	}
	if intent.RepoID != repo.ID {
		s.recordCrossRepoDeny(ctx, claims, intent.RepoID)
		return nil, IntentGetOutput{}, newMCPError(CodeForbiddenCrossRepo, "FORBIDDEN_CROSS_REPO",
			fmt.Sprintf("intent %s does not belong to bound repository %s", intent.ID, repo.Slug()), nil)
	}

	if intent.IsTainted || intent.OriginKind == domain.IntentOriginExternalIssue {
		if taintErr := s.taintOnUntrustedRead(ctx, claims, "read_untrusted:intent:"+intent.ID); taintErr != nil {
			return nil, IntentGetOutput{}, mapDomainErr(taintErr)
		}
	}

	includePlan := true
	if in.IncludePlan != nil {
		includePlan = *in.IncludePlan
	}
	return nil, buildIntentGetOutput(intent, claims, includePlan), nil
}

func buildIntentGetOutput(intent *domain.Intent, claims *domain.TokenClaims, includePlan bool) IntentGetOutput {
	tier := TrustTierTrustedLocal
	if intent.IsTainted || intent.OriginKind == domain.IntentOriginExternalIssue {
		tier = TrustTierUntrustedExternal
	}

	criteria := []string{}
	if strings.TrimSpace(intent.AcceptanceCriteriaJSON) != "" && intent.AcceptanceCriteriaJSON != "[]" {
		var parsed []string
		if json.Unmarshal([]byte(intent.AcceptanceCriteriaJSON), &parsed) == nil && parsed != nil {
			criteria = parsed
		}
	}

	var planView *ApprovedPlanView
	if includePlan && (intent.PlanVersion > 0 || intent.PlanApprovedAt != nil || strings.TrimSpace(intent.PlanMarkdown) != "") {
		planView = parseApprovedPlanView(intent)
	}

	pathGlobs := []string{}
	if claims != nil && len(claims.PathGlobs) > 0 {
		pathGlobs = claims.PathGlobs
	}

	return IntentGetOutput{
		IntentID:           intent.ID,
		RepoID:             intent.RepoID,
		Title:              intent.Title,
		Description:        intent.SpecMarkdown,
		Status:             intent.Status,
		TrustTier:          tier,
		AcceptanceCriteria: criteria,
		ApprovedPlan:       planView,
		AllowedPathGlobs:   pathGlobs,
		UpdatedAt:          intent.UpdatedAt,
	}
}

func parseApprovedPlanView(intent *domain.Intent) *ApprovedPlanView {
	view := &ApprovedPlanView{
		PlanVersion:          intent.PlanVersion,
		Summary:              intent.PlanMarkdown,
		TargetFiles:          []string{},
		VerificationCommands: []string{},
		ApprovedByUserID:     intent.PlanApprovedByUserID,
		ApprovedAt:           intent.PlanApprovedAt,
	}

	var stored struct {
		Summary        string            `json:"summary"`
		PlannedChanges []PlannedChangeIn `json:"planned_changes"`
		TestStrategy   struct {
			Commands []string `json:"commands"`
		} `json:"test_strategy"`
	}
	if strings.TrimSpace(intent.PlanStructuredJSON) != "" && json.Unmarshal([]byte(intent.PlanStructuredJSON), &stored) == nil {
		if stored.Summary != "" {
			view.Summary = stored.Summary
		}
		seenFiles := make(map[string]struct{})
		for _, ch := range stored.PlannedChanges {
			for _, f := range ch.Files {
				if _, ok := seenFiles[f]; !ok {
					seenFiles[f] = struct{}{}
					view.TargetFiles = append(view.TargetFiles, f)
				}
			}
		}
		if len(stored.TestStrategy.Commands) > 0 {
			view.VerificationCommands = stored.TestStrategy.Commands
		}
	}
	return view
}

// --- Tool 2: intent_propose_plan ---

type PlannedChangeIn struct {
	Order           int      `json:"order" jsonschema:"1-based execution step index"`
	Title           string   `json:"title" jsonschema:"Short title of the planned change"`
	Rationale       string   `json:"rationale" jsonschema:"Technical rationale for this change"`
	Files           []string `json:"files" jsonschema:"Target file paths modified in this step"`
	DependsOnOrders []int    `json:"depends_on_orders,omitempty" jsonschema:"Optional predecessor step order numbers"`
}

type TestStrategyIn struct {
	Commands      []string `json:"commands" jsonschema:"Verification commands to validate the plan"`
	ExpectedRisks []string `json:"expected_risks,omitempty" jsonschema:"Known implementation or security risks"`
}

type IntentProposePlanInput struct {
	IntentID        string            `json:"intent_id" jsonschema:"UUIDv7 of the target Intent"`
	Summary         string            `json:"summary" jsonschema:"High-level implementation plan summary (10-4000 chars)"`
	PlannedChanges  []PlannedChangeIn `json:"planned_changes" jsonschema:"Ordered list of 1-20 planned changes"`
	TargetPathGlobs []string          `json:"target_path_globs" jsonschema:"Minimal file path globs requested for HITL-1 unlock"`
	TestStrategy    TestStrategyIn    `json:"test_strategy" jsonschema:"Verification commands and expected risks"`
}

type IntentProposePlanOutput struct {
	IntentID      string `json:"intent_id"`
	Status        string `json:"status"`
	PlanVersion   int    `json:"plan_version"`
	HITLReviewURL string `json:"hitl_review_url"`
	NextAction    string `json:"next_action"`
}

func (s *Service) toolIntentProposePlan(ctx context.Context, _ *sdkmcp.CallToolRequest, in IntentProposePlanInput) (*sdkmcp.CallToolResult, IntentProposePlanOutput, error) {
	if !domain.ValidateUUIDv7(strings.TrimSpace(in.IntentID)) {
		return nil, IntentProposePlanOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "valid UUIDv7 intent_id is required", nil)
	}
	summary := strings.TrimSpace(in.Summary)
	if len(summary) < 10 || len(summary) > 4000 {
		return nil, IntentProposePlanOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "summary must be 10-4000 characters", nil)
	}
	if len(in.PlannedChanges) < 1 || len(in.PlannedChanges) > 20 {
		return nil, IntentProposePlanOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "planned_changes must contain 1-20 items", nil)
	}
	if len(in.TargetPathGlobs) < 1 || len(in.TargetPathGlobs) > 32 {
		return nil, IntentProposePlanOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "target_path_globs must contain 1-32 globs", nil)
	}
	if len(in.TestStrategy.Commands) < 1 {
		return nil, IntentProposePlanOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "test_strategy.commands must contain at least 1 command", nil)
	}

	for _, g := range in.TargetPathGlobs {
		if strings.TrimSpace(g) == "" || strings.HasPrefix(g, "/") || strings.Contains(g, "..") || !doublestar.ValidatePattern(g) {
			return nil, IntentProposePlanOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", fmt.Sprintf("invalid target_path_glob %q", g), nil)
		}
	}
	for _, ch := range in.PlannedChanges {
		if ch.Order < 1 || strings.TrimSpace(ch.Title) == "" || len(ch.Title) > 200 || len(ch.Rationale) > 2000 || len(ch.Files) == 0 {
			return nil, IntentProposePlanOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "invalid planned_changes entry", nil)
		}
		for _, f := range ch.Files {
			if _, err := auth.NormalizeRepoPath(f); err != nil {
				return nil, IntentProposePlanOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", fmt.Sprintf("invalid planned file path %q: %v", f, err), nil)
			}
		}
	}

	claims, repo, rpcErr := s.requireFreshClaims(ctx, auth.ActionProposePlan, domain.ScopeWriteIntentPlan, "", in.IntentID, "", nil)
	if rpcErr != nil {
		return nil, IntentProposePlanOutput{}, rpcErr
	}

	intent, err := s.store.GetIntentByID(ctx, in.IntentID)
	if err != nil {
		return nil, IntentProposePlanOutput{}, mapDomainErr(err)
	}
	if intent.RepoID != repo.ID {
		s.recordCrossRepoDeny(ctx, claims, intent.RepoID)
		return nil, IntentProposePlanOutput{}, newMCPError(CodeForbiddenCrossRepo, "FORBIDDEN_CROSS_REPO",
			"intent does not belong to bound repository", nil)
	}
	if intent.Status != domain.IntentDraft && intent.Status != domain.IntentPlanPending {
		return nil, IntentProposePlanOutput{}, newMCPError(CodeConflict, "INVALID_STATE_TRANSITION",
			fmt.Sprintf("cannot propose plan while intent status is %s", intent.Status), nil)
	}

	structuredBytes, err := json.Marshal(in)
	if err != nil {
		return nil, IntentProposePlanOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", err.Error(), nil)
	}
	sum := sha256.Sum256(structuredBytes)
	digestHex := hex.EncodeToString(sum[:])
	now := domain.FormatUTC(s.clock())
	agentID := claims.AgentIdentityID

	intent.Status = domain.IntentPlanPending
	intent.PlanMarkdown = buildPlanMarkdown(in)
	intent.PlanStructuredJSON = string(structuredBytes)
	intent.PlanDigestSHA256 = &digestHex
	if agentID != "" {
		intent.PlanProposedByAgentID = &agentID
	}
	intent.PlanProposedAt = &now
	intent.UpdatedAt = now

	if err := s.store.UpdateIntent(ctx, intent); err != nil {
		return nil, IntentProposePlanOutput{}, mapDomainErr(err)
	}

	auditMeta, _ := json.Marshal(map[string]any{
		"plan_version":      intent.PlanVersion,
		"plan_digest_sha256": digestHex,
		"target_path_globs": in.TargetPathGlobs,
	})
	_ = s.store.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:                domain.MustNewID(),
		RepoID:            &repo.ID,
		ActorUserID:       &claims.OperatorID,
		ActorAgentID:      optionalStrPtr(claims.AgentIdentityID),
		CapabilityTokenID: optionalStrPtr(claims.TokenID),
		EventType:         "intent.plan_proposed",
		Severity:          domain.AuditSeverityInfo,
		ResourceType:      "intent",
		ResourceID:        &intent.ID,
		Outcome:           domain.AuditOutcomeSucceeded,
		ClientIP:          optionalStrPtr(clientIPFromCtx(ctx)),
		RequestID:         optionalStrPtr(auth.RequestIDFromContext(ctx)),
		MetadataJSON:      string(auditMeta),
		CreatedAt:         now,
	})

	return nil, IntentProposePlanOutput{
		IntentID:      intent.ID,
		Status:        string(domain.IntentPlanPending),
		PlanVersion:   intent.PlanVersion,
		HITLReviewURL: s.hitlPlanURL(repo, intent.ID),
		NextAction:    "wait_for_human_plan_approval",
	}, nil
}

func buildPlanMarkdown(in IntentProposePlanInput) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(in.Summary))
	b.WriteString("\n\n### Planned Changes\n")
	for _, ch := range in.PlannedChanges {
		fmt.Fprintf(&b, "%d. **%s**: %s (%s)\n", ch.Order, strings.TrimSpace(ch.Title), strings.TrimSpace(ch.Rationale), strings.Join(ch.Files, ", "))
	}
	b.WriteString("\n### Target Path Globs\n")
	for _, g := range in.TargetPathGlobs {
		fmt.Fprintf(&b, "- `%s`\n", g)
	}
	b.WriteString("\n### Test Strategy\n")
	for _, cmd := range in.TestStrategy.Commands {
		fmt.Fprintf(&b, "- `%s`\n", cmd)
	}
	return b.String()
}

// --- Tool 3: repo_map_get ---

type RepoMapGetInput struct {
	Ref         *string  `json:"ref,omitempty" jsonschema:"Target snapshot ref: trunk, jj_change_id:<id>, or commit:<sha>"`
	FocusPaths  []string `json:"focus_paths,omitempty" jsonschema:"Up to 20 preferred path prefixes for PageRank personalization"`
	SymbolHints []string `json:"symbol_hints,omitempty" jsonschema:"Up to 20 symbol name hints for PageRank weighting"`
	MaxTokens   *int     `json:"max_tokens,omitempty" jsonschema:"Token budget clamped to [256, 2048], defaulting to 1500"`
}

func (s *Service) toolRepoMapGet(ctx context.Context, _ *sdkmcp.CallToolRequest, in RepoMapGetInput) (*sdkmcp.CallToolResult, RepoMapResult, error) {
	if len(in.FocusPaths) > 20 {
		return nil, RepoMapResult{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "focus_paths cannot exceed 20 items", nil)
	}
	if len(in.SymbolHints) > 20 {
		return nil, RepoMapResult{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "symbol_hints cannot exceed 20 items", nil)
	}
	_, repo, rpcErr := s.requireFreshClaims(ctx, auth.ActionReadRepo, domain.ScopeReadRepo, "", "", "", nil)
	if rpcErr != nil {
		return nil, RepoMapResult{}, rpcErr
	}
	if s.context == nil {
		return nil, RepoMapResult{}, newMCPError(CodeInvalidParams, "CONTEXT_UNAVAILABLE", "repomap provider not configured", nil)
	}

	ref := "trunk"
	if in.Ref != nil && strings.TrimSpace(*in.Ref) != "" {
		ref = strings.TrimSpace(*in.Ref)
	}
	if len(ref) > 256 || strings.HasPrefix(ref, "-") {
		return nil, RepoMapResult{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", fmt.Sprintf("invalid ref %q", ref), nil)
	}

	maxTok := s.cfg.RepoMapMaxTokens
	if in.MaxTokens != nil {
		maxTok = *in.MaxTokens
	}
	maxTok = clampInt(maxTok, config.MinRepoMapMaxTokens, config.MaxRepoMapMaxTokens)

	policy, err := repo.Policy()
	if err != nil {
		return nil, RepoMapResult{}, mapDomainErr(err)
	}

	res, err := s.context.GetRepoMap(ctx, RepoMapRequest{
		RepoID:            repo.ID,
		Ref:               ref,
		FocusPaths:        in.FocusPaths,
		SymbolHints:       in.SymbolHints,
		MaxTokens:         maxTok,
		ReadDenyPathGlobs: policy.ReadDenyPathGlobs,
	})
	if err != nil {
		return nil, RepoMapResult{}, mapDomainErr(err)
	}
	filterRepoMapResultDenied(res, policy.ReadDenyPathGlobs)
	if res.Entries == nil {
		res.Entries = []RepoMapFileEntry{}
	}
	for i := range res.Entries {
		if res.Entries[i].Symbols == nil {
			res.Entries[i].Symbols = []RepoMapSymbol{}
		}
	}
	return nil, *res, nil
}

// --- Tool 4: code_search_lexical ---

type CodeSearchLexicalInput struct {
	Query         string   `json:"query" jsonschema:"Literal query string or linear RE2 regex pattern (1-256 chars)"`
	IsRegex       *bool    `json:"is_regex,omitempty" jsonschema:"Interpret query as a RE2 regular expression"`
	CaseSensitive *bool    `json:"case_sensitive,omitempty" jsonschema:"Case-sensitive matching (default true)"`
	Ref           *string  `json:"ref,omitempty" jsonschema:"Target snapshot ref: trunk, jj_change_id:<id>, or commit:<sha>"`
	PathGlobs     []string `json:"path_globs,omitempty" jsonschema:"Optional path globs limiting search scope (max 16)"`
	MaxResults    *int     `json:"max_results,omitempty" jsonschema:"Maximum matches to return (1-50, default 25)"`
	MaxTokens     *int     `json:"max_tokens,omitempty" jsonschema:"Output token cap (256-4096, default 2048)"`
}

func (s *Service) toolCodeSearchLexical(ctx context.Context, _ *sdkmcp.CallToolRequest, in CodeSearchLexicalInput) (*sdkmcp.CallToolResult, LexicalSearchResult, error) {
	if len(in.Query) == 0 || len(in.Query) > 256 {
		return nil, LexicalSearchResult{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "query must be 1-256 bytes", nil)
	}
	if len(in.PathGlobs) > 16 {
		return nil, LexicalSearchResult{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "path_globs cannot exceed 16 items", nil)
	}
	isRegex := in.IsRegex != nil && *in.IsRegex
	if isRegex {
		if _, err := regexp.Compile(in.Query); err != nil {
			return nil, LexicalSearchResult{}, newMCPError(CodeInvalidParams, "INVALID_REGEX", fmt.Sprintf("invalid RE2 regex: %v", err), nil)
		}
	}

	_, repo, rpcErr := s.requireFreshClaims(ctx, auth.ActionReadRepo, domain.ScopeReadRepo, "", "", "", nil)
	if rpcErr != nil {
		return nil, LexicalSearchResult{}, rpcErr
	}
	if s.context == nil {
		return nil, LexicalSearchResult{}, newMCPError(CodeInvalidParams, "CONTEXT_UNAVAILABLE", "lexical search provider not configured", nil)
	}

	caseSensitive := true
	if in.CaseSensitive != nil {
		caseSensitive = *in.CaseSensitive
	}
	ref := "trunk"
	if in.Ref != nil && strings.TrimSpace(*in.Ref) != "" {
		ref = strings.TrimSpace(*in.Ref)
	}
	if len(ref) > 256 || strings.HasPrefix(ref, "-") {
		return nil, LexicalSearchResult{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", fmt.Sprintf("invalid ref %q", ref), nil)
	}

	maxResults := 25
	if in.MaxResults != nil {
		maxResults = *in.MaxResults
	}
	maxResults = clampInt(maxResults, 1, 50)

	maxTokens := 2048
	if in.MaxTokens != nil {
		maxTokens = *in.MaxTokens
	}
	maxTokens = clampInt(maxTokens, 256, 4096)

	policy, err := repo.Policy()
	if err != nil {
		return nil, LexicalSearchResult{}, mapDomainErr(err)
	}

	res, err := s.context.SearchLexical(ctx, LexicalSearchRequest{
		RepoID:            repo.ID,
		Query:             in.Query,
		IsRegex:           isRegex,
		CaseSensitive:     caseSensitive,
		Ref:               ref,
		PathGlobs:         in.PathGlobs,
		ReadDenyPathGlobs: policy.ReadDenyPathGlobs,
		MaxResults:        maxResults,
		MaxTokens:         maxTokens,
	})
	if err != nil {
		return nil, LexicalSearchResult{}, mapDomainErr(err)
	}
	filterLexicalResultDenied(res, policy.ReadDenyPathGlobs)
	if res.Matches == nil {
		res.Matches = []LexicalMatch{}
	}
	return nil, *res, nil
}

// --- Tool 5: change_stack_get ---

type ChangeStackGetInput struct {
	StackID          *string `json:"stack_id,omitempty" jsonschema:"Optional UUIDv7 ChangeStack ID"`
	IntentID         *string `json:"intent_id,omitempty" jsonschema:"Optional UUIDv7 Intent ID to filter stacks"`
	IncludeFileStats *bool   `json:"include_file_stats,omitempty" jsonschema:"Include touched file paths for each Change"`
}

type ChangeStackNodeView struct {
	ChangeID                 string                     `json:"change_id"`
	JJChangeID               string                     `json:"jj_change_id"`
	ParentJJChangeIDs        []string                   `json:"parent_jj_change_ids"`
	Position                 int                        `json:"position"`
	Title                    string                     `json:"title"`
	ConflictState            domain.ConflictState       `json:"conflict_state"`
	ReviewState              domain.ReviewState         `json:"review_state"`
	LatestRevisionID         string                     `json:"latest_revision_id"`
	LatestTreeSHA            string                     `json:"latest_tree_sha"`
	LatestVerificationStatus *domain.VerificationStatus `json:"latest_verification_status"`
	TouchedPaths             []string                   `json:"touched_paths"`
}

type ChangeStackView struct {
	StackID          string                `json:"stack_id"`
	IntentID         *string               `json:"intent_id"`
	Title            string                `json:"title"`
	Status           domain.StackStatus    `json:"status"`
	TargetBranch     string                `json:"target_branch"`
	NeedsRebase      bool                  `json:"needs_rebase"`
	BehindTrunkCount int                   `json:"behind_trunk_count"`
	IsSelected       bool                  `json:"is_selected"`
	Rank             *int                  `json:"rank"`
	Changes          []ChangeStackNodeView `json:"changes"`
}

type ChangeStackGetOutput struct {
	Stacks []ChangeStackView `json:"stacks"`
}

func (s *Service) toolChangeStackGet(ctx context.Context, _ *sdkmcp.CallToolRequest, in ChangeStackGetInput) (*sdkmcp.CallToolResult, ChangeStackGetOutput, error) {
	claims, repo, rpcErr := s.requireFreshClaims(ctx, auth.ActionReadRepo, domain.ScopeReadRepo, "", "", "", nil)
	if rpcErr != nil {
		return nil, ChangeStackGetOutput{}, rpcErr
	}

	var stacks []domain.ChangeStack
	switch {
	case in.StackID != nil && strings.TrimSpace(*in.StackID) != "":
		stackID := strings.TrimSpace(*in.StackID)
		if !domain.ValidateUUIDv7(stackID) {
			return nil, ChangeStackGetOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "invalid stack_id", nil)
		}
		st, err := s.store.GetStackByID(ctx, stackID)
		if err != nil {
			return nil, ChangeStackGetOutput{}, mapDomainErr(err)
		}
		if st.RepoID != repo.ID {
			s.recordCrossRepoDeny(ctx, claims, st.RepoID)
			return nil, ChangeStackGetOutput{}, newMCPError(CodeForbiddenCrossRepo, "FORBIDDEN_CROSS_REPO",
				"stack belongs to another repository", nil)
		}
		stacks = []domain.ChangeStack{*st}

	case in.IntentID != nil && strings.TrimSpace(*in.IntentID) != "":
		intentID := strings.TrimSpace(*in.IntentID)
		if !domain.ValidateUUIDv7(intentID) {
			return nil, ChangeStackGetOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "invalid intent_id", nil)
		}
		intent, err := s.store.GetIntentByID(ctx, intentID)
		if err != nil {
			return nil, ChangeStackGetOutput{}, mapDomainErr(err)
		}
		if intent.RepoID != repo.ID {
			s.recordCrossRepoDeny(ctx, claims, intent.RepoID)
			return nil, ChangeStackGetOutput{}, newMCPError(CodeForbiddenCrossRepo, "FORBIDDEN_CROSS_REPO",
				"intent belongs to another repository", nil)
		}
		list, err := s.store.ListStacksByIntent(ctx, intent.ID)
		if err != nil {
			return nil, ChangeStackGetOutput{}, mapDomainErr(err)
		}
		stacks = list

	case claims.IntentID != nil && strings.TrimSpace(*claims.IntentID) != "":
		list, err := s.store.ListStacksByIntent(ctx, strings.TrimSpace(*claims.IntentID))
		if err != nil {
			return nil, ChangeStackGetOutput{}, mapDomainErr(err)
		}
		stacks = list

	default:
		list, _, err := s.store.ListStacksByRepo(ctx, repo.ID, nil, "", 50)
		if err != nil {
			return nil, ChangeStackGetOutput{}, mapDomainErr(err)
		}
		stacks = list
	}

	includeFiles := true
	if in.IncludeFileStats != nil {
		includeFiles = *in.IncludeFileStats
	}

	rebaseByStack := make(map[string]jjengine.StackRebaseStatus)
	if statuses, err := s.engine.ComputeStackRebaseStatus(ctx, repo.ID); err == nil {
		for _, st := range statuses {
			rebaseByStack[st.StackID] = st
		}
	}

	views := make([]ChangeStackView, 0, len(stacks))
	for i := range stacks {
		v, err := s.buildStackView(ctx, repo.ID, &stacks[i], includeFiles, rebaseByStack)
		if err != nil {
			return nil, ChangeStackGetOutput{}, mapDomainErr(err)
		}
		views = append(views, v)
	}
	return nil, ChangeStackGetOutput{Stacks: views}, nil
}

func (s *Service) buildStackView(
	ctx context.Context,
	repoID string,
	stack *domain.ChangeStack,
	includeFiles bool,
	rebaseByStack map[string]jjengine.StackRebaseStatus,
) (ChangeStackView, error) {
	if rebaseByStack == nil {
		rebaseByStack = make(map[string]jjengine.StackRebaseStatus)
		if statuses, err := s.engine.ComputeStackRebaseStatus(ctx, repoID); err == nil {
			for _, st := range statuses {
				rebaseByStack[st.StackID] = st
			}
		}
	}

	changes, err := s.store.ListChangesByStack(ctx, stack.ID)
	if err != nil {
		return ChangeStackView{}, err
	}
	idToJJ := make(map[string]string, len(changes))
	for _, ch := range changes {
		idToJJ[ch.ID] = ch.JJChangeID
	}

	nodes := make([]ChangeStackNodeView, 0, len(changes))
	for _, ch := range changes {
		parents := []string{}
		if ch.ParentChangeID != nil {
			if pJJ, ok := idToJJ[*ch.ParentChangeID]; ok {
				parents = []string{pJJ}
			}
		}

		revID := ""
		if ch.CurrentRevisionID != nil {
			revID = *ch.CurrentRevisionID
		}
		touched := []string{}
		if includeFiles && revID != "" {
			if rev, revErr := s.store.GetChangeRevisionByID(ctx, revID); revErr == nil && rev != nil && len(rev.TouchedPaths) > 0 {
				touched = rev.TouchedPaths
			}
		}

		var verifStatus *domain.VerificationStatus
		if bundles, bErr := s.store.ListVerificationBundlesByChange(ctx, ch.ID); bErr == nil && len(bundles) > 0 {
			st := bundles[0].Status
			verifStatus = &st
		} else if !errors.Is(bErr, domain.ErrNotFound) && bErr == nil && ch.LatestVerificationStatus != "" {
			// Only expose non-null status when a bundle exists; empty list leaves nil cleanly.
		}

		nodes = append(nodes, ChangeStackNodeView{
			ChangeID:                 ch.ID,
			JJChangeID:               ch.JJChangeID,
			ParentJJChangeIDs:        parents,
			Position:                 ch.Position,
			Title:                    ch.Title,
			ConflictState:            ch.ConflictState,
			ReviewState:              ch.ReviewState,
			LatestRevisionID:         revID,
			LatestTreeSHA:            ch.CurrentTreeSHA,
			LatestVerificationStatus: verifStatus,
			TouchedPaths:             touched,
		})
	}

	rb := rebaseByStack[stack.ID]
	return ChangeStackView{
		StackID:          stack.ID,
		IntentID:         stack.IntentID,
		Title:            stack.Title,
		Status:           stack.Status,
		TargetBranch:     stack.TargetBranch,
		NeedsRebase:      rb.NeedsRebase,
		BehindTrunkCount: rb.BehindTrunkCount,
		IsSelected:       stack.IsSelected,
		Rank:             stack.Rank,
		Changes:          nodes,
	}, nil
}

// --- Tool 11: file_read ---

type FileReadInput struct {
	Path     string  `json:"path" jsonschema:"Repository-relative POSIX file path to read"`
	Ref      *string `json:"ref,omitempty" jsonschema:"Optional snapshot ref: trunk, jj_change_id:<id>, commit:<sha>, or branch (default trunk)"`
	MaxBytes *int    `json:"max_bytes,omitempty" jsonschema:"Maximum bytes to read (1-524288, default 65536)"`
}

type FileReadOutput struct {
	Path            string    `json:"path"`
	Ref             string    `json:"ref"`
	TreeSHA         string    `json:"tree_sha"`
	BlobSHA         string    `json:"blob_sha"`
	SizeBytes       int64     `json:"size_bytes"`
	IsBinary        bool      `json:"is_binary"`
	Content         string    `json:"content"`
	Truncated       bool      `json:"truncated"`
	EstimatedTokens int       `json:"estimated_tokens"`
	TrustTier       TrustTier `json:"trust_tier"`
}

func (s *Service) toolFileRead(ctx context.Context, _ *sdkmcp.CallToolRequest, in FileReadInput) (*sdkmcp.CallToolResult, FileReadOutput, error) {
	cleanPath, err := repomap.ValidateSafeRepoPath(in.Path)
	if err != nil {
		return nil, FileReadOutput{}, newMCPError(CodePathScopeDenied, "PATH_SCOPE_DENIED", err.Error(), nil)
	}

	ref := "trunk"
	if in.Ref != nil && strings.TrimSpace(*in.Ref) != "" {
		ref = strings.TrimSpace(*in.Ref)
	}
	if len(ref) > 256 || strings.HasPrefix(ref, "-") || strings.ContainsAny(ref, "\x00\r\n") {
		return nil, FileReadOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", fmt.Sprintf("invalid ref %q", ref), nil)
	}

	maxBytes := repomap.DefaultMaxFileReadBytes
	if in.MaxBytes != nil {
		if *in.MaxBytes <= 0 {
			return nil, FileReadOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "max_bytes must be positive", nil)
		}
		maxBytes = clampInt(*in.MaxBytes, 1, int(repomap.MaxSourceFileBytes))
	}

	claims, repo, rpcErr := s.requireFreshClaims(ctx, auth.ActionReadRepo, domain.ScopeReadRepo, "", "", "", nil)
	if rpcErr != nil {
		return nil, FileReadOutput{}, rpcErr
	}
	policy, err := repo.Policy()
	if err != nil {
		return nil, FileReadOutput{}, mapDomainErr(err)
	}
	if repomap.IsReadPathDenied(cleanPath, policy.ReadDenyPathGlobs) {
		return nil, FileReadOutput{}, newMCPError(CodePathScopeDenied, "PATH_SCOPE_DENIED",
			fmt.Sprintf("path %q is blocked by repository read_deny_path_globs", cleanPath), nil)
	}

	var fileRes *FileContentResult
	if s.files != nil {
		fileRes, err = s.files.ReadFileContent(ctx, FileContentRequest{
			RepoID:            repo.ID,
			Ref:               ref,
			Path:              cleanPath,
			ReadDenyPathGlobs: policy.ReadDenyPathGlobs,
			MaxBytes:          maxBytes,
		})
	} else if fp, ok := s.context.(FileContentProvider); ok {
		fileRes, err = fp.ReadFileContent(ctx, FileContentRequest{
			RepoID:            repo.ID,
			Ref:               ref,
			Path:              cleanPath,
			ReadDenyPathGlobs: policy.ReadDenyPathGlobs,
			MaxBytes:          maxBytes,
		})
	} else {
		fileRes, err = s.readRepoFileDirect(ctx, repo, ref, cleanPath, policy.ReadDenyPathGlobs, maxBytes)
	}
	if err != nil {
		return nil, FileReadOutput{}, mapDomainErr(err)
	}

	tier := fileRes.TrustTier
	if tier == "" {
		tier = TrustTierTrustedLocal
	}
	if tier == TrustTierUntrustedExternal {
		if taintErr := s.taintOnUntrustedRead(ctx, claims, "read_untrusted:file:"+cleanPath); taintErr != nil {
			return nil, FileReadOutput{}, mapDomainErr(taintErr)
		}
	}

	return nil, FileReadOutput{
		Path:            fileRes.Path,
		Ref:             fileRes.Ref,
		TreeSHA:         fileRes.TreeSHA,
		BlobSHA:         fileRes.BlobSHA,
		SizeBytes:       fileRes.SizeBytes,
		IsBinary:        fileRes.IsBinary,
		Content:         fileRes.Content,
		Truncated:       fileRes.Truncated,
		EstimatedTokens: estimateTokens(fileRes.Content),
		TrustTier:       tier,
	}, nil
}

func (s *Service) readRepoFileDirect(ctx context.Context, repo *domain.Repository, ref, cleanPath string, denyGlobs []string, maxBytes int) (*FileContentResult, error) {
	taintedRef := strings.HasPrefix(ref, "refs/mirrors/")
	gitRef := ref
	if strings.HasPrefix(ref, "jj_change_id:") {
		jjID := strings.TrimPrefix(ref, "jj_change_id:")
		if !domain.ValidateJJChangeID(jjID) {
			return nil, fmt.Errorf("%w: invalid jj_change_id %q", domain.ErrInvalidInput, jjID)
		}
		ch, err := s.store.GetChangeByJJID(ctx, repo.ID, jjID)
		if err != nil {
			return nil, err
		}
		if ch.CurrentCommitSHA == "" {
			return nil, fmt.Errorf("%w: change %s has no commit", domain.ErrNotFound, jjID)
		}
		if ch.TaintedOrigin {
			taintedRef = true
		}
		gitRef = ch.CurrentCommitSHA
	} else if ref == "" || ref == "trunk" {
		if repo.DefaultBranch != "" {
			gitRef = "refs/heads/" + repo.DefaultBranch
		} else {
			gitRef = "refs/heads/main"
		}
	}

	gitDir := filepath.Join(s.cfg.ReposDir(), repo.ID, "repo.git")
	res, err := repomap.ReadFileContent(ctx, gitDir, gitRef, cleanPath, denyGlobs, maxBytes)
	if err != nil {
		return nil, err
	}
	tier := TrustTierTrustedLocal
	if taintedRef || res.TrustTier == repomap.TrustTierUntrustedExternal {
		tier = TrustTierUntrustedExternal
	}
	return &FileContentResult{
		Path:      res.Path,
		Ref:       ref,
		TreeSHA:   res.TreeSHA,
		BlobSHA:   res.BlobSHA,
		SizeBytes: res.SizeBytes,
		IsBinary:  res.IsBinary,
		Content:   res.Content,
		Truncated: res.Truncated,
		TrustTier: tier,
	}, nil
}

// --- Tool 12: codeowners_get ---

type CodeOwnersGetInput struct {
	Paths []string `json:"paths" jsonschema:"Repository-relative file paths to resolve CODEOWNERS for (1-100 paths)"`
	Ref   *string  `json:"ref,omitempty" jsonschema:"Optional snapshot ref (default trunk)"`
}

type CodeOwnersGetOutput struct {
	SourcePath     string              `json:"source_path"`
	Found          bool                `json:"found"`
	PathOwners     map[string][]string `json:"path_owners"`
	RequiredOwners []string            `json:"required_owners"`
}

func (s *Service) toolCodeOwnersGet(ctx context.Context, _ *sdkmcp.CallToolRequest, in CodeOwnersGetInput) (*sdkmcp.CallToolResult, CodeOwnersGetOutput, error) {
	if len(in.Paths) == 0 || len(in.Paths) > 100 {
		return nil, CodeOwnersGetOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "paths must contain 1-100 repository paths", nil)
	}
	normPaths := make([]string, 0, len(in.Paths))
	for _, raw := range in.Paths {
		norm, err := auth.NormalizeRepoPath(raw)
		if err != nil {
			return nil, CodeOwnersGetOutput{}, newMCPError(CodePathScopeDenied, "PATH_SCOPE_DENIED", fmt.Sprintf("invalid path %q: %v", raw, err), nil)
		}
		normPaths = append(normPaths, norm)
	}

	ref := "trunk"
	if in.Ref != nil && strings.TrimSpace(*in.Ref) != "" {
		ref = strings.TrimSpace(*in.Ref)
	}
	if len(ref) > 256 || strings.HasPrefix(ref, "-") || strings.ContainsAny(ref, "\x00\r\n") {
		return nil, CodeOwnersGetOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", fmt.Sprintf("invalid ref %q", ref), nil)
	}

	_, repo, rpcErr := s.requireFreshClaims(ctx, auth.ActionReadRepo, domain.ScopeReadRepo, "", "", "", nil)
	if rpcErr != nil {
		return nil, CodeOwnersGetOutput{}, rpcErr
	}
	if s.codeOwners == nil {
		return nil, CodeOwnersGetOutput{}, newMCPError(CodeInvalidParams, "CODEOWNERS_UNAVAILABLE", "codeowners provider not configured", nil)
	}

	res, err := s.codeOwners.MatchCodeOwners(ctx, repo, ref, normPaths)
	if err != nil {
		return nil, CodeOwnersGetOutput{}, mapDomainErr(err)
	}
	pathOwners := res.PathOwners
	if pathOwners == nil {
		pathOwners = map[string][]string{}
	}
	return nil, CodeOwnersGetOutput{
		SourcePath:     res.SourcePath,
		Found:          res.Found,
		PathOwners:     pathOwners,
		RequiredOwners: nonNilSlice(res.RequiredOwners),
	}, nil
}

// --- Tool 13: repo_memory_get ---

type RepoMemoryGetInput struct {
	Key      *string `json:"key,omitempty" jsonschema:"Optional specific memory key to fetch; omit to list entries"`
	Category *string `json:"category,omitempty" jsonschema:"Optional category filter when listing repository memory"`
}

type RepoMemoryGetOutput struct {
	RepoID  string                   `json:"repo_id"`
	Entries []domain.RepoMemoryEntry `json:"entries"`
	Count   int                      `json:"count"`
}

func (s *Service) toolRepoMemoryGet(ctx context.Context, _ *sdkmcp.CallToolRequest, in RepoMemoryGetInput) (*sdkmcp.CallToolResult, RepoMemoryGetOutput, error) {
	_, repo, rpcErr := s.requireFreshClaims(ctx, auth.ActionReadRepo, domain.ScopeReadRepo, "", "", "", nil)
	if rpcErr != nil {
		return nil, RepoMemoryGetOutput{}, rpcErr
	}
	memStore, ok := s.store.(domain.RepoMemoryStore)
	if !ok {
		return nil, RepoMemoryGetOutput{}, newMCPError(CodeInvalidParams, "MEMORY_UNAVAILABLE", "repository memory store not configured", nil)
	}
	memSvc := repomap.NewMemoryService(memStore)

	if in.Key != nil && strings.TrimSpace(*in.Key) != "" {
		entry, err := memSvc.GetMemory(ctx, repo.ID, strings.TrimSpace(*in.Key))
		if err != nil {
			return nil, RepoMemoryGetOutput{}, mapDomainErr(err)
		}
		return nil, RepoMemoryGetOutput{
			RepoID:  repo.ID,
			Entries: []domain.RepoMemoryEntry{*entry},
			Count:   1,
		}, nil
	}

	category := ""
	if in.Category != nil {
		category = strings.TrimSpace(*in.Category)
	}
	entries, err := memSvc.ListMemory(ctx, repo.ID, category)
	if err != nil {
		return nil, RepoMemoryGetOutput{}, mapDomainErr(err)
	}
	return nil, RepoMemoryGetOutput{
		RepoID:  repo.ID,
		Entries: entries,
		Count:   len(entries),
	}, nil
}

func filterRepoMapResultDenied(res *RepoMapResult, denyGlobs []string) {
	if res == nil || len(denyGlobs) == 0 || len(res.Entries) == 0 {
		return
	}
	kept := make([]RepoMapFileEntry, 0, len(res.Entries))
	removed := false
	for _, entry := range res.Entries {
		if repomap.IsReadPathDenied(entry.Path, denyGlobs) {
			removed = true
			continue
		}
		kept = append(kept, entry)
	}
	if !removed {
		return
	}
	res.Entries = kept
	var buf strings.Builder
	for _, entry := range kept {
		fmt.Fprintf(&buf, "%s (%s):\n", entry.Path, entry.Language)
		for _, sym := range entry.Symbols {
			if sym.Signature != "" {
				fmt.Fprintf(&buf, "  %s # L%d\n", sym.Signature, sym.Line)
			} else {
				fmt.Fprintf(&buf, "  %s %s # L%d\n", sym.Kind, sym.Name, sym.Line)
			}
		}
	}
	res.RepoMapText = strings.TrimRight(buf.String(), "\n")
	res.EstimatedTokens = estimateTokens(res.RepoMapText)
}

func filterLexicalResultDenied(res *LexicalSearchResult, denyGlobs []string) {
	if res == nil || len(denyGlobs) == 0 || len(res.Matches) == 0 {
		return
	}
	kept := make([]LexicalMatch, 0, len(res.Matches))
	removed := 0
	for _, m := range res.Matches {
		if repomap.IsReadPathDenied(m.Path, denyGlobs) {
			removed++
			continue
		}
		kept = append(kept, m)
	}
	if removed == 0 {
		return
	}
	res.Matches = kept
	if res.TotalMatchesEstimate >= removed {
		res.TotalMatchesEstimate -= removed
	} else {
		res.TotalMatchesEstimate = len(kept)
	}
}

func optionalStrPtr(s string) *string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return &s
}
