package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/lska367/verset/internal/domain"
)

const agentRunColumns = `
	id, repo_id, intent_id, stack_id, change_id, operator_id, agent_identity_id,
	capability_token_id, otel_trace_id, otel_root_span_id, gen_ai_provider,
	gen_ai_request_model, gen_ai_response_model, status, input_tokens, output_tokens,
	cache_read_tokens, cost_usd, duration_ms, prompt_digest_sha256, trajectory_format,
	trajectory_blob_sha256, trajectory_size_bytes, agent_trace_json, summary_text,
	error_message, started_at, ended_at, created_at, updated_at`

func scanAgentRun(sc rowScanner) (*domain.AgentRun, error) {
	var (
		ar           domain.AgentRun
		intentID     sql.NullString
		stackID      sql.NullString
		changeID     sql.NullString
		tokenID      sql.NullString
		traceID      sql.NullString
		rootSpanID   sql.NullString
		respModel    sql.NullString
		status       string
		promptDigest sql.NullString
		trajFmt      string
		trajBlob     sql.NullString
		errMsg       sql.NullString
		endedAt      sql.NullString
	)
	err := sc.Scan(
		&ar.ID,
		&ar.RepoID,
		&intentID,
		&stackID,
		&changeID,
		&ar.OperatorID,
		&ar.AgentIdentityID,
		&tokenID,
		&traceID,
		&rootSpanID,
		&ar.GenAIProvider,
		&ar.GenAIRequestModel,
		&respModel,
		&status,
		&ar.InputTokens,
		&ar.OutputTokens,
		&ar.CacheReadTokens,
		&ar.CostUSD,
		&ar.DurationMS,
		&promptDigest,
		&trajFmt,
		&trajBlob,
		&ar.TrajectorySizeBytes,
		&ar.AgentTraceJSON,
		&ar.SummaryText,
		&errMsg,
		&ar.StartedAt,
		&endedAt,
		&ar.CreatedAt,
		&ar.UpdatedAt,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	ar.IntentID = strPtr(intentID)
	ar.StackID = strPtr(stackID)
	ar.ChangeID = strPtr(changeID)
	ar.CapabilityTokenID = strPtr(tokenID)
	ar.OTelTraceID = strPtr(traceID)
	ar.OTelRootSpanID = strPtr(rootSpanID)
	ar.GenAIResponseModel = strPtr(respModel)
	ar.Status = domain.AgentRunStatus(status)
	ar.PromptDigestSHA256 = strPtr(promptDigest)
	ar.TrajectoryFormat = domain.TrajectoryFormat(trajFmt)
	ar.TrajectoryBlobSHA256 = strPtr(trajBlob)
	ar.ErrorMessage = strPtr(errMsg)
	ar.EndedAt = strPtr(endedAt)
	return &ar, nil
}

// CreateAgentRun persists an OTel GenAI / Agent Trace compatible execution session.
func (s *Store) CreateAgentRun(ctx context.Context, run *domain.AgentRun) error {
	if run == nil || strings.TrimSpace(run.ID) == "" || strings.TrimSpace(run.RepoID) == "" ||
		strings.TrimSpace(run.OperatorID) == "" || strings.TrimSpace(run.AgentIdentityID) == "" {
		return fmt.Errorf("%w: agent run id, repo_id, operator_id, and agent_identity_id are required", domain.ErrInvalidInput)
	}
	if !run.Status.Valid() || !run.TrajectoryFormat.Valid() {
		return fmt.Errorf("%w: invalid agent run enum", domain.ErrInvalidInput)
	}
	provider := run.GenAIProvider
	if strings.TrimSpace(provider) == "" {
		provider = "unknown"
	}
	reqModel := run.GenAIRequestModel
	if strings.TrimSpace(reqModel) == "" {
		reqModel = "unknown"
	}

	_, err := s.w().ExecContext(ctx, `
		INSERT INTO agent_runs (
			id, repo_id, intent_id, stack_id, change_id, operator_id, agent_identity_id,
			capability_token_id, otel_trace_id, otel_root_span_id, gen_ai_provider,
			gen_ai_request_model, gen_ai_response_model, status, input_tokens, output_tokens,
			cache_read_tokens, cost_usd, duration_ms, prompt_digest_sha256, trajectory_format,
			trajectory_blob_sha256, trajectory_size_bytes, agent_trace_json, summary_text,
			error_message, started_at, ended_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		run.ID,
		run.RepoID,
		nullStr(run.IntentID),
		nullStr(run.StackID),
		nullStr(run.ChangeID),
		run.OperatorID,
		run.AgentIdentityID,
		nullStr(run.CapabilityTokenID),
		nullStr(run.OTelTraceID),
		nullStr(run.OTelRootSpanID),
		provider,
		reqModel,
		nullStr(run.GenAIResponseModel),
		string(run.Status),
		run.InputTokens,
		run.OutputTokens,
		run.CacheReadTokens,
		run.CostUSD,
		run.DurationMS,
		nullStr(run.PromptDigestSHA256),
		string(run.TrajectoryFormat),
		nullStr(run.TrajectoryBlobSHA256),
		run.TrajectorySizeBytes,
		defaultJSONObject(run.AgentTraceJSON),
		run.SummaryText,
		nullStr(run.ErrorMessage),
		run.StartedAt,
		nullStr(run.EndedAt),
		run.CreatedAt,
		run.UpdatedAt,
	)
	return mapErr(err)
}

// GetAgentRunByID retrieves an AgentRun by UUIDv7 ID.
func (s *Store) GetAgentRunByID(ctx context.Context, id string) (*domain.AgentRun, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+agentRunColumns+` FROM agent_runs WHERE id = ?`, id)
	return scanAgentRun(row)
}

// ListAgentRunsByChange lists all AgentRuns associated with a Change newest-first.
func (s *Store) ListAgentRunsByChange(ctx context.Context, changeID string) ([]domain.AgentRun, error) {
	rows, err := s.r().QueryContext(ctx, `
		SELECT `+agentRunColumns+`
		FROM agent_runs
		WHERE change_id = ?
		ORDER BY started_at DESC, id DESC`, changeID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []domain.AgentRun
	for rows.Next() {
		item, err := scanAgentRun(rows)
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

// SumTokenUsageByCapabilityToken aggregates total input tokens, output tokens, and USD cost
// consumed under a capability token for budget circuit breaking.
func (s *Store) SumTokenUsageByCapabilityToken(ctx context.Context, tokenID string) (int64, int64, float64, error) {
	var (
		inTok  int64
		outTok int64
		cost   float64
	)
	err := s.r().QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(input_tokens), 0),
			COALESCE(SUM(output_tokens), 0),
			COALESCE(SUM(cost_usd), 0.0)
		FROM agent_runs
		WHERE capability_token_id = ?`, tokenID,
	).Scan(&inTok, &outTok, &cost)
	if err != nil {
		return 0, 0, 0, mapErr(err)
	}
	return inTok, outTok, cost, nil
}

// SumAgentRunCostForToken returns total accumulated USD cost across all agent_runs
// attributed to capability tokenID.
func (s *Store) SumAgentRunCostForToken(ctx context.Context, tokenID string) (float64, error) {
	var cost float64
	err := s.r().QueryRowContext(ctx, `
		SELECT COALESCE(SUM(cost_usd), 0.0)
		FROM agent_runs
		WHERE capability_token_id = ?`, tokenID,
	).Scan(&cost)
	if err != nil {
		return 0, mapErr(err)
	}
	return cost, nil
}
