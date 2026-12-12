package auth_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/verset-dev/verset/internal/auth"
	"github.com/verset-dev/verset/internal/domain"
)

// --- Thread-safe in-memory domain.Store fake for unit & concurrency testing ---

type memStore struct {
	mu            sync.RWMutex
	users         map[string]domain.User
	agents        map[string]domain.AgentIdentity
	tokens        map[string]domain.CapabilityToken
	tokensByHash  map[string]string
	repos         map[string]domain.Repository
	intents       map[string]domain.Intent
	changes       map[string]domain.Change
	revisions     map[string]domain.ChangeRevision
	audits        []domain.AuditEvent
	tokenInUsage  map[string]int64
	tokenOutUsage map[string]int64
	verifyRuns    map[string]int
}

func newMemStore() *memStore {
	return &memStore{
		users:         make(map[string]domain.User),
		agents:        make(map[string]domain.AgentIdentity),
		tokens:        make(map[string]domain.CapabilityToken),
		tokensByHash:  make(map[string]string),
		repos:         make(map[string]domain.Repository),
		intents:       make(map[string]domain.Intent),
		changes:       make(map[string]domain.Change),
		revisions:     make(map[string]domain.ChangeRevision),
		tokenInUsage:  make(map[string]int64),
		tokenOutUsage: make(map[string]int64),
		verifyRuns:    make(map[string]int),
	}
}

func (m *memStore) WithTx(ctx context.Context, fn func(tx domain.Store) error) error {
	return fn(m)
}
func (m *memStore) Ping(context.Context) error { return nil }
func (m *memStore) Close() error               { return nil }

func (m *memStore) CreateUser(_ context.Context, u *domain.User) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.users[u.ID] = *u
	return nil
}
func (m *memStore) GetUserByID(_ context.Context, id string) (*domain.User, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	u, ok := m.users[id]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return &u, nil
}
func (m *memStore) GetUserByUsername(context.Context, string) (*domain.User, error) {
	return nil, domain.ErrNotFound
}
func (m *memStore) GetUserByEmail(context.Context, string) (*domain.User, error) {
	return nil, domain.ErrNotFound
}
func (m *memStore) GetUserBySSHKeyFingerprint(context.Context, string) (*domain.User, error) {
	return nil, domain.ErrNotFound
}
func (m *memStore) UpdateUser(_ context.Context, u *domain.User) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.users[u.ID] = *u
	return nil
}

func (m *memStore) CreateAgentIdentity(_ context.Context, a *domain.AgentIdentity) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.agents[a.ID] = *a
	return nil
}
func (m *memStore) GetAgentIdentityByID(_ context.Context, id string) (*domain.AgentIdentity, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	a, ok := m.agents[id]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return &a, nil
}
func (m *memStore) GetAgentIdentityBySlug(context.Context, string) (*domain.AgentIdentity, error) {
	return nil, domain.ErrNotFound
}
func (m *memStore) ListAgentIdentities(context.Context, *string, bool) ([]domain.AgentIdentity, error) {
	return nil, nil
}

func (m *memStore) CreateToken(_ context.Context, t *domain.CapabilityToken) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *t
	cp.Scopes = slices.Clone(t.Scopes)
	cp.WritePathGlobs = slices.Clone(t.WritePathGlobs)
	cp.DenyPathGlobs = slices.Clone(t.DenyPathGlobs)
	m.tokens[t.ID] = cp
	m.tokensByHash[t.TokenHash] = t.ID
	return nil
}
func (m *memStore) GetTokenByID(_ context.Context, id string) (*domain.CapabilityToken, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.tokens[id]
	if !ok {
		return nil, domain.ErrNotFound
	}
	cp := t
	return &cp, nil
}
func (m *memStore) GetTokenByHash(_ context.Context, hash string) (*domain.CapabilityToken, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	id, ok := m.tokensByHash[hash]
	if !ok {
		return nil, domain.ErrNotFound
	}
	t := m.tokens[id]
	cp := t
	return &cp, nil
}
func (m *memStore) ListTokensByRepo(context.Context, string) ([]domain.CapabilityToken, error) {
	return nil, nil
}
func (m *memStore) MarkTokenUsed(_ context.Context, id string, usedAt string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tokens[id]
	if !ok {
		return domain.ErrNotFound
	}
	t.LastUsedAt = &usedAt
	m.tokens[id] = t
	return nil
}
func (m *memStore) MarkTokenTainted(_ context.Context, id string, state domain.TaintState, reason string, taintedAt string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tokens[id]
	if !ok {
		return domain.ErrNotFound
	}
	t.TaintState = state
	t.TaintReason = &reason
	t.TaintedAt = &taintedAt
	m.tokens[id] = t
	return nil
}
func (m *memStore) UntaintToken(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tokens[id]
	if !ok {
		return domain.ErrNotFound
	}
	t.TaintState = domain.TaintClean
	t.TaintReason = nil
	t.TaintedAt = nil
	m.tokens[id] = t
	return nil
}
func (m *memStore) RevokeToken(_ context.Context, id string, revokedAt string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tokens[id]
	if !ok {
		return domain.ErrNotFound
	}
	t.RevokedAt = &revokedAt
	m.tokens[id] = t
	return nil
}
func (m *memStore) RevokeTokensByIntent(context.Context, string, string) error { return nil }
func (m *memStore) UpdateTokenPlanUnlock(context.Context, string, []domain.Scope, []string) error {
	return nil
}

func (m *memStore) CreateRepository(_ context.Context, r *domain.Repository) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.repos[r.ID] = *r
	return nil
}
func (m *memStore) GetRepositoryByID(_ context.Context, id string) (*domain.Repository, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	r, ok := m.repos[id]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return &r, nil
}
func (m *memStore) GetRepositoryBySlug(context.Context, string, string) (*domain.Repository, error) {
	return nil, domain.ErrNotFound
}
func (m *memStore) ListRepositories(context.Context, string, int) ([]domain.Repository, string, error) {
	return nil, "", nil
}
func (m *memStore) UpdateRepository(_ context.Context, r *domain.Repository) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.repos[r.ID] = *r
	return nil
}

func (m *memStore) CreateIntent(_ context.Context, i *domain.Intent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.intents[i.ID] = *i
	return nil
}
func (m *memStore) GetIntentByID(_ context.Context, id string) (*domain.Intent, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	i, ok := m.intents[id]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return &i, nil
}
func (m *memStore) ListIntentsByRepo(context.Context, string, *domain.IntentStatus, string, int) ([]domain.Intent, string, error) {
	return nil, "", nil
}
func (m *memStore) UpdateIntent(_ context.Context, i *domain.Intent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.intents[i.ID] = *i
	return nil
}

func (m *memStore) CreateStack(context.Context, *domain.ChangeStack) error { return nil }
func (m *memStore) GetStackByID(context.Context, string) (*domain.ChangeStack, error) {
	return nil, domain.ErrNotFound
}
func (m *memStore) GetOpenStackBySourceRef(context.Context, string, string) (*domain.ChangeStack, error) {
	return nil, domain.ErrNotFound
}
func (m *memStore) ListStacksByRepo(context.Context, string, *domain.StackStatus, string, int) ([]domain.ChangeStack, string, error) {
	return nil, "", nil
}
func (m *memStore) ListStacksByIntent(context.Context, string) ([]domain.ChangeStack, error) {
	return nil, nil
}
func (m *memStore) UpdateStack(context.Context, *domain.ChangeStack) error { return nil }

func (m *memStore) CreateChange(_ context.Context, c *domain.Change) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.changes[c.ID] = *c
	return nil
}
func (m *memStore) GetChangeByID(_ context.Context, id string) (*domain.Change, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.changes[id]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return &c, nil
}
func (m *memStore) GetChangeByJJID(context.Context, string, string) (*domain.Change, error) {
	return nil, domain.ErrNotFound
}
func (m *memStore) ListChangesByStack(context.Context, string) ([]domain.Change, error) {
	return nil, nil
}
func (m *memStore) UpdateChange(_ context.Context, c *domain.Change) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.changes[c.ID] = *c
	return nil
}
func (m *memStore) CreateChangeRevision(_ context.Context, rev *domain.ChangeRevision) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.revisions[rev.ID] = *rev
	return nil
}
func (m *memStore) GetChangeRevisionByID(_ context.Context, id string) (*domain.ChangeRevision, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rev, ok := m.revisions[id]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return &rev, nil
}
func (m *memStore) ListChangeRevisions(context.Context, string) ([]domain.ChangeRevision, error) {
	return nil, nil
}

