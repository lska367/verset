package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/lska367/verset/internal/domain"
)

const reviewEligibilitySQL = `
SELECT
    c.id AS change_id,
    CASE
        WHEN ? IS NOT NULL AND ? = 'approved'
            THEN 'DENY_AGENT_APPROVAL_FORBIDDEN'
        WHEN ? IS NOT NULL AND c.agent_identity_id = ?
            THEN 'DENY_SAME_AGENT_SELF_REVIEW'
        WHEN ? = 'approved'
             AND ? IS NULL
             AND c.agent_identity_id IS NULL
             AND c.operator_id = ?
             AND ? = 0
            THEN 'DENY_HUMAN_SELF_APPROVAL'
        WHEN ? = 'approved'
             AND ? IS NULL
             AND c.tainted_origin = 1
             AND ? = 0
            THEN 'DENY_TAINTED_ORIGIN_ACK_REQUIRED'
        WHEN ? = 'approved'
             AND ? IS NULL
             AND c.agent_identity_id IS NOT NULL
             AND c.operator_id = ?
             AND (? = 0 OR ? = 1)
            THEN 'DENY_REQUIRES_INDEPENDENT_HUMAN_APPROVER'
        ELSE 'ALLOW'
    END AS eligibility_verdict
FROM changes c
WHERE c.id = ?`

// CheckReviewEligibility runs the canonical Author/Approver isolation SQL check from
// docs/design/01-database-schema.md §6.3 prior to accepting a review decision.
func (s *Store) CheckReviewEligibility(ctx context.Context, params domain.ReviewEligibilityParams) (*domain.ReviewEligibilityResult, error) {
	if strings.TrimSpace(params.ChangeID) == "" || strings.TrimSpace(params.ReviewerUserID) == "" {
		return nil, fmt.Errorf("%w: change_id and reviewer_user_id are required", domain.ErrInvalidInput)
	}
	if !params.Decision.Valid() {
		return nil, fmt.Errorf("%w: invalid decision %q", domain.ErrInvalidInput, params.Decision)
	}

	agentArg := nullStr(params.ReviewerAgentID)
	decisionStr := string(params.Decision)
	allowOpAgent := boolToInt(params.AllowOperatorApproveAgent)
	allowHumanSelf := boolToInt(params.AllowHumanSelfApprove)
	reqIndep := boolToInt(params.RequiresIndependentHuman)
	ackTainted := boolToInt(params.AcknowledgeTaintedOrigin)

	var (
		res     domain.ReviewEligibilityResult
		verdict string
	)
	err := s.r().QueryRowContext(ctx, reviewEligibilitySQL,
		agentArg, decisionStr,
		agentArg, agentArg,
		decisionStr, agentArg, params.ReviewerUserID, allowHumanSelf,
		decisionStr, agentArg, ackTainted,
		decisionStr, agentArg, params.ReviewerUserID, allowOpAgent, reqIndep,
		params.ChangeID,
	).Scan(&res.ChangeID, &verdict)
	if err != nil {
		return nil, mapErr(err)
	}
	res.Verdict = domain.ReviewEligibilityVerdict(verdict)
	return &res, nil
}

const reviewDecisionColumns = `
	id, repo_id, change_id, change_revision_id, reviewer_user_id, reviewer_agent_id,
	decision, approved_tree_sha, acknowledge_tainted_origin, body, is_superseded, created_at, updated_at`

