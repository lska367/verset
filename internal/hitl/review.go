package hitl

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/events"
	"github.com/lska367/verset/internal/vcs/jjengine"
)

// ReviewSubmissionRequest defines inputs to submit an Author/Approver-checked
// review decision bound strongly to a specific ChangeRevision and TreeSHA.
type ReviewSubmissionRequest struct {
	RepoID                   string
	ChangeID                 string
	JJChangeID               string
	ChangeRevisionID         string
	ReviewerUserID           string
	ReviewerAgentClaims      *domain.TokenClaims
	Decision                 domain.ReviewDecisionValue
	Body                     string
	AcknowledgeTaintedOrigin bool
	Meta                     ActorMeta
}

// ReviewSubmissionResult reports the recorded review decision and resulting review_state.
type ReviewSubmissionResult struct {
	Decision    *domain.ReviewDecision          `json:"decision"`
	ReviewState domain.ReviewState              `json:"review_state"`
	Eligibility *domain.ReviewEligibilityResult `json:"eligibility"`
}

// CreateCommentRequest defines inputs to anchor a review comment onto a change revision.
type CreateCommentRequest struct {
	RepoID            string
	ChangeID          string
	JJChangeID        string
	ChangeRevisionID  string
	ParentCommentID   *string
	AuthorUserID      string
	AuthorAgentClaims *domain.TokenClaims
	FilePath          *string
	LineStart         *int
	LineEnd           *int
	Side              *domain.CommentSide
	AnchorHunkHash    *string
	BodyMarkdown      string
	Severity          domain.CommentSeverity
	SuggestedPatch    string
	Meta              ActorMeta
}

// ListCommentsRequest defines filters for listing anchored review comments.
type ListCommentsRequest struct {
	RepoID     string
	ChangeID   string
	JJChangeID string
	RevisionID *string
	Status     *domain.CommentStatus
}

// ResolveCommentRequest defines inputs to mark a review comment resolved (Human-Only).
type ResolveCommentRequest struct {
	RepoID           string
	ChangeID         string
	JJChangeID       string
	CommentID        string
	ResolvedByUserID string
	ActorClaims      *domain.TokenClaims
	Meta             ActorMeta
}

// ResolveCommentResult summarizes a comment resolution update.
type ResolveCommentResult struct {
	CommentID        string `json:"comment_id"`
	ResolvedByUserID string `json:"resolved_by_user_id"`
	ResolvedAt       string `json:"resolved_at"`
}