func (m *memStore) CheckReviewEligibility(_ context.Context, p domain.ReviewEligibilityParams) (*domain.ReviewEligibilityResult, error) {
	return &domain.ReviewEligibilityResult{
		ChangeID: p.ChangeID,
		Verdict:  domain.ReviewEligibilityAllow,
	}, nil
}
func (m *memStore) SubmitReviewDecision(context.Context, *domain.ReviewDecision, domain.ReviewState) error {
	return nil
}
func (m *memStore) ListReviewDecisionsByChange(context.Context, string) ([]domain.ReviewDecision, error) {
	return nil, nil
}
func (m *memStore) CreateReviewComment(context.Context, *domain.ReviewComment) error { return nil }
func (m *memStore) ListReviewCommentsByChange(context.Context, string) ([]domain.ReviewComment, error) {
	return nil, nil
}
func (m *memStore) ResolveReviewComment(context.Context, string, string, string) error { return nil }
func (m *memStore) EvaluateMergeGate(context.Context, domain.MergeGateParams) (*domain.MergeGateResult, error) {
	return nil, nil
}

func (m *memStore) CreateAgentRun(context.Context, *domain.AgentRun) error { return nil }
func (m *memStore) GetAgentRunByID(context.Context, string) (*domain.AgentRun, error) {
	return nil, domain.ErrNotFound
}
func (m *memStore) ListAgentRunsByChange(context.Context, string) ([]domain.AgentRun, error) {
	return nil, nil
}
func (m *memStore) SumTokenUsageByCapabilityToken(_ context.Context, tokenID string) (int64, int64, float64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.tokenInUsage[tokenID], m.tokenOutUsage[tokenID], 0, nil
}

func (m *memStore) CreateVerificationBundle(context.Context, *domain.VerificationBundle) error {
	return nil
}
func (m *memStore) GetVerificationBundleByID(context.Context, string) (*domain.VerificationBundle, error) {
	return nil, domain.ErrNotFound
}
func (m *memStore) GetLatestVerificationBundle(context.Context, string, string) (*domain.VerificationBundle, error) {
	return nil, domain.ErrNotFound
}
func (m *memStore) ListVerificationBundlesByChange(context.Context, string) ([]domain.VerificationBundle, error) {
	return nil, nil
}
func (m *memStore) UpdateVerificationBundleStatus(context.Context, *domain.VerificationBundle) error {
	return nil
}
func (m *memStore) CountVerificationRunsByToken(_ context.Context, tokenID string) (int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.verifyRuns[tokenID], nil
}

func (m *memStore) UpsertContextSnapshot(context.Context, *domain.ContextSnapshot) error { return nil }
func (m *memStore) GetContextSnapshot(context.Context, string, string, domain.ContextIndexKind) (*domain.ContextSnapshot, error) {
	return nil, domain.ErrNotFound
}
func (m *memStore) GetLatestContextSnapshot(context.Context, string, string, domain.ContextIndexKind) (*domain.ContextSnapshot, error) {
	return nil, domain.ErrNotFound
}

func (m *memStore) AppendAuditEvent(_ context.Context, event *domain.AuditEvent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.audits = append(m.audits, *event)
	return nil
}
func (m *memStore) ListAuditEventsByRepo(context.Context, string, string, int) ([]domain.AuditEvent, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return slices.Clone(m.audits), "", nil
}

func (m *memStore) lastAuditEvent() (domain.AuditEvent, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(m.audits) == 0 {
		return domain.AuditEvent{}, false
	}
	return m.audits[len(m.audits)-1], true
}

func (m *memStore) hasAuditType(eventType string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ev := range m.audits {
		if ev.EventType == eventType {
			return true
		}
	}
	return false
}

// --- Test Fixtures ---

type testFixture struct {
	store      *memStore
	svc        *auth.TokenService
	now        time.Time
	alice      domain.User
	bob        domain.User
	admin      domain.User
	claude     domain.AgentIdentity
	reviewer   domain.AgentIdentity
	repo1      domain.Repository
	repo2      domain.Repository
	intent1    domain.Intent
	intentRaw  domain.Intent
	intentEvil domain.Intent
}

func newTestFixture(t *testing.T) *testFixture {
	t.Helper()
	store := newMemStore()
	now := time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC)

	f := &testFixture{
		store: store,
		now:   now,
		alice: domain.User{
			ID:          domain.MustNewID(),
			Username:    "alice",
			Email:       "alice@verset.dev",
			DisplayName: "Alice",
			Role:        domain.UserRoleMember,
			IsActive:    true,
			CreatedAt:   domain.FormatUTC(now),
			UpdatedAt:   domain.FormatUTC(now),
		},
		bob: domain.User{
			ID:          domain.MustNewID(),
			Username:    "bob",
			Email:       "bob@verset.dev",
			DisplayName: "Bob",
			Role:        domain.UserRoleMember,
			IsActive:    true,
			CreatedAt:   domain.FormatUTC(now),
			UpdatedAt:   domain.FormatUTC(now),
		},
		admin: domain.User{
			ID:          domain.MustNewID(),
			Username:    "root",
			Email:       "root@verset.dev",
			DisplayName: "Admin",
			Role:        domain.UserRoleAdmin,
			IsActive:    true,
			CreatedAt:   domain.FormatUTC(now),
			UpdatedAt:   domain.FormatUTC(now),
		},
		claude: domain.AgentIdentity{
			ID:            domain.MustNewID(),
			Slug:          "claude-code-local",
			DisplayName:   "Claude Code",
			AgentKind:     domain.AgentKindLocalCLI,
			RuntimeFamily: "anthropic",
			IsActive:      true,
			CreatedAt:     domain.FormatUTC(now),
			UpdatedAt:     domain.FormatUTC(now),
		},
		reviewer: domain.AgentIdentity{
			ID:            domain.MustNewID(),
			Slug:          "security-reviewer",
			DisplayName:   "Security Reviewer",
			AgentKind:     domain.AgentKindReviewBot,
			RuntimeFamily: "verset-reviewer",
			IsActive:      true,
			CreatedAt:     domain.FormatUTC(now),
			UpdatedAt:     domain.FormatUTC(now),
		},
	}

	f.repo1 = domain.Repository{
		ID:            domain.MustNewID(),
		OwnerID:       f.alice.ID,
		OwnerSlug:     f.alice.Username,
		Name:          "core",
		Visibility:    domain.VisibilityPrivate,
		DefaultBranch: "main",
		PolicyJSON:    `{"allow_operator_approve_agent":true,"allow_human_self_approve":false,"require_plan_gate":true,"require_verification":true,"sensitive_path_globs":["internal/auth/secrets/**"]}`,
		CreatedAt:     domain.FormatUTC(now),
		UpdatedAt:     domain.FormatUTC(now),
	}
	f.repo2 = domain.Repository{
		ID:            domain.MustNewID(),
		OwnerID:       f.bob.ID,
		OwnerSlug:     f.bob.Username,
		Name:          "billing-private",
		Visibility:    domain.VisibilityPrivate,
		DefaultBranch: "main",
		PolicyJSON:    `{}`,
		CreatedAt:     domain.FormatUTC(now),
		UpdatedAt:     domain.FormatUTC(now),
	}
	f.intent1 = domain.Intent{
		ID:              domain.MustNewID(),
		RepoID:          f.repo1.ID,
		SequenceNo:      1,
		Title:           "Implement PathGuard",
		Status:          domain.IntentPlanApproved,
		CreatedByUserID: f.alice.ID,
		CreatedAt:       domain.FormatUTC(now),
		UpdatedAt:       domain.FormatUTC(now),
	}
	f.intentRaw = domain.Intent{
		ID:              domain.MustNewID(),
		RepoID:          f.repo1.ID,
		SequenceNo:      2,
		Title:           "Draft Unapproved Plan",
		Status:          domain.IntentPlanPending,
		CreatedByUserID: f.alice.ID,
		CreatedAt:       domain.FormatUTC(now),
		UpdatedAt:       domain.FormatUTC(now),
	}
	f.intentEvil = domain.Intent{
		ID:              domain.MustNewID(),
		RepoID:          f.repo1.ID,
		SequenceNo:      3,
		Title:           "External PR Mirror Issue",
		OriginKind:      domain.IntentOriginExternalIssue,
		Status:          domain.IntentPlanApproved,
		IsTainted:       true,
		CreatedByUserID: f.alice.ID,
		CreatedAt:       domain.FormatUTC(now),
		UpdatedAt:       domain.FormatUTC(now),
	}

	ctx := context.Background()
	_ = store.CreateUser(ctx, &f.alice)
	_ = store.CreateUser(ctx, &f.bob)
	_ = store.CreateUser(ctx, &f.admin)
	_ = store.CreateAgentIdentity(ctx, &f.claude)
	_ = store.CreateAgentIdentity(ctx, &f.reviewer)
	_ = store.CreateRepository(ctx, &f.repo1)
	_ = store.CreateRepository(ctx, &f.repo2)
	_ = store.CreateIntent(ctx, &f.intent1)
	_ = store.CreateIntent(ctx, &f.intentRaw)
	_ = store.CreateIntent(ctx, &f.intentEvil)

	f.svc = auth.NewTokenService(auth.Dependencies{
		Tokens:        store,
		Audits:        store,
		Users:         store,
		Agents:        store,
		Repos:         store,
		Intents:       store,
		Changes:       store,
		Reviews:       store,
		Runs:          store,
		Verifications: store,
		Clock:         func() time.Time { return f.now },
	})
	return f
}

