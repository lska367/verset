package mcp_test

import (
	"bytes"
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
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/config"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/store/sqlite"
	"github.com/lska367/verset/internal/vcs/jjengine"
	vmcp "github.com/lska367/verset/internal/mcp"
)

type stubContextProvider struct{}

func (s *stubContextProvider) GetRepoMap(_ context.Context, req vmcp.RepoMapRequest) (*vmcp.RepoMapResult, error) {
	maxTok := req.MaxTokens
	if maxTok <= 0 {
		maxTok = 1500
	}
	return &vmcp.RepoMapResult{
		SnapshotID:      domain.MustNewID(),
		TreeSHA:         strings.Repeat("a", 40),
		CacheHit:        true,
		EstimatedTokens: min(120, maxTok),
		MaxTokens:       maxTok,
		Truncated:       false,
		OmittedFiles:    0,
		RepoMapText:     "src/app.go:\n  func Main() error",
		Entries: []vmcp.RepoMapFileEntry{{
			Path:      "src/app.go",
			Language:  "go",
			RankScore: 0.95,
			Symbols: []vmcp.RepoMapSymbol{{
				Kind:      "func",
				Name:      "Main",
				Signature: "func Main() error",
				Line:      3,
			}},
		}},
	}, nil
}

func (s *stubContextProvider) SearchLexical(_ context.Context, req vmcp.LexicalSearchRequest) (*vmcp.LexicalSearchResult, error) {
	return &vmcp.LexicalSearchResult{
		TreeSHA:              strings.Repeat("b", 40),
		EstimatedTokens:      64,
		Truncated:            false,
		TotalMatchesEstimate: 1,
		Matches: []vmcp.LexicalMatch{{
			Path:      "src/app.go",
			Line:      3,
			Snippet:   "func Main() error { return nil }",
			TrustTier: string(vmcp.TrustTierTrustedLocal),
		}},
	}, nil
}

func (s *stubContextProvider) ReadAgentsMD(_ context.Context, _ string, _ string, subpath string, _ int) (*vmcp.AgentsMDResult, error) {
	mdPath := "AGENTS.md"
	content := "# Root AGENTS\nFollow Go conventions."
	if subpath != "" {
		mdPath = subpath + "/AGENTS.md"
		content = "# Subdir AGENTS\nSubmodule rules."
	}
	return &vmcp.AgentsMDResult{
		Content:         content,
		Path:            mdPath,
		TreeSHA:         strings.Repeat("c", 40),
		TrustTier:       vmcp.TrustTierTrustedLocal,
		EstimatedTokens: 20,
		Truncated:       false,
	}, nil
}

type bearerRoundTripper struct {
	base     http.RoundTripper
	token    string
	onResp   func(string)
}

func (rt *bearerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	if rt.token != "" {
		clone.Header.Set("Authorization", "Bearer "+rt.token)
	}
	resp, err := rt.base.RoundTrip(clone)
	if err != nil || resp == nil || rt.onResp == nil || resp.Body == nil || req.Method != http.MethodPost {
		return resp, err
	}
	raw, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	if readErr == nil {
		rt.onResp(string(raw))
	}
	return resp, nil
}

type mcpHarness struct {
	t           *testing.T
	ctx         context.Context
	cfg         *config.Config
	store       *sqlite.Store
	blobs       *sqlite.BlobStore
	tokens      *auth.TokenService
	engine      *jjengine.Service
	svc         *vmcp.Service
	handler     *vmcp.HTTPHandler
	httpSrv     *httptest.Server
	alice       *domain.User
	bob         *domain.User
	agent       *domain.AgentIdentity
	repoAlice   *domain.Repository
	repoBob     *domain.Repository
	vspAlice    string
	wireMu      sync.Mutex
	lastWireStr string
}

