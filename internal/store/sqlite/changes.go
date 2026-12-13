package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/lska367/verset/internal/domain"
)

const stackColumns = `
	id, repo_id, intent_id, sequence_no, title, description, target_branch,
	base_commit_sha, status, source_kind, source_ref, operator_id, agent_identity_id,
	is_selected, rank, head_jj_change_id, merge_commit_sha, merged_by_user_id,
	merged_at, closed_at, created_at, updated_at`

func scanStack(sc rowScanner) (*domain.ChangeStack, error) {
	var (
		cs             domain.ChangeStack
		intentID       sql.NullString
		status         string
		sourceKind     string
		sourceRef      sql.NullString
		agentID        sql.NullString
		isSelected     int
		rank           sql.NullInt64
		headJJChangeID sql.NullString
		mergeCommit    sql.NullString
		mergedBy       sql.NullString
		mergedAt       sql.NullString
		closedAt       sql.NullString
	)
	err := sc.Scan(
		&cs.ID,
		&cs.RepoID,
		&intentID,
		&cs.SequenceNo,
		&cs.Title,
		&cs.Description,
		&cs.TargetBranch,
		&cs.BaseCommitSHA,
		&status,
		&sourceKind,
		&sourceRef,
		&cs.OperatorID,
		&agentID,
		&isSelected,
		&rank,
		&headJJChangeID,
		&mergeCommit,
		&mergedBy,
		&mergedAt,
		&closedAt,
		&cs.CreatedAt,
		&cs.UpdatedAt,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	cs.IntentID = strPtr(intentID)
	cs.Status = domain.StackStatus(status)
	cs.SourceKind = domain.StackSourceKind(sourceKind)
	cs.SourceRef = strPtr(sourceRef)
	cs.AgentIdentityID = strPtr(agentID)
	cs.IsSelected = isSelected == 1
	cs.Rank = intPtr(rank)
	cs.HeadJJChangeID = strPtr(headJJChangeID)
	cs.MergeCommitSHA = strPtr(mergeCommit)
	cs.MergedByUserID = strPtr(mergedBy)
	cs.MergedAt = strPtr(mergedAt)
	cs.ClosedAt = strPtr(closedAt)
	return &cs, nil
}

// CreateStack inserts a new ChangeStack, allocating sequence_no automatically when SequenceNo == 0.
func (s *Store) CreateStack(ctx context.Context, stack *domain.ChangeStack) error {
	if stack == nil || strings.TrimSpace(stack.ID) == "" || strings.TrimSpace(stack.RepoID) == "" ||
		strings.TrimSpace(stack.Title) == "" || strings.TrimSpace(stack.OperatorID) == "" {
		return fmt.Errorf("%w: stack id, repo_id, title, and operator_id are required", domain.ErrInvalidInput)
	}
	if !stack.Status.Valid() || !stack.SourceKind.Valid() {
		return fmt.Errorf("%w: invalid stack enum", domain.ErrInvalidInput)
	}
	if stack.SequenceNo < 0 {
		return fmt.Errorf("%w: sequence_no must be >= 0", domain.ErrInvalidInput)
	}
	targetBranch := stack.TargetBranch
	if strings.TrimSpace(targetBranch) == "" {
		targetBranch = "main"
	}

	return s.WithTx(ctx, func(tx domain.Store) error {
		st := tx.(*Store)
		if stack.SequenceNo == 0 {
			var nextSeq int64
			if err := st.w().QueryRowContext(ctx,
				`SELECT COALESCE(MAX(sequence_no), 0) + 1 FROM change_stacks WHERE repo_id = ?`,
				stack.RepoID,
			).Scan(&nextSeq); err != nil {
				return mapErr(err)
			}
			stack.SequenceNo = nextSeq
		}

		_, err := st.w().ExecContext(ctx, `
			INSERT INTO change_stacks (
				id, repo_id, intent_id, sequence_no, title, description, target_branch,
				base_commit_sha, status, source_kind, source_ref, operator_id, agent_identity_id,
				is_selected, rank, head_jj_change_id, merge_commit_sha, merged_by_user_id,
				merged_at, closed_at, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			stack.ID,
			stack.RepoID,
			nullStr(stack.IntentID),
			stack.SequenceNo,
			stack.Title,
			stack.Description,
			targetBranch,
			stack.BaseCommitSHA,
			string(stack.Status),
			string(stack.SourceKind),
			nullStr(stack.SourceRef),
			stack.OperatorID,
			nullStr(stack.AgentIdentityID),
			boolToInt(stack.IsSelected),
			nullInt(stack.Rank),
			nullStr(stack.HeadJJChangeID),
			nullStr(stack.MergeCommitSHA),
			nullStr(stack.MergedByUserID),
			nullStr(stack.MergedAt),
			nullStr(stack.ClosedAt),
			stack.CreatedAt,
			stack.UpdatedAt,
		)
		return mapErr(err)
	})
}

// GetStackByID retrieves a ChangeStack by UUIDv7 ID.
func (s *Store) GetStackByID(ctx context.Context, id string) (*domain.ChangeStack, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+stackColumns+` FROM change_stacks WHERE id = ?`, id)
	return scanStack(row)
}

// GetOpenStackBySourceRef resolves the latest open or merging ChangeStack for a Git sourceRef.
func (s *Store) GetOpenStackBySourceRef(ctx context.Context, repoID, sourceRef string) (*domain.ChangeStack, error) {
	if strings.TrimSpace(repoID) == "" || strings.TrimSpace(sourceRef) == "" {
		return nil, domain.ErrNotFound
	}
	row := s.r().QueryRowContext(ctx, `
		SELECT `+stackColumns+`
		FROM change_stacks
		WHERE repo_id = ? AND source_ref = ? AND status IN ('open', 'merging')
		ORDER BY created_at DESC, id DESC
		LIMIT 1`,
		repoID, sourceRef,
	)
	return scanStack(row)
}

// ListStacksByRepo lists ChangeStacks in a repository ordered newest-first with UUIDv7 keyset pagination.
func (s *Store) ListStacksByRepo(ctx context.Context, repoID string, status *domain.StackStatus, cursor string, limit int) ([]domain.ChangeStack, string, error) {
	if status != nil && !status.Valid() {
		return nil, "", fmt.Errorf("%w: invalid stack status %q", domain.ErrInvalidInput, *status)
	}
	lim := clampLimit(limit)

	clauses := []string{"repo_id = ?"}
	args := []any{repoID}
	if status != nil {
		clauses = append(clauses, "status = ?")
		args = append(args, string(*status))
	}
	if cursor != "" {
		clauses = append(clauses, "id < ?")
		args = append(args, cursor)
	}
	args = append(args, lim+1)

	query := `SELECT ` + stackColumns + ` FROM change_stacks WHERE ` + strings.Join(clauses, " AND ") + ` ORDER BY id DESC LIMIT ?`
	rows, err := s.r().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, "", mapErr(err)
	}
	defer rows.Close()

	var items []domain.ChangeStack
	for rows.Next() {
		item, err := scanStack(rows)
		if err != nil {
			return nil, "", err
		}
		items = append(items, *item)
	}
	if err := rows.Err(); err != nil {
		return nil, "", mapErr(err)
	}

	nextCursor := ""
	if len(items) > lim {
		items = items[:lim]
		nextCursor = items[lim-1].ID
	}
	return items, nextCursor, nil
}

// ListStacksByIntent lists all candidate ChangeStacks attached to an Intent ordered by selection and rank.
func (s *Store) ListStacksByIntent(ctx context.Context, intentID string) ([]domain.ChangeStack, error) {
	rows, err := s.r().QueryContext(ctx, `
		SELECT `+stackColumns+`
		FROM change_stacks
		WHERE intent_id = ?
		ORDER BY is_selected DESC, CASE WHEN rank IS NULL THEN 1 ELSE 0 END ASC, rank ASC, created_at ASC, id ASC`,
		intentID,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []domain.ChangeStack
	for rows.Next() {
		item, err := scanStack(rows)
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

// UpdateStack updates mutable ChangeStack fields.
func (s *Store) UpdateStack(ctx context.Context, stack *domain.ChangeStack) error {
	if stack == nil || strings.TrimSpace(stack.ID) == "" {
		return fmt.Errorf("%w: stack id is required", domain.ErrInvalidInput)
	}
	if !stack.Status.Valid() || !stack.SourceKind.Valid() {
		return fmt.Errorf("%w: invalid stack enum", domain.ErrInvalidInput)
	}
	res, err := s.w().ExecContext(ctx, `
		UPDATE change_stacks SET
			intent_id = ?,
			title = ?,
			description = ?,
			target_branch = ?,
			base_commit_sha = ?,
			status = ?,
			source_kind = ?,
			source_ref = ?,
			operator_id = ?,
			agent_identity_id = ?,
			is_selected = ?,
			rank = ?,
			head_jj_change_id = ?,
			merge_commit_sha = ?,
			merged_by_user_id = ?,
			merged_at = ?,
			closed_at = ?,
			updated_at = ?
		WHERE id = ?`,
		nullStr(stack.IntentID),
		stack.Title,
		stack.Description,
		stack.TargetBranch,
		stack.BaseCommitSHA,
		string(stack.Status),
		string(stack.SourceKind),
		nullStr(stack.SourceRef),
		stack.OperatorID,
		nullStr(stack.AgentIdentityID),
		boolToInt(stack.IsSelected),
		nullInt(stack.Rank),
		nullStr(stack.HeadJJChangeID),
		nullStr(stack.MergeCommitSHA),
		nullStr(stack.MergedByUserID),
		nullStr(stack.MergedAt),
		nullStr(stack.ClosedAt),
		stack.UpdatedAt,
		stack.ID,
	)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}

// UpdateChangeStackStatus transitions a ChangeStack's status using the canonical state machine
// (including Close: open -> closed setting closed_at, and Reopen: closed -> open clearing closed_at).
func (s *Store) UpdateChangeStackStatus(ctx context.Context, stackID string, newStatus domain.StackStatus, updatedAt string) error {
	if strings.TrimSpace(stackID) == "" {
		return fmt.Errorf("%w: stack_id is required", domain.ErrInvalidInput)
	}
	if !newStatus.Valid() {
		return fmt.Errorf("%w: invalid stack status %q", domain.ErrInvalidInput, newStatus)
	}
	if strings.TrimSpace(updatedAt) == "" {
		updatedAt = domain.NowUTC()
	}

	return s.WithTx(ctx, func(tx domain.Store) error {
		st := tx.(*Store)
		var curStatusRaw string
		if err := st.w().QueryRowContext(ctx,
			`SELECT status FROM change_stacks WHERE id = ?`, stackID,
		).Scan(&curStatusRaw); err != nil {
			return mapErr(err)
		}
		curStatus := domain.StackStatus(curStatusRaw)
		if curStatus != newStatus && !domain.CanTransitionStack(curStatus, newStatus) {
			return fmt.Errorf("%w: change stack %s -> %s", domain.ErrInvalidTransition, curStatus, newStatus)
		}

		var (
			res sql.Result
			err error
		)
		switch {
		case newStatus == domain.StackClosed:
			res, err = st.w().ExecContext(ctx, `
				UPDATE change_stacks
				SET status = 'closed', closed_at = COALESCE(closed_at, ?), updated_at = ?
				WHERE id = ?`, updatedAt, updatedAt, stackID,
			)
		case curStatus == domain.StackClosed && newStatus == domain.StackOpen:
			res, err = st.w().ExecContext(ctx, `
				UPDATE change_stacks
				SET status = 'open', closed_at = NULL, updated_at = ?
				WHERE id = ?`, updatedAt, stackID,
			)
		default:
			res, err = st.w().ExecContext(ctx, `
				UPDATE change_stacks
				SET status = ?, updated_at = ?
				WHERE id = ?`, string(newStatus), updatedAt, stackID,
			)
		}
		if err != nil {
			return mapErr(err)
		}
		return requireAffected(res)
	})
}

// SelectBestOfNStack atomically selects stackID as the active candidate under (repoID, intentID),
// clearing is_selected on all sibling stacks for the same intent within a single transaction.
// When rank is non-nil, the selected stack's rank is updated to *rank (must be >= 1).
func (s *Store) SelectBestOfNStack(ctx context.Context, repoID, intentID, stackID string, rank *int) error {
	if strings.TrimSpace(repoID) == "" || strings.TrimSpace(intentID) == "" || strings.TrimSpace(stackID) == "" {
		return fmt.Errorf("%w: repo_id, intent_id, and stack_id are required", domain.ErrInvalidInput)
	}
	if rank != nil && *rank < 1 {
		return fmt.Errorf("%w: rank must be >= 1", domain.ErrInvalidInput)
	}

	now := domain.NowUTC()
	return s.WithTx(ctx, func(tx domain.Store) error {
		st := tx.(*Store)
		var existingID string
		if err := st.w().QueryRowContext(ctx, `
			SELECT id FROM change_stacks
			WHERE id = ? AND repo_id = ? AND intent_id = ?`,
			stackID, repoID, intentID,
		).Scan(&existingID); err != nil {
			return mapErr(err)
		}

		if _, err := st.w().ExecContext(ctx, `
			UPDATE change_stacks
			SET is_selected = 0, updated_at = ?
			WHERE repo_id = ? AND intent_id = ? AND id != ?`,
			now, repoID, intentID, stackID,
		); err != nil {
			return mapErr(err)
		}

		var (
			res sql.Result
			err error
		)
		if rank != nil {
			res, err = st.w().ExecContext(ctx, `
				UPDATE change_stacks
				SET is_selected = 1, rank = ?, updated_at = ?
				WHERE id = ? AND repo_id = ? AND intent_id = ?`,
				*rank, now, stackID, repoID, intentID,
			)
		} else {
			res, err = st.w().ExecContext(ctx, `
				UPDATE change_stacks
				SET is_selected = 1, updated_at = ?
				WHERE id = ? AND repo_id = ? AND intent_id = ?`,
				now, stackID, repoID, intentID,
			)
		}
		if err != nil {
			return mapErr(err)
		}
		return requireAffected(res)
	})
}

// UpdateChangeStackRank sets or clears (when rank is nil) the Best-of-N rank on a ChangeStack.
func (s *Store) UpdateChangeStackRank(ctx context.Context, stackID string, rank *int, updatedAt string) error {
	if strings.TrimSpace(stackID) == "" {
		return fmt.Errorf("%w: stack_id is required", domain.ErrInvalidInput)
	}
	if rank != nil && *rank < 1 {
		return fmt.Errorf("%w: rank must be >= 1", domain.ErrInvalidInput)
	}
	if strings.TrimSpace(updatedAt) == "" {
		updatedAt = domain.NowUTC()
	}
	res, err := s.w().ExecContext(ctx, `
		UPDATE change_stacks
		SET rank = ?, updated_at = ?
		WHERE id = ?`,
		nullInt(rank), updatedAt, stackID,
	)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}

const changeColumns = `
	id, repo_id, stack_id, jj_change_id, parent_change_id, position,
	title, description, current_revision_id, current_revision_no,
	current_commit_sha, current_tree_sha, conflict_state, conflict_paths_json,
	review_state, latest_verification_status, operator_id, agent_identity_id,
	tainted_origin, additions, deletions, files_changed, merged_at, created_at, updated_at`

func scanChange(sc rowScanner) (*domain.Change, error) {
	var (
		c               domain.Change
		parentChangeID  sql.NullString
		currentRevID    sql.NullString
		conflictState   string
		conflictRaw     string
		reviewState     string
		latestVerStatus string
		agentID         sql.NullString
		taintedOrigin   int
		mergedAt        sql.NullString
	)
	err := sc.Scan(
		&c.ID,
		&c.RepoID,
		&c.StackID,
		&c.JJChangeID,
		&parentChangeID,
		&c.Position,
		&c.Title,
		&c.Description,
		&currentRevID,
		&c.CurrentRevisionNo,
		&c.CurrentCommitSHA,
		&c.CurrentTreeSHA,
		&conflictState,
		&conflictRaw,
		&reviewState,
		&latestVerStatus,
		&c.OperatorID,
		&agentID,
		&taintedOrigin,
		&c.Additions,
		&c.Deletions,
		&c.FilesChanged,
		&mergedAt,
		&c.CreatedAt,
		&c.UpdatedAt,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	c.ParentChangeID = strPtr(parentChangeID)
	c.CurrentRevisionID = strPtr(currentRevID)
	c.ConflictState = domain.ConflictState(conflictState)
	c.ReviewState = domain.ReviewState(reviewState)
	c.LatestVerificationStatus = domain.VerificationStatus(latestVerStatus)
	c.AgentIdentityID = strPtr(agentID)
	c.TaintedOrigin = taintedOrigin == 1
	c.MergedAt = strPtr(mergedAt)
	if err := unmarshalJSONSlice(conflictRaw, &c.ConflictPaths); err != nil {
		return nil, err
	}
	return &c, nil
}

// CreateChange persists an atomic Change anchored by a valid 32-char reverse-hex jj_change_id.
func (s *Store) CreateChange(ctx context.Context, change *domain.Change) error {
	if change == nil || strings.TrimSpace(change.ID) == "" || strings.TrimSpace(change.RepoID) == "" ||
		strings.TrimSpace(change.StackID) == "" || strings.TrimSpace(change.OperatorID) == "" {
		return fmt.Errorf("%w: change id, repo_id, stack_id, and operator_id are required", domain.ErrInvalidInput)
	}
	if !domain.ValidateJJChangeID(change.JJChangeID) {
		return fmt.Errorf("%w: invalid jj_change_id %q", domain.ErrInvalidInput, change.JJChangeID)
	}
	if !change.ConflictState.Valid() || !change.ReviewState.Valid() || !change.LatestVerificationStatus.Valid() {
		return fmt.Errorf("%w: invalid change enum", domain.ErrInvalidInput)
	}
	conflictRaw, err := marshalJSONSlice(change.ConflictPaths)
	if err != nil {
		return err
	}

	_, err = s.w().ExecContext(ctx, `
		INSERT INTO changes (
			id, repo_id, stack_id, jj_change_id, parent_change_id, position,
			title, description, current_revision_id, current_revision_no,
			current_commit_sha, current_tree_sha, conflict_state, conflict_paths_json,
			review_state, latest_verification_status, operator_id, agent_identity_id,
			tainted_origin, additions, deletions, files_changed, merged_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		change.ID,
		change.RepoID,
		change.StackID,
		change.JJChangeID,
		nullStr(change.ParentChangeID),
		change.Position,
		change.Title,
		change.Description,
		nullStr(change.CurrentRevisionID),
		change.CurrentRevisionNo,
		change.CurrentCommitSHA,
		change.CurrentTreeSHA,
		string(change.ConflictState),
		conflictRaw,
		string(change.ReviewState),
		string(change.LatestVerificationStatus),
		change.OperatorID,
		nullStr(change.AgentIdentityID),
		boolToInt(change.TaintedOrigin),
		change.Additions,
		change.Deletions,
		change.FilesChanged,
		nullStr(change.MergedAt),
		change.CreatedAt,
		change.UpdatedAt,
	)
	return mapErr(err)
}

// GetChangeByID fetches a Change by UUIDv7 ID.
func (s *Store) GetChangeByID(ctx context.Context, id string) (*domain.Change, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+changeColumns+` FROM changes WHERE id = ?`, id)
	return scanChange(row)
}

// GetChangeByJJID fetches a Change by repository ID and 32-char reverse-hex jj_change_id.
func (s *Store) GetChangeByJJID(ctx context.Context, repoID, jjChangeID string) (*domain.Change, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+changeColumns+` FROM changes WHERE repo_id = ? AND jj_change_id = ?`, repoID, jjChangeID)
	return scanChange(row)
}

// ListChangesByStack lists all changes in a stack in topological stack order (position ASC).
func (s *Store) ListChangesByStack(ctx context.Context, stackID string) ([]domain.Change, error) {
	rows, err := s.r().QueryContext(ctx, `
		SELECT `+changeColumns+`
		FROM changes
		WHERE stack_id = ?
		ORDER BY position ASC, id ASC`, stackID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []domain.Change
	for rows.Next() {
		item, err := scanChange(rows)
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

// UpdateChange updates mutable Change state, stack position, revision pointer, and diff stats.
func (s *Store) UpdateChange(ctx context.Context, change *domain.Change) error {
	if change == nil || strings.TrimSpace(change.ID) == "" {
		return fmt.Errorf("%w: change id is required", domain.ErrInvalidInput)
	}
	if !change.ConflictState.Valid() || !change.ReviewState.Valid() || !change.LatestVerificationStatus.Valid() {
		return fmt.Errorf("%w: invalid change enum", domain.ErrInvalidInput)
	}
	conflictRaw, err := marshalJSONSlice(change.ConflictPaths)
	if err != nil {
		return err
	}

	res, err := s.w().ExecContext(ctx, `
		UPDATE changes SET
			stack_id = ?,
			parent_change_id = ?,
			position = ?,
			title = ?,
			description = ?,
			current_revision_id = ?,
			current_revision_no = ?,
			current_commit_sha = ?,
			current_tree_sha = ?,
			conflict_state = ?,
			conflict_paths_json = ?,
			review_state = ?,
			latest_verification_status = ?,
			operator_id = ?,
			agent_identity_id = ?,
			tainted_origin = ?,
			additions = ?,
			deletions = ?,
			files_changed = ?,
			merged_at = ?,
			updated_at = ?
		WHERE id = ?`,
		change.StackID,
		nullStr(change.ParentChangeID),
		change.Position,
		change.Title,
		change.Description,
		nullStr(change.CurrentRevisionID),
		change.CurrentRevisionNo,
		change.CurrentCommitSHA,
		change.CurrentTreeSHA,
		string(change.ConflictState),
		conflictRaw,
		string(change.ReviewState),
		string(change.LatestVerificationStatus),
		change.OperatorID,
		nullStr(change.AgentIdentityID),
		boolToInt(change.TaintedOrigin),
		change.Additions,
		change.Deletions,
		change.FilesChanged,
		nullStr(change.MergedAt),
		change.UpdatedAt,
		change.ID,
	)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}

const changeRevisionColumns = `
	id, repo_id, change_id, revision_no, commit_sha, tree_sha,
	parent_commit_shas_json, jj_op_id, operator_id, agent_identity_id, agent_run_id,
	change_source, conflict_state, is_divergent, tainted_origin,
	commit_message, touched_paths_json, provenance_json, created_at`

func scanChangeRevision(sc rowScanner) (*domain.ChangeRevision, error) {
	var (
		rev           domain.ChangeRevision
		parentsRaw    string
		jjOpID        sql.NullString
		agentID       sql.NullString
		agentRunID    sql.NullString
		changeSource  string
		conflictState string
		isDivergent   int
		taintedOrigin int
		touchedRaw    string
	)
	err := sc.Scan(
		&rev.ID,
		&rev.RepoID,
		&rev.ChangeID,
		&rev.RevisionNo,
		&rev.CommitSHA,
		&rev.TreeSHA,
		&parentsRaw,
		&jjOpID,
		&rev.OperatorID,
		&agentID,
		&agentRunID,
		&changeSource,
		&conflictState,
		&isDivergent,
		&taintedOrigin,
		&rev.CommitMessage,
		&touchedRaw,
		&rev.ProvenanceJSON,
		&rev.CreatedAt,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	rev.JJOpID = strPtr(jjOpID)
	rev.AgentIdentityID = strPtr(agentID)
	rev.AgentRunID = strPtr(agentRunID)
	rev.ChangeSource = domain.ChangeSource(changeSource)
	rev.ConflictState = domain.ConflictState(conflictState)
	rev.IsDivergent = isDivergent == 1
	rev.TaintedOrigin = taintedOrigin == 1
	if err := unmarshalJSONSlice(parentsRaw, &rev.ParentCommitSHAs); err != nil {
		return nil, err
	}
	if err := unmarshalJSONSlice(touchedRaw, &rev.TouchedPaths); err != nil {
		return nil, err
	}
	return &rev, nil
}

// CreateChangeRevision appends an immutable revision snapshot for a Change.
func (s *Store) CreateChangeRevision(ctx context.Context, rev *domain.ChangeRevision) error {
	if rev == nil || strings.TrimSpace(rev.ID) == "" || strings.TrimSpace(rev.RepoID) == "" ||
		strings.TrimSpace(rev.ChangeID) == "" || strings.TrimSpace(rev.CommitSHA) == "" ||
		strings.TrimSpace(rev.TreeSHA) == "" || strings.TrimSpace(rev.OperatorID) == "" {
		return fmt.Errorf("%w: revision id, repo_id, change_id, commit_sha, tree_sha, and operator_id are required", domain.ErrInvalidInput)
	}
	if !rev.ChangeSource.Valid() || !rev.ConflictState.Valid() {
		return fmt.Errorf("%w: invalid change revision enum", domain.ErrInvalidInput)
	}
	parentsRaw, err := marshalJSONSlice(rev.ParentCommitSHAs)
	if err != nil {
		return err
	}
	touchedRaw, err := marshalJSONSlice(rev.TouchedPaths)
	if err != nil {
		return err
	}

	_, err = s.w().ExecContext(ctx, `
		INSERT INTO change_revisions (
			id, repo_id, change_id, revision_no, commit_sha, tree_sha,
			parent_commit_shas_json, jj_op_id, operator_id, agent_identity_id, agent_run_id,
			change_source, conflict_state, is_divergent, tainted_origin,
			commit_message, touched_paths_json, provenance_json, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rev.ID,
		rev.RepoID,
		rev.ChangeID,
		rev.RevisionNo,
		rev.CommitSHA,
		rev.TreeSHA,
		parentsRaw,
		nullStr(rev.JJOpID),
		rev.OperatorID,
		nullStr(rev.AgentIdentityID),
		nullStr(rev.AgentRunID),
		string(rev.ChangeSource),
		string(rev.ConflictState),
		boolToInt(rev.IsDivergent),
		boolToInt(rev.TaintedOrigin),
		rev.CommitMessage,
		touchedRaw,
		defaultJSONObject(rev.ProvenanceJSON),
		rev.CreatedAt,
	)
	return mapErr(err)
}

// GetChangeRevisionByID retrieves an immutable ChangeRevision by UUIDv7 ID.
func (s *Store) GetChangeRevisionByID(ctx context.Context, id string) (*domain.ChangeRevision, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+changeRevisionColumns+` FROM change_revisions WHERE id = ?`, id)
	return scanChangeRevision(row)
}

// ListChangeRevisions lists all revisions for a Change in ascending revision order.
func (s *Store) ListChangeRevisions(ctx context.Context, changeID string) ([]domain.ChangeRevision, error) {
	rows, err := s.r().QueryContext(ctx, `
		SELECT `+changeRevisionColumns+`
		FROM change_revisions
		WHERE change_id = ?
		ORDER BY revision_no ASC`, changeID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []domain.ChangeRevision
	for rows.Next() {
		item, err := scanChangeRevision(rows)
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