// --- 1. Token Generation, Constant-Time Hash & Prefix Parsing Tests ---

func TestTokenGenerationAndConstantTimeVerify(t *testing.T) {
	vsc, hint, hashHex, err := auth.GenerateToken(domain.TokenPrefixAgentCapability)
	if err != nil {
		t.Fatalf("GenerateToken(vsc_) failed: %v", err)
	}
	if !strings.HasPrefix(vsc, "vsc_") || len(vsc) != 47 {
		t.Fatalf("unexpected vsc token format: %q (len=%d)", vsc, len(vsc))
	}
	if !strings.HasPrefix(hint, "vsc_") || !strings.Contains(hint, "...") || len(hint) != 15 {
		t.Fatalf("unexpected token hint: %q", hint)
	}
	if len(hashHex) != 64 {
		t.Fatalf("expected 64-char sha256 hex, got %d", len(hashHex))
	}
	if !auth.VerifyTokenHash(vsc, hashHex) {
		t.Fatal("VerifyTokenHash should succeed for matching plaintext and digest")
	}
	if auth.VerifyTokenHash(vsc+"x", hashHex) {
		t.Fatal("VerifyTokenHash must reject mutated token")
	}
	if auth.VerifyTokenHash(vsc, strings.ToUpper(hashHex)) == false {
		t.Fatal("VerifyTokenHash should accept valid hex regardless of case")
	}
	if auth.VerifyTokenHash("", hashHex) || auth.VerifyTokenHash(vsc, "not-hex") || auth.VerifyTokenHash(vsc, hashHex[:10]) {
		t.Fatal("VerifyTokenHash must reject empty or malformed inputs")
	}

	prefix, kind, err := auth.ClassifyTokenPrefix(vsc)
	if err != nil || prefix != domain.TokenPrefixAgentCapability || kind != domain.TokenKindAgentCapability {
		t.Fatalf("ClassifyTokenPrefix(vsc) = (%q, %q, %v)", prefix, kind, err)
	}

	vsp, _, vspHash, err := auth.GenerateToken(domain.TokenPrefixHumanCLIPAT)
	if err != nil {
		t.Fatalf("GenerateToken(vsp_) failed: %v", err)
	}
	prefix, kind, err = auth.ClassifyTokenPrefix(vsp)
	if err != nil || prefix != domain.TokenPrefixHumanCLIPAT || kind != domain.TokenKindHumanCLIPAT {
		t.Fatalf("ClassifyTokenPrefix(vsp) = (%q, %q, %v)", prefix, kind, err)
	}
	if !auth.VerifyTokenHash(vsp, vspHash) {
		t.Fatal("VerifyTokenHash failed for vsp_")
	}

	for _, bad := range []string{"", "afc_short", "vsc_short", "vsc_" + strings.Repeat("!", 43), "raw_abc"} {
		if _, _, err := auth.ClassifyTokenPrefix(bad); !errors.Is(err, domain.ErrTokenInvalid) {
			t.Fatalf("expected ErrTokenInvalid for %q, got %v", bad, err)
		}
	}

	if got, err := auth.ExtractBearerToken("bearer " + vsc); err != nil || got != vsc {
		t.Fatalf("ExtractBearerToken case-insensitive failed: got=%q err=%v", got, err)
	}
	for _, badHdr := range []string{"", "Basic abc", "Bearer", "Bearer a b"} {
		if _, err := auth.ExtractBearerToken(badHdr); !errors.Is(err, domain.ErrTokenInvalid) {
			t.Fatalf("expected ErrTokenInvalid for header %q, got %v", badHdr, err)
		}
	}
}

// --- 2. PathGuard Adversarial Tests ---

func TestPathGuardNormalizationAndBlacklists(t *testing.T) {
	invalidPaths := []string{
		"",
		".",
		"..",
		"../etc/passwd",
		"internal/../../secret.go",
		"/etc/passwd",
		"internal/auth/",
		"internal//auth/token.go",
		"./internal/auth/token.go",
		"internal/./auth/token.go",
		`internal\auth\token.go`,
		"internal/auth\x00token.go",
	}
	for _, p := range invalidPaths {
		if _, err := auth.NormalizeRepoPath(p); !errors.Is(err, domain.ErrPathDenied) {
			t.Fatalf("NormalizeRepoPath(%q) should fail with ErrPathDenied, got %v", p, err)
		}
	}

	cleanOpts := auth.PathCheckOptions{
		WritePathGlobs: []string{"internal/auth/**", "AGENTS.md", "scripts/**", "Makefile", "Dockerfile"},
		DenyPathGlobs:  domain.CloneDefaultDenyPathGlobs(),
		TaintState:     domain.TaintClean,
	}

	if got, err := auth.ValidateWritePath("internal/auth/token.go", cleanOpts); err != nil || got != "internal/auth/token.go" {
		t.Fatalf("expected clean path allowed, got (%q, %v)", got, err)
	}
	if _, err := auth.ValidateWritePath("internal/mcp/server.go", cleanOpts); !errors.Is(err, domain.ErrPathDenied) {
		t.Fatalf("expected outside write_path_globs rejected, got %v", err)
	}

	for _, protected := range []string{
		".git", ".git/config", ".git/hooks/pre-commit",
		".jj", ".jj/working_copy/checkout",
		".verset", ".verset/policy.yaml",
		".forge", ".forge/rules.json",
		".github/workflows/ci.yml", ".gitlab-ci.yml", "AGENTS.md",
	} {
		if _, err := auth.ValidateWritePath(protected, cleanOpts); !errors.Is(err, domain.ErrPathDenied) {
			t.Fatalf("expected system protected path %q denied, got %v", protected, err)
		}
	}

	// Clean AGENTS.md edit permitted ONLY when AllowCleanAgentsMD=true AND token deny_path_globs does not forbid AGENTS.md.
	cleanAgentsOpts := auth.PathCheckOptions{
		WritePathGlobs:     []string{"AGENTS.md", "internal/**"},
		DenyPathGlobs:      []string{".git/**", ".jj/**", ".verset/**", ".forge/**"},
		TaintState:         domain.TaintClean,
		AllowCleanAgentsMD: true,
	}
	if _, err := auth.ValidateWritePath("AGENTS.md", cleanAgentsOpts); err != nil {
		t.Fatalf("expected clean AGENTS.md edit allowed when explicitly permitted, got %v", err)
	}

	// Under tainted state, AGENTS.md, CI workflows, build scripts, and shell scripts are unconditionally blocked.
	taintedOpts := cleanAgentsOpts
	taintedOpts.WritePathGlobs = []string{"**"}
	taintedOpts.TaintState = domain.TaintTainted
	for _, escalated := range []string{
		"AGENTS.md",
		"sub/AGENTS.md",
		"Makefile",
		"cmd/Makefile",
		"Dockerfile",
		"Dockerfile.dev",
		"Taskfile.yml",
		"scripts/deploy.sh",
		"build.bash",
		".github/dependabot.yml",
	} {
		_, err := auth.ValidateWritePath(escalated, taintedOpts)
		if !errors.Is(err, domain.ErrTaintedForbidden) || !errors.Is(err, domain.ErrPathDenied) {
			t.Fatalf("expected ErrTaintedForbidden + ErrPathDenied for %q under tainted session, got %v", escalated, err)
		}
	}

	// Normal source code still matches allowlist under tainted session when path policy allows it.
	if _, err := auth.ValidateWritePath("internal/auth/token.go", taintedOpts); err != nil {
		t.Fatalf("expected normal source file allowed under tainted check, got %v", err)
	}

	// Atomic batch fails if any single path is invalid.
	if _, err := auth.ValidateWritePaths([]string{"internal/auth/ok.go", ".git/HEAD"}, cleanOpts); !errors.Is(err, domain.ErrPathDenied) {
		t.Fatalf("expected atomic batch denial, got %v", err)
	}
}

