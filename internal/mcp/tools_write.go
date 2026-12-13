package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/context/repomap"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/vcs/jjengine"
)

var (
	otelTraceIDPattern    = regexp.MustCompile(`^[a-f0-9]{32}$`)
	otelRootSpanIDPattern = regexp.MustCompile(`^[a-f0-9]{16}$`)
)

func (s *Service) registerWriteTools(srv *sdkmcp.Server) {
	sdkmcp.AddTool(srv, &sdkmcp.Tool{
		Name:        "change_apply_patch",
		Title:       "Apply Patch or File Operations to a Change",
		Description: "Creates or updates a ChangeRevision via jjengine under Plan Gate, taint isolation, and path_globs enforcement.",
		Annotations: &sdkmcp.ToolAnnotations{
			Title:           "Apply Patch to Change",
			ReadOnlyHint:    false,
			DestructiveHint: boolPtr(false),
			IdempotentHint:  false,
			OpenWorldHint:   boolPtr(false),
		},
	}, s.toolChangeApplyPatch)

	sdkmcp.AddTool(srv, &sdkmcp.Tool{
		Name:        "change_submit",
		Title:       "Submit Changes for Human Review",
		Description: "Transitions target Changes inside a ChangeStack to pending review (agents can never self-approve) and optionally triggers verification.",
		Annotations: &sdkmcp.ToolAnnotations{
			Title:           "Submit Changes",
			ReadOnlyHint:    false,
			DestructiveHint: boolPtr(false),
			IdempotentHint:  true,
			OpenWorldHint:   boolPtr(false),
		},
	}, s.toolChangeSubmit)

	sdkmcp.AddTool(srv, &sdkmcp.Tool{
		Name:        "agent_run_report",
		Title:       "Report OTel GenAI & Agent Trace Run",
		Description: "Records OTel GenAI token usage, Agent Trace v0.1.0 line attribution, and optional OTLP trajectory blobs while enforcing token budgets.",
		Annotations: &sdkmcp.ToolAnnotations{
			Title:           "Report Agent Run",
			ReadOnlyHint:    false,
			DestructiveHint: boolPtr(false),
			IdempotentHint:  true,
			OpenWorldHint:   boolPtr(false),
		},
	}, s.toolAgentRunReport)

	sdkmcp.AddTool(srv, &sdkmcp.Tool{
		Name:        "verification_trigger",
		Title:       "Trigger Verification Sandbox",
		Description: "Triggers a debounced VerificationBundle run for a Change revision while enforcing taint egress isolation and quota.",
		Annotations: &sdkmcp.ToolAnnotations{
			Title:           "Trigger Verification",
			ReadOnlyHint:    false,
			DestructiveHint: boolPtr(false),
			IdempotentHint:  false,
			OpenWorldHint:   boolPtr(false),
		},
	}, s.toolVerificationTrigger)

	sdkmcp.AddTool(srv, &sdkmcp.Tool{
		Name:        "verification_get",
		Title:       "Get VerificationBundle Status & Tail Logs",
		Description: "Fetches a structured VerificationBundle with nullable pending fields and bounded stdout/stderr log tail excerpts.",
		Annotations: &sdkmcp.ToolAnnotations{
			Title:           "Get Verification",
			ReadOnlyHint:    true,
			DestructiveHint: boolPtr(false),
			IdempotentHint:  true,
			OpenWorldHint:   boolPtr(false),
		},
	}, s.toolVerificationGet)

	sdkmcp.AddTool(srv, &sdkmcp.Tool{
		Name:        "repo_memory_put",
		Title:       "Upsert Repository Persistent Memory Entry",
		Description: "Creates or updates a structured persistent repo_memory entry keyed by (repo_id, key); requires write scope and blocks quarantined tokens.",
		Annotations: &sdkmcp.ToolAnnotations{
			Title:           "Upsert Repo Memory",
			ReadOnlyHint:    false,
			DestructiveHint: boolPtr(false),
			IdempotentHint:  true,
			OpenWorldHint:   boolPtr(false),
		},
	}, s.toolRepoMemoryPut)
}

// --- Tool 6: change_apply_patch ---

type PatchFileOp struct {
	Op       string `json:"op" jsonschema:"Operation kind: upsert, delete, or rename"`
	Path     string `json:"path" jsonschema:"Target repository-relative file path"`
	FromPath string `json:"from_path,omitempty" jsonschema:"Source path when op is rename"`
	Content  string `json:"content,omitempty" jsonschema:"Full file contents when op is upsert"`
}

type ChangeApplyPatchInput struct {
	IntentID               string        `json:"intent_id" jsonschema:"UUIDv7 Intent governing this mutation"`
	StackID                *string       `json:"stack_id,omitempty" jsonschema:"Existing ChangeStack UUIDv7; omit to create a new stack"`
	TargetJJChangeID       *string       `json:"target_jj_change_id,omitempty" jsonschema:"Existing jj_change_id to amend; omit to create a new child node"`
	ParentJJChangeID       *string       `json:"parent_jj_change_id,omitempty" jsonschema:"Parent jj_change_id when appending a new child Change"`
	InsertAfter            *string       `json:"insert_after,omitempty" jsonschema:"Optional jj_change_id after which to insert a new Change in the stack"`
	InsertBefore           *string       `json:"insert_before,omitempty" jsonschema:"Optional jj_change_id before which to insert a new Change in the stack"`
	ExpectedBaseRevisionID *string       `json:"expected_base_revision_id,omitempty" jsonschema:"Optional optimistic concurrency check on revision_id"`
	Title                  *string       `json:"title,omitempty" jsonschema:"Commit/Change summary title (max 200 chars)"`
	Description            *string       `json:"description,omitempty" jsonschema:"Detailed change description (max 4000 chars)"`
	PatchMode              string        `json:"patch_mode" jsonschema:"Patch format: unified_diff or file_ops"`
	UnifiedDiff            *string       `json:"unified_diff,omitempty" jsonschema:"Git unified diff payload when patch_mode is unified_diff"`
	FileOps                []PatchFileOp `json:"file_ops,omitempty" jsonschema:"Structured file operations when patch_mode is file_ops"`
}

type ChangeApplyPatchOutput struct {
	StackID                    string               `json:"stack_id"`
	ChangeID                   string               `json:"change_id"`
	JJChangeID                 string               `json:"jj_change_id"`
	RevisionID                 string               `json:"revision_id"`
	RevisionNumber             int                  `json:"revision_number"`
	CommitSHA                  string               `json:"commit_sha"`
	TreeSHA                    string               `json:"tree_sha"`
	ConflictState              domain.ConflictState `json:"conflict_state"`
	RebasedDescendantChangeIDs []string             `json:"rebased_descendant_change_ids"`
	TaintedOrigin              bool                 `json:"tainted_origin"`
}

