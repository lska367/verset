package verify_test

import (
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

	"github.com/verset-dev/verset/internal/auth"
	"github.com/verset-dev/verset/internal/config"
	"github.com/verset-dev/verset/internal/domain"
	"github.com/verset-dev/verset/internal/store/sqlite"
	"github.com/verset-dev/verset/internal/vcs/jjengine"
	"github.com/verset-dev/verset/internal/verify"
)

type verifyHarness struct {
	t      *testing.T
	ctx    context.Context
	cfg    *config.Config
	store  *sqlite.Store
	blobs  *sqlite.BlobStore
	tokens *auth.TokenService
	engine *jjengine.Service
	user   *domain.User
	agent  *domain.AgentIdentity
	repo   *domain.Repository
}

func newVerifyHarness(t *testing.T) *verifyHarness {
	t.Helper()
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.DefaultConfig()
	cfg.DataDir = filepath.Join(tmpDir, "data")
	cfg.SQLiteBusyTimeoutMS = 5000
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

	blobs, err := sqlite.NewBlobStoreFromConfig(cfg)
	if err != nil {
		t.Fatalf("NewBlobStoreFromConfig: %v", err)
	}

	tokens := auth.NewTokenServiceFromStore(store)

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
		Slug:          "verify-agent",
		DisplayName:   "Verify Agent",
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
		Description:      "verify test repo",
		Visibility:       domain.VisibilityPrivate,
		DefaultBranch:    "main",
		StorageRelPath:   "repos/" + repoID,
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

	return &verifyHarness{
		t:      t,
		ctx:    ctx,
		cfg:    cfg,
		store:  store,
		blobs:  blobs,
		tokens: tokens,
		engine: eng,
		user:   user,
		agent:  agent,
		repo:   repo,
	}
}

func (h *verifyHarness) seedChange(relPath, content string) (*domain.Intent, *domain.TokenClaims, *jjengine.ApplyPatchResult) {
	h.t.Helper()
	now := domain.NowUTC()
	intent := &domain.Intent{
		ID:                     domain.MustNewID(),
		RepoID:                 h.repo.ID,
		Title:                  "verify intent",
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

	maxRuns := 2
	minted, err := h.tokens.MintCapabilityToken(h.ctx, auth.MintTokenRequest{
		TokenKind:           domain.TokenKindAgentCapability,
		OperatorID:          h.user.ID,
		AgentIdentityID:     &h.agent.ID,
		RepoID:              &h.repo.ID,
		IntentID:            &intent.ID,
		Scopes:              []domain.Scope{domain.ScopeReadRepo, domain.ScopeWriteChanges, domain.ScopeExecVerify},
		WritePathGlobs:      []string{"src/**"},
		DenyPathGlobs:       domain.CloneDefaultDenyPathGlobs(),
		MaxVerificationRuns: &maxRuns,
	})
	if err != nil {
		h.t.Fatalf("MintCapabilityToken: %v", err)
	}
	claims, err := h.tokens.AuthenticateAgentToken(h.ctx, minted.PlaintextToken, auth.AuthOptions{ExpectedRepoID: h.repo.ID})
	if err != nil {
		h.t.Fatalf("AuthenticateAgentToken: %v", err)
	}

	patchRes, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:          h.repo.ID,
		IntentID:        &intent.ID,
		Title:           "feat: seed verified file",
		PatchMode:       "file_ops",
		FileOps:         []jjengine.FileOp{{Op: "upsert", Path: relPath, Content: content}},
		Claims:          claims,
		OperatorID:      h.user.ID,
		AgentIdentityID: &h.agent.ID,
	})
	if err != nil {
		h.t.Fatalf("ApplyPatch: %v", err)
	}
	return intent, claims, patchRes
}

