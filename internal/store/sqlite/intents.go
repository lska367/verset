package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/verset-dev/verset/internal/domain"
)

const intentColumns = `
	id, repo_id, sequence_no, title, spec_markdown, origin_kind, external_ref,
	status, plan_markdown, plan_structured_json, plan_digest_sha256, plan_version,
	created_by_user_id, assigned_agent_id, plan_proposed_by_agent_id, plan_proposed_at,
	plan_approved_by_user_id, plan_approved_at, acceptance_criteria_json,
	is_tainted, completed_at, created_at, updated_at`

func scanIntent(sc rowScanner) (*domain.Intent, error) {
	var (
		in             domain.Intent
		originKind     string
		externalRef    sql.NullString
		status         string
		planDigest     sql.NullString
		assignedAgent  sql.NullString
		proposedAgent  sql.NullString
		proposedAt     sql.NullString
		approvedUser   sql.NullString
		approvedAt     sql.NullString
		isTainted      int
		completedAt    sql.NullString
	)
	err := sc.Scan(
		&in.ID,
		&in.RepoID,
		&in.SequenceNo,
		&in.Title,
		&in.SpecMarkdown,
		&originKind,
		&externalRef,
		&status,
		&in.PlanMarkdown,
		&in.PlanStructuredJSON,
		&planDigest,
		&in.PlanVersion,
		&in.CreatedByUserID,
		&assignedAgent,
		&proposedAgent,
		&proposedAt,
		&approvedUser,
		&approvedAt,
		&in.AcceptanceCriteriaJSON,
		&isTainted,
		&completedAt,
		&in.CreatedAt,
		&in.UpdatedAt,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	in.OriginKind = domain.IntentOriginKind(originKind)
	in.ExternalRef = strPtr(externalRef)
	in.Status = domain.IntentStatus(status)
	in.PlanDigestSHA256 = strPtr(planDigest)
	in.AssignedAgentID = strPtr(assignedAgent)
	in.PlanProposedByAgentID = strPtr(proposedAgent)
	in.PlanProposedAt = strPtr(proposedAt)
	in.PlanApprovedByUserID = strPtr(approvedUser)
	in.PlanApprovedAt = strPtr(approvedAt)
	in.IsTainted = isTainted == 1
	in.CompletedAt = strPtr(completedAt)
	return &in, nil
}

// CreateIntent inserts a new Intent, allocating the next repo sequence_no when SequenceNo == 0.
func (s *Store) CreateIntent(ctx context.Context, intent *domain.Intent) error {
	if intent == nil || strings.TrimSpace(intent.ID) == "" || strings.TrimSpace(intent.RepoID) == "" ||
		strings.TrimSpace(intent.Title) == "" || strings.TrimSpace(intent.CreatedByUserID) == "" {
		return fmt.Errorf("%w: intent id, repo_id, title, and created_by_user_id are required", domain.ErrInvalidInput)
	}
	if !intent.OriginKind.Valid() || !intent.Status.Valid() {
		return fmt.Errorf("%w: invalid intent enum", domain.ErrInvalidInput)
	}
	if intent.SequenceNo < 0 || intent.PlanVersion < 0 {
		return fmt.Errorf("%w: sequence_no and plan_version must be >= 0", domain.ErrInvalidInput)
	}

	return s.WithTx(ctx, func(tx domain.Store) error {
		st := tx.(*Store)
		if intent.SequenceNo == 0 {
			var nextSeq int64
			if err := st.w().QueryRowContext(ctx,
				`SELECT COALESCE(MAX(sequence_no), 0) + 1 FROM intents WHERE repo_id = ?`,
				intent.RepoID,
			).Scan(&nextSeq); err != nil {
				return mapErr(err)
			}
			intent.SequenceNo = nextSeq
		}

		_, err := st.w().ExecContext(ctx, `
			INSERT INTO intents (
				id, repo_id, sequence_no, title, spec_markdown, origin_kind, external_ref,
				status, plan_markdown, plan_structured_json, plan_digest_sha256, plan_version,
				created_by_user_id, assigned_agent_id, plan_proposed_by_agent_id, plan_proposed_at,
				plan_approved_by_user_id, plan_approved_at, acceptance_criteria_json,
				is_tainted, completed_at, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			intent.ID,
			intent.RepoID,
			intent.SequenceNo,
			intent.Title,
			intent.SpecMarkdown,
			string(intent.OriginKind),
			nullStr(intent.ExternalRef),
			string(intent.Status),
			intent.PlanMarkdown,
			defaultJSONObject(intent.PlanStructuredJSON),
			nullStr(intent.PlanDigestSHA256),
			intent.PlanVersion,
			intent.CreatedByUserID,
			nullStr(intent.AssignedAgentID),
			nullStr(intent.PlanProposedByAgentID),
			nullStr(intent.PlanProposedAt),
			nullStr(intent.PlanApprovedByUserID),
			nullStr(intent.PlanApprovedAt),
			defaultJSONArray(intent.AcceptanceCriteriaJSON),
			boolToInt(intent.IsTainted),
			nullStr(intent.CompletedAt),
			intent.CreatedAt,
			intent.UpdatedAt,
		)
		return mapErr(err)
	})
}

// GetIntentByID retrieves an Intent by UUIDv7 ID.
func (s *Store) GetIntentByID(ctx context.Context, id string) (*domain.Intent, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+intentColumns+` FROM intents WHERE id = ?`, id)
	return scanIntent(row)
}

// ListIntentsByRepo lists repository intents filtered optionally by status using UUIDv7 keyset pagination.
func (s *Store) ListIntentsByRepo(ctx context.Context, repoID string, status *domain.IntentStatus, cursor string, limit int) ([]domain.Intent, string, error) {
	if status != nil && !status.Valid() {
		return nil, "", fmt.Errorf("%w: invalid intent status %q", domain.ErrInvalidInput, *status)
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

	query := `SELECT ` + intentColumns + ` FROM intents WHERE ` + strings.Join(clauses, " AND ") + ` ORDER BY id DESC LIMIT ?`
	rows, err := s.r().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, "", mapErr(err)
	}
	defer rows.Close()

	var items []domain.Intent
	for rows.Next() {
		item, err := scanIntent(rows)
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

// UpdateIntent performs optimistic concurrency locking on plan_version via
// `UPDATE intents ... WHERE id = ? AND plan_version = ?`.
// Pass the expected current PlanVersion on intent; when intent.Status == IntentPlanPending,
// plan_version is atomically incremented by 1 and updated on intent upon success.
func (s *Store) UpdateIntent(ctx context.Context, intent *domain.Intent) error {
	if intent == nil || strings.TrimSpace(intent.ID) == "" {
		return fmt.Errorf("%w: intent id is required", domain.ErrInvalidInput)
	}
	if !intent.OriginKind.Valid() || !intent.Status.Valid() {
		return fmt.Errorf("%w: invalid intent enum", domain.ErrInvalidInput)
	}
	if intent.PlanVersion < 0 {
		return fmt.Errorf("%w: plan_version must be >= 0", domain.ErrInvalidInput)
	}

	expectedVersion := intent.PlanVersion
	nextVersion := expectedVersion
	if intent.Status == domain.IntentPlanPending {
		nextVersion = expectedVersion + 1
	}

	return s.WithTx(ctx, func(tx domain.Store) error {
		st := tx.(*Store)
		res, err := st.w().ExecContext(ctx, `
			UPDATE intents SET
				title = ?,
				spec_markdown = ?,
				origin_kind = ?,
				external_ref = ?,
				status = ?,
				plan_markdown = ?,
				plan_structured_json = ?,
				plan_digest_sha256 = ?,
				plan_version = ?,
				assigned_agent_id = ?,
				plan_proposed_by_agent_id = ?,
				plan_proposed_at = ?,
				plan_approved_by_user_id = ?,
				plan_approved_at = ?,
				acceptance_criteria_json = ?,
				is_tainted = ?,
				completed_at = ?,
				updated_at = ?
			WHERE id = ? AND plan_version = ?`,
			intent.Title,
			intent.SpecMarkdown,
			string(intent.OriginKind),
			nullStr(intent.ExternalRef),
			string(intent.Status),
			intent.PlanMarkdown,
			defaultJSONObject(intent.PlanStructuredJSON),
			nullStr(intent.PlanDigestSHA256),
			nextVersion,
			nullStr(intent.AssignedAgentID),
			nullStr(intent.PlanProposedByAgentID),
			nullStr(intent.PlanProposedAt),
			nullStr(intent.PlanApprovedByUserID),
			nullStr(intent.PlanApprovedAt),
			defaultJSONArray(intent.AcceptanceCriteriaJSON),
			boolToInt(intent.IsTainted),
			nullStr(intent.CompletedAt),
			intent.UpdatedAt,
			intent.ID,
			expectedVersion,
		)
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("sqlite: rows affected: %w", err)
		}
		if n == 0 {
			var exists int
			if qErr := st.w().QueryRowContext(ctx, `SELECT COUNT(1) FROM intents WHERE id = ?`, intent.ID).Scan(&exists); qErr != nil {
				return mapErr(qErr)
			}
			if exists == 0 {
				return domain.ErrNotFound
			}
			return fmt.Errorf("%w: intent plan_version mismatch (expected %d)", domain.ErrConflict, expectedVersion)
		}
		intent.PlanVersion = nextVersion
		return nil
	})
}
