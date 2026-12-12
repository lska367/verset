package hitl_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/verset-dev/verset/internal/auth"
	"github.com/verset-dev/verset/internal/config"
	"github.com/verset-dev/verset/internal/domain"
	"github.com/verset-dev/verset/internal/hitl"
	"github.com/verset-dev/verset/internal/store/sqlite"
	"github.com/verset-dev/verset/internal/vcs/jjengine"
)

type hitlTestHarness struct {
	t          *testing.T
	ctx        context.Context
	cfg        *config.Config
	store      *sqlite.Store
	authSvc    *auth.TokenService
	engine     *jjengine.Service
	hitlSvc    *hitl.Service
	alice      *domain.User
	bob        *domain.User
	codeAgent  *domain.AgentIdentity
	reviewBot  *domain.AgentIdentity
	repo       *domain.Repository
	bareGitDir string
	baseMain   string
}

func newHITLHarness(t *testing.T, policy *domain.RepoPolicy) *hitlTestHarness {
	t.Helper()
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.DefaultConfig()
	cfg.DataDir = filepath.Join(tmpDir, "data")
	cfg.SQLiteBusyTimeoutMS = 5000

	store, err := sqlite.Open(ctx, cfg)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("store.Migrate: %v", err)
	}

	authSvc := auth.NewTokenServiceFromStore(store)
	eng, err := jjengine.NewEngine(ctx, cfg, store, jjengine.WithLeaseTTL(15*time.Second))
	if err != nil {
		t.Fatalf("jjengine.NewEngine: %v", err)
	}
	hitlSvc, err := hitl.NewService(hitl.Dependencies{
		Store:  store,
		Auth:   authSvc,
		Engine: eng,
	})
	if err != nil {
		t.Fatalf("hitl.NewService: %v", err)
	}

	now := domain.NowUTC()
	alice := &domain.User{
		ID:                domain.MustNewID(),
		Username:          "alice",
		Email:             "alice@verset.local",
		DisplayName:       "Alice Operator",
		Role:              domain.UserRoleAdmin,
		IsActive:          true,
		SSHPublicKeysJSON: "[]",
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	bob := &domain.User{
		ID:                domain.MustNewID(),
		Username:          "bob",
		Email:             "bob@verset.local",
		DisplayName:       "Bob Reviewer",
		Role:              domain.UserRoleMember,
		IsActive:          true,
		SSHPublicKeysJSON: "[]",
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	for _, u := range []*domain.User{alice, bob} {
		if err := store.CreateUser(ctx, u); err != nil {
			t.Fatalf("CreateUser(%s): %v", u.Username, err)
		}
	}

	codeAgent := &domain.AgentIdentity{
		ID:            domain.MustNewID(),
		OwnerUserID:   &alice.ID,
		Slug:          "claude-coder",
		DisplayName:   "Claude Coder",
		AgentKind:     domain.AgentKindLocalCLI,
		RuntimeFamily: "anthropic",
		AgentCardJSON: "{}",
		IsActive:      true,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	reviewBot := &domain.AgentIdentity{
		ID:            domain.MustNewID(),
		OwnerUserID:   &bob.ID,
		Slug:          "sec-review-bot",
		DisplayName:   "Security Review Bot",
		AgentKind:     domain.AgentKindReviewBot,
		RuntimeFamily: "openai",
		AgentCardJSON: "{}",
		IsActive:      true,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	for _, ag := range []*domain.AgentIdentity{codeAgent, reviewBot} {
		if err := store.CreateAgentIdentity(ctx, ag); err != nil {
			t.Fatalf("CreateAgentIdentity(%s): %v", ag.Slug, err)
		}
	}

	if policy == nil {
		p := domain.RepoPolicy{
			AllowOperatorApproveAgent:     true,
			AllowHumanSelfApprove:         false,
			RequirePlanGate:               true,
			RequireVerification:           true,
			RequireHITLUntaintBeforeWrite: false,
			SensitivePathGlobs:            []string{"internal/auth/**"},
			DebounceWindowSec:             10,
		}
		policy = &p
	}
	policyJSON, err := json.Marshal(policy)
	if err != nil {
		t.Fatalf("marshal policy: %v", err)
	}

	repoID := domain.MustNewID()
	repo := &domain.Repository{
		ID:               repoID,
		OwnerID:          alice.ID,
		OwnerSlug:        alice.Username,
		Name:             "core",
		Description:      "hitl test repo",
		Visibility:       domain.VisibilityPrivate,
		DefaultBranch:    "main",
		StorageRelPath:   "repos/" + repoID,
		AgentsMDCached:   "",
		PolicyJSON:       string(policyJSON),
		MirrorAuthKind:   domain.MirrorAuthNone,
		MirrorLastStatus: domain.MirrorSyncNever,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := store.CreateRepository(ctx, repo); err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}
	if err := eng.InitRepo(ctx, repo.ID, repo.DefaultBranch); err != nil {
		t.Fatalf("InitRepo: %v", err)
	}
	repo, err = store.GetRepositoryByID(ctx, repo.ID)
	if err != nil {
		t.Fatalf("GetRepositoryByID: %v", err)
	}

	bareDir := filepath.Join(cfg.ReposDir(), repo.ID, "repo.git")
	h := &hitlTestHarness{
		t:          t,
		ctx:        ctx,
		cfg:        cfg,
		store:      store,
		authSvc:    authSvc,
		engine:     eng,
		hitlSvc:    hitlSvc,
		alice:      alice,
		bob:        bob,
		codeAgent:  codeAgent,
		reviewBot:  reviewBot,
		repo:       repo,
		bareGitDir: bareDir,
	}
	h.seedTrunk()
	return h
}

func (h *hitlTestHarness) seedTrunk() {
	h.t.Helper()
	work := filepath.Join(h.t.TempDir(), "seed-work")
	runCmd(h.t, "", "git", "clone", h.bareGitDir, work)
	runCmd(h.t, work, "git", "config", "user.name", "Alice")
	runCmd(h.t, work, "git", "config", "user.email", "alice@verset.local")

	for rel, body := range map[string]string{
		"README.md":             "v1\n",
		"src/app.go":            "package src\n\nfunc Value() int { return 1 }\n",
		"internal/auth/guard.go": "package auth\n\nfunc Guard() bool { return true }\n",
	} {
		full := filepath.Join(work, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			h.t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			h.t.Fatal(err)
		}
	}

	runCmd(h.t, work, "git", "add", ".")
	runCmd(h.t, work, "git", "commit", "-m", "init trunk")

	cmd := exec.Command("git", "-C", work, "push", "origin", "HEAD:refs/heads/main")
	cmd.Env = append(os.Environ(), "VERSET_HOOK_BIN=/bin/true", "GIT_TERMINAL_PROMPT=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		h.t.Fatalf("git push main failed: %v\n%s", err, string(out))
	}
	newOID := runCmd(h.t, work, "git", "rev-parse", "HEAD")

	lease, err := h.engine.BeginPushLease(h.ctx, jjengine.PushLeaseRequest{
		RepoID:     h.repo.ID,
		OperatorID: h.alice.ID,
	})
	if err != nil {
		h.t.Fatalf("BeginPushLease seed: %v", err)
	}
	updates := []jjengine.RefUpdate{{
		OldOID:  jjengine.ZeroOID,
		NewOID:  newOID,
		RefName: "refs/heads/main",
	}}
	if err := h.engine.ValidatePushObjects(h.ctx, lease, updates); err != nil {
		_ = h.engine.AbortPushLease(h.ctx, lease.PushTxID)
		h.t.Fatalf("ValidatePushObjects seed: %v", err)
	}
	if _, err := h.engine.CommitPushLease(h.ctx, lease, updates); err != nil {
		h.t.Fatalf("CommitPushLease seed: %v", err)
	}
	h.baseMain = newOID
}

func (h *hitlTestHarness) mintAgentToken(operator *domain.User, agent *domain.AgentIdentity, intentID *string, scopes []domain.Scope, writeGlobs []string) (*domain.CapabilityToken, *domain.TokenClaims) {
	h.t.Helper()
	res, err := h.authSvc.MintCapabilityToken(h.ctx, auth.MintTokenRequest{
		TokenKind:       domain.TokenKindAgentCapability,
		OperatorID:      operator.ID,
		AgentIdentityID: &agent.ID,
		RepoID:          &h.repo.ID,
		IntentID:        intentID,
		Scopes:          scopes,
		WritePathGlobs:  writeGlobs,
		DenyPathGlobs:   domain.CloneDefaultDenyPathGlobs(),
		TTL:             time.Hour,
	})
	if err != nil {
		h.t.Fatalf("MintCapabilityToken: %v", err)
	}
	claims, err := h.authSvc.AuthenticateAgentToken(h.ctx, res.PlaintextToken, auth.AuthOptions{ExpectedRepoID: h.repo.ID})
	if err != nil {
		h.t.Fatalf("AuthenticateAgentToken: %v", err)
	}
	return res.Token, claims
}

func (h *hitlTestHarness) mintHumanPAT(user *domain.User) *domain.TokenClaims {
	h.t.Helper()
	res, err := h.authSvc.MintCapabilityToken(h.ctx, auth.MintTokenRequest{
		TokenKind:  domain.TokenKindHumanCLIPAT,
		OperatorID: user.ID,
		RepoID:     &h.repo.ID,
		Scopes: []domain.Scope{
			domain.ScopeReadRepo,
			domain.ScopeWriteIntentPlan,
			domain.ScopeWriteChanges,
			domain.ScopeWriteReviewFeedback,
		},
		TTL: time.Hour,
	})
	if err != nil {
		h.t.Fatalf("MintCapabilityToken(PAT): %v", err)
	}
	_, claims, err := h.authSvc.AuthenticateHumanPAT(h.ctx, res.PlaintextToken, auth.AuthOptions{ExpectedRepoID: h.repo.ID})
	if err != nil {
		h.t.Fatalf("AuthenticateHumanPAT: %v", err)
	}
	return claims
}

func (h *hitlTestHarness) recordPassedVerification(patch *jjengine.ApplyPatchResult, intentID *string) {
	h.t.Helper()
	now := domain.NowUTC()
	if err := h.store.CreateVerificationBundle(h.ctx, &domain.VerificationBundle{
		ID:                domain.MustNewID(),
		RepoID:            h.repo.ID,
		StackID:           patch.StackID,
		ChangeID:          patch.ChangeID,
		ChangeRevisionID:  patch.RevisionID,
		IntentID:          intentID,
		CommitSHA:         patch.CommitSHA,
		TreeSHA:           patch.TreeSHA,
		RunnerKind:        domain.RunnerRootlessContainer,
		Status:            domain.VerificationPassed,
		EnvironmentDigest: "oci://local-test",
		NetworkPolicy:     domain.NetworkPolicyNone,
		Command:           []string{"go", "test", "./..."},
		FlakyTests:        []string{},
		SASTSummaryJSON:   "{}",
		Artifacts:         []domain.VerificationArtifact{},
		AttestationFormat: domain.AttestationNone,
		CreatedAt:         now,
		UpdatedAt:         now,
	}); err != nil {
		h.t.Fatalf("CreateVerificationBundle: %v", err)
	}
}

func (h *hitlTestHarness) hasAuditEvent(eventType string, resourceID string) bool {
	h.t.Helper()
	events, _, err := h.store.ListAuditEventsByRepo(h.ctx, h.repo.ID, "", 100)
	if err != nil {
		h.t.Fatalf("ListAuditEventsByRepo: %v", err)
	}
	for _, ev := range events {
		if ev.EventType == eventType && (resourceID == "" || (ev.ResourceID != nil && *ev.ResourceID == resourceID)) {
			return true
		}
	}
	return false
}

func runCmd(t *testing.T, dir, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v failed: %v\n%s", name, args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestPlanGateLifecycleAndOptimisticLocking(t *testing.T) {
	h := newHITLHarness(t, nil)

	// 1. Untrusted external issue automatically marks intent tainted and emits audit event.
	extRef := "gh#42"
	extIntent, err := h.hitlSvc.CreateIntent(h.ctx, hitl.CreateIntentRequest{
		RepoID:          h.repo.ID,
		Title:           "Fix external issue #42",
		SpecMarkdown:    "Issue body from public GitHub",
		OriginKind:      domain.IntentOriginExternalIssue,
		ExternalRef:     &extRef,
		TrustTier:       domain.TrustTierUntrustedExternal,
		CreatedByUserID: h.alice.ID,
		AssignedAgentID: &h.codeAgent.ID,
	})
	if err != nil {
		t.Fatalf("CreateIntent external: %v", err)
	}
	if !extIntent.IsTainted {
		t.Fatalf("expected external_issue intent to have IsTainted=true")
	}
	if extIntent.Status != domain.IntentDraft {
		t.Fatalf("expected initial status draft, got %s", extIntent.Status)
	}
	if !h.hasAuditEvent("hitl.intent_created", extIntent.ID) {
		t.Fatalf("expected hitl.intent_created audit event for %s", extIntent.ID)
	}

	// Mint intent-bound token WITHOUT ScopeWriteChanges initially (pre-plan gate).
	_, planOnlyClaims := h.mintAgentToken(
		h.alice,
		h.codeAgent,
		&extIntent.ID,
		[]domain.Scope{domain.ScopeReadRepo, domain.ScopeWriteIntentPlan},
		[]string{"docs/**"},
	)

	// Agent creates another clean intent via MCP and sees plan proposal flow.
	cleanIntent, err := h.hitlSvc.CreateIntent(h.ctx, hitl.CreateIntentRequest{
		RepoID:          h.repo.ID,
		Title:           "Refactor app value",
		SpecMarkdown:    "Update src/app.go safely",
		OriginKind:      domain.IntentOriginWebUI,
		CreatedByUserID: h.alice.ID,
		AssignedAgentID: &h.codeAgent.ID,
	})
	if err != nil {
		t.Fatalf("CreateIntent clean: %v", err)
	}
	if cleanIntent.IsTainted {
		t.Fatalf("expected clean intent IsTainted=false")
	}

	_, agentClaims := h.mintAgentToken(
		h.alice,
		h.codeAgent,
		&cleanIntent.ID,
		[]domain.Scope{domain.ScopeReadRepo, domain.ScopeWriteIntentPlan},
		nil,
	)

	// 2. ProposePlan transitions draft -> plan_pending (version 1) and handles revision (version 2).
	p1, err := h.hitlSvc.ProposePlan(h.ctx, hitl.ProposePlanRequest{
		IntentID:           cleanIntent.ID,
		PlanMarkdown:       "Step 1: edit src/app.go",
		PlanStructuredJSON: `{"files":["src/app.go"]}`,
		ActorClaims:        agentClaims,
	})
	if err != nil {
		t.Fatalf("ProposePlan v1: %v", err)
	}
	if p1.Status != domain.IntentPlanPending || p1.PlanVersion != 1 || p1.PlanDigestSHA256 == nil {
		t.Fatalf("unexpected v1 plan state: status=%s ver=%d digest=%v", p1.Status, p1.PlanVersion, p1.PlanDigestSHA256)
	}

	p2, err := h.hitlSvc.ProposePlan(h.ctx, hitl.ProposePlanRequest{
		IntentID:           cleanIntent.ID,
		PlanMarkdown:       "Step 1: edit src/app.go\nStep 2: add tests",
		PlanStructuredJSON: `{"files":["src/app.go"]}`,
		ActorClaims:        agentClaims,
	})
	if err != nil {
		t.Fatalf("ProposePlan v2: %v", err)
	}
	if p2.PlanVersion != 2 || *p2.PlanDigestSHA256 == *p1.PlanDigestSHA256 {
		t.Fatalf("expected version=2 and new digest, got ver=%d", p2.PlanVersion)
	}

	// 3. Agent capability token MUST be rejected on DecidePlan.
	_, err = h.hitlSvc.DecidePlan(h.ctx, hitl.PlanDecisionRequest{
		RepoID:      h.repo.ID,
		IntentID:    cleanIntent.ID,
		ActorUserID: h.alice.ID,
		ActorClaims: agentClaims,
		Decision:    domain.PlanDecisionApprove,
		PlanVersion: 2,
	})
	if !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for agent DecidePlan, got %v", err)
	}
	if !h.hasAuditEvent("hitl.plan_decision_denied", cleanIntent.ID) {
		t.Fatalf("expected hitl.plan_decision_denied audit event")
	}

	// 4. Stale PlanVersion triggers optimistic lock conflict (ErrConflict).
	_, err = h.hitlSvc.DecidePlan(h.ctx, hitl.PlanDecisionRequest{
		RepoID:      h.repo.ID,
		IntentID:    cleanIntent.ID,
		ActorUserID: h.alice.ID,
		Decision:    domain.PlanDecisionApprove,
		PlanVersion: 1, // stale!
	})
	if !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict on stale plan_version, got %v", err)
	}

	// 5. request_revision transitions plan_pending -> draft; next ProposePlan bumps version to 3.
	revRes, err := h.hitlSvc.DecidePlan(h.ctx, hitl.PlanDecisionRequest{
		RepoID:      h.repo.ID,
		IntentID:    cleanIntent.ID,
		ActorUserID: h.alice.ID,
		Decision:    domain.PlanDecisionRequestRevision,
		PlanVersion: 2,
		Comment:     "Clarify edge case",
	})
	if err != nil {
		t.Fatalf("DecidePlan request_revision: %v", err)
	}
	if revRes.Intent.Status != domain.IntentDraft {
		t.Fatalf("expected draft after request_revision, got %s", revRes.Intent.Status)
	}

	p3, err := h.hitlSvc.ProposePlan(h.ctx, hitl.ProposePlanRequest{
		IntentID:     cleanIntent.ID,
		PlanMarkdown: "Step 1: edit src/app.go safely with edge case guard",
		ActorClaims:  agentClaims,
	})
	if err != nil {
		t.Fatalf("ProposePlan v3: %v", err)
	}
	if p3.PlanVersion != 3 || p3.Status != domain.IntentPlanPending {
		t.Fatalf("expected plan_pending v3, got status=%s ver=%d", p3.Status, p3.PlanVersion)
	}

	// 6. approve with GrantTokenUnlock unlocks ScopeWriteChanges and approved_path_globs=["src/**"].
	patClaims := h.mintHumanPAT(h.alice)
	appRes, err := h.hitlSvc.DecidePlan(h.ctx, hitl.PlanDecisionRequest{
		RepoID:            h.repo.ID,
		IntentID:          cleanIntent.ID,
		ActorUserID:       h.alice.ID,
		ActorClaims:       patClaims,
		Decision:          domain.PlanDecisionApprove,
		PlanVersion:       3,
		Comment:           "Approved via CLI PAT",
		GrantTokenUnlock:  true,
		TokenIDToUnlock:   &agentClaims.TokenID,
		ApprovedPathGlobs: []string{"src/**"},
	})
	if err != nil {
		t.Fatalf("DecidePlan approve: %v", err)
	}
	if appRes.Intent.Status != domain.IntentPlanApproved || appRes.UnlockedToken == nil {
		t.Fatalf("expected plan_approved with unlocked token, got %+v", appRes)
	}
	if !appRes.UnlockedToken.HasScope(domain.ScopeWriteChanges) {
		t.Fatalf("expected ScopeWriteChanges unlocked on token")
	}

	unlockedClaims := appRes.UnlockedToken.ToClaims(h.repo.Slug())
	// Authorized write under src/** must succeed via jjengine.ApplyPatch.
	if _, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:          h.repo.ID,
		IntentID:        &cleanIntent.ID,
		Title:           "Update app.go",
		PatchMode:       "file_ops",
		FileOps:         []jjengine.FileOp{{Op: "upsert", Path: "src/app.go", Content: "package src\n\nfunc Value() int { return 2 }\n"}},
		Claims:          &unlockedClaims,
		OperatorID:      h.alice.ID,
		AgentIdentityID: &h.codeAgent.ID,
	}); err != nil {
		t.Fatalf("ApplyPatch with unlocked globs failed: %v", err)
	}

	// Write outside approved_path_globs MUST still fail path guard.
	if _, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:          h.repo.ID,
		IntentID:        &cleanIntent.ID,
		Title:           "Unauthorized path",
		PatchMode:       "file_ops",
		FileOps:         []jjengine.FileOp{{Op: "upsert", Path: "README.md", Content: "hacked\n"}},
		Claims:          &unlockedClaims,
		OperatorID:      h.alice.ID,
		AgentIdentityID: &h.codeAgent.ID,
	}); !errors.Is(err, domain.ErrPathDenied) {
		t.Fatalf("expected ErrPathDenied outside approved globs, got %v", err)
	}

	// 7. abandon on extIntent transitions to abandoned and revokes bound tokens.
	extPending, err := h.hitlSvc.ProposePlan(h.ctx, hitl.ProposePlanRequest{
		IntentID:     extIntent.ID,
		PlanMarkdown: "Tainted plan",
		ActorClaims:  planOnlyClaims,
	})
	if err != nil {
		t.Fatalf("ProposePlan extIntent: %v", err)
	}
	abRes, err := h.hitlSvc.DecidePlan(h.ctx, hitl.PlanDecisionRequest{
		RepoID:      h.repo.ID,
		IntentID:    extIntent.ID,
		ActorUserID: h.alice.ID,
		Decision:    domain.PlanDecisionAbandon,
		PlanVersion: extPending.PlanVersion,
		Comment:     "Reject untrusted external issue",
	})
	if err != nil {
		t.Fatalf("DecidePlan abandon: %v", err)
	}
	if abRes.Intent.Status != domain.IntentAbandoned || !abRes.RevokedTokens {
		t.Fatalf("expected abandoned + RevokedTokens=true, got %+v", abRes)
	}
	revokedTok, err := h.store.GetTokenByID(h.ctx, planOnlyClaims.TokenID)
	if err != nil || revokedTok.RevokedAt == nil {
		t.Fatalf("expected intent-bound token revoked on abandon, got %+v err=%v", revokedTok, err)
	}
}