// --- 3. Token Minting, Authentication, Revocation & Expiration Tests ---

func TestTokenLifecycleAndAuth(t *testing.T) {
	ctx := context.Background()
	f := newTestFixture(t)

	minted, err := f.svc.MintCapabilityToken(ctx, auth.MintTokenRequest{
		TokenKind:      domain.TokenKindAgentCapability,
		OperatorID:     f.alice.ID,
		AgentIdentityID: &f.claude.ID,
		RepoID:         &f.repo1.ID,
		IntentID:       &f.intent1.ID,
		Scopes:         []domain.Scope{domain.ScopeReadRepo, domain.ScopeWriteChanges},
		WritePathGlobs: []string{"internal/auth/**"},
		TTL:            2 * time.Hour,
	})
	if err != nil {
		t.Fatalf("MintCapabilityToken failed: %v", err)
	}
	if !strings.HasPrefix(minted.PlaintextToken, "vsc_") {
		t.Fatalf("expected vsc_ prefix, got %q", minted.PlaintextToken)
	}
	if minted.Token.TokenHash == minted.PlaintextToken {
		t.Fatal("stored token hash must never equal plaintext token")
	}

	claims, err := f.svc.AuthenticateAgentToken(ctx, minted.PlaintextToken, auth.AuthOptions{
		ExpectedRepoID: f.repo1.ID,
		ClientIP:       "127.0.0.1",
	})
	if err != nil {
		t.Fatalf("AuthenticateAgentToken failed: %v", err)
	}
	if claims.OperatorID != f.alice.ID || claims.AgentIdentityID != f.claude.ID || claims.RepoID != f.repo1.ID {
		t.Fatalf("unexpected claims binding: %+v", claims)
	}

	// Cross-repo authentication rejected.
	if _, err := f.svc.AuthenticateAgentToken(ctx, minted.PlaintextToken, auth.AuthOptions{
		ExpectedRepoID: f.repo2.ID,
	}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected cross-repo ErrForbidden, got %v", err)
	}
	if !f.store.hasAuditType("auth.cross_repo_denied") {
		t.Fatal("expected auth.cross_repo_denied audit event")
	}

	// Human PAT cannot authenticate as Agent token, and vice versa.
	pat, err := f.svc.MintCapabilityToken(ctx, auth.MintTokenRequest{
		TokenKind:  domain.TokenKindHumanCLIPAT,
		OperatorID: f.alice.ID,
	})
	if err != nil {
		t.Fatalf("MintCapabilityToken(PAT) failed: %v", err)
	}
	if _, err := f.svc.AuthenticateAgentToken(ctx, pat.PlaintextToken, auth.AuthOptions{}); !errors.Is(err, domain.ErrTokenInvalid) {
		t.Fatalf("expected PAT rejected on agent endpoint, got %v", err)
	}
	if user, _, err := f.svc.AuthenticateHumanPAT(ctx, pat.PlaintextToken, auth.AuthOptions{}); err != nil || user.ID != f.alice.ID {
		t.Fatalf("AuthenticateHumanPAT failed: user=%v err=%v", user, err)
	}
	if _, _, err := f.svc.AuthenticateHumanPAT(ctx, minted.PlaintextToken, auth.AuthOptions{}); !errors.Is(err, domain.ErrTokenInvalid) {
		t.Fatalf("expected vsc_ rejected on human PAT endpoint, got %v", err)
	}

	// Non-owner Bob cannot revoke Alice's token; Alice can.
	if err := f.svc.RevokeToken(ctx, f.bob.ID, minted.Token.ID, auth.AuditMeta{}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected non-owner revocation rejected, got %v", err)
	}
	if err := f.svc.RevokeToken(ctx, f.alice.ID, minted.Token.ID, auth.AuditMeta{}); err != nil {
		t.Fatalf("owner RevokeToken failed: %v", err)
	}
	if _, err := f.svc.AuthenticateAgentToken(ctx, minted.PlaintextToken, auth.AuthOptions{}); !errors.Is(err, domain.ErrTokenRevoked) {
		t.Fatalf("expected ErrTokenRevoked, got %v", err)
	}

	// Expiration check.
	minted2, err := f.svc.MintCapabilityToken(ctx, auth.MintTokenRequest{
		TokenKind:       domain.TokenKindAgentCapability,
		OperatorID:      f.alice.ID,
		AgentIdentityID: &f.claude.ID,
		RepoID:          &f.repo1.ID,
		TTL:             30 * time.Minute,
	})
	if err != nil {
		t.Fatalf("mint2 failed: %v", err)
	}
	f.now = f.now.Add(31 * time.Minute)
	if _, err := f.svc.AuthenticateAgentToken(ctx, minted2.PlaintextToken, auth.AuthOptions{}); !errors.Is(err, domain.ErrTokenExpired) {
		t.Fatalf("expected ErrTokenExpired, got %v", err)
	}
}

// --- 4. Lethal Trifecta Sticky Taint Isolation & Untaint Tests ---

