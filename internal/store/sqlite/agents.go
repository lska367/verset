package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/lska367/verset/internal/domain"
)

const agentIdentityColumns = `
	id, owner_user_id, slug, display_name, agent_kind, runtime_family,
	default_model, agent_card_json, public_key_pem, is_active, created_at, updated_at`

func scanAgentIdentity(sc rowScanner) (*domain.AgentIdentity, error) {
	var (
		a            domain.AgentIdentity
		ownerUserID  sql.NullString
		agentKind    string
		defaultModel sql.NullString
		publicKeyPEM sql.NullString
		isActive     int
	)
	err := sc.Scan(
		&a.ID,
		&ownerUserID,
		&a.Slug,
		&a.DisplayName,
		&agentKind,
		&a.RuntimeFamily,
		&defaultModel,
		&a.AgentCardJSON,
		&publicKeyPEM,
		&isActive,
		&a.CreatedAt,
		&a.UpdatedAt,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	a.OwnerUserID = strPtr(ownerUserID)
	a.AgentKind = domain.AgentKind(agentKind)
	a.DefaultModel = strPtr(defaultModel)
	a.PublicKeyPEM = strPtr(publicKeyPEM)
	a.IsActive = isActive == 1
	return &a, nil
}

// CreateAgentIdentity registers a first-class AI agent identity.
func (s *Store) CreateAgentIdentity(ctx context.Context, agent *domain.AgentIdentity) error {
	if agent == nil || strings.TrimSpace(agent.ID) == "" || strings.TrimSpace(agent.Slug) == "" {
		return fmt.Errorf("%w: agent id and slug are required", domain.ErrInvalidInput)
	}
	if !agent.AgentKind.Valid() {
		return fmt.Errorf("%w: invalid agent_kind %q", domain.ErrInvalidInput, agent.AgentKind)
	}
	runtimeFamily := agent.RuntimeFamily
	if strings.TrimSpace(runtimeFamily) == "" {
		runtimeFamily = "unknown"
	}
	_, err := s.w().ExecContext(ctx, `
		INSERT INTO agent_identities (
			id, owner_user_id, slug, display_name, agent_kind, runtime_family,
			default_model, agent_card_json, public_key_pem, is_active, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		agent.ID,
		nullStr(agent.OwnerUserID),
		agent.Slug,
		agent.DisplayName,
		string(agent.AgentKind),
		runtimeFamily,
		nullStr(agent.DefaultModel),
		defaultJSONObject(agent.AgentCardJSON),
		nullStr(agent.PublicKeyPEM),
		boolToInt(agent.IsActive),
		agent.CreatedAt,
		agent.UpdatedAt,
	)
	return mapErr(err)
}

// GetAgentIdentityByID retrieves a registered agent identity by ID.
func (s *Store) GetAgentIdentityByID(ctx context.Context, id string) (*domain.AgentIdentity, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+agentIdentityColumns+` FROM agent_identities WHERE id = ?`, id)
	return scanAgentIdentity(row)
}

// GetAgentIdentityBySlug retrieves a registered agent identity by unique slug.
func (s *Store) GetAgentIdentityBySlug(ctx context.Context, slug string) (*domain.AgentIdentity, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+agentIdentityColumns+` FROM agent_identities WHERE slug = ?`, slug)
	return scanAgentIdentity(row)
}

// ListAgentIdentities lists registered agents filtered optionally by owner user and active flag.
func (s *Store) ListAgentIdentities(ctx context.Context, ownerUserID *string, activeOnly bool) ([]domain.AgentIdentity, error) {
	var (
		clauses []string
		args    []any
	)
	if ownerUserID != nil {
		clauses = append(clauses, "owner_user_id = ?")
		args = append(args, *ownerUserID)
	}
	if activeOnly {
		clauses = append(clauses, "is_active = 1")
	}
	query := `SELECT ` + agentIdentityColumns + ` FROM agent_identities`
	if len(clauses) > 0 {
		query += ` WHERE ` + strings.Join(clauses, " AND ")
	}
	query += ` ORDER BY id ASC`

	rows, err := s.r().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []domain.AgentIdentity
	for rows.Next() {
		item, err := scanAgentIdentity(rows)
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

// UpdateAgentIdentity updates mutable fields of a registered AI agent identity
// (display_name, agent_kind, runtime_family, default_model, agent_card_json,
// public_key_pem, is_active, owner_user_id, updated_at).
func (s *Store) UpdateAgentIdentity(ctx context.Context, agent *domain.AgentIdentity) error {
	if agent == nil || strings.TrimSpace(agent.ID) == "" {
		return fmt.Errorf("%w: agent id is required", domain.ErrInvalidInput)
	}
	if !agent.AgentKind.Valid() {
		return fmt.Errorf("%w: invalid agent_kind %q", domain.ErrInvalidInput, agent.AgentKind)
	}
	runtimeFamily := agent.RuntimeFamily
	if strings.TrimSpace(runtimeFamily) == "" {
		runtimeFamily = "unknown"
	}
	updatedAt := agent.UpdatedAt
	if strings.TrimSpace(updatedAt) == "" {
		updatedAt = domain.NowUTC()
	}
	res, err := s.w().ExecContext(ctx, `
		UPDATE agent_identities SET
			owner_user_id = ?,
			display_name = ?,
			agent_kind = ?,
			runtime_family = ?,
			default_model = ?,
			agent_card_json = ?,
			public_key_pem = ?,
			is_active = ?,
			updated_at = ?
		WHERE id = ?`,
		nullStr(agent.OwnerUserID),
		agent.DisplayName,
		string(agent.AgentKind),
		runtimeFamily,
		nullStr(agent.DefaultModel),
		defaultJSONObject(agent.AgentCardJSON),
		nullStr(agent.PublicKeyPEM),
		boolToInt(agent.IsActive),
		updatedAt,
		agent.ID,
	)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}