func (s *Service) toolChangeApplyPatch(ctx context.Context, _ *sdkmcp.CallToolRequest, in ChangeApplyPatchInput) (*sdkmcp.CallToolResult, ChangeApplyPatchOutput, error) {
	if !domain.ValidateUUIDv7(strings.TrimSpace(in.IntentID)) {
		return nil, ChangeApplyPatchOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "valid UUIDv7 intent_id is required", nil)
	}
	if in.Title != nil && len(*in.Title) > 200 {
		return nil, ChangeApplyPatchOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "title exceeds 200 characters", nil)
	}
	if in.Description != nil && len(*in.Description) > 4000 {
		return nil, ChangeApplyPatchOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "description exceeds 4000 characters", nil)
	}

	insertAfter := trimOptPtr(in.InsertAfter)
	insertBefore := trimOptPtr(in.InsertBefore)
	targetJJ := trimOptPtr(in.TargetJJChangeID)
	if insertAfter != nil && insertBefore != nil {
		return nil, ChangeApplyPatchOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "insert_after and insert_before cannot both be set", nil)
	}
	if targetJJ != nil && (insertAfter != nil || insertBefore != nil) {
		return nil, ChangeApplyPatchOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "target_jj_change_id cannot be combined with insert_after or insert_before", nil)
	}
	if insertAfter != nil && !domain.ValidateJJChangeID(*insertAfter) {
		return nil, ChangeApplyPatchOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", fmt.Sprintf("invalid insert_after jj_change_id %q", *insertAfter), nil)
	}
	if insertBefore != nil && !domain.ValidateJJChangeID(*insertBefore) {
		return nil, ChangeApplyPatchOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", fmt.Sprintf("invalid insert_before jj_change_id %q", *insertBefore), nil)
	}

	writePaths, engineOps, unifiedDiff, rpcErr := validateAndExtractPatchInputs(in)
	if rpcErr != nil {
		return nil, ChangeApplyPatchOutput{}, rpcErr
	}

	claims, repo, rpcErr := s.requireFreshClaims(ctx, auth.ActionWriteFiles, domain.ScopeWriteChanges, "", in.IntentID, "", writePaths)
	if rpcErr != nil {
		return nil, ChangeApplyPatchOutput{}, rpcErr
	}
	if quotaErr := s.enforceCostQuota(ctx, claims); quotaErr != nil {
		return nil, ChangeApplyPatchOutput{}, quotaErr
	}

	intent, err := s.store.GetIntentByID(ctx, in.IntentID)
	if err != nil {
		return nil, ChangeApplyPatchOutput{}, mapDomainErr(err)
	}
	if intent.RepoID != repo.ID {
		s.recordCrossRepoDeny(ctx, claims, intent.RepoID)
		return nil, ChangeApplyPatchOutput{}, newMCPError(CodeForbiddenCrossRepo, "FORBIDDEN_CROSS_REPO",
			"intent does not belong to bound repository", nil)
	}
	if intent.Status == domain.IntentCompleted || intent.Status == domain.IntentAbandoned {
		return nil, ChangeApplyPatchOutput{}, newMCPError(CodePlanApprovalRequired, "PLAN_APPROVAL_REQUIRED",
			fmt.Sprintf("intent status %s cannot accept new patches", intent.Status), nil)
	}

	if in.StackID != nil && strings.TrimSpace(*in.StackID) != "" {
		st, err := s.store.GetStackByID(ctx, strings.TrimSpace(*in.StackID))
		if err != nil {
			return nil, ChangeApplyPatchOutput{}, mapDomainErr(err)
		}
		if st.RepoID != repo.ID {
			s.recordCrossRepoDeny(ctx, claims, st.RepoID)
			return nil, ChangeApplyPatchOutput{}, newMCPError(CodeForbiddenCrossRepo, "FORBIDDEN_CROSS_REPO",
				"stack belongs to another repository", nil)
		}
	}

	title := "MCP patch change"
	if in.Title != nil && strings.TrimSpace(*in.Title) != "" {
		title = strings.TrimSpace(*in.Title)
	}
	desc := ""
	if in.Description != nil {
		desc = *in.Description
	}
	intentID := in.IntentID

	res, err := s.engine.ApplyPatch(ctx, jjengine.ApplyPatchRequest{
		RepoID:                 repo.ID,
		IntentID:               &intentID,
		StackID:                trimOptPtr(in.StackID),
		TargetJJChangeID:       targetJJ,
		ParentJJChangeID:       trimOptPtr(in.ParentJJChangeID),
		InsertAfterJJChangeID:  insertAfter,
		InsertBeforeJJChangeID: insertBefore,
		ExpectedBaseRevisionID: trimOptPtr(in.ExpectedBaseRevisionID),
		Title:                  title,
		Description:            desc,
		PatchMode:              in.PatchMode,
		UnifiedDiff:            unifiedDiff,
		FileOps:                engineOps,
		Claims:                 claims,
		OperatorID:             claims.OperatorID,
		AgentIdentityID:        optionalStrPtr(claims.AgentIdentityID),
		RequestID:              optionalStrPtr(auth.RequestIDFromContext(ctx)),
	})
	if err != nil {
		return nil, ChangeApplyPatchOutput{}, mapDomainErr(err)
	}

	// Automatically mark outdated review comments on amended/touched file paths.
	if wfStore, ok := s.store.(domain.ChangeWorkflowStore); ok && res.ChangeID != "" && len(writePaths) > 0 {
		_, _ = wfStore.MarkCommentsOutdatedForChange(ctx, res.ChangeID, writePaths)
	}

	return nil, ChangeApplyPatchOutput{
		StackID:                    res.StackID,
		ChangeID:                   res.ChangeID,
		JJChangeID:                 res.JJChangeID,
		RevisionID:                 res.RevisionID,
		RevisionNumber:             res.RevisionNo,
		CommitSHA:                  res.CommitSHA,
		TreeSHA:                    res.TreeSHA,
		ConflictState:              res.ConflictState,
		RebasedDescendantChangeIDs: nonNilSlice(res.RebasedDescendantChangeIDs),
		TaintedOrigin:              res.TaintedOrigin,
	}, nil
}

