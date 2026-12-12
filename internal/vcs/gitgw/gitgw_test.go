package gitgw_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/verset-dev/verset/internal/auth"
	"github.com/verset-dev/verset/internal/config"
	"github.com/verset-dev/verset/internal/domain"
	"github.com/verset-dev/verset/internal/store/sqlite"
	"github.com/verset-dev/verset/internal/vcs/gitgw"
	"github.com/verset-dev/verset/internal/vcs/jjengine"
)

func TestMain(m *testing.M) {
	if len(os.Args) >= 3 && os.Args[1] == "internal-hook" {
		if err := gitgw.RunInternalHook(context.Background(), os.Args[2], os.Args[3:], os.Stdin, os.Stdout, os.Stderr); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type gwHarness struct {
	t          *testing.T
	ctx        context.Context
	cancel     context.CancelFunc
	cfg        *config.Config
	store      *sqlite.Store
	tokens     *auth.TokenService
	engine     *jjengine.Service
	hooks      *gitgw.HookServer
	httpHandler *gitgw.HTTPHandler
	httpSrv    *httptest.Server
	sshSrv     *gitgw.SSHServer
	user       *domain.User
	viewer     *domain.User
	agent      *domain.AgentIdentity
	repo       *domain.Repository
	vspToken   string
}

func newGatewayHarness(t *testing.T, policy *domain.RepoPolicy) *gwHarness {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())

	rootDir := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.DataDir = filepath.Join(rootDir, "data")
	cfg.SSHAddr = "127.0.0.1:0"
	cfg.BaseURL = "http://127.0.0.1:8080"
	cfg.SQLiteBusyTimeoutMS = 10000

	store, err := sqlite.Open(ctx, cfg)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("store.Migrate: %v", err)
	}

	exePath, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	eng, err := jjengine.NewEngine(
		ctx,
		cfg,
		store,
		jjengine.WithLeaseTTL(30*time.Second),
		jjengine.WithHookBinary(exePath),
	)
	if err != nil {
		t.Fatalf("jjengine.NewEngine: %v", err)
	}

	tokens := auth.NewTokenServiceFromStore(store)

	now := domain.NowUTC()
	alice := &domain.User{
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
	if err := store.CreateUser(ctx, alice); err != nil {
		t.Fatalf("CreateUser(alice): %v", err)
	}

	viewer := &domain.User{
		ID:                domain.MustNewID(),
		Username:          "viewer",
		Email:             "viewer@verset.dev",
		DisplayName:       "Viewer",
		Role:              domain.UserRoleViewer,
		IsActive:          true,
		SSHPublicKeysJSON: "[]",
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := store.CreateUser(ctx, viewer); err != nil {
		t.Fatalf("CreateUser(viewer): %v", err)
	}

	agent := &domain.AgentIdentity{
		ID:            domain.MustNewID(),
		OwnerUserID:   &alice.ID,
		Slug:          "claude-code",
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

	effectivePolicy := domain.DefaultRepoPolicy()
	if policy != nil {
		effectivePolicy = *policy
	}
	policyBytes, _ := json.Marshal(effectivePolicy)

	repoID := domain.MustNewID()
	repo := &domain.Repository{
		ID:               repoID,
		OwnerID:          alice.ID,
		OwnerSlug:        alice.Username,
		Name:             "demo",
		Description:      "gateway test repo",
		Visibility:       domain.VisibilityPrivate,
		DefaultBranch:    "main",
		StorageRelPath:   "repos/" + repoID,
		AgentsMDCached:   "",
		PolicyJSON:       string(policyBytes),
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

	// Pre-plant a stale socket file to verify HookServer removes stale sockets cleanly on Start.
	if err := os.MkdirAll(cfg.TmpDir(), 0o750); err != nil {
		t.Fatalf("MkdirAll tmp: %v", err)
	}
	staleLn, err := net.Listen("unix", filepath.Join(cfg.TmpDir(), "control.sock"))
	if err != nil {
		t.Fatalf("create stale socket: %v", err)
	}
	if ul, ok := staleLn.(*net.UnixListener); ok {
		ul.SetUnlinkOnClose(false)
	}
	_ = staleLn.Close()

	hooks, err := gitgw.NewHookServer(cfg, eng, exePath)
	if err != nil {
		t.Fatalf("NewHookServer: %v", err)
	}
	if err := hooks.Start(ctx); err != nil {
		t.Fatalf("hooks.Start: %v", err)
	}

	deps := gitgw.GatewayDeps{
		Config: cfg,
		Repos:  store,
		Users:  store,
		Tokens: tokens,
		Audits: store,
		Hooks:  hooks,
	}

	httpHandler, err := gitgw.NewHTTPHandler(deps)
	if err != nil {
		t.Fatalf("NewHTTPHandler: %v", err)
	}
	httpSrv := httptest.NewServer(httpHandler)
	cfg.BaseURL = httpSrv.URL

	sshSrv, err := gitgw.NewSSHServer(deps)
	if err != nil {
		t.Fatalf("NewSSHServer: %v", err)
	}
	if err := sshSrv.Start(ctx); err != nil {
		t.Fatalf("sshSrv.Start: %v", err)
	}

	patRes, err := tokens.MintCapabilityToken(ctx, auth.MintTokenRequest{
		TokenKind:  domain.TokenKindHumanCLIPAT,
		OperatorID: alice.ID,
		Scopes:     domain.CloneDefaultCapabilityScopes(),
	})
	if err != nil {
		t.Fatalf("MintCapabilityToken(vsp): %v", err)
	}

	t.Cleanup(func() {
		httpSrv.Close()
		_ = sshSrv.Close()
		_ = hooks.Close()
		cancel()
		_ = store.Close()
	})

	h := &gwHarness{
		t:           t,
		ctx:         ctx,
		cancel:      cancel,
		cfg:         cfg,
		store:       store,
		tokens:      tokens,
		engine:      eng,
		hooks:       hooks,
		httpHandler: httpHandler,
		httpSrv:     httpSrv,
		sshSrv:      sshSrv,
		user:        alice,
		viewer:      viewer,
		agent:       agent,
		repo:        repo,
		vspToken:    patRes.PlaintextToken,
	}
	return h
}

func (h *gwHarness) createApprovedIntent(title string) *domain.Intent {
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

func (h *gwHarness) mintVSC(intentID *string, writeGlobs []string, allowedBranches []string, taint domain.TaintState) string {
	h.t.Helper()
	res, err := h.tokens.MintCapabilityToken(h.ctx, auth.MintTokenRequest{
		TokenKind:       domain.TokenKindAgentCapability,
		OperatorID:      h.user.ID,
		AgentIdentityID: &h.agent.ID,
		RepoID:          &h.repo.ID,
		IntentID:        intentID,
		Scopes:          domain.CloneDefaultCapabilityScopes(),
		WritePathGlobs:  writeGlobs,
		AllowedBranches: allowedBranches,
	})
	if err != nil {
		h.t.Fatalf("MintCapabilityToken(vsc): %v", err)
	}
	if taint != "" && taint != domain.TaintClean {
		if err := h.tokens.MarkTainted(h.ctx, res.Token.ID, taint, "test_taint", auth.AuditMeta{}); err != nil {
			h.t.Fatalf("MarkTainted: %v", err)
		}
	}
	return res.PlaintextToken
}

func (h *gwHarness) httpURL(token string) string {
	base := strings.TrimPrefix(h.httpSrv.URL, "http://")
	if token == "" {
		return fmt.Sprintf("http://%s/%s/%s.git", base, h.repo.OwnerSlug, h.repo.Name)
	}
	return fmt.Sprintf("http://x-access-token:%s@%s/%s/%s.git", token, base, h.repo.OwnerSlug, h.repo.Name)
}

func (h *gwHarness) sshURL() string {
	return fmt.Sprintf("ssh://git@%s/%s/%s.git", h.sshSrv.Addr(), h.repo.OwnerSlug, h.repo.Name)
}

func (h *gwHarness) seedMainCommit(files map[string]string) {
	h.t.Helper()
	work := filepath.Join(h.t.TempDir(), "seed")
	runGitCmd(h.t, "", nil, "init", "--initial-branch=main", work)
	for rel, content := range files {
		full := filepath.Join(work, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			h.t.Fatalf("mkdir seed file: %v", err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			h.t.Fatalf("write seed file: %v", err)
		}
	}
	runGitCmd(h.t, work, nil, "add", ".")
	runGitCmd(h.t, work, nil, "commit", "-m", "Initial commit")
	runGitCmd(h.t, work, nil, "remote", "add", "origin", h.httpURL(h.vspToken))
	runGitCmd(h.t, work, nil, "push", "-u", "origin", "main")
}

func runGitCmd(t *testing.T, dir string, extraEnv []string, args ...string) string {
	t.Helper()
	out, err := runGitCmdErr(dir, extraEnv, args...)
	if err != nil {
		t.Fatalf("git %v failed: %v\noutput:\n%s", args, err, out)
	}
	return out
}

func runGitCmdErr(dir string, extraEnv []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	fullArgs := append([]string{"-c", "user.name=Alice", "-c", "user.email=alice@verset.dev"}, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	if dir != "" {
		cmd.Dir = dir
	}
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.TempDir(),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_TERMINAL_PROMPT=0",
	}
	env = append(env, extraEnv...)
	cmd.Env = env

	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return buf.String(), err
}

func attachSSHKeyForUser(t *testing.T, h *gwHarness, user *domain.User) (privKeyPath string, knownHostsPath string, clientSigner ssh.Signer) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate client ssh key: %v", err)
	}
	pemBlock, err := ssh.MarshalPrivateKey(priv, "test-client")
	if err != nil {
		t.Fatalf("marshal client ssh key: %v", err)
	}
	privKeyPath = filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(privKeyPath, pem.EncodeToMemory(pemBlock), 0o600); err != nil {
		t.Fatalf("write client ssh key: %v", err)
	}

	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatalf("NewPublicKey: %v", err)
	}
	fp := ssh.FingerprintSHA256(sshPub)
	keyEntryJSON, _ := json.Marshal([]map[string]string{{
		"title":       "test-ed25519",
		"fingerprint": fp,
		"public_key":  strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub))),
	}})
	user.SSHPublicKeysJSON = string(keyEntryJSON)
	user.UpdatedAt = domain.NowUTC()
	if err := h.store.UpdateUser(h.ctx, user); err != nil {
		t.Fatalf("UpdateUser ssh key: %v", err)
	}

	_, port, err := net.SplitHostPort(h.sshSrv.Addr())
	if err != nil {
		t.Fatalf("SplitHostPort(%q): %v", h.sshSrv.Addr(), err)
	}
	hostPubLine := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(h.sshSrv.HostPublicKey())))
	knownHostsPath = filepath.Join(filepath.Dir(privKeyPath), "known_hosts")
	knownEntry := fmt.Sprintf("[127.0.0.1]:%s %s\n", port, hostPubLine)
	if err := os.WriteFile(knownHostsPath, []byte(knownEntry), 0o600); err != nil {
		t.Fatalf("write known_hosts: %v", err)
	}

	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatalf("NewSignerFromKey: %v", err)
	}
	return privKeyPath, knownHostsPath, signer
}