func TestLethalTrifectaTaintIsolationAndPersistence(t *testing.T) {
	ctx := context.Background()
	f := newTestFixture(t)

	minted, err := f.svc.MintCapabilityToken(ctx, auth.MintTokenRequest{
		TokenKind:       domain.TokenKindAgentCapability,
		OperatorID:      f.alice.ID,
		AgentIdentityID: &f.claude.ID,
		RepoID:          &f.repo1.ID,
		IntentID:        &f.intent1.ID,
		Scopes: []domain.Scope{
			domain.ScopeReadRepo,
			domain.ScopeReadExternalContext,
			domain.ScopeWriteChanges,
			domain.ScopeExecVerify,
			domain.ScopeWriteTelemetry,
		},
		WritePathGlobs:      []string{"**"},
		DenyPathGlobs:       []string{".git/**", ".jj/**", ".verset/**", ".forge/**"},
		MaxTokens:           new(int64(1000)),
		MaxVerificationRuns: new(2),
	})
	if err != nil {
		t.Fatalf("mint failed: %v", err)
	}

	claims, err := f.svc.AuthenticateAgentToken(ctx, minted.PlaintextToken, auth.AuthOptions{})
	if err != nil {
		t.Fatalf("auth failed: %v", err)
	}

	// Clean state: allowed write and external_webhook verification pass.
	if err := f.svc.AuthorizeToolOrAction(ctx, claims, auth.ActionAuthRequest{
		Action:     auth.ActionWriteFiles,
		WritePaths: []string{"internal/auth/token.go"},
	}); err != nil {
		t.Fatalf("clean write failed: %v", err)
	}
	if err := f.svc.AuthorizeToolOrAction(ctx, claims, auth.ActionAuthRequest{
		Action:      auth.ActionTriggerVerification,
		RunnerKind:  domain.RunnerExternalWebhook,
		NetworkMode: domain.NetworkPolicyNone,
	}); err != nil {
		t.Fatalf("clean external_webhook failed: %v", err)
	}

	// Leg 1 blocked: cross-repo private read denied.
	if err := f.svc.AuthorizeToolOrAction(ctx, claims, auth.ActionAuthRequest{
		Action:       auth.ActionReadRepo,
		TargetRepoID: f.repo2.ID,
	}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected cross-repo blocked, got %v", err)
	}

	// Leg 2: reading untrusted external PR/Issue context taints the persisted token.
	if err := f.svc.AuthorizeToolOrAction(ctx, claims, auth.ActionAuthRequest{
		Action:          auth.ActionReadExternalContext,
		UntrustedSource: "external:github:pr/42",
	}); err != nil {
		t.Fatalf("read_external_context should succeed and taint session: %v", err)
	}
	if !claims.IsTainted() {
		t.Fatal("claims must reflect tainted state immediately")
	}

	// Re-authenticate on a brand new stateless request (MCP 2026-07-28): taint MUST persist!
	freshClaims, err := f.svc.AuthenticateAgentToken(ctx, minted.PlaintextToken, auth.AuthOptions{})
	if err != nil {
		t.Fatalf("re-auth failed: %v", err)
	}
	if !freshClaims.IsTainted() {
		t.Fatal("taint_state must persist in token store across stateless HTTP requests")
	}

	// Leg 3 blocked: external_webhook, outbound webhook, allowlist_proxy, and shell/build/AGENTS.md writes blocked.
	if err := f.svc.AuthorizeToolOrAction(ctx, freshClaims, auth.ActionAuthRequest{
		Action:      auth.ActionTriggerVerification,
		RunnerKind:  domain.RunnerExternalWebhook,
		NetworkMode: domain.NetworkPolicyNone,
	}); !errors.Is(err, domain.ErrTaintedForbidden) {
		t.Fatalf("expected external_webhook blocked under taint, got %v", err)
	}
	if err := f.svc.AuthorizeToolOrAction(ctx, freshClaims, auth.ActionAuthRequest{
		Action: auth.ActionOutboundWebhook,
	}); !errors.Is(err, domain.ErrTaintedForbidden) {
		t.Fatalf("expected outbound_webhook blocked under taint, got %v", err)
	}
	if err := f.svc.AuthorizeToolOrAction(ctx, freshClaims, auth.ActionAuthRequest{
		Action:      auth.ActionTriggerVerification,
		RunnerKind:  domain.RunnerRootlessContainer,
		NetworkMode: domain.NetworkPolicyAllowlistProxy,
	}); !errors.Is(err, domain.ErrTaintedForbidden) {
		t.Fatalf("expected allowlist_proxy blocked under taint, got %v", err)
	}
	// Rootless container with NetworkNone IS still allowed!
	if err := f.svc.AuthorizeToolOrAction(ctx, freshClaims, auth.ActionAuthRequest{
		Action:      auth.ActionTriggerVerification,
		RunnerKind:  domain.RunnerRootlessContainer,
		NetworkMode: domain.NetworkPolicyNone,
	}); err != nil {
		t.Fatalf("expected offline rootless_container allowed under taint, got %v", err)
	}

	if err := f.svc.AuthorizeToolOrAction(ctx, freshClaims, auth.ActionAuthRequest{
		Action:     auth.ActionWriteFiles,
		WritePaths: []string{"scripts/release.sh"},
	}); !errors.Is(err, domain.ErrTaintedForbidden) {
		t.Fatalf("expected script write blocked under taint, got %v", err)
	}

	// Non-authorized Bob cannot untaint Alice's token.
	if err := f.svc.UntaintByHuman(ctx, f.bob.ID, minted.Token.ID, "looks ok", auth.AuditMeta{}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected unauthorized human untaint rejected, got %v", err)
	}
	// Empty justification rejected.
	if err := f.svc.UntaintByHuman(ctx, f.alice.ID, minted.Token.ID, "   ", auth.AuditMeta{}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected empty justification rejected, got %v", err)
	}
	// Operator Alice reviews and untaints -> external_webhook works again.
	if err := f.svc.UntaintByHuman(ctx, f.alice.ID, minted.Token.ID, "Reviewed PR #42 text manually; no prompt injection.", auth.AuditMeta{}); err != nil {
		t.Fatalf("UntaintByHuman failed: %v", err)
	}
	if !f.store.hasAuditType("policy.session_untainted") {
		t.Fatal("expected policy.session_untainted audit event")
	}

	untaintedClaims, err := f.svc.AuthenticateAgentToken(ctx, minted.PlaintextToken, auth.AuthOptions{})
	if err != nil {
		t.Fatalf("re-auth after untaint failed: %v", err)
	}
	if untaintedClaims.IsTainted() {
		t.Fatal("token should be clean after UntaintByHuman")
	}
	if err := f.svc.AuthorizeToolOrAction(ctx, untaintedClaims, auth.ActionAuthRequest{
		Action:      auth.ActionTriggerVerification,
		RunnerKind:  domain.RunnerExternalWebhook,
		NetworkMode: domain.NetworkPolicyNone,
	}); err != nil {
		t.Fatalf("expected external_webhook allowed after human untaint, got %v", err)
	}

	// Quarantine cannot be downgraded to tainted and blocks mutations.
	if err := f.svc.MarkTainted(ctx, minted.Token.ID, domain.TaintQuarantined, "critical exfil attempt", auth.AuditMeta{}); err != nil {
		t.Fatalf("MarkTainted(quarantined) failed: %v", err)
	}
	if err := f.svc.MarkTainted(ctx, minted.Token.ID, domain.TaintTainted, "weaker", auth.AuditMeta{}); err != nil {
		t.Fatalf("MarkTainted(tainted) failed: %v", err)
	}
	tokAfter, _ := f.store.GetTokenByID(ctx, minted.Token.ID)
	if tokAfter.TaintState != domain.TaintQuarantined {
		t.Fatalf("quarantine must be monotonic, got %s", tokAfter.TaintState)
	}
	if err := f.svc.AuthorizeToolOrAction(ctx, untaintedClaims, auth.ActionAuthRequest{
		Action:     auth.ActionWriteFiles,
		WritePaths: []string{"internal/auth/token.go"},
	}); !errors.Is(err, domain.ErrTaintedForbidden) {
		t.Fatalf("expected quarantined session to block writes, got %v", err)
	}
}

func TestPlanGateAndBudgetsAndTaintedIntentPropagation(t *testing.T) {
	ctx := context.Background()
	f := newTestFixture(t)

	// Token bound to unapproved plan_pending intent cannot write files.
	mintUnapproved, err := f.svc.MintCapabilityToken(ctx, auth.MintTokenRequest{
		TokenKind:       domain.TokenKindAgentCapability,
		OperatorID:      f.alice.ID,
		AgentIdentityID: &f.claude.ID,
		RepoID:          &f.repo1.ID,
		IntentID:        &f.intentRaw.ID,
		Scopes:          []domain.Scope{domain.ScopeReadRepo, domain.ScopeWriteChanges, domain.ScopeWriteTelemetry, domain.ScopeExecVerify},
		WritePathGlobs:  []string{"internal/**"},
		MaxTokens:       new(int64(500)),
		MaxVerificationRuns: new(1),
	})
	if err != nil {
		t.Fatalf("mint failed: %v", err)
	}
	claims, _ := f.svc.AuthenticateAgentToken(ctx, mintUnapproved.PlaintextToken, auth.AuthOptions{})
	err = f.svc.AuthorizeToolOrAction(ctx, claims, auth.ActionAuthRequest{
		Action:     auth.ActionWriteFiles,
		WritePaths: []string{"internal/auth/foo.go"},
	})
	if !errors.Is(err, domain.ErrInvalidTransition) || !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected HITL-1 Plan Gate block, got %v", err)
	}

	// Token budget enforcement.
	f.store.tokenInUsage[mintUnapproved.Token.ID] = 450
	if err := f.svc.AuthorizeToolOrAction(ctx, claims, auth.ActionAuthRequest{
		Action:          auth.ActionReportTelemetry,
		InputTokenDelta: 100,
	}); !errors.Is(err, domain.ErrBudgetExceeded) {
		t.Fatalf("expected ErrBudgetExceeded for token budget, got %v", err)
	}

	// Verification budget enforcement.
	f.store.verifyRuns[mintUnapproved.Token.ID] = 1
	if err := f.svc.AuthorizeToolOrAction(ctx, claims, auth.ActionAuthRequest{
		Action:      auth.ActionTriggerVerification,
		RunnerKind:  domain.RunnerRootlessContainer,
		NetworkMode: domain.NetworkPolicyNone,
	}); !errors.Is(err, domain.ErrBudgetExceeded) {
		t.Fatalf("expected ErrBudgetExceeded for verification runs, got %v", err)
	}

	// Targeting an intent with IsTainted=true immediately taints before write checks run.
	mintEvil, _ := f.svc.MintCapabilityToken(ctx, auth.MintTokenRequest{
		TokenKind:       domain.TokenKindAgentCapability,
		OperatorID:      f.alice.ID,
		AgentIdentityID: &f.claude.ID,
		RepoID:          &f.repo1.ID,
		IntentID:        &f.intentEvil.ID,
		Scopes:          []domain.Scope{domain.ScopeReadRepo, domain.ScopeWriteChanges},
		WritePathGlobs:  []string{"**"},
		DenyPathGlobs:   []string{".git/**"},
	})
	evilClaims, _ := f.svc.AuthenticateAgentToken(ctx, mintEvil.PlaintextToken, auth.AuthOptions{})
	if err := f.svc.AuthorizeToolOrAction(ctx, evilClaims, auth.ActionAuthRequest{
		Action:     auth.ActionWriteFiles,
		WritePaths: []string{"Makefile"},
	}); !errors.Is(err, domain.ErrTaintedForbidden) {
		t.Fatalf("expected tainted intent to escalate write protection immediately, got %v", err)
	}
}

