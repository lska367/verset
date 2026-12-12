package jjengine_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/verset-dev/verset/internal/config"
	"github.com/verset-dev/verset/internal/domain"
	"github.com/verset-dev/verset/internal/store/sqlite"
	"github.com/verset-dev/verset/internal/vcs/jjengine"
)

type testHarness struct {
	t      *testing.T
	ctx    context.Context
	cfg    *config.Config
	store  *sqlite.Store
	engine *jjengine.Service
	user   *domain.User
	agent  *domain.AgentIdentity
	repo   *domain.Repository
}

func newTestHarness(t *testing.T) *testHarness {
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

	eng, err := jjengine.NewEngine(ctx, cfg, store, jjengine.WithLeaseTTL(15*time.Second))
	if err != nil {
		t.Fatalf("jjengine.NewEngine: %v", err)
	}

	now := domain.NowUTC()
	user := &domain.User{
		ID:                domain.MustNewID(),
		Username:          "alice",
		Email:             "alice@verset.local",
		DisplayName:       "Alice",
		Role:              domain.UserRoleAdmin,
		IsActive:          true,
		SSHPublicKeysJSON: "[]",
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := store.CreateUser(ctx, user); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	agent := &domain.AgentIdentity{
		ID:            domain.MustNewID(),
		OwnerUserID:   &user.ID,
		Slug:          "claude-code-local",
		DisplayName:   "Claude Code",
		AgentKind:     domain.AgentKindLocalCLI,
		RuntimeFamily: "anthropic",
		AgentCardJSON: "{}",
		IsActive:      true,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := store.CreateAgentIdentity(ctx, agent); err != nil {
		t.Fatalf("CreateAgentIdentity: %v", err)
	}

	repoID := domain.MustNewID()
	policyJSON, _ := json.Marshal(domain.RepoPolicy{
		AllowOperatorApproveAgent:     true,
		AllowHumanSelfApprove:         true,
		RequirePlanGate:               true,
		RequireVerification:           true,
		RequireHITLUntaintBeforeWrite: false,
		DebounceWindowSec:             20,
	})
	repo := &domain.Repository{
		ID:               repoID,
		OwnerID:          user.ID,
		OwnerSlug:        user.Username,
		Name:             "core",
		Description:      "test repo",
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
	// Reload repo so JJLastOpID is synced.
	repo, err = store.GetRepositoryByID(ctx, repo.ID)
	if err != nil {
		t.Fatalf("GetRepositoryByID: %v", err)
	}

	return &testHarness{
		t:      t,
		ctx:    ctx,
		cfg:    cfg,
		store:  store,
		engine: eng,
		user:   user,
		agent:  agent,
		repo:   repo,
	}
}

func (h *testHarness) createApprovedIntent(title string) *domain.Intent {
	h.t.Helper()
	now := domain.NowUTC()
	intent := &domain.Intent{
		ID:                     domain.MustNewID(),
		RepoID:                 h.repo.ID,
		Title:                  title,
		SpecMarkdown:           "spec",
		OriginKind:             domain.IntentOriginWebUI,
		Status:                 domain.IntentPlanApproved,
		PlanMarkdown:           "plan",
		PlanStructuredJSON:     "{}",
		PlanVersion:            1,
		CreatedByUserID:        h.user.ID,
		AssignedAgentID:        &h.agent.ID,
		PlanApprovedByUserID:   &h.user.ID,
		PlanApprovedAt:         &now,
		AcceptanceCriteriaJSON: "[]",
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	if err := h.store.CreateIntent(h.ctx, intent); err != nil {
		h.t.Fatalf("CreateIntent: %v", err)
	}
	return intent
}

func (h *testHarness) newAgentClaims(intentID *string, writeGlobs []string, taint domain.TaintState) *domain.TokenClaims {
	h.t.Helper()
	tokenID := domain.MustNewID()
	expiresAt := domain.FormatUTC(time.Now().UTC().Add(time.Hour))
	denyGlobs := domain.CloneDefaultDenyPathGlobs()
	now := domain.NowUTC()
	tok := &domain.CapabilityToken{
		ID:                     tokenID,
		TokenKind:              domain.TokenKindAgentCapability,
		TokenPrefix:            domain.TokenPrefixAgentCapability,
		TokenHint:              "test",
		TokenHash:              "hash-" + tokenID,
		OperatorID:             h.user.ID,
		AgentIdentityID:        &h.agent.ID,
		RepoID:                 &h.repo.ID,
		IntentID:               intentID,
		Scopes:                 []domain.Scope{domain.ScopeReadRepo, domain.ScopeWriteChanges},
		WritePathGlobs:         writeGlobs,
		DenyPathGlobs:          denyGlobs,
		AllowedBranches:        []string{},
		EgressPolicy:           domain.DefaultEgressPolicy(),
		MaxConcurrentSandboxes: 1,
		TaintState:             taint,
		ExpiresAt:              expiresAt,
		CreatedAt:              now,
	}
	if err := h.store.CreateToken(h.ctx, tok); err != nil {
		h.t.Fatalf("CreateToken: %v", err)
	}
	return &domain.TokenClaims{
		TokenID:         tokenID,
		TokenKind:       domain.TokenKindAgentCapability,
		OperatorID:      h.user.ID,
		AgentIdentityID: h.agent.ID,
		RepoID:          h.repo.ID,
		RepoSlug:        h.repo.Slug(),
		IntentID:        intentID,
		Scopes:          []string{string(domain.ScopeReadRepo), string(domain.ScopeWriteChanges)},
		PathGlobs:       writeGlobs,
		DenyPathGlobs:   denyGlobs,
		TaintState:      taint,
		ExpiresAt:       expiresAt,
	}
}

func (h *testHarness) bareGitDir() string {
	return filepath.Join(h.cfg.ReposDir(), h.repo.ID, "repo.git")
}

func (h *testHarness) jjDir() string {
	return filepath.Join(h.cfg.ReposDir(), h.repo.ID, "jj")
}

func runGitLocal(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Alice",
		"GIT_AUTHOR_EMAIL=alice@verset.local",
		"GIT_COMMITTER_NAME=Alice",
		"GIT_COMMITTER_EMAIL=alice@verset.local",
		"GIT_TERMINAL_PROMPT=0",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func cloneWorkDir(t *testing.T, bareDir string) string {
	t.Helper()
	work := filepath.Join(t.TempDir(), "work")
	cmd := exec.Command("git", "clone", bareDir, work)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git clone failed: %v\n%s", err, string(out))
	}
	runGitLocal(t, work, "config", "user.name", "Alice")
	runGitLocal(t, work, "config", "user.email", "alice@verset.local")
	return work
}

func writeWorkFile(t *testing.T, workDir, relPath, content string) {
	t.Helper()
	full := filepath.Join(workDir, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
}

func (h *testHarness) simulateDirectPush(workDir, refspec, refName string, oldOID string, claims *domain.TokenClaims, pushOpts map[string]string) (*jjengine.ImportResult, error) {
	h.t.Helper()
	// Push into bare repo without hooks interfering (test drives lease directly to test engine primitives cleanly).
	// Temporarily disable hook exec during raw `git push` by passing --no-verify? (Server hooks don't have --no-verify;
	// instead remove or bypass hook execution by setting VERSET_HOOK_BIN=/bin/true during git transport, then calling engine methods).
	cmd := exec.Command("git", "-C", workDir, "push", "origin", refspec)
	cmd.Env = append(os.Environ(), "VERSET_HOOK_BIN=/bin/true", "GIT_TERMINAL_PROMPT=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("git push %s: %w: %s", refspec, err, string(out))
	}
	newOID := runGitLocal(h.t, workDir, "rev-parse", "HEAD")

	lease, err := h.engine.BeginPushLease(h.ctx, jjengine.PushLeaseRequest{
		RepoID:          h.repo.ID,
		OperatorID:      h.user.ID,
		AgentIdentityID: &h.agent.ID,
		TokenClaims:     claims,
		PushOptions:     pushOpts,
	})
	if err != nil {
		return nil, err
	}
	updates := []jjengine.RefUpdate{{
		OldOID:  oldOID,
		NewOID:  newOID,
		RefName: refName,
	}}
	if err := h.engine.ValidatePushObjects(h.ctx, lease, updates); err != nil {
		_ = h.engine.AbortPushLease(h.ctx, lease.PushTxID)
		return nil, err
	}
	return h.engine.CommitPushLease(h.ctx, lease, updates)
}

func TestResolveBinariesAndVersionValidation(t *testing.T) {
	ctx := context.Background()

	// Fallback to $HOME/.local/bin/jj even if cfg.JJBin points to missing command name.
	cfg := config.DefaultConfig()
	cfg.JJBin = "verset-nonexistent-jj-name"
	bins, err := jjengine.ResolveBinaries(ctx, cfg)
	if err != nil {
		t.Fatalf("ResolveBinaries fallback failed: %v", err)
	}
	if bins.GitVersion == "" || bins.JJVersion == "" {
		t.Fatalf("expected non-empty versions, got %+v", bins)
	}

	// Reject unsupported jj version.
	fakeDir := t.TempDir()
	fakeJJ := filepath.Join(fakeDir, "jj")
	if err := os.WriteFile(fakeJJ, []byte("#!/bin/sh\necho 'jj 0.40.0'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	badCfg := config.DefaultConfig()
	badCfg.JJBin = fakeJJ
	if _, err := jjengine.ResolveBinaries(ctx, badCfg); !errors.Is(err, jjengine.ErrVersionUnsupported) {
		t.Fatalf("expected ErrVersionUnsupported for jj 0.40.0, got %v", err)
	}
}

func TestInitRepo_BareAndNonColocatedIsolation(t *testing.T) {
	h := newTestHarness(t)

	// Verify jj/ contains ONLY .jj (no checked-out files or .git).
	entries, err := os.ReadDir(h.jjDir())
	if err != nil {
		t.Fatalf("readdir jj: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != ".jj" {
		t.Fatalf("expected jj/ to contain only .jj, got %v", entries)
	}

	// Verify bare Git config settings.
	procRefs := runGitLocal(t, h.bareGitDir(), "config", "--get", "receive.procReceiveRefs")
	if procRefs != "refs/for/" {
		t.Fatalf("receive.procReceiveRefs = %q, want refs/for/", procRefs)
	}
	pruneExpire := runGitLocal(t, h.bareGitDir(), "config", "--get", "gc.pruneExpire")
	if pruneExpire != "90.days.ago" {
		t.Fatalf("gc.pruneExpire = %q, want 90.days.ago", pruneExpire)
	}

	// Verify hook scripts are installed and executable.
	for _, name := range []string{"pre-receive", "proc-receive", "post-receive"} {
		info, err := os.Stat(filepath.Join(h.bareGitDir(), "hooks", name))
		if err != nil {
			t.Fatalf("stat hook %s: %v", name, err)
		}
		if info.Mode()&0o111 == 0 {
			t.Fatalf("hook %s is not executable: %v", name, info.Mode())
		}
	}

	// Verify .repo.lock exists and repositories.jj_last_op_id was populated.
	if _, err := os.Stat(filepath.Join(h.cfg.ReposDir(), h.repo.ID, ".repo.lock")); err != nil {
		t.Fatalf("missing .repo.lock: %v", err)
	}
	if h.repo.JJLastOpID == nil || *h.repo.JJLastOpID == "" {
		t.Fatalf("expected non-empty JJLastOpID after InitRepo")
	}
}

func TestPushLease_StandardMultiCommit_AGit_ForcePush_And_JJHeader(t *testing.T) {
	h := newTestHarness(t)

	// 1. Human pushes initial commit to main.
	work := cloneWorkDir(t, h.bareGitDir())
	writeWorkFile(t, work, "README.md", "# Verset\n")
	runGitLocal(t, work, "add", ".")
	runGitLocal(t, work, "commit", "-m", "chore: init repo")
	resTrunk, err := h.simulateDirectPush(work, "HEAD:refs/heads/main", "refs/heads/main", jjengine.ZeroOID, nil, nil)
	if err != nil {
		t.Fatalf("trunk push failed: %v", err)
	}
	if len(resTrunk.Stacks) != 0 {
		t.Fatalf("trunk push should not create ChangeStack, got %d", len(resTrunk.Stacks))
	}
	mainSHA := runGitLocal(t, work, "rev-parse", "HEAD")

	// 2. Push 2-commit feature branch -> ChangeStack with 2 ordered Changes.
	runGitLocal(t, work, "checkout", "-b", "feat/stack")
	writeWorkFile(t, work, "src/one.go", "package src\nfunc One() int { return 1 }\n")
	runGitLocal(t, work, "add", ".")
	runGitLocal(t, work, "commit", "-m", "feat: first layer\n\nChange-Id: I1111111111111111111111111111111111111111")
	c1SHA := runGitLocal(t, work, "rev-parse", "HEAD")

	writeWorkFile(t, work, "src/two.go", "package src\nfunc Two() int { return 2 }\n")
	runGitLocal(t, work, "add", ".")
	runGitLocal(t, work, "commit", "-m", "feat: second layer\n\nChange-Id: I2222222222222222222222222222222222222222")
	c2SHA := runGitLocal(t, work, "rev-parse", "HEAD")

	resFeat, err := h.simulateDirectPush(work, "HEAD:refs/heads/feat/stack", "refs/heads/feat/stack", jjengine.ZeroOID, nil, nil)
	if err != nil {
		t.Fatalf("feature stack push failed: %v", err)
	}
	if len(resFeat.Stacks) != 1 || len(resFeat.Stacks[0].Changes) != 2 {
		t.Fatalf("expected 1 stack with 2 changes, got %+v", resFeat.Stacks)
	}
	st := resFeat.Stacks[0]
	ch1 := st.Changes[0]
	ch2 := st.Changes[1]
	if ch1.CurrentCommitSHA != c1SHA || ch2.CurrentCommitSHA != c2SHA {
		t.Fatalf("commit SHA mismatch: got (%s, %s), want (%s, %s)", ch1.CurrentCommitSHA, ch2.CurrentCommitSHA, c1SHA, c2SHA)
	}
	if ch2.ParentChangeID == nil || *ch2.ParentChangeID != ch1.ID {
		t.Fatalf("expected ch2 parent=%s, got %v", ch1.ID, ch2.ParentChangeID)
	}
	if !domain.ValidateJJChangeID(ch1.JJChangeID) || !domain.ValidateJJChangeID(ch2.JJChangeID) {
		t.Fatalf("invalid jj_change_id generated: %s, %s", ch1.JJChangeID, ch2.JJChangeID)
	}

	// 3. Force push amending C2 (retaining Change-Id trailer while changing title & content).
	writeWorkFile(t, work, "src/two.go", "package src\nfunc Two() int { return 22 }\n")
	runGitLocal(t, work, "add", ".")
	runGitLocal(t, work, "commit", "--amend", "-m", "feat: second layer amended\n\nChange-Id: I2222222222222222222222222222222222222222")
	c2AmendedSHA := runGitLocal(t, work, "rev-parse", "HEAD")

	cmdForce := exec.Command("git", "-C", work, "push", "--force", "origin", "HEAD:refs/heads/feat/stack")
	cmdForce.Env = append(os.Environ(), "VERSET_HOOK_BIN=/bin/true", "GIT_TERMINAL_PROMPT=0")
	if out, err := cmdForce.CombinedOutput(); err != nil {
		t.Fatalf("force push failed: %v\n%s", err, string(out))
	}
	lease2, err := h.engine.BeginPushLease(h.ctx, jjengine.PushLeaseRequest{RepoID: h.repo.ID, OperatorID: h.user.ID})
	if err != nil {
		t.Fatal(err)
	}
	updForce := []jjengine.RefUpdate{{OldOID: c2SHA, NewOID: c2AmendedSHA, RefName: "refs/heads/feat/stack"}}
	if err := h.engine.ValidatePushObjects(h.ctx, lease2, updForce); err != nil {
		t.Fatal(err)
	}
	resForce, err := h.engine.CommitPushLease(h.ctx, lease2, updForce)
	if err != nil {
		t.Fatalf("CommitPushLease force push: %v", err)
	}
	if len(resForce.Stacks[0].Changes) != 2 {
		t.Fatalf("expected 2 changes after amend, got %d", len(resForce.Stacks[0].Changes))
	}
	if resForce.Stacks[0].Changes[0].CurrentRevisionNo != 1 {
		t.Fatalf("unchanged ch1 should keep revision_no=1, got %d", resForce.Stacks[0].Changes[0].CurrentRevisionNo)
	}
	if resForce.Stacks[0].Changes[1].JJChangeID != ch2.JJChangeID || resForce.Stacks[0].Changes[1].CurrentRevisionNo != 2 {
		t.Fatalf("expected ch2 to preserve jj_change_id=%s and bump rev=2, got id=%s rev=%d",
			ch2.JJChangeID, resForce.Stacks[0].Changes[1].JJChangeID, resForce.Stacks[0].Changes[1].CurrentRevisionNo)
	}

	// 4. Force push shrinking 2 commits down to 1 commit -> dropped change archived out of active stack.
	runGitLocal(t, work, "reset", "--soft", c1SHA)
	writeWorkFile(t, work, "src/two.go", "package src\nfunc Two() int { return 99 }\n")
	runGitLocal(t, work, "add", ".")
	runGitLocal(t, work, "commit", "--amend", "-m", "feat: squashed single layer")
	squashedSHA := runGitLocal(t, work, "rev-parse", "HEAD")
	cmdForce2 := exec.Command("git", "-C", work, "push", "--force", "origin", "HEAD:refs/heads/feat/stack")
	cmdForce2.Env = append(os.Environ(), "VERSET_HOOK_BIN=/bin/true", "GIT_TERMINAL_PROMPT=0")
	if out, err := cmdForce2.CombinedOutput(); err != nil {
		t.Fatalf("force push 2 failed: %v\n%s", err, string(out))
	}
	lease3, _ := h.engine.BeginPushLease(h.ctx, jjengine.PushLeaseRequest{RepoID: h.repo.ID, OperatorID: h.user.ID})
	if _, err := h.engine.CommitPushLease(h.ctx, lease3, []jjengine.RefUpdate{{OldOID: c2AmendedSHA, NewOID: squashedSHA, RefName: "refs/heads/feat/stack"}}); err != nil {
		t.Fatalf("CommitPushLease shrink: %v", err)
	}
	activeChanges, err := h.store.ListChangesByStack(h.ctx, st.Stack.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(activeChanges) != 1 {
		t.Fatalf("expected 1 active change after shrink, got %d", len(activeChanges))
	}

	// 5. AGit-Flow virtual ref mapping (push object via temporary refspec without creating refs/heads/*).
	runGitLocal(t, work, "checkout", "-B", "agit-work", mainSHA)
	writeWorkFile(t, work, "src/agit.go", "package src\nfunc AGit() {}\n")
	runGitLocal(t, work, "add", ".")
	runGitLocal(t, work, "commit", "-m", "feat: agit change")
	agitSHA := runGitLocal(t, work, "rev-parse", "HEAD")
	// Stage object into bare repo via refs/verset/incoming-test (not refs/heads/*) as proc-receive does.
	cmdAGit := exec.Command("git", "-C", work, "push", "origin", "HEAD:refs/verset/incoming-test")
	cmdAGit.Env = append(os.Environ(), "VERSET_HOOK_BIN=/bin/true", "GIT_TERMINAL_PROMPT=0")
	if out, err := cmdAGit.CombinedOutput(); err != nil {
		t.Fatalf("git push staging object failed: %v\n%s", err, string(out))
	}
	intent := h.createApprovedIntent("agit auth")
	agentClaims := h.newAgentClaims(&intent.ID, []string{"src/**"}, domain.TaintClean)
	leaseAGit, err := h.engine.BeginPushLease(h.ctx, jjengine.PushLeaseRequest{
		RepoID:          h.repo.ID,
		OperatorID:      h.user.ID,
		AgentIdentityID: &h.agent.ID,
		TokenClaims:     agentClaims,
		PushOptions:     map[string]string{"title": "AGit Auth Stack"},
	})
	if err != nil {
		t.Fatal(err)
	}
	agitUpd := []jjengine.RefUpdate{{OldOID: jjengine.ZeroOID, NewOID: agitSHA, RefName: "refs/for/main/auth-fix"}}
	if err := h.engine.ValidatePushObjects(h.ctx, leaseAGit, agitUpd); err != nil {
		t.Fatalf("AGit ValidatePushObjects failed: %v", err)
	}
	resAGit, err := h.engine.CommitPushLease(h.ctx, leaseAGit, agitUpd)
	if err != nil {
		t.Fatalf("AGit CommitPushLease failed: %v", err)
	}
	if resAGit.Stacks[0].Stack.SourceKind != domain.StackSourceAGit {
		t.Fatalf("expected StackSourceAGit, got %s", resAGit.Stacks[0].Stack.SourceKind)
	}
	// Verify no refs/heads/_verset_import_* or refs/for/* polluted bare repo refs.
	refsOut := runGitLocal(t, h.bareGitDir(), "show-ref")
	if strings.Contains(refsOut, "_verset_import_") || strings.Contains(refsOut, "refs/for/") {
		t.Fatalf("unexpected temporary or refs/for branch leaked into repo.git:\n%s", refsOut)
	}

	// 6. Native jj client push preserving change-id Git commit header.
	clientJJ := filepath.Join(t.TempDir(), "client-jj")
	cmdCloneJJ := exec.Command("jj", "--no-pager", "--color=never", "git", "clone", h.bareGitDir(), clientJJ)
	cmdCloneJJ.Env = append(os.Environ(), "JJ_CONFIG=/dev/null", "XDG_CONFIG_HOME="+t.TempDir())
	if out, err := cmdCloneJJ.CombinedOutput(); err != nil {
		// Try $HOME/.local/bin/jj if PATH lacks jj
		bins, _ := jjengine.ResolveBinaries(h.ctx, h.cfg)
		cmdCloneJJ = exec.Command(bins.JJBin, "--no-pager", "--color=never", "git", "clone", h.bareGitDir(), clientJJ)
		cmdCloneJJ.Env = append(os.Environ(), "JJ_CONFIG=/dev/null", "XDG_CONFIG_HOME="+t.TempDir())
		if out2, err2 := cmdCloneJJ.CombinedOutput(); err2 != nil {
			t.Fatalf("jj git clone failed: %v / %v\n%s\n%s", err, err2, string(out), string(out2))
		}
	}
	bins, _ := jjengine.ResolveBinaries(h.ctx, h.cfg)
	jjClientEnv := append(os.Environ(), "JJ_CONFIG=/dev/null", "XDG_CONFIG_HOME="+t.TempDir())
	runClientJJ := func(args ...string) string {
		c := exec.Command(bins.JJBin, append([]string{"-R", clientJJ, "--no-pager", "--color=never", "--config", "user.name=Alice", "--config", "user.email=alice@verset.local"}, args...)...)
		c.Env = jjClientEnv
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("client jj %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	runClientJJ("new", "main")
	writeWorkFile(t, clientJJ, "src/jj_native.go", "package src\nfunc JJ() {}\n")
	runClientJJ("status")
	runClientJJ("describe", "-m", "feat: native jj change")
	nativeChangeID := runClientJJ("log", "-r", "@", "--no-graph", "-T", "change_id")
	runClientJJ("bookmark", "create", "feat/jj-native", "-r", "@")
	runClientJJ("git", "export")
	// Push client git branch into bare repo.
	cmdPushClient := exec.Command("git", "-C", clientJJ+"/.jj/repo/store/git", "push", h.bareGitDir(), "refs/heads/feat/jj-native:refs/heads/feat/jj-native")
	if _, err := cmdPushClient.CombinedOutput(); err != nil {
		// In colocated client clone, .git is at clientJJ/.git
		cmdPushClient = exec.Command("git", "-C", clientJJ, "push", "origin", "feat/jj-native")
		cmdPushClient.Env = append(os.Environ(), "VERSET_HOOK_BIN=/bin/true", "GIT_TERMINAL_PROMPT=0")
		if out, err2 := cmdPushClient.CombinedOutput(); err2 != nil {
			t.Fatalf("push client jj branch failed: %v\n%s", err2, string(out))
		}
	}
	jjBranchSHA := runGitLocal(t, h.bareGitDir(), "rev-parse", "refs/heads/feat/jj-native")
	leaseJJ, _ := h.engine.BeginPushLease(h.ctx, jjengine.PushLeaseRequest{RepoID: h.repo.ID, OperatorID: h.user.ID})
	resJJ, err := h.engine.CommitPushLease(h.ctx, leaseJJ, []jjengine.RefUpdate{{
		OldOID:  jjengine.ZeroOID,
		NewOID:  jjBranchSHA,
		RefName: "refs/heads/feat/jj-native",
	}})
	if err != nil {
		t.Fatalf("CommitPushLease native jj failed: %v", err)
	}
	if resJJ.Stacks[0].Stack.SourceKind != domain.StackSourceJJSync {
		t.Fatalf("expected StackSourceJJSync, got %s", resJJ.Stacks[0].Stack.SourceKind)
	}
	if resJJ.Stacks[0].Changes[0].JJChangeID != nativeChangeID {
		t.Fatalf("expected server to preserve native jj change_id=%s, got %s", nativeChangeID, resJJ.Stacks[0].Changes[0].JJChangeID)
	}
}

func TestValidatePushObjects_QuarantineSecurity_HistorySmuggling_And_SymlinkEscape(t *testing.T) {
	h := newTestHarness(t)
	intent := h.createApprovedIntent("auth work")

	// Seed main branch first.
	work := cloneWorkDir(t, h.bareGitDir())
	writeWorkFile(t, work, "README.md", "base\n")
	runGitLocal(t, work, "add", ".")
	runGitLocal(t, work, "commit", "-m", "init")
	if _, err := h.simulateDirectPush(work, "HEAD:refs/heads/main", "refs/heads/main", jjengine.ZeroOID, nil, nil); err != nil {
		t.Fatal(err)
	}

	// Prepare a clean agent token scoped only to internal/auth/**.
	cleanClaims := h.newAgentClaims(&intent.ID, []string{"internal/auth/**"}, domain.TaintClean)

	// 1. Agent cannot push directly to protected trunk `refs/heads/main`.
	lease1, err := h.engine.BeginPushLease(h.ctx, jjengine.PushLeaseRequest{
		RepoID:          h.repo.ID,
		OperatorID:      h.user.ID,
		AgentIdentityID: &h.agent.ID,
		TokenClaims:     cleanClaims,
	})
	if err != nil {
		t.Fatal(err)
	}
	err = h.engine.ValidatePushObjects(h.ctx, lease1, []jjengine.RefUpdate{{
		OldOID:  runGitLocal(t, work, "rev-parse", "HEAD"),
		NewOID:  runGitLocal(t, work, "rev-parse", "HEAD"),
		RefName: "refs/heads/main",
	}})
	_ = h.engine.AbortPushLease(h.ctx, lease1.PushTxID)
	if !errors.Is(err, jjengine.ErrBranchProtected) {
		t.Fatalf("expected ErrBranchProtected when agent pushes main, got %v", err)
	}

	// 2. History Smuggling inside GIT_QUARANTINE_PATH:
	// Commit 1 touches allowed `internal/auth/a.go`,
	// Commit 2 modifies forbidden `.verset/policy.yaml`,
	// Commit 3 deletes `.verset/policy.yaml` so net diff of tip appears clean!
	runGitLocal(t, work, "checkout", "-b", "feat/smuggle")
	writeWorkFile(t, work, "internal/auth/a.go", "package auth\n")
	runGitLocal(t, work, "add", ".")
	runGitLocal(t, work, "commit", "-m", "c1: allowed")

	writeWorkFile(t, work, ".verset/policy.yaml", "bypass: true\n")
	runGitLocal(t, work, "add", ".")
	runGitLocal(t, work, "commit", "-m", "c2: smuggled forbidden edit")

	if err := os.Remove(filepath.Join(work, ".verset", "policy.yaml")); err != nil {
		t.Fatal(err)
	}
	runGitLocal(t, work, "add", "-A")
	runGitLocal(t, work, "commit", "-m", "c3: cover tracks")
	smuggleTip := runGitLocal(t, work, "rev-parse", "HEAD")

	// Export pack from work into a standalone quarantine dir inside repo.git/objects/incoming-test.
	quarantineDir := filepath.Join(h.bareGitDir(), "objects", "incoming-test")
	if err := os.MkdirAll(filepath.Join(quarantineDir, "pack"), 0o755); err != nil {
		t.Fatal(err)
	}
	packBase := filepath.Join(quarantineDir, "pack", "smuggle")
	revInput := runGitLocal(t, work, "rev-list", "--objects", "main..HEAD")
	packCmd := exec.Command("git", "-C", work, "pack-objects", packBase)
	packCmd.Stdin = strings.NewReader(revInput + "\n")
	if out, err := packCmd.CombinedOutput(); err != nil {
		t.Fatalf("git pack-objects failed: %v\n%s", err, string(out))
	}

	lease2, err := h.engine.BeginPushLease(h.ctx, jjengine.PushLeaseRequest{
		RepoID:          h.repo.ID,
		OperatorID:      h.user.ID,
		AgentIdentityID: &h.agent.ID,
		TokenClaims:     cleanClaims,
		QuarantineDir:   quarantineDir,
		AlternateDirs:   filepath.Join(h.bareGitDir(), "objects"),
	})
	if err != nil {
		t.Fatal(err)
	}
	err = h.engine.ValidatePushObjects(h.ctx, lease2, []jjengine.RefUpdate{{
		OldOID:  jjengine.ZeroOID,
		NewOID:  smuggleTip,
		RefName: "refs/heads/feat/smuggle",
	}})
	_ = h.engine.AbortPushLease(h.ctx, lease2.PushTxID)
	if !errors.Is(err, domain.ErrPathDenied) {
		t.Fatalf("expected ErrPathDenied for history smuggling in quarantine, got %v", err)
	}

	// 3. Symlink Escape (120000 mode) inside quarantined commit.
	runGitLocal(t, work, "checkout", "-B", "feat/symlink", "main")
	if err := os.MkdirAll(filepath.Join(work, "internal", "auth"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../../../etc/passwd", filepath.Join(work, "internal", "auth", "escape")); err != nil {
		t.Fatal(err)
	}
	runGitLocal(t, work, "add", ".")
	runGitLocal(t, work, "commit", "-m", "c1: escaping symlink")
	symTip := runGitLocal(t, work, "rev-parse", "HEAD")

	qSym := filepath.Join(h.bareGitDir(), "objects", "incoming-sym")
	_ = os.MkdirAll(filepath.Join(qSym, "pack"), 0o755)
	symObjs := runGitLocal(t, work, "rev-list", "--objects", "main..HEAD")
	packSym := exec.Command("git", "-C", work, "pack-objects", filepath.Join(qSym, "pack", "sym"))
	packSym.Stdin = strings.NewReader(symObjs + "\n")
	if out, err := packSym.CombinedOutput(); err != nil {
		t.Fatalf("pack sym failed: %v\n%s", err, string(out))
	}

	lease3, _ := h.engine.BeginPushLease(h.ctx, jjengine.PushLeaseRequest{
		RepoID:          h.repo.ID,
		OperatorID:      h.user.ID,
		AgentIdentityID: &h.agent.ID,
		TokenClaims:     cleanClaims,
		QuarantineDir:   qSym,
		AlternateDirs:   filepath.Join(h.bareGitDir(), "objects"),
	})
	err = h.engine.ValidatePushObjects(h.ctx, lease3, []jjengine.RefUpdate{{
		OldOID:  jjengine.ZeroOID,
		NewOID:  symTip,
		RefName: "refs/heads/feat/symlink",
	}})
	_ = h.engine.AbortPushLease(h.ctx, lease3.PushTxID)
	if !errors.Is(err, jjengine.ErrSymlinkEscape) {
		t.Fatalf("expected ErrSymlinkEscape, got %v", err)
	}

	// Verify audit_events captured the security denials.
	events, _, err := h.store.ListAuditEventsByRepo(h.ctx, h.repo.ID, "", 50)
	if err != nil {
		t.Fatal(err)
	}
	var seenPathDeny, seenSymlinkDeny bool
	for _, ev := range events {
		if ev.EventType == "vcs.push_path_scope_denied" {
			seenPathDeny = true
		}
		if ev.EventType == "vcs.symlink_escape_denied" {
			seenSymlinkDeny = true
		}
	}
	if !seenPathDeny || !seenSymlinkDeny {
		t.Fatalf("expected audit events for smuggling (%v) and symlink (%v)", seenPathDeny, seenSymlinkDeny)
	}
}

func TestApplyPatch_PathA_PathB_CascadeRebase_And_FirstClassConflict(t *testing.T) {
	h := newTestHarness(t)
	intent := h.createApprovedIntent("build auth")
	claims := h.newAgentClaims(&intent.ID, []string{"src/**"}, domain.TaintClean)

	// Path B: Create C1 on empty repo trunk.
	r1, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:          h.repo.ID,
		IntentID:        &intent.ID,
		Title:           "feat: add shared.go",
		Description:     "initial file",
		PatchMode:       "file_ops",
		FileOps:         []jjengine.FileOp{{Op: "upsert", Path: "src/shared.go", Content: "package src\nconst V = 1\n"}},
		Claims:          claims,
		OperatorID:      h.user.ID,
		AgentIdentityID: &h.agent.ID,
	})
	if err != nil {
		t.Fatalf("ApplyPatch C1 failed: %v", err)
	}
	if r1.RevisionNo != 1 || r1.ConflictState != domain.ConflictClean {
		t.Fatalf("unexpected r1: %+v", r1)
	}

	// Path B: Append C2 on top of C1 touching the same file `src/shared.go` and a second file `src/b.go`.
	r2, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:           h.repo.ID,
		IntentID:         &intent.ID,
		StackID:          &r1.StackID,
		ParentJJChangeID: &r1.JJChangeID,
		Title:            "feat: extend shared and add b",
		PatchMode:        "file_ops",
		FileOps: []jjengine.FileOp{
			{Op: "upsert", Path: "src/shared.go", Content: "package src\nconst V = 1\nconst W = 2\n"},
			{Op: "upsert", Path: "src/b.go", Content: "package src\nfunc B() {}\n"},
		},
		Claims:          claims,
		OperatorID:      h.user.ID,
		AgentIdentityID: &h.agent.ID,
	})
	if err != nil {
		t.Fatalf("ApplyPatch C2 failed: %v", err)
	}

	// Path B middle insertion between C1 and C2 (using InsertAfterJJChangeID = C1).
	rMid, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:                h.repo.ID,
		IntentID:              &intent.ID,
		StackID:               &r1.StackID,
		InsertAfterJJChangeID: &r1.JJChangeID,
		Title:                 "feat: middle layer",
		PatchMode:             "file_ops",
		FileOps:               []jjengine.FileOp{{Op: "upsert", Path: "src/mid.go", Content: "package src\nfunc Mid() {}\n"}},
		Claims:                claims,
		OperatorID:            h.user.ID,
		AgentIdentityID:       &h.agent.ID,
	})
	if err != nil {
		t.Fatalf("ApplyPatch middle insert failed: %v", err)
	}
	if len(rMid.RebasedDescendantChangeIDs) != 1 || rMid.RebasedDescendantChangeIDs[0] != r2.JJChangeID {
		t.Fatalf("expected C2 (%s) rebased after middle insert, got %v", r2.JJChangeID, rMid.RebasedDescendantChangeIDs)
	}
	ordered, err := h.store.ListChangesByStack(h.ctx, r1.StackID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ordered) != 3 || ordered[0].JJChangeID != r1.JJChangeID || ordered[1].JJChangeID != rMid.JJChangeID || ordered[2].JJChangeID != r2.JJChangeID {
		t.Fatalf("unexpected stack order after middle insert: %+v", ordered)
	}

	// Optimistic lock mismatch check on C1.
	badRev := "00000000-0000-7000-8000-000000000000"
	_, err = h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:                 h.repo.ID,
		StackID:                &r1.StackID,
		TargetJJChangeID:       &r1.JJChangeID,
		ExpectedBaseRevisionID: &badRev,
		PatchMode:              "file_ops",
		FileOps:                []jjengine.FileOp{{Op: "upsert", Path: "src/a.go", Content: "x"}},
		Claims:                 claims,
		OperatorID:             h.user.ID,
		AgentIdentityID:        &h.agent.ID,
	})
	if !errors.Is(err, jjengine.ErrRevisionConflict) {
		t.Fatalf("expected ErrRevisionConflict, got %v", err)
	}

	// Path A: Edit C1 in a way that conflicts with C2 on `src/shared.go` -> C2 becomes conflicted while C1 remains clean!
	diffPatch := `diff --git a/src/shared.go b/src/shared.go
--- a/src/shared.go
+++ b/src/shared.go
@@ -1,2 +1,2 @@
 package src
-const V = 1
+const V = 999
`
	r1ConflictTrigger, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:           h.repo.ID,
		StackID:          &r1.StackID,
		TargetJJChangeID: &r1.JJChangeID,
		Title:            "feat: update shared V=999",
		PatchMode:        "unified_diff",
		UnifiedDiff:      diffPatch,
		Claims:           claims,
		OperatorID:       h.user.ID,
		AgentIdentityID:  &h.agent.ID,
	})
	if err != nil {
		t.Fatalf("ApplyPatch Path A conflict trigger failed: %v", err)
	}
	if r1ConflictTrigger.RevisionNo != 2 || r1ConflictTrigger.ConflictState != domain.ConflictClean {
		t.Fatalf("expected C1 rev=2 clean, got %+v", r1ConflictTrigger)
	}
	c2After, err := h.store.GetChangeByJJID(h.ctx, h.repo.ID, r2.JJChangeID)
	if err != nil {
		t.Fatal(err)
	}
	if c2After.ConflictState != domain.ConflictConflicted || len(c2After.ConflictPaths) == 0 || c2After.ConflictPaths[0] != "src/shared.go" {
		t.Fatalf("expected C2 conflicted on src/shared.go, got state=%s paths=%v", c2After.ConflictState, c2After.ConflictPaths)
	}
	// Clean prefix export ref should point to rMid (clean), NOT C2 (conflicted)!
	cMidAfter, _ := h.store.GetChangeByJJID(h.ctx, h.repo.ID, rMid.JJChangeID)
	stackRefSHA := runGitLocal(t, h.bareGitDir(), "rev-parse", "refs/verset/stacks/"+r1.StackID)
	if stackRefSHA != cMidAfter.CurrentCommitSHA {
		t.Fatalf("expected clean-prefix stack ref=%s, got %s", cMidAfter.CurrentCommitSHA, stackRefSHA)
	}

	// Resolve conflict in C2 via Path A file_ops -> C2 returns to clean and export tip advances to C2!
	r2Resolved, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:           h.repo.ID,
		StackID:          &r1.StackID,
		TargetJJChangeID: &r2.JJChangeID,
		PatchMode:        "file_ops",
		FileOps: []jjengine.FileOp{
			{Op: "upsert", Path: "src/shared.go", Content: "package src\nconst V = 999\nconst W = 2\n"},
		},
		Claims:          claims,
		OperatorID:      h.user.ID,
		AgentIdentityID: &h.agent.ID,
	})
	if err != nil {
		t.Fatalf("ApplyPatch resolve conflict failed: %v", err)
	}
	if r2Resolved.ConflictState != domain.ConflictClean {
		t.Fatalf("expected resolved C2 clean, got %+v", r2Resolved)
	}
	stackRefAfterResolve := runGitLocal(t, h.bareGitDir(), "rev-parse", "refs/verset/stacks/"+r1.StackID)
	if stackRefAfterResolve != r2Resolved.CommitSHA {
		t.Fatalf("expected stack ref advanced to resolved C2=%s, got %s", r2Resolved.CommitSHA, stackRefAfterResolve)
	}
}

