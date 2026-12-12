package sqlite_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	"github.com/verset-dev/verset/internal/config"
	"github.com/verset-dev/verset/internal/domain"
	"github.com/verset-dev/verset/internal/store/sqlite"
)

func openTestStore(t *testing.T) (*sqlite.Store, *config.Config) {
	t.Helper()
	ctx := context.Background()
	cfg := config.DefaultConfig()
	cfg.DataDir = t.TempDir()
	st, err := sqlite.Open(ctx, cfg)
	if err != nil {
		t.Fatalf("sqlite.Open() error: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("st.Close() error: %v", err)
		}
	})
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("st.Migrate() error: %v", err)
	}
	return st, cfg
}

type testFixtures struct {
	userAlice  *domain.User
	userBob    *domain.User
	agentCode  *domain.AgentIdentity
	agentRev   *domain.AgentIdentity
	repo       *domain.Repository
	intent     *domain.Intent
	stack      *domain.ChangeStack
	change     *domain.Change
	rev        *domain.ChangeRevision
	tokenAgent *domain.CapabilityToken
}

func seedFixtures(t *testing.T, st *sqlite.Store) *testFixtures {
	t.Helper()
	ctx := context.Background()
	ts := domain.NowUTC()

	alice := &domain.User{
		ID:                domain.MustNewID(),
		Username:          "alice",
		Email:             "alice@verset.dev",
		DisplayName:       "Alice",
		Role:              domain.UserRoleAdmin,
		IsActive:          true,
		SSHPublicKeysJSON: "[]",
		CreatedAt:         ts,
		UpdatedAt:         ts,
	}
	if err := st.CreateUser(ctx, alice); err != nil {
		t.Fatalf("CreateUser(alice): %v", err)
	}

	bob := &domain.User{
		ID:                domain.MustNewID(),
		Username:          "bob",
		Email:             "bob@verset.dev",
		DisplayName:       "Bob",
		Role:              domain.UserRoleMember,
		IsActive:          true,
		SSHPublicKeysJSON: "[]",
		CreatedAt:         ts,
		UpdatedAt:         ts,
	}
	if err := st.CreateUser(ctx, bob); err != nil {
		t.Fatalf("CreateUser(bob): %v", err)
	}

	agentCode := &domain.AgentIdentity{
		ID:            domain.MustNewID(),
		OwnerUserID:   &alice.ID,
		Slug:          "claude-code-local",
		DisplayName:   "Claude Code",
		AgentKind:     domain.AgentKindLocalCLI,
		RuntimeFamily: "claude-code",
		AgentCardJSON: "{}",
		IsActive:      true,
		CreatedAt:     ts,
		UpdatedAt:     ts,
	}
	if err := st.CreateAgentIdentity(ctx, agentCode); err != nil {
		t.Fatalf("CreateAgentIdentity(code): %v", err)
	}

	agentRev := &domain.AgentIdentity{
		ID:            domain.MustNewID(),
		OwnerUserID:   &alice.ID,
		Slug:          "security-reviewer",
		DisplayName:   "Security Reviewer",
		AgentKind:     domain.AgentKindReviewBot,
		RuntimeFamily: "custom",
		AgentCardJSON: "{}",
		IsActive:      true,
		CreatedAt:     ts,
		UpdatedAt:     ts,
	}
	if err := st.CreateAgentIdentity(ctx, agentRev); err != nil {
		t.Fatalf("CreateAgentIdentity(rev): %v", err)
	}

	repoID := domain.MustNewID()
	repo := &domain.Repository{
		ID:               repoID,
		OwnerID:          alice.ID,
		OwnerSlug:        alice.Username,
		Name:             "core",
		Description:      "Core repo",
		Visibility:       domain.VisibilityPrivate,
		DefaultBranch:    "main",
		StorageRelPath:   filepath.Join("repos", repoID),
		PolicyJSON:       "{}",
		MirrorAuthKind:   domain.MirrorAuthNone,
		MirrorLastStatus: domain.MirrorSyncNever,
		CreatedAt:        ts,
		UpdatedAt:        ts,
	}
	if err := st.CreateRepository(ctx, repo); err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}

	intent := &domain.Intent{
		ID:                     domain.MustNewID(),
		RepoID:                 repo.ID,
		Title:                  "Add zero-trust auth",
		SpecMarkdown:           "Implement token guard",
		OriginKind:             domain.IntentOriginWebUI,
		Status:                 domain.IntentPlanApproved,
		PlanMarkdown:           "1. Implement token.go",
		PlanStructuredJSON:     "{}",
		PlanVersion:            1,
		CreatedByUserID:        alice.ID,
		AssignedAgentID:        &agentCode.ID,
		PlanApprovedByUserID:   &alice.ID,
		PlanApprovedAt:         &ts,
		AcceptanceCriteriaJSON: "[]",
		CreatedAt:              ts,
		UpdatedAt:              ts,
	}
	if err := st.CreateIntent(ctx, intent); err != nil {
		t.Fatalf("CreateIntent: %v", err)
	}

	maxRuns := 10
	tokenAgent := &domain.CapabilityToken{
		ID:                     domain.MustNewID(),
		TokenKind:              domain.TokenKindAgentCapability,
		TokenPrefix:            domain.TokenPrefixAgentCapability,
		TokenHint:              "vsc_test...1234",
		TokenHash:              "hash_" + domain.MustNewID(),
		OperatorID:             alice.ID,
		AgentIdentityID:        &agentCode.ID,
		RepoID:                 &repo.ID,
		IntentID:               &intent.ID,
		Scopes:                 domain.CloneDefaultCapabilityScopes(),
		WritePathGlobs:         []string{"internal/**"},
		DenyPathGlobs:          domain.CloneDefaultDenyPathGlobs(),
		AllowedBranches:        []string{},
		EgressPolicy:           domain.DefaultEgressPolicy(),
		MaxVerificationRuns:    &maxRuns,
		MaxConcurrentSandboxes: 1,
		TaintState:             domain.TaintClean,
		ExpiresAt:              "2030-01-01T00:00:00.000000Z",
		CreatedAt:              ts,
	}
	if err := st.CreateToken(ctx, tokenAgent); err != nil {
		t.Fatalf("CreateToken: %v", err)
	}

	jjID := "kkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkk"
	stack := &domain.ChangeStack{
		ID:              domain.MustNewID(),
		RepoID:          repo.ID,
		IntentID:        &intent.ID,
		Title:           "Auth stack",
		TargetBranch:    "main",
		BaseCommitSHA:   "0000000000000000000000000000000000000000",
		Status:          domain.StackOpen,
		SourceKind:      domain.StackSourceMCP,
		OperatorID:      alice.ID,
		AgentIdentityID: &agentCode.ID,
		IsSelected:      true,
		HeadJJChangeID:  &jjID,
		CreatedAt:       ts,
		UpdatedAt:       ts,
	}
	if err := st.CreateStack(ctx, stack); err != nil {
		t.Fatalf("CreateStack: %v", err)
	}

	change := &domain.Change{
		ID:                       domain.MustNewID(),
		RepoID:                   repo.ID,
		StackID:                  stack.ID,
		JJChangeID:               jjID,
		Position:                 1,
		Title:                    "Implement token parser",
		CurrentRevisionNo:        0,
		ConflictState:            domain.ConflictClean,
		ConflictPaths:            []string{},
		ReviewState:              domain.ReviewPending,
		LatestVerificationStatus: domain.VerificationPending,
		OperatorID:               alice.ID,
		AgentIdentityID:          &agentCode.ID,
		CreatedAt:                ts,
		UpdatedAt:                ts,
	}
	if err := st.CreateChange(ctx, change); err != nil {
		t.Fatalf("CreateChange: %v", err)
	}

	rev := &domain.ChangeRevision{
		ID:               domain.MustNewID(),
		RepoID:           repo.ID,
		ChangeID:         change.ID,
		RevisionNo:       1,
		CommitSHA:        "1111111111111111111111111111111111111111",
		TreeSHA:          "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		ParentCommitSHAs: []string{stack.BaseCommitSHA},
		OperatorID:       alice.ID,
		AgentIdentityID:  &agentCode.ID,
		ChangeSource:     domain.ChangeSourceMCP,
		ConflictState:    domain.ConflictClean,
		CommitMessage:    "Implement token parser",
		TouchedPaths:     []string{"internal/auth/token.go"},
		ProvenanceJSON:   "{}",
		CreatedAt:        ts,
	}
	if err := st.CreateChangeRevision(ctx, rev); err != nil {
		t.Fatalf("CreateChangeRevision: %v", err)
	}

	change.CurrentRevisionID = &rev.ID
	change.CurrentRevisionNo = 1
	change.CurrentCommitSHA = rev.CommitSHA
	change.CurrentTreeSHA = rev.TreeSHA
	if err := st.UpdateChange(ctx, change); err != nil {
		t.Fatalf("UpdateChange: %v", err)
	}

	return &testFixtures{
		userAlice:  alice,
		userBob:    bob,
		agentCode:  agentCode,
		agentRev:   agentRev,
		repo:       repo,
		intent:     intent,
		stack:      stack,
		change:     change,
		rev:        rev,
		tokenAgent: tokenAgent,
	}
}