// --- 5. Author/Approver Isolation Matrix Tests ---

func TestAuthorApproverIsolationMatrix(t *testing.T) {
	ctx := context.Background()
	f := newTestFixture(t)

	// Create revisions & changes:
	// 1) Pure human change by Alice.
	humanChange := domain.Change{
		ID:                       domain.MustNewID(),
		RepoID:                   f.repo1.ID,
		StackID:                  domain.MustNewID(),
		JJChangeID:               strings.Repeat("k", 32),
		OperatorID:               f.alice.ID,
		ReviewState:              domain.ReviewPending,
		ConflictState:            domain.ConflictClean,
		LatestVerificationStatus: domain.VerificationPassed,
		CreatedAt:                domain.FormatUTC(f.now),
		UpdatedAt:                domain.FormatUTC(f.now),
	}
	_ = f.store.CreateChange(ctx, &humanChange)

	// 2) Human-supervised Agent change (Alice -> Claude, verification passed).
	normalRevID := domain.MustNewID()
	agentChange := domain.Change{
		ID:                       domain.MustNewID(),
		RepoID:                   f.repo1.ID,
		StackID:                  humanChange.StackID,
		JJChangeID:               strings.Repeat("m", 32),
		CurrentRevisionID:        &normalRevID,
		OperatorID:               f.alice.ID,
		AgentIdentityID:          &f.claude.ID,
		ReviewState:              domain.ReviewPending,
		ConflictState:            domain.ConflictClean,
		LatestVerificationStatus: domain.VerificationPassed,
		CreatedAt:                domain.FormatUTC(f.now),
		UpdatedAt:                domain.FormatUTC(f.now),
	}
	_ = f.store.CreateChangeRevision(ctx, &domain.ChangeRevision{
		ID:           normalRevID,
		RepoID:       f.repo1.ID,
		ChangeID:     agentChange.ID,
		TouchedPaths: []string{"internal/mcp/server.go"},
		CreatedAt:    domain.FormatUTC(f.now),
	})
	_ = f.store.CreateChange(ctx, &agentChange)

	// 3) Agent change touching sensitive path + unverified + tainted variants.
	sensRevID := domain.MustNewID()
	sensitiveChange := domain.Change{
		ID:                       domain.MustNewID(),
		RepoID:                   f.repo1.ID,
		StackID:                  humanChange.StackID,
		JJChangeID:               strings.Repeat("n", 32),
		CurrentRevisionID:        &sensRevID,
		OperatorID:               f.alice.ID,
		AgentIdentityID:          &f.claude.ID,
		ReviewState:              domain.ReviewPending,
		ConflictState:            domain.ConflictClean,
		LatestVerificationStatus: domain.VerificationPassed,
		TaintedOrigin:            true,
		CreatedAt:                domain.FormatUTC(f.now),
		UpdatedAt:                domain.FormatUTC(f.now),
	}
	_ = f.store.CreateChangeRevision(ctx, &domain.ChangeRevision{
		ID:           sensRevID,
		RepoID:       f.repo1.ID,
		ChangeID:     sensitiveChange.ID,
		TouchedPaths: []string{"internal/auth/secrets/keys.go"},
		CreatedAt:    domain.FormatUTC(f.now),
	})
	_ = f.store.CreateChange(ctx, &sensitiveChange)

	// Mint tokens for Claude (author agent) and Security Reviewer (independent review_bot).
	claudeTok, _ := f.svc.MintCapabilityToken(ctx, auth.MintTokenRequest{
		TokenKind:       domain.TokenKindAgentCapability,
		OperatorID:      f.alice.ID,
		AgentIdentityID: &f.claude.ID,
		RepoID:          &f.repo1.ID,
		Scopes:          []domain.Scope{domain.ScopeReadRepo, domain.ScopeWriteReviewFeedback},
	})
	claudeClaims, _ := f.svc.AuthenticateAgentToken(ctx, claudeTok.PlaintextToken, auth.AuthOptions{})

	revBotTok, _ := f.svc.MintCapabilityToken(ctx, auth.MintTokenRequest{
		TokenKind:       domain.TokenKindAgentCapability,
		OperatorID:      f.bob.ID,
		AgentIdentityID: &f.reviewer.ID,
		RepoID:          &f.repo1.ID,
		Scopes:          []domain.Scope{domain.ScopeReadRepo, domain.ScopeWriteReviewFeedback},
	})
	revBotClaims, _ := f.svc.AuthenticateAgentToken(ctx, revBotTok.PlaintextToken, auth.AuthOptions{})

	// Case 1: Pure human self-approval denied; Bob (independent human) allowed.
	res, err := f.svc.AuthorizeReviewDecision(ctx, auth.ReviewAuthRequest{
		RepoID:         f.repo1.ID,
		ChangeID:       humanChange.ID,
		ReviewerUserID: f.alice.ID,
		Decision:       domain.ReviewDecisionApproved,
	})
	if !errors.Is(err, domain.ErrSelfApprovalForbidden) || res.Verdict != domain.ReviewEligibilityDenyHumanSelfApproval {
		t.Fatalf("expected human self-approval denied, got res=%+v err=%v", res, err)
	}
	res, err = f.svc.AuthorizeReviewDecision(ctx, auth.ReviewAuthRequest{
		RepoID:         f.repo1.ID,
		ChangeID:       humanChange.ID,
		ReviewerUserID: f.bob.ID,
		Decision:       domain.ReviewDecisionApproved,
	})
	if err != nil || !res.Allowed() {
		t.Fatalf("expected Bob approval allowed, got res=%+v err=%v", res, err)
	}

	// Case 2: Operator Alice CAN approve Claude's verified clean change (resolving GitHub #213014 deadlock!).
	res, err = f.svc.AuthorizeReviewDecision(ctx, auth.ReviewAuthRequest{
		RepoID:         f.repo1.ID,
		ChangeID:       agentChange.ID,
		ReviewerUserID: f.alice.ID,
		Decision:       domain.ReviewDecisionApproved,
	})
	if err != nil || !res.Allowed() {
		t.Fatalf("expected operator Alice approval of Claude change allowed, got res=%+v err=%v", res, err)
	}

	// Case 3: Operator CANNOT approve if verification is pending/failed.
	agentChange.LatestVerificationStatus = domain.VerificationPending
	_ = f.store.UpdateChange(ctx, &agentChange)
	if _, err := f.svc.AuthorizeReviewDecision(ctx, auth.ReviewAuthRequest{
		RepoID:         f.repo1.ID,
		ChangeID:       agentChange.ID,
		ReviewerUserID: f.alice.ID,
		Decision:       domain.ReviewDecisionApproved,
	}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected unverified operator approval denied, got %v", err)
	}

	// Case 4: Same-agent self-review denied; independent review_bot allowed for changes_requested/commented ONLY.
	res, err = f.svc.AuthorizeReviewDecision(ctx, auth.ReviewAuthRequest{
		RepoID:              f.repo1.ID,
		ChangeID:            agentChange.ID,
		ReviewerAgentClaims: claudeClaims,
		Decision:            domain.ReviewDecisionCommented,
	})
	if !errors.Is(err, domain.ErrSelfApprovalForbidden) || res.Verdict != domain.ReviewEligibilityDenySameAgentSelfReview {
		t.Fatalf("expected same-agent self-review denied, got res=%+v err=%v", res, err)
	}
	res, err = f.svc.AuthorizeReviewDecision(ctx, auth.ReviewAuthRequest{
		RepoID:              f.repo1.ID,
		ChangeID:            agentChange.ID,
		ReviewerAgentClaims: revBotClaims,
		Decision:            domain.ReviewDecisionApproved,
	})
	if !errors.Is(err, domain.ErrSelfApprovalForbidden) || res.Verdict != domain.ReviewEligibilityDenyAgentApprovalForbidden {
		t.Fatalf("expected agent approved decision denied, got res=%+v err=%v", res, err)
	}
	res, err = f.svc.AuthorizeReviewDecision(ctx, auth.ReviewAuthRequest{
		RepoID:              f.repo1.ID,
		ChangeID:            agentChange.ID,
		ReviewerAgentClaims: revBotClaims,
		Decision:            domain.ReviewDecisionChangesRequested,
	})
	if err != nil || !res.Allowed() {
		t.Fatalf("expected independent review_bot feedback allowed, got res=%+v err=%v", res, err)
	}

	// Case 5: Tainted origin requires acknowledgment; sensitive path requires independent human Bob.
	res, err = f.svc.AuthorizeReviewDecision(ctx, auth.ReviewAuthRequest{
		RepoID:         f.repo1.ID,
		ChangeID:       sensitiveChange.ID,
		ReviewerUserID: f.alice.ID,
		Decision:       domain.ReviewDecisionApproved,
	})
	if !errors.Is(err, domain.ErrTaintedForbidden) || res.Verdict != domain.ReviewEligibilityDenyTaintedOriginAckRequired {
		t.Fatalf("expected tainted ack required, got res=%+v err=%v", res, err)
	}
	res, err = f.svc.AuthorizeReviewDecision(ctx, auth.ReviewAuthRequest{
		RepoID:                   f.repo1.ID,
		ChangeID:                 sensitiveChange.ID,
		ReviewerUserID:           f.alice.ID,
		Decision:                 domain.ReviewDecisionApproved,
		AcknowledgeTaintedOrigin: true,
	})
	if !errors.Is(err, domain.ErrSelfApprovalForbidden) || res.Verdict != domain.ReviewEligibilityDenyRequiresIndependentHumanApprover {
		t.Fatalf("expected independent human required for sensitive path, got res=%+v err=%v", res, err)
	}
	res, err = f.svc.AuthorizeReviewDecision(ctx, auth.ReviewAuthRequest{
		RepoID:                   f.repo1.ID,
		ChangeID:                 sensitiveChange.ID,
		ReviewerUserID:           f.bob.ID,
		Decision:                 domain.ReviewDecisionApproved,
		AcknowledgeTaintedOrigin: true,
	})
	if err != nil || !res.Allowed() {
		t.Fatalf("expected Bob approval on sensitive change with taint ack allowed, got res=%+v err=%v", res, err)
	}
}