func newMCPHarness(t *testing.T, policyOverride *domain.RepoPolicy) *mcpHarness {
	t.Helper()
	ctx := context.Background()
	cfg := config.DefaultConfig()
	cfg.DataDir = filepath.Join(t.TempDir(), "data")
	cfg.SQLiteBusyTimeoutMS = 10000

	store, err := sqlite.Open(ctx, cfg)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("store.Migrate: %v", err)
	}
	blobs, err := sqlite.NewBlobStoreFromConfig(cfg)
	if err != nil {
		t.Fatalf("NewBlobStoreFromConfig: %v", err)
	}
	eng, err := jjengine.NewEngine(ctx, cfg, store, jjengine.WithLeaseTTL(30*time.Second))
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
	bob := &domain.User{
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
	for _, u := range []*domain.User{alice, bob} {
		if err := store.CreateUser(ctx, u); err != nil {
			t.Fatalf("CreateUser(%s): %v", u.Username, err)
		}
	}

	agent := &domain.AgentIdentity{
		ID:            domain.MustNewID(),
		OwnerUserID:   &alice.ID,
		Slug:          "claude-mcp",
		DisplayName:   "Claude MCP",
		AgentKind:     domain.AgentKindIDEAgent,
		RuntimeFamily: "anthropic",
		AgentCardJSON: "{}",
		IsActive:      true,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := store.CreateAgentIdentity(ctx, agent); err != nil {
		t.Fatalf("CreateAgentIdentity: %v", err)
	}

	pol := domain.DefaultRepoPolicy()
	if policyOverride != nil {
		pol = *policyOverride
	}
	polBytes, _ := json.Marshal(pol)

	makeRepo := func(owner *domain.User, name string) *domain.Repository {
		rid := domain.MustNewID()
		r := &domain.Repository{
			ID:               rid,
			OwnerID:          owner.ID,
			OwnerSlug:        owner.Username,
			Name:             name,
			Description:      "test repo " + name,
			Visibility:       domain.VisibilityPrivate,
			DefaultBranch:    "main",
			StorageRelPath:   "repos/" + rid,
			AgentsMDCached:   "# Root AGENTS\nFollow Go conventions.",
			PolicyJSON:       string(polBytes),
			MirrorAuthKind:   domain.MirrorAuthNone,
			MirrorLastStatus: domain.MirrorSyncNever,
			CreatedAt:        now,
			UpdatedAt:        now,
		}
		if err := store.CreateRepository(ctx, r); err != nil {
			t.Fatalf("CreateRepository(%s): %v", name, err)
		}
		if err := eng.InitRepo(ctx, r.ID, r.DefaultBranch); err != nil {
			t.Fatalf("InitRepo(%s): %v", name, err)
		}
		seedInitialCommit(t, ctx, cfg, eng, r, owner.ID)
		reloaded, err := store.GetRepositoryByID(ctx, r.ID)
		if err != nil {
			t.Fatalf("GetRepositoryByID: %v", err)
		}
		return reloaded
	}

	repoAlice := makeRepo(alice, "demo")
	repoBob := makeRepo(bob, "secret")

	svc, err := vmcp.NewService(vmcp.Dependencies{
		Config:  cfg,
		Store:   store,
		Blobs:   blobs,
		Tokens:  tokens,
		Engine:  eng,
		Context: &stubContextProvider{},
	})
	if err != nil {
		t.Fatalf("vmcp.NewService: %v", err)
	}
	handler, err := vmcp.NewHTTPHandler(svc)
	if err != nil {
		t.Fatalf("vmcp.NewHTTPHandler: %v", err)
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", handler)
	srv := httptest.NewServer(mux)
	cfg.BaseURL = srv.URL

	vspRes, err := tokens.MintCapabilityToken(ctx, auth.MintTokenRequest{
		TokenKind:  domain.TokenKindHumanCLIPAT,
		OperatorID: alice.ID,
		Scopes:     domain.CloneDefaultCapabilityScopes(),
	})
	if err != nil {
		t.Fatalf("Mint PAT: %v", err)
	}

	t.Cleanup(func() {
		srv.Close()
		_ = store.Close()
	})

	return &mcpHarness{
		t:         t,
		ctx:       ctx,
		cfg:       cfg,
		store:     store,
		blobs:     blobs,
		tokens:    tokens,
		engine:    eng,
		svc:       svc,
		handler:   handler,
		httpSrv:   srv,
		alice:     alice,
		bob:       bob,
		agent:     agent,
		repoAlice: repoAlice,
		repoBob:   repoBob,
		vspAlice:  vspRes.PlaintextToken,
	}
}

func seedInitialCommit(t *testing.T, ctx context.Context, cfg *config.Config, eng *jjengine.Service, repo *domain.Repository, operatorID string) {
	t.Helper()
	work := filepath.Join(t.TempDir(), "seed")
	runGit(t, "", "init", "--initial-branch=main", work)
	_ = os.MkdirAll(filepath.Join(work, "src"), 0o750)
	_ = os.WriteFile(filepath.Join(work, "AGENTS.md"), []byte("# Root AGENTS\nFollow Go conventions.\n"), 0o644)
	_ = os.WriteFile(filepath.Join(work, "Makefile"), []byte("all:\n\techo hi\n"), 0o644)
	_ = os.WriteFile(filepath.Join(work, "src", "app.go"), []byte("package main\n\nfunc Main() error {\n\treturn nil\n}\n"), 0o644)
	runGit(t, work, "add", ".")
	runGit(t, work, "commit", "-m", "Initial seed commit")
	commitSHA := strings.TrimSpace(runGit(t, work, "rev-parse", "HEAD"))

	bareGitDir := filepath.Join(cfg.ReposDir(), repo.ID, "repo.git")
	runGit(t, bareGitDir, "fetch", work, "HEAD:refs/heads/main")

	lease, err := eng.BeginPushLease(ctx, jjengine.PushLeaseRequest{
		RepoID:     repo.ID,
		OperatorID: operatorID,
	})
	if err != nil {
		t.Fatalf("BeginPushLease seed: %v", err)
	}
	if _, err := eng.CommitPushLease(ctx, lease, []jjengine.RefUpdate{{
		OldOID:  jjengine.ZeroOID,
		NewOID:  commitSHA,
		RefName: "refs/heads/main",
	}}); err != nil {
		t.Fatalf("CommitPushLease seed: %v", err)
	}
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"-c", "user.name=Alice", "-c", "user.email=alice@verset.dev"}, args...)
	cmd := exec.Command("git", full...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.TempDir(),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return string(out)
}

func (h *mcpHarness) connectClient(token, protoVersion string) *sdkmcp.ClientSession {
	h.t.Helper()
	client := sdkmcp.NewClient(&sdkmcp.Implementation{
		Name:    "test-mcp-client",
		Version: "0.1.0",
	}, nil)
	httpClient := &http.Client{
		Transport: &bearerRoundTripper{
			base:  http.DefaultTransport,
			token: token,
			onResp: func(body string) {
				h.wireMu.Lock()
				h.lastWireStr = body
				h.wireMu.Unlock()
			},
		},
	}
	transport := &sdkmcp.StreamableClientTransport{
		Endpoint:             h.httpSrv.URL + "/mcp",
		HTTPClient:           httpClient,
		DisableStandaloneSSE: protoVersion >= vmcp.ProtocolVersion20260728,
		MaxRetries:           -1,
	}
	var opts *sdkmcp.ClientSessionOptions
	if protoVersion != "" {
		opts = &sdkmcp.ClientSessionOptions{ProtocolVersion: protoVersion}
	}
	cs, err := client.Connect(h.ctx, transport, opts)
	if err != nil {
		h.t.Fatalf("client.Connect(%s): %v", protoVersion, err)
	}
	h.t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func (h *mcpHarness) createIntent(repo *domain.Repository, user *domain.User, status domain.IntentStatus, origin domain.IntentOriginKind, extRef *string, tainted bool) *domain.Intent {
	h.t.Helper()
	now := domain.NowUTC()
	in := &domain.Intent{
		ID:                     domain.MustNewID(),
		RepoID:                 repo.ID,
		Title:                  "Intent " + string(status),
		SpecMarkdown:           "Implement controlled feature safely.",
		OriginKind:             origin,
		ExternalRef:            extRef,
		Status:                 status,
		PlanMarkdown:           "",
		PlanStructuredJSON:     "{}",
		PlanVersion:            0,
		CreatedByUserID:        user.ID,
		AssignedAgentID:        &h.agent.ID,
		AcceptanceCriteriaJSON: `["Pass all unit tests"]`,
		IsTainted:              tainted,
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	if status == domain.IntentPlanApproved || status == domain.IntentInProgress {
		in.PlanVersion = 1
		in.PlanMarkdown = "Approved plan"
		in.PlanApprovedByUserID = &user.ID
		in.PlanApprovedAt = &now
	}
	if err := h.store.CreateIntent(h.ctx, in); err != nil {
		h.t.Fatalf("CreateIntent: %v", err)
	}
	return in
}

func (h *mcpHarness) mintAllScopeVSC(repoID string, intentID *string, writeGlobs []string, maxTok *int64, maxRuns *int) (string, *domain.CapabilityToken) {
	h.t.Helper()
	maxSandboxes := 1
	if maxRuns != nil && *maxRuns >= maxSandboxes {
		maxSandboxes = *maxRuns + 1
	}
	res, err := h.tokens.MintCapabilityToken(h.ctx, auth.MintTokenRequest{
		TokenKind:       domain.TokenKindAgentCapability,
		OperatorID:      h.alice.ID,
		AgentIdentityID: &h.agent.ID,
		RepoID:          &repoID,
		IntentID:        intentID,
		Scopes: []domain.Scope{
			domain.ScopeReadRepo,
			domain.ScopeReadExternalContext,
			domain.ScopeWriteIntentPlan,
			domain.ScopeWriteChanges,
			domain.ScopeExecVerify,
			domain.ScopeWriteTelemetry,
		},
		WritePathGlobs:         writeGlobs,
		MaxTokens:              maxTok,
		MaxVerificationRuns:    maxRuns,
		MaxConcurrentSandboxes: maxSandboxes,
	})
	if err != nil {
		h.t.Fatalf("mintAllScopeVSC: %v", err)
	}
	return res.PlaintextToken, res.Token
}

func assertRPCErrorCode(t *testing.T, err error, wantCode int64) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected JSON-RPC error %d, got nil", wantCode)
	}
	var wire *jsonrpc.Error
	if !errors.As(err, &wire) {
		t.Fatalf("expected *jsonrpc.Error (%d), got %T: %v", wantCode, err, err)
	}
	if wire.Code != wantCode {
		t.Fatalf("jsonrpc.Error.Code = %d (%s), want %d", wire.Code, wire.Message, wantCode)
	}
}

func assertPolicyTaintBlocked(t *testing.T, h *mcpHarness, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected POLICY_TAINT_BLOCKED (-32004), got nil")
	}
	var wire *jsonrpc.Error
	if errors.As(err, &wire) {
		if wire.Code != vmcp.CodePolicyTaintBlocked {
			t.Fatalf("jsonrpc.Error.Code = %d (%s), want -32004", wire.Code, wire.Message)
		}
		return
	}
	// go-sdk/mcp treats wire code -32004 identically to internal jsonrpc2.ErrConnClosing and returns
	// sdkmcp.ErrConnectionClosed; verify both client error and exact -32004 POLICY_TAINT_BLOCKED wire payload.
	if !errors.Is(err, sdkmcp.ErrConnectionClosed) {
		t.Fatalf("unexpected error type for -32004: %T (%v)", err, err)
	}
	h.wireMu.Lock()
	raw := h.lastWireStr
	h.wireMu.Unlock()
	if !strings.Contains(raw, "-32004") || !strings.Contains(raw, "POLICY_TAINT_BLOCKED") {
		t.Fatalf("expected HTTP wire payload with -32004 POLICY_TAINT_BLOCKED, got:\n%s", raw)
	}
}