func TestRootlessContainerProvider_HardeningIsolationAndTaintDowngrade(t *testing.T) {
	h := newVerifyHarness(t)
	_, _, patch := h.seedChange("src/app.go", "package src\nfunc App() int { return 1 }\n")

	logFile := filepath.Join(t.TempDir(), "podman_args.log")
	fakePodman := filepath.Join(t.TempDir(), "fake-podman")
	script := fmt.Sprintf(`#!/bin/sh
printf 'ARGS: %%s\n' "$*" > %q
# Verify mounted workspace inside arguments contains src/app.go and NO .git or .jj
for arg in "$@"; do
  case "$arg" in
    *:/workspace:*)
      hostdir="${arg%%:/workspace:*}"
      if [ ! -f "$hostdir/src/app.go" ]; then
        echo "missing exported src/app.go in $hostdir" >&2
        exit 9
      fi
      if [ -e "$hostdir/.git" ] || [ -e "$hostdir/.jj" ]; then
        echo "FORBIDDEN .git/.jj leaked into $hostdir" >&2
        exit 8
      fi
      ;;
  esac
done
echo "container test stdout ok"
echo "container test stderr warn" >&2
exit 0
`, logFile)
	if err := os.WriteFile(fakePodman, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	provider := verify.NewRootlessContainerProvider(
		h.blobs,
		verify.WithContainerBinary(fakePodman),
		verify.WithContainerEngine(h.engine),
		verify.WithContainerConfig(h.cfg),
	)

	// 1. Clean execution via ExportTreeSnapshot (empty WorkspaceDir).
	specClean := verify.SandboxSpec{
		RunID:      domain.MustNewID(),
		RepoID:     h.repo.ID,
		TreeSHA:    patch.TreeSHA,
		Command:    []string{"go", "test", "./..."},
		CPUCores:   2.0,
		MemoryMB:   1024,
		Timeout:    10 * time.Second,
		EnvVars:    map[string]string{"GOFLAGS": "-v", "VERSET_INTERNAL_SECRET": "must_strip"},
		NetworkMode: verify.NetworkNone,
	}
	lease, err := provider.Prepare(h.ctx, specClean)
	if err != nil {
		t.Fatalf("Prepare clean: %v", err)
	}
	res, err := provider.Execute(h.ctx, lease, specClean)
	if err != nil {
		t.Fatalf("Execute clean: %v", err)
	}
	if res.ExitCode != 0 || res.TimedOut {
		t.Fatalf("expected exit 0 clean execution, got %+v", res)
	}
	arts, err := provider.CollectArtifacts(h.ctx, lease)
	if err != nil || len(arts) != 2 {
		t.Fatalf("expected 2 log artifacts, got %+v err=%v", arts, err)
	}
	if err := provider.Destroy(h.ctx, lease); err != nil {
		t.Fatalf("Destroy failed: %v", err)
	}

	rawArgs, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	argsStr := string(rawArgs)
	for _, requiredFlag := range []string{
		"--network=none",
		"--read-only",
		"--tmpfs /tmp:rw,noexec,nosuid,size=512m",
		"--cap-drop=ALL",
		"--security-opt=no-new-privileges",
		"--pids-limit=256",
		"--memory=1024m",
		"--cpus=2.00",
		"GOFLAGS=-v",
	} {
		if !strings.Contains(argsStr, requiredFlag) {
			t.Fatalf("expected mandatory isolation flag %q in args:\n%s", requiredFlag, argsStr)
		}
	}
	if strings.Contains(argsStr, "VERSET_INTERNAL_SECRET") || strings.Contains(argsStr, h.cfg.DataDir) {
		t.Fatalf("forbidden env or VERSET_DATA_DIR leaked into container args:\n%s", argsStr)
	}

	// Verify stdout blob persisted accurately.
	rc, _, err := h.blobs.OpenBlob(h.ctx, res.StdoutBlobSHA256)
	if err != nil {
		t.Fatalf("OpenBlob stdout: %v", err)
	}
	outBytes, _ := io.ReadAll(rc)
	_ = rc.Close()
	if !strings.Contains(string(outBytes), "container test stdout ok") {
		t.Fatalf("unexpected stdout blob content: %q", string(outBytes))
	}

	// 2. Tainted execution requesting allowlist_proxy & secret env vars MUST force --network=none & strip secrets.
	specTainted := verify.SandboxSpec{
		RunID:           domain.MustNewID(),
		RepoID:          h.repo.ID,
		TreeSHA:         patch.TreeSHA,
		Command:         []string{"go", "test", "./..."},
		NetworkMode:     verify.NetworkAllowlistProxy,
		EgressAllowlist: []string{"proxy.golang.org"},
		TaintedOrigin:   true,
		EnvVars: map[string]string{
			"GITHUB_TOKEN":          "ghp_should_strip",
			"AWS_SECRET_ACCESS_KEY": "aws_should_strip",
			"SAFE_OPTION":           "ok",
		},
	}
	tLease, err := provider.Prepare(h.ctx, specTainted)
	if err != nil {
		t.Fatalf("Prepare tainted: %v", err)
	}
	defer func() { _ = provider.Destroy(h.ctx, tLease) }()
	if _, err := provider.Execute(h.ctx, tLease, specTainted); err != nil {
		t.Fatalf("Execute tainted: %v", err)
	}
	taintedArgsBytes, _ := os.ReadFile(logFile)
	taintedArgs := string(taintedArgsBytes)
	if !strings.Contains(taintedArgs, "--network=none") || !strings.Contains(taintedArgs, "VERSET_TAINTED_ORIGIN=1") || !strings.Contains(taintedArgs, "SAFE_OPTION=ok") {
		t.Fatalf("expected tainted network=none downgrade & SAFE_OPTION preserved:\n%s", taintedArgs)
	}
	if strings.Contains(taintedArgs, "ghp_should_strip") || strings.Contains(taintedArgs, "aws_should_strip") {
		t.Fatalf("sensitive secrets leaked into tainted container:\n%s", taintedArgs)
	}

	// 3. Reject WorkspaceDir containing .git/.jj OR residing inside VERSET_DATA_DIR.
	dirtyWS := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dirtyWS, ".jj"), 0o755)
	if _, err := provider.Prepare(h.ctx, verify.SandboxSpec{
		Command:      []string{"true"},
		WorkspaceDir: dirtyWS,
	}); !errors.Is(err, domain.ErrPathDenied) {
		t.Fatalf("expected ErrPathDenied for workspace containing .jj, got %v", err)
	}

	insideDataDir := filepath.Join(h.cfg.TmpDir(), "bad-ws")
	_ = os.MkdirAll(insideDataDir, 0o755)
	if _, err := provider.Prepare(h.ctx, verify.SandboxSpec{
		Command:      []string{"true"},
		WorkspaceDir: insideDataDir,
	}); !errors.Is(err, domain.ErrPathDenied) {
		t.Fatalf("expected ErrPathDenied for workspace inside VERSET_DATA_DIR, got %v", err)
	}

	// 4. Timeout test returns TimedOut=true and ExitCode=124.
	sleepPodman := filepath.Join(t.TempDir(), "sleep-podman")
	_ = os.WriteFile(sleepPodman, []byte("#!/bin/sh\necho before-timeout\nsleep 2\n"), 0o755)
	timeoutProv := verify.NewRootlessContainerProvider(h.blobs, verify.WithContainerBinary(sleepPodman), verify.WithContainerEngine(h.engine))
	toSpec := verify.SandboxSpec{RepoID: h.repo.ID, TreeSHA: patch.TreeSHA, Command: []string{"sleep"}, Timeout: 80 * time.Millisecond}
	toLease, err := timeoutProv.Prepare(h.ctx, toSpec)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = timeoutProv.Destroy(h.ctx, toLease) }()
	toRes, err := timeoutProv.Execute(h.ctx, toLease, toSpec)
	if err != nil || !toRes.TimedOut || toRes.ExitCode != 124 {
		t.Fatalf("expected TimedOut=true exit=124, got res=%+v err=%v", toRes, err)
	}
}