func sshGitEnv(privPath, knownHostsPath, port string) []string {
	cmd := fmt.Sprintf(
		"ssh -i %s -p %s -o StrictHostKeyChecking=yes -o UserKnownHostsFile=%s -o GlobalKnownHostsFile=/dev/null -o IdentitiesOnly=yes -o BatchMode=yes",
		privPath, port, knownHostsPath,
	)
	return []string{"GIT_SSH_COMMAND=" + cmd}
}

func assertNoLeaseLeaks(t *testing.T, h *gwHarness) {
	t.Helper()
	ctx, cancel := context.WithTimeout(h.ctx, 2*time.Second)
	defer cancel()
	lease, err := h.engine.BeginPushLease(ctx, jjengine.PushLeaseRequest{
		RepoID:     h.repo.ID,
		OperatorID: h.user.ID,
	})
	if err != nil {
		t.Fatalf("expected zero leaked locks, BeginPushLease failed: %v", err)
	}
	if err := h.engine.AbortPushLease(ctx, lease.PushTxID); err != nil {
		t.Fatalf("AbortPushLease cleanup check: %v", err)
	}
}

func TestHookSocketPermissionsAndStaleCleanup(t *testing.T) {
	h := newGatewayHarness(t, nil)

	info, err := os.Stat(h.hooks.SocketPath())
	if err != nil {
		t.Fatalf("stat control.sock: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("control.sock perm = %04o, want 0600", perm)
	}
	if info.Mode()&os.ModeSocket == 0 {
		t.Fatalf("control.sock is not a unix socket")
	}

	// Verify SSH host key created at $VERSET_DATA_DIR/ssh_host_ed25519_key with 0600 perm.
	wantHostKey := filepath.Join(h.cfg.DataDir, "ssh_host_ed25519_key")
	if h.sshSrv.HostKeyPath() != wantHostKey {
		t.Fatalf("host key path = %q, want %q", h.sshSrv.HostKeyPath(), wantHostKey)
	}
	hkInfo, err := os.Stat(wantHostKey)
	if err != nil {
		t.Fatalf("stat host key: %v", err)
	}
	if hkInfo.Mode().Perm() != 0o600 {
		t.Fatalf("ssh_host_ed25519_key perm = %04o, want 0600", hkInfo.Mode().Perm())
	}

	// Ensure reloading existing SSH host key yields identical public key fingerprint.
	sshSrv2, err := gitgw.NewSSHServer(gitgw.GatewayDeps{
		Config: h.cfg,
		Repos:  h.store,
		Users:  h.store,
		Tokens: h.tokens,
		Hooks:  h.hooks,
	})
	if err != nil {
		t.Fatalf("reload NewSSHServer: %v", err)
	}
	if ssh.FingerprintSHA256(sshSrv2.HostPublicKey()) != ssh.FingerprintSHA256(h.sshSrv.HostPublicKey()) {
		t.Fatalf("reloaded SSH host key fingerprint changed")
	}
}

func TestSmartHTTPClonePushVSPAndVSC(t *testing.T) {
	policy := domain.DefaultRepoPolicy()
	policy.RequirePlanGate = true
	h := newGatewayHarness(t, &policy)

	// Unauthenticated private repo info/refs must return 401 with Basic challenge header.
	resp, err := http.Get(h.httpURL("") + "/info/refs?service=git-upload-pack")
	if err != nil {
		t.Fatalf("GET unauth info/refs: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated private read status = %d, want 401", resp.StatusCode)
	}
	if got := resp.Header.Get("WWW-Authenticate"); got != `Basic realm="Verset Git"` {
		t.Fatalf("WWW-Authenticate = %q, want Basic realm=\"Verset Git\"", got)
	}

	// Unauthenticated write to public repo must also return 401.
	h.seedMainCommit(map[string]string{
		"README.md":  "# Verset\n",
		"src/app.go": "package main\nfunc main() {}\n",
	})

	// Test real `git clone` over protocol.version=1 and protocol.version=2 with vsp_.
	cloneV1 := filepath.Join(t.TempDir(), "clone-v1")
	runGitCmd(t, "", nil, "-c", "protocol.version=1", "clone", h.httpURL(h.vspToken), cloneV1)
	if _, err := os.Stat(filepath.Join(cloneV1, "src", "app.go")); err != nil {
		t.Fatalf("clone-v1 missing src/app.go: %v", err)
	}

	cloneV2 := filepath.Join(t.TempDir(), "clone-v2")
	runGitCmd(t, "", nil, "-c", "protocol.version=2", "clone", h.httpURL(h.vspToken), cloneV2)
	if _, err := os.Stat(filepath.Join(cloneV2, "README.md")); err != nil {
		t.Fatalf("clone-v2 missing README.md: %v", err)
	}

	// Test gzip-decompressed Smart HTTP upload-pack explicitly against endpoint.
	var rawAdvertise bytes.Buffer
	reqAdv, _ := http.NewRequest(http.MethodGet, h.httpURL("")+"/info/refs?service=git-upload-pack", nil)
	reqAdv.Header.Set("Authorization", "Bearer "+h.vspToken)
	respAdv, err := http.DefaultClient.Do(reqAdv)
	if err != nil {
		t.Fatalf("Bearer info/refs: %v", err)
	}
	_, _ = io.Copy(&rawAdvertise, respAdv.Body)
	_ = respAdv.Body.Close()
	if respAdv.StatusCode != http.StatusOK || !strings.Contains(rawAdvertise.String(), "refs/heads/main") {
		t.Fatalf("Bearer info/refs status=%d body=%q", respAdv.StatusCode, rawAdvertise.String())
	}

	// Verify gzip request body handling on POST /git-upload-pack.
	var gzBuf bytes.Buffer
	gzw := gzip.NewWriter(&gzBuf)
	_, _ = gzw.Write([]byte("0000"))
	_ = gzw.Close()
	gzReq, _ := http.NewRequest(http.MethodPost, h.httpURL("")+"/git-upload-pack", &gzBuf)
	gzReq.Header.Set("Authorization", "Bearer "+h.vspToken)
	gzReq.Header.Set("Content-Type", "application/x-git-upload-pack-request")
	gzReq.Header.Set("Content-Encoding", "gzip")
	gzResp, err := http.DefaultClient.Do(gzReq)
	if err != nil {
		t.Fatalf("gzip git-upload-pack: %v", err)
	}
	_ = gzResp.Body.Close()
	if gzResp.StatusCode != http.StatusOK {
		t.Fatalf("gzip git-upload-pack status = %d, want 200", gzResp.StatusCode)
	}

	// Agent vsc_ token bound to approved intent and `src/**` pushes a large (>64 KiB) change over Smart HTTP.
	intent := h.createApprovedIntent("Implement agent feature")
	vsc := h.mintVSC(&intent.ID, []string{"src/**"}, []string{"feat/agent-work"}, domain.TaintClean)

	runGitCmd(t, cloneV2, nil, "checkout", "-b", "feat/agent-work")
	largeContent := strings.Repeat("// line of generated go code\n", 3000)
	if err := os.WriteFile(filepath.Join(cloneV2, "src", "big.go"), []byte("package main\n"+largeContent), 0o644); err != nil {
		t.Fatalf("write big.go: %v", err)
	}
	runGitCmd(t, cloneV2, nil, "add", "src/big.go")
	runGitCmd(t, cloneV2, nil, "commit", "-m", "Agent feature implementation")
	runGitCmd(t, cloneV2, nil, "-c", "http.extraHeader=Authorization: Bearer "+vsc, "remote", "set-url", "origin", h.httpURL(""))
	pushOut := runGitCmd(t, cloneV2, nil, "-c", "http.extraHeader=Authorization: Bearer "+vsc, "push", "origin", "feat/agent-work")
	if !strings.Contains(pushOut, "review stack") {
		t.Fatalf("expected review stack URL in push stderr, got:\n%s", pushOut)
	}

	stacks, _, err := h.store.ListStacksByRepo(h.ctx, h.repo.ID, nil, "", 50)
	if err != nil {
		t.Fatalf("ListStacksByRepo: %v", err)
	}
	if len(stacks) != 1 || stacks[0].SourceRef == nil || *stacks[0].SourceRef != "refs/heads/feat/agent-work" {
		t.Fatalf("unexpected stacks: %+v", stacks)
	}

	// Public repo allows anonymous clone while still rejecting unauthenticated push.
	h.repo.Visibility = domain.VisibilityPublic
	h.repo.UpdatedAt = domain.NowUTC()
	if err := h.store.UpdateRepository(h.ctx, h.repo); err != nil {
		t.Fatalf("UpdateRepository(public): %v", err)
	}
	anonClone := filepath.Join(t.TempDir(), "anon-clone")
	runGitCmd(t, "", nil, "clone", h.httpURL(""), anonClone)

	if err := os.WriteFile(filepath.Join(anonClone, "src", "anon.txt"), []byte("nope"), 0o644); err != nil {
		t.Fatalf("write anon file: %v", err)
	}
	runGitCmd(t, anonClone, nil, "add", ".")
	runGitCmd(t, anonClone, nil, "commit", "-m", "anon")
	if _, err := runGitCmdErr(anonClone, nil, "push", "origin", "HEAD:refs/heads/anon"); err == nil {
		t.Fatalf("expected anonymous push on public repo to fail")
	}

	assertNoLeaseLeaks(t, h)
}

func TestSmartHTTPAgitFlowAndPushOptions(t *testing.T) {
	policy := domain.DefaultRepoPolicy()
	policy.RequirePlanGate = false
	h := newGatewayHarness(t, &policy)
	h.seedMainCommit(map[string]string{
		"README.md":  "# AGit Repo\n",
		"src/lib.go": "package lib\n",
	})

	work := filepath.Join(t.TempDir(), "agit-work")
	runGitCmd(t, "", nil, "clone", h.httpURL(h.vspToken), work)

	// 1. Path-based AGit push: HEAD:refs/for/main/fix-auth-token with -o title=...
	if err := os.WriteFile(filepath.Join(work, "src", "auth.go"), []byte("package lib\nvar V = 1\n"), 0o644); err != nil {
		t.Fatalf("write auth.go: %v", err)
	}
	runGitCmd(t, work, nil, "add", "src/auth.go")
	runGitCmd(t, work, nil, "commit", "-m", "Add auth helper")

	out1 := runGitCmd(t, work, nil, "push", "origin", "HEAD:refs/for/main/fix-auth-token", "-o", "title=Fix auth token")
	if !strings.Contains(out1, "refs/verset/stacks/") || !strings.Contains(out1, "review stack") {
		t.Fatalf("expected rewritten refs/verset/stacks/ and review URL in AGit push output, got:\n%s", out1)
	}

	// 2. Subsequent commit to the same AGit target updates the existing ChangeStack without creating physical refs/for/*.
	if err := os.WriteFile(filepath.Join(work, "src", "auth.go"), []byte("package lib\nvar V = 2\n"), 0o644); err != nil {
		t.Fatalf("update auth.go: %v", err)
	}
	runGitCmd(t, work, nil, "add", "src/auth.go")
	runGitCmd(t, work, nil, "commit", "--amend", "-m", "Add auth helper v2")
	_ = runGitCmd(t, work, nil, "push", "origin", "HEAD:refs/for/main/fix-auth-token")

	// 3. Push-options AGit form: HEAD:refs/for/main -o topic=... -o title=... -o intent=...
	intent := h.createApprovedIntent("Approved AGit intent")
	vsc := h.mintVSC(nil, []string{"src/**"}, nil, domain.TaintClean)
	runGitCmd(t, work, nil, "checkout", "-b", "opt-branch", "origin/main")
	if err := os.WriteFile(filepath.Join(work, "src", "opts.go"), []byte("package lib\n"), 0o644); err != nil {
		t.Fatalf("write opts.go: %v", err)
	}
	runGitCmd(t, work, nil, "add", "src/opts.go")
	runGitCmd(t, work, nil, "commit", "-m", "Push options commit")

	outOpt := runGitCmd(
		t, work, nil,
		"-c", "http.extraHeader=Authorization: Bearer "+vsc,
		"push", h.httpURL(""), "HEAD:refs/for/main",
		"-o", "topic=opt-stack",
		"-o", "title=Options Driven Stack",
		"-o", "intent="+intent.ID,
	)
	if !strings.Contains(outOpt, "refs/verset/stacks/") {
		t.Fatalf("expected refs/verset/stacks/ in push-option AGit output, got:\n%s", outOpt)
	}

	// Verify bare repo has NO refs/for/* refs and DOES have refs/verset/stacks/*.
	gitDir := filepath.Join(h.cfg.ReposDir(), h.repo.ID, "repo.git")
	refsOut := runGitCmd(t, "", nil, "--git-dir="+gitDir, "show-ref")
	if strings.Contains(refsOut, "refs/for/") {
		t.Fatalf("bare repo must not store physical refs/for/* refs:\n%s", refsOut)
	}
	if !strings.Contains(refsOut, "refs/verset/stacks/") {
		t.Fatalf("bare repo missing refs/verset/stacks/* export refs:\n%s", refsOut)
	}

	// Verify IntentID and ChangeRevisions persisted cleanly.
	optStack, err := h.store.GetOpenStackBySourceRef(h.ctx, h.repo.ID, "refs/for/main/opt-stack")
	if err != nil {
		t.Fatalf("GetOpenStackBySourceRef(opt-stack): %v", err)
	}
	if optStack.SourceKind != domain.StackSourceAGit || optStack.Title != "Options Driven Stack" {
		t.Fatalf("unexpected optStack: %+v", optStack)
	}
	if optStack.IntentID == nil || *optStack.IntentID != intent.ID {
		t.Fatalf("optStack.IntentID = %v, want %s", optStack.IntentID, intent.ID)
	}

	fixStack, err := h.store.GetOpenStackBySourceRef(h.ctx, h.repo.ID, "refs/for/main/fix-auth-token")
	if err != nil {
		t.Fatalf("GetOpenStackBySourceRef(fix-auth-token): %v", err)
	}
	fixChanges, err := h.store.ListChangesByStack(h.ctx, fixStack.ID)
	if err != nil || len(fixChanges) != 1 {
		t.Fatalf("ListChangesByStack: %v, len=%d", err, len(fixChanges))
	}
	revs, err := h.store.ListChangeRevisions(h.ctx, fixChanges[0].ID)
	if err != nil || len(revs) < 2 {
		t.Fatalf("expected >= 2 revisions after amend push, got len=%d err=%v", len(revs), err)
	}

	// 4. Mixed push (standard branch + refs/for/...) commits atomically once without double-commit error.
	runGitCmd(t, work, nil, "checkout", "-b", "mixed-feat", "origin/main")
	if err := os.WriteFile(filepath.Join(work, "src", "mixed.go"), []byte("package lib\n// mixed\n"), 0o644); err != nil {
		t.Fatalf("write mixed.go: %v", err)
	}
	runGitCmd(t, work, nil, "add", "src/mixed.go")
	runGitCmd(t, work, nil, "commit", "-m", "Mixed branch and agit")
	runGitCmd(t, work, nil, "push", "origin", "mixed-feat:refs/heads/mixed-feat", "HEAD:refs/for/main/mixed-topic")

	mixedStack, err := h.store.GetOpenStackBySourceRef(h.ctx, h.repo.ID, "refs/for/main/mixed-topic")
	if err != nil || mixedStack == nil {
		t.Fatalf("expected mixed AGit stack to persist, got err=%v", err)
	}

	assertNoLeaseLeaks(t, h)
}

func TestSSHEd25519ClonePushAndHardening(t *testing.T) {
	policy := domain.DefaultRepoPolicy()
	policy.RequirePlanGate = false
	h := newGatewayHarness(t, &policy)
	h.seedMainCommit(map[string]string{
		"README.md": "# SSH Repo\n",
	})

	privPath, knownHostsPath, aliceSigner := attachSSHKeyForUser(t, h, h.user)
	_, port, _ := net.SplitHostPort(h.sshSrv.Addr())
	sshEnv := sshGitEnv(privPath, knownHostsPath, port)

	// Real OpenSSH `git clone` over protocol v2 and push (branch + AGit).
	sshClone := filepath.Join(t.TempDir(), "ssh-clone")
	runGitCmd(t, "", sshEnv, "-c", "protocol.version=2", "clone", h.sshURL(), sshClone)
	if _, err := os.Stat(filepath.Join(sshClone, "README.md")); err != nil {
		t.Fatalf("ssh clone missing README.md: %v", err)
	}

	runGitCmd(t, sshClone, sshEnv, "checkout", "-b", "ssh-feat")
	if err := os.WriteFile(filepath.Join(sshClone, "hello.txt"), []byte("via ssh\n"), 0o644); err != nil {
		t.Fatalf("write hello.txt: %v", err)
	}
	runGitCmd(t, sshClone, sshEnv, "add", "hello.txt")
	runGitCmd(t, sshClone, sshEnv, "commit", "-m", "SSH feature commit")
	runGitCmd(t, sshClone, sshEnv, "push", "origin", "ssh-feat")

	sshAgitOut := runGitCmd(t, sshClone, sshEnv, "push", "origin", "HEAD:refs/for/main/ssh-review", "-o", "title=SSH AGit")
	if !strings.Contains(sshAgitOut, "refs/verset/stacks/") {
		t.Fatalf("expected AGit export ref over SSH, got:\n%s", sshAgitOut)
	}

	// Viewer user SSH key must be denied write access.
	viewerPriv, viewerKH, _ := attachSSHKeyForUser(t, h, h.viewer)
	viewerEnv := sshGitEnv(viewerPriv, viewerKH, port)
	if _, err := runGitCmdErr(sshClone, viewerEnv, "push", "origin", "HEAD:refs/heads/viewer-nope"); err == nil {
		t.Fatalf("expected UserRoleViewer SSH push to be denied")
	}

	// Direct SSH client hardening checks: reject PTY, shell, port forwarding, and exec injection.
	clientCfg := &ssh.ClientConfig{
		User:            "git",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(aliceSigner)},
		HostKeyCallback: ssh.FixedHostKey(h.sshSrv.HostPublicKey()),
		Timeout:         5 * time.Second,
	}
	sshClient, err := ssh.Dial("tcp", h.sshSrv.Addr(), clientCfg)
	if err != nil {
		t.Fatalf("ssh.Dial: %v", err)
	}
	defer func() { _ = sshClient.Close() }()

	// Reject tcpip-forward global request.
	if ok, _, _ := sshClient.SendRequest("tcpip-forward", true, ssh.Marshal(struct {
		Addr string
		Port uint32
	}{"127.0.0.1", 0})); ok {
		t.Fatalf("expected tcpip-forward to be rejected")
	}

	// Reject direct-tcpip forwarding channel.
	if _, _, err := sshClient.OpenChannel("direct-tcpip", ssh.Marshal(struct {
		DestAddr string
		DestPort uint32
		OrigAddr string
		OrigPort uint32
	}{"127.0.0.1", 80, "127.0.0.1", 12345})); err == nil {
		t.Fatalf("expected direct-tcpip channel to be rejected")
	}

	// Reject PTY and interactive shell on session channel.
	sess, err := sshClient.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if err := sess.RequestPty("xterm", 24, 80, ssh.TerminalModes{}); err == nil {
		t.Fatalf("expected PTY request to be rejected")
	}
	if err := sess.Setenv("LD_PRELOAD", "/tmp/evil.so"); err == nil {
		t.Fatalf("expected non-whitelisted env var LD_PRELOAD to be rejected")
	}
	if err := sess.Setenv("GIT_PROTOCOL", "version=2"); err != nil {
		t.Fatalf("expected GIT_PROTOCOL=version=2 env to be accepted: %v", err)
	}
	if err := sess.Shell(); err == nil {
		t.Fatalf("expected interactive shell to be rejected")
	}
	_ = sess.Close()

	// Reject shell-injection / traversal exec commands.
	for _, badCmd := range []string{
		"git-upload-pack '/alice/demo.git'; id",
		"git-upload-pack '$(whoami)/demo.git'",
		"git-upload-pack '../alice/demo.git'",
		"sh -c id",
	} {
		badSess, err := sshClient.NewSession()
		if err != nil {
			t.Fatalf("NewSession for %q: %v", badCmd, err)
		}
		if err := badSess.Run(badCmd); err == nil {
			_ = badSess.Close()
			t.Fatalf("expected malicious exec command %q to fail", badCmd)
		}
		_ = badSess.Close()
	}

	assertNoLeaseLeaks(t, h)
}