func TestReviewDecisionTree7BranchesAndAnchors(t *testing.T) {
	h := newHITLHarness(t, nil)

	// Prepare approved intent & coding agent token.
	intent, err := h.hitlSvc.CreateIntent(h.ctx, hitl.CreateIntentRequest{
		RepoID:          h.repo.ID,
		Title:           "Implement feature",
		OriginKind:      domain.IntentOriginWebUI,
		CreatedByUserID: h.alice.ID,
		AssignedAgentID: &h.codeAgent.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, codeClaims := h.mintAgentToken(
		h.alice,
		h.codeAgent,
		&intent.ID,
		[]domain.Scope{
			domain.ScopeReadRepo,
			domain.ScopeWriteIntentPlan,
			domain.ScopeWriteChanges,
			domain.ScopeWriteReviewFeedback,
		},
		[]string{"src/**", "internal/auth/**"},
	)
	_, botClaims := h.mintAgentToken(
		h.bob,
		h.reviewBot,
		nil, // repo-wide review bot
		[]domain.Scope{domain.ScopeReadRepo, domain.ScopeWriteReviewFeedback},
		nil,
	)

	proposed, err := h.hitlSvc.ProposePlan(h.ctx, hitl.ProposePlanRequest{
		IntentID:     intent.ID,
		PlanMarkdown: "Update src/app.go",
		ActorClaims:  codeClaims,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.hitlSvc.DecidePlan(h.ctx, hitl.PlanDecisionRequest{
		RepoID:      h.repo.ID,
		IntentID:    intent.ID,
		ActorUserID: h.alice.ID,
		Decision:    domain.PlanDecisionApprove,
		PlanVersion: proposed.PlanVersion,
	}); err != nil {
		t.Fatal(err)
	}

	// Coding agent writes rev1 on src/app.go.
	rev1Patch, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:          h.repo.ID,
		IntentID:        &intent.ID,
		Title:           "feat: app v2",
		PatchMode:       "file_ops",
		FileOps:         []jjengine.FileOp{{Op: "upsert", Path: "src/app.go", Content: "package src\n\nfunc Value() int { return 2 }\n"}},
		Claims:          codeClaims,
		OperatorID:      h.alice.ID,
		AgentIdentityID: &h.codeAgent.ID,
	})
	if err != nil {
		t.Fatalf("ApplyPatch rev1: %v", err)
	}

	// Branch 1: Agent capability token CANNOT approve (even independent review_bot).
	for _, tc := range []struct {
		name   string
		claims *domain.TokenClaims
	}{
		{"coding_agent", codeClaims},
		{"review_bot", botClaims},
	} {
		_, err := h.hitlSvc.SubmitReview(h.ctx, hitl.ReviewSubmissionRequest{
			RepoID:              h.repo.ID,
			JJChangeID:          rev1Patch.JJChangeID,
			ChangeRevisionID:    rev1Patch.RevisionID,
			ReviewerAgentClaims: tc.claims,
			Decision:            domain.ReviewDecisionApproved,
			Body:                "Auto approve attempt",
		})
		if !errors.Is(err, domain.ErrSelfApprovalForbidden) {
			t.Fatalf("%s approve: expected ErrSelfApprovalForbidden, got %v", tc.name, err)
		}
	}

	// Branch 2: Same agent cannot self-review its own Change (even changes_requested/commented).
	_, err = h.hitlSvc.SubmitReview(h.ctx, hitl.ReviewSubmissionRequest{
		RepoID:              h.repo.ID,
		JJChangeID:          rev1Patch.JJChangeID,
		ChangeRevisionID:    rev1Patch.RevisionID,
		ReviewerAgentClaims: codeClaims,
		Decision:            domain.ReviewDecisionChangesRequested,
		Body:                "Self review",
	})
	if !errors.Is(err, domain.ErrSelfApprovalForbidden) {
		t.Fatalf("same-agent self review: expected ErrSelfApprovalForbidden, got %v", err)
	}

	// Branch 3: Independent review_bot CAN post changes_requested and anchored blocking comments.
	botReview, err := h.hitlSvc.SubmitReview(h.ctx, hitl.ReviewSubmissionRequest{
		RepoID:              h.repo.ID,
		JJChangeID:          rev1Patch.JJChangeID,
		ChangeRevisionID:    rev1Patch.RevisionID,
		ReviewerAgentClaims: botClaims,
		Decision:            domain.ReviewDecisionChangesRequested,
		Body:                "Return 3 instead of 2",
	})
	if err != nil {
		t.Fatalf("review_bot changes_requested failed: %v", err)
	}
	if botReview.ReviewState != domain.ReviewChangesRequested {
		t.Fatalf("expected changes_requested, got %s", botReview.ReviewState)
	}

	fp := "src/app.go"
	ls, le := 3, 3
	side := domain.CommentSideHead
	hunk := "hunk-sha-v1"
	comment, err := h.hitlSvc.CreateComment(h.ctx, hitl.CreateCommentRequest{
		RepoID:            h.repo.ID,
		JJChangeID:        rev1Patch.JJChangeID,
		ChangeRevisionID:  rev1Patch.RevisionID,
		AuthorAgentClaims: botClaims,
		FilePath:          &fp,
		LineStart:         &ls,
		LineEnd:           &le,
		Side:              &side,
		AnchorHunkHash:    &hunk,
		BodyMarkdown:      "Use 3 here",
		Severity:          domain.CommentSeverityBlocking,
	})
	if err != nil {
		t.Fatalf("CreateComment: %v", err)
	}

	// Agent cannot resolve human/blocking comments.
	if _, err := h.hitlSvc.ResolveComment(h.ctx, hitl.ResolveCommentRequest{
		RepoID:           h.repo.ID,
		JJChangeID:       rev1Patch.JJChangeID,
		CommentID:        comment.ID,
		ResolvedByUserID: h.bob.ID,
		ActorClaims:      botClaims,
	}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden when agent calls ResolveComment, got %v", err)
	}

	// Coding agent pushes rev2 fixing the change; old anchored comments stay queryable.
	rev2Patch, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:           h.repo.ID,
		IntentID:         &intent.ID,
		StackID:          &rev1Patch.StackID,
		TargetJJChangeID: &rev1Patch.JJChangeID,
		Title:            "feat: app v3",
		PatchMode:        "file_ops",
		FileOps:          []jjengine.FileOp{{Op: "upsert", Path: "src/app.go", Content: "package src\n\nfunc Value() int { return 3 }\n"}},
		Claims:           codeClaims,
		OperatorID:       h.alice.ID,
		AgentIdentityID:  &h.codeAgent.ID,
	})
	if err != nil {
		t.Fatalf("ApplyPatch rev2: %v", err)
	}

	// Before verification passes, operator approving own agent's change MUST fail.
	if _, err := h.hitlSvc.SubmitReview(h.ctx, hitl.ReviewSubmissionRequest{
		RepoID:           h.repo.ID,
		JJChangeID:       rev2Patch.JJChangeID,
		ChangeRevisionID: rev2Patch.RevisionID,
		ReviewerUserID:   h.alice.ID,
		Decision:         domain.ReviewDecisionApproved,
		Body:             "Unverified approve attempt",
	}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden before verification passes, got %v", err)
	}

	// Record passing verification for rev2.
	h.recordPassedVerification(rev2Patch, &intent.ID)

	// Stale revision approval (approving rev1 when current is rev2) MUST fail with ErrConflict.
	if _, err := h.hitlSvc.SubmitReview(h.ctx, hitl.ReviewSubmissionRequest{
		RepoID:           h.repo.ID,
		JJChangeID:       rev2Patch.JJChangeID,
		ChangeRevisionID: rev1Patch.RevisionID,
		ReviewerUserID:   h.bob.ID,
		Decision:         domain.ReviewDecisionApproved,
		Body:             "Stale rev1 approve",
	}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict approving stale revision rev1, got %v", err)
	}

	// Human resolves comment and Alice (operator) approves rev2 (Branch 6: Operator approves own agent's verified Change).
	resComment, err := h.hitlSvc.ResolveComment(h.ctx, hitl.ResolveCommentRequest{
		RepoID:           h.repo.ID,
		JJChangeID:       rev2Patch.JJChangeID,
		CommentID:        comment.ID,
		ResolvedByUserID: h.alice.ID,
	})
	if err != nil || resComment.ResolvedByUserID != h.alice.ID {
		t.Fatalf("ResolveComment failed: %v", err)
	}
	resolvedStatus := domain.CommentStatusResolved
	resolvedComments, err := h.hitlSvc.ListComments(h.ctx, hitl.ListCommentsRequest{
		RepoID:     h.repo.ID,
		JJChangeID: rev2Patch.JJChangeID,
		Status:     &resolvedStatus,
	})
	if err != nil || len(resolvedComments) != 1 || resolvedComments[0].ID != comment.ID {
		t.Fatalf("expected 1 resolved comment anchored to change, got %+v err=%v", resolvedComments, err)
	}

	opApprove, err := h.hitlSvc.SubmitReview(h.ctx, hitl.ReviewSubmissionRequest{
		RepoID:           h.repo.ID,
		JJChangeID:       rev2Patch.JJChangeID,
		ChangeRevisionID: rev2Patch.RevisionID,
		ReviewerUserID:   h.alice.ID,
		Decision:         domain.ReviewDecisionApproved,
		Body:             "Operator verified & approved rev2",
	})
	if err != nil {
		t.Fatalf("operator approve own agent rev2 failed: %v", err)
	}
	if opApprove.ReviewState != domain.ReviewApproved || opApprove.Decision.ApprovedTreeSHA != rev2Patch.TreeSHA {
		t.Fatalf("unexpected approval result: %+v", opApprove)
	}

	// Branch 4 & 5: Human-authored Change cannot be self-approved by Alice, MUST be approved by Bob.
	alicePAT := h.mintHumanPAT(h.alice)
	humanPatch, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:     h.repo.ID,
		IntentID:   &intent.ID,
		Title:      "Human direct edit",
		PatchMode:  "file_ops",
		FileOps:    []jjengine.FileOp{{Op: "upsert", Path: "src/human.go", Content: "package src\n"}},
		OperatorID: h.alice.ID,
	})
	if err != nil {
		t.Fatalf("ApplyPatch human: %v", err)
	}
	h.recordPassedVerification(humanPatch, &intent.ID)

	if _, err := h.hitlSvc.SubmitReview(h.ctx, hitl.ReviewSubmissionRequest{
		RepoID:              h.repo.ID,
		JJChangeID:          humanPatch.JJChangeID,
		ChangeRevisionID:    humanPatch.RevisionID,
		ReviewerUserID:      h.alice.ID,
		ReviewerAgentClaims: alicePAT,
		Decision:            domain.ReviewDecisionApproved,
		Body:                "Human self-approval attempt",
	}); !errors.Is(err, domain.ErrSelfApprovalForbidden) {
		t.Fatalf("human self-approve: expected ErrSelfApprovalForbidden, got %v", err)
	}

	bobApprove, err := h.hitlSvc.SubmitReview(h.ctx, hitl.ReviewSubmissionRequest{
		RepoID:           h.repo.ID,
		JJChangeID:       humanPatch.JJChangeID,
		ChangeRevisionID: humanPatch.RevisionID,
		ReviewerUserID:   h.bob.ID,
		Decision:         domain.ReviewDecisionApproved,
		Body:             "Bob independent human LGTM",
	})
	if err != nil || bobApprove.ReviewState != domain.ReviewApproved {
		t.Fatalf("Bob approve human change failed: %+v err=%v", bobApprove, err)
	}

	// Branch 6b & 6c: Tainted origin requires ack AND sensitive path requires independent human!
	// Simulate an imported/applied sensitive-path change attributed to Alice's agent.
	taintedPatch, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:          h.repo.ID,
		IntentID:        &intent.ID,
		Title:           "Sensitive auth change",
		PatchMode:       "file_ops",
		FileOps:         []jjengine.FileOp{{Op: "upsert", Path: "internal/auth/guard.go", Content: "package auth\n\nfunc Guard() bool { return false }\n"}},
		OperatorID:      h.alice.ID,
		AgentIdentityID: &h.codeAgent.ID,
	})
	if err != nil {
		t.Fatalf("ApplyPatch sensitive: %v", err)
	}
	h.recordPassedVerification(taintedPatch, &intent.ID)

	// Mark the change tainted to test taint ack check too.
	chSens, err := h.store.GetChangeByID(h.ctx, taintedPatch.ChangeID)
	if err != nil {
		t.Fatal(err)
	}
	chSens.TaintedOrigin = true
	if err := h.store.UpdateChange(h.ctx, chSens); err != nil {
		t.Fatal(err)
	}

	// Without taint ack -> ErrTaintedForbidden.
	if _, err := h.hitlSvc.SubmitReview(h.ctx, hitl.ReviewSubmissionRequest{
		RepoID:                   h.repo.ID,
		JJChangeID:               taintedPatch.JJChangeID,
		ChangeRevisionID:         taintedPatch.RevisionID,
		ReviewerUserID:           h.bob.ID,
		Decision:                 domain.ReviewDecisionApproved,
		AcknowledgeTaintedOrigin: false,
	}); !errors.Is(err, domain.ErrTaintedForbidden) {
		t.Fatalf("expected ErrTaintedForbidden without taint ack, got %v", err)
	}

	// Even with taint ack, Alice (operator of agent) CANNOT approve sensitive path change.
	if _, err := h.hitlSvc.SubmitReview(h.ctx, hitl.ReviewSubmissionRequest{
		RepoID:                   h.repo.ID,
		JJChangeID:               taintedPatch.JJChangeID,
		ChangeRevisionID:         taintedPatch.RevisionID,
		ReviewerUserID:           h.alice.ID,
		Decision:                 domain.ReviewDecisionApproved,
		AcknowledgeTaintedOrigin: true,
	}); !errors.Is(err, domain.ErrSelfApprovalForbidden) {
		t.Fatalf("expected ErrSelfApprovalForbidden for operator approving sensitive path, got %v", err)
	}

	// Independent human Bob with taint ack CAN approve sensitive path change.
	sensApprove, err := h.hitlSvc.SubmitReview(h.ctx, hitl.ReviewSubmissionRequest{
		RepoID:                   h.repo.ID,
		JJChangeID:               taintedPatch.JJChangeID,
		ChangeRevisionID:         taintedPatch.RevisionID,
		ReviewerUserID:           h.bob.ID,
		Decision:                 domain.ReviewDecisionApproved,
		AcknowledgeTaintedOrigin: true,
		Body:                     "Reviewed tainted sensitive auth change",
	})
	if err != nil || sensApprove.ReviewState != domain.ReviewApproved {
		t.Fatalf("Bob approve sensitive tainted change failed: %+v err=%v", sensApprove, err)
	}
}