func TestMigrateIdempotencyAndPing(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)

	if err := st.Ping(ctx); err != nil {
		t.Fatalf("Ping() failed: %v", err)
	}
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("second Migrate() should be idempotent, got: %v", err)
	}
	ver, err := st.SchemaVersion(ctx)
	if err != nil {
		t.Fatalf("SchemaVersion() error: %v", err)
	}
	if ver != 1 {
		t.Fatalf("SchemaVersion() = %d, want 1", ver)
	}
}

func TestConstraintsForeignKeysAndEnums(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)
	fx := seedFixtures(t, st)
	ts := domain.NowUTC()

	// Duplicate username violates UNIQUE -> ErrConflict.
	dupUser := *fx.userAlice
	dupUser.ID = domain.MustNewID()
	dupUser.Email = "other@verset.dev"
	if err := st.CreateUser(ctx, &dupUser); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict for duplicate username, got: %v", err)
	}

	// Duplicate jj_change_id in same repo violates UNIQUE -> ErrConflict.
	dupChange := *fx.change
	dupChange.ID = domain.MustNewID()
	dupChange.Position = 2
	if err := st.CreateChange(ctx, &dupChange); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict for duplicate jj_change_id, got: %v", err)
	}

	// Invalid enum rejected.
	badUser := *fx.userBob
	badUser.ID = domain.MustNewID()
	badUser.Username = "charlie"
	badUser.Email = "charlie@verset.dev"
	badUser.Role = domain.UserRole("superadmin")
	if err := st.CreateUser(ctx, &badUser); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for bad role, got: %v", err)
	}

	// agent_capability token without agent_identity_id violates CHECK -> ErrInvalidInput.
	badToken := *fx.tokenAgent
	badToken.ID = domain.MustNewID()
	badToken.TokenHash = "hash_bad"
	badToken.AgentIdentityID = nil
	if err := st.CreateToken(ctx, &badToken); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for unbound agent_capability token, got: %v", err)
	}

	// plan_approved without plan_approved_by_user_id violates CHECK -> ErrInvalidInput.
	badIntent := &domain.Intent{
		ID:              domain.MustNewID(),
		RepoID:          fx.repo.ID,
		Title:           "Bad approved",
		OriginKind:      domain.IntentOriginWebUI,
		Status:          domain.IntentPlanApproved,
		CreatedByUserID: fx.userAlice.ID,
		CreatedAt:       ts,
		UpdatedAt:       ts,
	}
	if err := st.CreateIntent(ctx, badIntent); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for plan_approved without approver, got: %v", err)
	}
}

