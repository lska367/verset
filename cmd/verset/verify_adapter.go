package main

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/lska367/verset/internal/config"
	"github.com/lska367/verset/internal/domain"
	vmcp "github.com/lska367/verset/internal/mcp"
	"github.com/lska367/verset/internal/verify"
)

// verifyTriggerAdapter adapts *verify.Orchestrator to vmcp.VerificationTriggerer so MCP
// verification_trigger and change_submit execute through the unified sandbox orchestrator
// with token provenance, concurrent sandbox quotas, and structured SARIF/Cobertura ingestion.
type verifyTriggerAdapter struct {
	orch  *verify.Orchestrator
	store domain.TokenStore
}

var _ vmcp.VerificationTriggerer = (*verifyTriggerAdapter)(nil)

func newVerifyTriggerAdapter(orch *verify.Orchestrator, stores ...domain.TokenStore) *verifyTriggerAdapter {
	var tokStore domain.TokenStore
	if len(stores) > 0 {
		tokStore = stores[0]
	}
	return &verifyTriggerAdapter{
		orch:  orch,
		store: tokStore,
	}
}

func (a *verifyTriggerAdapter) TriggerVerification(
	ctx context.Context,
	claims *domain.TokenClaims,
	req vmcp.VerificationTriggerRequest,
) (*vmcp.VerificationTriggerResult, error) {
	triggeredByTokenID := strings.TrimSpace(req.TriggeredByTokenID)
	if triggeredByTokenID == "" && claims != nil {
		triggeredByTokenID = strings.TrimSpace(claims.TokenID)
	}

	maxConcurrent := 0
	if a.store != nil && triggeredByTokenID != "" {
		if tok, err := a.store.GetTokenByID(ctx, triggeredByTokenID); err == nil && tok != nil && tok.MaxConcurrentSandboxes > 0 {
			maxConcurrent = tok.MaxConcurrentSandboxes
		}
	}

	res, err := a.orch.Trigger(ctx, verify.TriggerRequest{
		RepoID:                 req.RepoID,
		StackID:                req.StackID,
		JJChangeID:             req.JJChangeID,
		RevisionID:             req.RevisionID,
		RunnerKind:             verify.RunnerKind(req.RunnerKind),
		TargetSuite:            req.TargetSuite,
		TriggeredByTokenID:     triggeredByTokenID,
		MaxConcurrentSandboxes: maxConcurrent,
		Claims:                 claims,
		TaintedOrigin:          claims != nil && claims.IsTainted(),
		Async:                  true,
		ForceBypassDebounce:    req.ForceBypassDebounce,
		AffectedPathsOnly:      req.AffectedPathsOnly,
		ClientIP:               req.ClientIP,
		RequestID:              req.RequestID,
	})
	if err != nil {
		return nil, err
	}
	return &vmcp.VerificationTriggerResult{
		BundleID:            res.BundleID,
		Status:              res.Status,
		RunnerKind:          res.RunnerKind.ToDomain(),
		TreeSHA:             res.TreeSHA,
		CoalescedByDebounce: res.CoalescedByDebounce,
		RemainingRuns:       res.RemainingRuns,
	}, nil
}

// IngestVerificationResult forwards external CI callback payloads including SARIFJSON and CoberturaXML
// into the verification orchestrator.
func (a *verifyTriggerAdapter) IngestVerificationResult(
	ctx context.Context,
	req verify.IngestRequest,
	sarifJSON json.RawMessage,
	coberturaXML string,
) (*domain.VerificationBundle, error) {
	if len(sarifJSON) > 0 && len(req.SARIFJSON) == 0 {
		req.SARIFJSON = sarifJSON
	}
	if strings.TrimSpace(coberturaXML) != "" && strings.TrimSpace(req.CoberturaXML) == "" {
		req.CoberturaXML = coberturaXML
	}
	return a.orch.IngestResult(ctx, req)
}

func buildOrchestratorConfig(cfg *config.Config, store domain.Store, signer *verify.AttestationSigner) verify.OrchestratorConfig {
	oc := verify.OrchestratorConfig{
		AttestationSigner: signer,
	}
	if cfg != nil {
		oc.DefaultRunner = cfg.VerifyRunner
		oc.DefaultEgressPolicy = verify.ParseConfigEgressPolicy(cfg.VerifyEgressPolicy)
		oc.DefaultEgressAllowlist = cfg.VerifyEgressAllowlist
		oc.BaseURL = cfg.BaseURL
		oc.DefaultWebhookURL = cfg.VerifyWebhookURL
		oc.WebhookSecret = cfg.VerifyWebhookSecret
	}
	if qs, ok := store.(domain.QuotaStore); ok {
		oc.QuotaStore = qs
	}
	return oc
}