func validateAndExtractPatchInputs(in ChangeApplyPatchInput) ([]string, []jjengine.FileOp, string, *jsonrpc.Error) {
	seen := make(map[string]struct{})
	var paths []string
	addPath := func(raw string) error {
		norm, err := auth.NormalizeRepoPath(raw)
		if err != nil {
			return err
		}
		if _, exists := seen[norm]; !exists {
			seen[norm] = struct{}{}
			paths = append(paths, norm)
		}
		return nil
	}

	switch in.PatchMode {
	case "file_ops":
		if len(in.FileOps) == 0 || len(in.FileOps) > 50 {
			return nil, nil, "", newMCPError(CodeInvalidParams, "INVALID_PARAMS", "file_ops must contain 1-50 operations", nil)
		}
		ops := make([]jjengine.FileOp, 0, len(in.FileOps))
		for _, op := range in.FileOps {
			switch op.Op {
			case "upsert", "delete", "rename":
			default:
				return nil, nil, "", newMCPError(CodeInvalidParams, "INVALID_PARAMS", fmt.Sprintf("unsupported file_op %q", op.Op), nil)
			}
			if err := addPath(op.Path); err != nil {
				return nil, nil, "", newMCPError(CodePathScopeDenied, "PATH_SCOPE_DENIED", fmt.Sprintf("invalid path %q: %v", op.Path, err), nil)
			}
			normPath, _ := auth.NormalizeRepoPath(op.Path)
			var normFrom string
			if op.Op == "rename" {
				if strings.TrimSpace(op.FromPath) == "" {
					return nil, nil, "", newMCPError(CodeInvalidParams, "INVALID_PARAMS", "rename operation requires from_path", nil)
				}
				if err := addPath(op.FromPath); err != nil {
					return nil, nil, "", newMCPError(CodePathScopeDenied, "PATH_SCOPE_DENIED", fmt.Sprintf("invalid from_path %q: %v", op.FromPath, err), nil)
				}
				normFrom, _ = auth.NormalizeRepoPath(op.FromPath)
			}
			ops = append(ops, jjengine.FileOp{
				Op:       op.Op,
				Path:     normPath,
				FromPath: normFrom,
				Content:  op.Content,
			})
		}
		return paths, ops, "", nil

	case "unified_diff":
		if in.UnifiedDiff == nil || strings.TrimSpace(*in.UnifiedDiff) == "" {
			return nil, nil, "", newMCPError(CodeInvalidParams, "INVALID_PARAMS", "unified_diff payload is required", nil)
		}
		diffText := *in.UnifiedDiff
		if len(diffText) > 1048576 {
			return nil, nil, "", newMCPError(CodeInvalidParams, "INVALID_PARAMS", "unified_diff exceeds 1 MiB limit", nil)
		}
		extracted, err := extractUnifiedDiffPaths(diffText)
		if err != nil {
			return nil, nil, "", newMCPError(CodePathScopeDenied, "PATH_SCOPE_DENIED", err.Error(), nil)
		}
		for _, p := range extracted {
			if normErr := addPath(p); normErr != nil {
				return nil, nil, "", newMCPError(CodePathScopeDenied, "PATH_SCOPE_DENIED", normErr.Error(), nil)
			}
		}
		if len(paths) == 0 {
			return nil, nil, "", newMCPError(CodeInvalidParams, "INVALID_PARAMS", "unified_diff modified no recognizable paths", nil)
		}
		return paths, nil, diffText, nil

	default:
		return nil, nil, "", newMCPError(CodeInvalidParams, "INVALID_PARAMS", fmt.Sprintf("unsupported patch_mode %q", in.PatchMode), nil)
	}
}