func TestDaggerProvider_CacheHitExtractionAndTaintSecretBlock(t *testing.T) {
	h := newVerifyHarness(t)
	_, _, patch := h.seedChange("src/calc.go", "package src\nfunc Add(a,b int) int { return a+b }\n")

	envLog := filepath.Join(t.TempDir(), "dagger_env.log")
	fakeDagger := filepath.Join(t.TempDir(), "fake-dagger")
	script := fmt.Sprintf(`#!/bin/sh
env > %q
echo "[1/4] go mod download [CACHED]"
echo "[2/4] compile [CACHED]"
echo "[3/4] lint [CACHED]"
echo "[4/4] test [DONE]"
echo "dagger_cache_hit_ratio=0.84"
exit 0
`, envLog)
	if err := os.WriteFile(fakeDagger, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	dp := verify.NewDaggerProvider(
		h.blobs,
		verify.WithDaggerBinary(fakeDagger),
		verify.WithDaggerEngine(h.engine),
		verify.WithDaggerConfig(h.cfg),
	)
	if !dp.Capabilities().SupportsDaggerCache {
		t.Fatalf("expected SupportsDaggerCache=true")
	}

	spec := verify.SandboxSpec{
		RunID:   domain.MustNewID(),
		RepoID:  h.repo.ID,
		TreeSHA: patch.TreeSHA,
		Command: []string{"test"},
		EnvVars: map[string]string{"CI": "true"},
	}
	lease, err := dp.Prepare(h.ctx, spec)
	if err != nil {
		t.Fatalf("Dagger Prepare: %v", err)
	}
	defer func() { _ = dp.Destroy(h.ctx, lease) }()
	res, err := dp.Execute(h.ctx, lease, spec)
	if err != nil {
		t.Fatalf("Dagger Execute: %v", err)
	}
	if res.DaggerCacheHit == nil || *res.DaggerCacheHit != 0.84 {
		t.Fatalf("expected DaggerCacheHit=0.84, got %v", res.DaggerCacheHit)
	}

	// Tainted session MUST block --secret/publish args AND strip secret env vars.
	taintedBlockedSpec := spec
	taintedBlockedSpec.TaintedOrigin = true
	taintedBlockedSpec.Command = []string{"call", "build", "--secret=GITHUB_TOKEN"}
	if _, err := dp.Execute(h.ctx, lease, taintedBlockedSpec); !errors.Is(err, domain.ErrTaintedForbidden) {
		t.Fatalf("expected ErrTaintedForbidden when tainted passes --secret to dagger, got %v", err)
	}

	taintedEnvSpec := spec
	taintedEnvSpec.TaintedOrigin = true
	taintedEnvSpec.EnvVars = map[string]string{
		"AWS_SECRET_ACCESS_KEY": "must_be_stripped",
		"DAGGER_CLOUD_TOKEN":    "must_be_stripped",
		"SAFE_VAR":              "allowed",
	}
	if _, err := dp.Execute(h.ctx, lease, taintedEnvSpec); err != nil {
		t.Fatalf("tainted safe dagger call failed: %v", err)
	}
	envRaw, _ := os.ReadFile(envLog)
	envText := string(envRaw)
	if strings.Contains(envText, "must_be_stripped") || !strings.Contains(envText, "VERSET_TAINTED_ORIGIN=1") || !strings.Contains(envText, "SAFE_VAR=allowed") {
		t.Fatalf("tainted env filtering failed:\n%s", envText)
	}
}

func TestExternalWebhookProvider_SignatureCallbackTokenAndTaintBlock(t *testing.T) {
	h := newVerifyHarness(t)
	_, _, patch := h.seedChange("src/wh.go", "package src\n")

	webhookSecret := []byte("super-webhook-hmac-secret-test")
	callbackSecret := []byte("super-callback-hmac-secret-test")

	var (
		receivedCount   atomic.Int32
		capturedSig     string
		capturedTS      string
		capturedEvent   string
		capturedBody    []byte
		capturedPayload map[string]any
		mu              sync.Mutex
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedCount.Add(1)
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		capturedEvent = r.Header.Get("X-Verset-Event")
		capturedTS = r.Header.Get("X-Verset-Timestamp")
		capturedSig = r.Header.Get("X-Verset-Signature-256")
		capturedBody = body
		_ = json.Unmarshal(body, &capturedPayload)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"external_run_url":"https://ci.example.com/runs/42"}`)
	}))
	defer srv.Close()

	wp := verify.NewExternalWebhookProvider(
		h.blobs,
		verify.WithWebhookURL(srv.URL),
		verify.WithCallbackBaseURL("https://verset.local"),
		verify.WithWebhookSecrets(webhookSecret, callbackSecret),
		verify.WithAllowInsecureHTTP(true),
	)

	// 1. Tainted session MUST be rejected at Prepare & Execute with zero outbound calls.
	taintedSpec := verify.SandboxSpec{
		RunID:         domain.MustNewID(),
		RepoID:        h.repo.ID,
		TreeSHA:       patch.TreeSHA,
		TaintedOrigin: true,
	}
	if _, err := wp.Prepare(h.ctx, taintedSpec); !errors.Is(err, domain.ErrTaintedForbidden) {
		t.Fatalf("expected ErrTaintedForbidden on tainted webhook Prepare, got %v", err)
	}
	if receivedCount.Load() != 0 {
		t.Fatalf("expected 0 HTTP deliveries on tainted session")
	}

	// 2. Clean webhook delivery verifies HMAC signature + single-use callback token.
	bundleID := domain.MustNewID()
	cleanSpec := verify.SandboxSpec{
		RunID:      bundleID,
		RepoID:     h.repo.ID,
		StackID:    patch.StackID,
		JJChangeID: patch.JJChangeID,
		RevisionID: patch.RevisionID,
		TreeSHA:    patch.TreeSHA,
		Command:    []string{"make", "test"},
	}
	lease, err := wp.Prepare(h.ctx, cleanSpec)
	if err != nil {
		t.Fatalf("Webhook Prepare: %v", err)
	}
	defer func() { _ = wp.Destroy(h.ctx, lease) }()
	res, err := wp.Execute(h.ctx, lease, cleanSpec)
	if err != nil {
		t.Fatalf("Webhook Execute: %v", err)
	}
	if res.ExternalRunURL == nil || *res.ExternalRunURL != "https://ci.example.com/runs/42" {
		t.Fatalf("expected ExternalRunURL persisted, got %v", res.ExternalRunURL)
	}

	mu.Lock()
	expectedSig := "sha256=" + verify.SignWebhookPayload(webhookSecret, capturedTS, capturedBody)
	cbToken, _ := capturedPayload["callback_token"].(string)
	cbURL, _ := capturedPayload["callback_url"].(string)
	mu.Unlock()

	if capturedEvent != "verification.requested" || capturedSig != expectedSig {
		t.Fatalf("signature/event mismatch event=%q gotSig=%q wantSig=%q", capturedEvent, capturedSig, expectedSig)
	}
	if cbURL != "https://verset.local/api/v1/verification-bundles/"+bundleID+"/ingest" {
		t.Fatalf("unexpected callback_url: %q", cbURL)
	}

	// Verify callback token binding & tampering resistance.
	if !wp.VerifyCallbackToken(bundleID, cbToken) {
		t.Fatalf("expected VerifyCallbackToken true for bound bundle")
	}
	if wp.VerifyCallbackToken(domain.MustNewID(), cbToken) {
		t.Fatalf("expected VerifyCallbackToken false for wrong bundle_id")
	}
	if wp.VerifyCallbackToken(bundleID, cbToken+"tampered") {
		t.Fatalf("expected VerifyCallbackToken false for tampered signature")
	}

	// Consume once succeeds; replay MUST fail.
	if err := wp.ConsumeCallbackToken(bundleID, h.repo.ID, cbToken); err != nil {
		t.Fatalf("first ConsumeCallbackToken failed: %v", err)
	}
	if err := wp.ConsumeCallbackToken(bundleID, h.repo.ID, cbToken); !errors.Is(err, domain.ErrTokenRevoked) {
		t.Fatalf("expected ErrTokenRevoked on callback token replay, got %v", err)
	}
}

func TestOrchestrator_DebounceQuotaFlakyRetryAndShutdown(t *testing.T) {
	h := newVerifyHarness(t)
	_, claims, patch := h.seedChange("src/main.go", "package src\nfunc Main() {}\n")

	// Stateful fake podman script: fails on run #1, passes on run #2 to test AutoRetryFlaky!
	stateFile := filepath.Join(t.TempDir(), "run_count")
	fakePodman := filepath.Join(t.TempDir(), "stateful-podman")
	script := fmt.Sprintf(`#!/bin/sh
count=0
if [ -f %q ]; then
  count=$(cat %q)
fi
count=$((count + 1))
echo "$count" > %q
if [ "$count" -eq 1 ]; then
  echo "flaky transient fail on run 1" >&2
  exit 1
fi
echo "passed on attempt $count"
exit 0
`, stateFile, stateFile, stateFile)
	if err := os.WriteFile(fakePodman, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	// Clock controllable by test to exercise 20s debounce boundaries cleanly.
	curTime := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	var timeMu sync.Mutex
	nowFn := func() time.Time {
		timeMu.Lock()
		defer timeMu.Unlock()
		return curTime
	}

	whSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"external_run_url":"https://ci.example.com/ok"}`)
	}))
	defer whSrv.Close()

	containerProv := verify.NewRootlessContainerProvider(
		h.blobs,
		verify.WithContainerBinary(fakePodman),
		verify.WithContainerEngine(h.engine),
		verify.WithContainerConfig(h.cfg),
	)
	whProv := verify.NewExternalWebhookProvider(
		h.blobs,
		verify.WithWebhookURL(whSrv.URL),
		verify.WithAllowInsecureHTTP(true),
	)
	orch := verify.NewOrchestrator(
		h.cfg,
		h.store,
		h.blobs,
		h.engine,
		map[verify.RunnerKind]verify.SandboxProvider{
			verify.RunnerRootlessContainer: containerProv,
			verify.RunnerExternalWebhook:   whProv,
		},
		verify.WithTokenService(h.tokens),
		verify.WithClock(nowFn),
	)

	// 1. Trigger with AutoRetryFlaky=true -> attempt 1 fails, retry 1 succeeds -> status=flaky!
	tr1, err := orch.Trigger(h.ctx, verify.TriggerRequest{
		RepoID:         h.repo.ID,
		StackID:        patch.StackID,
		JJChangeID:     patch.JJChangeID,
		RevisionID:     patch.RevisionID,
		RunnerKind:     verify.RunnerRootlessContainer,
		TargetSuite:    "unit",
		Claims:         claims,
		AutoRetryFlaky: true,
	})
	if err != nil {
		t.Fatalf("Trigger #1 failed: %v", err)
	}
	if tr1.CoalescedByDebounce || tr1.Status != domain.VerificationFlaky || tr1.RemainingRuns != 1 {
		t.Fatalf("expected flaky status with 1 remaining run, got %+v", tr1)
	}
	chAfter, err := h.store.GetChangeByID(h.ctx, patch.ChangeID)
	if err != nil || chAfter.LatestVerificationStatus != domain.VerificationFlaky {
		t.Fatalf("expected change latest_verification_status=flaky, got %v err=%v", chAfter.LatestVerificationStatus, err)
	}

	// Verify BundleSummaryMeta inside SASTSummaryJSON contains is_flaky=true & retried_count=1.
	var meta verify.BundleSummaryMeta
	if err := json.Unmarshal([]byte(tr1.Bundle.SASTSummaryJSON), &meta); err != nil || meta.Flaky == nil || !meta.Flaky.IsFlaky || meta.Flaky.RetriedCount != 1 {
		t.Fatalf("expected flaky summary meta with retried_count=1, got %q err=%v", tr1.Bundle.SASTSummaryJSON, err)
	}

	// 2. Second trigger within 10s (< 20s debounce window) -> coalesces WITHOUT consuming quota!
	timeMu.Lock()
	curTime = curTime.Add(10 * time.Second)
	timeMu.Unlock()

	tr2, err := orch.Trigger(h.ctx, verify.TriggerRequest{
		RepoID:      h.repo.ID,
		StackID:     patch.StackID,
		JJChangeID:  patch.JJChangeID,
		RevisionID:  patch.RevisionID,
		RunnerKind:  verify.RunnerRootlessContainer,
		TargetSuite: "unit",
		Claims:      claims,
	})
	if err != nil {
		t.Fatalf("Trigger #2 (debounce) failed: %v", err)
	}
	if !tr2.CoalescedByDebounce || tr2.BundleID != tr1.BundleID || tr2.RemainingRuns != 1 {
		t.Fatalf("expected debounce coalesce to %s remaining=1, got %+v", tr1.BundleID, tr2)
	}

	// 3. Advance clock past 20s -> consumes 2nd run of quota; 4th trigger hits ErrBudgetExceeded!
	timeMu.Lock()
	curTime = curTime.Add(25 * time.Second)
	timeMu.Unlock()

	tr3, err := orch.Trigger(h.ctx, verify.TriggerRequest{
		RepoID:      h.repo.ID,
		StackID:     patch.StackID,
		JJChangeID:  patch.JJChangeID,
		RevisionID:  patch.RevisionID,
		RunnerKind:  verify.RunnerRootlessContainer,
		TargetSuite: "unit",
		Claims:      claims,
	})
	if err != nil || tr3.CoalescedByDebounce || tr3.RemainingRuns != 0 || tr3.Status != domain.VerificationPassed {
		t.Fatalf("expected 2nd quota run passed with remaining=0, got %+v err=%v", tr3, err)
	}

	timeMu.Lock()
	curTime = curTime.Add(25 * time.Second)
	timeMu.Unlock()
	if _, err := orch.Trigger(h.ctx, verify.TriggerRequest{
		RepoID:      h.repo.ID,
		StackID:     patch.StackID,
		JJChangeID:  patch.JJChangeID,
		RevisionID:  patch.RevisionID,
		RunnerKind:  verify.RunnerRootlessContainer,
		TargetSuite: "unit",
		Claims:      claims,
	}); !errors.Is(err, domain.ErrBudgetExceeded) {
		t.Fatalf("expected ErrBudgetExceeded when max_verification_runs exhausted, got %v", err)
	}

	// 4. Async webhook trigger + callback IngestBundle + Shutdown.
	_, cleanClaims2, patch2 := h.seedChange("src/ext.go", "package src\nfunc Ext() {}\n")
	trExt, err := orch.Trigger(h.ctx, verify.TriggerRequest{
		RepoID:      h.repo.ID,
		StackID:     patch2.StackID,
		JJChangeID:  patch2.JJChangeID,
		RevisionID:  patch2.RevisionID,
		RunnerKind:  verify.RunnerExternalWebhook,
		TargetSuite: "ci-integration",
		Claims:      cleanClaims2,
	})
	if err != nil || trExt.Status != domain.VerificationPending {
		t.Fatalf("expected pending async webhook bundle, got %+v err=%v", trExt, err)
	}

	cbTok, err := whProv.IssueCallbackToken(trExt.BundleID, h.repo.ID, 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !orch.VerifyCallbackToken(trExt.BundleID, cbTok) {
		t.Fatalf("expected VerifyCallbackToken true")
	}
	exitZero := 0
	dur := int64(320)
	ingested, err := orch.IngestBundle(h.ctx, verify.IngestRequest{
		BundleID:      trExt.BundleID,
		CallbackToken: cbTok,
		Status:        domain.VerificationPassed,
		ExitCode:      &exitZero,
		DurationMS:    &dur,
		TestsTotal:    12,
		TestsPassed:   12,
		Stdout:        []byte("all 12 integration tests passed"),
	})
	if err != nil || ingested.Status != domain.VerificationPassed || ingested.StdoutBlobSHA256 == nil {
		t.Fatalf("expected IngestBundle passed with stdout blob, got %+v err=%v", ingested, err)
	}

	// Tainted token blocking external_webhook + recording verify.tainted_blocked audit.
	if err := h.tokens.MarkTainted(h.ctx, cleanClaims2.TokenID, domain.TaintTainted, "read external issue", auth.AuditMeta{}); err != nil {
		t.Fatal(err)
	}
	if _, err := orch.Trigger(h.ctx, verify.TriggerRequest{
		RepoID:              h.repo.ID,
		StackID:             patch2.StackID,
		JJChangeID:          patch2.JJChangeID,
		RevisionID:          patch2.RevisionID,
		RunnerKind:          verify.RunnerExternalWebhook,
		TargetSuite:         "blocked-ci",
		Claims:              cleanClaims2,
		ForceBypassDebounce: true,
	}); !errors.Is(err, domain.ErrTaintedForbidden) {
		t.Fatalf("expected ErrTaintedForbidden for tainted external_webhook, got %v", err)
	}

	// Tainted container async run downgrades network & shuts down gracefully.
	trAsync, err := orch.Trigger(h.ctx, verify.TriggerRequest{
		RepoID:              h.repo.ID,
		StackID:             patch2.StackID,
		JJChangeID:          patch2.JJChangeID,
		RevisionID:          patch2.RevisionID,
		RunnerKind:          verify.RunnerRootlessContainer,
		NetworkMode:         verify.NetworkAllowlistProxy,
		TargetSuite:         "async-tainted",
		Claims:              cleanClaims2,
		Async:               true,
		ForceBypassDebounce: true,
	})
	if err != nil {
		t.Fatalf("async container trigger failed: %v", err)
	}
	if trAsync.Bundle.NetworkPolicy != domain.NetworkPolicyNone {
		t.Fatalf("expected tainted network policy downgraded to none, got %s", trAsync.Bundle.NetworkPolicy)
	}

	sdCtx, cancelSD := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelSD()
	if err := orch.Shutdown(sdCtx); err != nil {
		t.Fatalf("Orchestrator Shutdown timed out: %v", err)
	}
}