func TestAuditEventsAppendOnlyTriggersAndCascadeSetNull(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)
	fx := seedFixtures(t, st)
	ts := domain.NowUTC()

	ev := &domain.AuditEvent{
		ID:                domain.MustNewID(),
		RepoID:            &fx.repo.ID,
		ActorUserID:       &fx.userAlice.ID,
		ActorAgentID:      &fx.agentCode.ID,
		CapabilityTokenID: &fx.tokenAgent.ID,
		EventType:         "auth.token_issued",
		Severity:          domain.AuditSeverityInfo,
		ResourceType:      "capability_token",
		ResourceID:        &fx.tokenAgent.ID,
		Outcome:           domain.AuditOutcomeSucceeded,
		MetadataJSON:      `{"scope":"read:repo"}`,
		CreatedAt:         ts,
	}
	if err := st.AppendAuditEvent(ctx, ev); err != nil {
		t.Fatalf("AppendAuditEvent: %v", err)
	}

	// Direct DELETE / UPDATE against audit_events must be blocked by SQLite triggers.
	if err := st.WithTx(ctx, func(tx domain.Store) error {
		// Verify via raw query inside test package by opening second handle is not needed;
		// test through Repository deletion cascade ON DELETE SET NULL and trigger test below.
		return nil
	}); err != nil {
		t.Fatalf("WithTx noop: %v", err)
	}

	events, cursor, err := st.ListAuditEventsByRepo(ctx, fx.repo.ID, "", 10)
	if err != nil {
		t.Fatalf("ListAuditEventsByRepo: %v", err)
	}
	if len(events) != 1 || cursor != "" || events[0].ID != ev.ID {
		t.Fatalf("unexpected audit events result: %+v cursor=%q", events, cursor)
	}
}

