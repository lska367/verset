package mirror_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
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
	"github.com/verset-dev/verset/internal/vcs/mirror"
)

type mirrorHarness struct {
	t      *testing.T
	ctx    context.Context
	cfg    *config.Config
	store  *sqlite.Store
	engine *jjengine.Service
	user   *domain.User
	agent  *domain.AgentIdentity
}

func newMirrorHarness(t *testing.T, defaultInterval time.Duration) *mirrorHarness {
	t.Helper()
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.DefaultConfig()
	cfg.DataDir = filepath.Join(tmpDir, "data")
	cfg.SQLiteBusyTimeoutMS = 5000
	cfg.MirrorDefaultInterval = defaultInterval
	if _, err := exec.LookPath(cfg.JJBin); err != nil {
		homeJJ := filepath.Join(os.Getenv("HOME"), ".local", "bin", "jj")
		if _, stErr := os.Stat(homeJJ); stErr == nil {
			cfg.JJBin = homeJJ
		}
	}

	store, err := sqlite.Open(ctx, cfg)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("store.Migrate: %v", err)
	}

	eng, err := jjengine.NewEngine(ctx, cfg, store, jjengine.WithHookBinary("/bin/true"))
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
		Slug:          "mirror-agent",
		DisplayName:   "Mirror Agent",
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

	return &mirrorHarness{
		t:      t,
		ctx:    ctx,
		cfg:    cfg,
		store:  store,
		engine: eng,
		user:   user,
		agent:  agent,
	}
}