func extractUnifiedDiffPaths(diffText string) ([]string, error) {
	var paths []string
	scanner := bufio.NewScanner(strings.NewReader(diffText))
	scanner.Buffer(make([]byte, 4096), 2*1024*1024)

	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.Contains(line, "mode 120000") || (strings.HasPrefix(line, "index ") && strings.HasSuffix(line, " 120000")):
			return nil, fmt.Errorf("%w: symlink mode 120000 is prohibited in MCP patches", domain.ErrPathDenied)
		case strings.HasPrefix(line, "diff --git "):
			rest := strings.TrimSpace(strings.TrimPrefix(line, "diff --git "))
			parts := strings.Fields(rest)
			if len(parts) >= 2 {
				p1 := strings.TrimPrefix(unquoteDiffToken(parts[0]), "a/")
				p2 := strings.TrimPrefix(unquoteDiffToken(parts[1]), "b/")
				if p1 != "" {
					paths = append(paths, p1)
				}
				if p2 != "" {
					paths = append(paths, p2)
				}
			}
		case strings.HasPrefix(line, "--- "):
			raw := unquoteDiffToken(strings.TrimSpace(strings.TrimPrefix(line, "--- ")))
			if raw != "" && raw != "/dev/null" {
				paths = append(paths, strings.TrimPrefix(raw, "a/"))
			}
		case strings.HasPrefix(line, "+++ "):
			raw := unquoteDiffToken(strings.TrimSpace(strings.TrimPrefix(line, "+++ ")))
			if raw != "" && raw != "/dev/null" {
				paths = append(paths, strings.TrimPrefix(raw, "b/"))
			}
		case strings.HasPrefix(line, "rename from "), strings.HasPrefix(line, "rename to "),
			strings.HasPrefix(line, "copy from "), strings.HasPrefix(line, "copy to "):
			_, p, _ := strings.Cut(line, " ")
			_, p, _ = strings.Cut(p, " ")
			p = unquoteDiffToken(strings.TrimSpace(p))
			if p != "" {
				paths = append(paths, p)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return paths, nil
}

func unquoteDiffToken(tok string) string {
	if strings.HasPrefix(tok, `"`) && strings.HasSuffix(tok, `"`) {
		if unq, err := strconv.Unquote(tok); err == nil {
			return unq
		}
	}
	return tok
}

// --- Tool 7: change_submit ---

type ChangeSubmitInput struct {
	StackID             string   `json:"stack_id" jsonschema:"UUIDv7 of the ChangeStack being submitted"`
	JJChangeIDs         []string `json:"jj_change_ids" jsonschema:"Ordered jj_change_id values to mark pending review"`
	SummaryMarkdown     *string  `json:"summary_markdown,omitempty" jsonschema:"Optional submission summary markdown (max 8000 chars)"`
	TriggerVerification *bool    `json:"trigger_verification,omitempty" jsonschema:"Whether to auto-trigger verification (default true)"`
}

type SubmittedChangeItem struct {
	JJChangeID    string               `json:"jj_change_id"`
	ReviewState   domain.ReviewState   `json:"review_state"`
	ConflictState domain.ConflictState `json:"conflict_state"`
}

type ChangeSubmitOutput struct {
	StackID              string                `json:"stack_id"`
	SubmittedChanges     []SubmittedChangeItem `json:"submitted_changes"`
	VerificationBundleID *string               `json:"verification_bundle_id"`
	ReviewURL            string                `json:"review_url"`
}

func (s *Service) toolChangeSubmit(ctx context.Context, _ *sdkmcp.CallToolRequest, in ChangeSubmitInput) (*sdkmcp.CallToolResult, ChangeSubmitOutput, error) {
	if !domain.ValidateUUIDv7(strings.TrimSpace(in.StackID)) {
		return nil, ChangeSubmitOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "valid UUIDv7 stack_id is required", nil)
	}
	if len(in.JJChangeIDs) == 0 {
		return nil, ChangeSubmitOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "at least one jj_change_id is required", nil)
	}
	if in.SummaryMarkdown != nil && len(*in.SummaryMarkdown) > 8000 {
		return nil, ChangeSubmitOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "summary_markdown exceeds 8000 characters", nil)
	}

	stack, err := s.store.GetStackByID(ctx, in.StackID)
	if err != nil {
		return nil, ChangeSubmitOutput{}, mapDomainErr(err)
	}

	var intentID string
	if stack.IntentID != nil {
		intentID = *stack.IntentID
	}
	claims, repo, rpcErr := s.requireFreshClaims(ctx, auth.ActionReadRepo, domain.ScopeWriteChanges, stack.RepoID, intentID, "", nil)
	if rpcErr != nil {
		return nil, ChangeSubmitOutput{}, rpcErr
	}
	if claims.TaintState == domain.TaintQuarantined {
		return nil, ChangeSubmitOutput{}, newMCPError(CodePolicyTaintBlocked, "POLICY_TAINT_BLOCKED",
			"quarantined session cannot submit changes", nil)
	}
	if quotaErr := s.enforceCostQuota(ctx, claims); quotaErr != nil {
		return nil, ChangeSubmitOutput{}, quotaErr
	}
	if stack.RepoID != repo.ID {
		s.recordCrossRepoDeny(ctx, claims, stack.RepoID)
		return nil, ChangeSubmitOutput{}, newMCPError(CodeForbiddenCrossRepo, "FORBIDDEN_CROSS_REPO",
			"stack belongs to another repository", nil)
	}
	if stack.Status == domain.StackMerged || stack.Status == domain.StackClosed {
		return nil, ChangeSubmitOutput{}, newMCPError(CodeConflict, "INVALID_STATE_TRANSITION",
			fmt.Sprintf("stack status %s cannot be submitted", stack.Status), nil)
	}

	stackChanges, err := s.store.ListChangesByStack(ctx, stack.ID)
	if err != nil {
		return nil, ChangeSubmitOutput{}, mapDomainErr(err)
	}
	byJJ := make(map[string]*domain.Change, len(stackChanges))
	for i := range stackChanges {
		byJJ[stackChanges[i].JJChangeID] = &stackChanges[i]
	}

	now := domain.FormatUTC(s.clock())
	submitted := make([]SubmittedChangeItem, 0, len(in.JJChangeIDs))
	var headSubmitted *domain.Change

	for _, rawJJ := range in.JJChangeIDs {
		jjID := strings.TrimSpace(rawJJ)
		ch, ok := byJJ[jjID]
		if !ok {
			return nil, ChangeSubmitOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS",
				fmt.Sprintf("jj_change_id %q does not belong to stack %s", jjID, stack.ID), nil)
		}
		if ch.ReviewState == domain.ReviewMerged {
			return nil, ChangeSubmitOutput{}, newMCPError(CodeConflict, "INVALID_STATE_TRANSITION",
				fmt.Sprintf("change %s is already merged", jjID), nil)
		}
		// Never allow change_submit to self-approve; always place in pending review state.
		ch.ReviewState = domain.ReviewPending
		ch.UpdatedAt = now
		if err := s.store.UpdateChange(ctx, ch); err != nil {
			return nil, ChangeSubmitOutput{}, mapDomainErr(err)
		}
		submitted = append(submitted, SubmittedChangeItem{
			JJChangeID:    ch.JJChangeID,
			ReviewState:   domain.ReviewPending,
			ConflictState: ch.ConflictState,
		})
		headSubmitted = ch
	}

	if in.SummaryMarkdown != nil && strings.TrimSpace(*in.SummaryMarkdown) != "" && strings.TrimSpace(stack.Description) == "" {
		stack.Description = strings.TrimSpace(*in.SummaryMarkdown)
		stack.UpdatedAt = now
		_ = s.store.UpdateStack(ctx, stack)
	}

	if stack.IntentID != nil {
		if intent, iErr := s.store.GetIntentByID(ctx, *stack.IntentID); iErr == nil && intent.Status == domain.IntentPlanApproved {
			intent.Status = domain.IntentInProgress
			intent.UpdatedAt = now
			_ = s.store.UpdateIntent(ctx, intent)
		}
	}

	var verifBundleID *string
	shouldTrigger := true
	explicitTrigger := false
	if in.TriggerVerification != nil {
		shouldTrigger = *in.TriggerVerification
		explicitTrigger = *in.TriggerVerification
	}
	if shouldTrigger && headSubmitted != nil {
		if claims.HasScope(domain.ScopeExecVerify) || explicitTrigger {
			runnerKind := s.defaultVerifyRunner
			if runnerKind == "" {
				runnerKind = domain.RunnerRootlessContainer
			}
			if !s.wouldCoalesceVerification(ctx, repo, stack.ID, headSubmitted.JJChangeID, "", "default", false) {
				if !(claims.IsTainted() && runnerKind == domain.RunnerExternalWebhook) {
					if quotaErr := s.enforceSandboxQuota(ctx, claims); quotaErr != nil {
						return nil, ChangeSubmitOutput{}, quotaErr
					}
				}
			}
			trigRes, trigErr := s.verifications.TriggerVerification(ctx, claims, VerificationTriggerRequest{
				RepoID:             repo.ID,
				StackID:            stack.ID,
				JJChangeID:         headSubmitted.JJChangeID,
				RunnerKind:         runnerKind,
				TargetSuite:        "default",
				AffectedPathsOnly:  true,
				TriggeredByTokenID: claims.TokenID,
				ClientIP:           clientIPFromCtx(ctx),
				RequestID:          auth.RequestIDFromContext(ctx),
			})
			if trigErr != nil {
				return nil, ChangeSubmitOutput{}, mapDomainErr(trigErr)
			}
			verifBundleID = &trigRes.BundleID
		}
	}

	auditMeta, _ := json.Marshal(map[string]any{
		"stack_id":               stack.ID,
		"jj_change_ids":          in.JJChangeIDs,
		"verification_bundle_id": verifBundleID,
	})
	_ = s.store.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:                domain.MustNewID(),
		RepoID:            &repo.ID,
		ActorUserID:       &claims.OperatorID,
		ActorAgentID:      optionalStrPtr(claims.AgentIdentityID),
		CapabilityTokenID: optionalStrPtr(claims.TokenID),
		EventType:         "change.submitted",
		Severity:          domain.AuditSeverityInfo,
		ResourceType:      "change_stack",
		ResourceID:        &stack.ID,
		Outcome:           domain.AuditOutcomeSucceeded,
		ClientIP:          optionalStrPtr(clientIPFromCtx(ctx)),
		RequestID:         optionalStrPtr(auth.RequestIDFromContext(ctx)),
		MetadataJSON:      string(auditMeta),
		CreatedAt:         now,
	})

	return nil, ChangeSubmitOutput{
		StackID:              stack.ID,
		SubmittedChanges:     submitted,
		VerificationBundleID: verifBundleID,
		ReviewURL:            s.reviewURL(repo, stack.ID),
	}, nil
}

// --- Tool 8: agent_run_report ---

type GenAIUsageIn struct {
	InputTokens          int64  `json:"input_tokens"`
	OutputTokens         int64  `json:"output_tokens"`
	CacheReadInputTokens *int64 `json:"cache_read_input_tokens,omitempty"`
}

type GenAIIn struct {
	OperationName  string       `json:"operation_name" jsonschema:"OTel gen_ai.operation.name: create_agent, invoke_agent, chat, or execute_tool"`
	ProviderName   string       `json:"provider_name"`
	RequestModel   string       `json:"request_model"`
	ResponseModel  *string      `json:"response_model,omitempty"`
	ConversationID *string      `json:"conversation_id,omitempty"`
	AgentVersion   *string      `json:"agent_version,omitempty"`
	FinishReasons  []string     `json:"finish_reasons,omitempty"`
	Usage          GenAIUsageIn `json:"usage"`
	CostUSDMicros  *int64       `json:"cost_usd_micros,omitempty"`
}

type AgentTraceContributorIn struct {
	Type    string  `json:"type" jsonschema:"Contributor type: human, ai, mixed, or unknown"`
	ModelID *string `json:"model_id,omitempty"`
}

type AgentTraceRangeIn struct {
	StartLine   int     `json:"start_line"`
	EndLine     int     `json:"end_line"`
	ContentHash *string `json:"content_hash,omitempty"`
}

type AgentTraceConversationIn struct {
	URL         *string                 `json:"url,omitempty"`
	Contributor AgentTraceContributorIn `json:"contributor"`
	Ranges      []AgentTraceRangeIn     `json:"ranges"`
}

type AgentTraceFileIn struct {
	Path          string                     `json:"path"`
	Conversations []AgentTraceConversationIn `json:"conversations"`
}