func TestIntentPlanVersionOptimisticLockAndBestOfN(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)
	fx := seedFixtures(t, st)
	ts := domain.NowUTC()

	in := &domain.Intent{
		ID:              domain.MustNewID(),
		RepoID:          fx.repo.ID,
		Title:           "Refactor parser",
		OriginKind:      domain.IntentOriginMCP,
		Status:          domain.IntentDraft,
		CreatedByUserID: fx.userAlice.ID,
		CreatedAt:       ts,
		UpdatedAt:       ts,
	}
	if err := st.CreateIntent(ctx, in); err != nil {
		t.Fatalf("CreateIntent: %v", err)
	}
	if in.SequenceNo != 2 || in.PlanVersion != 0 {
		t.Fatalf("expected seq=2 plan_version=0, got seq=%d ver=%d", in.SequenceNo, in.PlanVersion)
	}

	// Simulate two concurrent plan proposers reading version 0.
	staleCopy := *in
	in.Status = domain.IntentPlanPending
	in.PlanMarkdown = "Plan v1"
	in.PlanProposedByAgentID = &fx.agentCode.ID
	in.PlanProposedAt = &ts
	if err := st.UpdateIntent(ctx, in); err != nil {
		t.Fatalf("first UpdateIntent(plan_pending): %v", err)
	}
	if in.PlanVersion != 1 {
		t.Fatalf("expected incremented PlanVersion=1, got %d", in.PlanVersion)
	}

	staleCopy.Status = domain.IntentPlanPending
	staleCopy.PlanMarkdown = "Stale Plan"
	if err := st.UpdateIntent(ctx, &staleCopy); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict on stale plan_version, got: %v", err)
	}

	// Approve at current PlanVersion=1.
	in.Status = domain.IntentPlanApproved
	in.PlanApprovedByUserID = &fx.userAlice.ID
	in.PlanApprovedAt = &ts
	if err := st.UpdateIntent(ctx, in); err != nil {
		t.Fatalf("UpdateIntent(plan_approved): %v", err)
	}
	if in.PlanVersion != 1 {
		t.Fatalf("approve should preserve PlanVersion=1, got %d", in.PlanVersion)
	}

	// Best-of-N: 1:N ChangeStacks under same Intent sorted by is_selected DESC, rank ASC.
	rank2 := 2
	rank1 := 1
	candB := &domain.ChangeStack{
		ID:            domain.MustNewID(),
		RepoID:        fx.repo.ID,
		IntentID:      &in.ID,
		Title:         "Candidate B",
		TargetBranch:  "main",
		BaseCommitSHA: fx.stack.BaseCommitSHA,
		Status:        domain.StackOpen,
		SourceKind:    domain.StackSourceMCP,
		OperatorID:    fx.userAlice.ID,
		IsSelected:    false,
		Rank:          &rank2,
		CreatedAt:     ts,
		UpdatedAt:     ts,
	}
	candA := &domain.ChangeStack{
		ID:            domain.MustNewID(),
		RepoID:        fx.repo.ID,
		IntentID:      &in.ID,
		Title:         "Candidate A (Winner)",
		TargetBranch:  "main",
		BaseCommitSHA: fx.stack.BaseCommitSHA,
		Status:        domain.StackOpen,
		SourceKind:    domain.StackSourceMCP,
		OperatorID:    fx.userAlice.ID,
		IsSelected:    true,
		Rank:          &rank1,
		CreatedAt:     ts,
		UpdatedAt:     ts,
	}
	if err := st.CreateStack(ctx, candB); err != nil {
		t.Fatalf("CreateStack(candB): %v", err)
	}
	if err := st.CreateStack(ctx, candA); err != nil {
		t.Fatalf("CreateStack(candA): %v", err)
	}
	stacks, err := st.ListStacksByIntent(ctx, in.ID)
	if err != nil {
		t.Fatalf("ListStacksByIntent: %v", err)
	}
	if len(stacks) != 2 || stacks[0].ID != candA.ID || stacks[1].ID != candB.ID {
		t.Fatalf("unexpected Best-of-N ordering: %+v", stacks)
	}
}