func TestMergeStack_Success_And_ConflictRollback(t *testing.T) {
	h := newTestHarness(t)

	// Seed main branch with README.md and src/conflict.go.
	work := cloneWorkDir(t, h.bareGitDir())
	writeWorkFile(t, work, "README.md", "v1\n")
	writeWorkFile(t, work, "src/conflict.go", "package src\nconst X = 1\n")
	runGitLocal(t, work, "add", ".")
	runGitLocal(t, work, "commit", "-m", "init")
	if _, err := h.simulateDirectPush(work, "HEAD:refs/heads/main", "refs/heads/main", jjengine.ZeroOID, nil, nil); err != nil {
		t.Fatal(err)
	}
	baseMain := runGitLocal(t, work, "rev-parse", "HEAD")

	intent := h.createApprovedIntent("merge test")
	claims := h.newAgentClaims(&intent.ID, []string{"src/**"}, domain.TaintClean)

	// Create ChangeStack with 1 clean change modifying src/conflict.go.
	patchRes, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:          h.repo.ID,
		IntentID:        &intent.ID,
		Title:           "feat: change X=2",
		PatchMode:       "file_ops",
		FileOps:         []jjengine.FileOp{{Op: "upsert", Path: "src/conflict.go", Content: "package src\nconst X = 2\n"}},
		Claims:          claims,
		OperatorID:      h.user.ID,
		AgentIdentityID: &h.agent.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Must fail MergeGate before human approval & verification.
	_, err = h.engine.MergeStack(h.ctx, jjengine.MergeStackRequest{
		RepoID:         h.repo.ID,
		StackID:        patchRes.StackID,
		MergedByUserID: h.user.ID,
	})
	if !errors.Is(err, jjengine.ErrMergeGateFailed) {
		t.Fatalf("expected ErrMergeGateFailed before approval/verify, got %v", err)
	}

	// Approve change + attach passed VerificationBundle.
	now := domain.NowUTC()
	if err := h.store.SubmitReviewDecision(h.ctx, &domain.ReviewDecision{
		ID:               domain.MustNewID(),
		RepoID:           h.repo.ID,
		ChangeID:         patchRes.ChangeID,
		ChangeRevisionID: patchRes.RevisionID,
		ReviewerUserID:   h.user.ID,
		Decision:         domain.ReviewDecisionApproved,
		ApprovedTreeSHA:  patchRes.TreeSHA,
		Body:             "LGTM",
		CreatedAt:        now,
		UpdatedAt:        now,
	}, domain.ReviewApproved); err != nil {
		t.Fatal(err)
	}
	if err := h.store.CreateVerificationBundle(h.ctx, &domain.VerificationBundle{
		ID:                domain.MustNewID(),
		RepoID:            h.repo.ID,
		StackID:           patchRes.StackID,
		ChangeID:          patchRes.ChangeID,
		ChangeRevisionID:  patchRes.RevisionID,
		IntentID:          &intent.ID,
		CommitSHA:         patchRes.CommitSHA,
		TreeSHA:           patchRes.TreeSHA,
		RunnerKind:        domain.RunnerRootlessContainer,
		Status:            domain.VerificationPassed,
		EnvironmentDigest: "oci://local",
		NetworkPolicy:     domain.NetworkPolicyNone,
		Command:           []string{"go", "test", "./..."},
		FlakyTests:        []string{},
		SASTSummaryJSON:   "{}",
		Artifacts:         []domain.VerificationArtifact{},
		AttestationFormat: domain.AttestationNone,
		CreatedAt:         now,
		UpdatedAt:         now,
	}); err != nil {
		t.Fatal(err)
	}

	// Advance trunk on the SAME file `src/conflict.go` so MergeStack triggers a rebase conflict and rolls back!
	writeWorkFile(t, work, "src/conflict.go", "package src\nconst X = 99\n")
	runGitLocal(t, work, "add", ".")
	runGitLocal(t, work, "commit", "-m", "main: conflicting X=99")
	if _, err := h.simulateDirectPush(work, "HEAD:refs/heads/main", "refs/heads/main", baseMain, nil, nil); err != nil {
		t.Fatal(err)
	}
	mainConflictedSHA := runGitLocal(t, work, "rev-parse", "HEAD")

	_, err = h.engine.MergeStack(h.ctx, jjengine.MergeStackRequest{
		RepoID:         h.repo.ID,
		StackID:        patchRes.StackID,
		MergedByUserID: h.user.ID,
	})
	if !errors.Is(err, jjengine.ErrMergeConflict) {
		t.Fatalf("expected ErrMergeConflict on trunk conflict, got %v", err)
	}
	// Stack must be atomically restored back to open and main unchanged.
	stAfterConflict, _ := h.store.GetStackByID(h.ctx, patchRes.StackID)
	if stAfterConflict.Status != domain.StackOpen {
		t.Fatalf("expected stack reverted to open after merge conflict, got %s", stAfterConflict.Status)
	}
	if curMain := runGitLocal(t, h.bareGitDir(), "rev-parse", "refs/heads/main"); curMain != mainConflictedSHA {
		t.Fatalf("main branch mutated despite merge conflict: got %s want %s", curMain, mainConflictedSHA)
	}

	// Now create a non-conflicting stack modifying `src/clean.go`, approve + verify, and merge cleanly!
	intent2 := h.createApprovedIntent("clean merge")
	claims2 := h.newAgentClaims(&intent2.ID, []string{"src/**"}, domain.TaintClean)
	cleanPatch, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:          h.repo.ID,
		IntentID:        &intent2.ID,
		Title:           "feat: add clean.go",
		PatchMode:       "file_ops",
		FileOps:         []jjengine.FileOp{{Op: "upsert", Path: "src/clean.go", Content: "package src\nfunc Clean() {}\n"}},
		Claims:          claims2,
		OperatorID:      h.user.ID,
		AgentIdentityID: &h.agent.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.store.SubmitReviewDecision(h.ctx, &domain.ReviewDecision{
		ID:               domain.MustNewID(),
		RepoID:           h.repo.ID,
		ChangeID:         cleanPatch.ChangeID,
		ChangeRevisionID: cleanPatch.RevisionID,
		ReviewerUserID:   h.user.ID,
		Decision:         domain.ReviewDecisionApproved,
		ApprovedTreeSHA:  cleanPatch.TreeSHA,
		Body:             "Ship it",
		CreatedAt:        now,
		UpdatedAt:        now,
	}, domain.ReviewApproved); err != nil {
		t.Fatal(err)
	}
	if err := h.store.CreateVerificationBundle(h.ctx, &domain.VerificationBundle{
		ID:                domain.MustNewID(),
		RepoID:            h.repo.ID,
		StackID:           cleanPatch.StackID,
		ChangeID:          cleanPatch.ChangeID,
		ChangeRevisionID:  cleanPatch.RevisionID,
		IntentID:          &intent2.ID,
		CommitSHA:         cleanPatch.CommitSHA,
		TreeSHA:           cleanPatch.TreeSHA,
		RunnerKind:        domain.RunnerRootlessContainer,
		Status:            domain.VerificationPassed,
		EnvironmentDigest: "oci://local",
		NetworkPolicy:     domain.NetworkPolicyNone,
		Command:           []string{"go", "test", "./..."},
		FlakyTests:        []string{},
		SASTSummaryJSON:   "{}",
		Artifacts:         []domain.VerificationArtifact{},
		AttestationFormat: domain.AttestationNone,
		CreatedAt:         now,
		UpdatedAt:         now,
	}); err != nil {
		t.Fatal(err)
	}

	merged, err := h.engine.MergeStack(h.ctx, jjengine.MergeStackRequest{
		RepoID:         h.repo.ID,
		StackID:        cleanPatch.StackID,
		MergedByUserID: h.user.ID,
	})
	if err != nil {
		t.Fatalf("MergeStack clean failed: %v", err)
	}
	if merged.MergeCommitSHA == "" {
		t.Fatalf("expected non-empty MergeCommitSHA")
	}
	stMerged, _ := h.store.GetStackByID(h.ctx, cleanPatch.StackID)
	if stMerged.Status != domain.StackMerged {
		t.Fatalf("expected merged status, got %s", stMerged.Status)
	}
	intentAfter, _ := h.store.GetIntentByID(h.ctx, intent2.ID)
	if intentAfter.Status != domain.IntentCompleted {
		t.Fatalf("expected intent2 completed, got %s", intentAfter.Status)
	}
	if head := runGitLocal(t, h.bareGitDir(), "rev-parse", "refs/heads/main"); head != merged.MergeCommitSHA {
		t.Fatalf("refs/heads/main = %s, want %s", head, merged.MergeCommitSHA)
	}
}