func (h *mirrorHarness) createRepo(name string, mirrorEnabled bool, upstreamURL *string, authKind domain.MirrorAuthKind, authRef *string, intervalSec int) *domain.Repository {
	h.t.Helper()
	now := domain.NowUTC()
	repoID := domain.MustNewID()
	policyJSON, _ := json.Marshal(domain.RepoPolicy{
		AllowOperatorApproveAgent: true,
		AllowHumanSelfApprove:     true,
		RequirePlanGate:           true,
		RequireVerification:       true,
	})
	repo := &domain.Repository{
		ID:                repoID,
		OwnerID:           h.user.ID,
		OwnerSlug:         h.user.Username,
		Name:              name,
		Description:       "mirror test repo",
		Visibility:        domain.VisibilityPrivate,
		DefaultBranch:     "main",
		StorageRelPath:    "repos/" + repoID,
		PolicyJSON:        string(policyJSON),
		MirrorEnabled:     mirrorEnabled,
		MirrorUpstreamURL: upstreamURL,
		MirrorAuthKind:    authKind,
		MirrorAuthRef:     authRef,
		MirrorIntervalSec: intervalSec,
		MirrorLastStatus:  domain.MirrorSyncNever,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := h.store.CreateRepository(h.ctx, repo); err != nil {
		h.t.Fatalf("CreateRepository: %v", err)
	}
	if err := h.engine.InitRepo(h.ctx, repo.ID, repo.DefaultBranch); err != nil {
		h.t.Fatalf("InitRepo: %v", err)
	}
	latest, err := h.store.GetRepositoryByID(h.ctx, repo.ID)
	if err != nil {
		h.t.Fatalf("GetRepositoryByID: %v", err)
	}
	return latest
}

func (h *mirrorHarness) createApprovedIntentAndClaims(repoID string) (*domain.Intent, *domain.TokenClaims) {
	h.t.Helper()
	now := domain.NowUTC()
	intent := &domain.Intent{
		ID:                     domain.MustNewID(),
		RepoID:                 repoID,
		Title:                  "implement feature",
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

	tokenID := domain.MustNewID()
	expiresAt := domain.FormatUTC(time.Now().UTC().Add(time.Hour))
	tok := &domain.CapabilityToken{
		ID:                     tokenID,
		TokenKind:              domain.TokenKindAgentCapability,
		TokenPrefix:            domain.TokenPrefixAgentCapability,
		TokenHint:              "test",
		TokenHash:              "hash-" + tokenID,
		OperatorID:             h.user.ID,
		AgentIdentityID:        &h.agent.ID,
		RepoID:                 &repoID,
		IntentID:               &intent.ID,
		Scopes:                 []domain.Scope{domain.ScopeReadRepo, domain.ScopeWriteChanges},
		WritePathGlobs:         []string{"src/**"},
		DenyPathGlobs:          domain.CloneDefaultDenyPathGlobs(),
		AllowedBranches:        []string{},
		EgressPolicy:           domain.DefaultEgressPolicy(),
		MaxConcurrentSandboxes: 1,
		TaintState:             domain.TaintClean,
		ExpiresAt:              expiresAt,
		CreatedAt:              now,
	}
	if err := h.store.CreateToken(h.ctx, tok); err != nil {
		h.t.Fatalf("CreateToken: %v", err)
	}
	claims := &domain.TokenClaims{
		TokenID:         tokenID,
		TokenKind:       domain.TokenKindAgentCapability,
		OperatorID:      h.user.ID,
		AgentIdentityID: h.agent.ID,
		RepoID:          repoID,
		IntentID:        &intent.ID,
		Scopes:          []string{string(domain.ScopeReadRepo), string(domain.ScopeWriteChanges)},
		PathGlobs:       []string{"src/**"},
		DenyPathGlobs:   domain.CloneDefaultDenyPathGlobs(),
		TaintState:      domain.TaintClean,
		ExpiresAt:       expiresAt,
	}
	return intent, claims
}

func (h *mirrorHarness) bareGitDir(repoID string) string {
	return filepath.Join(h.cfg.ReposDir(), repoID, "repo.git")
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Upstream Author",
		"GIT_AUTHOR_EMAIL=upstream@example.com",
		"GIT_COMMITTER_NAME=Upstream Author",
		"GIT_COMMITTER_EMAIL=upstream@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git -C %s %v failed: %v\n%s", dir, args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func writeFile(t *testing.T, base, rel, content string) {
	t.Helper()
	full := filepath.Join(base, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func setupUpstreamBareRepo(t *testing.T) (bareDir, workDir, c1SHA string) {
	t.Helper()
	root := t.TempDir()
	bareDir = filepath.Join(root, "upstream.git")
	workDir = filepath.Join(root, "upstream-work")

	runGit(t, root, "init", "--bare", "--initial-branch=main", bareDir)
	runGit(t, root, "clone", bareDir, workDir)
	runGit(t, workDir, "checkout", "-B", "main")
	writeFile(t, workDir, "README.md", "upstream v1\n")
	runGit(t, workDir, "add", ".")
	runGit(t, workDir, "commit", "-m", "c1: initial upstream")
	runGit(t, workDir, "push", "origin", "main")
	c1SHA = runGit(t, workDir, "rev-parse", "HEAD")
	return bareDir, workDir, c1SHA
}

func TestSyncRepo_InitialAndFastForwardPreservesOpenChangeStack(t *testing.T) {
	h := newMirrorHarness(t, 5*time.Minute)
	upstreamBare, upstreamWork, c1SHA := setupUpstreamBareRepo(t)

	repo := h.createRepo("core", true, &upstreamBare, domain.MirrorAuthNone, nil, 0)
	syncer := mirror.NewSyncer(h.cfg, h.store, h.engine)

	// 1. Initial sync -> fast-forwards local main to c1 & imports into jj.
	res1, err := syncer.SyncRepo(h.ctx, repo.ID)
	if err != nil {
		t.Fatalf("initial SyncRepo: %v", err)
	}
	if res1.Status != mirror.SyncStatusOK || res1.DBStatus != domain.MirrorSyncOK || !res1.Updated || res1.NewHeadSHA != c1SHA {
		t.Fatalf("unexpected initial sync result: %+v", res1)
	}

	localMain := runGit(t, h.bareGitDir(repo.ID), "rev-parse", "refs/heads/main")
	mirrorMain := runGit(t, h.bareGitDir(repo.ID), "rev-parse", "refs/mirrors/upstream/heads/main")
	if localMain != c1SHA || mirrorMain != c1SHA {
		t.Fatalf("main=%s mirrorMain=%s want %s", localMain, mirrorMain, c1SHA)
	}

	// 2. Create an open local ChangeStack anchored at c1.
	intent, claims := h.createApprovedIntentAndClaims(repo.ID)
	patchRes, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:          repo.ID,
		IntentID:        &intent.ID,
		Title:           "feat: local stack on c1",
		PatchMode:       "file_ops",
		FileOps:         []jjengine.FileOp{{Op: "upsert", Path: "src/feat.go", Content: "package src\nfunc Feat() {}\n"}},
		Claims:          claims,
		OperatorID:      h.user.ID,
		AgentIdentityID: &h.agent.ID,
	})
	if err != nil {
		t.Fatalf("ApplyPatch: %v", err)
	}

	// 3. Advance upstream main with c2 and c3, plus an extra branch and tag.
	writeFile(t, upstreamWork, "README.md", "upstream v2\n")
	runGit(t, upstreamWork, "add", ".")
	runGit(t, upstreamWork, "commit", "-m", "c2: upstream progress")
	writeFile(t, upstreamWork, "README.md", "upstream v3\n")
	runGit(t, upstreamWork, "add", ".")
	runGit(t, upstreamWork, "commit", "-m", "c3: upstream release")
	c3SHA := runGit(t, upstreamWork, "rev-parse", "HEAD")
	runGit(t, upstreamWork, "tag", "v1.0.0")
	runGit(t, upstreamWork, "checkout", "-b", "upstream-only")
	writeFile(t, upstreamWork, "other.txt", "branch\n")
	runGit(t, upstreamWork, "add", ".")
	runGit(t, upstreamWork, "commit", "-m", "upstream branch commit")
	runGit(t, upstreamWork, "push", "origin", "main", "upstream-only", "v1.0.0")
	runGit(t, upstreamWork, "checkout", "main")

	// 4. Sync again -> main fast-forwards to c3; extra refs stay isolated; open ChangeStack untouched & marked needs_rebase.
	res2, err := syncer.SyncRepo(h.ctx, repo.ID)
	if err != nil {
		t.Fatalf("second SyncRepo: %v", err)
	}
	if !res2.Updated || res2.OldHeadSHA != c1SHA || res2.NewHeadSHA != c3SHA {
		t.Fatalf("unexpected second sync result: %+v", res2)
	}
	if len(res2.AffectedStacks) != 1 || res2.AffectedStacks[0].StackID != patchRes.StackID || !res2.AffectedStacks[0].NeedsRebase || res2.AffectedStacks[0].BehindTrunkCount != 2 {
		t.Fatalf("expected stack %s needs_rebase=true behind=2, got %+v", patchRes.StackID, res2.AffectedStacks)
	}

	// Verify isolation: refs/heads/upstream-only and refs/tags/v1.0.0 MUST NOT exist locally.
	refsText := runGit(t, h.bareGitDir(repo.ID), "show-ref")
	if strings.Contains(refsText, "refs/heads/upstream-only") {
		t.Fatalf("upstream-only leaked into refs/heads/: %s", refsText)
	}
	if strings.Contains(refsText, "refs/tags/v1.0.0") {
		t.Fatalf("upstream tag leaked into refs/tags/: %s", refsText)
	}
	if !strings.Contains(refsText, "refs/mirrors/upstream/heads/upstream-only") || !strings.Contains(refsText, "refs/mirrors/upstream/tags/v1.0.0") {
		t.Fatalf("expected upstream refs under refs/mirrors/upstream/*, got:\n%s", refsText)
	}

	// Verify local ChangeStack was NOT silently rebased/overwritten.
	stackAfter, err := h.store.GetStackByID(h.ctx, patchRes.StackID)
	if err != nil {
		t.Fatal(err)
	}
	if stackAfter.BaseCommitSHA != c1SHA {
		t.Fatalf("open stack BaseCommitSHA mutated during mirror sync: got %s want %s", stackAfter.BaseCommitSHA, c1SHA)
	}
	chAfter, err := h.store.GetChangeByID(h.ctx, patchRes.ChangeID)
	if err != nil {
		t.Fatal(err)
	}
	if chAfter.CurrentCommitSHA != patchRes.CommitSHA {
		t.Fatalf("open change commit mutated unexpectedly: got %s want %s", chAfter.CurrentCommitSHA, patchRes.CommitSHA)
	}

	// 5. Prune test: deleting upstream-only removes refs/mirrors/upstream/heads/upstream-only.
	runGit(t, upstreamWork, "push", "origin", ":upstream-only")
	res3, err := syncer.SyncRepo(h.ctx, repo.ID)
	if err != nil {
		t.Fatalf("prune SyncRepo: %v", err)
	}
	if res3.Updated || res3.Status != mirror.SyncStatusOK {
		t.Fatalf("expected no-op ok sync after branch delete, got %+v", res3)
	}
	refsAfterPrune := runGit(t, h.bareGitDir(repo.ID), "show-ref")
	if strings.Contains(refsAfterPrune, "refs/mirrors/upstream/heads/upstream-only") {
		t.Fatalf("stale mirror ref was not pruned:\n%s", refsAfterPrune)
	}
}

func TestSyncRepo_DivergedUpstreamRejectedAndAudited(t *testing.T) {
	h := newMirrorHarness(t, 5*time.Minute)
	upstreamBare, upstreamWork, _ := setupUpstreamBareRepo(t)
	repo := h.createRepo("diverged-repo", true, &upstreamBare, domain.MirrorAuthNone, nil, 0)
	syncer := mirror.NewSyncer(h.cfg, h.store, h.engine)

	if _, err := syncer.SyncRepo(h.ctx, repo.ID); err != nil {
		t.Fatalf("initial sync failed: %v", err)
	}

	// Advance local main cleanly via a patch + merge so local main != upstream main.
	intent, claims := h.createApprovedIntentAndClaims(repo.ID)
	patchRes, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:          repo.ID,
		IntentID:        &intent.ID,
		Title:           "feat: local main commit",
		PatchMode:       "file_ops",
		FileOps:         []jjengine.FileOp{{Op: "upsert", Path: "src/local.go", Content: "package src\n"}},
		Claims:          claims,
		OperatorID:      h.user.ID,
		AgentIdentityID: &h.agent.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	now := domain.NowUTC()
	if err := h.store.SubmitReviewDecision(h.ctx, &domain.ReviewDecision{
		ID:               domain.MustNewID(),
		RepoID:           repo.ID,
		ChangeID:         patchRes.ChangeID,
		ChangeRevisionID: patchRes.RevisionID,
		ReviewerUserID:   h.user.ID,
		Decision:         domain.ReviewDecisionApproved,
		ApprovedTreeSHA:  patchRes.TreeSHA,
		Body:             "ok",
		CreatedAt:        now,
		UpdatedAt:        now,
	}, domain.ReviewApproved); err != nil {
		t.Fatal(err)
	}
	if err := h.store.CreateVerificationBundle(h.ctx, &domain.VerificationBundle{
		ID:                domain.MustNewID(),
		RepoID:            repo.ID,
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
		Command:           []string{"true"},
		FlakyTests:        []string{},
		SASTSummaryJSON:   "{}",
		Artifacts:         []domain.VerificationArtifact{},
		AttestationFormat: domain.AttestationNone,
		CreatedAt:         now,
		UpdatedAt:         now,
	}); err != nil {
		t.Fatal(err)
	}
	mergeRes, err := h.engine.MergeStack(h.ctx, jjengine.MergeStackRequest{
		RepoID:         repo.ID,
		StackID:        patchRes.StackID,
		MergedByUserID: h.user.ID,
	})
	if err != nil {
		t.Fatalf("MergeStack: %v", err)
	}

	// Now create an independent commit upstream so histories diverge.
	writeFile(t, upstreamWork, "README.md", "divergent upstream commit\n")
	runGit(t, upstreamWork, "add", ".")
	runGit(t, upstreamWork, "commit", "-m", "upstream divergent edit")
	upstreamDivSHA := runGit(t, upstreamWork, "rev-parse", "HEAD")
	runGit(t, upstreamWork, "push", "origin", "main")

	res, err := syncer.SyncRepo(h.ctx, repo.ID)
	if !errors.Is(err, jjengine.ErrMirrorDiverged) {
		t.Fatalf("expected ErrMirrorDiverged, got res=%+v err=%v", res, err)
	}
	if res == nil || !res.Diverged || res.Status != mirror.SyncStatusDiverged || res.DBStatus != domain.MirrorSyncFailed {
		t.Fatalf("expected diverged result status, got %+v", res)
	}

	// Local trunk MUST NOT be overwritten, while isolated mirror ref records the diverged upstream tip.
	if got := runGit(t, h.bareGitDir(repo.ID), "rev-parse", "refs/heads/main"); got != mergeRes.MergeCommitSHA {
		t.Fatalf("local trunk overwritten on diverge: got %s want %s", got, mergeRes.MergeCommitSHA)
	}
	if gotMir := runGit(t, h.bareGitDir(repo.ID), "rev-parse", "refs/mirrors/upstream/heads/main"); gotMir != upstreamDivSHA {
		t.Fatalf("mirror ref missing upstream commit: got %s want %s", gotMir, upstreamDivSHA)
	}

	persisted, err := h.store.GetRepositoryByID(h.ctx, repo.ID)
	if err != nil {
		t.Fatal(err)
	}
	if persisted.MirrorLastStatus != domain.MirrorSyncFailed {
		t.Fatalf("expected MirrorLastStatus=failed, got %s", persisted.MirrorLastStatus)
	}
	if persisted.MirrorLastError == nil || !strings.Contains(*persisted.MirrorLastError, "MIRROR_TRUNK_DIVERGED") {
		t.Fatalf("expected MIRROR_TRUNK_DIVERGED error message, got %v", persisted.MirrorLastError)
	}

	events, _, err := h.store.ListAuditEventsByRepo(h.ctx, repo.ID, "", 50)
	if err != nil {
		t.Fatal(err)
	}
	foundDivergeAudit := false
	for _, ev := range events {
		if ev.EventType == "vcs.mirror_diverged" {
			foundDivergeAudit = true
			break
		}
	}
	if !foundDivergeAudit {
		t.Fatalf("expected vcs.mirror_diverged audit event, got %+v", events)
	}
}

func TestSyncRepo_CredentialIsolationAndSanitization(t *testing.T) {
	h := newMirrorHarness(t, 5*time.Minute)
	upstreamBare, upstreamWork, c1SHA := setupUpstreamBareRepo(t)

	const secretToken = "verset_secret_pat_987654"
	var forceForbidden atomic.Bool
	var authCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "x-access-token" || pass != secretToken {
			w.Header().Set("WWW-Authenticate", `Basic realm="VersetTest"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		authCalls.Add(1)
		if forceForbidden.Load() {
			// Intentionally echo secret token in remote HTTP body to verify sanitization!
			http.Error(w, "upstream rejected Authorization: Bearer "+secretToken+" on token check", http.StatusForbidden)
			return
		}

		switch r.URL.Path {
		case "/repo.git/info/refs":
			if r.URL.Query().Get("service") != "git-upload-pack" {
				http.Error(w, "unsupported service", http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "application/x-git-upload-pack-advertisement")
			cmd := exec.CommandContext(r.Context(), "git", "upload-pack", "--stateless-rpc", "--advertise-refs", upstreamBare)
			out, err := cmd.Output()
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			_, _ = io.WriteString(w, "001e# service=git-upload-pack\n0000")
			_, _ = w.Write(out)
		case "/repo.git/git-upload-pack":
			var body io.Reader = r.Body
			if strings.EqualFold(r.Header.Get("Content-Encoding"), "gzip") {
				gz, gzErr := gzip.NewReader(r.Body)
				if gzErr != nil {
					http.Error(w, gzErr.Error(), http.StatusBadRequest)
					return
				}
				defer gz.Close()
				body = gz
			}
			w.Header().Set("Content-Type", "application/x-git-upload-pack-result")
			cmd := exec.CommandContext(r.Context(), "git", "upload-pack", "--stateless-rpc", upstreamBare)
			cmd.Stdin = body
			var outBuf bytes.Buffer
			cmd.Stdout = &outBuf
			if err := cmd.Run(); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			_, _ = w.Write(outBuf.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	httpURL := srv.URL + "/repo.git"
	envName := "VERSET_MIRROR_TEST_PAT"
	syncer := mirror.NewSyncer(h.cfg, h.store, h.engine, mirror.WithGetenvFunc(func(k string) string {
		if k == envName {
			return secretToken
		}
		return ""
	}))

	// 1. Authorized HTTPS token fetch via env var name + GIT_ASKPASS.
	repo := h.createRepo("http-auth", true, &httpURL, domain.MirrorAuthHTTPSTokenEnv, &envName, 0)
	res, err := syncer.SyncRepo(h.ctx, repo.ID)
	if err != nil {
		t.Fatalf("HTTP token SyncRepo failed: %v", err)
	}
	if res.NewHeadSHA != c1SHA || authCalls.Load() == 0 {
		t.Fatalf("unexpected HTTP mirror sync res=%+v authCalls=%d", res, authCalls.Load())
	}

	// Ensure temporary askpass script was removed from TmpDir.
	if matches, _ := filepath.Glob(filepath.Join(h.cfg.TmpDir(), "verset-askpass-*.sh")); len(matches) != 0 {
		t.Fatalf("expected askpass helper scripts cleaned up, found %v", matches)
	}

	// 2. Fetch error containing token MUST be sanitized in error, repository, and audit_events.
	writeFile(t, upstreamWork, "file2.txt", "v2\n")
	runGit(t, upstreamWork, "add", ".")
	runGit(t, upstreamWork, "commit", "-m", "c2")
	runGit(t, upstreamWork, "push", "origin", "main")
	forceForbidden.Store(true)

	failRes, failErr := syncer.SyncRepo(h.ctx, repo.ID)
	if failErr == nil || failRes == nil || failRes.Status != mirror.SyncStatusError || failRes.DBStatus != domain.MirrorSyncFailed {
		t.Fatalf("expected sanitized fetch error, got res=%+v err=%v", failRes, failErr)
	}
	if strings.Contains(failErr.Error(), secretToken) || strings.Contains(failRes.ErrorMessage, secretToken) {
		t.Fatalf("secret leaked in error output: err=%q msg=%q", failErr.Error(), failRes.ErrorMessage)
	}
	persisted, _ := h.store.GetRepositoryByID(h.ctx, repo.ID)
	if persisted.MirrorLastError == nil || strings.Contains(*persisted.MirrorLastError, secretToken) {
		t.Fatalf("secret leaked or missing in DB mirror_last_error: %v", persisted.MirrorLastError)
	}
	events, _, _ := h.store.ListAuditEventsByRepo(h.ctx, repo.ID, "", 50)
	var sawFetchFail bool
	for _, ev := range events {
		if strings.Contains(ev.MetadataJSON, secretToken) {
			t.Fatalf("secret leaked in audit_events metadata: %s", ev.MetadataJSON)
		}
		if ev.EventType == "vcs.mirror_fetch_failed" {
			sawFetchFail = true
		}
	}
	if !sawFetchFail {
		t.Fatalf("expected vcs.mirror_fetch_failed audit event")
	}

	// 3. Reject plaintext secret stored directly in mirror_auth_ref, missing SSH key, ext:: URL, and '-' URL.
	rawSecretRef := "ghp_plaintext_not_env_name"
	badRefRepo := h.createRepo("bad-ref", true, &upstreamBare, domain.MirrorAuthHTTPSTokenEnv, &rawSecretRef, 0)
	if _, err := syncer.SyncRepo(h.ctx, badRefRepo.ID); !errors.Is(err, mirror.ErrInvalidMirrorAuth) {
		t.Fatalf("expected ErrInvalidMirrorAuth for raw token in mirror_auth_ref, got %v", err)
	}

	missingSSH := filepath.Join(t.TempDir(), "missing_id_ed25519")
	badSSHRepo := h.createRepo("bad-ssh", true, &upstreamBare, domain.MirrorAuthSSHKeyPath, &missingSSH, 0)
	if _, err := syncer.SyncRepo(h.ctx, badSSHRepo.ID); !errors.Is(err, mirror.ErrInvalidMirrorAuth) {
		t.Fatalf("expected ErrInvalidMirrorAuth for missing ssh_key_path, got %v", err)
	}

	extURL := "ext::sh -c id"
	extRepo := h.createRepo("ext-url", true, &extURL, domain.MirrorAuthNone, nil, 0)
	if _, err := syncer.SyncRepo(h.ctx, extRepo.ID); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for ext:: URL, got %v", err)
	}

	flagURL := "--upload-pack=/bin/sh"
	flagRepo := h.createRepo("flag-url", true, &flagURL, domain.MirrorAuthNone, nil, 0)
	if _, err := syncer.SyncRepo(h.ctx, flagRepo.ID); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for '-' flag URL, got %v", err)
	}

	// 4. Valid ssh_key_path executes GIT_SSH_COMMAND with -i <keyPath> and fetches cleanly over ssh://.
	sshKeyPath := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(sshKeyPath, []byte("dummy-ed25519-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mockBinDir := t.TempDir()
	sshArgsLog := filepath.Join(t.TempDir(), "ssh_args.log")
	mockSSH := filepath.Join(mockBinDir, "ssh")
	sshScript := fmt.Sprintf("#!/bin/sh\nprintf '%%s\n' \"$*\" >> %s\nfor last; do :; done\nexec sh -c \"$last\"\n", "'"+sshArgsLog+"'")
	if err := os.WriteFile(mockSSH, []byte(sshScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", mockBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	// Create a clean SSH upstream bare repo at c1 without c2 to match local state cleanly.
	sshBare, _, sshC1SHA := setupUpstreamBareRepo(t)
	sshURL := "ssh://mockhost" + sshBare
	sshRepo := h.createRepo("ssh-auth", true, &sshURL, domain.MirrorAuthSSHKeyPath, &sshKeyPath, 0)
	sshRes, err := syncer.SyncRepo(h.ctx, sshRepo.ID)
	if err != nil {
		t.Fatalf("SSH key mirror SyncRepo failed: %v", err)
	}
	if sshRes.Status != mirror.SyncStatusOK || sshRes.NewHeadSHA != sshC1SHA {
		t.Fatalf("unexpected SSH sync result: %+v", sshRes)
	}
	loggedArgs, err := os.ReadFile(sshArgsLog)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(loggedArgs), "-i "+sshKeyPath) || !strings.Contains(string(loggedArgs), "IdentitiesOnly=yes") {
		t.Fatalf("expected GIT_SSH_COMMAND flags with -i %s and IdentitiesOnly=yes, got:\n%s", sshKeyPath, string(loggedArgs))
	}
}

type spyEngine struct {
	jjengine.Engine
	importDelay time.Duration

	mu         sync.Mutex
	inFlight   map[string]int
	maxOverlap map[string]int
	totalCalls map[string]int
}

func newSpyEngine(inner jjengine.Engine, importDelay time.Duration) *spyEngine {
	return &spyEngine{
		Engine:      inner,
		importDelay: importDelay,
		inFlight:    make(map[string]int),
		maxOverlap:  make(map[string]int),
		totalCalls:  make(map[string]int),
	}
}

func (s *spyEngine) ImportMirrorRefs(ctx context.Context, req jjengine.MirrorImportRequest) (*jjengine.MirrorImportResult, error) {
	s.mu.Lock()
	s.totalCalls[req.RepoID]++
	s.inFlight[req.RepoID]++
	if s.inFlight[req.RepoID] > s.maxOverlap[req.RepoID] {
		s.maxOverlap[req.RepoID] = s.inFlight[req.RepoID]
	}
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		s.inFlight[req.RepoID]--
		s.mu.Unlock()
	}()

	if s.importDelay > 0 {
		select {
		case <-time.After(s.importDelay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return s.Engine.ImportMirrorRefs(ctx, req)
}

func (s *spyEngine) stats(repoID string) (total, maxConcurrent int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.totalCalls[repoID], s.maxOverlap[repoID]
}

func TestScheduler_IntervalsSingleFlightDedupeAndGracefulShutdown(t *testing.T) {
	h := newMirrorHarness(t, 1*time.Second)
	upstreamBare, _, c1SHA := setupUpstreamBareRepo(t)

	// Repo 1: explicit 1s interval; due immediately.
	repoFast := h.createRepo("sched-fast", true, &upstreamBare, domain.MirrorAuthNone, nil, 1)
	// Repo 2: interval=0 falls back to cfg.MirrorDefaultInterval (1s).
	repoFallback := h.createRepo("sched-fallback", true, &upstreamBare, domain.MirrorAuthNone, nil, 0)
	// Repo 3: disabled -> never synced automatically, manual fails with ErrMirrorDisabled.
	repoDisabled := h.createRepo("sched-disabled", false, &upstreamBare, domain.MirrorAuthNone, nil, 1)

	spy := newSpyEngine(h.engine, 150*time.Millisecond)
	syncer := mirror.NewSyncer(h.cfg, h.store, spy)
	sched := mirror.NewScheduler(
		h.cfg,
		h.store,
		syncer,
		mirror.WithTickInterval(20*time.Millisecond),
		mirror.WithJitterFraction(0),
		mirror.WithMaxConcurrency(4),
	)

	// 1. Test concurrent TriggerSync coalescing via Single-Flight (5 callers -> 1 execution).
	var wg sync.WaitGroup
	errs := make(chan error, 5)
	heads := make(chan string, 5)
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := sched.TriggerSync(h.ctx, repoFast.ID)
			if err != nil {
				errs <- err
				return
			}
			heads <- res.NewHeadSHA
		}()
	}
	wg.Wait()
	close(errs)
	close(heads)
	for err := range errs {
		t.Fatalf("concurrent TriggerSync error: %v", err)
	}
	for head := range heads {
		if head != c1SHA {
			t.Fatalf("TriggerSync head=%s want %s", head, c1SHA)
		}
	}
	totalCoalesced, maxOverlapCoalesced := spy.stats(repoFast.ID)
	if totalCoalesced != 1 || maxOverlapCoalesced != 1 {
		t.Fatalf("expected single-flight to execute once with maxOverlap=1, got total=%d overlap=%d", totalCoalesced, maxOverlapCoalesced)
	}

	// 2. Start scheduler with fast ticks (20ms) while import takes 150ms -> verifies overlapping ticks skip cleanly.
	runCtx, cancelRun := context.WithCancel(h.ctx)
	if err := sched.Start(runCtx); err != nil {
		t.Fatalf("sched.Start: %v", err)
	}

	// Wait long enough for ~15 fast ticks (300ms) within repoFallback's 1s interval:
	// overlapping ticks during the 150ms import and before 1s elapses MUST keep repoFallback total == 1.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		t2, _ := spy.stats(repoFallback.ID)
		if t2 >= 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(220 * time.Millisecond)

	t2Early, maxFallbackOverlapEarly := spy.stats(repoFallback.ID)
	if t2Early != 1 || maxFallbackOverlapEarly != 1 {
		t.Fatalf("expected exactly 1 run without overlapping ticks, got total=%d overlap=%d", t2Early, maxFallbackOverlapEarly)
	}

	deadline2 := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline2) {
		t1, _ := spy.stats(repoFast.ID)
		if t1 >= 2 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	_, maxFastOverlap := spy.stats(repoFast.ID)
	t2Total, maxFallbackOverlap := spy.stats(repoFallback.ID)
	tDisabled, _ := spy.stats(repoDisabled.ID)
	if maxFastOverlap != 1 || maxFallbackOverlap != 1 {
		t.Fatalf("expected no overlapping syncs per repo, got fastOverlap=%d fallbackOverlap=%d", maxFastOverlap, maxFallbackOverlap)
	}
	if t2Total < 1 {
		t.Fatalf("expected repoFallback to run using cfg.MirrorDefaultInterval, got %d calls", t2Total)
	}
	if tDisabled != 0 {
		t.Fatalf("expected disabled repo never scheduled, got %d calls", tDisabled)
	}
	if _, err := syncer.SyncRepo(h.ctx, repoDisabled.ID); !errors.Is(err, mirror.ErrMirrorDisabled) {
		t.Fatalf("expected ErrMirrorDisabled for disabled repo, got %v", err)
	}

	cancelRun()
	stopCtx, cancelStop := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelStop()
	if err := sched.Stop(stopCtx); err != nil {
		t.Fatalf("sched.Stop: %v", err)
	}

	// 3. Zero interval with global default == 0 disables periodic scheduling, while manual TriggerSync works.
	h2 := newMirrorHarness(t, 0)
	up2, _, up2SHA := setupUpstreamBareRepo(t)
	repoZero := h.createRepoWithOtherHarness(h2, "sched-zero", &up2, 0)
	spy2 := newSpyEngine(h2.engine, 0)
	syncer2 := mirror.NewSyncer(h2.cfg, h2.store, spy2)
	sched2 := mirror.NewScheduler(h2.cfg, h2.store, syncer2, mirror.WithTickInterval(15*time.Millisecond), mirror.WithJitterFraction(0))
	ctx2, cancel2 := context.WithCancel(h2.ctx)
	if err := sched2.Start(ctx2); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	cancel2()
	stopCtx2, cancelStop2 := context.WithTimeout(context.Background(), time.Second)
	defer cancelStop2()
	if err := sched2.Stop(stopCtx2); err != nil {
		t.Fatal(err)
	}
	if totalZero, _ := spy2.stats(repoZero.ID); totalZero != 0 {
		t.Fatalf("expected interval=0 to disable scheduled sync, got %d calls", totalZero)
	}
	manualRes, err := sched2.TriggerSync(h2.ctx, repoZero.ID)
	if err != nil || manualRes.NewHeadSHA != up2SHA {
		t.Fatalf("expected manual TriggerSync to work when periodic interval=0, got res=%+v err=%v", manualRes, err)
	}
}

func (h *mirrorHarness) createRepoWithOtherHarness(other *mirrorHarness, name string, upstreamURL *string, intervalSec int) *domain.Repository {
	h.t.Helper()
	return other.createRepo(name, true, upstreamURL, domain.MirrorAuthNone, nil, intervalSec)
}

func TestMain(m *testing.M) {
	// Ensure default git config in test environment avoids harmless warnings.
	os.Exit(m.Run())
}

var _ = fmt.Sprintf