func scanReviewDecision(sc rowScanner) (*domain.ReviewDecision, error) {
	var (
		rd             domain.ReviewDecision
		agentID        sql.NullString
		decision       string
		ackTainted     int
		isSuperseded   int
	)
	err := sc.Scan(
		&rd.ID,
		&rd.RepoID,
		&rd.ChangeID,
		&rd.ChangeRevisionID,
		&rd.ReviewerUserID,
		&agentID,
		&decision,
		&rd.ApprovedTreeSHA,
		&ackTainted,
		&rd.Body,
		&isSuperseded,
		&rd.CreatedAt,
		&rd.UpdatedAt,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	rd.ReviewerAgentID = strPtr(agentID)
	rd.Decision = domain.ReviewDecisionValue(decision)
	rd.AcknowledgeTaintedOrigin = ackTainted == 1
	rd.IsSuperseded = isSuperseded == 1
	return &rd, nil
}

// SubmitReviewDecision atomically supersedes any active decision from the same reviewer
// on the Change, records the new review_decisions row, and updates changes.review_state.
func (s *Store) SubmitReviewDecision(ctx context.Context, decision *domain.ReviewDecision, newReviewState domain.ReviewState) error {
	if decision == nil || strings.TrimSpace(decision.ID) == "" || strings.TrimSpace(decision.RepoID) == "" ||
		strings.TrimSpace(decision.ChangeID) == "" || strings.TrimSpace(decision.ChangeRevisionID) == "" ||
		strings.TrimSpace(decision.ReviewerUserID) == "" {
		return fmt.Errorf("%w: review decision required fields missing", domain.ErrInvalidInput)
	}
	if !decision.Decision.Valid() || !newReviewState.Valid() {
		return fmt.Errorf("%w: invalid review decision or review_state", domain.ErrInvalidInput)
	}
	if decision.ReviewerAgentID != nil && decision.Decision == domain.ReviewDecisionApproved {
		return fmt.Errorf("%w: agent identities cannot submit approved decisions", domain.ErrSelfApprovalForbidden)
	}

	return s.WithTx(ctx, func(tx domain.Store) error {
		st := tx.(*Store)
		if decision.ReviewerAgentID == nil {
			if _, err := st.w().ExecContext(ctx, `
				UPDATE review_decisions
				SET is_superseded = 1, updated_at = ?
				WHERE change_id = ? AND reviewer_user_id = ? AND reviewer_agent_id IS NULL AND is_superseded = 0`,
				decision.UpdatedAt, decision.ChangeID, decision.ReviewerUserID,
			); err != nil {
				return mapErr(err)
			}
		} else {
			if _, err := st.w().ExecContext(ctx, `
				UPDATE review_decisions
				SET is_superseded = 1, updated_at = ?
				WHERE change_id = ? AND reviewer_agent_id = ? AND is_superseded = 0`,
				decision.UpdatedAt, decision.ChangeID, *decision.ReviewerAgentID,
			); err != nil {
				return mapErr(err)
			}
		}

		_, err := st.w().ExecContext(ctx, `
			INSERT INTO review_decisions (
				id, repo_id, change_id, change_revision_id, reviewer_user_id, reviewer_agent_id,
				decision, approved_tree_sha, acknowledge_tainted_origin, body, is_superseded, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			decision.ID,
			decision.RepoID,
			decision.ChangeID,
			decision.ChangeRevisionID,
			decision.ReviewerUserID,
			nullStr(decision.ReviewerAgentID),
			string(decision.Decision),
			decision.ApprovedTreeSHA,
			boolToInt(decision.AcknowledgeTaintedOrigin),
			decision.Body,
			boolToInt(decision.IsSuperseded),
			decision.CreatedAt,
			decision.UpdatedAt,
		)
		if err != nil {
			return mapErr(err)
		}

		res, err := st.w().ExecContext(ctx, `
			UPDATE changes SET review_state = ?, updated_at = ? WHERE id = ?`,
			string(newReviewState), decision.UpdatedAt, decision.ChangeID,
		)
		if err != nil {
			return mapErr(err)
		}
		return requireAffected(res)
	})
}

// ListReviewDecisionsByChange lists all review decisions recorded against a Change.
func (s *Store) ListReviewDecisionsByChange(ctx context.Context, changeID string) ([]domain.ReviewDecision, error) {
	rows, err := s.r().QueryContext(ctx, `
		SELECT `+reviewDecisionColumns+`
		FROM review_decisions
		WHERE change_id = ?
		ORDER BY created_at DESC, id DESC`, changeID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []domain.ReviewDecision
	for rows.Next() {
		item, err := scanReviewDecision(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *item)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

const reviewCommentColumns = `
	id, repo_id, change_id, change_revision_id, parent_comment_id,
	author_user_id, author_agent_id, file_path, line_start, line_end, side,
	anchor_hunk_hash, body_markdown, severity, status, resolved_by_user_id, resolved_at,
	suggested_patch, suggestion_applied_rev_id,
	created_at, updated_at`

func scanReviewComment(sc rowScanner) (*domain.ReviewComment, error) {
	var (
		rc          domain.ReviewComment
		parentID    sql.NullString
		authorAgent sql.NullString
		filePath    sql.NullString
		lineStart   sql.NullInt64
		lineEnd     sql.NullInt64
		side        sql.NullString
		anchorHash  sql.NullString
		severity    string
		status      string
		resolvedBy  sql.NullString
		resolvedAt  sql.NullString
	)
	err := sc.Scan(
		&rc.ID,
		&rc.RepoID,
		&rc.ChangeID,
		&rc.ChangeRevisionID,
		&parentID,
		&rc.AuthorUserID,
		&authorAgent,
		&filePath,
		&lineStart,
		&lineEnd,
		&side,
		&anchorHash,
		&rc.BodyMarkdown,
		&severity,
		&status,
		&resolvedBy,
		&resolvedAt,
		&rc.SuggestedPatch,
		&rc.SuggestionAppliedRevID,
		&rc.CreatedAt,
		&rc.UpdatedAt,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	rc.ParentCommentID = strPtr(parentID)
	rc.AuthorAgentID = strPtr(authorAgent)
	rc.FilePath = strPtr(filePath)
	rc.LineStart = intPtr(lineStart)
	rc.LineEnd = intPtr(lineEnd)
	if side.Valid {
		sVal := domain.CommentSide(side.String)
		rc.Side = &sVal
	}
	rc.AnchorHunkHash = strPtr(anchorHash)
	rc.Severity = domain.CommentSeverity(severity)
	rc.Status = domain.CommentStatus(status)
	rc.ResolvedByUserID = strPtr(resolvedBy)
	rc.ResolvedAt = strPtr(resolvedAt)
	return &rc, nil
}

// CreateReviewComment inserts a new change-level or line-anchored review comment.
func (s *Store) CreateReviewComment(ctx context.Context, comment *domain.ReviewComment) error {
	if comment == nil || strings.TrimSpace(comment.ID) == "" || strings.TrimSpace(comment.RepoID) == "" ||
		strings.TrimSpace(comment.ChangeID) == "" || strings.TrimSpace(comment.ChangeRevisionID) == "" ||
		strings.TrimSpace(comment.AuthorUserID) == "" {
		return fmt.Errorf("%w: review comment required fields missing", domain.ErrInvalidInput)
	}
	if !comment.Severity.Valid() || !comment.Status.Valid() {
		return fmt.Errorf("%w: invalid review comment enum", domain.ErrInvalidInput)
	}
	var sideStr *string
	if comment.Side != nil {
		if !comment.Side.Valid() {
			return fmt.Errorf("%w: invalid comment side %q", domain.ErrInvalidInput, *comment.Side)
		}
		v := string(*comment.Side)
		sideStr = &v
	}

	_, err := s.w().ExecContext(ctx, `
		INSERT INTO review_comments (
			id, repo_id, change_id, change_revision_id, parent_comment_id,
			author_user_id, author_agent_id, file_path, line_start, line_end, side,
			anchor_hunk_hash, body_markdown, severity, status, resolved_by_user_id, resolved_at,
			suggested_patch, suggestion_applied_rev_id,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		comment.ID,
		comment.RepoID,
		comment.ChangeID,
		comment.ChangeRevisionID,
		nullStr(comment.ParentCommentID),
		comment.AuthorUserID,
		nullStr(comment.AuthorAgentID),
		nullStr(comment.FilePath),
		nullInt(comment.LineStart),
		nullInt(comment.LineEnd),
		nullStr(sideStr),
		nullStr(comment.AnchorHunkHash),
		comment.BodyMarkdown,
		string(comment.Severity),
		string(comment.Status),
		nullStr(comment.ResolvedByUserID),
		nullStr(comment.ResolvedAt),
		comment.SuggestedPatch,
		comment.SuggestionAppliedRevID,
		comment.CreatedAt,
		comment.UpdatedAt,
	)
	return mapErr(err)
}

// ListReviewCommentsByChange lists all review comments on a Change chronologically.
func (s *Store) ListReviewCommentsByChange(ctx context.Context, changeID string) ([]domain.ReviewComment, error) {
	rows, err := s.r().QueryContext(ctx, `
		SELECT `+reviewCommentColumns+`
		FROM review_comments
		WHERE change_id = ?
		ORDER BY created_at ASC, id ASC`, changeID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []domain.ReviewComment
	for rows.Next() {
		item, err := scanReviewComment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *item)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

// ResolveReviewComment marks an open review comment as resolved.
func (s *Store) ResolveReviewComment(ctx context.Context, commentID, resolvedByUserID, resolvedAt string) error {
	res, err := s.w().ExecContext(ctx, `
		UPDATE review_comments
		SET status = 'resolved', resolved_by_user_id = ?, resolved_at = ?, updated_at = ?
		WHERE id = ?`,
		resolvedByUserID, resolvedAt, resolvedAt, commentID,
	)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}

// GetReviewCommentByID fetches a single review comment by UUIDv7 ID.
func (s *Store) GetReviewCommentByID(ctx context.Context, commentID string) (*domain.ReviewComment, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+reviewCommentColumns+` FROM review_comments WHERE id = ?`, commentID)
	return scanReviewComment(row)
}

// MarkCommentsOutdatedForChange transitions open line-anchored comments on changeID whose
// file_path matches any entry in affectedPaths to status = 'outdated'.
func (s *Store) MarkCommentsOutdatedForChange(ctx context.Context, changeID string, affectedPaths []string) (int64, error) {
	if strings.TrimSpace(changeID) == "" {
		return 0, fmt.Errorf("%w: change_id is required", domain.ErrInvalidInput)
	}
	seen := make(map[string]struct{}, len(affectedPaths))
	paths := make([]string, 0, len(affectedPaths))
	for _, p := range affectedPaths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		paths = append(paths, p)
	}
	if len(paths) == 0 {
		return 0, nil
	}

	placeholders := make([]string, len(paths))
	args := make([]any, 0, len(paths)+2)
	args = append(args, domain.NowUTC(), changeID)
	for i, p := range paths {
		placeholders[i] = "?"
		args = append(args, p)
	}

	res, err := s.w().ExecContext(ctx, `
		UPDATE review_comments
		SET status = 'outdated', updated_at = ?
		WHERE change_id = ?
		  AND status = 'open'
		  AND file_path IN (`+strings.Join(placeholders, ",")+`)`,
		args...,
	)
	if err != nil {
		return 0, mapErr(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("sqlite: rows affected: %w", err)
	}
	return n, nil
}

// UpdateCommentSuggestionApplied records the ChangeRevision ID that applied a comment's suggested_patch.
func (s *Store) UpdateCommentSuggestionApplied(ctx context.Context, commentID, revID string) error {
	if strings.TrimSpace(commentID) == "" || strings.TrimSpace(revID) == "" {
		return fmt.Errorf("%w: comment_id and rev_id are required", domain.ErrInvalidInput)
	}
	res, err := s.w().ExecContext(ctx, `
		UPDATE review_comments
		SET suggestion_applied_rev_id = ?, updated_at = ?
		WHERE id = ?`,
		revID, domain.NowUTC(), commentID,
	)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}

const mergeGateSQL = `
SELECT
    c.id AS change_id,
    c.position,
    c.jj_change_id,
    c.conflict_state,
    CASE WHEN c.conflict_state = 'clean' THEN 1 ELSE 0 END AS is_conflict_clean,
    EXISTS (
        SELECT 1
        FROM review_decisions rd
        WHERE rd.change_id = c.id
          AND rd.is_superseded = 0
          AND rd.reviewer_agent_id IS NULL
          AND rd.decision = 'approved'
          AND rd.approved_tree_sha = c.current_tree_sha
          AND (c.tainted_origin = 0 OR rd.acknowledge_tainted_origin = 1)
          AND (
              (c.agent_identity_id IS NOT NULL AND ? = 1 AND ? = 0)
              OR rd.reviewer_user_id != c.operator_id
              OR (? = 1 AND c.agent_identity_id IS NULL)
          )
    ) AS has_valid_human_approval,
    NOT EXISTS (
        SELECT 1
        FROM review_decisions rd
        WHERE rd.change_id = c.id
          AND rd.is_superseded = 0
          AND rd.decision = 'changes_requested'
    ) AS no_blocking_changes_requested,
    NOT EXISTS (
        SELECT 1
        FROM review_comments rc
        WHERE rc.change_id = c.id
          AND rc.severity = 'blocking'
          AND rc.status = 'open'
    ) AS no_open_blocking_comments,
    CASE
        WHEN ? = 0 THEN 1
        ELSE EXISTS (
            SELECT 1
            FROM verification_bundles vb
            WHERE vb.id = (
                SELECT vb2.id
                FROM verification_bundles vb2
                WHERE vb2.change_id = c.id
                  AND vb2.tree_sha = c.current_tree_sha
                ORDER BY vb2.created_at DESC, vb2.id DESC
                LIMIT 1
            )
              AND vb.status = 'passed'
        )
    END AS has_latest_passed_verification,
    CASE
        WHEN cs.intent_id IS NULL THEN 1
        WHEN i.status = 'abandoned' THEN 0
        WHEN ? = 1 AND i.origin_kind != 'implicit_git_push' AND i.plan_approved_at IS NULL THEN 0
        ELSE 1
    END AS intent_gate_satisfied
FROM changes c
JOIN change_stacks cs ON cs.id = c.stack_id
LEFT JOIN intents i ON i.id = cs.intent_id
WHERE c.stack_id = ?
  AND cs.status = 'open'
ORDER BY c.position ASC, c.id ASC`

// EvaluateMergeGate runs the authoritative stack-level Merge Gate SQL query
// across every ordered Change in the stack before transitioning open -> merging.
func (s *Store) EvaluateMergeGate(ctx context.Context, params domain.MergeGateParams) (*domain.MergeGateResult, error) {
	if strings.TrimSpace(params.StackID) == "" {
		return nil, fmt.Errorf("%w: stack_id is required", domain.ErrInvalidInput)
	}

	var stackStatus string
	if err := s.r().QueryRowContext(ctx, `SELECT status FROM change_stacks WHERE id = ?`, params.StackID).Scan(&stackStatus); err != nil {
		return nil, mapErr(err)
	}
	if domain.StackStatus(stackStatus) != domain.StackOpen {
		return &domain.MergeGateResult{
			StackID: params.StackID,
			Passed:  false,
			Changes: []domain.MergeGateChangeCheck{},
		}, nil
	}

	allowOpAgent := boolToInt(params.AllowOperatorApproveAgent)
	allowHumanSelf := boolToInt(params.AllowHumanSelfApprove)
	reqIndep := boolToInt(params.RequiresIndependentHuman)
	reqVerify := boolToInt(params.RequireVerification)
	reqPlanGate := boolToInt(params.RequirePlanGate)

	rows, err := s.r().QueryContext(ctx, mergeGateSQL,
		allowOpAgent, reqIndep, allowHumanSelf,
		reqVerify,
		reqPlanGate,
		params.StackID,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var checks []domain.MergeGateChangeCheck
	allPassed := true
	for rows.Next() {
		var (
			chk             domain.MergeGateChangeCheck
			conflictState   string
			cleanInt        int
			approvedInt     int
			noReqInt        int
			noBlockCommInt  int
			verPassedInt    int
			intentGateInt   int
		)
		if err := rows.Scan(
			&chk.ChangeID,
			&chk.Position,
			&chk.JJChangeID,
			&conflictState,
			&cleanInt,
			&approvedInt,
			&noReqInt,
			&noBlockCommInt,
			&verPassedInt,
			&intentGateInt,
		); err != nil {
			return nil, mapErr(err)
		}
		chk.ConflictState = domain.ConflictState(conflictState)
		chk.IsConflictClean = cleanInt == 1
		chk.HasValidHumanApproval = approvedInt == 1
		chk.NoBlockingChangesRequested = noReqInt == 1
		chk.NoOpenBlockingComments = noBlockCommInt == 1
		chk.HasLatestPassedVerification = verPassedInt == 1
		chk.IntentGateSatisfied = intentGateInt == 1
		if !chk.Passed() {
			allPassed = false
		}
		checks = append(checks, chk)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	if len(checks) == 0 {
		allPassed = false
	}

	return &domain.MergeGateResult{
		StackID: params.StackID,
		Passed:  allPassed,
		Changes: checks,
	}, nil
}
