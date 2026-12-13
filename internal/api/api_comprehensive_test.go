package api_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/csv"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lska367/verset/internal/api"
	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/config"
	"github.com/lska367/verset/internal/context/repomap"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/events"
	"github.com/lska367/verset/internal/hitl"
	"github.com/lska367/verset/internal/store/sqlite"
	"github.com/lska367/verset/internal/vcs/jjengine"
	"github.com/lska367/verset/internal/vcs/mirror"
	"github.com/lska367/verset/internal/verify"
	"golang.org/x/crypto/ssh"
)

type fullHarness struct {
	t            *testing.T
	cfg          *config.Config
	store        *sqlite.Store
	blobs        *sqlite.BlobStore
	engine       *jjengine.Service
	tokens       *auth.TokenService
	sessionSvc   *auth.SessionService
	eventsSvc    *events.Service
	signer       *verify.AttestationSigner
	hitl         *hitl.Service
	verifyOrch   *verify.Orchestrator
	mirrorSyncer *mirror.Syncer
	repoMapSvc   *repomap.Service
	router       *api.Router
	server       *httptest.Server

	ownerUser    *domain.User
	memberUser   *domain.User
	adminUser    *domain.User
	viewerUser   *domain.User
	ownerPAT     string
	memberPAT    string
	adminPAT     string
	viewerPAT    string
	agent        *domain.AgentIdentity
}

type fullHarnessOpts struct {
	mirrorPushEnabled   bool
	allowPrivateWebhook bool
	webhookHandler      http.Handler
}