type AgentTraceToolIn struct {
	Name    *string `json:"name,omitempty"`
	Version *string `json:"version,omitempty"`
}

type AgentTraceIn struct {
	Version string             `json:"version" jsonschema:"Agent Trace RFC version (0.1.0)"`
	Tool    *AgentTraceToolIn  `json:"tool,omitempty"`
	Files   []AgentTraceFileIn `json:"files"`
}

type AgentRunReportInput struct {
	RunID             *string               `json:"run_id,omitempty" jsonschema:"Idempotency key UUIDv7; server allocates one if omitted"`
	IntentID          *string               `json:"intent_id,omitempty"`
	JJChangeID        string                `json:"jj_change_id"`
	RevisionID        string                `json:"revision_id"`
	Status            domain.AgentRunStatus `json:"status"`
	StartedAt         *string               `json:"started_at,omitempty" jsonschema:"RFC3339 UTC timestamp; server fills current time if omitted"`
	FinishedAt        *string               `json:"finished_at,omitempty"`
	OTelTraceID       *string               `json:"otel_trace_id,omitempty"`
	OTelRootSpanID    *string               `json:"otel_root_span_id,omitempty"`
	GenAI             GenAIIn               `json:"gen_ai"`
	AgentTrace        *AgentTraceIn         `json:"agent_trace,omitempty"`
	TranscriptSummary *string               `json:"transcript_summary,omitempty"`
	OTelSpansJSON     *string               `json:"otel_spans_json,omitempty"`
}

type AgentRunReportOutput struct {
	AgentRunID           string  `json:"agent_run_id"`
	JJChangeID           string  `json:"jj_change_id"`
	RevisionID           string  `json:"revision_id"`
	TokenBudgetRemaining int64   `json:"token_budget_remaining"`
	TrajectoryBlobSHA256 *string `json:"trajectory_blob_sha256"`
}

func (s *Service) toolAgentRunReport(ctx context.Context, _ *sdkmcp.CallToolRequest, in AgentRunReportInput) (*sdkmcp.CallToolResult, AgentRunReportOutput, error) {
	if strings.TrimSpace(in.JJChangeID) == "" || !domain.ValidateUUIDv7(strings.TrimSpace(in.RevisionID)) {
		return nil, AgentRunReportOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "jj_change_id and valid revision_id are required", nil)
	}
	if !in.Status.Valid() {
		return nil, AgentRunReportOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", fmt.Sprintf("invalid agent_run status %q", in.Status), nil)
	}
	if in.GenAI.Usage.InputTokens < 0 || in.GenAI.Usage.OutputTokens < 0 {
		return nil, AgentRunReportOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "token counts cannot be negative", nil)
	}
	if in.GenAI.CostUSDMicros != nil && *in.GenAI.CostUSDMicros < 0 {
		return nil, AgentRunReportOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "cost_usd_micros cannot be negative", nil)
	}
	if in.OTelTraceID != nil && *in.OTelTraceID != "" && !otelTraceIDPattern.MatchString(*in.OTelTraceID) {
		return nil, AgentRunReportOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "otel_trace_id must be 32 lowercase hex chars", nil)
	}
	if in.OTelRootSpanID != nil && *in.OTelRootSpanID != "" && !otelRootSpanIDPattern.MatchString(*in.OTelRootSpanID) {
		return nil, AgentRunReportOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "otel_root_span_id must be 16 lowercase hex chars", nil)
	}
	if in.TranscriptSummary != nil && len(*in.TranscriptSummary) > 16384 {
		return nil, AgentRunReportOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "transcript_summary exceeds 16384 bytes", nil)
	}
	if in.OTelSpansJSON != nil && len(*in.OTelSpansJSON) > 2097152 {
		return nil, AgentRunReportOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "otel_spans_json exceeds 2 MiB", nil)
	}

	if in.AgentTrace != nil {
		if in.AgentTrace.Version != "0.1.0" {
			return nil, AgentRunReportOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "agent_trace.version must be 0.1.0", nil)
		}
		for _, f := range in.AgentTrace.Files {
			if _, err := auth.NormalizeRepoPath(f.Path); err != nil {
				return nil, AgentRunReportOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", fmt.Sprintf("invalid agent_trace file path %q: %v", f.Path, err), nil)
			}
			for _, conv := range f.Conversations {
				switch conv.Contributor.Type {
				case "human", "ai", "mixed", "unknown":
				default:
					return nil, AgentRunReportOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", fmt.Sprintf("invalid contributor type %q", conv.Contributor.Type), nil)
				}
				for _, r := range conv.Ranges {
					if r.StartLine < 1 || r.EndLine < r.StartLine {
						return nil, AgentRunReportOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "agent_trace line range must satisfy 1 <= start_line <= end_line", nil)
					}
				}
			}
		}
	}

	runID := domain.MustNewID()
	if in.RunID != nil && strings.TrimSpace(*in.RunID) != "" {
		runID = strings.TrimSpace(*in.RunID)
		if !domain.ValidateUUIDv7(runID) {
			return nil, AgentRunReportOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "invalid run_id UUIDv7", nil)
		}
	}

	ctxClaims, ok := auth.ClaimsFromContext(ctx)
	if !ok || ctxClaims == nil {
		return nil, AgentRunReportOutput{}, newMCPError(CodeForbiddenCrossRepo, "UNAUTHORIZED", "missing token claims", nil)
	}
	claims := cloneClaims(ctxClaims)
	targetIntent := ""
	if in.IntentID != nil {
		targetIntent = strings.TrimSpace(*in.IntentID)
	}

	// Idempotent replay handling before deducting budget again.
	if in.RunID != nil && strings.TrimSpace(*in.RunID) != "" {
		if existing, err := s.store.GetAgentRunByID(ctx, runID); err == nil && existing != nil {
			if existing.RepoID != claims.RepoID {
				s.recordCrossRepoDeny(ctx, claims, existing.RepoID)
				return nil, AgentRunReportOutput{}, newMCPError(CodeForbiddenCrossRepo, "FORBIDDEN_CROSS_REPO",
					"run_id belongs to another repository", nil)
			}
			if existing.AgentIdentityID != claims.AgentIdentityID {
				return nil, AgentRunReportOutput{}, newMCPError(CodeConflict, "CONFLICT",
					"run_id already owned by another agent", nil)
			}
			return nil, AgentRunReportOutput{
				AgentRunID:           existing.ID,
				JJChangeID:           in.JJChangeID,
				RevisionID:           in.RevisionID,
				TokenBudgetRemaining: s.remainingTokenBudget(ctx, claims),
				TrajectoryBlobSHA256: existing.TrajectoryBlobSHA256,
			}, nil
		}
	}

	if err := s.tokens.AuthorizeToolOrAction(ctx, claims, auth.ActionAuthRequest{
		Action:           auth.ActionReportTelemetry,
		RequiredScope:    domain.ScopeWriteTelemetry,
		TargetRepoID:     claims.RepoID,
		TargetIntentID:   targetIntent,
		InputTokenDelta:  in.GenAI.Usage.InputTokens,
		OutputTokenDelta: in.GenAI.Usage.OutputTokens,
		ClientIP:         clientIPFromCtx(ctx),
		RequestID:        auth.RequestIDFromContext(ctx),
	}); err != nil {
		return nil, AgentRunReportOutput{}, mapDomainErr(err)
	}

	change, err := s.store.GetChangeByJJID(ctx, claims.RepoID, strings.TrimSpace(in.JJChangeID))
	if err != nil {
		return nil, AgentRunReportOutput{}, mapDomainErr(err)
	}
	rev, err := s.store.GetChangeRevisionByID(ctx, in.RevisionID)
	if err != nil {
		return nil, AgentRunReportOutput{}, mapDomainErr(err)
	}
	if rev.ChangeID != change.ID {
		return nil, AgentRunReportOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "revision_id does not belong to jj_change_id", nil)
	}

	now := domain.FormatUTC(s.clock())
	startedAt := now
	if in.StartedAt != nil && strings.TrimSpace(*in.StartedAt) != "" {
		startedAt = strings.TrimSpace(*in.StartedAt)
	}
	var endedAt *string
	if in.FinishedAt != nil && strings.TrimSpace(*in.FinishedAt) != "" {
		v := strings.TrimSpace(*in.FinishedAt)
		endedAt = &v
	}

	var cacheRead int64
	if in.GenAI.Usage.CacheReadInputTokens != nil {
		cacheRead = *in.GenAI.Usage.CacheReadInputTokens
	}
	var costUSD float64
	if in.GenAI.CostUSDMicros != nil {
		costUSD = float64(*in.GenAI.CostUSDMicros) / 1_000_000.0
	}

	agentTraceJSON := "{}"
	if in.AgentTrace != nil {
		if b, mErr := json.Marshal(in.AgentTrace); mErr == nil {
			agentTraceJSON = string(b)
		}
	}

	trajFmt := domain.TrajectoryRawText
	var trajBlobSHA *string
	var trajBytes int64
	if s.blobs != nil {
		var blobPayload string
		if in.OTelSpansJSON != nil && strings.TrimSpace(*in.OTelSpansJSON) != "" {
			blobPayload = *in.OTelSpansJSON
			trajFmt = domain.TrajectoryOTelGenAIJSONL
		} else if in.AgentTrace != nil {
			blobPayload = agentTraceJSON
			trajFmt = domain.TrajectoryAgentTraceJSON
		}
		if blobPayload != "" {
			sha, sizeB, putErr := s.blobs.PutBlob(ctx, strings.NewReader(blobPayload))
			if putErr != nil {
				return nil, AgentRunReportOutput{}, mapDomainErr(putErr)
			}
			trajBlobSHA = &sha
			trajBytes = sizeB
		}
	}

	summaryText := ""
	if in.TranscriptSummary != nil {
		summaryText = *in.TranscriptSummary
	}
	intentIDPtr := claims.IntentID
	if in.IntentID != nil && strings.TrimSpace(*in.IntentID) != "" {
		v := strings.TrimSpace(*in.IntentID)
		intentIDPtr = &v
	}

	run := &domain.AgentRun{
		ID:                   runID,
		RepoID:               claims.RepoID,
		IntentID:             intentIDPtr,
		StackID:              &change.StackID,
		ChangeID:             &change.ID,
		OperatorID:           claims.OperatorID,
		AgentIdentityID:      claims.AgentIdentityID,
		CapabilityTokenID:    optionalStrPtr(claims.TokenID),
		OTelTraceID:          trimOptPtr(in.OTelTraceID),
		OTelRootSpanID:       trimOptPtr(in.OTelRootSpanID),
		GenAIProvider:        in.GenAI.ProviderName,
		GenAIRequestModel:    in.GenAI.RequestModel,
		GenAIResponseModel:   trimOptPtr(in.GenAI.ResponseModel),
		Status:               in.Status,
		InputTokens:          in.GenAI.Usage.InputTokens,
		OutputTokens:         in.GenAI.Usage.OutputTokens,
		CacheReadTokens:      cacheRead,
		CostUSD:              costUSD,
		TrajectoryFormat:     trajFmt,
		TrajectoryBlobSHA256: trajBlobSHA,
		TrajectorySizeBytes:  trajBytes,
		AgentTraceJSON:       agentTraceJSON,
		SummaryText:          summaryText,
		StartedAt:            startedAt,
		EndedAt:              endedAt,
		CreatedAt:            now,
		UpdatedAt:            now,
	}
	if err := s.store.CreateAgentRun(ctx, run); err != nil {
		return nil, AgentRunReportOutput{}, mapDomainErr(err)
	}

	return nil, AgentRunReportOutput{
		AgentRunID:           run.ID,
		JJChangeID:           change.JJChangeID,
		RevisionID:           rev.ID,
		TokenBudgetRemaining: s.remainingTokenBudget(ctx, claims),
		TrajectoryBlobSHA256: trajBlobSHA,
	}, nil
}