func TestPreReceiveSecurityGates(t *testing.T) {
	policy := domain.DefaultRepoPolicy()
	policy.RequirePlanGate = true
	policy.RequireHITLUntaintBeforeWrite = true
	h := newGatewayHarness(t, &policy)
	h.seedMainCommit(map[string]string{
		"README.md":  "# Root\n",
		"src/app.go": "package main\n",
	})

	intent := h.createApprovedIntent("Restricted write paths")
	vsc := h.mintVSC(&intent.ID, []string{"src/**"}, []string{"feat/bad-glob", "feat/smuggle", "feat/symlink-escape"}, domain.TaintClean)

	baseWork := filepath.Join(t.TempDir(), "security-work")
	runGitCmd(t, "", nil, "clone", h.httpURL(h.vspToken), baseWork)
	vscAuthHdr := "http.extraHeader=Authorization: Bearer " + vsc

	// 1. Unauthorized path outside WritePathGlobs (`docs/secret.md`).
	runGitCmd(t, baseWork, nil, "checkout", "-b", "feat/bad-glob", "origin/main")
	if err := os.MkdirAll(filepath.Join(baseWork, "docs"), 0o750); err != nil {
		t.Fatalf("mkdir docs: %v", err)
	}
	_ = os.WriteFile(filepath.Join(baseWork, "docs", "secret.md"), []byte("outside scope\n"), 0o644)
	runGitCmd(t, baseWork, nil, "add", "docs/secret.md")
	runGitCmd(t, baseWork, nil, "commit", "-m", "Outside glob")
	if out, err := runGitCmdErr(baseWork, nil, "-c", vscAuthHdr, "push", h.httpURL(""), "HEAD:refs/heads/feat/bad-glob"); err == nil {
		t.Fatalf("expected out-of-glob push to fail, output:\n%s", out)
	} else if !strings.Contains(out, "pre-receive rejected") {
		t.Fatalf("expected pre-receive path glob denial, got:\n%s", out)
	}

	// 2. DefaultDenyPathGlobs (.github/workflows/ci.yml) even if token had `**`.
	broadVSC := h.mintVSC(&intent.ID, []string{"**"}, []string{"feat/deny-workflow"}, domain.TaintClean)
	broadHdr := "http.extraHeader=Authorization: Bearer " + broadVSC
	runGitCmd(t, baseWork, nil, "checkout", "-b", "feat/deny-workflow", "origin/main")
	_ = os.MkdirAll(filepath.Join(baseWork, ".github", "workflows"), 0o750)
	_ = os.WriteFile(filepath.Join(baseWork, ".github", "workflows", "ci.yml"), []byte("name: pwn\n"), 0o644)
	runGitCmd(t, baseWork, nil, "add", ".github/workflows/ci.yml")
	runGitCmd(t, baseWork, nil, "commit", "-m", "Workflow edit")
	if out, err := runGitCmdErr(baseWork, nil, "-c", broadHdr, "push", h.httpURL(""), "HEAD:refs/heads/feat/deny-workflow"); err == nil {
		t.Fatalf("expected .github/workflows push to fail, output:\n%s", out)
	} else if !strings.Contains(out, "pre-receive rejected") {
		t.Fatalf("expected pre-receive deny glob denial, got:\n%s", out)
	}

	// 3. History smuggling: intermediate commit modifies README.md, tip reverts it and modifies src/ok.go.
	runGitCmd(t, baseWork, nil, "checkout", "-b", "feat/smuggle", "origin/main")
	_ = os.WriteFile(filepath.Join(baseWork, "README.md"), []byte("smuggled edit\n"), 0o644)
	runGitCmd(t, baseWork, nil, "add", "README.md")
	runGitCmd(t, baseWork, nil, "commit", "-m", "Intermediate forbidden touch")
	_ = os.WriteFile(filepath.Join(baseWork, "README.md"), []byte("# Root\n"), 0o644)
	_ = os.WriteFile(filepath.Join(baseWork, "src", "ok.go"), []byte("package main\n"), 0o644)
	runGitCmd(t, baseWork, nil, "add", "README.md", "src/ok.go")
	runGitCmd(t, baseWork, nil, "commit", "-m", "Revert forbidden file at tip")
	if out, err := runGitCmdErr(baseWork, nil, "-c", vscAuthHdr, "push", h.httpURL(""), "HEAD:refs/heads/feat/smuggle"); err == nil {
		t.Fatalf("expected history smuggling push to fail, output:\n%s", out)
	} else if !strings.Contains(out, "pre-receive rejected") {
		t.Fatalf("expected pre-receive smuggling denial, got:\n%s", out)
	}

	// 4. 120000 symlink escape: symlink inside src/** targeting ../../etc/passwd.
	runGitCmd(t, baseWork, nil, "checkout", "-b", "feat/symlink-escape", "origin/main")
	if err := os.Symlink("../../etc/passwd", filepath.Join(baseWork, "src", "leak")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	runGitCmd(t, baseWork, nil, "add", "src/leak")
	runGitCmd(t, baseWork, nil, "commit", "-m", "Add escaping symlink")
	if out, err := runGitCmdErr(baseWork, nil, "-c", vscAuthHdr, "push", h.httpURL(""), "HEAD:refs/heads/feat/symlink-escape"); err == nil {
		t.Fatalf("expected 120000 symlink escape push to fail, output:\n%s", out)
	} else if !strings.Contains(strings.ToLower(out), "symlink") {
		t.Fatalf("expected symlink escape error, got:\n%s", out)
	}

	// 5. Protected default branch push blocked for agent capability tokens.
	runGitCmd(t, baseWork, nil, "checkout", "-b", "feat/main-target", "origin/main")
	_ = os.WriteFile(filepath.Join(baseWork, "src", "safe.go"), []byte("package main\n"), 0o644)
	runGitCmd(t, baseWork, nil, "add", "src/safe.go")
	runGitCmd(t, baseWork, nil, "commit", "-m", "Touch src")
	if out, err := runGitCmdErr(baseWork, nil, "-c", broadHdr, "push", h.httpURL(""), "HEAD:refs/heads/main"); err == nil {
		t.Fatalf("expected agent push to main to fail, output:\n%s", out)
	} else if !strings.Contains(strings.ToLower(out), "protected") {
		t.Fatalf("expected protected branch error, got:\n%s", out)
	}

	// 6. Tainted token blocked before write when RequireHITLUntaintBeforeWrite=true.
	taintedVSC := h.mintVSC(&intent.ID, []string{"src/**"}, []string{"feat/tainted"}, domain.TaintTainted)
	taintedHdr := "http.extraHeader=Authorization: Bearer " + taintedVSC
	if out, err := runGitCmdErr(baseWork, nil, "-c", taintedHdr, "push", h.httpURL(""), "HEAD:refs/heads/feat/tainted"); err == nil {
		t.Fatalf("expected tainted agent push to fail, output:\n%s", out)
	} else if !strings.Contains(out, "403") {
		t.Fatalf("expected HTTP 403 tainted write block, got:\n%s", out)
	}

	// Confirm none of the rejected branches exist in repo.git and no push lease locks leaked.
	gitDir := filepath.Join(h.cfg.ReposDir(), h.repo.ID, "repo.git")
	refsOut := runGitCmd(t, "", nil, "--git-dir="+gitDir, "show-ref")
	for _, forbiddenRef := range []string{"feat/bad-glob", "feat/deny-workflow", "feat/smuggle", "feat/symlink-escape", "feat/tainted"} {
		if strings.Contains(refsOut, forbiddenRef) {
			t.Fatalf("rejected ref %q unexpectedly persisted in repo.git:\n%s", forbiddenRef, refsOut)
		}
	}
	assertNoLeaseLeaks(t, h)
}

func TestConcurrentMixedPushesAndApplyPatch(t *testing.T) {
	policy := domain.DefaultRepoPolicy()
	policy.RequirePlanGate = false
	h := newGatewayHarness(t, &policy)
	h.seedMainCommit(map[string]string{
		"README.md":   "# Concurrent Repo\n",
		"src/base.go": "package src\n",
	})

	// Seed a clean template clone so workers clone/branch locally fast.
	seedClone := filepath.Join(t.TempDir(), "template")
	runGitCmd(t, "", nil, "clone", h.httpURL(h.vspToken), seedClone)

	const totalWorkers = 20
	var wg sync.WaitGroup
	errs := make(chan error, totalWorkers)

	for i := 0; i < totalWorkers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if idx%4 == 0 {
				// 5 concurrent MCP-style ApplyPatch mutations against isolated ChangeStacks.
				_, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
					RepoID:     h.repo.ID,
					Title:      fmt.Sprintf("ApplyPatch worker %d", idx),
					PatchMode:  "file_ops",
					OperatorID: h.user.ID,
					FileOps: []jjengine.FileOp{{
						Op:      "upsert",
						Path:    fmt.Sprintf("src/patch_%02d.txt", idx),
						Content: fmt.Sprintf("patch content %d\n", idx),
					}},
				})
				if err != nil {
					errs <- fmt.Errorf("ApplyPatch worker %d: %w", idx, err)
				}
				return
			}

			// 15 concurrent real git pushes (alternating standard branches and AGit refs/for/...).
			work := filepath.Join(h.t.TempDir(), fmt.Sprintf("worker-%02d", idx))
			if out, err := runGitCmdErr("", nil, "clone", seedClone, work); err != nil {
				errs <- fmt.Errorf("worker %d local clone: %w: %s", idx, err, out)
				return
			}
			relPath := fmt.Sprintf("src/push_%02d.txt", idx)
			if err := os.MkdirAll(filepath.Join(work, filepath.Dir(relPath)), 0o750); err != nil {
				errs <- err
				return
			}
			if err := os.WriteFile(filepath.Join(work, relPath), []byte(fmt.Sprintf("worker %d\n", idx)), 0o644); err != nil {
				errs <- err
				return
			}
			if out, err := runGitCmdErr(work, nil, "add", relPath); err != nil {
				errs <- fmt.Errorf("worker %d add: %w: %s", idx, err, out)
				return
			}
			if out, err := runGitCmdErr(work, nil, "commit", "-m", fmt.Sprintf("Worker %d change", idx)); err != nil {
				errs <- fmt.Errorf("worker %d commit: %w: %s", idx, err, out)
				return
			}

			targetRef := fmt.Sprintf("HEAD:refs/heads/feat/worker-%02d", idx)
			args := []string{"push", h.httpURL(h.vspToken), targetRef}
			if idx%2 == 1 {
				targetRef = fmt.Sprintf("HEAD:refs/for/main/agit-%02d", idx)
				args = []string{"push", h.httpURL(h.vspToken), targetRef, "-o", fmt.Sprintf("title=AGit Worker %d", idx)}
			}
			if out, err := runGitCmdErr(work, nil, args...); err != nil {
				errs <- fmt.Errorf("worker %d git push (%s): %w\n%s", idx, targetRef, err, out)
			}
		}(i)
	}

	wg.Wait()
	close(errs)

	var failed []string
	for err := range errs {
		failed = append(failed, err.Error())
	}
	if len(failed) > 0 {
		t.Fatalf("concurrent push/ApplyPatch failures (%d/%d):\n%s", len(failed), totalWorkers, strings.Join(failed, "\n"))
	}

	stacks, _, err := h.store.ListStacksByRepo(h.ctx, h.repo.ID, nil, "", 100)
	if err != nil {
		t.Fatalf("ListStacksByRepo: %v", err)
	}
	if len(stacks) != totalWorkers {
		titles := make([]string, 0, len(stacks))
		for _, s := range stacks {
			ref := "<nil>"
			if s.SourceRef != nil {
				ref = *s.SourceRef
			}
			titles = append(titles, s.Title+"("+ref+")")
		}
		slices.Sort(titles)
		t.Fatalf("persisted ChangeStacks = %d, want %d; stacks=%v", len(stacks), totalWorkers, titles)
	}

	assertNoLeaseLeaks(t, h)
}
