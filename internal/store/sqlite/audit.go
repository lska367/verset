package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/verset-dev/verset/internal/domain"
)

const auditEventColumns = `
	id, repo_id, actor_user_id, actor_agent_id, capability_token_id,
	event_type, severity, resource_type, resource_id, outcome,
	client_ip, request_id, metadata_json, created_at`

func scanAuditEvent(sc rowScanner) (*domain.AuditEvent, error) {
	var (
		ae         domain.AuditEvent
		repoID     sql.NullString
		actorUser  sql.NullString
		actorAgent sql.NullString
		tokenID    sql.NullString
		severity   string
		resourceID sql.NullString
		outcome    string
		clientIP   sql.NullString
		requestID  sql.NullString
	)
	err := sc.Scan(
		&ae.ID,
		&repoID,
		&actorUser,
		&actorAgent,
		&tokenID,
		&ae.EventType,
		&severity,
		&ae.ResourceType,
		&resourceID,
		&outcome,
		&clientIP,
		&requestID,
		&ae.MetadataJSON,
		&ae.CreatedAt,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	ae.RepoID = strPtr(repoID)
	ae.ActorUserID = strPtr(actorUser)
	ae.ActorAgentID = strPtr(actorAgent)
	ae.CapabilityTokenID = strPtr(tokenID)
	ae.Severity = domain.AuditSeverity(severity)
	ae.ResourceID = strPtr(resourceID)
	ae.Outcome = domain.AuditOutcome(outcome)
	ae.ClientIP = strPtr(clientIP)
	ae.RequestID = strPtr(requestID)
	return &ae, nil
}

// AppendAuditEvent appends an immutable audit ledger record.
func (s *Store) AppendAuditEvent(ctx context.Context, event *domain.AuditEvent) error {
	if event == nil || strings.TrimSpace(event.ID) == "" ||
		strings.TrimSpace(event.EventType) == "" || strings.TrimSpace(event.ResourceType) == "" {
		return fmt.Errorf("%w: audit event id, event_type, and resource_type are required", domain.ErrInvalidInput)
	}
	if !event.Severity.Valid() || !event.Outcome.Valid() {
		return fmt.Errorf("%w: invalid audit event severity or outcome", domain.ErrInvalidInput)
	}

	_, err := s.w().ExecContext(ctx, `
		INSERT INTO audit_events (
			id, repo_id, actor_user_id, actor_agent_id, capability_token_id,
			event_type, severity, resource_type, resource_id, outcome,
			client_ip, request_id, metadata_json, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		event.ID,
		nullStr(event.RepoID),
		nullStr(event.ActorUserID),
		nullStr(event.ActorAgentID),
		nullStr(event.CapabilityTokenID),
		event.EventType,
		string(event.Severity),
		event.ResourceType,
		nullStr(event.ResourceID),
		string(event.Outcome),
		nullStr(event.ClientIP),
		nullStr(event.RequestID),
		defaultJSONObject(event.MetadataJSON),
		event.CreatedAt,
	)
	return mapErr(err)
}

// ListAuditEventsByRepo lists repository audit events newest-first using UUIDv7 keyset pagination.
func (s *Store) ListAuditEventsByRepo(ctx context.Context, repoID string, cursor string, limit int) ([]domain.AuditEvent, string, error) {
	lim := clampLimit(limit)
	clauses := []string{"repo_id = ?"}
	args := []any{repoID}
	if cursor != "" {
		clauses = append(clauses, "id < ?")
		args = append(args, cursor)
	}
	args = append(args, lim+1)

	query := `SELECT ` + auditEventColumns + ` FROM audit_events WHERE ` + strings.Join(clauses, " AND ") + ` ORDER BY id DESC LIMIT ?`
	rows, err := s.r().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, "", mapErr(err)
	}
	defer rows.Close()

	var items []domain.AuditEvent
	for rows.Next() {
		item, err := scanAuditEvent(rows)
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
