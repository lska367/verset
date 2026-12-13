package sqlite_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/lska367/verset/internal/domain"
)

func strRef(s string) *string    { return &s }
func intRef(i int) *int          { return &i }
func int64Ref(i int64) *int64    { return &i }
func floatRef(f float64) *float64 { return &f }
func boolRef(b bool) *bool       { return &b }

func TestPlatformQueryStore_ReposSearchOrgsUsersMissionControlAndBestOfN(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)

	nowTime := time.Now().UTC()
	now := domain.FormatUTC(nowTime)
	future := domain.FormatUTC(nowTime.Add(2 * time.Hour))
	past := domain.FormatUTC(nowTime.Add(-2 * time.Hour))

	// Users: admin, alice (member), bob (member), dave (disabled viewer)
	admin := &domain.User{
		ID:                domain.MustNewID(),
		Username:          "rootadmin",
		Email:             "root@verset.dev",
		DisplayName:       "Root Admin",
		PasswordHash:      strRef("$argon2id$secret"),
		Role:              domain.UserRoleAdmin,
		IsActive:          true,
		SSHPublicKeysJSON: `[{"id":"k1","title":"laptop","fingerprint_sha256":"SHA256:aaa","public_key":"ssh-ed25519 AAAA","created_at":"` + now + `"}]`,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	alice := &domain.User{
		ID:                domain.MustNewID(),
		Username:          "alice",
		Email:             "alice@verset.dev",
		DisplayName:       "Alice Engineer",
		PasswordHash:      strRef("$argon2id$alice"),
		Role:              domain.UserRoleMember,
		IsActive:          true,
		SSHPublicKeysJSON: `[{"id":"k2","title":"work","fingerprint_sha256":"SHA256:bbb","public_key":"ssh-ed25519 BBBB","created_at":"` + now + `"},{"id":"k3","title":"home","fingerprint_sha256":"SHA256:ccc","public_key":"ssh-ed25519 CCCC","created_at":"` + now + `"}]`,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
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
	dave := &domain.User{
		ID:                domain.MustNewID(),
		Username:          "dave",
		Email:             "dave@verset.dev",
		DisplayName:       "Dave Disabled",
		Role:              domain.UserRoleViewer,
		IsActive:          false,
		SSHPublicKeysJSON: "[]",
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	for _, u := range []*domain.User{admin, alice, bob, dave} {
		if err := st.CreateUser(ctx, u); err != nil {
			t.Fatalf("CreateUser(%s): %v", u.Username, err)
		}
	}

	// Org acme (alice owner, bob not member) + team core
	orgAcme := &domain.Organization{
		OrgID:           domain.MustNewID(),
		Slug:            "acme",
		DisplayName:     "Acme Systems",
		Description:     "Core platform org",
		PolicyJSON:      "{}",
		CreatedByUserID: alice.ID,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := st.CreateOrganization(ctx, orgAcme); err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	if err := st.UpsertOrgMember(ctx, &domain.OrgMember{OrgID: orgAcme.OrgID, UserID: alice.ID, Role: domain.OrgRoleOwner, CreatedAt: now}); err != nil {
		t.Fatalf("UpsertOrgMember: %v", err)
	}
	teamCore := &domain.Team{
		TeamID:      domain.MustNewID(),
		OrgID:       orgAcme.OrgID,
		Slug:        "core",
		Name:        "Core Platform",
		Description: "Kernel team",
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := st.CreateTeam(ctx, teamCore); err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	if err := st.UpsertTeamMember(ctx, &domain.TeamMember{TeamID: teamCore.TeamID, UserID: alice.ID, Role: domain.TeamRoleMaintainer, CreatedAt: now}); err != nil {
		t.Fatalf("UpsertTeamMember: %v", err)
	}

	// Agent identity
	agent := &domain.AgentIdentity{
		ID:            domain.MustNewID(),
		OwnerUserID:   &alice.ID,
		Slug:          "coder-agent",
		DisplayName:   "Coder Agent",
		AgentKind:     domain.AgentKindLocalCLI,
		RuntimeFamily: "verset-cli",
		DefaultModel:  strRef("gemini-4-neon"),
		AgentCardJSON: "{}",
		IsActive:      true,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := st.CreateAgentIdentity(ctx, agent); err != nil {
		t.Fatalf("CreateAgentIdentity: %v", err)
	}

	// Repositories:
	// 1) alice/secret-vault (private, owned by alice, NOT accessible to bob)
	// 2) acme/payments (private, owned by alice under org acme, archived=false, NOT accessible to bob)
	// 3) alice/public-sdk (public, owned by alice, accessible to everyone)
	// 4) alice/legacy-archive (internal, archived=true)
	repoSecret := &domain.Repository{
		ID: domain.MustNewID(), OwnerID: alice.ID, OwnerSlug: "alice", Name: "secret-vault",
		Description: "Top secret cryptography", Visibility: domain.VisibilityPrivate,
		DefaultBranch: "main", StorageRelPath: "repos/secret-vault", PolicyJSON: "{}",
		MirrorAuthKind: domain.MirrorAuthNone, MirrorLastStatus: domain.MirrorSyncNever,
		CreatedAt: now, UpdatedAt: domain.FormatUTC(nowTime.Add(-3 * time.Minute)),
	}
	repoOrg := &domain.Repository{
		ID: domain.MustNewID(), OwnerID: alice.ID, OwnerSlug: "acme", OrgID: &orgAcme.OrgID, Name: "payments",
		Description: "Acme payment engine", Visibility: domain.VisibilityPrivate,
		DefaultBranch: "main", StorageRelPath: "repos/acme-payments", PolicyJSON: "{}",
		MirrorAuthKind: domain.MirrorAuthNone, MirrorLastStatus: domain.MirrorSyncNever,
		CreatedAt: now, UpdatedAt: domain.FormatUTC(nowTime.Add(-2 * time.Minute)),
	}
	repoPublic := &domain.Repository{
		ID: domain.MustNewID(), OwnerID: alice.ID, OwnerSlug: "alice", Name: "public-sdk",
		Description: "Open SDK for agents", Visibility: domain.VisibilityPublic,
		DefaultBranch: "main", StorageRelPath: "repos/public-sdk", PolicyJSON: "{}",
		MirrorAuthKind: domain.MirrorAuthNone, MirrorLastStatus: domain.MirrorSyncNever,
		CreatedAt: now, UpdatedAt: domain.FormatUTC(nowTime.Add(-1 * time.Minute)),
	}
	repoArchived := &domain.Repository{
		ID: domain.MustNewID(), OwnerID: alice.ID, OwnerSlug: "alice", Name: "legacy-archive",
		Description: "Old internal library", Visibility: domain.VisibilityInternal,
		DefaultBranch: "main", StorageRelPath: "repos/legacy-archive", PolicyJSON: "{}",
		IsArchived: true,
		MirrorAuthKind: domain.MirrorAuthNone, MirrorLastStatus: domain.MirrorSyncNever,
		CreatedAt: now, UpdatedAt: domain.FormatUTC(nowTime.Add(-4 * time.Minute)),
	}
	for _, r := range []*domain.Repository{repoSecret, repoOrg, repoPublic, repoArchived} {
		if err := st.CreateRepository(ctx, r); err != nil {
			t.Fatalf("CreateRepository(%s): %v", r.Name, err)
		}
	}

	// Add bob as collaborator on repoPublic so collaborator_count=1
	if err := st.UpsertRepoCollaborator(ctx, &domain.RepoCollaborator{
		RepoID: repoPublic.ID, UserID: bob.ID, Permission: domain.RepoPermissionWrite, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("UpsertRepoCollaborator: %v", err)
	}
	// Release on repoPublic
	if err := st.CreateRelease(ctx, &domain.Release{
		ReleaseID: domain.MustNewID(), RepoID: repoPublic.ID, TagName: "v1.0.0",
		Name: "v1.0.0", CreatedByUserID: alice.ID, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateRelease: %v", err)
	}

	// Tokens on repoSecret (tainted active + expired) and repoPublic (clean active)
	tokSecretTainted := &domain.CapabilityToken{
		ID: domain.MustNewID(), TokenKind: domain.TokenKindAgentCapability, TokenPrefix: domain.TokenPrefixAgentCapability,
		TokenHint: "vsc_sec1", TokenHash: "hash_sec_1_never_leak", OperatorID: alice.ID,
		AgentIdentityID: &agent.ID, RepoID: &repoSecret.ID,
		Scopes: []domain.Scope{domain.ScopeReadRepo}, WritePathGlobs: []string{"**"}, DenyPathGlobs: []string{},
		AllowedBranches: []string{"main"}, EgressPolicy: domain.DefaultEgressPolicy(),
		MaxCostUSD: floatRef(10.0), MaxTokens: int64Ref(100000),
		TaintState: domain.TaintTainted, TaintedAt: &now, TaintReason: strRef("read_untrusted"),
		ExpiresAt: future, CreatedAt: now,
	}
	tokPublicClean := &domain.CapabilityToken{
		ID: domain.MustNewID(), TokenKind: domain.TokenKindAgentCapability, TokenPrefix: domain.TokenPrefixAgentCapability,
		TokenHint: "vsc_pub1", TokenHash: "hash_pub_1_never_leak", OperatorID: alice.ID,
		AgentIdentityID: &agent.ID, RepoID: &repoPublic.ID,
		Scopes: []domain.Scope{domain.ScopeReadRepo, domain.ScopeWriteChanges}, WritePathGlobs: []string{"**"}, DenyPathGlobs: []string{},
		AllowedBranches: []string{"main"}, EgressPolicy: domain.DefaultEgressPolicy(),
		MaxCostUSD: floatRef(5.0), MaxTokens: int64Ref(50000),
		TaintState: domain.TaintClean, ExpiresAt: future, CreatedAt: now,
	}
	tokExpired := &domain.CapabilityToken{
		ID: domain.MustNewID(), TokenKind: domain.TokenKindAgentCapability, TokenPrefix: domain.TokenPrefixAgentCapability,
		TokenHint: "vsc_exp1", TokenHash: "hash_exp_1", OperatorID: alice.ID,
		AgentIdentityID: &agent.ID, RepoID: &repoPublic.ID,
		Scopes: []domain.Scope{domain.ScopeReadRepo}, WritePathGlobs: []string{"**"}, DenyPathGlobs: []string{},
		AllowedBranches: []string{"main"}, EgressPolicy: domain.DefaultEgressPolicy(),
		TaintState: domain.TaintClean, ExpiresAt: past, CreatedAt: past,
	}
	for _, tok := range []*domain.CapabilityToken{tokSecretTainted, tokPublicClean, tokExpired} {
		if err := st.CreateToken(ctx, tok); err != nil {
			t.Fatalf("CreateToken(%s): %v", tok.TokenHint, err)
		}
	}

	// Intents: one plan_pending in secret repo, one plan_approved (Best-of-N) in public repo, one draft in public repo
	intentSecret := &domain.Intent{
		ID: domain.MustNewID(), RepoID: repoSecret.ID, Title: "Classified Vault Rotation",
		SpecMarkdown: "Rotate private keys", OriginKind: domain.IntentOriginWebUI,
		Status: domain.IntentPlanPending, CreatedByUserID: alice.ID, CreatedAt: now, UpdatedAt: now,
	}
	intentPublicDraft := &domain.Intent{
		ID: domain.MustNewID(), RepoID: repoPublic.ID, Title: "SDK Retry Backoff",
		SpecMarkdown: "Add exponential backoff to SDK client", OriginKind: domain.IntentOriginWebUI,
		Status: domain.IntentDraft, CreatedByUserID: alice.ID, CreatedAt: now, UpdatedAt: now,
	}
	intentBestOfN := &domain.Intent{
		ID: domain.MustNewID(), RepoID: repoPublic.ID, Title: "Optimize Parser Throughput",
		SpecMarkdown: "Speed up lexical parser by 2x", OriginKind: domain.IntentOriginWebUI,
		Status: domain.IntentPlanApproved, CreatedByUserID: alice.ID,
		PlanApprovedByUserID: &alice.ID, PlanApprovedAt: &now, CreatedAt: now, UpdatedAt: now,
	}
	for _, in := range []*domain.Intent{intentSecret, intentPublicDraft, intentBestOfN} {
		if err := st.CreateIntent(ctx, in); err != nil {
			t.Fatalf("CreateIntent(%s): %v", in.Title, err)
		}
	}

	// Stacks:
	// - Secret stack on repoSecret
	// - Candidate A (selected, rank 1, passing verify + DSSE + approved) on intentBestOfN
	// - Candidate B (not selected, rank 2, failed verify + SARIF error + changes_requested) on intentBestOfN
	stackSecret := &domain.ChangeStack{
		ID: domain.MustNewID(), RepoID: repoSecret.ID, IntentID: &intentSecret.ID,
		Title: "Vault secret stack", TargetBranch: "main", BaseCommitSHA: "0000001",
		Status: domain.StackOpen, SourceKind: domain.StackSourceMCP, OperatorID: alice.ID,
		IsSelected: true, CreatedAt: now, UpdatedAt: now,
	}
	stackCandA := &domain.ChangeStack{
		ID: domain.MustNewID(), RepoID: repoPublic.ID, IntentID: &intentBestOfN.ID,
		Title: "Candidate A SIMD Parser", TargetBranch: "main", BaseCommitSHA: "0000002",
		Status: domain.StackOpen, SourceKind: domain.StackSourceMCP, OperatorID: alice.ID,
		AgentIdentityID: &agent.ID, IsSelected: true, Rank: intRef(1), CreatedAt: now, UpdatedAt: now,
	}
	stackCandB := &domain.ChangeStack{
		ID: domain.MustNewID(), RepoID: repoPublic.ID, IntentID: &intentBestOfN.ID,
		Title: "Candidate B Regex Parser", TargetBranch: "main", BaseCommitSHA: "0000002",
		Status: domain.StackOpen, SourceKind: domain.StackSourceMCP, OperatorID: alice.ID,
		AgentIdentityID: &agent.ID, IsSelected: false, Rank: intRef(2), CreatedAt: now, UpdatedAt: now,
	}
	for _, cs := range []*domain.ChangeStack{stackSecret, stackCandA, stackCandB} {
		if err := st.CreateStack(ctx, cs); err != nil {
			t.Fatalf("CreateStack(%s): %v", cs.Title, err)
		}
	}

	// Changes + revisions + reviews + verifications + agent runs
	chA := &domain.Change{
		ID: domain.MustNewID(), RepoID: repoPublic.ID, StackID: stackCandA.ID,
		JJChangeID: "kkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkm", Position: 1, Title: "Implement zero-alloc tokenizer",
		CurrentRevisionNo: 1, CurrentCommitSHA: "aaaa1111", CurrentTreeSHA: "tree_a1",
		ConflictState: domain.ConflictClean, ConflictPaths: []string{}, ReviewState: domain.ReviewApproved,
		LatestVerificationStatus: domain.VerificationPassed, OperatorID: alice.ID, AgentIdentityID: &agent.ID,
		Additions: 120, Deletions: 30, FilesChanged: 3, CreatedAt: now, UpdatedAt: now,
	}
	chB := &domain.Change{
		ID: domain.MustNewID(), RepoID: repoPublic.ID, StackID: stackCandB.ID,
		JJChangeID: "kkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkn", Position: 1, Title: "Fallback regex scanner",
		CurrentRevisionNo: 1, CurrentCommitSHA: "bbbb1111", CurrentTreeSHA: "tree_b1",
		ConflictState: domain.ConflictConflicted, ConflictPaths: []string{"parser.go"}, ReviewState: domain.ReviewChangesRequested,
		LatestVerificationStatus: domain.VerificationFailed, OperatorID: alice.ID, AgentIdentityID: &agent.ID,
		TaintedOrigin: true, Additions: 45, Deletions: 10, FilesChanged: 1, CreatedAt: now, UpdatedAt: now,
	}
	for _, ch := range []*domain.Change{chA, chB} {
		if err := st.CreateChange(ctx, ch); err != nil {
			t.Fatalf("CreateChange(%s): %v", ch.Title, err)
		}
	}

	revA := &domain.ChangeRevision{
		ID: domain.MustNewID(), RepoID: repoPublic.ID, ChangeID: chA.ID, RevisionNo: 1,
		CommitSHA: "aaaa1111", TreeSHA: "tree_a1", ParentCommitSHAs: []string{"0000002"},
		OperatorID: alice.ID, ChangeSource: domain.ChangeSourceMCP, ConflictState: domain.ConflictClean,
		TouchedPaths: []string{"parser.go"}, ProvenanceJSON: "{}", CreatedAt: now,
	}
	revB := &domain.ChangeRevision{
		ID: domain.MustNewID(), RepoID: repoPublic.ID, ChangeID: chB.ID, RevisionNo: 1,
		CommitSHA: "bbbb1111", TreeSHA: "tree_b1", ParentCommitSHAs: []string{"0000002"},
		OperatorID: alice.ID, ChangeSource: domain.ChangeSourceMCP, ConflictState: domain.ConflictConflicted,
		TouchedPaths: []string{"parser.go"}, ProvenanceJSON: "{}", CreatedAt: now,
	}
	for _, rv := range []*domain.ChangeRevision{revA, revB} {
		if err := st.CreateChangeRevision(ctx, rv); err != nil {
			t.Fatalf("CreateChangeRevision: %v", err)
		}
	}

	// Reviews on chA (approved) and chB (changes_requested)
	if err := st.SubmitReviewDecision(ctx, &domain.ReviewDecision{
		ID: domain.MustNewID(), RepoID: repoPublic.ID, ChangeID: chA.ID, ChangeRevisionID: revA.ID,
		ReviewerUserID: bob.ID, Decision: domain.ReviewDecisionApproved, ApprovedTreeSHA: "tree_a1",
		CreatedAt: now, UpdatedAt: now,
	}, domain.ReviewApproved); err != nil {
		t.Fatalf("SubmitReviewDecision A: %v", err)
	}
	if err := st.SubmitReviewDecision(ctx, &domain.ReviewDecision{
		ID: domain.MustNewID(), RepoID: repoPublic.ID, ChangeID: chB.ID, ChangeRevisionID: revB.ID,
		ReviewerUserID: bob.ID, Decision: domain.ReviewDecisionChangesRequested, ApprovedTreeSHA: "tree_b1",
		CreatedAt: now, UpdatedAt: now,
	}, domain.ReviewChangesRequested); err != nil {
		t.Fatalf("SubmitReviewDecision B: %v", err)
	}

	// Verification bundles for chA (passed + DSSE + 92.5% coverage + 1 warning) and chB (failed + 2 errors)
	if err := st.CreateVerificationBundle(ctx, &domain.VerificationBundle{
		ID: domain.MustNewID(), RepoID: repoPublic.ID, StackID: stackCandA.ID, ChangeID: chA.ID,
		ChangeRevisionID: revA.ID, IntentID: &intentBestOfN.ID, CommitSHA: "aaaa1111", TreeSHA: "tree_a1",
		RunnerKind: domain.RunnerRootlessContainer, Status: domain.VerificationPassed,
		NetworkPolicy: domain.NetworkPolicyNone, Command: []string{"go", "test", "./..."},
		TestsTotal: 20, TestsPassed: 20, TestsFailed: 0, CoverageDeltaPct: floatRef(4.2),
		FlakyTests: []string{}, SASTSummaryJSON: "{}", Artifacts: []domain.VerificationArtifact{},
		AttestationFormat:     domain.AttestationInTotoDSSEV1,
		AttestationBlobSHA256: strRef(strings.Repeat("a", 64)),
		Diagnostics: []domain.DiagnosticAnnotation{
			{Path: "parser.go", StartLine: 12, Severity: domain.DiagnosticSeverityWarning, Message: "minor lint"},
		},
		CoverageReport: &domain.CoverageReport{
			Format: "cobertura", TotalLines: 200, CoveredLines: 185, LineRatePct: 92.5, DeltaPct: floatRef(4.2),
		},
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateVerificationBundle A: %v", err)
	}
	if err := st.CreateVerificationBundle(ctx, &domain.VerificationBundle{
		ID: domain.MustNewID(), RepoID: repoPublic.ID, StackID: stackCandB.ID, ChangeID: chB.ID,
		ChangeRevisionID: revB.ID, IntentID: &intentBestOfN.ID, CommitSHA: "bbbb1111", TreeSHA: "tree_b1",
		RunnerKind: domain.RunnerRootlessContainer, Status: domain.VerificationFailed,
		NetworkPolicy: domain.NetworkPolicyNone, Command: []string{"go", "test", "./..."},
		TestsTotal: 20, TestsPassed: 17, TestsFailed: 3, CoverageDeltaPct: floatRef(-1.5),
		FlakyTests: []string{}, SASTSummaryJSON: "{}", Artifacts: []domain.VerificationArtifact{},
		AttestationFormat: domain.AttestationNone,
		Diagnostics: []domain.DiagnosticAnnotation{
			{Path: "parser.go", StartLine: 5, Severity: domain.DiagnosticSeverityError, Message: "nil deref"},
			{Path: "parser.go", StartLine: 9, Severity: domain.DiagnosticSeverityError, Message: "race"},
		},
		CoverageReport: &domain.CoverageReport{
			Format: "cobertura", TotalLines: 100, CoveredLines: 70, LineRatePct: 70.0, DeltaPct: floatRef(-1.5),
		},
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateVerificationBundle B: %v", err)
	}

	// Agent runs: 1 on secret repo, 1 on candA, 1 on candB
	for _, run := range []*domain.AgentRun{
		{
			ID: domain.MustNewID(), RepoID: repoSecret.ID, IntentID: &intentSecret.ID, StackID: &stackSecret.ID,
			OperatorID: alice.ID, AgentIdentityID: agent.ID, CapabilityTokenID: &tokSecretTainted.ID,
			GenAIProvider: "google", GenAIRequestModel: "gemini-4-neon", Status: domain.AgentRunCompleted,
			InputTokens: 5000, OutputTokens: 1000, CostUSD: 0.75, DurationMS: 4200,
			TrajectoryFormat: domain.TrajectoryRawText, AgentTraceJSON: "{}", StartedAt: now, CreatedAt: now, UpdatedAt: now,
		},
		{
			ID: domain.MustNewID(), RepoID: repoPublic.ID, IntentID: &intentBestOfN.ID, StackID: &stackCandA.ID, ChangeID: &chA.ID,
			OperatorID: alice.ID, AgentIdentityID: agent.ID, CapabilityTokenID: &tokPublicClean.ID,
			GenAIProvider: "google", GenAIRequestModel: "gemini-4-neon", Status: domain.AgentRunCompleted,
			InputTokens: 3000, OutputTokens: 1500, CostUSD: 0.42, DurationMS: 2100,
			TrajectoryFormat: domain.TrajectoryRawText, AgentTraceJSON: "{}", StartedAt: now, CreatedAt: now, UpdatedAt: now,
		},
		{
			ID: domain.MustNewID(), RepoID: repoPublic.ID, IntentID: &intentBestOfN.ID, StackID: &stackCandB.ID, ChangeID: &chB.ID,
			OperatorID: alice.ID, AgentIdentityID: agent.ID, CapabilityTokenID: &tokPublicClean.ID,
			GenAIProvider: "google", GenAIRequestModel: "gemini-2.5-pro", Status: domain.AgentRunFailed,
			InputTokens: 8000, OutputTokens: 2000, CostUSD: 1.25, DurationMS: 5400,
			TrajectoryFormat: domain.TrajectoryRawText, AgentTraceJSON: "{}", StartedAt: now, CreatedAt: now, UpdatedAt: now,
		},
	} {
		if err := st.CreateAgentRun(ctx, run); err != nil {
			t.Fatalf("CreateAgentRun: %v", err)
		}
	}

	// Audit events: one on secret repo, one on public repo
	if err := st.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID: domain.MustNewID(), RepoID: &repoSecret.ID, ActorUserID: &alice.ID,
		EventType: "secret.touched", Severity: domain.AuditSeverityInfo, ResourceType: "repo",
		Outcome: domain.AuditOutcomeSucceeded, MetadataJSON: "{}", CreatedAt: now,
	}); err != nil {
		t.Fatalf("AppendAuditEvent secret: %v", err)
	}
	if err := st.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID: domain.MustNewID(), RepoID: &repoPublic.ID, ActorUserID: &alice.ID,
		EventType: "public.touched", Severity: domain.AuditSeverityInfo, ResourceType: "repo",
		Outcome: domain.AuditOutcomeSucceeded, MetadataJSON: "{}", CreatedAt: now,
	}); err != nil {
		t.Fatalf("AppendAuditEvent public: %v", err)
	}

	// --- 1. ListRepositoriesWithSummary RBAC, filters, sort, counts ---
	bobRepos, err := st.ListRepositoriesWithSummary(ctx, domain.RepoListFilter{UserID: bob.ID, IsAdmin: false, Sort: "stacks"})
	if err != nil {
		t.Fatalf("ListRepositoriesWithSummary(bob): %v", err)
	}
	if len(bobRepos) != 2 {
		t.Fatalf("bob should see 2 repos (public + internal), got %d: %+v", len(bobRepos), bobRepos)
	}
	if bobRepos[0].ID != repoPublic.ID || bobRepos[0].OpenStacksCount != 2 || bobRepos[0].PendingIntentsCount != 1 ||
		bobRepos[0].ActiveTokensCount != 1 || bobRepos[0].TaintedTokensCount != 0 || bobRepos[0].ReleasesCount != 1 ||
		bobRepos[0].CollaboratorCount != 1 || bobRepos[0].OwnerUsername != "alice" {
		t.Fatalf("unexpected repoPublic summary: %+v", bobRepos[0])
	}

	// Filter archived=false + org=acme for alice
	aliceOrgRepos, err := st.ListRepositoriesWithSummary(ctx, domain.RepoListFilter{
		UserID: alice.ID, OrgSlug: "acme", Archived: boolRef(false),
	})
	if err != nil {
		t.Fatalf("ListRepositoriesWithSummary(alice, org=acme): %v", err)
	}
	if len(aliceOrgRepos) != 1 || aliceOrgRepos[0].ID != repoOrg.ID || aliceOrgRepos[0].OrgSlug != "acme" || aliceOrgRepos[0].OrgDisplayName != "Acme Systems" {
		t.Fatalf("unexpected alice org repos: %+v", aliceOrgRepos)
	}

	// --- 2. Global Search RBAC ---
	bobStacks, err := st.SearchStacksAccessible(ctx, bob.ID, false, "Vault", 20)
	if err != nil || len(bobStacks) != 0 {
		t.Fatalf("bob must not find private stack 'Vault', got %d err=%v", len(bobStacks), err)
	}
	bobStacksHit, err := st.SearchStacksAccessible(ctx, bob.ID, false, "tokenizer", 20)
	if err != nil || len(bobStacksHit) != 1 || bobStacksHit[0].RepoSlug != "alice/public-sdk" || bobStacksHit[0].ChangeCount != 1 {
		t.Fatalf("expected bob to match stack by change title, got %+v err=%v", bobStacksHit, err)
	}

	bobIntentsSecret, err := st.SearchIntentsAccessible(ctx, bob.ID, false, "Classified", 20)
	if err != nil || len(bobIntentsSecret) != 0 {
		t.Fatalf("bob must not find private intent, got %+v err=%v", bobIntentsSecret, err)
	}
	bobIntentsPub, err := st.SearchIntentsAccessible(ctx, bob.ID, false, "backoff", 20)
	if err != nil || len(bobIntentsPub) != 1 || bobIntentsPub[0].RepoSlug != "alice/public-sdk" {
		t.Fatalf("expected bob to match public intent, got %+v err=%v", bobIntentsPub, err)
	}

	// Org search & summary
	bobOrgs, err := st.SearchOrganizations(ctx, bob.ID, false, "acme", 10)
	if err != nil || len(bobOrgs) != 0 {
		t.Fatalf("non-member bob must see 0 orgs, got %+v err=%v", bobOrgs, err)
	}
	aliceOrgs, err := st.ListOrganizationsSummary(ctx, alice.ID, false)
	if err != nil || len(aliceOrgs) != 1 || aliceOrgs[0].MemberCount != 1 || aliceOrgs[0].TeamCount != 1 || aliceOrgs[0].RepoCount != 1 || aliceOrgs[0].MyRole != domain.OrgRoleOwner {
		t.Fatalf("unexpected alice org summary: %+v err=%v", aliceOrgs, err)
	}
	orgBySlug, err := st.GetOrganizationSummaryBySlug(ctx, "acme", alice.ID, false)
	if err != nil || orgBySlug.OrgID != orgAcme.OrgID || orgBySlug.RepoCount != 1 {
		t.Fatalf("GetOrganizationSummaryBySlug: %+v err=%v", orgBySlug, err)
	}

	// Users search + profile views
	usersActive, err := st.SearchUsers(ctx, "", "", "active", 50)
	if err != nil || len(usersActive) != 3 {
		t.Fatalf("expected 3 active users, got %d err=%v", len(usersActive), err)
	}
	usersDisabled, err := st.SearchUsers(ctx, "dave", "viewer", "disabled", 50)
	if err != nil || len(usersDisabled) != 1 || usersDisabled[0].Status != "disabled" {
		t.Fatalf("expected 1 disabled viewer dave, got %+v err=%v", usersDisabled, err)
	}
	aliceLookup, err := st.GetUserByUsernameOrID(ctx, "alice")
	if err != nil || aliceLookup.ID != alice.ID {
		t.Fatalf("GetUserByUsernameOrID(alice): %+v err=%v", aliceLookup, err)
	}
	aliceMemberships, err := st.ListOrganizationMembershipsForUser(ctx, alice.ID)
	if err != nil || len(aliceMemberships) != 1 || aliceMemberships[0].Slug != "acme" {
		t.Fatalf("ListOrganizationMembershipsForUser: %+v err=%v", aliceMemberships, err)
	}
	aliceTeams, err := st.ListTeamMembershipsForUser(ctx, alice.ID)
	if err != nil || len(aliceTeams) != 1 || aliceTeams[0].OrgSlug != "acme" || aliceTeams[0].Slug != "core" {
		t.Fatalf("ListTeamMembershipsForUser: %+v err=%v", aliceTeams, err)
	}
	// Verify ssh_key_count for alice
	aliceSearch, err := st.SearchUsers(ctx, "alice", "", "", 10)
	if err != nil || len(aliceSearch) != 1 || aliceSearch[0].SSHKeyCount != 2 || aliceSearch[0].OwnedReposCount != 4 || aliceSearch[0].OrgCount != 1 {
		t.Fatalf("unexpected alice SearchUsers counts: %+v err=%v", aliceSearch, err)
	}

	// --- 3. Repo runs & verifications ---
	pubRuns, err := st.ListRepoAgentRuns(ctx, repoPublic.ID, 50)
	if err != nil || len(pubRuns) != 2 {
		t.Fatalf("ListRepoAgentRuns(public): got %d err=%v", len(pubRuns), err)
	}
	pubBundles, err := st.ListRepoVerificationBundles(ctx, repoPublic.ID, 50)
	if err != nil || len(pubBundles) != 2 {
		t.Fatalf("ListRepoVerificationBundles(public): got %d err=%v", len(pubBundles), err)
	}

	// --- 4. Mission Control RBAC ---
	bobMetrics, err := st.GetMissionControlMetrics(ctx, bob.ID, false)
	if err != nil {
		t.Fatalf("GetMissionControlMetrics(bob): %v", err)
	}
	if bobMetrics.TotalRepos != 2 || bobMetrics.TotalOrgs != 0 || bobMetrics.ActiveVSCTokens != 1 || bobMetrics.TaintedTokens != 0 ||
		bobMetrics.PendingHITL1 != 0 || bobMetrics.PendingHITL2 != 2 || bobMetrics.Runs24h != 2 || bobMetrics.Tokens24h != 14500 ||
		bobMetrics.VerificationsPassed24h != 1 || bobMetrics.VerificationsFailed24h != 1 {
		t.Fatalf("unexpected bob mission control metrics (private leak?): %+v", bobMetrics)
	}

	adminMetrics, err := st.GetMissionControlMetrics(ctx, admin.ID, true)
	if err != nil {
		t.Fatalf("GetMissionControlMetrics(admin): %v", err)
	}
	if adminMetrics.TotalRepos != 4 || adminMetrics.TotalOrgs != 1 || adminMetrics.ActiveVSCTokens != 2 || adminMetrics.TaintedTokens != 1 ||
		adminMetrics.PendingHITL1 != 1 || adminMetrics.PendingHITL2 != 3 || adminMetrics.Runs24h != 3 {
		t.Fatalf("unexpected admin mission control metrics: %+v", adminMetrics)
	}

	bobMissionTokens, err := st.ListActiveCapabilityTokensAccessible(ctx, bob.ID, false, 20)
	if err != nil || len(bobMissionTokens) != 1 || bobMissionTokens[0].ID != tokPublicClean.ID || bobMissionTokens[0].UsedTokens != 14500 {
		t.Fatalf("unexpected bob mission tokens: %+v err=%v", bobMissionTokens, err)
	}
	bobMissionAudits, err := st.ListRecentAuditEventsAccessible(ctx, bob.ID, false, 20)
	if err != nil || len(bobMissionAudits) != 1 || bobMissionAudits[0].EventType != "public.touched" {
		t.Fatalf("bob must not see secret repo audits, got %+v err=%v", bobMissionAudits, err)
	}

	// --- 5. Best-of-N CompareIntentStacks ---
	cands, err := st.CompareIntentStacks(ctx, repoPublic.ID, intentBestOfN.ID)
	if err != nil {
		t.Fatalf("CompareIntentStacks: %v", err)
	}
	if len(cands) != 2 {
		t.Fatalf("expected 2 Best-of-N candidates, got %d", len(cands))
	}
	// Candidate A is selected / rank 1 -> first
	cA := cands[0]
	if cA.Stack.ID != stackCandA.ID || !cA.Stack.IsSelected || cA.ChangeCount != 1 ||
		cA.TotalAdditions != 120 || cA.TotalDeletions != 30 || cA.HasConflicts || cA.Tainted ||
		cA.ReviewsApproved != 1 || cA.ReviewsChangesRequested != 0 ||
		cA.VerifyStatus != domain.VerificationPassed || cA.TestsPassed != 20 || cA.TestsFailed != 0 ||
		cA.CoverageLineRate == nil || *cA.CoverageLineRate != 92.5 ||
		cA.CoverageDelta == nil || *cA.CoverageDelta != 4.2 ||
		cA.SARIFErrors != 0 || cA.SARIFWarnings != 1 || !cA.DSSEVerified ||
		cA.TotalTokens != 4500 || cA.DurationMS != 2100 || len(cA.AgentModels) != 1 || cA.AgentModels[0] != "gemini-4-neon" {
		t.Fatalf("unexpected candidate A metrics: %+v", cA)
	}
	cB := cands[1]
	if cB.Stack.ID != stackCandB.ID || cB.Stack.IsSelected || !cB.HasConflicts || !cB.Tainted ||
		cB.ReviewsApproved != 0 || cB.ReviewsChangesRequested != 1 ||
		cB.VerifyStatus != domain.VerificationFailed || cB.TestsPassed != 17 || cB.TestsFailed != 3 ||
		cB.SARIFErrors != 2 || cB.SARIFWarnings != 0 || cB.DSSEVerified ||
		cB.TotalTokens != 10000 || len(cB.AgentModels) != 1 || cB.AgentModels[0] != "gemini-2.5-pro" {
		t.Fatalf("unexpected candidate B metrics: %+v", cB)
	}
}