// --- 6. HTTP Middleware & Context Extraction Tests ---

type stubSessionAuth struct {
	user *domain.User
}

func (s stubSessionAuth) AuthenticateSession(r *http.Request) (*domain.User, error) {
	if r.Header.Get("X-Test-Session") == "valid" {
		return s.user, nil
	}
	return nil, nil
}

func TestHTTPMiddlewares(t *testing.T) {
	ctx := context.Background()
	f := newTestFixture(t)

	agentTok, _ := f.svc.MintCapabilityToken(ctx, auth.MintTokenRequest{
		TokenKind:       domain.TokenKindAgentCapability,
		OperatorID:      f.alice.ID,
		AgentIdentityID: &f.claude.ID,
		RepoID:          &f.repo1.ID,
	})
	patTok, _ := f.svc.MintCapabilityToken(ctx, auth.MintTokenRequest{
		TokenKind:  domain.TokenKindHumanCLIPAT,
		OperatorID: f.alice.ID,
	})

	agentHandler := auth.RequireAgentToken(f.svc, func(r *http.Request) string {
		return r.URL.Query().Get("repo_id")
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims, ok := auth.ClaimsFromContext(r.Context())
		if !ok {
			t.Fatal("missing claims in context")
		}
		_, _ = io.WriteString(w, claims.TokenID)
	}))

	// 1. Valid agent request -> 200
	req := httptest.NewRequest(http.MethodPost, "/mcp?repo_id="+f.repo1.ID, nil)
	req.Header.Set("Authorization", "Bearer "+agentTok.PlaintextToken)
	rec := httptest.NewRecorder()
	agentHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != agentTok.Token.ID {
		t.Fatalf("expected 200 with token ID, got %d body=%q", rec.Code, rec.Body.String())
	}

	// 2. Cross-repo query -> 403 problem+json
	req = httptest.NewRequest(http.MethodPost, "/mcp?repo_id="+f.repo2.ID, nil)
	req.Header.Set("Authorization", "Bearer "+agentTok.PlaintextToken)
	rec = httptest.NewRecorder()
	agentHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on cross-repo, got %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("expected application/problem+json, got %q", ct)
	}

	// 3. Human-Only endpoint rejects vsc_ with 403 FORBIDDEN_HUMAN_ONLY, allows session and vsp_.
	humanHandler := auth.RequireHumanAuth(f.svc, stubSessionAuth{user: &f.alice}, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, ok := auth.HumanUserFromContext(r.Context())
		if !ok {
			t.Fatal("missing human user in context")
		}
		_, _ = io.WriteString(w, u.Username)
	}))

	// vsc_ rejected with 403 FORBIDDEN_HUMAN_ONLY
	req = httptest.NewRequest(http.MethodPost, "/api/v1/repositories/alice/core/tokens", nil)
	req.Header.Set("Authorization", "Bearer "+agentTok.PlaintextToken)
	rec = httptest.NewRecorder()
	humanHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for vsc_ on human-only route, got %d", rec.Code)
	}
	var prob map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil || prob["code"] != "FORBIDDEN_HUMAN_ONLY" {
		t.Fatalf("expected FORBIDDEN_HUMAN_ONLY problem body, got %v", rec.Body.String())
	}

	// vsp_ allowed -> 200
	req = httptest.NewRequest(http.MethodPost, "/api/v1/repositories/alice/core/tokens", nil)
	req.Header.Set("Authorization", "Bearer "+patTok.PlaintextToken)
	rec = httptest.NewRecorder()
	humanHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "alice" {
		t.Fatalf("expected 200 for vsp_ PAT, got %d body=%q", rec.Code, rec.Body.String())
	}

	// Web session allowed -> 200
	req = httptest.NewRequest(http.MethodPost, "/api/v1/repositories/alice/core/tokens", nil)
	req.Header.Set("X-Test-Session", "valid")
	rec = httptest.NewRecorder()
	humanHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "alice" {
		t.Fatalf("expected 200 for session auth, got %d body=%q", rec.Code, rec.Body.String())
	}

	// Unauthenticated -> 401
	req = httptest.NewRequest(http.MethodPost, "/api/v1/repositories/alice/core/tokens", nil)
	rec = httptest.NewRecorder()
	humanHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated request, got %d", rec.Code)
	}
}

func TestConcurrentAuthAndTaintRace(t *testing.T) {
	ctx := context.Background()
	f := newTestFixture(t)

	minted, err := f.svc.MintCapabilityToken(ctx, auth.MintTokenRequest{
		TokenKind:       domain.TokenKindAgentCapability,
		OperatorID:      f.alice.ID,
		AgentIdentityID: &f.claude.ID,
		RepoID:          &f.repo1.ID,
		IntentID:        &f.intent1.ID,
		Scopes: []domain.Scope{
			domain.ScopeReadRepo,
			domain.ScopeReadExternalContext,
			domain.ScopeWriteChanges,
			domain.ScopeExecVerify,
		},
		WritePathGlobs: []string{"internal/auth/**"},
	})
	if err != nil {
		t.Fatalf("mint failed: %v", err)
	}

	const workers = 20
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(idx int) {
			defer wg.Done()
			claims, authErr := f.svc.AuthenticateAgentToken(ctx, minted.PlaintextToken, auth.AuthOptions{
				ExpectedRepoID: f.repo1.ID,
			})
			if authErr != nil {
				t.Errorf("worker %d auth failed: %v", idx, authErr)
				return
			}
			if idx%3 == 0 {
				_ = f.svc.AuthorizeToolOrAction(ctx, claims, auth.ActionAuthRequest{
					Action:          auth.ActionReadExternalContext,
					UntrustedSource: "external:pr/99",
				})
			} else {
				_ = f.svc.AuthorizeToolOrAction(ctx, claims, auth.ActionAuthRequest{
					Action:      auth.ActionTriggerVerification,
					RunnerKind:  domain.RunnerExternalWebhook,
					NetworkMode: domain.NetworkPolicyNone,
				})
			}
		}(i)
	}
	wg.Wait()

	finalClaims, err := f.svc.AuthenticateAgentToken(ctx, minted.PlaintextToken, auth.AuthOptions{})
	if err != nil {
		t.Fatalf("final auth failed: %v", err)
	}
	if !finalClaims.IsTainted() {
		t.Fatal("expected token to remain tainted after concurrent external reads")
	}
}

