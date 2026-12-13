package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/lska367/verset/internal/domain"
)

const tokenColumns = `
	id, token_kind, token_prefix, token_hint, token_hash,
	operator_id, agent_identity_id, repo_id, intent_id,
	scopes_json, write_path_globs_json, deny_path_globs_json, allowed_branches_json, egress_policy_json,
	max_cost_usd, max_tokens, max_verification_runs, max_concurrent_sandboxes,
	taint_state, tainted_at, taint_reason, expires_at, revoked_at, last_used_at, created_at`

func scanToken(sc rowScanner) (*domain.CapabilityToken, error) {
	var (
		t              domain.CapabilityToken
		tokenKind      string
		tokenPrefix    string
		agentID        sql.NullString
		repoID         sql.NullString
		intentID       sql.NullString
		scopesRaw      string
		writeGlobsRaw  string
		denyGlobsRaw   string
		branchesRaw    string
		egressRaw      string
		maxCost        sql.NullFloat64
		maxTokens      sql.NullInt64
		maxVerifyRuns  sql.NullInt64
		taintState     string
		taintedAt      sql.NullString
		taintReason    sql.NullString
		revokedAt      sql.NullString
		lastUsedAt     sql.NullString
	)
	err := sc.Scan(
		&t.ID,
		&tokenKind,
		&tokenPrefix,
		&t.TokenHint,
		&t.TokenHash,
		&t.OperatorID,
		&agentID,
		&repoID,
		&intentID,
		&scopesRaw,
		&writeGlobsRaw,
		&denyGlobsRaw,
		&branchesRaw,
		&egressRaw,
		&maxCost,
		&maxTokens,
		&maxVerifyRuns,
		&t.MaxConcurrentSandboxes,
		&taintState,
		&taintedAt,
		&taintReason,
		&t.ExpiresAt,
		&revokedAt,
		&lastUsedAt,
		&t.CreatedAt,
	)
	if err != nil {
		return nil, mapErr(err)
	}

	t.TokenKind = domain.TokenKind(tokenKind)
	t.TokenPrefix = domain.TokenPrefix(tokenPrefix)
	t.AgentIdentityID = strPtr(agentID)
	t.RepoID = strPtr(repoID)
	t.IntentID = strPtr(intentID)
	t.MaxCostUSD = float64Ptr(maxCost)
	t.MaxTokens = int64Ptr(maxTokens)
	t.MaxVerificationRuns = intPtr(maxVerifyRuns)
	t.TaintState = domain.TaintState(taintState)
	t.TaintedAt = strPtr(taintedAt)
	t.TaintReason = strPtr(taintReason)
	t.RevokedAt = strPtr(revokedAt)
	t.LastUsedAt = strPtr(lastUsedAt)

	var scopeStrs []string
	if err := unmarshalJSONSlice(scopesRaw, &scopeStrs); err != nil {
		return nil, err
	}
	t.Scopes = make([]domain.Scope, len(scopeStrs))
	for i, s := range scopeStrs {
		t.Scopes[i] = domain.Scope(s)
	}
	if err := unmarshalJSONSlice(writeGlobsRaw, &t.WritePathGlobs); err != nil {
		return nil, err
	}
	if err := unmarshalJSONSlice(denyGlobsRaw, &t.DenyPathGlobs); err != nil {
		return nil, err
	}
	if err := unmarshalJSONSlice(branchesRaw, &t.AllowedBranches); err != nil {
		return nil, err
	}
	if strings.TrimSpace(egressRaw) == "" {
		t.EgressPolicy = domain.DefaultEgressPolicy()
	} else {
		if err := json.Unmarshal([]byte(egressRaw), &t.EgressPolicy); err != nil {
			return nil, fmt.Errorf("sqlite: unmarshal egress_policy_json: %w", err)
		}
		if t.EgressPolicy.Allowlist == nil {
			t.EgressPolicy.Allowlist = []string{}
		}
	}
	return &t, nil
}

