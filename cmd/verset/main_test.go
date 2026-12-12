package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/verset-dev/verset/internal/auth"
	"github.com/verset-dev/verset/internal/config"
	"github.com/verset-dev/verset/internal/domain"
	"github.com/verset-dev/verset/internal/store/sqlite"
	"github.com/verset-dev/verset/internal/vcs/jjengine"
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
		ID:               repoAID,
		OwnerID:          operator.ID,
		OwnerSlug:        "alice",
		Name:             "core",
		Visibility:       domain.VisibilityPrivate,
		DefaultBranch:    "main",
		StorageRelPath:   "repos/" + repoAID,
		PolicyJSON:       `{"allow_operator_approve_agent":true,"allow_human_self_approve":false,"require_plan_gate":true,"require_verification":true,"allow_clean_agents_md_edit":true}`,
		MirrorAuthKind:   domain.MirrorAuthNone,
		MirrorLastStatus: domain.MirrorSyncNever,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	repoBID := domain.MustNewID()
	repoB := &domain.Repository{
		ID:               repoBID,
		OwnerID:          operator.ID,
		OwnerSlug:        "alice",
		Name:             "secret-ops",
		Visibility:       domain.VisibilityPrivate,
		DefaultBranch:    "main",
		StorageRelPath:   "repos/" + repoBID,
		PolicyJSON:       "{}",
		MirrorAuthKind:   domain.MirrorAuthNone,
		MirrorLastStatus: domain.MirrorSyncNever,
		CreatedAt:        now,
		UpdatedAt:        now,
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

	// Create ChangeStack + Agent-authored Change + Human-authored Change to test Author/Approver separation.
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
		AgentIdentityID:          nil,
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

	// serve startup + graceful shutdown once server finishes binding listeners.
	serveCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	t.Setenv("VERSET_LOG_LEVEL", "info")
	var mu sync.Mutex
	var serveOut safeBuffer
	var serveErr bytes.Buffer
	errCh := make(chan error, 1)
	go func() {
		errCh <- runServe(serveCtx, nil, &serveOut, &serveErr)
	}()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		logged := serveOut.String()
		mu.Unlock()
		if strings.Contains(logged, "verset server listening") {
			break
		}
		select {
		case err := <-errCh:
			t.Fatalf("runServe exited prematurely: %v (stderr=%s)", err, serveErr.String())
		case <-time.After(25 * time.Millisecond):
		}
	}
	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("runServe graceful shutdown error: %v (stderr=%s)", err, serveErr.String())
	}
}

type safeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *safeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestGoldenPath1_MirrorPushAndMergeE2E(t *testing.T) {
	ctx := context.Background()
	tmpRoot := t.TempDir()

	// 1. Build real verset binary inside t.TempDir() so server-side hooks invoke it directly.
	versetBin := filepath.Join(tmpRoot, "verset")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", versetBin, ".")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build verset test binary: %v\n%s", err, out)
	}

	// 2. Create upstream bare Git repository and push an initial main commit.
	upstreamBare := filepath.Join(tmpRoot, "upstream.git")
	runGitCmd(t, "", "init", "--bare", "--initial-branch=main", upstreamBare)

	seedClone := filepath.Join(tmpRoot, "seed-clone")
	runGitCmd(t, "", "clone", upstreamBare, seedClone)
	runGitCmd(t, seedClone, "config", "user.name", "Upstream Maintainer")
	runGitCmd(t, seedClone, "config", "user.email", "upstream@verset.dev")
	if err := os.WriteFile(filepath.Join(seedClone, "README.md"), []byte("# Upstream Core\n"), 0o644); err != nil {
		t.Fatalf("write upstream README: %v", err)
	}
	runGitCmd(t, seedClone, "add", "README.md")
	runGitCmd(t, seedClone, "commit", "-m", "chore: initial upstream commit")
	runGitCmd(t, seedClone, "push", "-u", "origin", "main")
	initialMainSHA := strings.TrimSpace(runGitCmd(t, seedClone, "rev-parse", "HEAD"))

	// 3. Configure isolated VERSET_DATA_DIR and loopback HTTP/SSH addresses.
	dataDir := filepath.Join(tmpRoot, "verset-data")
	httpAddr := reserveFreeLoopbackAddr(t)
	sshAddr := reserveFreeLoopbackAddr(t)
	baseURL := "http://" + httpAddr

	cliEnv := append(os.Environ(),
		"VERSET_DATA_DIR="+dataDir,
		"VERSET_HTTP_ADDR="+httpAddr,
		"VERSET_SSH_ADDR="+sshAddr,
		"VERSET_BASE_URL="+baseURL,
		"VERSET_MIRROR_DEFAULT_INTERVAL=0",
		"VERSET_LOG_LEVEL=info",
	)

	// 4. Initialize repository with upstream mirror URL and run initial mirror sync.
	repoInitOut := runVersetCLI(t, cliEnv, versetBin,
		"repo", "init",
		"--owner=alice",
		"--name=core",
		"--default-branch=main",
		"--visibility=private",
		"--mirror-url="+upstreamBare,
		"--mirror-interval-sec=0",
		"--json",
	)
	var repoInitRes struct {
		RepoID string `json:"repo_id"`
		Slug   string `json:"slug"`
	}
	if err := json.Unmarshal(repoInitOut, &repoInitRes); err != nil {
		t.Fatalf("decode repo init json: %v (raw=%s)", err, repoInitOut)
	}
	if !domain.ValidateUUIDv7(repoInitRes.RepoID) || repoInitRes.Slug != "alice/core" {
		t.Fatalf("unexpected repo init result: %+v", repoInitRes)
	}

	syncOut := runVersetCLI(t, cliEnv, versetBin, "mirror", "sync", "--repo=alice/core")
	var syncRes struct {
		Status     string `json:"status"`
		Updated    bool   `json:"updated"`
		NewHeadSHA string `json:"new_head_sha"`
	}
	if err := json.Unmarshal(syncOut, &syncRes); err != nil {
		t.Fatalf("decode mirror sync json: %v (raw=%s)", err, syncOut)
	}
	if syncRes.Status != "ok" || !syncRes.Updated || syncRes.NewHeadSHA != initialMainSHA {
		t.Fatalf("unexpected mirror sync result: %+v (want sha=%s)", syncRes, initialMainSHA)
	}

	// Mint vsp_ PAT for alice (Smart HTTP clone + push).
	mintOut := runVersetCLI(t, cliEnv, versetBin,
		"token", "mint",
		"--kind=human_cli_pat",
		"--operator=alice",
		"--repo=alice/core",
		"--json",
	)
	var patRes struct {
		OperatorID     string `json:"operator_id"`
		PlaintextToken string `json:"plaintext_token"`
	}
	if err := json.Unmarshal(mintOut, &patRes); err != nil || !strings.HasPrefix(patRes.PlaintextToken, "vsp_") {
		t.Fatalf("decode vsp_ token mint: %v (raw=%s)", err, mintOut)
	}

	// Seed independent reviewer bob in SQLite (Author/Approver isolation forbids alice self-approving pure human push).
	cfg := config.DefaultConfig()
	cfg.DataDir = dataDir
	cfg.HTTPAddr = httpAddr
	cfg.SSHAddr = sshAddr
	cfg.BaseURL = baseURL
	cfg.MirrorDefaultInterval = 0
	store, err := sqlite.Open(ctx, cfg)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer store.Close()

	now := domain.NowUTC()
	bob := &domain.User{
		ID:                domain.MustNewID(),
		Username:          "bob",
		Email:             "bob@verset.dev",
		DisplayName:       "Bob Reviewer",
		Role:              domain.UserRoleMember,
		IsActive:          true,
		SSHPublicKeysJSON: "[]",
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := store.CreateUser(ctx, bob); err != nil {
		t.Fatalf("CreateUser(bob): %v", err)
	}

	// 5. Start real `verset serve` subprocess and wait for GET /api/v1/healthz == 200.
	serveCmd := exec.Command(versetBin, "serve")
	serveCmd.Env = cliEnv
	var serveOut, serveErr safeBuffer
	serveCmd.Stdout = &serveOut
	serveCmd.Stderr = &serveErr
	if err := serveCmd.Start(); err != nil {
		t.Fatalf("start verset serve: %v", err)
	}
	serveExited := false
	defer func() {
		if !serveExited && serveCmd.Process != nil {
			_ = serveCmd.Process.Signal(syscall.SIGTERM)
			_ = serveCmd.Wait()
		}
	}()

	waitForHealthz(t, baseURL+"/api/v1/healthz", &serveOut, &serveErr)

	// 6. Standard git clone (Smart HTTP + vsp_ PAT), commit 2 logical changes, and push branch.
	remoteURL := fmt.Sprintf("http://alice:%s@%s/alice/core.git", patRes.PlaintextToken, httpAddr)
	devClone := filepath.Join(tmpRoot, "dev-clone")
	runGitCmd(t, "", "clone", remoteURL, devClone)
	readmeBytes, err := os.ReadFile(filepath.Join(devClone, "README.md"))
	if err != nil || !strings.Contains(string(readmeBytes), "Upstream Core") {
		t.Fatalf("cloned repo missing upstream README.md: content=%q err=%v", readmeBytes, err)
	}

	runGitCmd(t, devClone, "config", "user.name", "Alice Developer")
	runGitCmd(t, devClone, "config", "user.email", "alice@verset.dev")
	runGitCmd(t, devClone, "checkout", "-b", "feat/two-commits")

	if err := os.MkdirAll(filepath.Join(devClone, "pkg"), 0o755); err != nil {
		t.Fatalf("mkdir pkg: %v", err)
	}
	if err := os.WriteFile(filepath.Join(devClone, "pkg", "alpha.go"), []byte("package pkg\n\nfunc Alpha() string { return \"alpha\" }\n"), 0o644); err != nil {
		t.Fatalf("write alpha.go: %v", err)
	}
	runGitCmd(t, devClone, "add", "pkg/alpha.go")
	runGitCmd(t, devClone, "commit", "-m", "feat: add alpha module")

	if err := os.WriteFile(filepath.Join(devClone, "pkg", "beta.go"), []byte("package pkg\n\nfunc Beta() string { return \"beta\" }\n"), 0o644); err != nil {
		t.Fatalf("write beta.go: %v", err)
	}
	runGitCmd(t, devClone, "add", "pkg/beta.go")
	runGitCmd(t, devClone, "commit", "-m", "feat: add beta module")

	runGitCmd(t, devClone, "push", "-u", "origin", "feat/two-commits")

	// 7. Verify SQLite contains 1 open ChangeStack and 2 Changes with valid jj_change_id.
	stacks, _, err := store.ListStacksByRepo(ctx, repoInitRes.RepoID, nil, "", 10)
	if err != nil {
		t.Fatalf("ListStacksByRepo: %v", err)
	}
	if len(stacks) != 1 {
		t.Fatalf("expected 1 ChangeStack, got %d", len(stacks))
	}
	stack := stacks[0]
	if stack.Status != domain.StackOpen || stack.SourceRef == nil || *stack.SourceRef != "refs/heads/feat/two-commits" {
		t.Fatalf("unexpected stack: %+v", stack)
	}

	changes, err := store.ListChangesByStack(ctx, stack.ID)
	if err != nil {
		t.Fatalf("ListChangesByStack: %v", err)
	}
	if len(changes) != 2 {
		t.Fatalf("expected 2 Changes in stack, got %d", len(changes))
	}

	// 8. Record VerificationBundle (passed) + ReviewDecision (approved by bob), then MergeStack onto main.
	for i, ch := range changes {
		if !domain.ValidateJJChangeID(ch.JJChangeID) {
			t.Fatalf("change[%d] invalid jj_change_id %q", i, ch.JJChangeID)
		}
		if ch.ConflictState != domain.ConflictClean || ch.ReviewState != domain.ReviewPending {
			t.Fatalf("change[%d] unexpected states: conflict=%s review=%s", i, ch.ConflictState, ch.ReviewState)
		}
		if ch.CurrentRevisionID == nil || ch.CurrentTreeSHA == "" {
			t.Fatalf("change[%d] missing revision/tree metadata: %+v", i, ch)
		}

		exitZero := 0
		vbNow := domain.NowUTC()
		vb := &domain.VerificationBundle{
			ID:                domain.MustNewID(),
			RepoID:            repoInitRes.RepoID,
			StackID:           stack.ID,
			ChangeID:          ch.ID,
			ChangeRevisionID:  *ch.CurrentRevisionID,
			CommitSHA:         ch.CurrentCommitSHA,
			TreeSHA:           ch.CurrentTreeSHA,
			RunnerKind:        domain.RunnerExternalWebhook,
			Status:            domain.VerificationPassed,
			TriggeredByUserID: &bob.ID,
			EnvironmentDigest: "test-env-sha256",
			NetworkPolicy:     domain.NetworkPolicyNone,
			Command:           []string{"go", "test", "./..."},
			ExitCode:          &exitZero,
			TestsTotal:        2,
			TestsPassed:       2,
			FlakyTests:        []string{},
			SASTSummaryJSON:   "{}",
			Artifacts:         []domain.VerificationArtifact{},
			AttestationFormat: domain.AttestationNone,
			StartedAt:         &vbNow,
			FinishedAt:        &vbNow,
			CreatedAt:         vbNow,
			UpdatedAt:         vbNow,
		}
		if err := store.CreateVerificationBundle(ctx, vb); err != nil {
			t.Fatalf("CreateVerificationBundle[%d]: %v", i, err)
		}

		elig, err := store.CheckReviewEligibility(ctx, domain.ReviewEligibilityParams{
			ChangeID:                  ch.ID,
			ReviewerUserID:            bob.ID,
			Decision:                  domain.ReviewDecisionApproved,
			AllowOperatorApproveAgent: true,
			AllowHumanSelfApprove:     false,
		})
		if err != nil || !elig.Allowed() {
			t.Fatalf("CheckReviewEligibility[%d] failed: elig=%+v err=%v", i, elig, err)
		}

		if err := store.SubmitReviewDecision(ctx, &domain.ReviewDecision{
			ID:               domain.MustNewID(),
			RepoID:           repoInitRes.RepoID,
			ChangeID:         ch.ID,
			ChangeRevisionID: *ch.CurrentRevisionID,
			ReviewerUserID:   bob.ID,
			Decision:         domain.ReviewDecisionApproved,
			ApprovedTreeSHA:  ch.CurrentTreeSHA,
			Body:             "LGTM",
			CreatedAt:        vbNow,
			UpdatedAt:        vbNow,
		}, domain.ReviewApproved); err != nil {
			t.Fatalf("SubmitReviewDecision[%d]: %v", i, err)
		}
	}

	gate, err := store.EvaluateMergeGate(ctx, domain.MergeGateParams{
		StackID:                   stack.ID,
		AllowOperatorApproveAgent: true,
		AllowHumanSelfApprove:     false,
		RequireVerification:       true,
		RequirePlanGate:           true,
	})
	if err != nil || !gate.Passed {
		t.Fatalf("EvaluateMergeGate expected pass, gate=%+v err=%v", gate, err)
	}

	engine, err := jjengine.NewEngine(ctx, cfg, store, jjengine.WithHookBinary(versetBin))
	if err != nil {
		t.Fatalf("jjengine.NewEngine: %v", err)
	}
	mergeRes, err := engine.MergeStack(ctx, jjengine.MergeStackRequest{
		RepoID:         repoInitRes.RepoID,
		StackID:        stack.ID,
		MergedByUserID: bob.ID,
	})
	if err != nil {
		t.Fatalf("MergeStack: %v", err)
	}
	if mergeRes.MergeCommitSHA == "" || mergeRes.MergeCommitSHA == initialMainSHA {
		t.Fatalf("expected new trunk merge commit SHA, got %q (initial=%q)", mergeRes.MergeCommitSHA, initialMainSHA)
	}

	mergedStack, err := store.GetStackByID(ctx, stack.ID)
	if err != nil {
		t.Fatalf("GetStackByID: %v", err)
	}
	if mergedStack.Status != domain.StackMerged {
		t.Fatalf("stack status = %q, want merged", mergedStack.Status)
	}

	// Verify live HTTP gateway reflects updated main branch pointer.
	lsOut := runGitCmd(t, "", "ls-remote", remoteURL, "refs/heads/main")
	if !strings.HasPrefix(strings.TrimSpace(lsOut), mergeRes.MergeCommitSHA) {
		t.Fatalf("git ls-remote main = %q, want prefix %s", lsOut, mergeRes.MergeCommitSHA)
	}

	// 9. Gracefully stop `verset serve` with SIGTERM and confirm clean exit + socket removal.
	if err := serveCmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("send SIGTERM to verset serve: %v", err)
	}
	if err := serveCmd.Wait(); err != nil {
		t.Fatalf("verset serve did not exit cleanly after SIGTERM: %v\nstdout:\n%s\nstderr:\n%s",
			err, serveOut.String(), serveErr.String())
	}
	serveExited = true

	if _, err := os.Stat(filepath.Join(dataDir, "tmp", "control.sock")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("expected control.sock to be removed on shutdown, got err=%v", err)
	}
}

func reserveFreeLoopbackAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen ephemeral loopback port: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func runVersetCLI(t *testing.T, env []string, bin string, args ...string) []byte {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s %v failed: %v\nstdout:\n%s\nstderr:\n%s", bin, args, err, stdout.String(), stderr.String())
	}
	return stdout.Bytes()
}

func runGitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v (dir=%s) failed: %v\n%s", args, dir, err, out)
	}
	return string(out)
}

func waitForHealthz(t *testing.T, url string, serveOut, serveErr *safeBuffer) {
	t.Helper()
	client := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s\nserve stdout:\n%s\nserve stderr:\n%s", url, serveOut.String(), serveErr.String())
}