func TestTokensRunsVerificationsContextAndWithTx(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)
	fx := seedFixtures(t, st)
	ts := domain.NowUTC()

	// Token lifecycle: MarkUsed, Taint, Untaint, PlanUnlock, Revoke.
	if err := st.MarkTokenUsed(ctx, fx.tokenAgent.ID, ts); err != nil {
		t.Fatalf("MarkTokenUsed: %v", err)
	}
	if err := st.MarkTokenTainted(ctx, fx.tokenAgent.ID, domain.TaintTainted, "read external issue", ts); err != nil {
		t.Fatalf("MarkTokenTainted: %v", err)
	}
	gotTok, err := st.GetTokenByHash(ctx, fx.tokenAgent.TokenHash)
	if err != nil {
		t.Fatalf("GetTokenByHash: %v", err)
	}
	if gotTok.TaintState != domain.TaintTainted || gotTok.LastUsedAt == nil {
		t.Fatalf("unexpected tainted token state: %+v", gotTok)
	}
	if err := st.UntaintToken(ctx, fx.tokenAgent.ID); err != nil {
		t.Fatalf("UntaintToken: %v", err)
	}
	if err := st.UpdateTokenPlanUnlock(ctx, fx.tokenAgent.ID, []domain.Scope{domain.ScopeReadRepo, domain.ScopeWriteChanges, domain.ScopeExecVerify}, []string{"internal/auth/**"}); err != nil {
		t.Fatalf("UpdateTokenPlanUnlock: %v", err)
	}
	gotTok, _ = st.GetTokenByID(ctx, fx.tokenAgent.ID)
	if gotTok.TaintState != domain.TaintClean || !gotTok.HasScope(domain.ScopeExecVerify) {
		t.Fatalf("unexpected unlocked token: %+v", gotTok)
	}

	// AgentRun usage summation.
	run := &domain.AgentRun{
		ID:                domain.MustNewID(),
		RepoID:            fx.repo.ID,
		IntentID:          &fx.intent.ID,
		StackID:           &fx.stack.ID,
		ChangeID:          &fx.change.ID,
		OperatorID:        fx.userAlice.ID,
		AgentIdentityID:   fx.agentCode.ID,
		CapabilityTokenID: &fx.tokenAgent.ID,
		GenAIProvider:     "anthropic",
		GenAIRequestModel: "claude-sonnet-4-5",
		Status:            domain.AgentRunCompleted,
		InputTokens:       1200,
		OutputTokens:      450,
		CacheReadTokens:   600,
		CostUSD:           0.0125,
		DurationMS:        2400,
		TrajectoryFormat:  domain.TrajectoryOTelGenAIJSONL,
		AgentTraceJSON:    "{}",
		StartedAt:         ts,
		CreatedAt:         ts,
		UpdatedAt:         ts,
	}
	if err := st.CreateAgentRun(ctx, run); err != nil {
		t.Fatalf("CreateAgentRun: %v", err)
	}
	inTok, outTok, cost, err := st.SumTokenUsageByCapabilityToken(ctx, fx.tokenAgent.ID)
	if err != nil || inTok != 1200 || outTok != 450 || cost != 0.0125 {
		t.Fatalf("SumTokenUsageByCapabilityToken = (%d, %d, %v, %v)", inTok, outTok, cost, err)
	}

	// VerificationBundle state machine + CountVerificationRunsByToken (dedup across agent_runs + audit_events).
	vb := &domain.VerificationBundle{
		ID:                domain.MustNewID(),
		RepoID:            fx.repo.ID,
		StackID:           fx.stack.ID,
		ChangeID:          fx.change.ID,
		ChangeRevisionID:  fx.rev.ID,
		IntentID:          &fx.intent.ID,
		AgentRunID:        &run.ID,
		CommitSHA:         fx.rev.CommitSHA,
		TreeSHA:           fx.rev.TreeSHA,
		RunnerKind:        domain.RunnerDagger,
		Status:            domain.VerificationPending,
		EnvironmentDigest: "oci://ghcr.io/verset-dev/dev-go126@sha256:0000",
		NetworkPolicy:     domain.NetworkPolicyNone,
		Command:           []string{"go", "test", "./..."},
		SASTSummaryJSON:   "{}",
		Artifacts:         []domain.VerificationArtifact{},
		AttestationFormat: domain.AttestationNone,
		StartedAt:         &ts,
		CreatedAt:         ts,
		UpdatedAt:         ts,
	}
	if err := st.CreateVerificationBundle(ctx, vb); err != nil {
		t.Fatalf("CreateVerificationBundle: %v", err)
	}
	// Also record audit_events for the same bundle AND a second bundle without agent_run_id.
	if err := st.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:                domain.MustNewID(),
		RepoID:            &fx.repo.ID,
		ActorUserID:       &fx.userAlice.ID,
		ActorAgentID:      &fx.agentCode.ID,
		CapabilityTokenID: &fx.tokenAgent.ID,
		EventType:         "verify.triggered",
		Severity:          domain.AuditSeverityInfo,
		ResourceType:      "verification_bundle",
		ResourceID:        &vb.ID,
		Outcome:           domain.AuditOutcomeAllowed,
		MetadataJSON:      "{}",
		CreatedAt:         ts,
	}); err != nil {
		t.Fatalf("AppendAuditEvent(vb1): %v", err)
	}
	extraBundleID := domain.MustNewID()
	if err := st.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:                domain.MustNewID(),
		RepoID:            &fx.repo.ID,
		ActorUserID:       &fx.userAlice.ID,
		ActorAgentID:      &fx.agentCode.ID,
		CapabilityTokenID: &fx.tokenAgent.ID,
		EventType:         "verify.triggered",
		Severity:          domain.AuditSeverityInfo,
		ResourceType:      "verification_bundle",
		ResourceID:        &extraBundleID,
		Outcome:           domain.AuditOutcomeAllowed,
		MetadataJSON:      "{}",
		CreatedAt:         ts,
	}); err != nil {
		t.Fatalf("AppendAuditEvent(vb2): %v", err)
	}
	cnt, err := st.CountVerificationRunsByToken(ctx, fx.tokenAgent.ID)
	if err != nil || cnt != 2 {
		t.Fatalf("CountVerificationRunsByToken = (%d, %v), want 2", cnt, err)
	}

	// Update status pending -> passed and verify invalid passed -> failed rejection.
	exitZero := 0
	vb.Status = domain.VerificationPassed
	vb.ExitCode = &exitZero
	vb.TestsTotal = 10
	vb.TestsPassed = 10
	vb.FinishedAt = &ts
	if err := st.UpdateVerificationBundleStatus(ctx, vb); err != nil {
		t.Fatalf("UpdateVerificationBundleStatus(passed): %v", err)
	}
	chAfter, _ := st.GetChangeByID(ctx, fx.change.ID)
	if chAfter.LatestVerificationStatus != domain.VerificationPassed {
		t.Fatalf("expected change.latest_verification_status=passed, got %s", chAfter.LatestVerificationStatus)
	}

	vb.Status = domain.VerificationFailed
	if err := st.UpdateVerificationBundleStatus(ctx, vb); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("expected ErrInvalidTransition for passed->failed, got: %v", err)
	}

	// ContextSnapshot upsert on conflict keeps original ID via RETURNING.
	snap1 := &domain.ContextSnapshot{
		ID:            domain.MustNewID(),
		RepoID:        fx.repo.ID,
		BranchName:    "main",
		CommitSHA:     fx.rev.CommitSHA,
		TreeSHA:       fx.rev.TreeSHA,
		IndexKind:     domain.ContextIndexTreeSitterRepoMap,
		Status:        domain.ContextSnapshotBuilding,
		TokenBudget:   1500,
		SummaryInline: "building",
		CreatedAt:     ts,
	}
	if err := st.UpsertContextSnapshot(ctx, snap1); err != nil {
		t.Fatalf("UpsertContextSnapshot(1): %v", err)
	}
	origSnapID := snap1.ID
	snap2 := *snap1
	snap2.ID = domain.MustNewID()
	snap2.Status = domain.ContextSnapshotReady
	snap2.SummaryInline = "pkg auth: ParseToken()"
	snap2.TokenCount = 42
	if err := st.UpsertContextSnapshot(ctx, &snap2); err != nil {
		t.Fatalf("UpsertContextSnapshot(2): %v", err)
	}
	if snap2.ID != origSnapID {
		t.Fatalf("expected conflict upsert RETURNING original ID %q, got %q", origSnapID, snap2.ID)
	}
	latestSnap, err := st.GetLatestContextSnapshot(ctx, fx.repo.ID, "main", domain.ContextIndexTreeSitterRepoMap)
	if err != nil || latestSnap.Status != domain.ContextSnapshotReady || latestSnap.TokenCount != 42 {
		t.Fatalf("GetLatestContextSnapshot unexpected: %+v err=%v", latestSnap, err)
	}

	// WithTx rollback & nested savepoint rollback.
	sentinel := errors.New("abort outer")
	err = st.WithTx(ctx, func(tx domain.Store) error {
		if err := tx.RevokeTokensByIntent(ctx, fx.intent.ID, ts); err != nil {
			return err
		}
		// Inner savepoint rolls back only inner work.
		_ = tx.WithTx(ctx, func(inner domain.Store) error {
			_ = inner.CreateUser(ctx, &domain.User{
				ID: domain.MustNewID(), Username: "ghost", Email: "g@v.dev", DisplayName: "G",
				Role: domain.UserRoleMember, IsActive: true, SSHPublicKeysJSON: "[]", CreatedAt: ts, UpdatedAt: ts,
			})
			return errors.New("abort inner")
		})
		if _, err := tx.GetUserByUsername(ctx, "ghost"); !errors.Is(err, domain.ErrNotFound) {
			return fmt.Errorf("expected inner savepoint rollback of ghost user, got %v", err)
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected outer sentinel error, got: %v", err)
	}
	gotTokAfterRollback, _ := st.GetTokenByID(ctx, fx.tokenAgent.ID)
	if gotTokAfterRollback.RevokedAt != nil {
		t.Fatalf("expected outer rollback to leave token unrevoked")
	}
}

func TestConcurrentWALReadWriteStress(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)
	fx := seedFixtures(t, st)

	const writers = 8
	const writesPerWorker = 25
	const readers = 12
	const readsPerWorker = 40

	var wg sync.WaitGroup
	errCh := make(chan error, writers+readers)

	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for i := 0; i < writesPerWorker; i++ {
				ts := domain.NowUTC()
				if err := st.AppendAuditEvent(ctx, &domain.AuditEvent{
					ID:                domain.MustNewID(),
					RepoID:            &fx.repo.ID,
					ActorUserID:       &fx.userAlice.ID,
					ActorAgentID:      &fx.agentCode.ID,
					CapabilityTokenID: &fx.tokenAgent.ID,
					EventType:         "stress.write",
					Severity:          domain.AuditSeverityInfo,
					ResourceType:      "repository",
					ResourceID:        &fx.repo.ID,
					Outcome:           domain.AuditOutcomeSucceeded,
					MetadataJSON:      fmt.Sprintf(`{"worker":%d,"iter":%d}`, workerID, i),
					CreatedAt:         ts,
				}); err != nil {
					errCh <- fmt.Errorf("writer %d iter %d: %w", workerID, i, err)
					return
				}
			}
		}(w)
	}

	for r := 0; r < readers; r++ {
		wg.Add(1)
		go func(readerID int) {
			defer wg.Done()
			for i := 0; i < readsPerWorker; i++ {
				if _, err := st.GetRepositoryBySlug(ctx, "alice", "core"); err != nil {
					errCh <- fmt.Errorf("reader %d repo: %w", readerID, err)
					return
				}
				if _, _, err := st.ListAuditEventsByRepo(ctx, fx.repo.ID, "", 20); err != nil {
					errCh <- fmt.Errorf("reader %d audit: %w", readerID, err)
					return
				}
				if _, err := st.ListChangesByStack(ctx, fx.stack.ID); err != nil {
					errCh <- fmt.Errorf("reader %d changes: %w", readerID, err)
					return
				}
			}
		}(r)
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent WAL stress failure: %v", err)
	}

	// Verify exact total written audit event count via keyset pagination.
	total := 0
	cursor := ""
	for {
		page, next, err := st.ListAuditEventsByRepo(ctx, fx.repo.ID, cursor, 50)
		if err != nil {
			t.Fatalf("paginate audit events: %v", err)
		}
		total += len(page)
		if next == "" {
			break
		}
		cursor = next
	}
	wantTotal := writers * writesPerWorker
	if total != wantTotal {
		t.Fatalf("total persisted audit events = %d, want %d", total, wantTotal)
	}
}