func TestGetDiff_Truncation_And_ExportTreeSnapshot(t *testing.T) {
	h := newTestHarness(t)
	work := cloneWorkDir(t, h.bareGitDir())
	writeWorkFile(t, work, "small.txt", "hello\n")
	runGitLocal(t, work, "add", ".")
	runGitLocal(t, work, "commit", "-m", "base")
	baseSHA := runGitLocal(t, work, "rev-parse", "HEAD")

	// Add a > 600 KiB file to verify 512 KiB per-file diff truncation.
	large := strings.Repeat("0123456789abcdef0123456789abcdef\n", 20000)
	writeWorkFile(t, work, "big.txt", large)
	runGitLocal(t, work, "add", ".")
	runGitLocal(t, work, "commit", "-m", "big file")
	headSHA := runGitLocal(t, work, "rev-parse", "HEAD")

	if _, err := h.simulateDirectPush(work, "HEAD:refs/heads/main", "refs/heads/main", jjengine.ZeroOID, nil, nil); err != nil {
		t.Fatal(err)
	}

	diffRes, err := h.engine.GetDiff(h.ctx, h.repo.ID, baseSHA, headSHA)
	if err != nil {
		t.Fatalf("GetDiff: %v", err)
	}
	if len(diffRes.Files) != 1 || !diffRes.Files[0].Truncated || len(diffRes.Files[0].UnifiedDiff) != jjengine.MaxFileDiffBytes {
		t.Fatalf("expected truncated 512 KiB diff, got files=%d truncated=%v len=%d",
			len(diffRes.Files), len(diffRes.Files) > 0 && diffRes.Files[0].Truncated, len(diffRes.Files[0].UnifiedDiff))
	}

	treeSHA := runGitLocal(t, h.bareGitDir(), "rev-parse", headSHA+"^{tree}")
	snapDir := filepath.Join(t.TempDir(), "sandbox-src")
	if err := h.engine.ExportTreeSnapshot(h.ctx, h.repo.ID, treeSHA, snapDir); err != nil {
		t.Fatalf("ExportTreeSnapshot: %v", err)
	}
	if _, err := os.Stat(filepath.Join(snapDir, "big.txt")); err != nil {
		t.Fatalf("expected big.txt in snapshot: %v", err)
	}
	if _, err := os.Stat(filepath.Join(snapDir, ".git")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf(".git must never exist in exported snapshot")
	}
	if _, err := os.Stat(filepath.Join(snapDir, ".jj")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf(".jj must never exist in exported snapshot")
	}
}