func (s *Service) remainingTokenBudget(ctx context.Context, claims *domain.TokenClaims) int64 {
	if claims == nil || claims.MaxTokenBudget == nil {
		return -1
	}
	inTok, outTok, _, err := s.store.SumTokenUsageByCapabilityToken(ctx, claims.TokenID)
	if err != nil {
		return *claims.MaxTokenBudget
	}
	rem := *claims.MaxTokenBudget - (inTok + outTok)
	if rem < 0 {
		return 0
	}
	return rem
}

// --- Tool 9: verification_trigger ---

type VerificationTriggerInput struct {
	StackID             string             `json:"stack_id"`
	JJChangeID          string             `json:"jj_change_id"`
	RevisionID          *string            `json:"revision_id,omitempty"`
	RunnerKind          *domain.RunnerKind `json:"runner_kind,omitempty"`
	TargetSuite         *string            `json:"target_suite,omitempty"`
	AffectedPathsOnly   *bool              `json:"affected_paths_only,omitempty"`
	ForceBypassDebounce *bool              `json:"force_bypass_debounce,omitempty"`
}

func (s *Service) toolVerificationTrigger(ctx context.Context, _ *sdkmcp.CallToolRequest, in VerificationTriggerInput) (*sdkmcp.CallToolResult, VerificationTriggerResult, error) {
	if !domain.ValidateUUIDv7(strings.TrimSpace(in.StackID)) || strings.TrimSpace(in.JJChangeID) == "" {
		return nil, VerificationTriggerResult{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "valid stack_id and jj_change_id are required", nil)
	}
	claims, repo, rpcErr := s.requireFreshClaims(ctx, auth.ActionReadRepo, domain.ScopeExecVerify, "", "", "", nil)
	if rpcErr != nil {
		return nil, VerificationTriggerResult{}, rpcErr
	}

	runnerKind := s.defaultVerifyRunner
	if runnerKind == "" {
		runnerKind = domain.RunnerRootlessContainer
	}
	if in.RunnerKind != nil && *in.RunnerKind != "" {
		runnerKind = *in.RunnerKind
	}
	targetSuite := "default"
	if in.TargetSuite != nil && strings.TrimSpace(*in.TargetSuite) != "" {
		targetSuite = strings.TrimSpace(*in.TargetSuite)
	}
	affectedOnly := true
	if in.AffectedPathsOnly != nil {
		affectedOnly = *in.AffectedPathsOnly
	}
	bypass := false
	if in.ForceBypassDebounce != nil {
		bypass = *in.ForceBypassDebounce
	}
	revID := ""
	if in.RevisionID != nil {
		revID = strings.TrimSpace(*in.RevisionID)
	}

	// Enforce USD cost quota before triggering verification; enforce concurrent sandbox quota
	// after ensuring tainted external_webhook blocks still report POLICY_TAINT_BLOCKED (-32004)
	// and without blocking debounced coalesced triggers that spawn no new sandbox.
	if quotaErr := s.enforceCostQuota(ctx, claims); quotaErr != nil {
		return nil, VerificationTriggerResult{}, quotaErr
	}
	if !(claims.IsTainted() && runnerKind == domain.RunnerExternalWebhook) {
		if !s.wouldCoalesceVerification(ctx, repo, strings.TrimSpace(in.StackID), strings.TrimSpace(in.JJChangeID), revID, targetSuite, bypass) {
			if quotaErr := s.enforceSandboxQuota(ctx, claims); quotaErr != nil {
				return nil, VerificationTriggerResult{}, quotaErr
			}
		}
	}

	res, err := s.verifications.TriggerVerification(ctx, claims, VerificationTriggerRequest{
		RepoID:              repo.ID,
		StackID:             strings.TrimSpace(in.StackID),
		JJChangeID:          strings.TrimSpace(in.JJChangeID),
		RevisionID:          revID,
		RunnerKind:          runnerKind,
		TargetSuite:         targetSuite,
		AffectedPathsOnly:   affectedOnly,
		ForceBypassDebounce: bypass,
		TriggeredByTokenID:  claims.TokenID,
		ClientIP:            clientIPFromCtx(ctx),
		RequestID:           auth.RequestIDFromContext(ctx),
	})
	if err != nil {
		return nil, VerificationTriggerResult{}, mapDomainErr(err)
	}
	return nil, *res, nil
}