func TestBundlePayload_PendingNullableFieldsAndSnapshotCapableContract(t *testing.T) {
	// Verify BundlePayload encodes null exit_code, duration_ms, started_at, finished_at in pending state.
	payload := verify.BundlePayload{
		ID:                domain.MustNewID(),
		RepoID:            domain.MustNewID(),
		StackID:           domain.MustNewID(),
		JJChangeID:        "kmnoqrstuvwxzykmnoqrstuvwxzykmno",
		RevisionID:        domain.MustNewID(),
		TreeSHA:           strings.Repeat("a", 40),
		RunnerKind:        verify.RunnerRootlessContainer,
		Status:            domain.VerificationPending,
		EnvironmentDigest: "pending",
		NetworkPolicy:     verify.NetworkNone,
		Command:           []string{"go", "test", "./..."},
		TestSummary:       verify.TestSummaryPayload{},
		CoverageDelta:     verify.CoverageDeltaPayload{},
		Flaky:             verify.FlakyReportPayload{},
		Artifacts:         []verify.BundleArtifactPayload{},
		AttestationFormat: domain.AttestationNone,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	for _, nullableKey := range []string{"exit_code", "duration_ms", "started_at", "finished_at", "intent_id", "agent_run_id", "dagger_cache_hit_ratio", "attestation_blob_sha256"} {
		v, present := m[nullableKey]
		if !present || v != nil {
			t.Fatalf("expected key %q to be explicitly present as null in pending BundlePayload, got present=%v val=%v", nullableKey, present, v)
		}
	}

	// Verify SnapshotCapableProvider contract extends SandboxProvider cleanly.
	var p verify.SandboxProvider = verify.NewRootlessContainerProvider(nil)
	if _, ok := p.(verify.SnapshotCapableProvider); ok {
		t.Fatalf("v0.1 RootlessContainerProvider should not claim SnapshotCapableProvider")
	}
}

func TestFlakyDetector_HistoricalPassRateAndPriorFail(t *testing.T) {
	h := newVerifyHarness(t)
	_, _, patch := h.seedChange("src/flaky.go", "package src\n")
	now := domain.NowUTC()

	// Seed 4 historical runs for suite "e2e": 3 passed, 1 failed (last one on different tree, plus 1 failed on current tree).
	for i := 0; i < 4; i++ {
		st := domain.VerificationPassed
		tree := fmt.Sprintf("0123456789abcdef0123456789abcdef012345%02d", i)
		if i == 3 {
			st = domain.VerificationFailed
			tree = patch.TreeSHA
		}
		if err := h.store.CreateVerificationBundle(h.ctx, &domain.VerificationBundle{
			ID:                domain.MustNewID(),
			RepoID:            h.repo.ID,
			StackID:           patch.StackID,
			ChangeID:          patch.ChangeID,
			ChangeRevisionID:  patch.RevisionID,
			CommitSHA:         patch.CommitSHA,
			TreeSHA:           tree,
			RunnerKind:        domain.RunnerRootlessContainer,
			Status:            st,
			EnvironmentDigest: "oci://img",
			NetworkPolicy:     domain.NetworkPolicyNone,
			Command:           []string{"verset-verify", "--suite=e2e"},
			FlakyTests:        []string{"TestRaceySocket"},
			SASTSummaryJSON:   `{"target_suite":"e2e"}`,
			Artifacts:         []domain.VerificationArtifact{},
			AttestationFormat: domain.AttestationNone,
			CreatedAt:         now,
			UpdatedAt:         now,
		}); err != nil {
			t.Fatal(err)
		}
	}

	det := verify.NewFlakyDetector(20)

	// Case 1: Subsequent pass on same tree_sha after prior failed bundle -> flips to VerificationFlaky with pass rate 0.75.
	assessPassAfterFail := det.Evaluate(h.ctx, h.store, h.repo.ID, domain.MustNewID(), patch.ChangeID, patch.TreeSHA, "e2e", true, 0, nil)
	if assessPassAfterFail.RecommendedStatus != domain.VerificationFlaky || !assessPassAfterFail.Report.IsFlaky {
		t.Fatalf("expected VerificationFlaky after same-tree prior failure, got %+v", assessPassAfterFail)
	}
	if assessPassAfterFail.Report.HistoricalPassRate == nil || *assessPassAfterFail.Report.HistoricalPassRate != 0.75 {
		t.Fatalf("expected historical_pass_rate=0.75, got %v", assessPassAfterFail.Report.HistoricalPassRate)
	}

	// Case 2: Failing run referencing historically flaky test name reports flaky confidence >= 0.75.
	assessHistFail := det.Evaluate(h.ctx, h.store, h.repo.ID, domain.MustNewID(), patch.ChangeID, "ffffffffffffffffffffffffffffffffffffffff", "e2e", false, 0, []verify.FailedTestDetail{{Name: "TestRaceySocket", Message: "timeout"}})
	if !assessHistFail.Report.IsFlaky || assessHistFail.Report.FlakyConfidence < 0.75 {
		t.Fatalf("expected high flaky confidence on historically flaky test name, got %+v", assessHistFail)
	}
}