func newFullHarness(t *testing.T, opts fullHarnessOpts) *fullHarness {
	t.Helper()
	ctx := context.Background()
	dataDir := filepath.Join(t.TempDir(), "verset-full-data")
	cfg := config.DefaultConfig()
	cfg.DataDir = dataDir
	cfg.MirrorPushEnabled = opts.mirrorPushEnabled
	if err := cfg.Validate(); err != nil {
		t.Fatalf("cfg.Validate: %v", err)
	}
	if err := cfg.EnsureDataDirs(); err != nil {
		t.Fatalf("EnsureDataDirs: %v", err)
	}

	st, err := sqlite.Open(ctx, cfg)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	blobs, err := sqlite.NewBlobStoreFromConfig(cfg)
	if err != nil {
		t.Fatalf("NewBlobStoreFromConfig: %v", err)
	}
	eng, err := jjengine.NewEngine(ctx, cfg, st)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	tokSvc := auth.NewTokenServiceFromStore(st)
	sessSvc := auth.NewSessionService(st, st, st, auth.SessionServiceConfig{TTL: time.Hour})

	dispOpts := []events.DispatcherOption{
		events.WithAllowPrivateTargetsForTest(opts.allowPrivateWebhook),
		events.WithMaxAttempts(1),
		events.WithRetryBackoff(0),
	}
	disp := events.NewDispatcher(st, dispOpts...)
	evSvc := events.NewService(st, events.NewBroker(), disp, events.WithSyncDispatch(true))

	signer, err := verify.LoadOrCreateAttestationSigner(cfg.EffectiveAttestationKeyPath())
	if err != nil {
		t.Fatalf("LoadOrCreateAttestationSigner: %v", err)
	}

	hitlSvc, err := hitl.NewService(hitl.Dependencies{
		Store:        st,
		Auth:         tokSvc,
		Engine:       eng,
		Blobs:        blobs,
		Events:       evSvc,
		StackRebaser: api.NewJJStackRebaser(eng),
		CodeOwners:   eng,
		AttestationVerifier: hitl.AttestationVerifierFunc(func(env []byte) error {
			_, vErr := signer.VerifyDSSE(env)
			return vErr
		}),
	})
	if err != nil {
		t.Fatalf("hitl.NewService: %v", err)
	}

	providers := map[verify.RunnerKind]verify.SandboxProvider{
		verify.RunnerRootlessContainer: &fakeSandboxProvider{blobs: blobs, kind: verify.RunnerRootlessContainer},
	}
	if opts.webhookHandler != nil {
		whSrv := httptest.NewServer(opts.webhookHandler)
		t.Cleanup(whSrv.Close)
		providers[verify.RunnerExternalWebhook] = verify.NewExternalWebhookProvider(
			blobs,
			verify.WithWebhookURL(whSrv.URL),
			verify.WithCallbackBaseURL("http://127.0.0.1"),
			verify.WithAllowInsecureHTTP(true),
			verify.WithWebhookSecrets([]byte("outbound-sec"), []byte("cb-sec")),
		)
	}

	verOrch := verify.NewOrchestrator(cfg, st, blobs, eng, providers,
		verify.WithTokenService(tokSvc),
		verify.WithAttestationSigner(signer),
		verify.WithQuotaStore(st),
	)
	t.Cleanup(func() { _ = verOrch.Shutdown(context.Background()) })

	mirSync := mirror.NewSyncer(cfg, st, eng)
	rmSvc := repomap.NewService(cfg, st, blobs)

	rt, err := api.NewRouter(api.Dependencies{
		Config:               cfg,
		Store:                st,
		Blobs:                blobs,
		Engine:               eng,
		Tokens:               tokSvc,
		HITL:                 hitlSvc,
		Verify:               verOrch,
		Mirror:               mirSync,
		SessionService:       sessSvc,
		Events:               evSvc,
		RepoMap:              rmSvc,
		AttestationSigner:    signer,
		SSEHeartbeatInterval: 80 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("api.NewRouter: %v", err)
	}
	srv := httptest.NewServer(rt)
	t.Cleanup(srv.Close)

	now := domain.NowUTC()
	pwHash, _ := auth.HashPassword("initial-secret-pw")
	owner := &domain.User{
		ID: domain.MustNewID(), Username: "alice", Email: "alice@verset.dev",
		DisplayName: "Alice", PasswordHash: &pwHash, Role: domain.UserRoleMember, IsActive: true,
		SSHPublicKeysJSON: "[]", CreatedAt: now, UpdatedAt: now,
	}
	member := &domain.User{
		ID: domain.MustNewID(), Username: "bob", Email: "bob@verset.dev",
		DisplayName: "Bob", PasswordHash: &pwHash, Role: domain.UserRoleMember, IsActive: true,
		SSHPublicKeysJSON: "[]", CreatedAt: now, UpdatedAt: now,
	}
	admin := &domain.User{
		ID: domain.MustNewID(), Username: "admin", Email: "admin@verset.dev",
		DisplayName: "Admin", PasswordHash: &pwHash, Role: domain.UserRoleAdmin, IsActive: true,
		SSHPublicKeysJSON: "[]", CreatedAt: now, UpdatedAt: now,
	}
	viewer := &domain.User{
		ID: domain.MustNewID(), Username: "viewer", Email: "viewer@verset.dev",
		DisplayName: "Viewer", PasswordHash: &pwHash, Role: domain.UserRoleViewer, IsActive: true,
		SSHPublicKeysJSON: "[]", CreatedAt: now, UpdatedAt: now,
	}
	for _, u := range []*domain.User{owner, member, admin, viewer} {
		if err := st.CreateUser(ctx, u); err != nil {
			t.Fatalf("CreateUser %s: %v", u.Username, err)
		}
	}

	mintPAT := func(u *domain.User) string {
		res, mErr := tokSvc.MintCapabilityToken(ctx, auth.MintTokenRequest{
			TokenKind:  domain.TokenKindHumanCLIPAT,
			OperatorID: u.ID,
			TTL:        24 * time.Hour,
		})
		if mErr != nil {
			t.Fatalf("mintPAT %s: %v", u.Username, mErr)
		}
		return res.PlaintextToken
	}

	agent := &domain.AgentIdentity{
		ID: domain.MustNewID(), OwnerUserID: &owner.ID, Slug: "coder-cli",
		DisplayName: "Coder CLI", AgentKind: domain.AgentKindLocalCLI,
		RuntimeFamily: "codex", AgentCardJSON: "{}", IsActive: true, CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreateAgentIdentity(ctx, agent); err != nil {
		t.Fatalf("CreateAgentIdentity: %v", err)
	}

	return &fullHarness{
		t:            t,
		cfg:          cfg,
		store:        st,
		blobs:        blobs,
		engine:       eng,
		tokens:       tokSvc,
		sessionSvc:   sessSvc,
		eventsSvc:    evSvc,
		signer:       signer,
		hitl:         hitlSvc,
		verifyOrch:   verOrch,
		mirrorSyncer: mirSync,
		repoMapSvc:   rmSvc,
		router:       rt,
		server:       srv,
		ownerUser:    owner,
		memberUser:   member,
		adminUser:    admin,
		viewerUser:   viewer,
		ownerPAT:     mintPAT(owner),
		memberPAT:    mintPAT(member),
		adminPAT:     mintPAT(admin),
		viewerPAT:    mintPAT(viewer),
		agent:        agent,
	}
}

func (h *fullHarness) do(method, path, bearer string, headers map[string]string, cookies []*http.Cookie, body any) (int, http.Header, []*http.Cookie, []byte) {
	h.t.Helper()
	var bodyReader io.Reader
	if body != nil {
		switch v := body.(type) {
		case []byte:
			bodyReader = bytes.NewReader(v)
		case string:
			bodyReader = strings.NewReader(v)
		default:
			raw, err := json.Marshal(v)
			if err != nil {
				h.t.Fatalf("marshal body: %v", err)
			}
			bodyReader = bytes.NewReader(raw)
		}
	}
	req, err := http.NewRequest(method, h.server.URL+path, bodyReader)
	if err != nil {
		h.t.Fatalf("NewRequest: %v", err)
	}
	if body != nil && (headers == nil || headers["Content-Type"] == "") {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		h.t.Fatalf("read resp %s %s: %v", method, path, err)
	}
	return resp.StatusCode, resp.Header, resp.Cookies(), raw
}

func (h *fullHarness) createRepo(name string, vis domain.RepoVisibility, pol map[string]any) *domain.Repository {
	h.t.Helper()
	payload := map[string]any{
		"name":           name,
		"visibility":     string(vis),
		"default_branch": "main",
	}
	if pol != nil {
		payload["policy"] = pol
	}
	st, _, _, raw := h.do(http.MethodPost, "/api/v1/repositories", h.ownerPAT, nil, nil, payload)
	if st != http.StatusCreated {
		h.t.Fatalf("create repo %s (%d): %s", name, st, string(raw))
	}
	var out struct {
		domain.Repository
	}
	_ = json.Unmarshal(raw, &out)
	return &out.Repository
}

func seedUpstreamFiles(t *testing.T, h *fullHarness, repo *domain.Repository, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	bareDir := filepath.Join(root, "upstream.git")
	workDir := filepath.Join(root, "work")
	runGitCmd(t, "", "init", "--bare", "--initial-branch=main", bareDir)
	runGitCmd(t, "", "clone", bareDir, workDir)
	runGitCmd(t, workDir, "config", "user.name", "Alice")
	runGitCmd(t, workDir, "config", "user.email", "alice@verset.dev")
	for rel, content := range files {
		full := filepath.Join(workDir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	runGitCmd(t, workDir, "add", ".")
	runGitCmd(t, workDir, "commit", "-m", "initial seed commit")
	runGitCmd(t, workDir, "push", "origin", "main")

	repo.MirrorEnabled = true
	repo.MirrorUpstreamURL = &bareDir
	repo.MirrorAuthKind = domain.MirrorAuthNone
	repo.UpdatedAt = domain.NowUTC()
	if err := h.store.UpdateRepository(context.Background(), repo); err != nil {
		t.Fatalf("UpdateRepository mirror: %v", err)
	}
	if _, err := h.mirrorSyncer.SyncRepo(context.Background(), repo.ID); err != nil {
		t.Fatalf("SyncRepo: %v", err)
	}
	return bareDir
}

func generateTestSSHKey(t *testing.T) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatalf("ssh.NewPublicKey: %v", err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub))) + " alice@laptop"
}

func TestAirtightRBACOrgsTeamsAndCollaborators(t *testing.T) {
	h := newFullHarness(t, fullHarnessOpts{})

	privRepo := h.createRepo("secret-core", domain.VisibilityPrivate, nil)
	intRepo := h.createRepo("internal-lib", domain.VisibilityInternal, nil)
	pubRepo := h.createRepo("public-sdk", domain.VisibilityPublic, nil)

	// 1. Unrelated member & viewer are DENIED 403 on private repo (read & write).
	for _, pat := range []string{h.memberPAT, h.viewerPAT} {
		st, _, _, _ := h.do(http.MethodGet, "/api/v1/repositories/alice/secret-core", pat, nil, nil, nil)
		if st != http.StatusForbidden {
			t.Fatalf("unrelated user GET private repo got %d, want 403", st)
		}
		st, _, _, _ = h.do(http.MethodPost, "/api/v1/repositories/alice/secret-core/intents", pat, nil, nil, map[string]any{"title": "sneaky"})
		if st != http.StatusForbidden {
			t.Fatalf("unrelated user POST private repo got %d, want 403", st)
		}
	}
	// Anonymous is DENIED 401 on private & internal, ALLOWED 200 GET on public, DENIED POST on public.
	st, _, _, _ := h.do(http.MethodGet, "/api/v1/repositories/alice/secret-core", "", nil, nil, nil)
	if st != http.StatusUnauthorized {
		t.Fatalf("anon GET private got %d, want 401", st)
	}
	st, _, _, _ = h.do(http.MethodGet, "/api/v1/repositories/alice/internal-lib", "", nil, nil, nil)
	if st != http.StatusUnauthorized {
		t.Fatalf("anon GET internal got %d, want 401", st)
	}
	st, _, _, _ = h.do(http.MethodGet, "/api/v1/repositories/alice/public-sdk", "", nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("anon GET public got %d, want 200", st)
	}
	st, _, _, _ = h.do(http.MethodPost, "/api/v1/repositories/alice/public-sdk/intents", "", nil, nil, map[string]any{"title": "anon"})
	if st != http.StatusUnauthorized {
		t.Fatalf("anon POST public got %d, want 401", st)
	}

	// Internal repo: unrelated member can read (200), cannot write (403); admin has full access.
	st, _, _, _ = h.do(http.MethodGet, "/api/v1/repositories/alice/internal-lib", h.memberPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("member GET internal got %d, want 200", st)
	}
	st, _, _, _ = h.do(http.MethodPost, "/api/v1/repositories/alice/internal-lib/intents", h.memberPAT, nil, nil, map[string]any{"title": "blocked"})
	if st != http.StatusForbidden {
		t.Fatalf("member POST internal got %d, want 403", st)
	}
	st, _, _, _ = h.do(http.MethodGet, "/api/v1/repositories/alice/secret-core", h.adminPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("admin GET private got %d, want 200", st)
	}
	_ = intRepo
	_ = pubRepo

	// 2. Direct Collaborators: grant read -> GET allowed, POST denied; upgrade write -> POST allowed; remove -> 403.
	st, _, _, raw := h.do(http.MethodPut, "/api/v1/repositories/alice/secret-core/collaborators/"+h.memberUser.ID, h.ownerPAT, nil, nil, map[string]any{
		"permission": "read",
	})
	if st != http.StatusOK {
		t.Fatalf("PUT collaborator read (%d): %s", st, string(raw))
	}
	// GET /api/v1/repositories now lists private repo for Bob via ListRepositoriesAccessibleByUser!
	st, _, _, rawList := h.do(http.MethodGet, "/api/v1/repositories", h.memberPAT, nil, nil, nil)
	if st != http.StatusOK || !strings.Contains(string(rawList), privRepo.ID) {
		t.Fatalf("collaborator should see private repo in GET /repositories (%d): %s", st, string(rawList))
	}
	st, _, _, _ = h.do(http.MethodGet, "/api/v1/repositories/alice/secret-core", h.memberPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("read collaborator GET private got %d, want 200", st)
	}
	st, _, _, _ = h.do(http.MethodPost, "/api/v1/repositories/alice/secret-core/intents", h.memberPAT, nil, nil, map[string]any{"title": "denied"})
	if st != http.StatusForbidden {
		t.Fatalf("read collaborator POST private got %d, want 403", st)
	}
	st, _, _, _ = h.do(http.MethodPut, "/api/v1/repositories/alice/secret-core/collaborators/"+h.memberUser.ID, h.ownerPAT, nil, nil, map[string]any{
		"permission": "write",
	})
	if st != http.StatusOK {
		t.Fatalf("PUT collaborator write got %d", st)
	}
	st, _, _, _ = h.do(http.MethodPost, "/api/v1/repositories/alice/secret-core/intents", h.memberPAT, nil, nil, map[string]any{"title": "allowed"})
	if st != http.StatusCreated {
		t.Fatalf("write collaborator POST private got %d, want 201", st)
	}
	st, _, _, _ = h.do(http.MethodDelete, "/api/v1/repositories/alice/secret-core/collaborators/"+h.memberUser.ID, h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("DELETE collaborator got %d", st)
	}
	st, _, _, _ = h.do(http.MethodGet, "/api/v1/repositories/alice/secret-core", h.memberPAT, nil, nil, nil)
	if st != http.StatusForbidden {
		t.Fatalf("removed collaborator GET private got %d, want 403", st)
	}

	// 3. Organizations, Nested Teams & Repo Team Grants
	st, _, _, rawOrg := h.do(http.MethodPost, "/api/v1/orgs", h.ownerPAT, nil, nil, map[string]any{
		"slug": "acme", "display_name": "Acme Corp", "description": "Engineering",
	})
	if st != http.StatusCreated {
		t.Fatalf("POST /orgs (%d): %s", st, string(rawOrg))
	}
	st, _, _, _ = h.do(http.MethodPatch, "/api/v1/orgs/acme", h.ownerPAT, nil, nil, map[string]any{"display_name": "Acme Labs"})
	if st != http.StatusOK {
		t.Fatalf("PATCH /orgs/acme got %d", st)
	}
	st, _, _, _ = h.do(http.MethodPut, "/api/v1/orgs/acme/members/"+h.memberUser.ID, h.ownerPAT, nil, nil, map[string]any{"role": "member"})
	if st != http.StatusOK {
		t.Fatalf("PUT org member got %d", st)
	}
	st, _, _, rawParent := h.do(http.MethodPost, "/api/v1/orgs/acme/teams", h.ownerPAT, nil, nil, map[string]any{
		"slug": "platform", "name": "Platform",
	})
	if st != http.StatusCreated {
		t.Fatalf("POST parent team (%d): %s", st, string(rawParent))
	}
	var parentTeam domain.Team
	_ = json.Unmarshal(rawParent, &parentTeam)

	st, _, _, rawChild := h.do(http.MethodPost, "/api/v1/orgs/acme/teams", h.ownerPAT, nil, nil, map[string]any{
		"slug": "storage", "name": "Storage", "parent_team_id": parentTeam.TeamID,
	})
	if st != http.StatusCreated {
		t.Fatalf("POST child team (%d): %s", st, string(rawChild))
	}
	var childTeam domain.Team
	_ = json.Unmarshal(rawChild, &childTeam)

	st, _, _, _ = h.do(http.MethodPut, "/api/v1/orgs/acme/teams/storage/members/"+h.memberUser.ID, h.ownerPAT, nil, nil, map[string]any{"role": "member"})
	if st != http.StatusOK {
		t.Fatalf("PUT child team member got %d", st)
	}
	// Grant parent team write access to secret-core -> child team member Bob inherits write access!
	st, _, _, rawRT := h.do(http.MethodPut, "/api/v1/repositories/alice/secret-core/teams/"+parentTeam.TeamID, h.ownerPAT, nil, nil, map[string]any{
		"permission": "write",
	})
	if st != http.StatusOK {
		t.Fatalf("PUT repo team (%d): %s", st, string(rawRT))
	}
	st, _, _, _ = h.do(http.MethodPost, "/api/v1/repositories/alice/secret-core/intents", h.memberPAT, nil, nil, map[string]any{"title": "via nested team"})
	if st != http.StatusCreated {
		t.Fatalf("nested team member POST private got %d, want 201", st)
	}
	st, _, _, _ = h.do(http.MethodDelete, "/api/v1/repositories/alice/secret-core/teams/"+parentTeam.TeamID, h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("DELETE repo team got %d", st)
	}
	st, _, _, _ = h.do(http.MethodGet, "/api/v1/repositories/alice/secret-core", h.memberPAT, nil, nil, nil)
	if st != http.StatusForbidden {
		t.Fatalf("after removing repo team, member GET private got %d, want 403", st)
	}

	// Delete team & org
	st, _, _, _ = h.do(http.MethodDelete, "/api/v1/orgs/acme/teams/storage", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("DELETE child team got %d", st)
	}
	st, _, _, _ = h.do(http.MethodDelete, "/api/v1/orgs/acme", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("DELETE org got %d", st)
	}
}

func TestAuthSessionsUsersSSHKeysPATsAndAgentPatch(t *testing.T) {
	h := newFullHarness(t, fullHarnessOpts{})

	// 1. Admin creates user with password
	st, _, _, rawUser := h.do(http.MethodPost, "/api/v1/users", h.adminPAT, nil, nil, map[string]any{
		"username":     "carol",
		"email":        "carol@verset.dev",
		"display_name": "Carol",
		"password":     "s3cret-pass!",
		"role":         "member",
	})
	if st != http.StatusCreated {
		t.Fatalf("POST /users (%d): %s", st, string(rawUser))
	}
	var carol domain.User
	_ = json.Unmarshal(rawUser, &carol)

	// Non-admin cannot create users
	st, _, _, _ = h.do(http.MethodPost, "/api/v1/users", h.ownerPAT, nil, nil, map[string]any{
		"username": "nope", "email": "nope@verset.dev",
	})
	if st != http.StatusForbidden {
		t.Fatalf("non-admin POST /users got %d, want 403", st)
	}

	// 2. Login -> sets verset_session (HttpOnly) + verset_csrf cookies
	st, _, cookies, rawLogin := h.do(http.MethodPost, "/api/v1/auth/login", "", nil, nil, map[string]any{
		"username": "carol", "password": "s3cret-pass!",
	})
	if st != http.StatusOK {
		t.Fatalf("POST /auth/login (%d): %s", st, string(rawLogin))
	}
	var loginResp struct {
		User      domain.User `json:"user"`
		CSRFToken string      `json:"csrf_token"`
		ExpiresAt string      `json:"expires_at"`
	}
	_ = json.Unmarshal(rawLogin, &loginResp)
	if loginResp.CSRFToken == "" || loginResp.User.ID != carol.ID {
		t.Fatalf("unexpected login response: %s", string(rawLogin))
	}
	var hasSessionCookie, hasCSRFCookie bool
	for _, c := range cookies {
		if c.Name == auth.SessionCookieName && c.HttpOnly && c.Value != "" {
			hasSessionCookie = true
		}
		if c.Name == auth.CSRFCookieName && !c.HttpOnly && c.Value == loginResp.CSRFToken {
			hasCSRFCookie = true
		}
	}
	if !hasSessionCookie || !hasCSRFCookie {
		t.Fatalf("expected HttpOnly session + csrf cookies, got %+v", cookies)
	}

	// 3. GET /auth/session via cookie works
	st, _, _, rawSess := h.do(http.MethodGet, "/api/v1/auth/session", "", nil, cookies, nil)
	if st != http.StatusOK || !strings.Contains(string(rawSess), `"auth_method":"session"`) {
		t.Fatalf("GET /auth/session (%d): %s", st, string(rawSess))
	}

	// 4. Unsafe method via cookie WITHOUT X-CSRF-Token -> 403 CSRF_TOKEN_INVALID; WITH X-CSRF-Token -> 200
	st, _, _, rawNoCSRF := h.do(http.MethodPatch, "/api/v1/users/"+carol.ID, "", nil, cookies, map[string]any{"display_name": "Carol Updated"})
	if st != http.StatusForbidden || !strings.Contains(string(rawNoCSRF), "CSRF_TOKEN_INVALID") {
		t.Fatalf("missing CSRF expected 403 CSRF_TOKEN_INVALID, got %d: %s", st, string(rawNoCSRF))
	}
	csrfHdr := map[string]string{auth.CSRFHeaderName: loginResp.CSRFToken}
	st, _, _, _ = h.do(http.MethodPatch, "/api/v1/users/"+carol.ID, "", csrfHdr, cookies, map[string]any{"display_name": "Carol Updated"})
	if st != http.StatusOK {
		t.Fatalf("self PATCH with CSRF got %d, want 200", st)
	}
	// Self cannot escalate own role
	st, _, _, _ = h.do(http.MethodPatch, "/api/v1/users/"+carol.ID, "", csrfHdr, cookies, map[string]any{"role": "admin"})
	if st != http.StatusForbidden {
		t.Fatalf("self role escalation got %d, want 403", st)
	}

	// 5. Password change verifies current_password
	st, _, _, _ = h.do(http.MethodPut, "/api/v1/users/"+carol.ID+"/password", "", csrfHdr, cookies, map[string]any{
		"current_password": "wrong-password", "new_password": "new-password-2!",
	})
	if st != http.StatusForbidden {
		t.Fatalf("wrong current_password got %d, want 403", st)
	}
	st, _, _, _ = h.do(http.MethodPut, "/api/v1/users/"+carol.ID+"/password", "", csrfHdr, cookies, map[string]any{
		"current_password": "s3cret-pass!", "new_password": "new-password-2!",
	})
	if st != http.StatusOK {
		t.Fatalf("valid password update got %d, want 200", st)
	}

	// 6. SSH Keys: reject ssh-dss, accept ed25519, reject dup, delete
	st, _, _, _ = h.do(http.MethodPost, "/api/v1/me/ssh-keys", "", csrfHdr, cookies, map[string]any{
		"title":      "bad-dsa",
		"public_key": "ssh-dss AAAAB3NzaC1kc3MAAACBANotARealKey== bad@host",
	})
	if st != http.StatusBadRequest {
		t.Fatalf("ssh-dss expected 400, got %d", st)
	}
	validKey := generateTestSSHKey(t)
	st, _, _, rawKey := h.do(http.MethodPost, "/api/v1/me/ssh-keys", "", csrfHdr, cookies, map[string]any{
		"title": "Laptop Ed25519", "public_key": validKey,
	})
	if st != http.StatusCreated {
		t.Fatalf("POST /me/ssh-keys (%d): %s", st, string(rawKey))
	}
	var sshKey domain.SSHPublicKey
	_ = json.Unmarshal(rawKey, &sshKey)
	st, _, _, _ = h.do(http.MethodPost, "/api/v1/me/ssh-keys", "", csrfHdr, cookies, map[string]any{
		"title": "Dup", "public_key": validKey,
	})
	if st != http.StatusConflict {
		t.Fatalf("duplicate SSH key expected 409, got %d", st)
	}
	st, _, _, rawKeys := h.do(http.MethodGet, "/api/v1/users/"+carol.ID+"/ssh-keys", "", nil, cookies, nil)
	if st != http.StatusOK || !strings.Contains(string(rawKeys), sshKey.ID) {
		t.Fatalf("GET user ssh-keys (%d): %s", st, string(rawKeys))
	}
	st, _, _, _ = h.do(http.MethodDelete, "/api/v1/me/ssh-keys/"+sshKey.ID, "", csrfHdr, cookies, nil)
	if st != http.StatusOK {
		t.Fatalf("DELETE ssh key got %d", st)
	}

	// 7. Mint/List/Revoke Human PATs (/api/v1/tokens/pat)
	st, _, _, rawPAT := h.do(http.MethodPost, "/api/v1/tokens/pat", "", csrfHdr, cookies, map[string]any{"ttl_seconds": 3600})
	if st != http.StatusCreated {
		t.Fatalf("POST /tokens/pat (%d): %s", st, string(rawPAT))
	}
	var patResp struct {
		TokenID        string `json:"token_id"`
		PlaintextToken string `json:"plaintext_token"`
	}
	_ = json.Unmarshal(rawPAT, &patResp)
	if !strings.HasPrefix(patResp.PlaintextToken, "vsp_") {
		t.Fatalf("expected vsp_ PAT, got %q", patResp.PlaintextToken)
	}
	st, _, _, rawPATSess := h.do(http.MethodGet, "/api/v1/auth/session", patResp.PlaintextToken, nil, nil, nil)
	if st != http.StatusOK || !strings.Contains(string(rawPATSess), `"auth_method":"pat"`) {
		t.Fatalf("GET /auth/session via PAT (%d): %s", st, string(rawPATSess))
	}
	st, _, _, rawPATList := h.do(http.MethodGet, "/api/v1/tokens/pat", patResp.PlaintextToken, nil, nil, nil)
	if st != http.StatusOK || !strings.Contains(string(rawPATList), patResp.TokenID) {
		t.Fatalf("GET /tokens/pat (%d): %s", st, string(rawPATList))
	}
	st, _, _, _ = h.do(http.MethodDelete, "/api/v1/tokens/pat/"+patResp.TokenID, patResp.PlaintextToken, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("DELETE /tokens/pat got %d", st)
	}
	st, _, _, _ = h.do(http.MethodGet, "/api/v1/auth/session", patResp.PlaintextToken, nil, nil, nil)
	if st != http.StatusUnauthorized {
		t.Fatalf("revoked PAT expected 401, got %d", st)
	}

	// 8. Logout revokes cookie session
	st, _, _, _ = h.do(http.MethodPost, "/api/v1/auth/logout", "", csrfHdr, cookies, nil)
	if st != http.StatusOK {
		t.Fatalf("POST /auth/logout got %d", st)
	}
	st, _, _, _ = h.do(http.MethodGet, "/api/v1/auth/session", "", nil, cookies, nil)
	if st != http.StatusUnauthorized {
		t.Fatalf("logged out session expected 401, got %d", st)
	}

	// 9. PATCH /api/v1/agents/{agent_id}
	st, _, _, _ = h.do(http.MethodPatch, "/api/v1/agents/"+h.agent.ID, h.memberPAT, nil, nil, map[string]any{"status": "disabled"})
	if st != http.StatusForbidden {
		t.Fatalf("non-owner PATCH agent expected 403, got %d", st)
	}
	st, _, _, rawAg := h.do(http.MethodPatch, "/api/v1/agents/"+h.agent.ID, h.ownerPAT, nil, nil, map[string]any{
		"status":          "disabled",
		"display_name":    "Coder CLI v2",
		"agent_card_json": `{"version":"2.0"}`,
		"public_key_pem":  "-----BEGIN PUBLIC KEY-----\nTEST\n-----END PUBLIC KEY-----",
	})
	if st != http.StatusOK {
		t.Fatalf("owner PATCH agent (%d): %s", st, string(rawAg))
	}
	var updatedAg domain.AgentIdentity
	_ = json.Unmarshal(rawAg, &updatedAg)
	if updatedAg.IsActive || updatedAg.DisplayName != "Coder CLI v2" || updatedAg.PublicKeyPEM == nil {
		t.Fatalf("unexpected updated agent: %+v", updatedAg)
	}

	// 10. Admin lists & deletes user
	st, _, _, rawUsers := h.do(http.MethodGet, "/api/v1/users", h.adminPAT, nil, nil, nil)
	if st != http.StatusOK || !strings.Contains(string(rawUsers), "carol") {
		t.Fatalf("admin GET /users (%d): %s", st, string(rawUsers))
	}
	st, _, _, _ = h.do(http.MethodDelete, "/api/v1/users/"+carol.ID, h.adminPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("admin DELETE /users got %d", st)
	}
}

func TestPersistentIdempotencyMetricsOpenAPIMirrorAndRepoDelete(t *testing.T) {
	h := newFullHarness(t, fullHarnessOpts{mirrorPushEnabled: true})

	// 1. Persistent Idempotency across Router restarts (new Router on same SQLite store!)
	idemHdr := map[string]string{"Idempotency-Key": "persist-repo-create-1"}
	body := map[string]any{"name": "idem-repo", "visibility": "private"}
	st1, _, _, raw1 := h.do(http.MethodPost, "/api/v1/repositories", h.ownerPAT, idemHdr, nil, body)
	if st1 != http.StatusCreated {
		t.Fatalf("initial POST repo (%d): %s", st1, string(raw1))
	}

	// Construct a brand new Router sharing the same SQLite store (fresh empty in-memory LRU cache)
	rt2, err := api.NewRouter(api.Dependencies{
		Config: h.cfg, Store: h.store, Blobs: h.blobs, Engine: h.engine, Tokens: h.tokens,
	})
	if err != nil {
		t.Fatalf("second NewRouter: %v", err)
	}
	srv2 := httptest.NewServer(rt2)
	defer srv2.Close()

	reqReplay, _ := http.NewRequest(http.MethodPost, srv2.URL+"/api/v1/repositories", strings.NewReader(`{"name":"idem-repo","visibility":"private"}`))
	reqReplay.Header.Set("Content-Type", "application/json")
	reqReplay.Header.Set("Authorization", "Bearer "+h.ownerPAT)
	reqReplay.Header.Set("Idempotency-Key", "persist-repo-create-1")
	resp2, err := http.DefaultClient.Do(reqReplay)
	if err != nil {
		t.Fatalf("replay across restart: %v", err)
	}
	raw2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusCreated || resp2.Header.Get("X-Idempotency-Replayed") != "true" || !bytes.Equal(raw1, raw2) {
		t.Fatalf("persistent idempotency replay failed: status=%d replayed=%q raw2=%s", resp2.StatusCode, resp2.Header.Get("X-Idempotency-Replayed"), string(raw2))
	}

	// Different body with same key across restart -> 409 IDEMPOTENCY_CONFLICT
	reqDiff, _ := http.NewRequest(http.MethodPost, srv2.URL+"/api/v1/repositories", strings.NewReader(`{"name":"other-repo","visibility":"private"}`))
	reqDiff.Header.Set("Content-Type", "application/json")
	reqDiff.Header.Set("Authorization", "Bearer "+h.ownerPAT)
	reqDiff.Header.Set("Idempotency-Key", "persist-repo-create-1")
	respDiff, err := http.DefaultClient.Do(reqDiff)
	if err != nil {
		t.Fatalf("diff payload replay: %v", err)
	}
	respDiff.Body.Close()
	if respDiff.StatusCode != http.StatusConflict {
		t.Fatalf("mismatched body on persisted idempotency key got %d, want 409", respDiff.StatusCode)
	}

	// 2. Prometheus /metrics & /api/v1/metrics + OpenAPI 3.1
	for _, mPath := range []string{"/metrics", "/api/v1/metrics"} {
		st, hdr, _, rawM := h.do(http.MethodGet, mPath, "", nil, nil, nil)
		if st != http.StatusOK || !strings.Contains(hdr.Get("Content-Type"), "text/plain") {
			t.Fatalf("GET %s failed (%d, %q)", mPath, st, hdr.Get("Content-Type"))
		}
		text := string(rawM)
		for _, want := range []string{
			"verset_http_requests_total",
			"verset_http_request_duration_seconds_sum",
			"verset_sse_active_connections",
			"go_goroutines",
			"go_memstats_heap_alloc_bytes",
			"verset_repositories_total",
		} {
			if !strings.Contains(text, want) {
				t.Fatalf("GET %s missing metric %q", mPath, want)
			}
		}
	}

	st, _, _, rawSpec := h.do(http.MethodGet, "/api/v1/openapi.json", "", nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("GET /openapi.json got %d", st)
	}
	var spec map[string]any
	if err := json.Unmarshal(rawSpec, &spec); err != nil || spec["openapi"] != "3.1.0" {
		t.Fatalf("invalid OpenAPI 3.1 spec: err=%v openapi=%v", err, spec["openapi"])
	}

	// 3. G7 Mirror Fix (all fields persisted!) + Bidirectional Trunk Push
	repo := h.createRepo("mirror-bi", domain.VisibilityPrivate, nil)
	bareUpstream := seedUpstreamFiles(t, h, repo, map[string]string{"README.md": "hello\n"})

	st, _, _, rawMir := h.do(http.MethodPut, "/api/v1/repositories/alice/mirror-bi/mirror", h.ownerPAT, nil, nil, map[string]any{
		"mirror_enabled":               true,
		"mirror_upstream_url":          bareUpstream,
		"mirror_provider":              "github",
		"mirror_upstream_trunk_branch": "main",
		"mirror_auth_kind":             "none",
		"mirror_webhook_secret_ref":    "env:GH_HOOK_SEC",
		"mirror_sync_interval_sec":     600,
		"mirror_bidirectional":         true,
		"mirror_remote_api_base":       "https://api.github.example",
	})
	if st != http.StatusOK {
		t.Fatalf("PUT /mirror (%d): %s", st, string(rawMir))
	}
	var mirOut domain.Repository
	_ = json.Unmarshal(rawMir, &mirOut)
	if mirOut.MirrorProvider != "github" ||
		mirOut.MirrorUpstreamTrunkBranch != "main" ||
		mirOut.MirrorWebhookSecretRef != "env:GH_HOOK_SEC" ||
		mirOut.MirrorIntervalSec != 600 ||
		!mirOut.MirrorBidirectional ||
		mirOut.MirrorRemoteAPIBase != "https://api.github.example" {
		t.Fatalf("mirror fields dropped or mismatched: %+v", mirOut)
	}

	st, _, _, rawPush := h.do(http.MethodPost, "/api/v1/repositories/alice/mirror-bi/mirror/push", h.ownerPAT, nil, nil, map[string]any{
		"mode": "trunk",
	})
	if st != http.StatusOK || !strings.Contains(string(rawPush), `"pushed":true`) {
		t.Fatalf("POST /mirror/push trunk (%d): %s", st, string(rawPush))
	}

	// 4. DELETE repository (owner/admin only)
	st, _, _, _ = h.do(http.MethodDelete, "/api/v1/repositories/alice/mirror-bi", h.memberPAT, nil, nil, nil)
	if st != http.StatusForbidden {
		t.Fatalf("non-owner DELETE repo got %d, want 403", st)
	}
	st, _, _, _ = h.do(http.MethodDelete, "/api/v1/repositories/alice/mirror-bi", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("owner DELETE repo got %d, want 200", st)
	}
	st, _, _, _ = h.do(http.MethodGet, "/api/v1/repositories/alice/mirror-bi", h.ownerPAT, nil, nil, nil)
	if st != http.StatusNotFound {
		t.Fatalf("GET deleted repo got %d, want 404", st)
	}
}

func TestStacksLifecycleSuggestionsBestOfNAndVerificationAttestation(t *testing.T) {
	var cbMu sync.Mutex
	var cbToken string
	whHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			CallbackToken string `json:"callback_token"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		cbMu.Lock()
		cbToken = body.CallbackToken
		cbMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})

	h := newFullHarness(t, fullHarnessOpts{webhookHandler: whHandler})
	repo := h.createRepo("stack-ops", domain.VisibilityPrivate, map[string]any{
		"require_plan_gate":    false,
		"require_verification": false,
	})
	seedUpstreamFiles(t, h, repo, map[string]string{
		"app.go": "package app\n\nfunc Value() int {\n\treturn 1\n}\n",
	})

	// Create intent for Best-of-N selection
	st, _, _, rawIntent := h.do(http.MethodPost, "/api/v1/repositories/alice/stack-ops/intents", h.ownerPAT, nil, nil, map[string]any{
		"title": "Improve Value()",
	})
	if st != http.StatusCreated {
		t.Fatalf("create intent (%d): %s", st, string(rawIntent))
	}
	var intent domain.Intent
	_ = json.Unmarshal(rawIntent, &intent)

	// Mint agent token and apply two candidate stacks
	mintRes, err := h.tokens.MintCapabilityToken(context.Background(), auth.MintTokenRequest{
		TokenKind:       domain.TokenKindAgentCapability,
		OperatorID:      h.ownerUser.ID,
		AgentIdentityID: &h.agent.ID,
		RepoID:          &repo.ID,
		IntentID:        &intent.ID,
		Scopes:          []domain.Scope{domain.ScopeReadRepo, domain.ScopeWriteChanges, domain.ScopeExecVerify},
		WritePathGlobs:  []string{"**"},
		TTL:             time.Hour,
	})
	if err != nil {
		t.Fatalf("mint agent token: %v", err)
	}
	claims, _ := h.tokens.AuthenticateAgentToken(context.Background(), mintRes.PlaintextToken, auth.AuthOptions{ExpectedRepoID: repo.ID})

	patch1, err := h.engine.ApplyPatch(context.Background(), jjengine.ApplyPatchRequest{
		RepoID: repo.ID, IntentID: &intent.ID, Title: "candidate 1", PatchMode: "file_ops",
		FileOps: []jjengine.FileOp{{Op: "upsert", Path: "app.go", Content: "package app\n\nfunc Value() int {\n\treturn 2\n}\n"}},
		Claims:  claims, OperatorID: h.ownerUser.ID, AgentIdentityID: &h.agent.ID,
	})
	if err != nil {
		t.Fatalf("ApplyPatch 1: %v", err)
	}

	// 1. Close & Reopen Stack
	st, _, _, rawClosed := h.do(http.MethodPost, "/api/v1/repositories/alice/stack-ops/stacks/"+patch1.StackID+"/close", h.ownerPAT, nil, nil, map[string]any{"reason": "superseded"})
	if st != http.StatusOK || !strings.Contains(string(rawClosed), `"status":"closed"`) {
		t.Fatalf("close stack (%d): %s", st, string(rawClosed))
	}
	st, _, _, rawOpen := h.do(http.MethodPost, "/api/v1/repositories/alice/stack-ops/stacks/"+patch1.StackID+"/reopen", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK || !strings.Contains(string(rawOpen), `"status":"open"`) {
		t.Fatalf("reopen stack (%d): %s", st, string(rawOpen))
	}

	// 2. Best-of-N Select
	rank1 := 1
	st, _, _, rawSel := h.do(http.MethodPost, "/api/v1/repositories/alice/stack-ops/stacks/"+patch1.StackID+"/select", h.ownerPAT, nil, nil, map[string]any{
		"intent_id": intent.ID,
		"rank":      rank1,
	})
	if st != http.StatusOK || !strings.Contains(string(rawSel), `"is_selected":true`) || !strings.Contains(string(rawSel), `"rank":1`) {
		t.Fatalf("select stack (%d): %s", st, string(rawSel))
	}

	// 3. Rebase Stack
	st, _, _, rawReb := h.do(http.MethodPost, "/api/v1/repositories/alice/stack-ops/stacks/"+patch1.StackID+"/rebase", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK || !strings.Contains(string(rawReb), patch1.StackID) {
		t.Fatalf("rebase stack (%d): %s", st, string(rawReb))
	}

	// 4. Suggested Patch Comment & Apply Suggestion
	suggestedDiff := "--- a/app.go\n+++ b/app.go\n@@ -1,5 +1,5 @@\n package app\n \n func Value() int {\n-\treturn 2\n+\treturn 42\n }\n"
	st, _, _, rawComm := h.do(http.MethodPost, "/api/v1/repositories/alice/stack-ops/changes/"+patch1.JJChangeID+"/comments", h.ownerPAT, nil, nil, map[string]any{
		"change_revision_id": patch1.RevisionID,
		"file_path":          "app.go",
		"line_start":         4,
		"body_markdown":      "Return 42 instead",
		"severity":           "suggestion",
		"suggested_patch":    suggestedDiff,
	})
	if st != http.StatusCreated {
		t.Fatalf("create suggested comment (%d): %s", st, string(rawComm))
	}
	var comm domain.ReviewComment
	_ = json.Unmarshal(rawComm, &comm)
	if comm.SuggestedPatch == "" {
		t.Fatalf("expected suggested_patch persisted on comment: %+v", comm)
	}

	st, _, _, rawApply := h.do(http.MethodPost, "/api/v1/repositories/alice/stack-ops/comments/"+comm.ID+"/apply-suggestion", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK || !strings.Contains(string(rawApply), `"revision_no":2`) {
		t.Fatalf("apply suggestion (%d): %s", st, string(rawApply))
	}

	// 5. Verification SARIF 2.1.0 + Cobertura XML Ingest + DSSE Attestation Get & Verify
	st, _, _, rawTrig := h.do(http.MethodPost, "/api/v1/repositories/alice/stack-ops/verifications/trigger", h.ownerPAT, nil, nil, map[string]any{
		"jj_change_id":          patch1.JJChangeID,
		"runner_kind":           "external_webhook",
		"target_suite":          "ci-full",
		"force_bypass_debounce": true,
	})
	if st != http.StatusAccepted {
		t.Fatalf("trigger external_webhook (%d): %s", st, string(rawTrig))
	}
	var trigOut api.BundleResponse
	_ = json.Unmarshal(rawTrig, &trigOut)

	cbMu.Lock()
	tok := cbToken
	cbMu.Unlock()

	sarifPayload := json.RawMessage(`{
		"version": "2.1.0",
		"runs": [{
			"tool": {"driver": {"name": "golangci-lint"}},
			"results": [{
				"ruleId": "SA1000",
				"level": "warning",
				"message": {"text": "consider adding doc comment"},
				"locations": [{"physicalLocation": {"artifactLocation": {"uri": "app.go"}, "region": {"startLine": 3}}}]
			}]
		}]
	}`)
	coberturaXML := `<?xml version="1.0" ?>
<coverage line-rate="0.85" lines-valid="20" lines-covered="17">
  <packages><package name="app"><classes>
    <class name="app" filename="app.go" line-rate="0.85">
      <lines><line number="3" hits="1"/><line number="4" hits="0"/></lines>
    </class>
  </classes></package></packages>
</coverage>`

	st, _, _, rawIng := h.do(http.MethodPost, "/api/v1/verification-bundles/"+trigOut.ID+"/ingest", "", map[string]string{
		"X-Verset-Callback-Token": tok,
	}, nil, map[string]any{
		"status":        "passed",
		"sarif_json":    sarifPayload,
		"cobertura_xml": coberturaXML,
	})
	if st != http.StatusOK {
		t.Fatalf("ingest with SARIF+Cobertura (%d): %s", st, string(rawIng))
	}
	var ingOut api.BundleResponse
	_ = json.Unmarshal(rawIng, &ingOut)
	if len(ingOut.Diagnostics) != 1 || ingOut.CoverageReport == nil || ingOut.AttestationFormat != domain.AttestationInTotoDSSEV1 || ingOut.AttestationBlobSHA == nil {
		t.Fatalf("expected diagnostics, coverage_report, and DSSE attestation on bundle: %+v", ingOut)
	}

	// GET attestation + POST attestation/verify (valid & tampered)
	st, _, _, rawAtt := h.do(http.MethodGet, "/api/v1/repositories/alice/stack-ops/verifications/"+trigOut.ID+"/attestation", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK || !strings.Contains(string(rawAtt), `"in-toto-dsse-v1"`) || !strings.Contains(string(rawAtt), `"statement"`) {
		t.Fatalf("GET attestation (%d): %s", st, string(rawAtt))
	}

	st, _, _, rawVerOK := h.do(http.MethodPost, "/api/v1/repositories/alice/stack-ops/verifications/"+trigOut.ID+"/attestation/verify", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK || !strings.Contains(string(rawVerOK), `"valid":true`) {
		t.Fatalf("POST attestation/verify valid (%d): %s", st, string(rawVerOK))
	}

	tampered := map[string]any{
		"envelope": map[string]any{
			"payloadType": "application/vnd.in-toto+json",
			"payload":     "e30=",
			"signatures":  []map[string]any{{"keyid": h.signer.KeyID(), "sig": "AAAA"}},
		},
	}
	st, _, _, rawVerBad := h.do(http.MethodPost, "/api/v1/repositories/alice/stack-ops/verifications/"+trigOut.ID+"/attestation/verify", h.ownerPAT, nil, nil, tampered)
	if st != http.StatusUnprocessableEntity || !strings.Contains(string(rawVerBad), `"valid":false`) {
		t.Fatalf("POST attestation/verify tampered expected 422 valid:false, got %d: %s", st, string(rawVerBad))
	}
}

func TestCodeBrowserRefsSearchMemoryAndImmutableReleases(t *testing.T) {
	h := newFullHarness(t, fullHarnessOpts{})
	repo := h.createRepo("code-hub", domain.VisibilityPrivate, map[string]any{
		"protected_branches":  []string{"main", "release/*"},
		"read_deny_path_globs": []string{".env", "secrets/**"},
	})
	seedUpstreamFiles(t, h, repo, map[string]string{
		"README.md":          "# Code Hub\n",
		"AGENTS.md":          "# Agent Instructions\nAlways run go test.\n",
		".github/CODEOWNERS": "src/** @alice\n",
		"src/app.go":         "package src\n\nfunc HelloVerset() string { return \"hi\" }\n",
		"secrets/api.key":    "TOP_SECRET_VALUE=123\n",
	})

	mintRes, _ := h.tokens.MintCapabilityToken(context.Background(), auth.MintTokenRequest{
		TokenKind: domain.TokenKindAgentCapability, OperatorID: h.ownerUser.ID,
		AgentIdentityID: &h.agent.ID, RepoID: &repo.ID,
		Scopes: []domain.Scope{domain.ScopeReadRepo}, TTL: time.Hour,
	})
	vscTok := mintRes.PlaintextToken

	// 1. Tree, Blob (with agent ReadDenyPathGlobs!), Blame, Commits
	st, _, _, rawTree := h.do(http.MethodGet, "/api/v1/repositories/alice/code-hub/tree?ref=main", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK || !strings.Contains(string(rawTree), "README.md") {
		t.Fatalf("GET /tree (%d): %s", st, string(rawTree))
	}
	st, _, _, rawBlob := h.do(http.MethodGet, "/api/v1/repositories/alice/code-hub/blob?ref=main&path=src/app.go", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK || !strings.Contains(string(rawBlob), "HelloVerset") {
		t.Fatalf("GET /blob (%d): %s", st, string(rawBlob))
	}
	// Agent denied reading secrets/api.key (ReadDenyPathGlobs), while human succeeds!
	st, _, _, rawDenied := h.do(http.MethodGet, "/api/v1/repositories/alice/code-hub/blob?ref=main&path=secrets/api.key", vscTok, nil, nil, nil)
	if st != http.StatusForbidden || !strings.Contains(string(rawDenied), "PATH_SCOPE_DENIED") {
		t.Fatalf("agent read denied path expected 403 PATH_SCOPE_DENIED, got %d: %s", st, string(rawDenied))
	}
	st, _, _, _ = h.do(http.MethodGet, "/api/v1/repositories/alice/code-hub/blob?ref=main&path=secrets/api.key", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("human read secrets/api.key got %d, want 200", st)
	}
	st, _, _, rawBlame := h.do(http.MethodGet, "/api/v1/repositories/alice/code-hub/blame?ref=main&path=src/app.go", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK || !strings.Contains(string(rawBlame), "HelloVerset") {
		t.Fatalf("GET /blame (%d): %s", st, string(rawBlame))
	}
	st, _, _, rawCommits := h.do(http.MethodGet, "/api/v1/repositories/alice/code-hub/commits?ref=main&limit=5", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK || !strings.Contains(string(rawCommits), "initial seed commit") {
		t.Fatalf("GET /commits (%d): %s", st, string(rawCommits))
	}

	// 2. Branches (respecting protected_branches) & Compare & Archive
	st, _, _, _ = h.do(http.MethodPost, "/api/v1/repositories/alice/code-hub/branches", h.ownerPAT, nil, nil, map[string]any{"name": "release/v1", "target_ref": "main"})
	if st != http.StatusCreated {
		t.Fatalf("create release/v1 branch got %d", st)
	}
	st, _, _, _ = h.do(http.MethodDelete, "/api/v1/repositories/alice/code-hub/branches/release/v1", h.ownerPAT, nil, nil, nil)
	if st != http.StatusForbidden {
		t.Fatalf("delete protected branch release/v1 expected 403, got %d", st)
	}
	st, _, _, _ = h.do(http.MethodPost, "/api/v1/repositories/alice/code-hub/branches", h.ownerPAT, nil, nil, map[string]any{"name": "feat/temp", "target_ref": "main"})
	if st != http.StatusCreated {
		t.Fatalf("create feat/temp branch got %d", st)
	}
	st, _, _, rawComp := h.do(http.MethodGet, "/api/v1/repositories/alice/code-hub/compare?base=main&head=feat/temp", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK || !strings.Contains(string(rawComp), `"base_sha"`) {
		t.Fatalf("GET /compare (%d): %s", st, string(rawComp))
	}
	st, _, _, _ = h.do(http.MethodDelete, "/api/v1/repositories/alice/code-hub/branches/feat/temp", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("delete unprotected branch feat/temp got %d", st)
	}

	// Archive tar.gz & zip
	st, hdrTar, _, rawTar := h.do(http.MethodGet, "/api/v1/repositories/alice/code-hub/archive/main?format=tar.gz", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK || !strings.Contains(hdrTar.Get("Content-Type"), "gzip") || len(rawTar) < 2 || rawTar[0] != 0x1f || rawTar[1] != 0x8b {
		t.Fatalf("GET /archive tar.gz failed (%d, %q, len=%d)", st, hdrTar.Get("Content-Type"), len(rawTar))
	}
	st, hdrZip, _, rawZip := h.do(http.MethodGet, "/api/v1/repositories/alice/code-hub/archive/main?format=zip", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK || !strings.Contains(hdrZip.Get("Content-Type"), "zip") || len(rawZip) < 2 || rawZip[0] != 'P' || rawZip[1] != 'K' {
		t.Fatalf("GET /archive zip failed (%d, %q, len=%d)", st, hdrZip.Get("Content-Type"), len(rawZip))
	}

	// 3. CODEOWNERS, AGENTS.md & Lexical Search
	st, _, _, rawCO := h.do(http.MethodGet, "/api/v1/repositories/alice/code-hub/codeowners?ref=main&paths=src/app.go", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK || !strings.Contains(string(rawCO), `"@alice"`) {
		t.Fatalf("GET /codeowners (%d): %s", st, string(rawCO))
	}
	st, _, _, rawAMD := h.do(http.MethodGet, "/api/v1/repositories/alice/code-hub/agents-md?ref=main", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK || !strings.Contains(string(rawAMD), "Always run go test") {
		t.Fatalf("GET /agents-md (%d): %s", st, string(rawAMD))
	}
	st, _, _, rawSearch := h.do(http.MethodGet, "/api/v1/repositories/alice/code-hub/search?q=HelloVerset&ref=main", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK || !strings.Contains(string(rawSearch), "src/app.go") {
		t.Fatalf("GET /search (%d): %s", st, string(rawSearch))
	}

	// 4. Repository Memory CRUD
	st, _, _, _ = h.do(http.MethodPut, "/api/v1/repositories/alice/code-hub/memory/build-guide", h.ownerPAT, nil, nil, map[string]any{
		"category": "build", "content": "Run go test -race ./...",
	})
	if st != http.StatusOK {
		t.Fatalf("PUT /memory/build-guide got %d", st)
	}
	st, _, _, rawMem := h.do(http.MethodGet, "/api/v1/repositories/alice/code-hub/memory", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK || !strings.Contains(string(rawMem), "build-guide") {
		t.Fatalf("GET /memory (%d): %s", st, string(rawMem))
	}
	st, _, _, _ = h.do(http.MethodDelete, "/api/v1/repositories/alice/code-hub/memory/build-guide", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("DELETE /memory/build-guide got %d", st)
	}

	// 5. Tags + Releases + Multipart Asset Upload/Download + Immutable Lock
	st, _, _, _ = h.do(http.MethodPost, "/api/v1/repositories/alice/code-hub/tags", h.ownerPAT, nil, nil, map[string]any{
		"name": "v1.0.0", "target_ref": "main", "message": "Release v1.0.0",
	})
	if st != http.StatusCreated {
		t.Fatalf("POST /tags v1.0.0 got %d", st)
	}
	st, _, _, rawRel := h.do(http.MethodPost, "/api/v1/repositories/alice/code-hub/releases", h.ownerPAT, nil, nil, map[string]any{
		"tag_name": "v1.0.0", "name": "v1.0.0 Initial", "body_markdown": "First stable release",
	})
	if st != http.StatusCreated {
		t.Fatalf("POST /releases (%d): %s", st, string(rawRel))
	}
	var rel domain.Release
	_ = json.Unmarshal(rawRel, &rel)

	// Upload asset via multipart/form-data
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	fw, _ := mw.CreateFormFile("file", "verset-linux.tar.gz")
	_, _ = fw.Write([]byte("BINARY_RELEASE_ARTIFACT_PAYLOAD"))
	_ = mw.Close()

	st, _, _, rawAsset := h.do(http.MethodPost, "/api/v1/repositories/alice/code-hub/releases/"+rel.ReleaseID+"/assets", h.ownerPAT, map[string]string{
		"Content-Type": mw.FormDataContentType(),
	}, nil, mpBuf.Bytes())
	if st != http.StatusCreated {
		t.Fatalf("POST release asset (%d): %s", st, string(rawAsset))
	}
	var asset domain.ReleaseAsset
	_ = json.Unmarshal(rawAsset, &asset)

	// Download asset & verify download_count incremented
	st, _, _, rawDL := h.do(http.MethodGet, "/api/v1/repositories/alice/code-hub/releases/"+rel.ReleaseID+"/assets/"+asset.AssetID+"/download", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK || string(rawDL) != "BINARY_RELEASE_ARTIFACT_PAYLOAD" {
		t.Fatalf("download asset failed (%d): %q", st, string(rawDL))
	}
	st, _, _, rawRelAfter := h.do(http.MethodGet, "/api/v1/repositories/alice/code-hub/releases/"+rel.ReleaseID, h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK || !strings.Contains(string(rawRelAfter), `"download_count":1`) {
		t.Fatalf("expected download_count=1 on release detail (%d): %s", st, string(rawRelAfter))
	}

	// Lock Immutable Release (DSSE signed!)
	st, _, _, rawLock := h.do(http.MethodPost, "/api/v1/repositories/alice/code-hub/releases/"+rel.ReleaseID+"/lock", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK || !strings.Contains(string(rawLock), `"is_immutable":true`) || !strings.Contains(string(rawLock), `"in-toto-dsse-v1"`) {
		t.Fatalf("POST release lock (%d): %s", st, string(rawLock))
	}

	// Immutable Release & Tag cannot be patched, deleted, appended to, or tag-deleted!
	st, _, _, _ = h.do(http.MethodPatch, "/api/v1/repositories/alice/code-hub/releases/"+rel.ReleaseID, h.ownerPAT, nil, nil, map[string]any{"name": "tampered"})
	if st != http.StatusConflict {
		t.Fatalf("PATCH immutable release expected 409, got %d", st)
	}
	st, _, _, _ = h.do(http.MethodDelete, "/api/v1/repositories/alice/code-hub/releases/"+rel.ReleaseID, h.ownerPAT, nil, nil, nil)
	if st != http.StatusConflict {
		t.Fatalf("DELETE immutable release expected 409, got %d", st)
	}
	st, _, _, _ = h.do(http.MethodPost, "/api/v1/repositories/alice/code-hub/releases/"+rel.ReleaseID+"/assets", h.ownerPAT, nil, nil, map[string]any{"name": "extra.bin", "content_text": "nope"})
	if st != http.StatusConflict {
		t.Fatalf("POST asset on immutable release expected 409, got %d", st)
	}
	st, _, _, _ = h.do(http.MethodDelete, "/api/v1/repositories/alice/code-hub/tags/v1.0.0", h.ownerPAT, nil, nil, nil)
	if st != http.StatusConflict {
		t.Fatalf("DELETE immutable tag expected 409, got %d", st)
	}
}

func TestOutboundWebhooksNotificationsSSEAndAuditExport(t *testing.T) {
	// 1. Verify SSRF protection rejects localhost webhook when private targets are disallowed
	hStrict := newFullHarness(t, fullHarnessOpts{allowPrivateWebhook: false})
	hStrict.createRepo("ssrf-repo", domain.VisibilityPrivate, nil)
	st, _, _, rawSSRF := hStrict.do(http.MethodPost, "/api/v1/repositories/alice/ssrf-repo/webhooks", hStrict.ownerPAT, nil, nil, map[string]any{
		"url": "http://127.0.0.1:9999/hook", "events": []string{"*"},
	})
	if st != http.StatusBadRequest || !strings.Contains(string(rawSSRF), "SSRF_BLOCKED") {
		t.Fatalf("SSRF webhook expected 400 SSRF_BLOCKED, got %d: %s", st, string(rawSSRF))
	}

	// 2. Test full webhook delivery, redelivery, notifications, SSE, and audit CSV/global export
	var receivedCount int
	var whMu sync.Mutex
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		whMu.Lock()
		receivedCount++
		whMu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ack":true}`))
	}))
	defer receiver.Close()

	h := newFullHarness(t, fullHarnessOpts{allowPrivateWebhook: true})
	repo := h.createRepo("events-repo", domain.VisibilityPrivate, nil)

	st, _, _, rawWH := h.do(http.MethodPost, "/api/v1/repositories/alice/events-repo/webhooks", h.ownerPAT, nil, nil, map[string]any{
		"url": receiver.URL, "secret": "whsec_test", "events": []string{events.EventReleasePublished},
	})
	if st != http.StatusCreated {
		t.Fatalf("POST /webhooks (%d): %s", st, string(rawWH))
	}
	var wh domain.OutboundWebhook
	_ = json.Unmarshal(rawWH, &wh)

	// Emit an event -> triggers webhook delivery + user notification!
	if err := h.eventsSvc.Emit(context.Background(), events.Event{
		Type:   events.EventReleasePublished,
		RepoID: repo.ID,
		Payload: map[string]any{
			"tag_name": "v2.0.0",
		},
	}, []string{h.ownerUser.ID}, "Release v2.0.0", "Shipped v2.0.0", "release", "rel-1"); err != nil {
		t.Fatalf("eventsSvc.Emit: %v", err)
	}

	// List deliveries & redeliver
	st, _, _, rawDel := h.do(http.MethodGet, "/api/v1/repositories/alice/events-repo/webhooks/"+wh.WebhookID+"/deliveries", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("GET webhook deliveries (%d): %s", st, string(rawDel))
	}
	var delPage api.PageResponse[domain.WebhookDelivery]
	_ = json.Unmarshal(rawDel, &delPage)
	if len(delPage.Items) != 1 || delPage.Items[0].StatusCode != 200 {
		t.Fatalf("expected 1 successful delivery, got %+v", delPage.Items)
	}
	st, _, _, rawRedel := h.do(http.MethodPost, "/api/v1/repositories/alice/events-repo/webhooks/"+wh.WebhookID+"/deliveries/"+delPage.Items[0].DeliveryID+"/redeliver", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("POST redeliver (%d): %s", st, string(rawRedel))
	}
	whMu.Lock()
	gotCount := receivedCount
	whMu.Unlock()
	if gotCount != 2 {
		t.Fatalf("expected 2 webhook deliveries after redeliver, got %d", gotCount)
	}

	// Patch & Delete webhook
	st, _, _, _ = h.do(http.MethodPatch, "/api/v1/repositories/alice/events-repo/webhooks/"+wh.WebhookID, h.ownerPAT, nil, nil, map[string]any{"is_active": false})
	if st != http.StatusOK {
		t.Fatalf("PATCH webhook got %d", st)
	}
	st, _, _, _ = h.do(http.MethodDelete, "/api/v1/repositories/alice/events-repo/webhooks/"+wh.WebhookID, h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("DELETE webhook got %d", st)
	}

	// 3. Notifications list, mark read, mark all read
	st, _, _, rawNotifs := h.do(http.MethodGet, "/api/v1/notifications?unread_only=true&limit=50", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("GET /notifications (%d): %s", st, string(rawNotifs))
	}
	var notifResp struct {
		Items       []domain.Notification `json:"items"`
		UnreadCount int                   `json:"unread_count"`
	}
	_ = json.Unmarshal(rawNotifs, &notifResp)
	if len(notifResp.Items) != 1 || notifResp.UnreadCount != 1 {
		t.Fatalf("expected 1 unread notification, got %+v", notifResp)
	}
	st, _, _, _ = h.do(http.MethodPost, "/api/v1/notifications/"+notifResp.Items[0].NotificationID+"/read", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("POST notification read got %d", st)
	}
	st, _, _, _ = h.do(http.MethodPost, "/api/v1/notifications/read-all", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("POST notifications read-all got %d", st)
	}

	// 4. SSE Stream: unauthorized user denied on private repo_id; owner receives live event + heartbeat
	st, _, _, _ = h.do(http.MethodGet, "/api/v1/events/stream?repo_id="+repo.ID, h.memberPAT, nil, nil, nil)
	if st != http.StatusForbidden {
		t.Fatalf("unrelated user SSE private repo expected 403, got %d", st)
	}

	sseCtx, cancelSSE := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelSSE()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, h.server.URL+"/api/v1/events/stream?repo_id="+repo.ID, nil)
	sseReq.Header.Set("Authorization", "Bearer "+h.ownerPAT)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("GET /events/stream: %v", err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK || !strings.Contains(sseResp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("unexpected SSE status/content-type: %d %q", sseResp.StatusCode, sseResp.Header.Get("Content-Type"))
	}

	reader := bufio.NewReader(sseResp.Body)
	firstLine, err := reader.ReadString('\n')
	if err != nil || !strings.HasPrefix(firstLine, ": connected") {
		t.Fatalf("expected initial SSE connected comment, got %q err=%v", firstLine, err)
	}

	// Publish a live event and verify SSE delivers both the event and a heartbeat
	h.eventsSvc.Broker().Publish(events.Event{
		Type:    events.EventStackClosed,
		RepoID:  repo.ID,
		Payload: map[string]any{"stack_id": "stk-live-1"},
	})

	var sawEvent, sawHeartbeat bool
	for !(sawEvent && sawHeartbeat) {
		line, rErr := reader.ReadString('\n')
		if rErr != nil {
			t.Fatalf("SSE stream ended before receiving event+heartbeat (event=%v, hb=%v): %v", sawEvent, sawHeartbeat, rErr)
		}
		if strings.Contains(line, "stk-live-1") {
			sawEvent = true
		}
		if strings.HasPrefix(line, ": heartbeat") {
			sawHeartbeat = true
		}
	}
	cancelSSE()

	// 5. Audit Export (Repo CSV + Global Admin JSON/CSV + Non-Admin Denied)
	since := domain.FormatUTC(time.Now().UTC().Add(-1 * time.Hour))
	until := domain.FormatUTC(time.Now().UTC().Add(1 * time.Hour))
	st, hdrCSV, _, rawCSV := h.do(http.MethodGet, "/api/v1/repositories/alice/events-repo/audit-events?since="+since+"&until="+until+"&format=csv", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK || !strings.Contains(hdrCSV.Get("Content-Type"), "text/csv") {
		t.Fatalf("repo audit CSV failed (%d, %q): %s", st, hdrCSV.Get("Content-Type"), string(rawCSV))
	}
	rows, csvErr := csv.NewReader(bytes.NewReader(rawCSV)).ReadAll()
	if csvErr != nil || len(rows) < 2 || rows[0][0] != "id" {
		t.Fatalf("invalid repo audit CSV: err=%v rows=%d", csvErr, len(rows))
	}

	st, _, _, _ = h.do(http.MethodGet, "/api/v1/audit-events", h.ownerPAT, nil, nil, nil)
	if st != http.StatusForbidden {
		t.Fatalf("non-admin global audit-events expected 403, got %d", st)
	}
	st, _, _, rawGlobal := h.do(http.MethodGet, "/api/v1/audit-events?since="+since+"&until="+until+"&format=json", h.adminPAT, nil, nil, nil)
	if st != http.StatusOK || !strings.Contains(string(rawGlobal), `"items"`) {
		t.Fatalf("admin global audit-events JSON (%d): %s", st, string(rawGlobal))
	}
	st, hdrGCSV, _, rawGCSV := h.do(http.MethodGet, "/api/v1/audit-events?format=csv", h.adminPAT, nil, nil, nil)
	if st != http.StatusOK || !strings.Contains(hdrGCSV.Get("Content-Type"), "text/csv") || !strings.Contains(string(rawGCSV), "repo.created") {
		t.Fatalf("admin global audit-events CSV failed (%d, %q)", st, hdrGCSV.Get("Content-Type"))
	}
}

func TestP1SecurityAuditRegressions(t *testing.T) {
	h := newFullHarness(t, fullHarnessOpts{})
	repoA := h.createRepo("sec-repo-a", domain.VisibilityPrivate, map[string]any{
		"read_deny_path_globs": []string{"secrets/**", ".env"},
	})
	repoB := h.createRepo("sec-repo-b", domain.VisibilityPrivate, nil)

	// Seed repoA with two commits on separate branches so /compare includes BOTH an allowed
	// file and a read_deny_path_globs file.
	root := t.TempDir()
	bareDir := filepath.Join(root, "upstream.git")
	workDir := filepath.Join(root, "work")
	runGitCmd(t, "", "init", "--bare", "--initial-branch=main", bareDir)
	runGitCmd(t, "", "clone", bareDir, workDir)
	runGitCmd(t, workDir, "config", "user.name", "Alice")
	runGitCmd(t, workDir, "config", "user.email", "alice@verset.dev")
	_ = os.MkdirAll(filepath.Join(workDir, "src"), 0o755)
	_ = os.MkdirAll(filepath.Join(workDir, "secrets"), 0o755)
	_ = os.WriteFile(filepath.Join(workDir, "src/app.go"), []byte("package src\nfunc V() int { return 1 }\n"), 0o644)
	_ = os.WriteFile(filepath.Join(workDir, "secrets/prod.env"), []byte("DB_PASS=initial-secret\n"), 0o644)
	runGitCmd(t, workDir, "add", ".")
	runGitCmd(t, workDir, "commit", "-m", "base commit")
	runGitCmd(t, workDir, "push", "origin", "main")
	runGitCmd(t, workDir, "checkout", "-b", "feature/change")
	_ = os.WriteFile(filepath.Join(workDir, "src/app.go"), []byte("package src\nfunc V() int { return 2 }\n"), 0o644)
	_ = os.WriteFile(filepath.Join(workDir, "secrets/prod.env"), []byte("DB_PASS=SUPER_TOP_SECRET_LEAK\n"), 0o644)
	runGitCmd(t, workDir, "add", ".")
	runGitCmd(t, workDir, "commit", "-m", "modify allowed and denied files")
	runGitCmd(t, workDir, "push", "origin", "feature/change")

	repoA.MirrorEnabled = true
	repoA.MirrorUpstreamURL = &bareDir
	repoA.MirrorAuthKind = domain.MirrorAuthNone
	repoA.UpdatedAt = domain.NowUTC()
	if err := h.store.UpdateRepository(context.Background(), repoA); err != nil {
		t.Fatalf("UpdateRepository: %v", err)
	}
	if _, err := h.mirrorSyncer.SyncRepo(context.Background(), repoA.ID); err != nil {
		t.Fatalf("SyncRepo: %v", err)
	}
	// Ensure feature/change branch is mirrored into bare git repo for /compare testing
	repoAGitDir := filepath.Join(h.cfg.DataDir, "repos", repoA.ID, "repo.git")
	runGitCmd(t, "", "--git-dir", repoAGitDir, "fetch", bareDir, "refs/heads/feature/change:refs/heads/feature/change")

	// Mint agent tokens for repoA:
	// 1) write:telemetry + read:repo
	mintTelem, err := h.tokens.MintCapabilityToken(context.Background(), auth.MintTokenRequest{
		TokenKind: domain.TokenKindAgentCapability, OperatorID: h.ownerUser.ID,
		AgentIdentityID: &h.agent.ID, RepoID: &repoA.ID,
		Scopes: []domain.Scope{domain.ScopeReadRepo, domain.ScopeWriteTelemetry}, TTL: time.Hour,
	})
	if err != nil {
		t.Fatalf("mintTelem: %v", err)
	}
	// 2) write:review_feedback + read:repo (NO write:changes or write:telemetry)
	mintReviewOnly, err := h.tokens.MintCapabilityToken(context.Background(), auth.MintTokenRequest{
		TokenKind: domain.TokenKindAgentCapability, OperatorID: h.ownerUser.ID,
		AgentIdentityID: &h.agent.ID, RepoID: &repoA.ID,
		Scopes: []domain.Scope{domain.ScopeReadRepo, domain.ScopeWriteReviewFeedback}, TTL: time.Hour,
	})
	if err != nil {
		t.Fatalf("mintReviewOnly: %v", err)
	}
	// 3) write:changes + read:repo (clean, then quarantined)
	mintChanges, err := h.tokens.MintCapabilityToken(context.Background(), auth.MintTokenRequest{
		TokenKind: domain.TokenKindAgentCapability, OperatorID: h.ownerUser.ID,
		AgentIdentityID: &h.agent.ID, RepoID: &repoA.ID,
		Scopes: []domain.Scope{domain.ScopeReadRepo, domain.ScopeWriteChanges}, TTL: time.Hour,
	})
	if err != nil {
		t.Fatalf("mintChanges: %v", err)
	}

	makeOTLPBody := func(attrKey, attrVal string) map[string]any {
		return map[string]any{
			"resourceSpans": []map[string]any{{
				"resource": map[string]any{"attributes": []map[string]any{
					{"key": attrKey, "value": map[string]any{"stringValue": attrVal}},
					{"key": "verset.agent_identity_id", "value": map[string]any{"stringValue": h.agent.ID}},
				}},
				"scopeSpans": []map[string]any{{"spans": []map[string]any{{
					"traceId": "11111111111111111111111111111111", "spanId": "2222222222222222", "name": "llm.call",
					"attributes": []map[string]any{{"key": "gen_ai.provider.name", "value": map[string]any{"stringValue": "openai"}}},
				}}}},
			}},
		}
	}

	// --- Finding 1: OTLP private repo RBAC & zero slug-existence probing ---
	// Unrelated human member gets uniform 403 for existing private repo ID, existing private slug, AND nonexistent slug.
	for _, tc := range []struct{ key, val string }{
		{"verset.repo_id", repoA.ID},
		{"verset.repo_slug", "alice/sec-repo-a"},
		{"verset.repo_slug", "alice/does-not-exist-private"},
	} {
		st, _, _, raw := h.do(http.MethodPost, "/api/v1/otel/v1/traces", h.memberPAT, nil, nil, makeOTLPBody(tc.key, tc.val))
		if st != http.StatusForbidden {
			t.Fatalf("unrelated member OTLP (%s=%s) got %d, want 403: %s", tc.key, tc.val, st, string(raw))
		}
	}
	// Owner with write permission succeeds on own private repo.
	st, _, _, rawOwn := h.do(http.MethodPost, "/api/v1/otel/v1/traces", h.ownerPAT, nil, nil, makeOTLPBody("verset.repo_slug", "alice/sec-repo-a"))
	if st != http.StatusOK {
		t.Fatalf("owner OTLP on own repo got %d: %s", st, string(rawOwn))
	}
	// Agent vsc_ gets uniform 403 FORBIDDEN_CROSS_REPO for BOTH existing foreign private repo slug AND nonexistent slug!
	_ = repoB
	for _, slug := range []string{"alice/sec-repo-b", "alice/totally-nonexistent-slug"} {
		st, _, _, raw := h.do(http.MethodPost, "/api/v1/otel/v1/traces", mintTelem.PlaintextToken, nil, nil, makeOTLPBody("verset.repo_slug", slug))
		if st != http.StatusForbidden || !strings.Contains(string(raw), "FORBIDDEN_CROSS_REPO") {
			t.Fatalf("agent OTLP foreign/unknown slug %q expected 403 FORBIDDEN_CROSS_REPO, got %d: %s", slug, st, string(raw))
		}
	}

	// --- Finding 2a: Branch/Tag mutations & Archive are strictly Human-Only ---
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/api/v1/repositories/alice/sec-repo-a/branches", map[string]any{"name": "agent-branch", "target_ref": "main"}},
		{http.MethodDelete, "/api/v1/repositories/alice/sec-repo-a/branches/feature/change", nil},
		{http.MethodPost, "/api/v1/repositories/alice/sec-repo-a/tags", map[string]any{"name": "v-agent", "target_ref": "main"}},
		{http.MethodDelete, "/api/v1/repositories/alice/sec-repo-a/tags/v-agent", nil},
		{http.MethodGet, "/api/v1/repositories/alice/sec-repo-a/archive/main?format=tar.gz", nil},
	} {
		st, _, _, raw := h.do(tc.method, tc.path, mintTelem.PlaintextToken, nil, nil, tc.body)
		if st != http.StatusForbidden || !strings.Contains(string(raw), "FORBIDDEN_HUMAN_ONLY") {
			t.Fatalf("agent %s %s expected 403 FORBIDDEN_HUMAN_ONLY, got %d: %s", tc.method, tc.path, st, string(raw))
		}
	}

	// --- Finding 2b: GET /compare filters read_deny_path_globs for agents (files AND unified_diff) ---
	st, _, _, rawCompAgent := h.do(http.MethodGet, "/api/v1/repositories/alice/sec-repo-a/compare?base=main&head=feature/change", mintTelem.PlaintextToken, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("agent GET /compare got %d: %s", st, string(rawCompAgent))
	}
	if strings.Contains(string(rawCompAgent), "SUPER_TOP_SECRET_LEAK") || strings.Contains(string(rawCompAgent), "secrets/prod.env") {
		t.Fatalf("agent GET /compare leaked read-denied path or content: %s", string(rawCompAgent))
	}
	if !strings.Contains(string(rawCompAgent), "src/app.go") {
		t.Fatalf("agent GET /compare should still contain allowed file src/app.go: %s", string(rawCompAgent))
	}
	// Human owner still sees full compare diff
	st, _, _, rawCompHuman := h.do(http.MethodGet, "/api/v1/repositories/alice/sec-repo-a/compare?base=main&head=feature/change", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK || !strings.Contains(string(rawCompHuman), "secrets/prod.env") {
		t.Fatalf("human GET /compare should include all files (%d): %s", st, string(rawCompHuman))
	}

	// --- Finding 2c: PUT/DELETE /memory enforces AuthorizeToolOrAction (scope + quarantine) for agents ---
	// 1. Agent with only write:review_feedback is DENIED 403 on PUT/DELETE memory
	st, _, _, rawMemNoScope := h.do(http.MethodPut, "/api/v1/repositories/alice/sec-repo-a/memory/arch", mintReviewOnly.PlaintextToken, nil, nil, map[string]any{
		"category": "architecture", "content": "unauthorized memory write",
	})
	if st != http.StatusForbidden {
		t.Fatalf("agent without write:changes/write:telemetry PUT /memory expected 403, got %d: %s", st, string(rawMemNoScope))
	}
	// 2. Clean agent with write:changes SUCCEEDS
	st, _, _, rawMemOK := h.do(http.MethodPut, "/api/v1/repositories/alice/sec-repo-a/memory/arch", mintChanges.PlaintextToken, nil, nil, map[string]any{
		"category": "architecture", "content": "clean agent memory",
	})
	if st != http.StatusOK {
		t.Fatalf("clean agent with write:changes PUT /memory expected 200, got %d: %s", st, string(rawMemOK))
	}
	// 3. Quarantined agent is BLOCKED 403 POLICY_TAINT_BLOCKED on BOTH PUT and DELETE memory!
	if err := h.tokens.MarkTainted(context.Background(), mintChanges.Token.ID, domain.TaintQuarantined, "prompt injection detected", auth.AuditMeta{}); err != nil {
		t.Fatalf("MarkTainted quarantine: %v", err)
	}
	st, _, _, rawMemQuarPut := h.do(http.MethodPut, "/api/v1/repositories/alice/sec-repo-a/memory/arch", mintChanges.PlaintextToken, nil, nil, map[string]any{
		"category": "architecture", "content": "poisoned memory",
	})
	if st != http.StatusForbidden || !strings.Contains(string(rawMemQuarPut), "POLICY_TAINT_BLOCKED") {
		t.Fatalf("quarantined agent PUT /memory expected 403 POLICY_TAINT_BLOCKED, got %d: %s", st, string(rawMemQuarPut))
	}
	st, _, _, rawMemQuarDel := h.do(http.MethodDelete, "/api/v1/repositories/alice/sec-repo-a/memory/arch", mintChanges.PlaintextToken, nil, nil, nil)
	if st != http.StatusForbidden || !strings.Contains(string(rawMemQuarDel), "POLICY_TAINT_BLOCKED") {
		t.Fatalf("quarantined agent DELETE /memory expected 403 POLICY_TAINT_BLOCKED, got %d: %s", st, string(rawMemQuarDel))
	}
}