// CreateToken inserts a new scoped capability token (vsc_*) or human CLI PAT (vsp_*).
func (s *Store) CreateToken(ctx context.Context, token *domain.CapabilityToken) error {
	if token == nil || strings.TrimSpace(token.ID) == "" || strings.TrimSpace(token.TokenHash) == "" || strings.TrimSpace(token.OperatorID) == "" {
		return fmt.Errorf("%w: token id, token_hash, and operator_id are required", domain.ErrInvalidInput)
	}
	if !token.TokenKind.Valid() || !token.TokenPrefix.Valid() || !token.TaintState.Valid() {
		return fmt.Errorf("%w: invalid token enum value", domain.ErrInvalidInput)
	}
	for _, sc := range token.Scopes {
		if !sc.Valid() {
			return fmt.Errorf("%w: invalid scope %q", domain.ErrInvalidInput, sc)
		}
	}

	scopesRaw, err := marshalJSONSlice(token.Scopes)
	if err != nil {
		return err
	}
	writeGlobsRaw, err := marshalJSONSlice(token.WritePathGlobs)
	if err != nil {
		return err
	}
	denyGlobsRaw, err := marshalJSONSlice(token.DenyPathGlobs)
	if err != nil {
		return err
	}
	branchesRaw, err := marshalJSONSlice(token.AllowedBranches)
	if err != nil {
		return err
	}
	egress := token.EgressPolicy
	if strings.TrimSpace(egress.Mode) == "" {
		egress.Mode = "deny_all"
	}
	if egress.Allowlist == nil {
		egress.Allowlist = []string{}
	}
	egressRaw, err := json.Marshal(egress)
	if err != nil {
		return fmt.Errorf("%w: marshal egress policy: %v", domain.ErrInvalidInput, err)
	}

	_, err = s.w().ExecContext(ctx, `
		INSERT INTO capability_tokens (
			id, token_kind, token_prefix, token_hint, token_hash,
			operator_id, agent_identity_id, repo_id, intent_id,
			scopes_json, write_path_globs_json, deny_path_globs_json, allowed_branches_json, egress_policy_json,
			max_cost_usd, max_tokens, max_verification_runs, max_concurrent_sandboxes,
			taint_state, tainted_at, taint_reason, expires_at, revoked_at, last_used_at, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		token.ID,
		string(token.TokenKind),
		string(token.TokenPrefix),
		token.TokenHint,
		token.TokenHash,
		token.OperatorID,
		nullStr(token.AgentIdentityID),
		nullStr(token.RepoID),
		nullStr(token.IntentID),
		scopesRaw,
		writeGlobsRaw,
		denyGlobsRaw,
		branchesRaw,
		string(egressRaw),
		nullFloat64(token.MaxCostUSD),
		nullInt64(token.MaxTokens),
		nullInt(token.MaxVerificationRuns),
		token.MaxConcurrentSandboxes,
		string(token.TaintState),
		nullStr(token.TaintedAt),
		nullStr(token.TaintReason),
		token.ExpiresAt,
		nullStr(token.RevokedAt),
		nullStr(token.LastUsedAt),
		token.CreatedAt,
	)
	return mapErr(err)
}

// GetTokenByID fetches a capability token by ID.
func (s *Store) GetTokenByID(ctx context.Context, id string) (*domain.CapabilityToken, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+tokenColumns+` FROM capability_tokens WHERE id = ?`, id)
	return scanToken(row)
}

// GetTokenByHash fetches a capability token by SHA-256 hex digest.
func (s *Store) GetTokenByHash(ctx context.Context, tokenHash string) (*domain.CapabilityToken, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+tokenColumns+` FROM capability_tokens WHERE token_hash = ?`, tokenHash)
	return scanToken(row)
}

// ListTokensByRepo lists tokens bound to a repository ordered newest-first.
func (s *Store) ListTokensByRepo(ctx context.Context, repoID string) ([]domain.CapabilityToken, error) {
	rows, err := s.r().QueryContext(ctx, `
		SELECT `+tokenColumns+`
		FROM capability_tokens
		WHERE repo_id = ?
		ORDER BY id DESC`, repoID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []domain.CapabilityToken
	for rows.Next() {
		item, err := scanToken(rows)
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

// MarkTokenUsed updates last_used_at on a token.
func (s *Store) MarkTokenUsed(ctx context.Context, id string, usedAt string) error {
	res, err := s.w().ExecContext(ctx, `UPDATE capability_tokens SET last_used_at = ? WHERE id = ?`, usedAt, id)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}

// MarkTokenTainted transitions a token's taint_state (e.g. tainted or quarantined) persistently.
func (s *Store) MarkTokenTainted(ctx context.Context, id string, state domain.TaintState, reason string, taintedAt string) error {
	if !state.Valid() {
		return fmt.Errorf("%w: invalid taint_state %q", domain.ErrInvalidInput, state)
	}
	res, err := s.w().ExecContext(ctx, `
		UPDATE capability_tokens
		SET taint_state = ?, taint_reason = ?, tainted_at = ?
		WHERE id = ?`,
		string(state), reason, taintedAt, id,
	)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}

// UntaintToken resets a token's taint state to clean after explicit human review.
func (s *Store) UntaintToken(ctx context.Context, id string) error {
	res, err := s.w().ExecContext(ctx, `
		UPDATE capability_tokens
		SET taint_state = 'clean', tainted_at = NULL, taint_reason = NULL
		WHERE id = ?`, id,
	)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}

// RevokeToken revokes a single token idempotently (preserving initial revocation timestamp).
func (s *Store) RevokeToken(ctx context.Context, id string, revokedAt string) error {
	res, err := s.w().ExecContext(ctx, `
		UPDATE capability_tokens
		SET revoked_at = COALESCE(revoked_at, ?)
		WHERE id = ?`, revokedAt, id,
	)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}

// RevokeTokensByIntent revokes all unrevoked tokens bound to intentID.
func (s *Store) RevokeTokensByIntent(ctx context.Context, intentID string, revokedAt string) error {
	_, err := s.w().ExecContext(ctx, `
		UPDATE capability_tokens
		SET revoked_at = COALESCE(revoked_at, ?)
		WHERE intent_id = ?`, revokedAt, intentID,
	)
	return mapErr(err)
}

// UpdateTokenPlanUnlock updates scopes and write_path_globs after HITL-1 plan approval.
func (s *Store) UpdateTokenPlanUnlock(ctx context.Context, id string, scopes []domain.Scope, writeGlobs []string) error {
	for _, sc := range scopes {
		if !sc.Valid() {
			return fmt.Errorf("%w: invalid scope %q", domain.ErrInvalidInput, sc)
		}
	}
	scopesRaw, err := marshalJSONSlice(scopes)
	if err != nil {
		return err
	}
	writeGlobsRaw, err := marshalJSONSlice(writeGlobs)
	if err != nil {
		return err
	}
	res, err := s.w().ExecContext(ctx, `
		UPDATE capability_tokens
		SET scopes_json = ?, write_path_globs_json = ?
		WHERE id = ?`, scopesRaw, writeGlobsRaw, id,
	)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}

// ListUserPATs lists all human CLI personal access tokens (vsp_*) owned by userID newest-first.
func (s *Store) ListUserPATs(ctx context.Context, userID string) ([]domain.CapabilityToken, error) {
	if strings.TrimSpace(userID) == "" {
		return nil, fmt.Errorf("%w: user_id is required", domain.ErrInvalidInput)
	}
	rows, err := s.r().QueryContext(ctx, `
		SELECT `+tokenColumns+`
		FROM capability_tokens
		WHERE operator_id = ? AND token_kind = 'human_cli_pat'
		ORDER BY id DESC`, userID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []domain.CapabilityToken
	for rows.Next() {
		item, err := scanToken(rows)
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