func TestImportMirrorRefs_SafeFastForward_Diverged_And_RebaseStatus(t *testing.T) {
	h := newTestHarness(t)

	// Setup upstream bare repo and push initial commit to both.
	upBare := filepath.Join(t.TempDir(), "upstream.git")
	cmdInit := exec.Command("git", "init", "--bare", "--initial-branch=main", upBare)
	if out, err := cmdInit.CombinedOutput(); err != nil {
		t.Fatalf("init upstream: %v\n%s", err, string(out))
	}
	upWork := cloneWorkDir(t, upBare)
	writeWorkFile(t, upWork, "README.md", "upstream v1\n")
	runGitLocal(t, upWork, "add", ".")
	runGitLocal(t, upWork, "commit", "-m", "upstream v1")
	runGitLocal(t, upWork, "push", "origin", "main")
	v1SHA := runGitLocal(t, upWork, "rev-parse", "HEAD")

	// Fetch upstream into isolated namespace refs/mirrors/upstream/heads/main and fast-forward.
	runGitLocal(t, h.bareGitDir(), "fetch", upBare, "+refs/heads/*:refs/mirrors/upstream/heads/*")
	m1, err := h.engine.ImportMirrorRefs(h.ctx, jjengine.MirrorImportRequest{RepoID: h.repo.ID})
	if err != nil || !m1.Updated || m1.NewHeadSHA != v1SHA {
		t.Fatalf("expected initial mirror fast-forward to %s, got res=%+v err=%v", v1SHA, m1, err)
	}

	// Open a local ChangeStack based on v1.
	intent := h.createApprovedIntent("local work")
	claims := h.newAgentClaims(&intent.ID, []string{"src/**"}, domain.TaintClean)
	stackRes, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:          h.repo.ID,
		IntentID:        &intent.ID,
		Title:           "feat: local stack",
		PatchMode:       "file_ops",
		FileOps:         []jjengine.FileOp{{Op: "upsert", Path: "src/local.go", Content: "package src\n"}},
		Claims:          claims,
		OperatorID:      h.user.ID,
		AgentIdentityID: &h.agent.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Upstream advances to v2.
	writeWorkFile(t, upWork, "README.md", "upstream v2\n")
	runGitLocal(t, upWork, "add", ".")
	runGitLocal(t, upWork, "commit", "-m", "upstream v2")
	runGitLocal(t, upWork, "push", "origin", "main")
	v2SHA := runGitLocal(t, upWork, "rev-parse", "HEAD")

	runGitLocal(t, h.bareGitDir(), "fetch", upBare, "+refs/heads/*:refs/mirrors/upstream/heads/*")
	m2, err := h.engine.ImportMirrorRefs(h.ctx, jjengine.MirrorImportRequest{RepoID: h.repo.ID})
	if err != nil || !m2.Updated || m2.NewHeadSHA != v2SHA {
		t.Fatalf("mirror fast-forward v2 failed: res=%+v err=%v", m2, err)
	}
	if len(m2.AffectedStacks) != 1 || !m2.AffectedStacks[0].NeedsRebase || m2.AffectedStacks[0].BehindTrunkCount != 1 {
		t.Fatalf("expected open stack marked needs_rebase=true behind=1, got %+v", m2.AffectedStacks)
	}
	// Open stack must NOT have been silently mutated.
	stCheck, _ := h.store.GetStackByID(h.ctx, stackRes.StackID)
	if stCheck.BaseCommitSHA != v1SHA {
		t.Fatalf("open stack base must remain %s (never silently rebased), got %s", v1SHA, stCheck.BaseCommitSHA)
	}

	// Simulate diverged upstream (force-push reset upstream back to v1 + divergent commit).
	runGitLocal(t, upWork, "reset", "--hard", v1SHA)
	writeWorkFile(t, upWork, "DIVERGE.txt", "diverged\n")
	runGitLocal(t, upWork, "add", ".")
	runGitLocal(t, upWork, "commit", "-m", "diverged upstream")
	cmdForceUp := exec.Command("git", "-C", upWork, "push", "--force", "origin", "main")
	if out, err := cmdForceUp.CombinedOutput(); err != nil {
		t.Fatalf("force push upstream: %v\n%s", err, string(out))
	}
	runGitLocal(t, h.bareGitDir(), "fetch", upBare, "+refs/heads/*:refs/mirrors/upstream/heads/*")
	mDiv, err := h.engine.ImportMirrorRefs(h.ctx, jjengine.MirrorImportRequest{RepoID: h.repo.ID})
	if !errors.Is(err, jjengine.ErrMirrorDiverged) || mDiv == nil || !mDiv.Diverged {
		t.Fatalf("expected ErrMirrorDiverged, got res=%+v err=%v", mDiv, err)
	}
	// Local main must stay safely at v2SHA.
	if curMain := runGitLocal(t, h.bareGitDir(), "rev-parse", "refs/heads/main"); curMain != v2SHA {
		t.Fatalf("local main overwritten on diverged mirror: got %s want %s", curMain, v2SHA)
	}
	repoAfterDiv, _ := h.store.GetRepositoryByID(h.ctx, h.repo.ID)
	if repoAfterDiv.MirrorLastStatus != domain.MirrorSyncFailed {
		t.Fatalf("expected mirror_last_status=failed, got %s", repoAfterDiv.MirrorLastStatus)
	}
}

