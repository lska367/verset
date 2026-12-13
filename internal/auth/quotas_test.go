package auth_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/domain"
)

type quotaMemStore struct {
	*memStore
	qMu             sync.RWMutex
	costByToken     map[string]float64
	activeByToken   map[string]int
	activeByRepo    map[string]int
	costErr         error
	activeVerifyErr error
}

func newQuotaMemStore() *quotaMemStore {
	return &quotaMemStore{
		memStore:      newMemStore(),
		costByToken:   make(map[string]float64),
		activeByToken: make(map[string]int),
		activeByRepo:  make(map[string]int),
	}
}

func (q *quotaMemStore) ListUserPATs(context.Context, string) ([]domain.CapabilityToken, error) {
	return nil, nil
}
func (q *quotaMemStore) SumAgentRunCostForToken(_ context.Context, tokenID string) (float64, error) {
	q.qMu.RLock()
	defer q.qMu.RUnlock()
	if q.costErr != nil {
		return 0, q.costErr
	}
	return q.costByToken[tokenID], nil
}
func (q *quotaMemStore) CountActiveVerificationsForToken(_ context.Context, tokenID string) (int, error) {
	q.qMu.RLock()
	defer q.qMu.RUnlock()
	if q.activeVerifyErr != nil {
		return 0, q.activeVerifyErr
	}
	return q.activeByToken[tokenID], nil
}
func (q *quotaMemStore) CountActiveVerificationsForRepo(_ context.Context, repoID string) (int, error) {
	q.qMu.RLock()
	defer q.qMu.RUnlock()
	return q.activeByRepo[repoID], nil
}

var _ domain.QuotaStore = (*quotaMemStore)(nil)

func TestCheckCostAndSandboxQuotas(t *testing.T) {
	ctx := context.Background()
	qs := newQuotaMemStore()
	tokID := domain.MustNewID()
	maxCost := 5.0
	zeroCost := 0.0

	// Nil / disabled / nil store cases always succeed.
	if err := auth.CheckCostQuota(ctx, qs, nil); err != nil {
		t.Fatalf("nil tok cost check: %v", err)
	}
	if err := auth.CheckCostQuota(ctx, nil, &domain.CapabilityToken{ID: tokID, MaxCostUSD: &maxCost}); err != nil {
		t.Fatalf("nil qStore cost check: %v", err)
	}
	if err := auth.CheckCostQuota(ctx, qs, &domain.CapabilityToken{ID: tokID, MaxCostUSD: &zeroCost}); err != nil {
		t.Fatalf("zero MaxCostUSD check: %v", err)
	}
	if err := auth.CheckSandboxQuota(ctx, qs, nil); err != nil {
		t.Fatalf("nil tok sandbox check: %v", err)
	}
	if err := auth.CheckSandboxQuota(ctx, nil, &domain.CapabilityToken{ID: tokID, MaxConcurrentSandboxes: 1}); err != nil {
		t.Fatalf("nil qStore sandbox check: %v", err)
	}
	if err := auth.CheckSandboxQuota(ctx, qs, &domain.CapabilityToken{ID: tokID, MaxConcurrentSandboxes: 0}); err != nil {
		t.Fatalf("zero MaxConcurrentSandboxes check: %v", err)
	}

	tok := &domain.CapabilityToken{
		ID:                     tokID,
		MaxCostUSD:             &maxCost,
		MaxConcurrentSandboxes: 2,
	}

	// Below limit -> OK
	qs.costByToken[tokID] = 4.50
	if err := auth.CheckCostQuota(ctx, qs, tok); err != nil {
		t.Fatalf("cost below limit should succeed: %v", err)
	}
	if err := auth.CheckCostQuotaWithDelta(ctx, qs, tok, 0.50); err != nil {
		t.Fatalf("cost+delta == limit should succeed: %v", err)
	}
	if err := auth.CheckCostQuotaWithDelta(ctx, qs, tok, 0.51); !errors.Is(err, domain.ErrQuotaCostExceeded) {
		t.Fatalf("cost+delta > limit err = %v, want ErrQuotaCostExceeded", err)
	}

	// At and above limit -> ErrQuotaCostExceeded
	qs.costByToken[tokID] = 5.00
	if err := auth.CheckCostQuota(ctx, qs, tok); !errors.Is(err, domain.ErrQuotaCostExceeded) {
		t.Fatalf("cost == limit err = %v, want ErrQuotaCostExceeded", err)
	}
	qs.costByToken[tokID] = 7.25
	if err := auth.CheckCostQuota(ctx, qs, tok); !errors.Is(err, domain.ErrQuotaCostExceeded) {
		t.Fatalf("cost > limit err = %v, want ErrQuotaCostExceeded", err)
	}

	// Sandbox concurrency below/at/above limit.
	qs.activeByToken[tokID] = 1
	if err := auth.CheckSandboxQuota(ctx, qs, tok); err != nil {
		t.Fatalf("active < limit should succeed: %v", err)
	}
	qs.activeByToken[tokID] = 2
	if err := auth.CheckSandboxQuota(ctx, qs, tok); !errors.Is(err, domain.ErrQuotaSandboxExceeded) {
		t.Fatalf("active == limit err = %v, want ErrQuotaSandboxExceeded", err)
	}
	qs.activeByToken[tokID] = 4
	if err := auth.CheckSandboxQuota(ctx, qs, tok); !errors.Is(err, domain.ErrQuotaSandboxExceeded) {
		t.Fatalf("active > limit err = %v, want ErrQuotaSandboxExceeded", err)
	}

	// Store errors propagate.
	qs.costErr = errors.New("cost query failed")
	if err := auth.CheckCostQuota(ctx, qs, tok); err == nil || errors.Is(err, domain.ErrQuotaCostExceeded) {
		t.Fatalf("expected propagated store error, got %v", err)
	}
	qs.costErr = nil
	qs.activeVerifyErr = errors.New("verify query failed")
	if err := auth.CheckSandboxQuota(ctx, qs, tok); err == nil || errors.Is(err, domain.ErrQuotaSandboxExceeded) {
		t.Fatalf("expected propagated store error, got %v", err)
	}
}