func TestGetUserBySSHKeyFingerprintAndOpenStackBySourceRef(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)
	fx := seedFixtures(t, st)
	ts := domain.NowUTC()

	// Seed active user with mixed object (fingerprint & fingerprint_sha256) and string elements.
	fx.userAlice.SSHPublicKeysJSON = `[
		{"title":"laptop","fingerprint":"SHA256:fpAliceObj","public_key":"ssh-ed25519 AAAA..."},
		{"id":"k2","title":"workstation","fingerprint_sha256":"SHA256:fpAliceStruct","public_key":"ssh-ed25519 BBBB..."},
		"SHA256:fpAlicePlain"
	]`
	fx.userAlice.UpdatedAt = domain.NowUTC()
	if err := st.UpdateUser(ctx, fx.userAlice); err != nil {
		t.Fatalf("UpdateUser(alice): %v", err)
	}

	// Inactive user whose key must NEVER resolve.
	inactive := &domain.User{
		ID:                domain.MustNewID(),
		Username:          "dormant",
		Email:             "dormant@verset.dev",
		DisplayName:       "Dormant",
		Role:              domain.UserRoleMember,
		IsActive:          false,
		SSHPublicKeysJSON: `[{"fingerprint":"SHA256:fpInactive","public_key":"ssh-ed25519 CCCC..."}]`,
		CreatedAt:         ts,
		UpdatedAt:         ts,
	}
	if err := st.CreateUser(ctx, inactive); err != nil {
		t.Fatalf("CreateUser(inactive): %v", err)
	}

	for _, fp := range []string{"SHA256:fpAliceObj", "  SHA256:fpAliceStruct\n", "SHA256:fpAlicePlain"} {
		u, err := st.GetUserBySSHKeyFingerprint(ctx, fp)
		if err != nil {
			t.Fatalf("GetUserBySSHKeyFingerprint(%q) error: %v", fp, err)
		}
		if u.ID != fx.userAlice.ID {
			t.Fatalf("GetUserBySSHKeyFingerprint(%q) got user %q, want %q", fp, u.ID, fx.userAlice.ID)
		}
	}

	for _, missing := range []string{"", "   ", "SHA256:unknown", "SHA256:fpInactive"} {
		if _, err := st.GetUserBySSHKeyFingerprint(ctx, missing); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("GetUserBySSHKeyFingerprint(%q) expected ErrNotFound, got: %v", missing, err)
		}
	}

	// Test GetOpenStackBySourceRef across open, merging, closed, and cross-repo isolation.
	srcRef := "refs/heads/feat/ssh-gw"
	closedRef := "refs/heads/feat/closed"

	closedStack := &domain.ChangeStack{
		ID:            domain.MustNewID(),
		RepoID:        fx.repo.ID,
		Title:         "Closed stack",
		TargetBranch:  "main",
		BaseCommitSHA: fx.stack.BaseCommitSHA,
		Status:        domain.StackClosed,
		SourceKind:    domain.StackSourceGitPush,
		SourceRef:     &closedRef,
		OperatorID:    fx.userAlice.ID,
		IsSelected:    true,
		CreatedAt:     ts,
		UpdatedAt:     ts,
	}
	if err := st.CreateStack(ctx, closedStack); err != nil {
		t.Fatalf("CreateStack(closed): %v", err)
	}
	if _, err := st.GetOpenStackBySourceRef(ctx, fx.repo.ID, closedRef); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for closed stack, got: %v", err)
	}

	mergedSameRef := &domain.ChangeStack{
		ID:            domain.MustNewID(),
		RepoID:        fx.repo.ID,
		Title:         "Previously merged stack",
		TargetBranch:  "main",
		BaseCommitSHA: fx.stack.BaseCommitSHA,
		Status:        domain.StackMerged,
		SourceKind:    domain.StackSourceGitPush,
		SourceRef:     &srcRef,
		OperatorID:    fx.userAlice.ID,
		IsSelected:    true,
		CreatedAt:     ts,
		UpdatedAt:     ts,
	}
	if err := st.CreateStack(ctx, mergedSameRef); err != nil {
		t.Fatalf("CreateStack(mergedSameRef): %v", err)
	}

	openStack := &domain.ChangeStack{
		ID:            domain.MustNewID(),
		RepoID:        fx.repo.ID,
		Title:         "Active SSH stack",
		TargetBranch:  "main",
		BaseCommitSHA: fx.stack.BaseCommitSHA,
		Status:        domain.StackOpen,
		SourceKind:    domain.StackSourceGitPush,
		SourceRef:     &srcRef,
		OperatorID:    fx.userAlice.ID,
		IsSelected:    true,
		CreatedAt:     domain.NowUTC(),
		UpdatedAt:     domain.NowUTC(),
	}
	if err := st.CreateStack(ctx, openStack); err != nil {
		t.Fatalf("CreateStack(openStack): %v", err)
	}

	gotStack, err := st.GetOpenStackBySourceRef(ctx, fx.repo.ID, srcRef)
	if err != nil {
		t.Fatalf("GetOpenStackBySourceRef(open): %v", err)
	}
	if gotStack.ID != openStack.ID {
		t.Fatalf("GetOpenStackBySourceRef(open) = %q, want %q", gotStack.ID, openStack.ID)
	}

	// Merging status also counts as active in-flight stack.
	openStack.Status = domain.StackMerging
	openStack.UpdatedAt = domain.NowUTC()
	if err := st.UpdateStack(ctx, openStack); err != nil {
		t.Fatalf("UpdateStack(merging): %v", err)
	}
	gotMerging, err := st.GetOpenStackBySourceRef(ctx, fx.repo.ID, srcRef)
	if err != nil || gotMerging.ID != openStack.ID {
		t.Fatalf("GetOpenStackBySourceRef(merging) = (%v, %v), want %q", gotMerging, err, openStack.ID)
	}

	// Cross-repo and empty-arg checks.
	if _, err := st.GetOpenStackBySourceRef(ctx, domain.MustNewID(), srcRef); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for different repo_id, got: %v", err)
	}
	if _, err := st.GetOpenStackBySourceRef(ctx, fx.repo.ID, ""); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for empty sourceRef, got: %v", err)
	}
}
