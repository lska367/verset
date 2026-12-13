package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/hitl"
	"github.com/lska367/verset/internal/vcs/jjengine"
)

type stackResponse struct {
	domain.ChangeStack
	StackID          string                      `json:"stack_id"`
	NeedsRebase      bool                        `json:"needs_rebase"`
	BehindTrunkCount int                         `json:"behind_trunk_count"`
	TrunkHeadSHA     string                      `json:"trunk_head_sha,omitempty"`
	RebaseStatus     *jjengine.StackRebaseStatus `json:"rebase_status,omitempty"`
	Changes          []domain.Change             `json:"changes,omitempty"`
	Stack            *domain.ChangeStack         `json:"stack,omitempty"`
}

func (s *Router) handleListStacks(w http.ResponseWriter, r *http.Request) {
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

	var statusPtr *domain.StackStatus
	if rawStatus := strings.TrimSpace(r.URL.Query().Get("status")); rawStatus != "" {
		st := domain.StackStatus(rawStatus)
		if !st.Valid() {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid stack status filter")
			return
		}
		statusPtr = &st
	}

	stacks, nextCursor, err := s.store.ListStacksByRepo(ctx, repo.ID, statusPtr, cursor, limit)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	rebaseMap := make(map[string]jjengine.StackRebaseStatus)
	if statuses, rErr := s.engine.ComputeStackRebaseStatus(ctx, repo.ID); rErr == nil {
		for _, rs := range statuses {
			rebaseMap[rs.StackID] = rs
		}
	}

	items := make([]stackResponse, 0, len(stacks))
	for _, st := range stacks {
		item := stackResponse{
			ChangeStack: st,
			StackID:     st.ID,
		}
		if rs, found := rebaseMap[st.ID]; found {
			rsCopy := rs
			item.NeedsRebase = rs.NeedsRebase
			item.BehindTrunkCount = rs.BehindTrunkCount
			item.TrunkHeadSHA = rs.TrunkHeadSHA
			item.RebaseStatus = &rsCopy
		}
		items = append(items, item)
	}
	writeJSON(w, http.StatusOK, newPageResponse(items, nextCursor))
}

func (s *Router) handleGetStack(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	stackID := strings.TrimSpace(chi.URLParam(r, "stack_id"))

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
	if changes == nil {
		changes = []domain.Change{}
	}

	if act.IsAgent && act.Claims != nil && !act.Claims.IsTainted() {
		for _, ch := range changes {
			if ch.TaintedOrigin {
				_ = s.tokens.MarkTainted(ctx, act.Claims.TokenID, domain.TaintTainted,
					"read_untrusted:change:"+ch.JJChangeID, auth.AuditMeta{
						ClientIP:  clientIP(r),
						RequestID: auth.RequestIDFromContext(ctx),
					})
				break
			}
		}
	}

	var rsMatch *jjengine.StackRebaseStatus
	if statuses, rErr := s.engine.ComputeStackRebaseStatus(ctx, repo.ID); rErr == nil {
		for _, rs := range statuses {
			if rs.StackID == stack.ID {
				rsCopy := rs
				rsMatch = &rsCopy
				break
			}
		}
	}

	resp := stackResponse{
		ChangeStack: *stack,
		StackID:     stack.ID,
		Changes:     changes,
		Stack:       stack,
	}
	if rsMatch != nil {
		resp.NeedsRebase = rsMatch.NeedsRebase
		resp.BehindTrunkCount = rsMatch.BehindTrunkCount
		resp.TrunkHeadSHA = rsMatch.TrunkHeadSHA
		resp.RebaseStatus = rsMatch
	}
	writeJSON(w, http.StatusOK, resp)
}

type revisionSummary struct {
	ID             string `json:"id"`
	RevisionID     string `json:"revision_id"`
	RevisionNo     int    `json:"revision_no"`
	RevisionNumber int    `json:"revision_number"`
	CommitSHA      string `json:"commit_sha"`
	TreeSHA        string `json:"tree_sha"`
	CreatedAt      string `json:"created_at"`
}

type diffLineAttribution struct {
	StartLine       int     `json:"start_line"`
	EndLine         int     `json:"end_line"`
	ContributorType string  `json:"contributor_type"`
	ModelID         *string `json:"model_id,omitempty"`
	AgentRunID      *string `json:"agent_run_id,omitempty"`
	ContentHash     *string `json:"content_hash,omitempty"`
}

type diffFileResponse struct {
	jjengine.DiffFile
	LineAttributions []diffLineAttribution `json:"line_attributions"`
}

