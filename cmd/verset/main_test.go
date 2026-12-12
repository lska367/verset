package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/verset-dev/verset/internal/auth"
	"github.com/verset-dev/verset/internal/config"
	"github.com/verset-dev/verset/internal/domain"
	"github.com/verset-dev/verset/internal/store/sqlite"
)

func setupTestEnv(t *testing.T) (*config.Config, *sqlite.Store, *auth.TokenService) {
	t.Helper()
	ctx := context.Background()
	dataDir := filepath.Join(t.TempDir(), "verset-data")
	t.Setenv("VERSET_DATA_DIR", dataDir)
	t.Setenv("VERSET_HTTP_ADDR", "127.0.0.1:0")
	t.Setenv("VERSET_SSH_ADDR", "127.0.0.1:0")
	t.Setenv("VERSET_LOG_LEVEL", "error")

	cfg, store, err := openAndMigrateStore(ctx)
	if err != nil {
		t.Fatalf("openAndMigrateStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	return cfg, store, auth.NewTokenServiceFromStore(store)
}

func TestHealthzEndpoint(t *testing.T) {
	cfg, store, tokenSvc := setupTestEnv(t)
	srv := &server{
		cfg:    cfg,
		store:  store,
		tokens: tokenSvc,
		logger: newLogger("error", &bytes.Buffer{}),
	}

	ts := httptest.NewServer(srv.routes())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/v1/healthz")
	if err != nil {
		t.Fatalf("GET /api/v1/healthz error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	var body struct {
		Status        string `json:"status"`
		Service       string `json:"service"`
		SchemaVersion int64  `json:"schema_version"`
		SQLiteWAL     string `json:"sqlite_wal"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode healthz json: %v", err)
	}
	if body.Status != "ok" || body.Service != "verset" || body.SchemaVersion < 1 || body.SQLiteWAL != "ok" {
		t.Fatalf("unexpected healthz response: %+v", body)
	}
}

func TestEndToEndCapabilityTaintAndAuthorApproverWorkflow(t *testing.T) {
	ctx := context.Background()
	_, store, tokenSvc := setupTestEnv(t)
	now := domain.NowUTC()

	// Seed human operator, independent reviewer, two agents, and two repositories.
	operator := &domain.User{
		ID:                domain.MustNewID(),
		Username:          "alice",
		Email:             "alice@verset.dev",
		DisplayName:       "Alice",
		Role:              domain.UserRoleAdmin,
		IsActive:          true,
		SSHPublicKeysJSON: "[]",
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	reviewer := &domain.User{
		ID:                domain.MustNewID(),
		Username:          "bob",
		Email:             "bob@verset.dev",
		DisplayName:       "Bob",
		Role:              domain.UserRoleMember,
		IsActive:          true,
		SSHPublicKeysJSON: "[]",
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	for _, u := range []*domain.User{operator, reviewer} {
		if err := store.CreateUser(ctx, u); err != nil {
			t.Fatalf("CreateUser(%s): %v", u.Username, err)
		}
	}

	codingAgent := &domain.AgentIdentity{
		ID:            domain.MustNewID(),
		OwnerUserID:   &operator.ID,
		Slug:          "claude-code-local",
		DisplayName:   "Claude Code",
		AgentKind:     domain.AgentKindLocalCLI,
		RuntimeFamily: "claude-code",
		AgentCardJSON: "{}",
		IsActive:      true,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	reviewBot := &domain.AgentIdentity{
		ID:            domain.MustNewID(),
		OwnerUserID:   &operator.ID,
		Slug:          "security-reviewer",
		DisplayName:   "Security Reviewer",
		AgentKind:     domain.AgentKindReviewBot,
		RuntimeFamily: "custom",
		AgentCardJSON: "{}",
		IsActive:      true,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	for _, a := range []*domain.AgentIdentity{codingAgent, reviewBot} {
		if err := store.CreateAgentIdentity(ctx, a); err != nil {
			t.Fatalf("CreateAgentIdentity(%s): %v", a.Slug, err)
		}
	}

	repoAID := domain.MustNewID()
	repoA := &domain.Repository{
		ID:                repoAID,
		OwnerID:           operator.ID,
		OwnerSlug:         "alice",
		Name:              "core",
		Visibility:        domain.VisibilityPrivate,
		DefaultBranch:     "main",
		StorageRelPath:    "repos/" + repoAID,
		PolicyJSON:        `{"allow_operator_approve_agent":true,"allow_human_self_approve":false,"require_plan_gate":true,"require_verification":true,"allow_clean_agents_md_edit":true}`,
		MirrorAuthKind:    domain.MirrorAuthNone,
		MirrorLastStatus:  domain.MirrorSyncNever,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	repoBID := domain.MustNewID()
	repoB := &domain.Repository{
		ID:                repoBID,
		OwnerID:           operator.ID,
		OwnerSlug:         "alice",
		Name:              "secret-ops",
		Visibility:        domain.VisibilityPrivate,
		DefaultBranch:     "main",
		StorageRelPath:    "repos/" + repoBID,
		PolicyJSON:        "{}",
		MirrorAuthKind:    domain.MirrorAuthNone,
		MirrorLastStatus:  domain.MirrorSyncNever,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	for _, r := range []*domain.Repository{repoA, repoB} {
		if err := store.CreateRepository(ctx, r); err != nil {
			t.Fatalf("CreateRepository(%s): %v", r.Name, err)
		}
	}

	intent := &domain.Intent{
		ID:                     domain.MustNewID(),
		RepoID:                 repoA.ID,
		SequenceNo:             1,
		Title:                  "Harden auth path guard",
		OriginKind:             domain.IntentOriginWebUI,
		Status:                 domain.IntentPlanApproved,
		PlanMarkdown:           "Update internal/auth/**",
		PlanStructuredJSON:     "{}",
		PlanVersion:            1,
		CreatedByUserID:        operator.ID,
		AssignedAgentID:        &codingAgent.ID,
		PlanApprovedByUserID:   &operator.ID,
		PlanApprovedAt:         &now,
		AcceptanceCriteriaJSON: "[]",
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	if err := store.CreateIntent(ctx, intent); err != nil {
		t.Fatalf("CreateIntent: %v", err)
	}

	// Mint vsc_ token scoped to internal/auth/** and AGENTS.md (clean policy allows AGENTS.md, tainted blocks it).
	minted, err := tokenSvc.MintCapabilityToken(ctx, auth.MintTokenRequest{
		TokenKind:       domain.TokenKindAgentCapability,
		OperatorID:      operator.ID,
		AgentIdentityID: &codingAgent.ID,
		RepoID:          &repoA.ID,
		IntentID:        &intent.ID,
		Scopes: []domain.Scope{
			domain.ScopeReadRepo,
			domain.ScopeWriteChanges,
			domain.ScopeExecVerify,
			domain.ScopeWriteReviewFeedback,
		},
		WritePathGlobs: []string{"internal/auth/**", "AGENTS.md"},
	})
	if err != nil {
		t.Fatalf("MintCapabilityToken: %v", err)
	}
	if !strings.HasPrefix(minted.PlaintextToken, "vsc_") {
		t.Fatalf("expected vsc_ prefix, got %q", minted.PlaintextToken)
	}

	// Authenticate token and verify PathGuard enforcement while clean.
	claims, err := tokenSvc.AuthenticateAgentToken(ctx, minted.PlaintextToken, auth.AuthOptions{ExpectedRepoID: repoA.ID})
	if err != nil {
		t.Fatalf("AuthenticateAgentToken: %v", err)
	}

	// Allowed path inside write_path_globs succeeds.
	if err := tokenSvc.AuthorizeToolOrAction(ctx, claims, auth.ActionAuthRequest{
		Action:     auth.ActionWriteFiles,
		WritePaths: []string{"internal/auth/service.go"},
	}); err != nil {
		t.Fatalf("expected internal/auth/service.go write to be allowed, got: %v", err)
	}

	// Protected .verset/ path is rejected and audited.
	err = tokenSvc.AuthorizeToolOrAction(ctx, claims, auth.ActionAuthRequest{
		Action:     auth.ActionWriteFiles,
		WritePaths: []string{".verset/policy.yaml"},
	})
	if !errors.Is(err, domain.ErrPathDenied) {
		t.Fatalf("expected ErrPathDenied for .verset/policy.yaml, got: %v", err)
	}

	// Persist taint state and verify Lethal-Trifecta isolation blocks.
	if err := tokenSvc.MarkTainted(ctx, claims.TokenID, domain.TaintTainted, "read_untrusted:upstream_pr_42", auth.AuditMeta{}); err != nil {
		t.Fatalf("MarkTainted: %v", err)
	}

	persistedTok, err := store.GetTokenByID(ctx, claims.TokenID)
	if err != nil {
		t.Fatalf("GetTokenByID: %v", err)
	}
	if persistedTok.TaintState != domain.TaintTainted {
		t.Fatalf("persisted TaintState = %q, want tainted", persistedTok.TaintState)
	}

	// Re-authenticate to verify persisted taint state is loaded.
	claims, err = tokenSvc.AuthenticateAgentToken(ctx, minted.PlaintextToken, auth.AuthOptions{ExpectedRepoID: repoA.ID})
	if err != nil || !claims.IsTainted() {
		t.Fatalf("expected tainted claims after re-auth, claims=%+v err=%v", claims, err)
	}

	// Tainted cross-repo read blocked.
	if err := tokenSvc.AuthorizeToolOrAction(ctx, claims, auth.ActionAuthRequest{
		Action:       auth.ActionReadRepo,
		TargetRepoID: repoB.ID,
	}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected cross-repo ErrForbidden, got: %v", err)
	}

	// Tainted AGENTS.md write blocked unconditionally even though WritePathGlobs and AllowCleanAgentsMDEdit allowed it when clean.
	if err := tokenSvc.AuthorizeToolOrAction(ctx, claims, auth.ActionAuthRequest{
		Action:     auth.ActionWriteFiles,
		WritePaths: []string{"AGENTS.md"},
	}); !errors.Is(err, domain.ErrTaintedForbidden) {
		t.Fatalf("expected tainted ErrTaintedForbidden for AGENTS.md, got: %v", err)
	}

	// Tainted external_webhook verification blocked.
	if err := tokenSvc.AuthorizeToolOrAction(ctx, claims, auth.ActionAuthRequest{
		Action:     auth.ActionTriggerVerification,
		RunnerKind: domain.RunnerExternalWebhook,
	}); !errors.Is(err, domain.ErrTaintedForbidden) {
		t.Fatalf("expected ErrTaintedForbidden for external_webhook, got: %v", err)
	}

	// Create ChangeStack + Agent-authored Change + Human-authored Change + VerificationBundle to test Author/Approver separation.
	stack := &domain.ChangeStack{
		ID:              domain.MustNewID(),
		RepoID:          repoA.ID,
		IntentID:        &intent.ID,
		SequenceNo:      1,
		Title:           "Auth hardening stack",
		TargetBranch:    "main",
		BaseCommitSHA:   strings.Repeat("a", 40),
		Status:          domain.StackOpen,
		SourceKind:      domain.StackSourceMCP,
		OperatorID:      operator.ID,
		AgentIdentityID: &codingAgent.ID,
		IsSelected:      true,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := store.CreateStack(ctx, stack); err != nil {
		t.Fatalf("CreateStack: %v", err)
	}

	agentChangeTreeSHA := strings.Repeat("b", 40)
	agentChange := &domain.Change{
		ID:                       domain.MustNewID(),
		RepoID:                   repoA.ID,
		StackID:                  stack.ID,
		JJChangeID:               "kkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkk",
		Position:                 1,
		Title:                    "Add path guard",
		CurrentCommitSHA:         strings.Repeat("c", 40),
		CurrentTreeSHA:           agentChangeTreeSHA,
		ConflictState:            domain.ConflictClean,
		ConflictPaths:            []string{},
		ReviewState:              domain.ReviewPending,
		LatestVerificationStatus: domain.VerificationPassed,
		OperatorID:               operator.ID,
		AgentIdentityID:          &codingAgent.ID,
		CreatedAt:                now,
		UpdatedAt:                now,
	}
	if err := store.CreateChange(ctx, agentChange); err != nil {
		t.Fatalf("CreateChange(agent): %v", err)
	}
	agentRev := &domain.ChangeRevision{
		ID:               domain.MustNewID(),
		RepoID:           repoA.ID,
		ChangeID:         agentChange.ID,
		RevisionNo:       1,
		CommitSHA:        agentChange.CurrentCommitSHA,
		TreeSHA:          agentChangeTreeSHA,
		ParentCommitSHAs: []string{stack.BaseCommitSHA},
		OperatorID:       operator.ID,
		AgentIdentityID:  &codingAgent.ID,
		ChangeSource:     domain.ChangeSourceMCP,
		ConflictState:    domain.ConflictClean,
		TouchedPaths:     []string{"internal/auth/pathguard.go"},
		ProvenanceJSON:   "{}",
		CreatedAt:        now,
	}
	if err := store.CreateChangeRevision(ctx, agentRev); err != nil {
		t.Fatalf("CreateChangeRevision(agent): %v", err)
	}
	agentChange.CurrentRevisionID = &agentRev.ID
	agentChange.CurrentRevisionNo = 1
	if err := store.UpdateChange(ctx, agentChange); err != nil {
		t.Fatalf("UpdateChange(agent): %v", err)
	}

	humanChange := &domain.Change{
		ID:                       domain.MustNewID(),
		RepoID:                   repoA.ID,
		StackID:                  stack.ID,
		JJChangeID:               "llllllllllllllllllllllllllllllll",
		Position:                 2,
		Title:                    "Manual docs update",
		CurrentCommitSHA:         strings.Repeat("d", 40),
		CurrentTreeSHA:           strings.Repeat("e", 40),
		ConflictState:            domain.ConflictClean,
		ConflictPaths:            []string{},
		ReviewState:              domain.ReviewPending,
		LatestVerificationStatus: domain.VerificationPassed,
		OperatorID:               operator.ID,
		AgentIdentityID:          nil, // purely human-authored
		CreatedAt:                now,
		UpdatedAt:                now,
	}
	if err := store.CreateChange(ctx, humanChange); err != nil {
		t.Fatalf("CreateChange(human): %v", err)
	}

	// Mint clean reviewBot token and clean codingAgent token to test review authorization rules.
	cleanCodingToken, err := tokenSvc.MintCapabilityToken(ctx, auth.MintTokenRequest{
		TokenKind:       domain.TokenKindAgentCapability,
		OperatorID:      operator.ID,
		AgentIdentityID: &codingAgent.ID,
		RepoID:          &repoA.ID,
		Scopes:          []domain.Scope{domain.ScopeReadRepo, domain.ScopeWriteReviewFeedback},
	})
	if err != nil {
		t.Fatalf("Mint clean coding token: %v", err)
	}
	cleanCodingClaims, err := tokenSvc.AuthenticateAgentToken(ctx, cleanCodingToken.PlaintextToken, auth.AuthOptions{ExpectedRepoID: repoA.ID})
	if err != nil {
		t.Fatalf("Auth clean coding token: %v", err)
	}

	// Agent cannot approve.
	res, err := tokenSvc.AuthorizeReviewDecision(ctx, auth.ReviewAuthRequest{
		RepoID:              repoA.ID,
		ChangeID:            agentChange.ID,
		ReviewerAgentClaims: cleanCodingClaims,
		Decision:            domain.ReviewDecisionApproved,
	})
	if !errors.Is(err, domain.ErrSelfApprovalForbidden) || res == nil || res.Verdict != domain.ReviewEligibilityDenyAgentApprovalForbidden {
		t.Fatalf("expected DENY_AGENT_APPROVAL_FORBIDDEN, res=%+v err=%v", res, err)
	}

	// Same agent cannot even comment/request_revision on its own change.
	res, err = tokenSvc.AuthorizeReviewDecision(ctx, auth.ReviewAuthRequest{
		RepoID:              repoA.ID,
		ChangeID:            agentChange.ID,
		ReviewerAgentClaims: cleanCodingClaims,
		Decision:            domain.ReviewDecisionCommented,
	})
	if !errors.Is(err, domain.ErrSelfApprovalForbidden) || res == nil || res.Verdict != domain.ReviewEligibilityDenySameAgentSelfReview {
		t.Fatalf("expected DENY_SAME_AGENT_SELF_REVIEW, res=%+v err=%v", res, err)
	}

	// Independent reviewBot can comment/request_revision, but still cannot approve.
	reviewBotToken, err := tokenSvc.MintCapabilityToken(ctx, auth.MintTokenRequest{
		TokenKind:       domain.TokenKindAgentCapability,
		OperatorID:      operator.ID,
		AgentIdentityID: &reviewBot.ID,
		RepoID:          &repoA.ID,
		Scopes:          []domain.Scope{domain.ScopeReadRepo, domain.ScopeWriteReviewFeedback},
	})
	if err != nil {
		t.Fatalf("Mint reviewBot token: %v", err)
	}
	reviewBotClaims, err := tokenSvc.AuthenticateAgentToken(ctx, reviewBotToken.PlaintextToken, auth.AuthOptions{ExpectedRepoID: repoA.ID})
	if err != nil {
		t.Fatalf("Auth reviewBot token: %v", err)
	}
	res, err = tokenSvc.AuthorizeReviewDecision(ctx, auth.ReviewAuthRequest{
		RepoID:              repoA.ID,
		ChangeID:            agentChange.ID,
		ReviewerAgentClaims: reviewBotClaims,
		Decision:            domain.ReviewDecisionCommented,
	})
	if err != nil || res == nil || !res.Allowed() {
		t.Fatalf("expected independent reviewBot comment allowed, res=%+v err=%v", res, err)
	}

	// Human operator CAN legally approve their authorized agent's verified change.
	res, err = tokenSvc.AuthorizeReviewDecision(ctx, auth.ReviewAuthRequest{
		RepoID:         repoA.ID,
		ChangeID:       agentChange.ID,
		ReviewerUserID: operator.ID,
		Decision:       domain.ReviewDecisionApproved,
	})
	if err != nil || res == nil || !res.Allowed() {
		t.Fatalf("expected operator approval of agent change allowed, res=%+v err=%v", res, err)
	}
	if err := store.SubmitReviewDecision(ctx, &domain.ReviewDecision{
		ID:               domain.MustNewID(),
		RepoID:           repoA.ID,
		ChangeID:         agentChange.ID,
		ChangeRevisionID: agentRev.ID,
		ReviewerUserID:   operator.ID,
		Decision:         domain.ReviewDecisionApproved,
		ApprovedTreeSHA:  agentChangeTreeSHA,
		Body:             "Approved after verification",
		CreatedAt:        now,
		UpdatedAt:        now,
	}, domain.ReviewApproved); err != nil {
		t.Fatalf("SubmitReviewDecision: %v", err)
	}

	// Human author CANNOT self-approve their own pure-human change.
	res, err = tokenSvc.AuthorizeReviewDecision(ctx, auth.ReviewAuthRequest{
		RepoID:         repoA.ID,
		ChangeID:       humanChange.ID,
		ReviewerUserID: operator.ID,
		Decision:       domain.ReviewDecisionApproved,
	})
	if !errors.Is(err, domain.ErrSelfApprovalForbidden) || res == nil || res.Verdict != domain.ReviewEligibilityDenyHumanSelfApproval {
		t.Fatalf("expected DENY_HUMAN_SELF_APPROVAL, res=%+v err=%v", res, err)
	}

	// Independent human reviewer CAN approve the human change.
	res, err = tokenSvc.AuthorizeReviewDecision(ctx, auth.ReviewAuthRequest{
		RepoID:         repoA.ID,
		ChangeID:       humanChange.ID,
		ReviewerUserID: reviewer.ID,
		Decision:       domain.ReviewDecisionApproved,
	})
	if err != nil || res == nil || !res.Allowed() {
		t.Fatalf("expected independent human approval allowed, res=%+v err=%v", res, err)
	}

	// Confirm security audit events were persisted in SQLite.
	events, _, err := store.ListAuditEventsByRepo(ctx, repoA.ID, "", 50)
	if err != nil {
		t.Fatalf("ListAuditEventsByRepo: %v", err)
	}
	seenTypes := map[string]bool{}
	for _, ev := range events {
		seenTypes[ev.EventType] = true
	}
	for _, want := range []string{"token.minted", "policy.path_denied", "policy.session_tainted", "policy.cross_repo_blocked", "policy.taint_blocked"} {
		if !seenTypes[want] {
			t.Errorf("expected audit event %q in SQLite ledger, got %v", want, seenTypes)
		}
	}
}

func TestCLISubcommands(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "cli-data")
	t.Setenv("VERSET_DATA_DIR", dataDir)
	t.Setenv("VERSET_HTTP_ADDR", "127.0.0.1:0")
	t.Setenv("VERSET_SSH_ADDR", "127.0.0.1:0")
	t.Setenv("VERSET_LOG_LEVEL", "error")

	var stdout, stderr bytes.Buffer

	// version & help
	if code := run([]string{"version"}, &stdout, &stderr); code != 0 {
		t.Fatalf("version exit=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "verset ") {
		t.Fatalf("unexpected version output: %q", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"--help"}, &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), "Usage:") {
		t.Fatalf("--help failed: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}

	// migrate
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"migrate"}, &stdout, &stderr); code != 0 {
		t.Fatalf("migrate exit=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "schema_version=1") {
		t.Fatalf("unexpected migrate output: %q", stdout.String())
	}
	if _, err := os.Stat(filepath.Join(dataDir, "db", "verset.db")); err != nil {
		t.Fatalf("expected verset.db after migrate: %v", err)
	}

	// token mint (JSON mode for deterministic parsing)
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"token", "mint", "--operator=dev", "--agent=codex-cli", "--repo=dev/app", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("token mint exit=%d stderr=%s", code, stderr.String())
	}
	var mintOut struct {
		TokenID        string `json:"token_id"`
		PlaintextToken string `json:"plaintext_token"`
		RepoID         string `json:"repo_id"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &mintOut); err != nil {
		t.Fatalf("decode mint json: %v (raw=%q)", err, stdout.String())
	}
	if !domain.ValidateUUIDv7(mintOut.TokenID) || !strings.HasPrefix(mintOut.PlaintextToken, "vsc_") {
		t.Fatalf("unexpected mint output: %+v", mintOut)
	}

	// second token mint reuses bootstrapped records and supports human_cli_pat (vsp_).
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"token", "mint", "--kind=human_cli_pat", "--operator=dev", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("human pat mint exit=%d stderr=%s", code, stderr.String())
	}
	var patOut struct {
		PlaintextToken string `json:"plaintext_token"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &patOut); err != nil || !strings.HasPrefix(patOut.PlaintextToken, "vsp_") {
		t.Fatalf("unexpected PAT mint output: %q err=%v", stdout.String(), err)
	}

	// token revoke
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"token", "revoke", "--id=" + mintOut.TokenID}, &stdout, &stderr); code != 0 {
		t.Fatalf("token revoke exit=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), mintOut.TokenID) {
		t.Fatalf("unexpected revoke output: %q", stdout.String())
	}

	// Verify revoked token fails authentication against SQLite store.
	cfg, err := config.LoadFromEnv()
	if err != nil {
		t.Fatalf("LoadFromEnv: %v", err)
	}
	store, err := sqlite.Open(context.Background(), cfg)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer store.Close()

	svc := auth.NewTokenServiceFromStore(store)
	if _, err := svc.AuthenticateAgentToken(context.Background(), mintOut.PlaintextToken, auth.AuthOptions{
		ExpectedRepoID: mintOut.RepoID,
	}); !errors.Is(err, domain.ErrTokenRevoked) {
		t.Fatalf("expected ErrTokenRevoked after CLI revoke, got: %v", err)
	}

	// serve startup + graceful shutdown via context cancel.
	serveCtx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	var serveOut, serveErr bytes.Buffer
	if err := runServe(serveCtx, nil, &serveOut, &serveErr); err != nil {
		t.Fatalf("runServe graceful shutdown error: %v (stderr=%s)", err, serveErr.String())
	}
}