// --- Tool 10: verification_get ---

type VerificationGetInput struct {
	BundleID            *string `json:"bundle_id,omitempty"`
	JJChangeID          *string `json:"jj_change_id,omitempty"`
	IncludeTailLogLines *int    `json:"include_tail_log_lines,omitempty"`
	MaxTokens           *int    `json:"max_tokens,omitempty"`
}

type VerificationGetOutput struct {
	BundleID          string                        `json:"bundle_id"`
	RepoID            string                        `json:"repo_id"`
	StackID           string                        `json:"stack_id"`
	ChangeID          string                        `json:"change_id"`
	ChangeRevisionID  string                        `json:"change_revision_id"`
	CommitSHA         string                        `json:"commit_sha"`
	TreeSHA           string                        `json:"tree_sha"`
	RunnerKind        domain.RunnerKind             `json:"runner_kind"`
	Status            domain.VerificationStatus     `json:"status"`
	EnvironmentDigest string                        `json:"environment_digest"`
	NetworkPolicy     domain.NetworkPolicy          `json:"network_policy"`
	Command           []string                      `json:"command"`
	DaggerCacheHit    bool                          `json:"dagger_cache_hit"`
	ExitCode          *int                          `json:"exit_code"`
	DurationMS        *int64                        `json:"duration_ms"`
	TestsTotal        int                           `json:"tests_total"`
	TestsPassed       int                           `json:"tests_passed"`
	TestsFailed       int                           `json:"tests_failed"`
	TestsSkipped      int                           `json:"tests_skipped"`
	CoverageDeltaPct  *float64                      `json:"coverage_delta_pct"`
	FlakyTests        []string                      `json:"flaky_tests"`
	Artifacts         []domain.VerificationArtifact `json:"artifacts"`
	ExternalRunURL    *string                       `json:"external_run_url"`
	StartedAt         *string                       `json:"started_at"`
	FinishedAt        *string                       `json:"finished_at"`
	TailLogExcerpt    string                        `json:"tail_log_excerpt"`
	TailLogTruncated  bool                          `json:"tail_log_truncated"`
}

func (s *Service) toolVerificationGet(ctx context.Context, _ *sdkmcp.CallToolRequest, in VerificationGetInput) (*sdkmcp.CallToolResult, VerificationGetOutput, error) {
	claims, repo, rpcErr := s.requireFreshClaims(ctx, auth.ActionReadRepo, domain.ScopeReadRepo, "", "", "", nil)
	if rpcErr != nil {
		return nil, VerificationGetOutput{}, rpcErr
	}

	var bundle *domain.VerificationBundle
	switch {
	case in.BundleID != nil && strings.TrimSpace(*in.BundleID) != "":
		bundleID := strings.TrimSpace(*in.BundleID)
		if !domain.ValidateUUIDv7(bundleID) {
			return nil, VerificationGetOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "invalid bundle_id UUIDv7", nil)
		}
		b, err := s.store.GetVerificationBundleByID(ctx, bundleID)
		if err != nil {
			return nil, VerificationGetOutput{}, mapDomainErr(err)
		}
		if b.RepoID != repo.ID {
			s.recordCrossRepoDeny(ctx, claims, b.RepoID)
			return nil, VerificationGetOutput{}, newMCPError(CodeForbiddenCrossRepo, "FORBIDDEN_CROSS_REPO",
				"verification bundle belongs to another repository", nil)
		}
		bundle = b

	case in.JJChangeID != nil && strings.TrimSpace(*in.JJChangeID) != "":
		ch, err := s.store.GetChangeByJJID(ctx, repo.ID, strings.TrimSpace(*in.JJChangeID))
		if err != nil {
			return nil, VerificationGetOutput{}, mapDomainErr(err)
		}
		list, err := s.store.ListVerificationBundlesByChange(ctx, ch.ID)
		if err != nil {
			return nil, VerificationGetOutput{}, mapDomainErr(err)
		}
		if len(list) == 0 {
			return nil, VerificationGetOutput{}, newMCPError(CodeInvalidParams, "NOT_FOUND",
				fmt.Sprintf("no verification bundles found for jj_change_id %q", ch.JJChangeID), nil)
		}
		bundle = &list[0]

	default:
		return nil, VerificationGetOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "either bundle_id or jj_change_id is required", nil)
	}

	tailLines := 80
	if in.IncludeTailLogLines != nil {
		tailLines = *in.IncludeTailLogLines
	}
	tailLines = clampInt(tailLines, 0, 200)

	maxTokens := 2048
	if in.MaxTokens != nil {
		maxTokens = *in.MaxTokens
	}
	maxTokens = clampInt(maxTokens, 256, 4096)

	tailExcerpt, truncated := s.readTailLogs(ctx, bundle, tailLines, maxTokens)

	return nil, VerificationGetOutput{
		BundleID:          bundle.ID,
		RepoID:            bundle.RepoID,
		StackID:           bundle.StackID,
		ChangeID:          bundle.ChangeID,
		ChangeRevisionID:  bundle.ChangeRevisionID,
		CommitSHA:         bundle.CommitSHA,
		TreeSHA:           bundle.TreeSHA,
		RunnerKind:        bundle.RunnerKind,
		Status:            bundle.Status,
		EnvironmentDigest: bundle.EnvironmentDigest,
		NetworkPolicy:     bundle.NetworkPolicy,
		Command:           nonNilSlice(bundle.Command),
		DaggerCacheHit:    bundle.DaggerCacheHit,
		ExitCode:          bundle.ExitCode,
		DurationMS:        bundle.DurationMS,
		TestsTotal:        bundle.TestsTotal,
		TestsPassed:       bundle.TestsPassed,
		TestsFailed:       bundle.TestsFailed,
		TestsSkipped:      bundle.TestsSkipped,
		CoverageDeltaPct:  bundle.CoverageDeltaPct,
		FlakyTests:        nonNilSlice(bundle.FlakyTests),
		Artifacts:         nonNilSlice(bundle.Artifacts),
		ExternalRunURL:    bundle.ExternalRunURL,
		StartedAt:         bundle.StartedAt,
		FinishedAt:        bundle.FinishedAt,
		TailLogExcerpt:    tailExcerpt,
		TailLogTruncated:  truncated,
	}, nil
}