func (s *Router) handleGetChangeDiff(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	jjChangeID := strings.TrimSpace(chi.URLParam(r, "jj_change_id"))
	change, err := s.store.GetChangeByJJID(ctx, repo.ID, jjChangeID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	stack, err := s.store.GetStackByID(ctx, change.StackID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	revs, err := s.store.ListChangeRevisions(ctx, change.ID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	targetRevID := strings.TrimSpace(r.URL.Query().Get("revision_id"))
	if targetRevID == "" && change.CurrentRevisionID != nil {
		targetRevID = *change.CurrentRevisionID
	}

	var targetRev *domain.ChangeRevision
	revSummaries := make([]revisionSummary, 0, len(revs))
	for i := range revs {
		rv := revs[i]
		revSummaries = append(revSummaries, revisionSummary{
			ID:             rv.ID,
			RevisionID:     rv.ID,
			RevisionNo:     rv.RevisionNo,
			RevisionNumber: rv.RevisionNo,
			CommitSHA:      rv.CommitSHA,
			TreeSHA:        rv.TreeSHA,
			CreatedAt:      rv.CreatedAt,
		})
		if rv.ID == targetRevID {
			targetRev = &rv
		}
	}
	if targetRev == nil && len(revs) > 0 {
		if targetRevID != "" {
			writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "revision not found on change")
			return
		}
		targetRev = &revs[len(revs)-1]
	}

	headCommitSHA := change.CurrentCommitSHA
	treeSHA := change.CurrentTreeSHA
	revNo := change.CurrentRevisionNo
	revID := targetRevID
	baseCommitSHA := stack.BaseCommitSHA
	if targetRev != nil {
		headCommitSHA = targetRev.CommitSHA
		treeSHA = targetRev.TreeSHA
		revNo = targetRev.RevisionNo
		revID = targetRev.ID
		if len(targetRev.ParentCommitSHAs) > 0 && strings.TrimSpace(targetRev.ParentCommitSHAs[0]) != "" {
			baseCommitSHA = targetRev.ParentCommitSHAs[0]
		}
	}

	diffRes, err := s.engine.GetDiff(ctx, repo.ID, baseCommitSHA, headCommitSHA)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	runs, _ := s.store.ListAgentRunsByChange(ctx, change.ID)
	attrByPath := extractAgentTraceAttributions(runs)

	filesOut := make([]diffFileResponse, 0, len(diffRes.Files))
	for _, f := range diffRes.Files {
		attrs := attrByPath[f.Path]
		if attrs == nil {
			attrs = []diffLineAttribution{}
		}
		filesOut = append(filesOut, diffFileResponse{
			DiffFile:         f,
			LineAttributions: attrs,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"jj_change_id":      change.JJChangeID,
		"revision_id":       revID,
		"revision_number":   revNo,
		"base_commit_sha":   diffRes.BaseCommitSHA,
		"commit_sha":        diffRes.HeadCommitSHA,
		"tree_sha":          treeSHA,
		"revisions":         revSummaries,
		"files":             filesOut,
		"change":            change,
		"line_attributions": attrByPath,
	})
}

func extractAgentTraceAttributions(runs []domain.AgentRun) map[string][]diffLineAttribution {
	out := make(map[string][]diffLineAttribution)
	for _, run := range runs {
		raw := strings.TrimSpace(run.AgentTraceJSON)
		if raw == "" || raw == "{}" {
			continue
		}
		var doc struct {
			Files []struct {
				Path          string `json:"path"`
				Conversations []struct {
					Contributor struct {
						Type    string  `json:"type"`
						ModelID *string `json:"model_id"`
					} `json:"contributor"`
					Ranges []struct {
						StartLine   int     `json:"start_line"`
						EndLine     int     `json:"end_line"`
						ContentHash *string `json:"content_hash"`
					} `json:"ranges"`
				} `json:"conversations"`
			} `json:"files"`
		}
		if err := json.Unmarshal([]byte(raw), &doc); err != nil {
			continue
		}
		runID := run.ID
		for _, f := range doc.Files {
			path := strings.TrimSpace(f.Path)
			if path == "" {
				continue
			}
			for _, conv := range f.Conversations {
				cType := strings.TrimSpace(conv.Contributor.Type)
				if cType == "" {
					cType = "ai"
				}
				modelID := conv.Contributor.ModelID
				if modelID == nil && run.GenAIRequestModel != "" {
					m := run.GenAIRequestModel
					modelID = &m
				}
				for _, rg := range conv.Ranges {
					out[path] = append(out[path], diffLineAttribution{
						StartLine:       rg.StartLine,
						EndLine:         rg.EndLine,
						ContributorType: cType,
						ModelID:         modelID,
						AgentRunID:      &runID,
						ContentHash:     rg.ContentHash,
					})
				}
			}
		}
	}
	return out
}

func (s *Router) handleListComments(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	jjChangeID := strings.TrimSpace(chi.URLParam(r, "jj_change_id"))
	var revFilter *string
	if rv := strings.TrimSpace(r.URL.Query().Get("revision_id")); rv != "" {
		revFilter = &rv
	}
	var statusFilter *domain.CommentStatus
	if st := strings.TrimSpace(r.URL.Query().Get("status")); st != "" {
		cs := domain.CommentStatus(st)
		if !cs.Valid() {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid comment status")
			return
		}
		statusFilter = &cs
	}

	comments, err := s.hitl.ListComments(ctx, hitl.ListCommentsRequest{
		RepoID:     repo.ID,
		JJChangeID: jjChangeID,
		RevisionID: revFilter,
		Status:     statusFilter,
	})
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newPageResponse(comments, ""))
}

type createCommentHTTPRequest struct {
	ChangeRevisionID string                 `json:"change_revision_id"`
	ParentCommentID  *string                `json:"parent_comment_id"`
	FilePath         *string                `json:"file_path"`
	LineStart        *int                   `json:"line_start"`
	LineEnd          *int                   `json:"line_end"`
	Side             *domain.CommentSide    `json:"side"`
	AnchorHunkHash   *string                `json:"anchor_hunk_hash"`
	BodyMarkdown     string                 `json:"body_markdown"`
	Severity         domain.CommentSeverity `json:"severity"`
	SuggestedPatch   string                 `json:"suggested_patch"`
}

func (s *Router) handleCreateComment(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	jjChangeID := strings.TrimSpace(chi.URLParam(r, "jj_change_id"))

	var req createCommentHTTPRequest
	if err := decodeJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	commentReq := hitl.CreateCommentRequest{
		RepoID:           repo.ID,
		JJChangeID:       jjChangeID,
		ChangeRevisionID: req.ChangeRevisionID,
		ParentCommentID:  strPtrOpt(req.ParentCommentID),
		FilePath:         req.FilePath,
		LineStart:        req.LineStart,
		LineEnd:          req.LineEnd,
		Side:             req.Side,
		AnchorHunkHash:   strPtrOpt(req.AnchorHunkHash),
		BodyMarkdown:     req.BodyMarkdown,
		Severity:         req.Severity,
		SuggestedPatch:   req.SuggestedPatch,
		Meta: hitl.ActorMeta{
			ClientIP:  clientIP(r),
			RequestID: auth.RequestIDFromContext(ctx),
		},
	}
	if act.IsAgent {
		commentReq.AuthorAgentClaims = act.Claims
		commentReq.AuthorUserID = act.Claims.OperatorID
	} else if act.User != nil {
		commentReq.AuthorUserID = act.User.ID
		commentReq.AuthorAgentClaims = act.Claims
	}

	comment, err := s.hitl.CreateComment(ctx, commentReq)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, comment)
}

func (s *Router) handleResolveComment(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human user required")
		return
	}
	jjChangeID := strings.TrimSpace(chi.URLParam(r, "jj_change_id"))
	commentID := strings.TrimSpace(chi.URLParam(r, "comment_id"))

	res, err := s.hitl.ResolveComment(ctx, hitl.ResolveCommentRequest{
		RepoID:           repo.ID,
		JJChangeID:       jjChangeID,
		CommentID:        commentID,
		ResolvedByUserID: act.User.ID,
		ActorClaims:      act.Claims,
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

func (s *Router) handleListReviews(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	jjChangeID := strings.TrimSpace(chi.URLParam(r, "jj_change_id"))
	change, err := s.store.GetChangeByJJID(ctx, repo.ID, jjChangeID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	decisions, err := s.store.ListReviewDecisionsByChange(ctx, change.ID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newPageResponse(decisions, ""))
}

type submitReviewHTTPRequest struct {
	ChangeRevisionID         string                     `json:"change_revision_id"`
	Decision                 domain.ReviewDecisionValue `json:"decision"`
	Body                     string                     `json:"body"`
	AcknowledgeTaintedOrigin bool                       `json:"acknowledge_tainted_origin"`
}

func (s *Router) handleSubmitReview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	jjChangeID := strings.TrimSpace(chi.URLParam(r, "jj_change_id"))

	var req submitReviewHTTPRequest
	if err := decodeJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	if act.IsAgent && req.Decision == domain.ReviewDecisionApproved {
		s.recordSecurityAudit(ctx, repo.ID, strPtrIfNonEmpty(act.Claims.OperatorID),
			strPtrIfNonEmpty(act.Claims.AgentIdentityID), strPtrIfNonEmpty(act.Claims.TokenID),
			"hitl.review_approve_denied", jjChangeID, r, map[string]any{"reason": "agent capability token cannot approve changes"})
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN_HUMAN_ONLY",
			"agent capability tokens (vsc_) cannot submit approved review decisions")
		return
	}

	subReq := hitl.ReviewSubmissionRequest{
		RepoID:                   repo.ID,
		JJChangeID:               jjChangeID,
		ChangeRevisionID:         req.ChangeRevisionID,
		Decision:                 req.Decision,
		Body:                     req.Body,
		AcknowledgeTaintedOrigin: req.AcknowledgeTaintedOrigin,
		Meta: hitl.ActorMeta{
			ClientIP:  clientIP(r),
			RequestID: auth.RequestIDFromContext(ctx),
		},
	}
	if act.IsAgent {
		subReq.ReviewerAgentClaims = act.Claims
		subReq.ReviewerUserID = act.Claims.OperatorID
	} else if act.User != nil {
		subReq.ReviewerUserID = act.User.ID
		subReq.ReviewerAgentClaims = act.Claims
	}

	res, err := s.hitl.SubmitReview(ctx, subReq)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

type mergeStackHTTPRequest struct {
	Strategy                   string   `json:"strategy"`
	ThroughJJChangeID          *string  `json:"through_jj_change_id"`
	UptoJJChangeID             *string  `json:"upto_jj_change_id"`
	ExpectedHeadRevisionIDs    []string `json:"expected_head_revision_ids"`
	RequireCleanRebaseReverify bool     `json:"require_clean_rebase_reverify"`
}

func (s *Router) handleMergeStack(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human merger required")
		return
	}
	stackID := strings.TrimSpace(chi.URLParam(r, "stack_id"))

	var req mergeStackHTTPRequest
	if err := decodeOptionalJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	throughJJ := strPtrOpt(req.ThroughJJChangeID)
	if throughJJ == nil {
		throughJJ = strPtrOpt(req.UptoJJChangeID)
	}
	strategy := strings.TrimSpace(req.Strategy)
	if strategy == "" || strategy == "rebase_fast_forward" {
		strategy = hitl.MergeStrategyRebaseSerial
	}

	res, err := s.hitl.MergeStack(ctx, hitl.MergeStackRequest{
		RepoID:                     repo.ID,
		StackID:                    stackID,
		MergedByUserID:             act.User.ID,
		ActorClaims:                act.Claims,
		Strategy:                   strategy,
		ThroughJJChangeID:          throughJJ,
		ExpectedHeadRevisionIDs:    req.ExpectedHeadRevisionIDs,
		RequireCleanRebaseReverify: req.RequireCleanRebaseReverify,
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

type closeStackHTTPRequest struct {
	Reason string `json:"reason"`
}

func (s *Router) handleCloseStack(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human user required")
		return
	}
	stackID := strings.TrimSpace(chi.URLParam(r, "stack_id"))

	var req closeStackHTTPRequest
	if err := decodeOptionalJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	updated, err := s.hitl.CloseStack(ctx, repo, stackID, act.User.ID, req.Reason)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, stackResponse{
		ChangeStack: *updated,
		StackID:     updated.ID,
		Stack:       updated,
	})
}

func (s *Router) handleReopenStack(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human user required")
		return
	}
	stackID := strings.TrimSpace(chi.URLParam(r, "stack_id"))

	updated, err := s.hitl.ReopenStack(ctx, repo, stackID, act.User.ID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, stackResponse{
		ChangeStack: *updated,
		StackID:     updated.ID,
		Stack:       updated,
	})
}

func (s *Router) handleRebaseStack(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human user required")
		return
	}
	stackID := strings.TrimSpace(chi.URLParam(r, "stack_id"))

	res, err := s.hitl.RebaseStack(ctx, repo, stackID, act.User.ID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

type selectBestOfNHTTPRequest struct {
	IntentID string `json:"intent_id"`
	Rank     *int   `json:"rank"`
}

func (s *Router) handleSelectBestOfNStack(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human user required")
		return
	}
	stackID := strings.TrimSpace(chi.URLParam(r, "stack_id"))

	var req selectBestOfNHTTPRequest
	if err := decodeOptionalJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	intentID := strings.TrimSpace(req.IntentID)
	if intentID == "" {
		if st, err := s.store.GetStackByID(ctx, stackID); err == nil && st != nil && st.IntentID != nil {
			intentID = strings.TrimSpace(*st.IntentID)
		}
	}

	selected, err := s.hitl.SelectBestOfNStack(ctx, repo, intentID, stackID, req.Rank, act.User.ID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, stackResponse{
		ChangeStack: *selected,
		StackID:     selected.ID,
		Stack:       selected,
	})
}

func (s *Router) handleApplySuggestedChange(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human user required")
		return
	}
	commentID := strings.TrimSpace(chi.URLParam(r, "comment_id"))

	rev, err := s.hitl.ApplySuggestedChange(ctx, repo, commentID, act.User.ID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		*domain.ChangeRevision
		CommentID string                 `json:"comment_id"`
		Revision  *domain.ChangeRevision `json:"revision"`
	}{
		ChangeRevision: rev,
		CommentID:      commentID,
		Revision:       rev,
	})
}