func TestUntaintClearsClaimsTaintReason(t *testing.T) {
	ctx := context.Background()
	f := newTestFixture(t)

	minted, err := f.svc.MintCapabilityToken(ctx, auth.MintTokenRequest{
		TokenKind:       domain.TokenKindAgentCapability,
		OperatorID:      f.alice.ID,
		AgentIdentityID: &f.claude.ID,
		RepoID:          &f.repo1.ID,
		IntentID:        &f.intent1.ID,
		Scopes:          []domain.Scope{domain.ScopeReadRepo, domain.ScopeReadExternalContext},
	})
	if err != nil {
		t.Fatalf("mint failed: %v", err)
	}

	claims, err := f.svc.AuthenticateAgentToken(ctx, minted.PlaintextToken, auth.AuthOptions{})
	if err != nil {
		t.Fatalf("auth failed: %v", err)
	}
	if err := f.svc.MarkTainted(ctx, minted.Token.ID, domain.TaintTainted, "read_untrusted:pr/77", auth.AuditMeta{}); err != nil {
		t.Fatalf("MarkTainted failed: %v", err)
	}
	if err := f.svc.AuthorizeToolOrAction(ctx, claims, auth.ActionAuthRequest{
		Action: auth.ActionReadRepo,
	}); err != nil {
		t.Fatalf("read_repo while tainted failed: %v", err)
	}
	if claims.TaintState != domain.TaintTainted || claims.TaintReason != "read_untrusted:pr/77" {
		t.Fatalf("expected tainted reason synced to claims, got state=%s reason=%q", claims.TaintState, claims.TaintReason)
	}

	// Untaint in DB; reusing stale claims pointer must clear BOTH TaintState and TaintReason.
	if err := f.svc.UntaintByHuman(ctx, f.alice.ID, minted.Token.ID, "verified safe input", auth.AuditMeta{}); err != nil {
		t.Fatalf("UntaintByHuman failed: %v", err)
	}
	if err := f.svc.AuthorizeToolOrAction(ctx, claims, auth.ActionAuthRequest{
		Action: auth.ActionReadRepo,
	}); err != nil {
		t.Fatalf("read_repo after untaint failed: %v", err)
	}
	if claims.TaintState != domain.TaintClean || claims.TaintReason != "" {
		t.Fatalf("expected claims.TaintState=clean and empty TaintReason after untaint, got state=%s reason=%q",
			claims.TaintState, claims.TaintReason)
	}
}

func TestAuthorizeReviewDecisionRefreshesPersistedToken(t *testing.T) {
	ctx := context.Background()
	f := newTestFixture(t)

	change := domain.Change{
		ID:                       domain.MustNewID(),
		RepoID:                   f.repo1.ID,
		StackID:                  domain.MustNewID(),
		JJChangeID:               strings.Repeat("p", 32),
		OperatorID:               f.alice.ID,
		AgentIdentityID:          &f.claude.ID,
		ReviewState:              domain.ReviewPending,
		ConflictState:            domain.ConflictClean,
		LatestVerificationStatus: domain.VerificationPassed,
		CreatedAt:                domain.FormatUTC(f.now),
		UpdatedAt:                domain.FormatUTC(f.now),
	}
	_ = f.store.CreateChange(ctx, &change)

	// 1. Stale claims with clean in-memory state, but DB token gets tainted after authentication.
	tokTaint, err := f.svc.MintCapabilityToken(ctx, auth.MintTokenRequest{
		TokenKind:       domain.TokenKindAgentCapability,
		OperatorID:      f.bob.ID,
		AgentIdentityID: &f.reviewer.ID,
		RepoID:          &f.repo1.ID,
		Scopes:          []domain.Scope{domain.ScopeReadRepo, domain.ScopeWriteReviewFeedback},
		TTL:             time.Hour,
	})
	if err != nil {
		t.Fatalf("mint tokTaint failed: %v", err)
	}
	staleTaintedClaims, err := f.svc.AuthenticateAgentToken(ctx, tokTaint.PlaintextToken, auth.AuthOptions{})
	if err != nil {
		t.Fatalf("auth tokTaint failed: %v", err)
	}
	if err := f.svc.MarkTainted(ctx, tokTaint.Token.ID, domain.TaintTainted, "external:issue/5", auth.AuditMeta{}); err != nil {
		t.Fatalf("MarkTainted failed: %v", err)
	}
	if _, err := f.svc.AuthorizeReviewDecision(ctx, auth.ReviewAuthRequest{
		RepoID:              f.repo1.ID,
		ChangeID:            change.ID,
		ReviewerAgentClaims: staleTaintedClaims,
		Decision:            domain.ReviewDecisionCommented,
	}); !errors.Is(err, domain.ErrTaintedForbidden) {
		t.Fatalf("expected ErrTaintedForbidden when DB token tainted despite stale claims, got %v", err)
	}
	if !staleTaintedClaims.IsTainted() || staleTaintedClaims.TaintReason != "external:issue/5" {
		t.Fatalf("expected stale claims refreshed from DB, got state=%s reason=%q", staleTaintedClaims.TaintState, staleTaintedClaims.TaintReason)
	}

	// Untainting DB token clears stale TaintReason and allows non-self review feedback.
	if err := f.svc.UntaintByHuman(ctx, f.bob.ID, tokTaint.Token.ID, "cleared", auth.AuditMeta{}); err != nil {
		t.Fatalf("UntaintByHuman failed: %v", err)
	}
	res, err := f.svc.AuthorizeReviewDecision(ctx, auth.ReviewAuthRequest{
		RepoID:              f.repo1.ID,
		ChangeID:            change.ID,
		ReviewerAgentClaims: staleTaintedClaims,
		Decision:            domain.ReviewDecisionCommented,
	})
	if err != nil || !res.Allowed() {
		t.Fatalf("expected review allowed after untaint, got res=%+v err=%v", res, err)
	}
	if staleTaintedClaims.TaintReason != "" {
		t.Fatalf("expected stale TaintReason cleared, got %q", staleTaintedClaims.TaintReason)
	}

	// 2. Revoked token rejected even when called directly without HTTP middleware.
	if err := f.svc.RevokeToken(ctx, f.bob.ID, tokTaint.Token.ID, auth.AuditMeta{}); err != nil {
		t.Fatalf("RevokeToken failed: %v", err)
	}
	if _, err := f.svc.AuthorizeReviewDecision(ctx, auth.ReviewAuthRequest{
		RepoID:              f.repo1.ID,
		ChangeID:            change.ID,
		ReviewerAgentClaims: staleTaintedClaims,
		Decision:            domain.ReviewDecisionCommented,
	}); !errors.Is(err, domain.ErrTokenRevoked) {
		t.Fatalf("expected ErrTokenRevoked for revoked token, got %v", err)
	}
	lastEv, ok := f.store.lastAuditEvent()
	if !ok || lastEv.EventType != "auth.denied" {
		t.Fatalf("expected auth.denied audit event on revoked direct review call, got %+v", lastEv)
	}

	// 3. Expired token rejected and audited even when called directly without HTTP middleware.
	tokExp, err := f.svc.MintCapabilityToken(ctx, auth.MintTokenRequest{
		TokenKind:       domain.TokenKindAgentCapability,
		OperatorID:      f.bob.ID,
		AgentIdentityID: &f.reviewer.ID,
		RepoID:          &f.repo1.ID,
		Scopes:          []domain.Scope{domain.ScopeReadRepo, domain.ScopeWriteReviewFeedback},
		TTL:             15 * time.Minute,
	})
	if err != nil {
		t.Fatalf("mint tokExp failed: %v", err)
	}
	staleExpClaims, err := f.svc.AuthenticateAgentToken(ctx, tokExp.PlaintextToken, auth.AuthOptions{})
	if err != nil {
		t.Fatalf("auth tokExp failed: %v", err)
	}
	f.now = f.now.Add(16 * time.Minute)
	if _, err := f.svc.AuthorizeReviewDecision(ctx, auth.ReviewAuthRequest{
		RepoID:              f.repo1.ID,
		ChangeID:            change.ID,
		ReviewerAgentClaims: staleExpClaims,
		Decision:            domain.ReviewDecisionChangesRequested,
	}); !errors.Is(err, domain.ErrTokenExpired) {
		t.Fatalf("expected ErrTokenExpired for expired token, got %v", err)
	}
	lastEv, ok = f.store.lastAuditEvent()
	if !ok || lastEv.EventType != "auth.denied" {
		t.Fatalf("expected auth.denied audit event on expired direct review call, got %+v", lastEv)
	}
}