// SubmitReview evaluates the Author/Approver isolation decision tree via
// auth.TokenService.AuthorizeReviewDecision and SQLite CheckReviewEligibility,
// binds the decision to (change_revision_id, tree_sha), transitions
// changes.review_state, and writes an audit ledger record.
func (s *Service) SubmitReview(ctx context.Context, req ReviewSubmissionRequest) (*ReviewSubmissionResult, error) {
	if !req.Decision.Valid() {
		return nil, fmt.Errorf("%w: invalid review decision %q", domain.ErrInvalidInput, req.Decision)
	}
	if strings.TrimSpace(req.ChangeRevisionID) == "" {
		return nil, fmt.Errorf("%w: change_revision_id is required", domain.ErrInvalidInput)
	}

	change, err := s.resolveChange(ctx, req.RepoID, req.ChangeID, req.JJChangeID)
	if err != nil {
		return nil, err
	}

	if change.ReviewState == domain.ReviewMerged && req.Decision != domain.ReviewDecisionCommented {
		return nil, fmt.Errorf("%w: change %s is already merged", domain.ErrInvalidTransition, change.JJChangeID)
	}

	rev, err := s.store.GetChangeRevisionByID(ctx, req.ChangeRevisionID)
	if err != nil {
		return nil, err
	}
	if rev.ChangeID != change.ID || rev.RepoID != change.RepoID {
		return nil, fmt.Errorf("%w: revision %s does not belong to change %s", domain.ErrInvalidInput, rev.ID, change.ID)
	}

	reviewerUserID, agentClaimsForAuth, capabilityTokenID, err := s.normalizeReviewActor(
		ctx,
		req.ReviewerUserID,
		req.ReviewerAgentClaims,
	)
	if err != nil {
		return nil, err
	}

	eligibility, err := s.auth.AuthorizeReviewDecision(ctx, auth.ReviewAuthRequest{
		RepoID:                   change.RepoID,
		ChangeID:                 change.ID,
		ReviewerUserID:           reviewerUserID,
		ReviewerAgentClaims:      agentClaimsForAuth,
		Decision:                 req.Decision,
		AcknowledgeTaintedOrigin: req.AcknowledgeTaintedOrigin,
		ClientIP:                 req.Meta.ClientIP,
		RequestID:                req.Meta.RequestID,
	})
	if err != nil {
		return nil, err
	}

	if req.Decision == domain.ReviewDecisionApproved {
		if change.CurrentRevisionID != nil && *change.CurrentRevisionID != rev.ID {
			return nil, fmt.Errorf("%w: cannot approve stale revision %s (current revision is %s)", domain.ErrConflict, rev.ID, *change.CurrentRevisionID)
		}
		if change.ConflictState != domain.ConflictClean || rev.ConflictState != domain.ConflictClean {
			return nil, fmt.Errorf("%w: cannot approve conflicted change %s", domain.ErrInvalidTransition, change.JJChangeID)
		}
	}

	var newReviewState domain.ReviewState
	switch req.Decision {
	case domain.ReviewDecisionApproved:
		newReviewState = domain.ReviewApproved
	case domain.ReviewDecisionChangesRequested:
		newReviewState = domain.ReviewChangesRequested
	case domain.ReviewDecisionCommented:
		newReviewState = change.ReviewState
	}

	if newReviewState != change.ReviewState && !domain.CanTransitionReview(change.ReviewState, newReviewState) {
		return nil, fmt.Errorf("%w: cannot transition review_state from %s to %s", domain.ErrInvalidTransition, change.ReviewState, newReviewState)
	}

	var reviewerAgentID *string
	if agentClaimsForAuth != nil && agentClaimsForAuth.AgentIdentityID != "" {
		aid := agentClaimsForAuth.AgentIdentityID
		reviewerAgentID = &aid
	}

	now := s.nowUTC()
	var decision domain.ReviewDecision

	err = s.store.WithTx(ctx, func(tx domain.Store) error {
		latestChange, err := tx.GetChangeByID(ctx, change.ID)
		if err != nil {
			return err
		}
		if req.Decision == domain.ReviewDecisionApproved {
			if latestChange.CurrentRevisionID != nil && *latestChange.CurrentRevisionID != rev.ID {
				return fmt.Errorf("%w: change revision advanced concurrently to %s", domain.ErrConflict, *latestChange.CurrentRevisionID)
			}
			if latestChange.ConflictState != domain.ConflictClean {
				return fmt.Errorf("%w: change became conflicted concurrently", domain.ErrInvalidTransition)
			}
		}

		decision = domain.ReviewDecision{
			ID:                       domain.MustNewID(),
			RepoID:                   change.RepoID,
			ChangeID:                 change.ID,
			ChangeRevisionID:         rev.ID,
			ReviewerUserID:           reviewerUserID,
			ReviewerAgentID:          reviewerAgentID,
			Decision:                 req.Decision,
			ApprovedTreeSHA:          rev.TreeSHA,
			AcknowledgeTaintedOrigin: req.AcknowledgeTaintedOrigin,
			Body:                     req.Body,
			IsSuperseded:             false,
			CreatedAt:                now,
			UpdatedAt:                now,
		}

		if err := tx.SubmitReviewDecision(ctx, &decision, newReviewState); err != nil {
			return err
		}

		s.appendAudit(ctx, tx, domain.AuditEvent{
			RepoID:            &change.RepoID,
			ActorUserID:       &reviewerUserID,
			ActorAgentID:      reviewerAgentID,
			CapabilityTokenID: capabilityTokenID,
			EventType:         "hitl.review_submitted",
			Severity:          domain.AuditSeverityInfo,
			ResourceType:      "change",
			ResourceID:        &change.ID,
			Outcome:           domain.AuditOutcomeSucceeded,
			ClientIP:          ptrIfNonEmpty(req.Meta.ClientIP),
			RequestID:         ptrIfNonEmpty(req.Meta.RequestID),
			MetadataJSON: marshalMetadata(map[string]any{
				"decision_id":                decision.ID,
				"decision":                   req.Decision,
				"change_revision_id":         rev.ID,
				"approved_tree_sha":          rev.TreeSHA,
				"new_review_state":           newReviewState,
				"acknowledge_tainted_origin": req.AcknowledgeTaintedOrigin,
				"eligibility_verdict":        eligibility.Verdict,
			}),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}

	var reviewNotify []string
	if reviewerAgentID != nil || change.OperatorID != reviewerUserID {
		if strings.TrimSpace(change.OperatorID) != "" {
			reviewNotify = []string{change.OperatorID}
		}
	}
	s.emitEvent(
		ctx,
		events.Event{
			Type:   events.EventReviewSubmitted,
			RepoID: change.RepoID,
			Payload: map[string]any{
				"decision_id":        decision.ID,
				"change_id":          change.ID,
				"jj_change_id":       change.JJChangeID,
				"stack_id":           change.StackID,
				"change_revision_id": rev.ID,
				"decision":           string(req.Decision),
				"review_state":       string(newReviewState),
				"reviewer_user_id":   reviewerUserID,
				"reviewer_agent_id":  reviewerAgentID,
			},
		},
		reviewNotify,
		fmt.Sprintf("Review submitted (%s): %s", req.Decision, change.Title),
		req.Body,
		"change",
		change.ID,
	)

	return &ReviewSubmissionResult{
		Decision:    &decision,
		ReviewState: newReviewState,
		Eligibility: eligibility,
	}, nil
}

// AddComment is an alias for CreateComment preserving backwards compatibility with
// callers using either method name.
func (s *Service) AddComment(ctx context.Context, req CreateCommentRequest) (*domain.ReviewComment, error) {
	return s.CreateComment(ctx, req)
}

// CreateComment persists a review comment anchored to (jj_change_id, change_revision_id,
// file_path, line_start, line_end, anchor_hunk_hash), with optional SuggestedPatch validation.
func (s *Service) CreateComment(ctx context.Context, req CreateCommentRequest) (*domain.ReviewComment, error) {
	if strings.TrimSpace(req.ChangeRevisionID) == "" {
		return nil, fmt.Errorf("%w: change_revision_id is required", domain.ErrInvalidInput)
	}
	if strings.TrimSpace(req.BodyMarkdown) == "" {
		return nil, fmt.Errorf("%w: body_markdown is required", domain.ErrInvalidInput)
	}
	if req.SuggestedPatch != "" {
		if _, err := validateSuggestedPatch(req.SuggestedPatch); err != nil {
			return nil, err
		}
	}

	severity := req.Severity
	if severity == "" {
		severity = domain.CommentSeverityInfo
	}
	if !severity.Valid() {
		return nil, fmt.Errorf("%w: invalid comment severity %q", domain.ErrInvalidInput, severity)
	}

	var filePath *string
	if req.FilePath != nil && strings.TrimSpace(*req.FilePath) != "" {
		cleaned, err := auth.NormalizeRepoPath(strings.TrimSpace(*req.FilePath))
		if err != nil {
			return nil, fmt.Errorf("%w: invalid file_path: %v", domain.ErrInvalidInput, err)
		}
		filePath = &cleaned
	}

	lineStart := req.LineStart
	lineEnd := req.LineEnd
	if lineStart == nil && lineEnd != nil {
		return nil, fmt.Errorf("%w: line_start is required when line_end is set", domain.ErrInvalidInput)
	}
	if lineStart != nil {
		if *lineStart < 1 {
			return nil, fmt.Errorf("%w: line_start must be >= 1", domain.ErrInvalidInput)
		}
		if lineEnd == nil {
			v := *lineStart
			lineEnd = &v
		} else if *lineEnd < *lineStart {
			return nil, fmt.Errorf("%w: line_end (%d) must be >= line_start (%d)", domain.ErrInvalidInput, *lineEnd, *lineStart)
		}
	}

	var side *domain.CommentSide
	if req.Side != nil {
		if !req.Side.Valid() {
			return nil, fmt.Errorf("%w: invalid comment side %q", domain.ErrInvalidInput, *req.Side)
		}
		sCopy := *req.Side
		side = &sCopy
	} else if lineStart != nil {
		head := domain.CommentSideHead
		side = &head
	}

	change, err := s.resolveChange(ctx, req.RepoID, req.ChangeID, req.JJChangeID)
	if err != nil {
		return nil, err
	}

	rev, err := s.store.GetChangeRevisionByID(ctx, req.ChangeRevisionID)
	if err != nil {
		return nil, err
	}
	if rev.ChangeID != change.ID || rev.RepoID != change.RepoID {
		return nil, fmt.Errorf("%w: revision %s does not belong to change %s", domain.ErrInvalidInput, rev.ID, change.ID)
	}

	var targetIntentID string
	if stack, stackErr := s.store.GetStackByID(ctx, change.StackID); stackErr == nil && stack != nil && stack.IntentID != nil {
		targetIntentID = *stack.IntentID
	}

	authorUserID, agentClaims, capabilityTokenID, err := s.normalizeReviewActor(
		ctx,
		req.AuthorUserID,
		req.AuthorAgentClaims,
	)
	if err != nil {
		return nil, err
	}

	var authorAgentID *string
	if agentClaims != nil {
		if err := s.auth.AuthorizeToolOrAction(ctx, agentClaims, auth.ActionAuthRequest{
			Action:         auth.ActionSubmitReview,
			RequiredScope:  domain.ScopeWriteReviewFeedback,
			TargetRepoID:   change.RepoID,
			TargetIntentID: targetIntentID,
			ClientIP:       req.Meta.ClientIP,
			RequestID:      req.Meta.RequestID,
		}); err != nil {
			return nil, err
		}
		if agentClaims.AgentIdentityID != "" {
			aid := agentClaims.AgentIdentityID
			authorAgentID = &aid
		}
	}

	var parentCommentID *string
	var parentAuthorUserID string
	if req.ParentCommentID != nil && strings.TrimSpace(*req.ParentCommentID) != "" {
		pid := strings.TrimSpace(*req.ParentCommentID)
		existing, err := s.store.ListReviewCommentsByChange(ctx, change.ID)
		if err != nil {
			return nil, err
		}
		found := false
		for _, c := range existing {
			if c.ID == pid {
				found = true
				parentAuthorUserID = c.AuthorUserID
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("%w: parent comment %s not found on change %s", domain.ErrNotFound, pid, change.ID)
		}
		parentCommentID = &pid
	}

	var anchorHash *string
	if req.AnchorHunkHash != nil {
		anchorHash = ptrIfNonEmpty(*req.AnchorHunkHash)
	}

	now := s.nowUTC()
	comment := domain.ReviewComment{
		ID:               domain.MustNewID(),
		RepoID:           change.RepoID,
		ChangeID:         change.ID,
		ChangeRevisionID: rev.ID,
		ParentCommentID:  parentCommentID,
		AuthorUserID:     authorUserID,
		AuthorAgentID:    authorAgentID,
		FilePath:         filePath,
		LineStart:        lineStart,
		LineEnd:          lineEnd,
		Side:             side,
		AnchorHunkHash:   anchorHash,
		BodyMarkdown:     req.BodyMarkdown,
		Severity:         severity,
		Status:           domain.CommentStatusOpen,
		SuggestedPatch:   req.SuggestedPatch,
		CreatedAt:        now,
		UpdatedAt:        now,
	}

	err = s.store.WithTx(ctx, func(tx domain.Store) error {
		if err := tx.CreateReviewComment(ctx, &comment); err != nil {
			return err
		}
		s.appendAudit(ctx, tx, domain.AuditEvent{
			RepoID:            &change.RepoID,
			ActorUserID:       &authorUserID,
			ActorAgentID:      authorAgentID,
			CapabilityTokenID: capabilityTokenID,
			EventType:         "hitl.review_comment_created",
			Severity:          domain.AuditSeverityInfo,
			ResourceType:      "review_comment",
			ResourceID:        &comment.ID,
			Outcome:           domain.AuditOutcomeSucceeded,
			ClientIP:          ptrIfNonEmpty(req.Meta.ClientIP),
			RequestID:         ptrIfNonEmpty(req.Meta.RequestID),
			MetadataJSON: marshalMetadata(map[string]any{
				"change_id":           change.ID,
				"jj_change_id":        change.JJChangeID,
				"change_revision_id":  rev.ID,
				"file_path":           filePath,
				"line_start":          lineStart,
				"line_end":            lineEnd,
				"anchor_hunk_hash":    anchorHash,
				"severity":            severity,
				"has_suggested_patch": comment.SuggestedPatch != "",
			}),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}

	var commentNotify []string
	if authorAgentID != nil || change.OperatorID != authorUserID {
		if strings.TrimSpace(change.OperatorID) != "" {
			commentNotify = append(commentNotify, change.OperatorID)
		}
	}
	if parentAuthorUserID != "" && parentAuthorUserID != authorUserID {
		commentNotify = append(commentNotify, parentAuthorUserID)
	}
	s.emitEvent(
		ctx,
		events.Event{
			Type:   events.EventCommentCreated,
			RepoID: change.RepoID,
			Payload: map[string]any{
				"comment_id":          comment.ID,
				"change_id":           change.ID,
				"jj_change_id":        change.JJChangeID,
				"stack_id":            change.StackID,
				"change_revision_id":  rev.ID,
				"author_user_id":      authorUserID,
				"author_agent_id":     authorAgentID,
				"severity":            string(severity),
				"file_path":           filePath,
				"has_suggested_patch": comment.SuggestedPatch != "",
			},
		},
		commentNotify,
		fmt.Sprintf("New %s comment on %s", severity, change.Title),
		req.BodyMarkdown,
		"review_comment",
		comment.ID,
	)

	return &comment, nil
}

// ListComments lists review comments anchored to a Change, optionally filtered
// by revision ID or status.
func (s *Service) ListComments(ctx context.Context, req ListCommentsRequest) ([]domain.ReviewComment, error) {
	if req.Status != nil && !req.Status.Valid() {
		return nil, fmt.Errorf("%w: invalid comment status %q", domain.ErrInvalidInput, *req.Status)
	}
	change, err := s.resolveChange(ctx, req.RepoID, req.ChangeID, req.JJChangeID)
	if err != nil {
		return nil, err
	}
	comments, err := s.store.ListReviewCommentsByChange(ctx, change.ID)
	if err != nil {
		return nil, err
	}
	if req.RevisionID == nil && req.Status == nil {
		return comments, nil
	}

	filtered := make([]domain.ReviewComment, 0, len(comments))
	for _, c := range comments {
		if req.RevisionID != nil && c.ChangeRevisionID != *req.RevisionID {
			continue
		}
		if req.Status != nil && c.Status != *req.Status {
			continue
		}
		filtered = append(filtered, c)
	}
	return filtered, nil
}

// ResolveComment marks an open/outdated review comment as resolved (Human-Only).
func (s *Service) ResolveComment(ctx context.Context, req ResolveCommentRequest) (*ResolveCommentResult, error) {
	if strings.TrimSpace(req.CommentID) == "" {
		return nil, fmt.Errorf("%w: comment_id is required", domain.ErrInvalidInput)
	}

	var change *domain.Change
	var repoID *string
	if strings.TrimSpace(req.RepoID) != "" {
		r := strings.TrimSpace(req.RepoID)
		repoID = &r
	}
	if strings.TrimSpace(req.ChangeID) != "" || strings.TrimSpace(req.JJChangeID) != "" {
		ch, err := s.resolveChange(ctx, req.RepoID, req.ChangeID, req.JJChangeID)
		if err != nil {
			return nil, err
		}
		change = ch
		repoID = &ch.RepoID
	}

	humanUser, err := s.resolveHumanActor(
		ctx,
		req.ResolvedByUserID,
		req.ActorClaims,
		"hitl.review_comment_resolve_denied",
		"review_comment",
		&req.CommentID,
		repoID,
		req.Meta,
	)
	if err != nil {
		return nil, err
	}

	if change != nil {
		comments, err := s.store.ListReviewCommentsByChange(ctx, change.ID)
		if err != nil {
			return nil, err
		}
		found := false
		for _, c := range comments {
			if c.ID == req.CommentID {
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("%w: comment %s not found on change %s", domain.ErrNotFound, req.CommentID, change.ID)
		}
	}

	now := s.nowUTC()
	var patTokenID *string
	if req.ActorClaims != nil && req.ActorClaims.TokenID != "" {
		tid := req.ActorClaims.TokenID
		patTokenID = &tid
	}

	err = s.store.WithTx(ctx, func(tx domain.Store) error {
		if err := tx.ResolveReviewComment(ctx, req.CommentID, humanUser.ID, now); err != nil {
			return err
		}
		s.appendAudit(ctx, tx, domain.AuditEvent{
			RepoID:            repoID,
			ActorUserID:       &humanUser.ID,
			CapabilityTokenID: patTokenID,
			EventType:         "hitl.review_comment_resolved",
			Severity:          domain.AuditSeverityInfo,
			ResourceType:      "review_comment",
			ResourceID:        &req.CommentID,
			Outcome:           domain.AuditOutcomeSucceeded,
			ClientIP:          ptrIfNonEmpty(req.Meta.ClientIP),
			RequestID:         ptrIfNonEmpty(req.Meta.RequestID),
			MetadataJSON: marshalMetadata(map[string]any{
				"resolved_by_user_id": humanUser.ID,
				"resolved_at":         now,
			}),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &ResolveCommentResult{
		CommentID:        req.CommentID,
		ResolvedByUserID: humanUser.ID,
		ResolvedAt:       now,
	}, nil
}

func (s *Service) normalizeReviewActor(
	ctx context.Context,
	userID string,
	claims *domain.TokenClaims,
) (string, *domain.TokenClaims, *string, error) {
	resolvedID := strings.TrimSpace(userID)
	var agentClaims *domain.TokenClaims
	var capabilityTokenID *string

	if claims != nil {
		if claims.TokenID != "" {
			tid := claims.TokenID
			capabilityTokenID = &tid
			tok, err := s.store.GetTokenByID(ctx, claims.TokenID)
			if err != nil {
				return "", nil, nil, err
			}
			if tok.RevokedAt != nil {
				return "", nil, nil, fmt.Errorf("%w: token %s has been revoked", domain.ErrTokenRevoked, tok.ID)
			}
		}

		if resolvedID == "" {
			resolvedID = strings.TrimSpace(claims.OperatorID)
		} else if resolvedID != strings.TrimSpace(claims.OperatorID) {
			return "", nil, nil, fmt.Errorf("%w: actor user_id does not match token operator", domain.ErrForbidden)
		}

		if claims.TokenKind == domain.TokenKindAgentCapability {
			agentClaims = claims
		}
	}

	if resolvedID == "" {
		return "", nil, nil, fmt.Errorf("%w: reviewer_user_id is required", domain.ErrInvalidInput)
	}
	user, err := s.store.GetUserByID(ctx, resolvedID)
	if err != nil {
		return "", nil, nil, err
	}
	if !user.IsActive {
		return "", nil, nil, fmt.Errorf("%w: user %s is inactive", domain.ErrForbidden, resolvedID)
	}
	return resolvedID, agentClaims, capabilityTokenID, nil
}

// ApplySuggestedChange applies an open review comment's SuggestedPatch to its Change
// via PatchApplier, records the resulting ChangeRevision, links suggestion_applied_rev_id,
// resolves the comment, marks other affected open comments outdated, and appends an audit event.
func (s *Service) ApplySuggestedChange(
	ctx context.Context,
	repo *domain.Repository,
	commentID, actorUserID string,
) (*domain.ChangeRevision, error) {
	if repo == nil || strings.TrimSpace(repo.ID) == "" {
		return nil, fmt.Errorf("%w: repository is required", domain.ErrInvalidInput)
	}
	commentID = strings.TrimSpace(commentID)
	if commentID == "" {
		return nil, fmt.Errorf("%w: comment_id is required", domain.ErrInvalidInput)
	}
	if s.patchApplier == nil {
		return nil, errors.New("hitl: patch applier dependency is required for ApplySuggestedChange")
	}
	cw, ok := s.store.(domain.ChangeWorkflowStore)
	if !ok {
		return nil, errors.New("hitl: store does not implement domain.ChangeWorkflowStore")
	}

	humanUser, err := s.resolveHumanActor(
		ctx,
		actorUserID,
		nil,
		"hitl.suggestion_apply_denied",
		"review_comment",
		&commentID,
		&repo.ID,
		ActorMeta{},
	)
	if err != nil {
		return nil, err
	}

	comment, err := cw.GetReviewCommentByID(ctx, commentID)
	if err != nil {
		return nil, err
	}
	if comment.RepoID != repo.ID {
		return nil, fmt.Errorf("%w: comment %s does not belong to repository %s", domain.ErrNotFound, comment.ID, repo.ID)
	}
	if strings.TrimSpace(comment.SuggestedPatch) == "" {
		return nil, fmt.Errorf("%w: comment %s has no suggested_patch", domain.ErrInvalidInput, comment.ID)
	}
	if strings.TrimSpace(comment.SuggestionAppliedRevID) != "" {
		return nil, fmt.Errorf("%w: comment %s suggestion already applied in revision %s", domain.ErrConflict, comment.ID, comment.SuggestionAppliedRevID)
	}
	if comment.Status != domain.CommentStatusOpen {
		return nil, fmt.Errorf("%w: comment %s status is %s, expected open", domain.ErrInvalidTransition, comment.ID, comment.Status)
	}

	affectedPaths, err := validateSuggestedPatch(comment.SuggestedPatch)
	if err != nil {
		return nil, err
	}
	if comment.FilePath != nil && strings.TrimSpace(*comment.FilePath) != "" {
		affectedPaths = normalizeUniquePaths(append(affectedPaths, *comment.FilePath))
	}

	change, err := s.store.GetChangeByID(ctx, comment.ChangeID)
	if err != nil {
		return nil, err
	}
	if change.ReviewState == domain.ReviewMerged {
		return nil, fmt.Errorf("%w: cannot apply suggested change to merged change %s", domain.ErrInvalidTransition, change.JJChangeID)
	}
	stack, err := s.store.GetStackByID(ctx, change.StackID)
	if err != nil {
		return nil, err
	}
	if stack.Status != domain.StackOpen {
		return nil, fmt.Errorf("%w: stack %s status is %s, expected open", domain.ErrInvalidTransition, stack.ID, stack.Status)
	}

	patchText := comment.SuggestedPatch
	if !strings.HasSuffix(patchText, "\n") {
		patchText += "\n"
	}

	patchRes, err := s.patchApplier.ApplyPatch(ctx, jjengine.ApplyPatchRequest{
		RepoID:                 repo.ID,
		IntentID:               stack.IntentID,
		StackID:                &stack.ID,
		TargetJJChangeID:       &change.JJChangeID,
		ExpectedBaseRevisionID: change.CurrentRevisionID,
		Title:                  change.Title,
		Description:            change.Description,
		PatchMode:              "unified_diff",
		UnifiedDiff:            patchText,
		OperatorID:             humanUser.ID,
	})
	if err != nil {
		return nil, err
	}
	if patchRes == nil {
		return nil, errors.New("hitl: patch applier returned nil result")
	}

	now := s.nowUTC()
	var resultRev *domain.ChangeRevision
	var outdatedCount int64

	err = s.store.WithTx(ctx, func(tx domain.Store) error {
		cwTx, ok := tx.(domain.ChangeWorkflowStore)
		if !ok {
			return errors.New("hitl: transactional store does not implement domain.ChangeWorkflowStore")
		}

		latestComment, err := cwTx.GetReviewCommentByID(ctx, comment.ID)
		if err != nil {
			return err
		}
		if strings.TrimSpace(latestComment.SuggestionAppliedRevID) != "" {
			return fmt.Errorf("%w: comment %s suggestion applied concurrently", domain.ErrConflict, latestComment.ID)
		}
		if latestComment.Status != domain.CommentStatusOpen {
			return fmt.Errorf("%w: comment %s status changed concurrently to %s", domain.ErrConflict, latestComment.ID, latestComment.Status)
		}

		if strings.TrimSpace(patchRes.RevisionID) != "" {
			if existingRev, getErr := tx.GetChangeRevisionByID(ctx, patchRes.RevisionID); getErr == nil {
				resultRev = existingRev
			} else if !errors.Is(getErr, domain.ErrNotFound) {
				return getErr
			}
		}

		if resultRev == nil {
			latestChange, err := tx.GetChangeByID(ctx, change.ID)
			if err != nil {
				return err
			}
			revID := strings.TrimSpace(patchRes.RevisionID)
			if revID == "" {
				revID = domain.MustNewID()
			}
			revNo := patchRes.RevisionNo
			if revNo <= latestChange.CurrentRevisionNo {
				revNo = latestChange.CurrentRevisionNo + 1
			}
			commitSHA := strings.TrimSpace(patchRes.CommitSHA)
			if commitSHA == "" {
				commitSHA = latestChange.CurrentCommitSHA
			}
			treeSHA := strings.TrimSpace(patchRes.TreeSHA)
			if treeSHA == "" {
				treeSHA = latestChange.CurrentTreeSHA
			}
			conflictState := patchRes.ConflictState
			if !conflictState.Valid() {
				conflictState = domain.ConflictClean
			}

			createdRev := domain.ChangeRevision{
				ID:               revID,
				RepoID:           repo.ID,
				ChangeID:         latestChange.ID,
				RevisionNo:       revNo,
				CommitSHA:        commitSHA,
				TreeSHA:          treeSHA,
				ParentCommitSHAs: []string{},
				JJOpID:           ptrIfNonEmpty(patchRes.JJOpID),
				OperatorID:       humanUser.ID,
				ChangeSource:     domain.ChangeSourceMCP,
				ConflictState:    conflictState,
				IsDivergent:      false,
				TaintedOrigin:    latestChange.TaintedOrigin || patchRes.TaintedOrigin,
				CommitMessage:    latestChange.Title,
				TouchedPaths:     affectedPaths,
				ProvenanceJSON: marshalMetadata(map[string]any{
					"source":             "suggested_change",
					"comment_id":         comment.ID,
					"applied_by_user_id": humanUser.ID,
				}),
				CreatedAt: now,
			}
			if err := tx.CreateChangeRevision(ctx, &createdRev); err != nil {
				return err
			}
			latestChange.CurrentRevisionID = &createdRev.ID
			latestChange.CurrentRevisionNo = createdRev.RevisionNo
			latestChange.CurrentCommitSHA = createdRev.CommitSHA
			latestChange.CurrentTreeSHA = createdRev.TreeSHA
			latestChange.ConflictState = conflictState
			if patchRes.ConflictPaths != nil {
				latestChange.ConflictPaths = patchRes.ConflictPaths
			}
			latestChange.UpdatedAt = now
			if err := tx.UpdateChange(ctx, latestChange); err != nil {
				return err
			}
			resultRev = &createdRev
		}

		if err := cwTx.UpdateCommentSuggestionApplied(ctx, comment.ID, resultRev.ID); err != nil {
			return err
		}
		if err := tx.ResolveReviewComment(ctx, comment.ID, humanUser.ID, now); err != nil {
			return err
		}

		// ResolveReviewComment already set comment.ID -> 'resolved', so this marks
		// only other open comments anchored to the modified files as 'outdated'.
		outdatedCount, err = cwTx.MarkCommentsOutdatedForChange(ctx, change.ID, affectedPaths)
		if err != nil {
			return err
		}

		s.appendAudit(ctx, tx, domain.AuditEvent{
			RepoID:       &repo.ID,
			ActorUserID:  &humanUser.ID,
			EventType:    "hitl.suggestion_applied",
			Severity:     domain.AuditSeverityInfo,
			ResourceType: "review_comment",
			ResourceID:   &comment.ID,
			Outcome:      domain.AuditOutcomeSucceeded,
			MetadataJSON: marshalMetadata(map[string]any{
				"change_id":         change.ID,
				"jj_change_id":      change.JJChangeID,
				"new_revision_id":   resultRev.ID,
				"new_revision_no":   resultRev.RevisionNo,
				"affected_paths":    affectedPaths,
				"outdated_comments": outdatedCount,
			}),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}

	s.emitEvent(
		ctx,
		events.Event{
			Type:   events.EventCommentSuggestionApplied,
			RepoID: repo.ID,
			Payload: map[string]any{
				"comment_id":        comment.ID,
				"change_id":         change.ID,
				"jj_change_id":      change.JJChangeID,
				"stack_id":          change.StackID,
				"new_revision_id":   resultRev.ID,
				"new_revision_no":   resultRev.RevisionNo,
				"applied_by_user_id": humanUser.ID,
				"outdated_comments": outdatedCount,
			},
		},
		notifyIfDifferent(comment.AuthorUserID, humanUser.ID),
		fmt.Sprintf("Suggested change applied on %s", change.Title),
		fmt.Sprintf("Suggested patch from comment %s was applied as revision #%d.", comment.ID, resultRev.RevisionNo),
		"review_comment",
		comment.ID,
	)

	return resultRev, nil
}

// MarkOutdatedCommentsForChange transitions open line-anchored comments on changeID
// whose file_path matches any path in changedPaths to status = 'outdated'.
func (s *Service) MarkOutdatedCommentsForChange(
	ctx context.Context,
	changeID string,
	changedPaths []string,
) (int64, error) {
	changeID = strings.TrimSpace(changeID)
	if changeID == "" {
		return 0, fmt.Errorf("%w: change_id is required", domain.ErrInvalidInput)
	}
	cw, ok := s.store.(domain.ChangeWorkflowStore)
	if !ok {
		return 0, errors.New("hitl: store does not implement domain.ChangeWorkflowStore")
	}

	normalized := make([]string, 0, len(changedPaths))
	for _, raw := range changedPaths {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if cleaned, err := auth.NormalizeRepoPath(trimmed); err == nil {
			normalized = append(normalized, cleaned)
		} else {
			normalized = append(normalized, trimmed)
		}
	}
	normalized = normalizeUniquePaths(normalized)
	if len(normalized) == 0 {
		return 0, nil
	}
	return cw.MarkCommentsOutdatedForChange(ctx, changeID, normalized)
}

func validateSuggestedPatch(patch string) ([]string, error) {
	if strings.TrimSpace(patch) == "" {
		return nil, fmt.Errorf("%w: suggested_patch must be a non-empty unified diff", domain.ErrInvalidInput)
	}
	if strings.Contains(patch, "GIT binary patch") || strings.Contains(patch, "\nBinary files ") {
		return nil, fmt.Errorf("%w: binary patches are not supported in suggested_patch", domain.ErrInvalidInput)
	}

	var rawPaths []string
	hasHunkOrOp := false
	addPath := func(p string) {
		p = strings.TrimSpace(p)
		if idx := strings.IndexByte(p, '\t'); idx >= 0 {
			p = strings.TrimSpace(p[:idx])
		}
		if p == "" || p == "/dev/null" {
			return
		}
		p = strings.TrimPrefix(p, "a/")
		p = strings.TrimPrefix(p, "b/")
		rawPaths = append(rawPaths, p)
	}

	for _, line := range strings.Split(patch, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.HasPrefix(line, "new file mode 120000") ||
			(strings.HasPrefix(line, "index ") && strings.HasSuffix(line, " 120000")) {
			return nil, fmt.Errorf("%w: symlink mode 120000 is disallowed in suggested_patch", domain.ErrInvalidInput)
		}
		switch {
		case strings.HasPrefix(line, "@@ "):
			hasHunkOrOp = true
		case strings.HasPrefix(line, "new file mode "),
			strings.HasPrefix(line, "deleted file mode "),
			strings.HasPrefix(line, "rename to "):
			hasHunkOrOp = true
			if strings.HasPrefix(line, "rename to ") {
				addPath(strings.TrimPrefix(line, "rename to "))
			}
		case strings.HasPrefix(line, "rename from "):
			addPath(strings.TrimPrefix(line, "rename from "))
		case strings.HasPrefix(line, "diff --git "):
			parts := strings.SplitN(strings.TrimPrefix(line, "diff --git "), " ", 2)
			if len(parts) == 2 {
				addPath(parts[0])
				addPath(parts[1])
			}
		case strings.HasPrefix(line, "--- "):
			addPath(strings.TrimPrefix(line, "--- "))
		case strings.HasPrefix(line, "+++ "):
			addPath(strings.TrimPrefix(line, "+++ "))
		}
	}

	rawPaths = normalizeUniquePaths(rawPaths)
	if len(rawPaths) == 0 || !hasHunkOrOp {
		return nil, fmt.Errorf("%w: suggested_patch must be a valid unified diff with file headers and hunk", domain.ErrInvalidInput)
	}

	cleaned := make([]string, 0, len(rawPaths))
	for _, p := range rawPaths {
		norm, err := auth.NormalizeRepoPath(p)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid path %q in suggested_patch: %v", domain.ErrInvalidInput, p, err)
		}
		if norm == ".git" || strings.HasPrefix(norm, ".git/") ||
			norm == ".jj" || strings.HasPrefix(norm, ".jj/") ||
			norm == ".verset" || strings.HasPrefix(norm, ".verset/") {
			return nil, fmt.Errorf("%w: protected internal path %q in suggested_patch", domain.ErrPathDenied, norm)
		}
		cleaned = append(cleaned, norm)
	}
	return normalizeUniquePaths(cleaned), nil
}