func TestTokenServiceEnforcesRuntimeQuotasViaTypeAssertion(t *testing.T) {
	ctx := context.Background()
	qStore := newQuotaMemStore()
	now := domain.FormatUTC(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))

	alice := domain.User{ID: domain.MustNewID(), Username: "alice", Email: "a@verset.dev", Role: domain.UserRoleMember, IsActive: true, CreatedAt: now, UpdatedAt: now}
	agent := domain.AgentIdentity{ID: domain.MustNewID(), OwnerUserID: &alice.ID, Slug: "coder", AgentKind: domain.AgentKindLocalCLI, RuntimeFamily: "codex", IsActive: true, CreatedAt: now, UpdatedAt: now}
	repo := domain.Repository{ID: domain.MustNewID(), OwnerID: alice.ID, OwnerSlug: "alice", Name: "app", Visibility: domain.VisibilityPrivate, DefaultBranch: "main", PolicyJSON: `{"require_plan_gate":false}`, CreatedAt: now, UpdatedAt: now}
	_ = qStore.CreateUser(ctx, &alice)
	_ = qStore.CreateAgentIdentity(ctx, &agent)
	_ = qStore.CreateRepository(ctx, &repo)

	// NewTokenServiceFromStore discovers domain.QuotaStore automatically via type assertion.
	svc := auth.NewTokenServiceFromStore(qStore)

	maxCost := 1.50
	minted, err := svc.MintCapabilityToken(ctx, auth.MintTokenRequest{
		TokenKind:              domain.TokenKindAgentCapability,
		OperatorID:             alice.ID,
		AgentIdentityID:        &agent.ID,
		RepoID:                 &repo.ID,
		Scopes:                 []domain.Scope{domain.ScopeReadRepo, domain.ScopeWriteChanges, domain.ScopeExecVerify, domain.ScopeWriteTelemetry},
		WritePathGlobs:         []string{"src/**"},
		MaxCostUSD:             &maxCost,
		MaxConcurrentSandboxes: 1,
		TTL:                    time.Hour,
	})
	if err != nil {
		t.Fatalf("MintCapabilityToken: %v", err)
	}

	claims, err := svc.AuthenticateAgentToken(ctx, minted.PlaintextToken, auth.AuthOptions{ExpectedRepoID: repo.ID})
	if err != nil {
		t.Fatalf("AuthenticateAgentToken: %v", err)
	}

	// Below both quotas -> write and verify pass.
	qStore.costByToken[minted.Token.ID] = 0.75
	qStore.activeByToken[minted.Token.ID] = 0
	if err := svc.CheckCostQuota(ctx, minted.Token.ID); err != nil {
		t.Fatalf("svc.CheckCostQuota below limit: %v", err)
	}
	if err := svc.CheckSandboxQuota(ctx, minted.Token.ID); err != nil {
		t.Fatalf("svc.CheckSandboxQuota below limit: %v", err)
	}
	if err := svc.AuthorizeToolOrAction(ctx, claims, auth.ActionAuthRequest{
		Action:     auth.ActionWriteFiles,
		WritePaths: []string{"src/app.go"},
	}); err != nil {
		t.Fatalf("write below cost quota failed: %v", err)
	}
	if err := svc.AuthorizeToolOrAction(ctx, claims, auth.ActionAuthRequest{
		Action:      auth.ActionTriggerVerification,
		RunnerKind:  domain.RunnerRootlessContainer,
		NetworkMode: domain.NetworkPolicyNone,
	}); err != nil {
		t.Fatalf("verify below sandbox quota failed: %v", err)
	}

	// Active sandbox reaches MaxConcurrentSandboxes -> ActionTriggerVerification returns ErrQuotaSandboxExceeded.
	qStore.activeByToken[minted.Token.ID] = 1
	if err := svc.AuthorizeToolOrAction(ctx, claims, auth.ActionAuthRequest{
		Action:      auth.ActionTriggerVerification,
		RunnerKind:  domain.RunnerRootlessContainer,
		NetworkMode: domain.NetworkPolicyNone,
	}); !errors.Is(err, domain.ErrQuotaSandboxExceeded) {
		t.Fatalf("verify at sandbox limit err = %v, want ErrQuotaSandboxExceeded", err)
	}
	if ev, ok := qStore.lastAuditEvent(); !ok || ev.EventType != "policy.quota_sandbox_exceeded" {
		t.Fatalf("expected policy.quota_sandbox_exceeded audit event, got %+v", ev)
	}

	// Telemetry reporting with CostUSDDelta pushing over MaxCostUSD -> ErrQuotaCostExceeded.
	qStore.activeByToken[minted.Token.ID] = 0
	if err := svc.AuthorizeToolOrAction(ctx, claims, auth.ActionAuthRequest{
		Action:       auth.ActionReportTelemetry,
		CostUSDDelta: 0.90,
	}); !errors.Is(err, domain.ErrQuotaCostExceeded) {
		t.Fatalf("telemetry projected cost over limit err = %v, want ErrQuotaCostExceeded", err)
	}

	// Accumulated cost reaches MaxCostUSD -> write and verify both blocked.
	qStore.costByToken[minted.Token.ID] = 1.50
	if err := svc.CheckCostQuota(ctx, minted.Token.ID); !errors.Is(err, domain.ErrQuotaCostExceeded) {
		t.Fatalf("svc.CheckCostQuota at limit err = %v, want ErrQuotaCostExceeded", err)
	}
	if err := svc.AuthorizeToolOrAction(ctx, claims, auth.ActionAuthRequest{
		Action:     auth.ActionWriteFiles,
		WritePaths: []string{"src/app.go"},
	}); !errors.Is(err, domain.ErrQuotaCostExceeded) {
		t.Fatalf("write at cost limit err = %v, want ErrQuotaCostExceeded", err)
	}
	if ev, ok := qStore.lastAuditEvent(); !ok || ev.EventType != "policy.quota_cost_exceeded" {
		t.Fatalf("expected policy.quota_cost_exceeded audit event, got %+v", ev)
	}
}