func TestReconcileOnStartup_CrashRecovery(t *testing.T) {
	h := newTestHarness(t)

	// Seed main and create an open stack.
	work := cloneWorkDir(t, h.bareGitDir())
	writeWorkFile(t, work, "README.md", "v1\n")
	runGitLocal(t, work, "add", ".")
	runGitLocal(t, work, "commit", "-m", "init")
	if _, err := h.simulateDirectPush(work, "HEAD:refs/heads/main", "refs/heads/main", jjengine.ZeroOID, nil, nil); err != nil {
		t.Fatal(err)
	}
	mainSHA := runGitLocal(t, work, "rev-parse", "HEAD")

	intent := h.createApprovedIntent("crash recovery")
	claims := h.newAgentClaims(&intent.ID, []string{"src/**"}, domain.TaintClean)
	patchRes, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:          h.repo.ID,
		IntentID:        &intent.ID,
		Title:           "feat: pre-crash",
		PatchMode:       "file_ops",
		FileOps:         []jjengine.FileOp{{Op: "upsert", Path: "src/ok.go", Content: "package src\n"}},
		Claims:          claims,
		OperatorID:      h.user.ID,
		AgentIdentityID: &h.agent.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	repoBefore, _ := h.store.GetRepositoryByID(h.ctx, h.repo.ID)
	preOpID := *repoBefore.JJLastOpID

	// Simulate an interrupted stack_merge crash:
	// 1) Set stack status='merging' in SQLite (before final merged commit),
	// 2) Mutate jj bookmark main to patchRes.CommitSHA & export,
	// 3) Leave stale repo.git/packed-refs.lock and tx_journal.json on disk.
	st, _ := h.store.GetStackByID(h.ctx, patchRes.StackID)
	st.Status = domain.StackMerging
	st.UpdatedAt = domain.NowUTC()
	if err := h.store.UpdateStack(h.ctx, st); err != nil {
		t.Fatal(err)
	}
	// Mutate main directly via git update-ref and write stale lock + tx_journal.json.
	runGitLocal(t, h.bareGitDir(), "update-ref", "refs/heads/main", patchRes.CommitSHA)
	staleLock := filepath.Join(h.bareGitDir(), "packed-refs.lock")
	if err := os.WriteFile(staleLock, []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	journalPath := filepath.Join(h.cfg.ReposDir(), h.repo.ID, "tx_journal.json")
	journalBody, _ := json.Marshal(map[string]any{
		"tx_id":        domain.MustNewID(),
		"tx_kind":      "stack_merge",
		"repo_id":      h.repo.ID,
		"stack_id":     st.ID,
		"pre_jj_op_id": preOpID,
		"pre_git_refs": map[string]string{
			"refs/heads/main":                   mainSHA,
			"refs/verset/stacks/" + st.ID:       patchRes.CommitSHA,
		},
		"started_at": domain.NowUTC(),
	})
	if err := os.WriteFile(journalPath, journalBody, 0o640); err != nil {
		t.Fatal(err)
	}

	if err := h.engine.ReconcileOnStartup(h.ctx); err != nil {
		t.Fatalf("ReconcileOnStartup: %v", err)
	}

	// Verify stale lock & tx_journal.json removed, main restored to mainSHA, stack restored to open.
	if _, err := os.Stat(staleLock); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale git lock still present")
	}
	if _, err := os.Stat(journalPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("tx_journal.json still present after reconcile")
	}
	if curMain := runGitLocal(t, h.bareGitDir(), "rev-parse", "refs/heads/main"); curMain != mainSHA {
		t.Fatalf("main after reconcile = %s, want %s", curMain, mainSHA)
	}
	stAfter, _ := h.store.GetStackByID(h.ctx, st.ID)
	if stAfter.Status != domain.StackOpen {
		t.Fatalf("expected stack restored to open, got %s", stAfter.Status)
	}
}