func (s *Service) readTailLogs(ctx context.Context, bundle *domain.VerificationBundle, tailLines, maxTokens int) (string, bool) {
	if tailLines == 0 || s.blobs == nil {
		return "", false
	}
	var parts []string
	if bundle.StdoutBlobSHA256 != nil && *bundle.StdoutBlobSHA256 != "" {
		if text := s.readBoundedBlobTail(ctx, *bundle.StdoutBlobSHA256, tailLines); text != "" {
			parts = append(parts, "[stdout]\n"+text)
		}
	}
	if bundle.StderrBlobSHA256 != nil && *bundle.StderrBlobSHA256 != "" {
		if text := s.readBoundedBlobTail(ctx, *bundle.StderrBlobSHA256, tailLines); text != "" {
			parts = append(parts, "[stderr]\n"+text)
		}
	}
	if len(parts) == 0 {
		return "", false
	}
	combined := strings.Join(parts, "\n")
	trimmed, _, truncated := truncateToTokens(combined, maxTokens)
	return trimmed, truncated
}

func (s *Service) readBoundedBlobTail(ctx context.Context, sha256Hex string, tailLines int) string {
	rc, _, err := s.blobs.OpenBlob(ctx, sha256Hex)
	if err != nil {
		return ""
	}
	defer func() { _ = rc.Close() }()

	// Cap read to 512 KiB in-memory before extracting tail lines.
	raw, err := io.ReadAll(io.LimitReader(rc, 512*1024))
	if err != nil || len(raw) == 0 {
		return ""
	}
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if len(lines) > tailLines {
		lines = lines[len(lines)-tailLines:]
	}
	return strings.Join(lines, "\n")
}

// --- Tool 14: repo_memory_put ---

type RepoMemoryPutInput struct {
	Key         string  `json:"key" jsonschema:"Unique memory key within the repository (1-256 chars)"`
	Category    *string `json:"category,omitempty" jsonschema:"Optional memory category (default 'general', max 64 chars)"`
	Content     string  `json:"content" jsonschema:"Persistent memory entry content (1-32768 bytes)"`
	SourceRunID *string `json:"source_run_id,omitempty" jsonschema:"Optional UUIDv7 agent_run_id that produced this memory"`
}

type RepoMemoryPutOutput struct {
	MemoryID  string `json:"memory_id"`
	RepoID    string `json:"repo_id"`
	Key       string `json:"key"`
	Category  string `json:"category"`
	UpdatedAt string `json:"updated_at"`
}

func (s *Service) toolRepoMemoryPut(ctx context.Context, _ *sdkmcp.CallToolRequest, in RepoMemoryPutInput) (*sdkmcp.CallToolResult, RepoMemoryPutOutput, error) {
	key := strings.TrimSpace(in.Key)
	if key == "" || len(key) > 256 || strings.ContainsRune(key, 0) {
		return nil, RepoMemoryPutOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "key must be 1-256 bytes without NUL", nil)
	}
	category := "general"
	if in.Category != nil && strings.TrimSpace(*in.Category) != "" {
		category = strings.TrimSpace(*in.Category)
	}
	if len(category) > 64 || strings.ContainsRune(category, 0) {
		return nil, RepoMemoryPutOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "category must be <= 64 bytes without NUL", nil)
	}
	if strings.TrimSpace(in.Content) == "" || len(in.Content) > 32768 || strings.ContainsRune(in.Content, 0) {
		return nil, RepoMemoryPutOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "content must be 1-32768 bytes without NUL", nil)
	}
	sourceRunID := ""
	if in.SourceRunID != nil && strings.TrimSpace(*in.SourceRunID) != "" {
		sourceRunID = strings.TrimSpace(*in.SourceRunID)
		if !domain.ValidateUUIDv7(sourceRunID) {
			return nil, RepoMemoryPutOutput{}, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "source_run_id must be a valid UUIDv7", nil)
		}
	}

	claims, repo, rpcErr := s.requireFreshClaims(ctx, auth.ActionReadRepo, domain.ScopeWriteChanges, "", "", "", nil)
	if rpcErr != nil {
		return nil, RepoMemoryPutOutput{}, rpcErr
	}
	if claims.TaintState == domain.TaintQuarantined {
		return nil, RepoMemoryPutOutput{}, newMCPError(CodePolicyTaintBlocked, "POLICY_TAINT_BLOCKED",
			"quarantined session cannot write repository memory", nil)
	}
	memStore, ok := s.store.(domain.RepoMemoryStore)
	if !ok {
		return nil, RepoMemoryPutOutput{}, newMCPError(CodeInvalidParams, "MEMORY_UNAVAILABLE", "repository memory store not configured", nil)
	}

	now := domain.FormatUTC(s.clock())
	updatedBy := claims.OperatorID
	if claims.AgentIdentityID != "" {
		updatedBy = "agent:" + claims.AgentIdentityID
	}
	entry := &domain.RepoMemoryEntry{
		MemoryID:    domain.MustNewID(),
		RepoID:      repo.ID,
		Key:         key,
		Category:    category,
		Content:     in.Content,
		SourceRunID: sourceRunID,
		UpdatedBy:   updatedBy,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	memSvc := repomap.NewMemoryService(memStore)
	if err := memSvc.UpsertMemory(ctx, entry); err != nil {
		return nil, RepoMemoryPutOutput{}, mapDomainErr(err)
	}

	auditMeta, _ := json.Marshal(map[string]any{
		"memory_id": entry.MemoryID,
		"key":       entry.Key,
		"category":  entry.Category,
	})
	_ = s.store.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:                domain.MustNewID(),
		RepoID:            &repo.ID,
		ActorUserID:       &claims.OperatorID,
		ActorAgentID:      optionalStrPtr(claims.AgentIdentityID),
		CapabilityTokenID: optionalStrPtr(claims.TokenID),
		EventType:         "repo_memory.upserted",
		Severity:          domain.AuditSeverityInfo,
		ResourceType:      "repo_memory",
		ResourceID:        &entry.MemoryID,
		Outcome:           domain.AuditOutcomeSucceeded,
		ClientIP:          optionalStrPtr(clientIPFromCtx(ctx)),
		RequestID:         optionalStrPtr(auth.RequestIDFromContext(ctx)),
		MetadataJSON:      string(auditMeta),
		CreatedAt:         now,
	})

	return nil, RepoMemoryPutOutput{
		MemoryID:  entry.MemoryID,
		RepoID:    entry.RepoID,
		Key:       entry.Key,
		Category:  entry.Category,
		UpdatedAt: entry.UpdatedAt,
	}, nil
}

func trimOptPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := strings.TrimSpace(*p)
	if v == "" {
		return nil
	}
	return &v
}
