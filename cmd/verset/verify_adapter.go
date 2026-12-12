package main

import (
	"context"

	"github.com/verset-dev/verset/internal/domain"
	vmcp "github.com/verset-dev/verset/internal/mcp"
	"github.com/verset-dev/verset/internal/verify"
)

// verifyTriggerAdapter adapts *verify.Orchestrator to vmcp.VerificationTriggerer so MCP
// verification_trigger and change_submit execute through the unified M4 sandbox orchestrator.
type verifyTriggerAdapter struct {
	orch *verify.Orchestrator
}

var _ vmcp.VerificationTriggerer = (*verifyTriggerAdapter)(nil)

func newVerifyTriggerAdapter(orch *verify.Orchestrator) *verifyTriggerAdapter {
	return &verifyTriggerAdapter{orch: orch}
}

func (a *verifyTriggerAdapter) TriggerVerification(
	ctx context.Context,
	claims *domain.TokenClaims,
	req vmcp.VerificationTriggerRequest,
) (*vmcp.VerificationTriggerResult, error) {
	res, err := a.orch.Trigger(ctx, verify.TriggerRequest{
		RepoID:              req.RepoID,
		StackID:             req.StackID,
		JJChangeID:          req.JJChangeID,
		RevisionID:          req.RevisionID,
		RunnerKind:          verify.RunnerKind(req.RunnerKind),
		TargetSuite:         req.TargetSuite,
		Claims:              claims,
		TaintedOrigin:       claims != nil && claims.IsTainted(),
		Async:               true,
		ForceBypassDebounce: req.ForceBypassDebounce,
		AffectedPathsOnly:   req.AffectedPathsOnly,
		ClientIP:            req.ClientIP,
		RequestID:           req.RequestID,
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