func TestConcurrentMixedWrites_20Goroutines_100Ops(t *testing.T) {
	h := newTestHarness(t)

	// Seed main branch.
	workSeed := cloneWorkDir(t, h.bareGitDir())
	writeWorkFile(t, workSeed, "README.md", "seed\n")
	runGitLocal(t, workSeed, "add", ".")
	runGitLocal(t, workSeed, "commit", "-m", "seed")
	if _, err := h.simulateDirectPush(workSeed, "HEAD:refs/heads/main", "refs/heads/main", jjengine.ZeroOID, nil, nil); err != nil {
		t.Fatal(err)
	}
	baseSHA := runGitLocal(t, workSeed, "rev-parse", "HEAD")

	intent := h.createApprovedIntent("concurrent stress")
	claims := h.newAgentClaims(&intent.ID, []string{"src/**"}, domain.TaintClean)

	// Pre-create 10 open stacks so goroutines concurrently update stacks, push new branches,
	// query diffs, and compute rebase status across 20 goroutines / 100 write ops.
	const numWorkers = 20
	const opsPerWorker = 5 // 20 * 5 = 100 write operations total
	stackIDs := make([]string, numWorkers)
	changeJJIDs := make([]string, numWorkers)
	for i := 0; i < numWorkers; i++ {
		res, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
			RepoID:          h.repo.ID,
			IntentID:        &intent.ID,
			Title:           fmt.Sprintf("worker-%d init", i),
			PatchMode:       "file_ops",
			FileOps:         []jjengine.FileOp{{Op: "upsert", Path: fmt.Sprintf("src/w%d.go", i), Content: "package src\n"}},
			Claims:          claims,
			OperatorID:      h.user.ID,
			AgentIdentityID: &h.agent.ID,
		})
		if err != nil {
			t.Fatalf("seed worker %d: %v", i, err)
		}
		stackIDs[i] = res.StackID
		changeJJIDs[i] = res.JJChangeID
	}

	var errCount atomic.Int64
	var wg sync.WaitGroup
	var errMu sync.Mutex
	var firstErr error

	recordErr := func(err error) {
		errCount.Add(1)
		errMu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		errMu.Unlock()
	}

	for w := 0; w < numWorkers; w++ {
		wg.Add(1)
		go func(workerIdx int) {
			defer wg.Done()
			for step := 0; step < opsPerWorker; step++ {
				if workerIdx%4 == 0 && step == 0 {
					// Mix real git branch push + lease cycle alongside ApplyPatch workers.
					work := cloneWorkDir(t, h.bareGitDir())
					branch := fmt.Sprintf("feat/conc-%d", workerIdx)
					runGitLocal(t, work, "checkout", "-B", branch, baseSHA)
					writeWorkFile(t, work, fmt.Sprintf("src/git_%d_%d.go", workerIdx, step), fmt.Sprintf("package src\nconst G%d_%d = 1\n", workerIdx, step))
					runGitLocal(t, work, "add", ".")
					runGitLocal(t, work, "commit", "-m", fmt.Sprintf("feat: git conc %d", workerIdx))
					if _, err := h.simulateDirectPush(work, "HEAD:refs/heads/"+branch, "refs/heads/"+branch, jjengine.ZeroOID, claims, nil); err != nil {
						recordErr(fmt.Errorf("worker %d git push: %w", workerIdx, err))
						return
					}
					continue
				}

				res, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
					RepoID:           h.repo.ID,
					IntentID:         &intent.ID,
					StackID:          &stackIDs[workerIdx],
					TargetJJChangeID: &changeJJIDs[workerIdx],
					Title:            fmt.Sprintf("worker-%d step-%d", workerIdx, step),
					PatchMode:        "file_ops",
					FileOps: []jjengine.FileOp{{
						Op:      "upsert",
						Path:    fmt.Sprintf("src/w%d.go", workerIdx),
						Content: fmt.Sprintf("package src\nconst W%d = %d\n", workerIdx, step+1),
					}},
					Claims:          claims,
					OperatorID:      h.user.ID,
					AgentIdentityID: &h.agent.ID,
				})
				if err != nil {
					recordErr(fmt.Errorf("worker %d step %d ApplyPatch: %w", workerIdx, step, err))
					return
				}
				if _, err := h.engine.GetDiff(h.ctx, h.repo.ID, baseSHA, res.CommitSHA); err != nil {
					recordErr(fmt.Errorf("worker %d step %d GetDiff: %w", workerIdx, step, err))
					return
				}
			}
		}(w)
	}
	wg.Wait()

	if errCount.Load() != 0 {
		t.Fatalf("concurrent regression failed (%d errors); first error: %v", errCount.Load(), firstErr)
	}
	if h.engine.ActivePushLeaseCount() != 0 {
		t.Fatalf("expected 0 leaked push leases, got %d", h.engine.ActivePushLeaseCount())
	}
	if _, err := os.Stat(filepath.Join(h.cfg.ReposDir(), h.repo.ID, "tx_journal.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("tx_journal.json leaked after concurrent writes")
	}

	// Verify git fsck and jj op log consistency.
	runGitLocal(t, h.bareGitDir(), "fsck", "--no-dangling")
	bins, err := jjengine.ResolveBinaries(h.ctx, h.cfg)
	if err != nil {
		t.Fatal(err)
	}
	opCmd := exec.Command(bins.JJBin, "-R", h.jjDir(), "--ignore-working-copy", "--no-pager", "--color=never", "op", "log", "-n", "5")
	opCmd.Env = append(os.Environ(),
		"JJ_CONFIG="+filepath.Join(h.cfg.ReposDir(), h.repo.ID, "jj.config.toml"),
		"XDG_CONFIG_HOME="+filepath.Join(h.cfg.ReposDir(), h.repo.ID, ".jj_xdg"),
	)
	if out, err := opCmd.CombinedOutput(); err != nil {
		t.Fatalf("jj op log failed after concurrent stress: %v\n%s", err, string(out))
	}

	// Also verify jj/ stayed clean (zero checked-out files).
	jjEntries, err := os.ReadDir(h.jjDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(jjEntries) != 1 || jjEntries[0].Name() != ".jj" {
		t.Fatalf("expected jj/ to contain only .jj after stress test, got %v", jjEntries)
	}
}

type gatedCommitStore struct {
	domain.Store
	gateEnabled   atomic.Bool
	enteredOnce   sync.Once
	enteredTx     chan struct{}
	allowTxFinish chan struct{}
}

func (g *gatedCommitStore) WithTx(ctx context.Context, fn func(tx domain.Store) error) error {
	if g.gateEnabled.Load() {
		g.enteredOnce.Do(func() { close(g.enteredTx) })
		select {
		case <-g.allowTxFinish:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return g.Store.WithTx(ctx, fn)
}

func TestCommitPushLease_DisarmsWatchdogAndPreventsLockStealing(t *testing.T) {
	h := newTestHarness(t)
	intent := h.createApprovedIntent("watchdog hardening")
	claims := h.newAgentClaims(&intent.ID, []string{"src/**"}, domain.TaintClean)

	work := cloneWorkDir(t, h.bareGitDir())
	writeWorkFile(t, work, "README.md", "base\n")
	runGitLocal(t, work, "add", ".")
	runGitLocal(t, work, "commit", "-m", "base commit")
	if _, err := h.simulateDirectPush(work, "HEAD:refs/heads/main", "refs/heads/main", jjengine.ZeroOID, nil, nil); err != nil {
		t.Fatalf("seed main failed: %v", err)
	}
	baseSHA := runGitLocal(t, work, "rev-parse", "HEAD")

	const leaseTTL = 150 * time.Millisecond
	gated := &gatedCommitStore{
		Store:         h.store,
		enteredTx:     make(chan struct{}),
		allowTxFinish: make(chan struct{}),
	}
	shortEng, err := jjengine.NewEngine(h.ctx, h.cfg, gated, jjengine.WithLeaseTTL(leaseTTL))
	if err != nil {
		t.Fatalf("NewEngine with short lease TTL: %v", err)
	}

	// 1. Verify an abandoned BeginPushLease is still auto-released when leaseTTL expires.
	abandoned, err := shortEng.BeginPushLease(h.ctx, jjengine.PushLeaseRequest{
		RepoID:          h.repo.ID,
		OperatorID:      h.user.ID,
		AgentIdentityID: &h.agent.ID,
		TokenClaims:     claims,
	})
	if err != nil {
		t.Fatalf("BeginPushLease (abandoned): %v", err)
	}
	if shortEng.ActivePushLeaseCount() != 1 {
		t.Fatalf("expected 1 active lease, got %d", shortEng.ActivePushLeaseCount())
	}
	time.Sleep(leaseTTL + 80*time.Millisecond)
	if shortEng.ActivePushLeaseCount() != 0 {
		t.Fatalf("expected watchdog to release expired abandoned lease, got %d", shortEng.ActivePushLeaseCount())
	}
	if _, err := shortEng.CommitPushLease(h.ctx, abandoned, []jjengine.RefUpdate{{
		OldOID: jjengine.ZeroOID, NewOID: baseSHA, RefName: "refs/heads/feat/expired",
	}}); !errors.Is(err, jjengine.ErrPushLeaseNotFound) {
		t.Fatalf("expected ErrPushLeaseNotFound on expired lease, got %v", err)
	}

	// 2. Verify CommitPushLease disarms watchdog and retains exclusive write lock past leaseTTL.
	runGitLocal(t, work, "checkout", "-b", "feat/slow-commit", baseSHA)
	writeWorkFile(t, work, "src/slow.go", "package src\nconst Slow = 1\n")
	runGitLocal(t, work, "add", ".")
	runGitLocal(t, work, "commit", "-m", "feat: slow commit exceeding lease ttl")
	newOID := runGitLocal(t, work, "rev-parse", "HEAD")

	pushCmd := exec.Command("git", "-C", work, "push", "origin", "HEAD:refs/heads/feat/slow-commit")
	pushCmd.Env = append(os.Environ(), "VERSET_HOOK_BIN=/bin/true", "GIT_TERMINAL_PROMPT=0")
	if out, pErr := pushCmd.CombinedOutput(); pErr != nil {
		t.Fatalf("git push failed: %v\n%s", pErr, string(out))
	}

	activeLease, err := shortEng.BeginPushLease(h.ctx, jjengine.PushLeaseRequest{
		RepoID:          h.repo.ID,
		OperatorID:      h.user.ID,
		AgentIdentityID: &h.agent.ID,
		TokenClaims:     claims,
	})
	if err != nil {
		t.Fatalf("BeginPushLease (slow commit): %v", err)
	}
	updates := []jjengine.RefUpdate{{
		OldOID:  jjengine.ZeroOID,
		NewOID:  newOID,
		RefName: "refs/heads/feat/slow-commit",
	}}
	if err := shortEng.ValidatePushObjects(h.ctx, activeLease, updates); err != nil {
		_ = shortEng.AbortPushLease(h.ctx, activeLease.PushTxID)
		t.Fatalf("ValidatePushObjects failed: %v", err)
	}

	gated.gateEnabled.Store(true)
	type commitOutcome struct {
		res *jjengine.ImportResult
		err error
	}
	commitDone := make(chan commitOutcome, 1)
	go func() {
		res, cErr := shortEng.CommitPushLease(h.ctx, activeLease, updates)
		commitDone <- commitOutcome{res: res, err: cErr}
	}()

	select {
	case <-gated.enteredTx:
	case <-time.After(5 * time.Second):
		close(gated.allowTxFinish)
		t.Fatal("timed out waiting for CommitPushLease to enter WithTx")
	}

	// Sleep well past leaseTTL (150ms) while CommitPushLease is still holding the lock in flight.
	time.Sleep(leaseTTL + 80*time.Millisecond)
	if shortEng.ActivePushLeaseCount() != 1 {
		close(gated.allowTxFinish)
		t.Fatalf("expected commit lease to remain active past leaseTTL, got %d", shortEng.ActivePushLeaseCount())
	}

	contenderCtx, cancelContender := context.WithTimeout(h.ctx, 40*time.Millisecond)
	defer cancelContender()
	if stolenLease, stealErr := shortEng.BeginPushLease(contenderCtx, jjengine.PushLeaseRequest{
		RepoID:     h.repo.ID,
		OperatorID: h.user.ID,
	}); !errors.Is(stealErr, jjengine.ErrLockTimeout) {
		if stolenLease != nil {
			_ = shortEng.AbortPushLease(h.ctx, stolenLease.PushTxID)
		}
		close(gated.allowTxFinish)
		t.Fatalf("expected ErrLockTimeout when contending during CommitPushLease past leaseTTL, got lease=%v err=%v", stolenLease, stealErr)
	}

	// Let CommitPushLease finish and verify clean lock & lease release.
	close(gated.allowTxFinish)
	out := <-commitDone
	if out.err != nil {
		t.Fatalf("CommitPushLease failed: %v", out.err)
	}
	if len(out.res.Stacks) != 1 || len(out.res.Stacks[0].Changes) != 1 {
		t.Fatalf("unexpected commit result: %+v", out.res)
	}
	if shortEng.ActivePushLeaseCount() != 0 {
		t.Fatalf("expected 0 active leases after CommitPushLease returned, got %d", shortEng.ActivePushLeaseCount())
	}

	nextCtx, cancelNext := context.WithTimeout(h.ctx, time.Second)
	defer cancelNext()
	nextLease, err := shortEng.BeginPushLease(nextCtx, jjengine.PushLeaseRequest{
		RepoID:     h.repo.ID,
		OperatorID: h.user.ID,
	})
	if err != nil {
		t.Fatalf("expected lock free immediately after CommitPushLease, got %v", err)
	}
	_ = shortEng.AbortPushLease(h.ctx, nextLease.PushTxID)
	if shortEng.ActivePushLeaseCount() != 0 {
		t.Fatalf("expected 0 leases after AbortPushLease, got %d", shortEng.ActivePushLeaseCount())
	}
}