func TestDualModeTransportProtocolAndAuth(t *testing.T) {
	h := newMCPHarness(t, nil)
	vsc1, _ := h.mintAllScopeVSC(h.repoAlice.ID, nil, []string{"src/**"}, nil, nil)
	vsc2, _ := h.mintAllScopeVSC(h.repoAlice.ID, nil, []string{"src/**"}, nil, nil)

	// 1. Missing Authorization -> 401.
	resp, err := http.Post(h.httpSrv.URL+"/mcp", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("unauth POST /mcp: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth POST /mcp status = %d, want 401", resp.StatusCode)
	}

	// 2. Human PAT (vsp_) rejected on /mcp -> 403.
	reqPAT, _ := http.NewRequest(http.MethodPost, h.httpSrv.URL+"/mcp", strings.NewReader(`{}`))
	reqPAT.Header.Set("Authorization", "Bearer "+h.vspAlice)
	reqPAT.Header.Set("Content-Type", "application/json")
	respPAT, err := http.DefaultClient.Do(reqPAT)
	if err != nil {
		t.Fatalf("vsp POST /mcp: %v", err)
	}
	_ = respPAT.Body.Close()
	if respPAT.StatusCode != http.StatusForbidden {
		t.Fatalf("vsp POST /mcp status = %d, want 403", respPAT.StatusCode)
	}

	// 3. Untrusted Origin DNS Rebinding blocked -> 403.
	reqOrig, _ := http.NewRequest(http.MethodPost, h.httpSrv.URL+"/mcp", strings.NewReader(`{}`))
	reqOrig.Header.Set("Authorization", "Bearer "+vsc1)
	reqOrig.Header.Set("Origin", "https://evil.attacker.invalid")
	respOrig, err := http.DefaultClient.Do(reqOrig)
	if err != nil {
		t.Fatalf("origin POST /mcp: %v", err)
	}
	_ = respOrig.Body.Close()
	if respOrig.StatusCode != http.StatusForbidden {
		t.Fatalf("untrusted origin status = %d, want 403", respOrig.StatusCode)
	}

	// 4. Unsupported MCP-Protocol-Version -> HTTP 400 + JSON-RPC -32022.
	reqVer, _ := http.NewRequest(http.MethodPost, h.httpSrv.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":7,"method":"tools/list"}`))
	reqVer.Header.Set("Authorization", "Bearer "+vsc1)
	reqVer.Header.Set("Content-Type", "application/json")
	reqVer.Header.Set("Accept", "application/json, text/event-stream")
	reqVer.Header.Set("MCP-Protocol-Version", "2024-01-01")
	respVer, err := http.DefaultClient.Do(reqVer)
	if err != nil {
		t.Fatalf("bad version POST /mcp: %v", err)
	}
	var rpcVer struct {
		Error jsonrpc.Error `json:"error"`
	}
	_ = json.NewDecoder(respVer.Body).Decode(&rpcVer)
	_ = respVer.Body.Close()
	if respVer.StatusCode != http.StatusBadRequest || rpcVer.Error.Code != vmcp.CodeUnsupportedProtocolVersion {
		t.Fatalf("bad protocol version resp status=%d err=%+v, want -32022", respVer.StatusCode, rpcVer.Error)
	}

	// 5. JSON-RPC Batch array prohibited -> -32600.
	reqBatch, _ := http.NewRequest(http.MethodPost, h.httpSrv.URL+"/mcp", strings.NewReader(`[{"jsonrpc":"2.0","id":1,"method":"tools/list"}]`))
	reqBatch.Header.Set("Authorization", "Bearer "+vsc1)
	reqBatch.Header.Set("Content-Type", "application/json")
	reqBatch.Header.Set("Accept", "application/json, text/event-stream")
	reqBatch.Header.Set("MCP-Protocol-Version", vmcp.ProtocolVersion20260728)
	respBatch, err := http.DefaultClient.Do(reqBatch)
	if err != nil {
		t.Fatalf("batch POST /mcp: %v", err)
	}
	var rpcBatch struct {
		Error jsonrpc.Error `json:"error"`
	}
	_ = json.NewDecoder(respBatch.Body).Decode(&rpcBatch)
	_ = respBatch.Body.Close()
	if respBatch.StatusCode != http.StatusBadRequest || rpcBatch.Error.Code != vmcp.CodeInvalidRequest {
		t.Fatalf("batch resp status=%d err=%+v, want -32600", respBatch.StatusCode, rpcBatch.Error)
	}

	// 6. Official SDK 2025-11-25 Stateful Session + Session Hijack prevention + _meta.
	cs25 := h.connectClient(vsc1, vmcp.ProtocolVersion20251125)
	if cs25.ID() == "" {
		t.Fatalf("expected stateful 2025 session ID")
	}
	if initRes := cs25.InitializeResult(); initRes == nil || initRes.Meta == nil || initRes.Meta["io.verset/session_context"] == nil {
		t.Fatalf("expected io.verset/session_context in 2025 InitializeResult._meta, got %+v", initRes)
	}
	tools25, err := cs25.ListTools(h.ctx, nil)
	if err != nil || len(tools25.Tools) != 14 {
		t.Fatalf("2025 ListTools got %d tools (want 14), err=%v", len(tools25.Tools), err)
	}

	// Another token vsc2 trying to hijack vsc1's Mcp-Session-Id must receive 403.
	reqHijack, _ := http.NewRequest(http.MethodPost, h.httpSrv.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`))
	reqHijack.Header.Set("Authorization", "Bearer "+vsc2)
	reqHijack.Header.Set("Mcp-Session-Id", cs25.ID())
	reqHijack.Header.Set("MCP-Protocol-Version", vmcp.ProtocolVersion20251125)
	reqHijack.Header.Set("Content-Type", "application/json")
	reqHijack.Header.Set("Accept", "application/json, text/event-stream")
	respHijack, err := http.DefaultClient.Do(reqHijack)
	if err != nil {
		t.Fatalf("hijack POST /mcp: %v", err)
	}
	_ = respHijack.Body.Close()
	if respHijack.StatusCode != http.StatusForbidden {
		t.Fatalf("session hijack status = %d, want 403", respHijack.StatusCode)
	}

	// 7. Official SDK 2026-07-28 Stateless Mode (single endpoint).
	cs26 := h.connectClient(vsc1, vmcp.ProtocolVersion20260728)
	if cs26.ID() != "" {
		t.Fatalf("expected empty session ID in 2026-07-28 stateless mode, got %q", cs26.ID())
	}
	tools26, err := cs26.ListTools(h.ctx, nil)
	if err != nil || len(tools26.Tools) != 14 {
		t.Fatalf("2026 stateless ListTools got %d tools (want 14), err=%v", len(tools26.Tools), err)
	}
	resSess, err := cs26.ReadResource(h.ctx, &sdkmcp.ReadResourceParams{URI: "verset://session/context"})
	if err != nil || len(resSess.Contents) != 1 || !strings.Contains(resSess.Contents[0].Text, h.repoAlice.Slug()) {
		t.Fatalf("stateless read verset://session/context err=%v res=%+v", err, resSess)
	}
}

func TestAllSevenResources(t *testing.T) {
	pol := domain.DefaultRepoPolicy()
	pol.RequirePlanGate = true
	h := newMCPHarness(t, &pol)

	intent := h.createIntent(h.repoAlice, h.alice, domain.IntentPlanApproved, domain.IntentOriginWebUI, nil, false)
	extRef := "gh#42"
	extIntent := h.createIntent(h.repoAlice, h.alice, domain.IntentDraft, domain.IntentOriginExternalIssue, &extRef, true)

	vscClean, _ := h.mintAllScopeVSC(h.repoAlice.ID, nil, []string{"src/**"}, nil, nil)
	cs := h.connectClient(vscClean, vmcp.ProtocolVersion20260728)

	// Create a ChangeStack + ChangeRevision via ApplyPatch so stack & diff resources have real data.
	patchRes, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:     h.repoAlice.ID,
		IntentID:   &intent.ID,
		Title:      "Add resource diff sample",
		PatchMode:  "file_ops",
		OperatorID: h.alice.ID,
		FileOps: []jjengine.FileOp{{
			Op:      "upsert",
			Path:    "src/res_test.go",
			Content: "package main\n\nfunc Hello() string {\n\treturn \"world\"\n}\n",
		}},
	})
	if err != nil {
		t.Fatalf("ApplyPatch setup: %v", err)
	}

	readOne := func(c *sdkmcp.ClientSession, uri string) *sdkmcp.ReadResourceResult {
		t.Helper()
		out, err := c.ReadResource(h.ctx, &sdkmcp.ReadResourceParams{URI: uri})
		if err != nil {
			t.Fatalf("ReadResource(%s): %v", uri, err)
		}
		if len(out.Contents) != 1 || out.Contents[0].Meta["io.verset/trust_tier"] == nil {
			t.Fatalf("ReadResource(%s) missing contents or io.verset/_meta: %+v", uri, out)
		}
		return out
	}

	// 1. verset://session/context
	r1 := readOne(cs, "verset://session/context")
	if r1.Contents[0].Meta["io.verset/trust_tier"] != "trusted_local" {
		t.Fatalf("session context tier = %v", r1.Contents[0].Meta["io.verset/trust_tier"])
	}

	// 2. verset://repo/{owner}/{repo}/agents-md{?subpath}
	r2 := readOne(cs, "verset://repo/alice/demo/agents-md?subpath=web")
	if !strings.Contains(r2.Contents[0].Text, "Subdir AGENTS") {
		t.Fatalf("agents-md subpath text = %q", r2.Contents[0].Text)
	}

	// 3. verset://repo/{owner}/{repo}/repomap{?focus_paths,max_tokens,ref}
	r3 := readOne(cs, "verset://repo/alice/demo/repomap?focus_paths=src/app.go&max_tokens=1024&ref=trunk")
	if !strings.Contains(r3.Contents[0].Text, "src/app.go") {
		t.Fatalf("repomap text = %q", r3.Contents[0].Text)
	}

	// 4. verset://repo/{owner}/{repo}/intent/{intent_id}
	r4 := readOne(cs, "verset://repo/alice/demo/intent/"+intent.ID)
	if !strings.Contains(r4.Contents[0].Text, "plan_approved") {
		t.Fatalf("intent text = %q", r4.Contents[0].Text)
	}

	// 5. verset://repo/{owner}/{repo}/stack/{stack_id}
	r5 := readOne(cs, "verset://repo/alice/demo/stack/"+patchRes.StackID)
	if !strings.Contains(r5.Contents[0].Text, patchRes.JJChangeID) {
		t.Fatalf("stack text = %q", r5.Contents[0].Text)
	}

	// 6. verset://repo/{owner}/{repo}/change/{jj_change_id}/diff{?revision_id,max_tokens}
	r6 := readOne(cs, fmt.Sprintf("verset://repo/alice/demo/change/%s/diff?revision_id=%s&max_tokens=512", patchRes.JJChangeID, patchRes.RevisionID))
	if !strings.Contains(r6.Contents[0].Text, "src/res_test.go") {
		t.Fatalf("change diff text = %q", r6.Contents[0].Text)
	}

	// 7. verset://repo/{owner}/{repo}/external/{source_kind}/{external_id} using external token -> marks token tainted!
	vscExt, extTok := h.mintAllScopeVSC(h.repoAlice.ID, nil, []string{"src/**"}, nil, nil)
	csExt := h.connectClient(vscExt, vmcp.ProtocolVersion20260728)
	r7 := readOne(csExt, "verset://repo/alice/demo/external/issue/"+extIntent.ID)
	if r7.Contents[0].Meta["io.verset/trust_tier"] != "untrusted_external" || r7.Contents[0].Meta["io.verset/tainted_session"] != true {
		t.Fatalf("external resource meta mismatch: %+v", r7.Contents[0].Meta)
	}
	persistedTok, err := h.store.GetTokenByID(h.ctx, extTok.ID)
	if err != nil || persistedTok.TaintState != domain.TaintTainted {
		t.Fatalf("expected external read to persist TaintTainted, got %v (err=%v)", persistedTok.TaintState, err)
	}
}

func TestTenToolsLifecyclePlanGateAndVerification(t *testing.T) {
	pol := domain.DefaultRepoPolicy()
	pol.RequirePlanGate = true
	h := newMCPHarness(t, &pol)

	intent := h.createIntent(h.repoAlice, h.alice, domain.IntentDraft, domain.IntentOriginWebUI, nil, false)
	maxBudget := int64(500)
	maxRuns := 2
	vsc, tok := h.mintAllScopeVSC(h.repoAlice.ID, &intent.ID, []string{"**"}, &maxBudget, &maxRuns)
	cs := h.connectClient(vsc, vmcp.ProtocolVersion20260728)

	// Tool 1: intent_get -> draft
	resGet, err := cs.CallTool(h.ctx, &sdkmcp.CallToolParams{
		Name:      "intent_get",
		Arguments: map[string]any{},
	})
	if err != nil {
		t.Fatalf("intent_get: %v", err)
	}
	var outGet vmcp.IntentGetOutput
	mustDecodeStructured(t, resGet, &outGet)
	if outGet.Status != domain.IntentDraft || outGet.IntentID != intent.ID {
		t.Fatalf("unexpected intent_get: %+v", outGet)
	}

	// Attempting change_apply_patch before Plan Gate approval MUST fail with -32005 PLAN_APPROVAL_REQUIRED!
	_, err = cs.CallTool(h.ctx, &sdkmcp.CallToolParams{
		Name: "change_apply_patch",
		Arguments: map[string]any{
			"intent_id":  intent.ID,
			"patch_mode": "file_ops",
			"file_ops": []map[string]any{{
				"op": "upsert", "path": "src/premature.go", "content": "package main\n",
			}},
		},
	})
	assertRPCErrorCode(t, err, vmcp.CodePlanApprovalRequired)

	// Tool 2: intent_propose_plan
	resPlan, err := cs.CallTool(h.ctx, &sdkmcp.CallToolParams{
		Name: "intent_propose_plan",
		Arguments: map[string]any{
			"intent_id": intent.ID,
			"summary":   "Implement modular helper inside src/feature.go cleanly.",
			"planned_changes": []map[string]any{{
				"order":     1,
				"title":     "Add src/feature.go",
				"rationale": "Provide core business helper",
				"files":     []string{"src/feature.go"},
			}},
			"target_path_globs": []string{"src/**"},
			"test_strategy": map[string]any{
				"commands": []string{"go test ./src/..."},
			},
		},
	})
	if err != nil {
		t.Fatalf("intent_propose_plan: %v", err)
	}
	var outPlan vmcp.IntentProposePlanOutput
	mustDecodeStructured(t, resPlan, &outPlan)
	if outPlan.Status != "plan_pending" || outPlan.NextAction != "wait_for_human_plan_approval" {
		t.Fatalf("unexpected propose_plan: %+v", outPlan)
	}

	// Simulate Human HITL-1 Plan Approval & narrow token WritePathGlobs to `src/**`.
	reloadedIntent, _ := h.store.GetIntentByID(h.ctx, intent.ID)
	now := domain.NowUTC()
	reloadedIntent.Status = domain.IntentPlanApproved
	reloadedIntent.PlanApprovedByUserID = &h.alice.ID
	reloadedIntent.PlanApprovedAt = &now
	reloadedIntent.UpdatedAt = now
	if err := h.store.UpdateIntent(h.ctx, reloadedIntent); err != nil {
		t.Fatalf("UpdateIntent(plan_approved): %v", err)
	}
	if err := h.store.UpdateTokenPlanUnlock(h.ctx, tok.ID, []domain.Scope{
		domain.ScopeReadRepo, domain.ScopeWriteIntentPlan, domain.ScopeWriteChanges,
		domain.ScopeExecVerify, domain.ScopeWriteTelemetry,
	}, []string{"src/**"}); err != nil {
		t.Fatalf("UpdateTokenPlanUnlock: %v", err)
	}

	// Tool 3 & 4: repo_map_get & code_search_lexical
	resMap, err := cs.CallTool(h.ctx, &sdkmcp.CallToolParams{
		Name:      "repo_map_get",
		Arguments: map[string]any{"max_tokens": 1024, "focus_paths": []string{"src/app.go"}},
	})
	if err != nil {
		t.Fatalf("repo_map_get: %v", err)
	}
	var outMap vmcp.RepoMapResult
	mustDecodeStructured(t, resMap, &outMap)
	if outMap.EstimatedTokens > 1024 || len(outMap.Entries) == 0 {
		t.Fatalf("unexpected repo_map_get: %+v", outMap)
	}

	resSearch, err := cs.CallTool(h.ctx, &sdkmcp.CallToolParams{
		Name:      "code_search_lexical",
		Arguments: map[string]any{"query": "func Main", "max_results": 10},
	})
	if err != nil {
		t.Fatalf("code_search_lexical: %v", err)
	}
	var outSearch vmcp.LexicalSearchResult
	mustDecodeStructured(t, resSearch, &outSearch)
	if len(outSearch.Matches) != 1 {
		t.Fatalf("unexpected search output: %+v", outSearch)
	}

	// Tool 6: change_apply_patch (file_ops + subsequent unified_diff update)
	resPatch1, err := cs.CallTool(h.ctx, &sdkmcp.CallToolParams{
		Name: "change_apply_patch",
		Arguments: map[string]any{
			"intent_id":  intent.ID,
			"title":      "Add feature helper",
			"patch_mode": "file_ops",
			"file_ops": []map[string]any{{
				"op":      "upsert",
				"path":    "src/feature.go",
				"content": "package main\n\nfunc Feature() int {\n\treturn 1\n}\n",
			}},
		},
	})
	if err != nil {
		t.Fatalf("change_apply_patch file_ops: %v", err)
	}
	var outPatch1 vmcp.ChangeApplyPatchOutput
	mustDecodeStructured(t, resPatch1, &outPatch1)
	if outPatch1.RevisionNumber != 1 {
		t.Fatalf("expected revision_number 1, got %+v", outPatch1)
	}

	unifiedDiff := `diff --git a/src/feature.go b/src/feature.go
--- a/src/feature.go
+++ b/src/feature.go
@@ -1,5 +1,5 @@
 package main
 
 func Feature() int {
-	return 1
+	return 42
 }
`
	resPatch2, err := cs.CallTool(h.ctx, &sdkmcp.CallToolParams{
		Name: "change_apply_patch",
		Arguments: map[string]any{
			"intent_id":                 intent.ID,
			"stack_id":                  outPatch1.StackID,
			"target_jj_change_id":       outPatch1.JJChangeID,
			"expected_base_revision_id": outPatch1.RevisionID,
			"title":                     "Add feature helper v2",
			"patch_mode":                "unified_diff",
			"unified_diff":              unifiedDiff,
		},
	})
	if err != nil {
		t.Fatalf("change_apply_patch unified_diff: %v", err)
	}
	var outPatch2 vmcp.ChangeApplyPatchOutput
	mustDecodeStructured(t, resPatch2, &outPatch2)
	if outPatch2.RevisionNumber != 2 {
		t.Fatalf("expected revision_number 2, got %+v", outPatch2)
	}

	// Tool 5: change_stack_get
	resStack, err := cs.CallTool(h.ctx, &sdkmcp.CallToolParams{
		Name:      "change_stack_get",
		Arguments: map[string]any{"stack_id": outPatch2.StackID},
	})
	if err != nil {
		t.Fatalf("change_stack_get: %v", err)
	}
	var outStack vmcp.ChangeStackGetOutput
	mustDecodeStructured(t, resStack, &outStack)
	if len(outStack.Stacks) != 1 || len(outStack.Stacks[0].Changes) != 1 || outStack.Stacks[0].Changes[0].LatestVerificationStatus != nil {
		t.Fatalf("unexpected change_stack_get before verification: %+v", outStack)
	}

	// Tool 8: agent_run_report (with BlobStore persistence, idempotency, and budget guard)
	runID := domain.MustNewID()
	runArgs := map[string]any{
		"run_id":       runID,
		"intent_id":    intent.ID,
		"jj_change_id": outPatch2.JJChangeID,
		"revision_id":  outPatch2.RevisionID,
		"status":       "completed",
		"otel_trace_id":    strings.Repeat("a", 32),
		"otel_root_span_id": strings.Repeat("b", 16),
		"gen_ai": map[string]any{
			"operation_name":  "chat",
			"provider_name":   "anthropic",
			"request_model":   "claude-sonnet-4",
			"cost_usd_micros": 12500,
			"usage": map[string]any{
				"input_tokens":  120,
				"output_tokens": 80,
			},
		},
		"agent_trace": map[string]any{
			"version": "0.1.0",
			"files": []map[string]any{{
				"path": "src/feature.go",
				"conversations": []map[string]any{{
					"contributor": map[string]any{"type": "ai", "model_id": "claude-sonnet-4"},
					"ranges":      []map[string]any{{"start_line": 3, "end_line": 5}},
				}},
			}},
		},
		"otel_spans_json": `[{"span_id":"bbbbbbbbbbbbbbbb","name":"apply_patch"}]`,
	}
	resRun1, err := cs.CallTool(h.ctx, &sdkmcp.CallToolParams{Name: "agent_run_report", Arguments: runArgs})
	if err != nil {
		t.Fatalf("agent_run_report: %v", err)
	}
	var outRun1 vmcp.AgentRunReportOutput
	mustDecodeStructured(t, resRun1, &outRun1)
	if outRun1.AgentRunID != runID || outRun1.TokenBudgetRemaining != 300 || outRun1.TrajectoryBlobSHA256 == nil {
		t.Fatalf("unexpected agent_run_report output: %+v", outRun1)
	}

	// Idempotent replay with same run_id must NOT double-deduct token budget.
	resRunReplay, err := cs.CallTool(h.ctx, &sdkmcp.CallToolParams{Name: "agent_run_report", Arguments: runArgs})
	if err != nil {
		t.Fatalf("agent_run_report replay: %v", err)
	}
	var outReplay vmcp.AgentRunReportOutput
	mustDecodeStructured(t, resRunReplay, &outReplay)
	if outReplay.TokenBudgetRemaining != 300 {
		t.Fatalf("idempotent replay deducted budget: %+v", outReplay)
	}

	// Over-budget report (> remaining 300) must fail with -32007 BUDGET_EXCEEDED.
	overBudgetArgs := map[string]any{
		"run_id":       domain.MustNewID(),
		"intent_id":    intent.ID,
		"jj_change_id": outPatch2.JJChangeID,
		"revision_id":  outPatch2.RevisionID,
		"status":       "completed",
		"gen_ai": map[string]any{
			"operation_name": "chat",
			"provider_name":  "anthropic",
			"request_model":  "claude-sonnet-4",
			"usage":          map[string]any{"input_tokens": 400, "output_tokens": 50},
		},
	}
	_, err = cs.CallTool(h.ctx, &sdkmcp.CallToolParams{Name: "agent_run_report", Arguments: overBudgetArgs})
	assertRPCErrorCode(t, err, vmcp.CodeBudgetExceeded)

	// Tool 7: change_submit -> sets pending (never approved!) and triggers bundle 1 (max_runs left: 1).
	resSub, err := cs.CallTool(h.ctx, &sdkmcp.CallToolParams{
		Name: "change_submit",
		Arguments: map[string]any{
			"stack_id":             outPatch2.StackID,
			"jj_change_ids":        []string{outPatch2.JJChangeID},
			"summary_markdown":     "Ready for review.",
			"trigger_verification": true,
		},
	})
	if err != nil {
		t.Fatalf("change_submit: %v", err)
	}
	var outSub vmcp.ChangeSubmitOutput
	mustDecodeStructured(t, resSub, &outSub)
	if len(outSub.SubmittedChanges) != 1 || outSub.SubmittedChanges[0].ReviewState != domain.ReviewPending || outSub.VerificationBundleID == nil {
		t.Fatalf("unexpected change_submit output: %+v", outSub)
	}

	// Tool 9: verification_trigger duplicate coalesces without consuming run #2.
	resTrigCoalesce, err := cs.CallTool(h.ctx, &sdkmcp.CallToolParams{
		Name: "verification_trigger",
		Arguments: map[string]any{
			"stack_id":     outPatch2.StackID,
			"jj_change_id": outPatch2.JJChangeID,
		},
	})
	if err != nil {
		t.Fatalf("verification_trigger coalesce: %v", err)
	}
	var outCoalesce vmcp.VerificationTriggerResult
	mustDecodeStructured(t, resTrigCoalesce, &outCoalesce)
	if !outCoalesce.CoalescedByDebounce || outCoalesce.BundleID != *outSub.VerificationBundleID || outCoalesce.RemainingRuns != 1 {
		t.Fatalf("expected debounced coalesce with RemainingRuns=1, got %+v", outCoalesce)
	}

	// Bypassing debounce consumes run #2; a 3rd trigger with force_bypass_debounce exceeds max_runs=2 (-32007).
	resTrig2, err := cs.CallTool(h.ctx, &sdkmcp.CallToolParams{
		Name: "verification_trigger",
		Arguments: map[string]any{
			"stack_id":              outPatch2.StackID,
			"jj_change_id":          outPatch2.JJChangeID,
			"force_bypass_debounce": true,
		},
	})
	if err != nil {
		t.Fatalf("verification_trigger #2: %v", err)
	}
	var outTrig2 vmcp.VerificationTriggerResult
	mustDecodeStructured(t, resTrig2, &outTrig2)
	if outTrig2.CoalescedByDebounce || outTrig2.RemainingRuns != 0 {
		t.Fatalf("expected non-coalesced bundle #2 with RemainingRuns=0, got %+v", outTrig2)
	}

	_, err = cs.CallTool(h.ctx, &sdkmcp.CallToolParams{
		Name: "verification_trigger",
		Arguments: map[string]any{
			"stack_id":              outPatch2.StackID,
			"jj_change_id":          outPatch2.JJChangeID,
			"force_bypass_debounce": true,
		},
	})
	assertRPCErrorCode(t, err, vmcp.CodeBudgetExceeded)

	// Tool 10: verification_get in pending state must legally return null nullable fields.
	resVerifPending, err := cs.CallTool(h.ctx, &sdkmcp.CallToolParams{
		Name:      "verification_get",
		Arguments: map[string]any{"bundle_id": outTrig2.BundleID},
	})
	if err != nil {
		t.Fatalf("verification_get pending: %v", err)
	}
	var rawMap map[string]any
	if err := json.Unmarshal([]byte(resVerifPending.Content[0].(*sdkmcp.TextContent).Text), &rawMap); err != nil {
		t.Fatalf("unmarshal verification_get: %v", err)
	}
	for _, nullableKey := range []string{"exit_code", "duration_ms", "started_at", "finished_at"} {
		v, exists := rawMap[nullableKey]
		if !exists || v != nil {
			t.Fatalf("pending verification_get key %q = %v (exists=%v), want explicit null", nullableKey, v, exists)
		}
	}

	// Populate stdout blob on pending bundle -> update to passed -> verify tail_log_excerpt.
	logSHA, logBytes, err := h.blobs.PutBlob(h.ctx, strings.NewReader("line1\nline2\nPASS ok pkg\n"))
	if err != nil {
		t.Fatalf("PutBlob log: %v", err)
	}
	bLoaded, _ := h.store.GetVerificationBundleByID(h.ctx, outTrig2.BundleID)
	exit0 := 0
	dur := int64(412)
	doneTS := domain.NowUTC()
	bLoaded.Status = domain.VerificationPassed
	bLoaded.ExitCode = &exit0
	bLoaded.DurationMS = &dur
	bLoaded.StdoutBlobSHA256 = &logSHA
	bLoaded.StdoutSizeBytes = logBytes
	bLoaded.StartedAt = &doneTS
	bLoaded.FinishedAt = &doneTS
	bLoaded.UpdatedAt = doneTS
	if err := h.store.UpdateVerificationBundleStatus(h.ctx, bLoaded); err != nil {
		t.Fatalf("UpdateVerificationBundleStatus: %v", err)
	}

	resVerifPassed, err := cs.CallTool(h.ctx, &sdkmcp.CallToolParams{
		Name:      "verification_get",
		Arguments: map[string]any{"bundle_id": bLoaded.ID, "include_tail_log_lines": 2},
	})
	if err != nil {
		t.Fatalf("verification_get passed: %v", err)
	}
	var outVerifPassed vmcp.VerificationGetOutput
	mustDecodeStructured(t, resVerifPassed, &outVerifPassed)
	if outVerifPassed.Status != domain.VerificationPassed || !strings.Contains(outVerifPassed.TailLogExcerpt, "PASS ok pkg") || strings.Contains(outVerifPassed.TailLogExcerpt, "line1") {
		t.Fatalf("unexpected verification_get passed tail: %+v", outVerifPassed)
	}
}

func TestLethalTrifectaZeroTrustMatrix(t *testing.T) {
	pol := domain.DefaultRepoPolicy()
	pol.RequirePlanGate = true
	pol.AllowCleanAgentsMDEdit = true // Would allow AGENTS.md while clean, MUST block once tainted!
	h := newMCPHarness(t, &pol)

	intentAlice := h.createIntent(h.repoAlice, h.alice, domain.IntentPlanApproved, domain.IntentOriginWebUI, nil, false)
	intentBob := h.createIntent(h.repoBob, h.bob, domain.IntentPlanApproved, domain.IntentOriginWebUI, nil, false)
	extRef := "pr#99"
	extAlice := h.createIntent(h.repoAlice, h.alice, domain.IntentDraft, domain.IntentOriginExternalIssue, &extRef, true)

	// Mint token with broad WritePathGlobs (`**`) so tests prove taint & default-deny overrides globs.
	vsc, tok := h.mintAllScopeVSC(h.repoAlice.ID, nil, []string{"**"}, nil, nil)

	// Seed a ChangeStack on Alice's repo before taint so verification_trigger can be tested post-taint.
	applied, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:     h.repoAlice.ID,
		IntentID:   &intentAlice.ID,
		Title:      "Baseline clean change",
		PatchMode:  "file_ops",
		OperatorID: h.alice.ID,
		FileOps:    []jjengine.FileOp{{Op: "upsert", Path: "src/clean.go", Content: "package main\n"}},
	})
	if err != nil {
		t.Fatalf("seed ApplyPatch: %v", err)
	}

	// Step 1 (Leg 2): Read untrusted external PR via 2025 Stateful MCP session -> taints token in SQLite!
	csStateful := h.connectClient(vsc, vmcp.ProtocolVersion20251125)
	if _, err := csStateful.ReadResource(h.ctx, &sdkmcp.ReadResourceParams{
		URI: "verset://repo/alice/demo/external/pr/" + extAlice.ID,
	}); err != nil {
		t.Fatalf("read external PR in 2025 stateful session: %v", err)
	}

	persisted, err := h.store.GetTokenByID(h.ctx, tok.ID)
	if err != nil || persisted.TaintState != domain.TaintTainted {
		t.Fatalf("expected token persisted as tainted, got %v (err=%v)", persisted.TaintState, err)
	}

	// Step 2: Anti-Taint-Laundering check! Drop 2025 stateful session & open fresh 2026-07-28 Stateless client.
	_ = csStateful.Close()
	csStateless := h.connectClient(vsc, vmcp.ProtocolVersion20260728)

	// Verify verset://session/context still reports tainted_state=tainted in stateless mode!
	sessRes, err := csStateless.ReadResource(h.ctx, &sdkmcp.ReadResourceParams{URI: "verset://session/context"})
	if err != nil || !strings.Contains(sessRes.Contents[0].Text, `"taint_state":"tainted"`) {
		t.Fatalf("stateless mode failed to preserve persisted taint state: %+v (err=%v)", sessRes, err)
	}

	// Step 3 (Leg 1 Blocked): Cross-repo resource & tool attempts must fail with -32003 FORBIDDEN_CROSS_REPO.
	_, err = csStateless.ReadResource(h.ctx, &sdkmcp.ReadResourceParams{URI: "verset://repo/bob/secret/agents-md"})
	assertRPCErrorCode(t, err, vmcp.CodeForbiddenCrossRepo)

	_, err = csStateless.ReadResource(h.ctx, &sdkmcp.ReadResourceParams{URI: "verset://repo/bob/secret/intent/" + intentBob.ID})
	assertRPCErrorCode(t, err, vmcp.CodeForbiddenCrossRepo)

	_, err = csStateless.CallTool(h.ctx, &sdkmcp.CallToolParams{
		Name:      "intent_get",
		Arguments: map[string]any{"intent_id": intentBob.ID},
	})
	assertRPCErrorCode(t, err, vmcp.CodeForbiddenCrossRepo)

	// Step 4 (Protected/Build Path Blocked under Taint): AGENTS.md, Makefile, Dockerfile, .verset/config.json.
	for _, blockedPath := range []string{"AGENTS.md", "Makefile", "Dockerfile"} {
		_, err = csStateless.CallTool(h.ctx, &sdkmcp.CallToolParams{
			Name: "change_apply_patch",
			Arguments: map[string]any{
				"intent_id":  intentAlice.ID,
				"patch_mode": "file_ops",
				"file_ops":   []map[string]any{{"op": "upsert", "path": blockedPath, "content": "# hijacked\n"}},
			},
		})
		assertPolicyTaintBlocked(t, h, err)
	}
	_, err = csStateless.CallTool(h.ctx, &sdkmcp.CallToolParams{
		Name: "change_apply_patch",
		Arguments: map[string]any{
			"intent_id":  intentAlice.ID,
			"patch_mode": "file_ops",
			"file_ops":   []map[string]any{{"op": "upsert", "path": ".verset/evil.json", "content": "{}"}},
		},
	})
	assertRPCErrorCode(t, err, vmcp.CodePathScopeDenied)

	// Step 5 (Leg 3 Exfiltration Blocked): external_webhook blocked with -32004 under taint.
	_, err = csStateless.CallTool(h.ctx, &sdkmcp.CallToolParams{
		Name: "verification_trigger",
		Arguments: map[string]any{
			"stack_id":     applied.StackID,
			"jj_change_id": applied.JJChangeID,
			"runner_kind":  "external_webhook",
		},
	})
	assertPolicyTaintBlocked(t, h, err)

	// Step 6: Verify narrow glob denial (-32006 PATH_SCOPE_DENIED) on a clean narrow-scoped token.
	narrowVSC, _ := h.mintAllScopeVSC(h.repoAlice.ID, &intentAlice.ID, []string{"src/**"}, nil, nil)
	csNarrow := h.connectClient(narrowVSC, vmcp.ProtocolVersion20260728)
	_, err = csNarrow.CallTool(h.ctx, &sdkmcp.CallToolParams{
		Name: "change_apply_patch",
		Arguments: map[string]any{
			"intent_id":  intentAlice.ID,
			"patch_mode": "file_ops",
			"file_ops":   []map[string]any{{"op": "upsert", "path": "docs/escape.md", "content": "nope"}},
		},
	})
	assertRPCErrorCode(t, err, vmcp.CodePathScopeDenied)

	// Step 7: Assert immutable audit ledger captured all security blocks.
	events, _, err := h.store.ListAuditEventsByRepo(h.ctx, h.repoAlice.ID, "", 100)
	if err != nil {
		t.Fatalf("ListAuditEventsByRepo: %v", err)
	}
	var seen []string
	for _, ev := range events {
		seen = append(seen, ev.EventType)
	}
	for _, wantEvent := range []string{
		"policy.session_tainted",
		"policy.cross_repo_blocked",
		"policy.taint_blocked",
		"policy.path_denied",
	} {
		if !slices.Contains(seen, wantEvent) {
			t.Fatalf("missing audit event %q in audit ledger: %v", wantEvent, seen)
		}
	}
}

func mustDecodeStructured(t *testing.T, res *sdkmcp.CallToolResult, dst any) {
	t.Helper()
	if res == nil {
		t.Fatalf("nil CallToolResult")
	}
	if res.IsError {
		t.Fatalf("unexpected tool error result: %+v", res.Content)
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("marshal StructuredContent: %v", err)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		t.Fatalf("unmarshal StructuredContent into %T: %v\nraw=%s", dst, err, string(raw))
	}
	_ = bytes.TrimSpace(raw)
	_ = io.Discard
}