func TestMergeStackSafetyAndOptimisticConcurrency(t *testing.T) {
	h := newHITLHarness(t, nil)

	intent, err := h.hitlSvc.CreateIntent(h.ctx, hitl.CreateIntentRequest{
		RepoID:          h.repo.ID,
		Title:           "Merge ready stack",
		OriginKind:      domain.IntentOriginWebUI,
		CreatedByUserID: h.alice.ID,
		AssignedAgentID: &h.codeAgent.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, codeClaims := h.mintAgentToken(
		h.alice,
		h.codeAgent,
		&intent.ID,
		[]domain.Scope{
			domain.ScopeReadRepo,
			domain.ScopeWriteIntentPlan,
			domain.ScopeWriteChanges,
		},
		[]string{"src/**"},
	)

	proposed, err := h.hitlSvc.ProposePlan(h.ctx, hitl.ProposePlanRequest{
		IntentID:     intent.ID,
		PlanMarkdown: "Update src/app.go",
		ActorClaims:  codeClaims,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.hitlSvc.DecidePlan(h.ctx, hitl.PlanDecisionRequest{
		RepoID:      h.repo.ID,
		IntentID:    intent.ID,
		ActorUserID: h.alice.ID,
		Decision:    domain.PlanDecisionApprove,
		PlanVersion: proposed.PlanVersion,
	}); err != nil {
		t.Fatal(err)
	}

	patchRes, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:          h.repo.ID,
		IntentID:        &intent.ID,
		Title:           "feat: set Value=42",
		PatchMode:       "file_ops",
		FileOps:         []jjengine.FileOp{{Op: "upsert", Path: "src/app.go", Content: "package src\n\nfunc Value() int { return 42 }\n"}},
		Claims:          codeClaims,
		OperatorID:      h.alice.ID,
		AgentIdentityID: &h.codeAgent.ID,
	})
	if err != nil {
		t.Fatalf("ApplyPatch: %v", err)
	}

	// 1. Agent capability token MUST NOT be permitted to call MergeStack.
	_, err = h.hitlSvc.MergeStack(h.ctx, hitl.MergeStackRequest{
		RepoID:         h.repo.ID,
		StackID:        patchRes.StackID,
		MergedByUserID: h.alice.ID,
		ActorClaims:    codeClaims,
	})
	if !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for agent MergeStack, got %v", err)
	}
	if !h.hasAuditEvent("hitl.merge_denied", patchRes.StackID) {
		t.Fatalf("expected hitl.merge_denied audit event")
	}

	// 2. Mismatched expected_head_revision_ids MUST fail with ErrConflict + audit event.
	_, err = h.hitlSvc.MergeStack(h.ctx, hitl.MergeStackRequest{
		RepoID:                  h.repo.ID,
		StackID:                 patchRes.StackID,
		MergedByUserID:          h.alice.ID,
		ExpectedHeadRevisionIDs: []string{domain.MustNewID()},
	})
	if !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict for mismatched head revision, got %v", err)
	}
	if !h.hasAuditEvent("hitl.merge_conflict", patchRes.StackID) {
		t.Fatalf("expected hitl.merge_conflict audit event")
	}

	// 3. Before verification and approval, MergeStack MUST fail MergeGate.
	_, err = h.hitlSvc.MergeStack(h.ctx, hitl.MergeStackRequest{
		RepoID:                  h.repo.ID,
		StackID:                 patchRes.StackID,
		MergedByUserID:          h.alice.ID,
		ExpectedHeadRevisionIDs: []string{patchRes.RevisionID},
	})
	if !errors.Is(err, jjengine.ErrMergeGateFailed) {
		t.Fatalf("expected ErrMergeGateFailed before verification/approval, got %v", err)
	}

	// 4. Verify & approve via HITL, then execute Human-Only MergeStack with optimistic revision check.
	h.recordPassedVerification(patchRes, &intent.ID)
	if _, err := h.hitlSvc.SubmitReview(h.ctx, hitl.ReviewSubmissionRequest{
		RepoID:           h.repo.ID,
		JJChangeID:       patchRes.JJChangeID,
		ChangeRevisionID: patchRes.RevisionID,
		ReviewerUserID:   h.alice.ID,
		Decision:         domain.ReviewDecisionApproved,
		Body:             "Verified & ready to merge",
	}); err != nil {
		t.Fatalf("SubmitReview: %v", err)
	}

	mergeRes, err := h.hitlSvc.MergeStack(h.ctx, hitl.MergeStackRequest{
		RepoID:                  h.repo.ID,
		StackID:                 patchRes.StackID,
		MergedByUserID:          h.alice.ID,
		Strategy:                hitl.MergeStrategyRebaseSerial,
		ExpectedHeadRevisionIDs: []string{patchRes.RevisionID},
	})
	if err != nil {
		t.Fatalf("MergeStack failed: %v", err)
	}
	if mergeRes.StackID != patchRes.StackID || mergeRes.MergeCommitSHA == "" || len(mergeRes.MergedJJChangeIDs) != 1 || mergeRes.TrunkBranch != "main" {
		t.Fatalf("unexpected MergeStackResult: %+v", mergeRes)
	}

	// 5. Verify Stack, Change, and Intent transitioned cleanly to terminal states.
	stack, err := h.store.GetStackByID(h.ctx, patchRes.StackID)
	if err != nil || stack.Status != domain.StackMerged {
		t.Fatalf("expected stack merged, got %+v err=%v", stack, err)
	}
	ch, err := h.store.GetChangeByID(h.ctx, patchRes.ChangeID)
	if err != nil || ch.ReviewState != domain.ReviewMerged {
		t.Fatalf("expected change merged, got %+v err=%v", ch, err)
	}
	doneIntent, err := h.store.GetIntentByID(h.ctx, intent.ID)
	if err != nil || doneIntent.Status != domain.IntentCompleted {
		t.Fatalf("expected intent completed after single stack merge, got %+v err=%v", doneIntent, err)
	}
	_ = fmt.Sprintf("verified commit %s", mergeRes.MergeCommitSHA)
}
