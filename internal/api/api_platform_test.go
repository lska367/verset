package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/lska367/verset/internal/api"
	"github.com/lska367/verset/internal/domain"
)

func TestPlatformEndpoints_SearchMissionControlProfilesOrgsRunsAndBestOfN(t *testing.T) {
	h := newFullHarness(t, fullHarnessOpts{})
	ctx := context.Background()
	now := domain.NowUTC()

	// Add SSH key to alice so ssh_key_count = 1
	st, _, _, rawKey := h.do(http.MethodPost, "/api/v1/me/ssh-keys", h.ownerPAT, nil, nil, map[string]any{
		"title":      "alice-key",
		"public_key": generateTestSSHKey(t),
	})
	if st != http.StatusCreated {
		t.Fatalf("POST /me/ssh-keys (%d): %s", st, string(rawKey))
	}

	// 1. Create org 'acme' as alice + team 'platform'
	st, _, _, rawOrg := h.do(http.MethodPost, "/api/v1/orgs", h.ownerPAT, nil, nil, map[string]any{
		"slug":         "acme",
		"display_name": "Acme Corp",
		"description":  "Core org",
	})
	if st != http.StatusCreated {
		t.Fatalf("POST /orgs (%d): %s", st, string(rawOrg))
	}
	var orgAcme domain.Organization
	_ = json.Unmarshal(rawOrg, &orgAcme)

	st, _, _, rawTeam := h.do(http.MethodPost, "/api/v1/orgs/acme/teams", h.ownerPAT, nil, nil, map[string]any{
		"slug": "platform",
		"name": "Platform Engineering",
	})
	if st != http.StatusCreated {
		t.Fatalf("POST /orgs/acme/teams (%d): %s", st, string(rawTeam))
	}
	var teamPlat domain.Team
	_ = json.Unmarshal(rawTeam, &teamPlat)
	st, _, _, _ = h.do(http.MethodPut, "/api/v1/orgs/acme/teams/platform/members/"+h.ownerUser.ID, h.ownerPAT, nil, nil, map[string]any{
		"role": "maintainer",
	})
	if st != http.StatusOK {
		t.Fatalf("PUT team member (%d)", st)
	}

	// Non-member bob cannot create a repo under org_slug "acme"
	st, _, _, _ = h.do(http.MethodPost, "/api/v1/repositories", h.memberPAT, nil, nil, map[string]any{
		"org_slug":   "acme",
		"name":       "unauthorized-repo",
		"visibility": "private",
	})
	if st != http.StatusForbidden {
		t.Fatalf("bob POST /repositories with org_slug=acme got %d, want 403", st)
	}

	// Alice creates org-owned repo via org_slug: "acme" -> acme/payments (private)
	st, _, _, rawOrgRepo := h.do(http.MethodPost, "/api/v1/repositories", h.ownerPAT, nil, nil, map[string]any{
		"org_slug":    "acme",
		"name":        "payments",
		"description": "Acme billing microservice",
		"visibility":  "private",
	})
	if st != http.StatusCreated {
		t.Fatalf("POST /repositories org_slug=acme (%d): %s", st, string(rawOrgRepo))
	}
	var repoPayments domain.Repository
	_ = json.Unmarshal(rawOrgRepo, &repoPayments)
	if repoPayments.OwnerSlug != "acme" || repoPayments.OrgID == nil || *repoPayments.OrgID != orgAcme.OrgID {
		t.Fatalf("expected org-owned repo acme/payments, got owner_slug=%q org_id=%v", repoPayments.OwnerSlug, repoPayments.OrgID)
	}

	// Create alice/secret-core (private, read_deny_path_globs: ["secrets/**"]) and alice/open-sdk (public, read_deny_path_globs: [".env*"])
	repoSecret := h.createRepo("secret-core", domain.VisibilityPrivate, map[string]any{
		"read_deny_path_globs": []string{"secrets/**"},
	})
	repoPublic := h.createRepo("open-sdk", domain.VisibilityPublic, map[string]any{
		"read_deny_path_globs": []string{".env*"},
	})

	// Seed real Git files into both repos for cross-repo lexical code search
	seedUpstreamFiles(t, h, repoSecret, map[string]string{
		"main.go":         "package main\nconst PRIVATE_CANARY_TOKEN = \"vault-only\"\n",
		"secrets/key.txt": "DENY_SECRET_LEAK=top-secret-password\n",
	})
	seedUpstreamFiles(t, h, repoPublic, map[string]string{
		"sdk.go":     "package sdk\nfunc PUBLIC_SDK_SYMBOL() string { return \"hello\" }\n",
		".env.local": "ENV_SECRET_LEAK=should-never-appear-in-search\n",
	})

	// Mint vsc_ tokens: 1 tainted on secret-core, 1 clean on open-sdk
	st, _, _, rawTokSec := h.do(http.MethodPost, "/api/v1/repositories/alice/secret-core/tokens", h.ownerPAT, nil, nil, map[string]any{
		"agent_identity_id": h.agent.ID,
		"scopes":            []string{"read:repo", "write:changes", "write:telemetry"},
		"ttl_seconds":       3600,
	})
	if st != http.StatusCreated {
		t.Fatalf("mint secret vsc_ (%d): %s", st, string(rawTokSec))
	}
	var tokSecResp struct {
		TokenID        string `json:"token_id"`
		PlaintextToken string `json:"plaintext_token"`
	}
	_ = json.Unmarshal(rawTokSec, &tokSecResp)
	if err := h.store.MarkTokenTainted(ctx, tokSecResp.TokenID, domain.TaintTainted, "read_untrusted:issue", now); err != nil {
		t.Fatalf("MarkTokenTainted: %v", err)
	}

	st, _, _, rawTokPub := h.do(http.MethodPost, "/api/v1/repositories/alice/open-sdk/tokens", h.ownerPAT, nil, nil, map[string]any{
		"agent_identity_id": h.agent.ID,
		"scopes":            []string{"read:repo", "write:changes", "write:telemetry"},
		"ttl_seconds":       3600,
	})
	if st != http.StatusCreated {
		t.Fatalf("mint public vsc_ (%d): %s", st, string(rawTokPub))
	}
	var tokPubResp struct {
		TokenID        string `json:"token_id"`
		PlaintextToken string `json:"plaintext_token"`
	}
	_ = json.Unmarshal(rawTokPub, &tokPubResp)

	// Intents: plan_pending in secret-core; draft + plan_approved (Best-of-N) in open-sdk
	secretIntent := &domain.Intent{
		ID: domain.MustNewID(), RepoID: repoSecret.ID, Title: "Secret Vault Audit",
		SpecMarkdown: "Classified private spec", OriginKind: domain.IntentOriginWebUI,
		Status: domain.IntentPlanPending, CreatedByUserID: h.ownerUser.ID, CreatedAt: now, UpdatedAt: now,
	}
	pubDraftIntent := &domain.Intent{
		ID: domain.MustNewID(), RepoID: repoPublic.ID, Title: "SDK Logging Hook",
		SpecMarkdown: "Add structured logger hook", OriginKind: domain.IntentOriginWebUI,
		Status: domain.IntentDraft, CreatedByUserID: h.ownerUser.ID, CreatedAt: now, UpdatedAt: now,
	}
	pubBestOfNIntent := &domain.Intent{
		ID: domain.MustNewID(), RepoID: repoPublic.ID, Title: "Parallel Streaming Client",
		SpecMarkdown: "Compare two streaming implementations", OriginKind: domain.IntentOriginWebUI,
		Status: domain.IntentPlanApproved, CreatedByUserID: h.ownerUser.ID,
		PlanApprovedByUserID: &h.ownerUser.ID, PlanApprovedAt: &now, CreatedAt: now, UpdatedAt: now,
	}
	for _, in := range []*domain.Intent{secretIntent, pubDraftIntent, pubBestOfNIntent} {
		if err := h.store.CreateIntent(ctx, in); err != nil {
			t.Fatalf("CreateIntent(%s): %v", in.Title, err)
		}
	}

	// Stacks: secret stack + Candidate A (DSSE signed passed) + Candidate B (failed + SARIF errors)
	secretStack := &domain.ChangeStack{
		ID: domain.MustNewID(), RepoID: repoSecret.ID, IntentID: &secretIntent.ID,
		Title: "Classified Stack Alpha", TargetBranch: "main", BaseCommitSHA: "1111111",
		Status: domain.StackOpen, SourceKind: domain.StackSourceMCP, OperatorID: h.ownerUser.ID,
		IsSelected: true, CreatedAt: now, UpdatedAt: now,
	}
	rank1, rank2 := 1, 2
	candAStack := &domain.ChangeStack{
		ID: domain.MustNewID(), RepoID: repoPublic.ID, IntentID: &pubBestOfNIntent.ID,
		Title: "Candidate A ZeroCopy Stream", TargetBranch: "main", BaseCommitSHA: "2222222",
		Status: domain.StackOpen, SourceKind: domain.StackSourceMCP, OperatorID: h.ownerUser.ID,
		AgentIdentityID: &h.agent.ID, IsSelected: true, Rank: &rank1, CreatedAt: now, UpdatedAt: now,
	}
	candBStack := &domain.ChangeStack{
		ID: domain.MustNewID(), RepoID: repoPublic.ID, IntentID: &pubBestOfNIntent.ID,
		Title: "Candidate B Buffered Stream", TargetBranch: "main", BaseCommitSHA: "2222222",
		Status: domain.StackOpen, SourceKind: domain.StackSourceMCP, OperatorID: h.ownerUser.ID,
		AgentIdentityID: &h.agent.ID, IsSelected: false, Rank: &rank2, CreatedAt: now, UpdatedAt: now,
	}
	for _, cs := range []*domain.ChangeStack{secretStack, candAStack, candBStack} {
		if err := h.store.CreateStack(ctx, cs); err != nil {
			t.Fatalf("CreateStack(%s): %v", cs.Title, err)
		}
	}

	chA := &domain.Change{
		ID: domain.MustNewID(), RepoID: repoPublic.ID, StackID: candAStack.ID,
		JJChangeID: "mmmmmmmmmmmmmmmmmmmmmmmmmmmmmmma", Position: 1, Title: "ZeroCopy reader",
		CurrentRevisionNo: 1, CurrentCommitSHA: "cccc1111", CurrentTreeSHA: "tree_ca1",
		ConflictState: domain.ConflictClean, ConflictPaths: []string{}, ReviewState: domain.ReviewApproved,
		LatestVerificationStatus: domain.VerificationPassed, OperatorID: h.ownerUser.ID, AgentIdentityID: &h.agent.ID,
		Additions: 88, Deletions: 12, FilesChanged: 2, CreatedAt: now, UpdatedAt: now,
	}
	// Replace trailing 'a' with valid reverse-hex char 'k'
	chA.JJChangeID = "mmmmmmmmmmmmmmmmmmmmmmmmmmmmmmmk"
	chB := &domain.Change{
		ID: domain.MustNewID(), RepoID: repoPublic.ID, StackID: candBStack.ID,
		JJChangeID: "nnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnk", Position: 1, Title: "Buffered reader",
		CurrentRevisionNo: 1, CurrentCommitSHA: "dddd1111", CurrentTreeSHA: "tree_cb1",
		ConflictState: domain.ConflictClean, ConflictPaths: []string{}, ReviewState: domain.ReviewChangesRequested,
		LatestVerificationStatus: domain.VerificationFailed, OperatorID: h.ownerUser.ID, AgentIdentityID: &h.agent.ID,
		TaintedOrigin: true, Additions: 140, Deletions: 50, FilesChanged: 4, CreatedAt: now, UpdatedAt: now,
	}
	for _, ch := range []*domain.Change{chA, chB} {
		if err := h.store.CreateChange(ctx, ch); err != nil {
			t.Fatalf("CreateChange: %v", err)
		}
	}
	revA := &domain.ChangeRevision{
		ID: domain.MustNewID(), RepoID: repoPublic.ID, ChangeID: chA.ID, RevisionNo: 1,
		CommitSHA: "cccc1111", TreeSHA: "tree_ca1", ParentCommitSHAs: []string{"2222222"},
		OperatorID: h.ownerUser.ID, ChangeSource: domain.ChangeSourceMCP, ConflictState: domain.ConflictClean,
		TouchedPaths: []string{"sdk.go"}, ProvenanceJSON: "{}", CreatedAt: now,
	}
	revB := &domain.ChangeRevision{
		ID: domain.MustNewID(), RepoID: repoPublic.ID, ChangeID: chB.ID, RevisionNo: 1,
		CommitSHA: "dddd1111", TreeSHA: "tree_cb1", ParentCommitSHAs: []string{"2222222"},
		OperatorID: h.ownerUser.ID, ChangeSource: domain.ChangeSourceMCP, ConflictState: domain.ConflictClean,
		TouchedPaths: []string{"sdk.go"}, ProvenanceJSON: "{}", CreatedAt: now,
	}
	for _, rv := range []*domain.ChangeRevision{revA, revB} {
		if err := h.store.CreateChangeRevision(ctx, rv); err != nil {
			t.Fatalf("CreateChangeRevision: %v", err)
		}
	}

	// Reviews on chA and chB
	if err := h.store.SubmitReviewDecision(ctx, &domain.ReviewDecision{
		ID: domain.MustNewID(), RepoID: repoPublic.ID, ChangeID: chA.ID, ChangeRevisionID: revA.ID,
		ReviewerUserID: h.memberUser.ID, Decision: domain.ReviewDecisionApproved, ApprovedTreeSHA: "tree_ca1",
		CreatedAt: now, UpdatedAt: now,
	}, domain.ReviewApproved); err != nil {
		t.Fatalf("SubmitReviewDecision A: %v", err)
	}
	if err := h.store.SubmitReviewDecision(ctx, &domain.ReviewDecision{
		ID: domain.MustNewID(), RepoID: repoPublic.ID, ChangeID: chB.ID, ChangeRevisionID: revB.ID,
		ReviewerUserID: h.memberUser.ID, Decision: domain.ReviewDecisionChangesRequested, ApprovedTreeSHA: "tree_cb1",
		CreatedAt: now, UpdatedAt: now,
	}, domain.ReviewChangesRequested); err != nil {
		t.Fatalf("SubmitReviewDecision B: %v", err)
	}

	// Sign a real Ed25519 in-toto DSSE attestation blob for Candidate A!
	deltaA := 3.5
	bundleA := &domain.VerificationBundle{
		ID: domain.MustNewID(), RepoID: repoPublic.ID, StackID: candAStack.ID, ChangeID: chA.ID,
		ChangeRevisionID: revA.ID, IntentID: &pubBestOfNIntent.ID, CommitSHA: "cccc1111", TreeSHA: "tree_ca1",
		RunnerKind: domain.RunnerRootlessContainer, Status: domain.VerificationPassed,
		NetworkPolicy: domain.NetworkPolicyNone, Command: []string{"go", "test", "./..."},
		TestsTotal: 15, TestsPassed: 15, TestsFailed: 0, CoverageDeltaPct: &deltaA,
		FlakyTests: []string{}, SASTSummaryJSON: "{}", Artifacts: []domain.VerificationArtifact{},
		AttestationFormat: domain.AttestationInTotoDSSEV1,
		Diagnostics: []domain.DiagnosticAnnotation{
			{Path: "sdk.go", StartLine: 10, Severity: domain.DiagnosticSeverityWarning, Message: "exported comment"},
		},
		CoverageReport: &domain.CoverageReport{
			Format: "cobertura", TotalLines: 100, CoveredLines: 91, LineRatePct: 91.0, DeltaPct: &deltaA,
		},
		CreatedAt: now, UpdatedAt: now,
	}
	envBytes, err := h.signer.SignVerificationBundle(repoPublic, bundleA, chA.JJChangeID, chA.CurrentTreeSHA)
	if err != nil {
		t.Fatalf("SignVerificationBundle: %v", err)
	}
	attSHA, _, err := h.blobs.PutBlob(ctx, strings.NewReader(string(envBytes)))
	if err != nil {
		t.Fatalf("PutBlob attestation: %v", err)
	}
	bundleA.AttestationBlobSHA256 = &attSHA
	if err := h.store.CreateVerificationBundle(ctx, bundleA); err != nil {
		t.Fatalf("CreateVerificationBundle A: %v", err)
	}

	deltaB := -2.0
	bundleB := &domain.VerificationBundle{
		ID: domain.MustNewID(), RepoID: repoPublic.ID, StackID: candBStack.ID, ChangeID: chB.ID,
		ChangeRevisionID: revB.ID, IntentID: &pubBestOfNIntent.ID, CommitSHA: "dddd1111", TreeSHA: "tree_cb1",
		RunnerKind: domain.RunnerRootlessContainer, Status: domain.VerificationFailed,
		NetworkPolicy: domain.NetworkPolicyNone, Command: []string{"go", "test", "./..."},
		TestsTotal: 15, TestsPassed: 12, TestsFailed: 3, CoverageDeltaPct: &deltaB,
		FlakyTests: []string{}, SASTSummaryJSON: "{}", Artifacts: []domain.VerificationArtifact{},
		AttestationFormat: domain.AttestationNone,
		Diagnostics: []domain.DiagnosticAnnotation{
			{Path: "sdk.go", StartLine: 2, Severity: domain.DiagnosticSeverityError, Message: "panic"},
			{Path: "sdk.go", StartLine: 4, Severity: domain.DiagnosticSeverityError, Message: "leak"},
		},
		CoverageReport: &domain.CoverageReport{
			Format: "cobertura", TotalLines: 100, CoveredLines: 64, LineRatePct: 64.0, DeltaPct: &deltaB,
		},
		CreatedAt: now, UpdatedAt: now,
	}
	if err := h.store.CreateVerificationBundle(ctx, bundleB); err != nil {
		t.Fatalf("CreateVerificationBundle B: %v", err)
	}

	// Agent runs on secret-core and open-sdk (Cand A & Cand B)
	for _, run := range []*domain.AgentRun{
		{
			ID: domain.MustNewID(), RepoID: repoSecret.ID, IntentID: &secretIntent.ID, StackID: &secretStack.ID,
			OperatorID: h.ownerUser.ID, AgentIdentityID: h.agent.ID, CapabilityTokenID: &tokSecResp.TokenID,
			GenAIProvider: "google", GenAIRequestModel: "gemini-4-neon", Status: domain.AgentRunCompleted,
			InputTokens: 2000, OutputTokens: 500, CostUSD: 0.30, DurationMS: 1200,
			TrajectoryFormat: domain.TrajectoryRawText, AgentTraceJSON: "{}", StartedAt: now, CreatedAt: now, UpdatedAt: now,
		},
		{
			ID: domain.MustNewID(), RepoID: repoPublic.ID, IntentID: &pubBestOfNIntent.ID, StackID: &candAStack.ID, ChangeID: &chA.ID,
			OperatorID: h.ownerUser.ID, AgentIdentityID: h.agent.ID, CapabilityTokenID: &tokPubResp.TokenID,
			GenAIProvider: "google", GenAIRequestModel: "gemini-4-neon", Status: domain.AgentRunCompleted,
			InputTokens: 4000, OutputTokens: 1000, CostUSD: 0.55, DurationMS: 1800,
			TrajectoryFormat: domain.TrajectoryRawText, AgentTraceJSON: "{}", StartedAt: now, CreatedAt: now, UpdatedAt: now,
		},
		{
			ID: domain.MustNewID(), RepoID: repoPublic.ID, IntentID: &pubBestOfNIntent.ID, StackID: &candBStack.ID, ChangeID: &chB.ID,
			OperatorID: h.ownerUser.ID, AgentIdentityID: h.agent.ID, CapabilityTokenID: &tokPubResp.TokenID,
			GenAIProvider: "google", GenAIRequestModel: "gemini-2.5-pro", Status: domain.AgentRunFailed,
			InputTokens: 9000, OutputTokens: 2000, CostUSD: 1.40, DurationMS: 4900,
			TrajectoryFormat: domain.TrajectoryRawText, AgentTraceJSON: "{}", StartedAt: now, CreatedAt: now, UpdatedAt: now,
		},
	} {
		if err := h.store.CreateAgentRun(ctx, run); err != nil {
			t.Fatalf("CreateAgentRun: %v", err)
		}
	}

	// =========================================================================
	// Test A: Enhanced GET /api/v1/repositories (filters, sort, summary counts, RBAC)
	// =========================================================================
	st, _, _, rawReposBob := h.do(http.MethodGet, "/api/v1/repositories?sort=stacks", h.memberPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("bob GET /repositories (%d): %s", st, string(rawReposBob))
	}
	var reposBob struct {
		Items        []domain.RepositorySummary `json:"items"`
		Repositories []domain.RepositorySummary `json:"repositories"`
	}
	_ = json.Unmarshal(rawReposBob, &reposBob)
	if len(reposBob.Items) != 1 || len(reposBob.Repositories) != 1 || reposBob.Items[0].ID != repoPublic.ID {
		t.Fatalf("bob must only see open-sdk (no private leak), got items=%d repos=%d body=%s",
			len(reposBob.Items), len(reposBob.Repositories), string(rawReposBob))
	}
	if reposBob.Items[0].OwnerUsername != "alice" || reposBob.Items[0].OpenStacksCount != 2 ||
		reposBob.Items[0].PendingIntentsCount != 1 || reposBob.Items[0].ActiveTokensCount != 1 {
		t.Fatalf("unexpected open-sdk summary fields: %+v", reposBob.Items[0])
	}

	// Alice filters by org=acme
	st, _, _, rawReposOrg := h.do(http.MethodGet, "/api/v1/repositories?org=acme&visibility=private", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("alice GET /repositories?org=acme (%d): %s", st, string(rawReposOrg))
	}
	var reposOrg struct {
		Repositories []domain.RepositorySummary `json:"repositories"`
	}
	_ = json.Unmarshal(rawReposOrg, &reposOrg)
	if len(reposOrg.Repositories) != 1 || reposOrg.Repositories[0].ID != repoPayments.ID || reposOrg.Repositories[0].OrgSlug != "acme" {
		t.Fatalf("expected acme/payments, got %+v", reposOrg.Repositories)
	}

	// =========================================================================
	// Test B: Unified Global Search GET /api/v1/search (RBAC + ReadDenyPathGlobs)
	// =========================================================================
	// 1. Bob must NOT find private code, stacks, or intents from secret-core
	st, _, _, rawSearchPriv := h.do(http.MethodGet, "/api/v1/search?q=PRIVATE_CANARY_TOKEN&type=all", h.memberPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("bob GET /search private code (%d): %s", st, string(rawSearchPriv))
	}
	var searchPriv api.GlobalSearchResponse
	_ = json.Unmarshal(rawSearchPriv, &searchPriv)
	if searchPriv.Counts.Code != 0 || searchPriv.Counts.Repos != 0 || len(searchPriv.Code) != 0 {
		t.Fatalf("RBAC LEAK: bob matched private code: %+v", searchPriv)
	}

	// 2. Bob must NOT match private stack or intent ("Classified")
	st, _, _, rawSearchClass := h.do(http.MethodGet, "/api/v1/search?q=Classified&type=all", h.memberPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("bob GET /search Classified (%d): %s", st, string(rawSearchClass))
	}
	var searchClass api.GlobalSearchResponse
	_ = json.Unmarshal(rawSearchClass, &searchClass)
	if searchClass.Counts.Stacks != 0 || searchClass.Counts.Intents != 0 {
		t.Fatalf("RBAC LEAK: bob matched private stack/intent: %+v", searchClass)
	}

	// 3. ReadDenyPathGlobs enforced even for owner (alice) and public repo (bob)!
	st, _, _, rawDenySec := h.do(http.MethodGet, "/api/v1/search?q=DENY_SECRET_LEAK&type=code", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("alice GET /search deny glob (%d): %s", st, string(rawDenySec))
	}
	var denySec api.GlobalSearchResponse
	_ = json.Unmarshal(rawDenySec, &denySec)
	if denySec.Counts.Code != 0 {
		t.Fatalf("ReadDenyPathGlobs LEAK on secrets/**: %+v", denySec.Code)
	}

	st, _, _, rawDenyPub := h.do(http.MethodGet, "/api/v1/search?q=ENV_SECRET_LEAK&type=code", h.memberPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("bob GET /search .env deny glob (%d): %s", st, string(rawDenyPub))
	}
	var denyPub api.GlobalSearchResponse
	_ = json.Unmarshal(rawDenyPub, &denyPub)
	if denyPub.Counts.Code != 0 {
		t.Fatalf("ReadDenyPathGlobs LEAK on .env*: %+v", denyPub.Code)
	}

	// 4. Bob finds PUBLIC_SDK_SYMBOL in alice/open-sdk
	st, _, _, rawSearchPub := h.do(http.MethodGet, "/api/v1/search?q=PUBLIC_SDK_SYMBOL&type=code", h.memberPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("bob GET /search PUBLIC_SDK_SYMBOL (%d): %s", st, string(rawSearchPub))
	}
	var searchPub api.GlobalSearchResponse
	_ = json.Unmarshal(rawSearchPub, &searchPub)
	if searchPub.Counts.Code != 1 || searchPub.Code[0].RepoSlug != "alice/open-sdk" ||
		searchPub.Code[0].Path != "sdk.go" || searchPub.Code[0].LineNumber != 2 || searchPub.Code[0].Ref != "main" {
		t.Fatalf("unexpected public code search result: %+v", searchPub)
	}

	// 5. Agent vsc_ token bound to open-sdk cannot search secret-core or enumerate users/orgs
	st, _, _, rawSearchAg := h.do(http.MethodGet, "/api/v1/search?q=alice&type=all", tokPubResp.PlaintextToken, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("vsc_ GET /search (%d): %s", st, string(rawSearchAg))
	}
	var searchAg api.GlobalSearchResponse
	_ = json.Unmarshal(rawSearchAg, &searchAg)
	if searchAg.Counts.Users != 0 || searchAg.Counts.Orgs != 0 || len(searchAg.Repositories) != 1 || searchAg.Repositories[0].ID != repoPublic.ID {
		t.Fatalf("vsc_ search leaked beyond bound repo: %+v", searchAg)
	}

	// =========================================================================
	// Test C: Coding Agent Mission Control GET /api/v1/mission-control
	// =========================================================================
	// Agent vsc_ is rejected (Human-Only)
	st, _, _, _ = h.do(http.MethodGet, "/api/v1/mission-control", tokPubResp.PlaintextToken, nil, nil, nil)
	if st != http.StatusForbidden {
		t.Fatalf("vsc_ GET /mission-control got %d, want 403", st)
	}

	// Bob only sees open-sdk data — NEVER secret-core tainted token, intents, stacks, runs, or audits
	st, _, _, rawMCBob := h.do(http.MethodGet, "/api/v1/mission-control", h.memberPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("bob GET /mission-control (%d): %s", st, string(rawMCBob))
	}
	if strings.Contains(string(rawMCBob), "secret-core") || strings.Contains(string(rawMCBob), "token_hash") || strings.Contains(string(rawMCBob), "Classified") {
		t.Fatalf("RBAC/SECRET LEAK in bob mission-control response: %s", string(rawMCBob))
	}
	var mcBob api.MissionControlResponse
	_ = json.Unmarshal(rawMCBob, &mcBob)
	if mcBob.Summary == nil || mcBob.Summary.TotalRepos != 1 || mcBob.Summary.TaintedTokens != 0 ||
		mcBob.Summary.ActiveVSCTokens != 1 || mcBob.Summary.PendingHITL1 != 0 || mcBob.Summary.PendingHITL2 != 2 ||
		mcBob.Summary.Runs24h != 2 || mcBob.Summary.VerificationsPassed24h != 1 || mcBob.Summary.VerificationsFailed24h != 1 {
		t.Fatalf("unexpected bob mission-control summary: %+v", mcBob.Summary)
	}

	// Alice sees all 3 repos + tainted token + pending HITL-1 plan intent
	st, _, _, rawMCAlice := h.do(http.MethodGet, "/api/v1/mission-control", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("alice GET /mission-control (%d): %s", st, string(rawMCAlice))
	}
	var mcAlice api.MissionControlResponse
	_ = json.Unmarshal(rawMCAlice, &mcAlice)
	if mcAlice.Summary == nil || mcAlice.Summary.TotalRepos != 3 || mcAlice.Summary.TotalOrgs != 1 ||
		mcAlice.Summary.TaintedTokens != 1 || mcAlice.Summary.ActiveVSCTokens != 2 || mcAlice.Summary.PendingHITL1 != 1 {
		t.Fatalf("unexpected alice mission-control summary: %+v", mcAlice.Summary)
	}

	// =========================================================================
	// Test D: Org & People Directory Enrichments + Profile RBAC
	// =========================================================================
	st, _, _, rawOrgs := h.do(http.MethodGet, "/api/v1/orgs?q=ac", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("alice GET /orgs?q=ac (%d): %s", st, string(rawOrgs))
	}
	var orgPage api.PageResponse[domain.OrganizationSummary]
	_ = json.Unmarshal(rawOrgs, &orgPage)
	if len(orgPage.Items) != 1 || orgPage.Items[0].MemberCount != 1 || orgPage.Items[0].TeamCount != 1 ||
		orgPage.Items[0].RepoCount != 1 || orgPage.Items[0].MyRole != domain.OrgRoleOwner {
		t.Fatalf("unexpected org summary list: %+v", orgPage.Items)
	}

	// GET /api/v1/orgs/acme/repositories: alice succeeds, non-member bob gets 403
	st, _, _, rawOrgRepos := h.do(http.MethodGet, "/api/v1/orgs/acme/repositories", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("alice GET /orgs/acme/repositories (%d): %s", st, string(rawOrgRepos))
	}
	var orgReposResp struct {
		Items []domain.RepositorySummary `json:"items"`
	}
	_ = json.Unmarshal(rawOrgRepos, &orgReposResp)
	if len(orgReposResp.Items) != 1 || orgReposResp.Items[0].ID != repoPayments.ID {
		t.Fatalf("unexpected org repositories: %+v", orgReposResp.Items)
	}
	st, _, _, _ = h.do(http.MethodGet, "/api/v1/orgs/acme/repositories", h.memberPAT, nil, nil, nil)
	if st != http.StatusForbidden {
		t.Fatalf("bob GET /orgs/acme/repositories got %d, want 403", st)
	}

	// GET /api/v1/users?q=&role=member&status=active: non-admin bob browses directory WITHOUT alice's email
	st, _, _, rawUsersBob := h.do(http.MethodGet, "/api/v1/users?role=member&status=active", h.memberPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("bob GET /users (%d): %s", st, string(rawUsersBob))
	}
	if strings.Contains(string(rawUsersBob), "alice@verset.dev") || strings.Contains(string(rawUsersBob), "password_hash") {
		t.Fatalf("non-admin GET /users leaked other user's email or password_hash: %s", string(rawUsersBob))
	}
	var usersBob api.PageResponse[domain.UserSummary]
	_ = json.Unmarshal(rawUsersBob, &usersBob)
	if len(usersBob.Items) != 2 {
		t.Fatalf("expected 2 active members in directory, got %+v", usersBob.Items)
	}
	var foundAlice, foundBob bool
	for _, u := range usersBob.Items {
		if u.Username == "alice" {
			foundAlice = true
			if u.Email != "" || u.SSHKeyCount != 1 || u.OrgCount != 1 {
				t.Fatalf("unexpected alice directory entry for bob: %+v", u)
			}
		}
		if u.Username == "bob" {
			foundBob = true
			if u.Email != "bob@verset.dev" {
				t.Fatalf("expected bob's own email to be visible: %+v", u)
			}
		}
	}
	if !foundAlice || !foundBob {
		t.Fatalf("missing alice or bob in directory: %+v", usersBob.Items)
	}

	// GET /api/v1/users/alice/profile: bob sees ONLY open-sdk (no private repos, no email!)
	st, _, _, rawProfBob := h.do(http.MethodGet, "/api/v1/users/alice/profile", h.memberPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("bob GET /users/alice/profile (%d): %s", st, string(rawProfBob))
	}
	if strings.Contains(string(rawProfBob), "secret-core") || strings.Contains(string(rawProfBob), "payments") || strings.Contains(string(rawProfBob), "alice@verset.dev") {
		t.Fatalf("RBAC/PRIVACY LEAK on bob GET /users/alice/profile: %s", string(rawProfBob))
	}
	var profBob api.UserProfileResponse
	_ = json.Unmarshal(rawProfBob, &profBob)
	if profBob.User.Username != "alice" || profBob.SSHKeyCount != 1 || len(profBob.Repositories) != 1 || profBob.Repositories[0].ID != repoPublic.ID ||
		len(profBob.Organizations) != 1 || len(profBob.Teams) != 1 {
		t.Fatalf("unexpected bob view of alice profile: %+v", profBob)
	}

	// Alice inspecting her own profile by UUID sees her email AND all 3 repos
	st, _, _, rawProfSelf := h.do(http.MethodGet, "/api/v1/users/"+h.ownerUser.ID+"/profile", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("alice GET /users/{id}/profile (%d): %s", st, string(rawProfSelf))
	}
	var profSelf api.UserProfileResponse
	_ = json.Unmarshal(rawProfSelf, &profSelf)
	if profSelf.User.Email != "alice@verset.dev" || len(profSelf.Repositories) != 3 {
		t.Fatalf("unexpected self profile: email=%q repos=%d", profSelf.User.Email, len(profSelf.Repositories))
	}

	// =========================================================================
	// Test E: Repo Runs, Verifications & Best-of-N Stack Comparison
	// =========================================================================
	st, _, _, rawRuns := h.do(http.MethodGet, "/api/v1/repositories/alice/open-sdk/runs?limit=50", h.memberPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("GET /runs (%d): %s", st, string(rawRuns))
	}
	var runsPage api.PageResponse[domain.AgentRun]
	_ = json.Unmarshal(rawRuns, &runsPage)
	if len(runsPage.Items) != 2 {
		t.Fatalf("expected 2 repo runs, got %d", len(runsPage.Items))
	}
	// Private repo RBAC on /runs
	st, _, _, _ = h.do(http.MethodGet, "/api/v1/repositories/alice/secret-core/runs?limit=50", h.memberPAT, nil, nil, nil)
	if st != http.StatusForbidden {
		t.Fatalf("bob GET private /runs got %d, want 403", st)
	}

	// Repo-wide /verifications?limit=50 returns parsed diagnostics, coverage_report, attestation_format
	st, _, _, rawVerifs := h.do(http.MethodGet, "/api/v1/repositories/alice/open-sdk/verifications?limit=50", h.memberPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("GET /verifications (%d): %s", st, string(rawVerifs))
	}
	var verifPage api.PageResponse[api.BundleResponse]
	_ = json.Unmarshal(rawVerifs, &verifPage)
	if len(verifPage.Items) != 2 {
		t.Fatalf("expected 2 verification bundles, got %d", len(verifPage.Items))
	}
	var sawParsedCov, sawParsedDiag bool
	for _, vb := range verifPage.Items {
		if vb.CoverageReport != nil && vb.CoverageReport.LineRatePct == 91.0 && vb.AttestationFormat == domain.AttestationInTotoDSSEV1 {
			sawParsedCov = true
		}
		if len(vb.Diagnostics) == 2 {
			sawParsedDiag = true
		}
	}
	if !sawParsedCov || !sawParsedDiag {
		t.Fatalf("expected parsed coverage_report & diagnostics in /verifications: %+v", verifPage.Items)
	}
	// Private repo RBAC on /verifications
	st, _, _, _ = h.do(http.MethodGet, "/api/v1/repositories/alice/secret-core/verifications?limit=50", h.memberPAT, nil, nil, nil)
	if st != http.StatusForbidden {
		t.Fatalf("bob GET private /verifications got %d, want 403", st)
	}

	// Best-of-N Compare Stacks
	st, _, _, rawCmp := h.do(http.MethodGet, "/api/v1/repositories/alice/open-sdk/intents/"+pubBestOfNIntent.ID+"/compare-stacks", h.memberPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("GET /compare-stacks (%d): %s", st, string(rawCmp))
	}
	var cmpResp struct {
		Intent     domain.Intent             `json:"intent"`
		Candidates []domain.BestOfNCandidate `json:"candidates"`
	}
	_ = json.Unmarshal(rawCmp, &cmpResp)
	if cmpResp.Intent.ID != pubBestOfNIntent.ID || len(cmpResp.Candidates) != 2 {
		t.Fatalf("unexpected compare-stacks response: %+v", cmpResp)
	}
	cA, cB := cmpResp.Candidates[0], cmpResp.Candidates[1]
	if cA.Stack.ID != candAStack.ID || !cA.DSSEVerified || cA.VerifyStatus != domain.VerificationPassed ||
		cA.TestsPassed != 15 || cA.SARIFWarnings != 1 || cA.SARIFErrors != 0 ||
		cA.CoverageLineRate == nil || *cA.CoverageLineRate != 91.0 ||
		cA.CoverageDelta == nil || *cA.CoverageDelta != 3.5 ||
		cA.ReviewsApproved != 1 || cA.TotalTokens != 5000 || len(cA.AgentModels) != 1 || cA.AgentModels[0] != "gemini-4-neon" {
		t.Fatalf("unexpected Best-of-N candidate A: %+v", cA)
	}
	if cB.Stack.ID != candBStack.ID || cB.DSSEVerified || cB.VerifyStatus != domain.VerificationFailed ||
		cB.TestsFailed != 3 || cB.SARIFErrors != 2 || !cB.Tainted ||
		cB.ReviewsChangesRequested != 1 || cB.TotalTokens != 11000 {
		t.Fatalf("unexpected Best-of-N candidate B: %+v", cB)
	}

	// Private repo RBAC on /compare-stacks
	st, _, _, _ = h.do(http.MethodGet, "/api/v1/repositories/alice/secret-core/intents/"+secretIntent.ID+"/compare-stacks", h.memberPAT, nil, nil, nil)
	if st != http.StatusForbidden {
		t.Fatalf("bob GET private /compare-stacks got %d, want 403", st)
	}

	// =========================================================================
	// Test F: OpenAPI Spec advertises all new endpoints
	// =========================================================================
	st, _, _, rawSpec := h.do(http.MethodGet, "/api/v1/openapi.json", "", nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("GET /openapi.json (%d)", st)
	}
	specStr := string(rawSpec)
	for _, wantPath := range []string{
		`"/api/v1/search"`,
		`"/api/v1/mission-control"`,
		`"/api/v1/orgs/{org}/repositories"`,
		`"/api/v1/users/{user_id}/profile"`,
		`"/api/v1/repositories/{owner}/{repo}/runs"`,
		`"/api/v1/repositories/{owner}/{repo}/intents/{intent_id}/compare-stacks"`,
	} {
		if !strings.Contains(specStr, wantPath) {
			t.Errorf("openapi.json missing expected path %s", wantPath)
		}
	}
}

func TestPlatformEndpoints_ValidationAndTamperedDSSE(t *testing.T) {
	h := newFullHarness(t, fullHarnessOpts{})
	ctx := context.Background()
	now := domain.NowUTC()

	// Invalid query parameters return 400 BAD_REQUEST
	badURLs := []string{
		"/api/v1/repositories?visibility=bogus",
		"/api/v1/repositories?sort=bogus",
		"/api/v1/repositories?archived=maybe",
		"/api/v1/repositories?offset=-1",
		"/api/v1/search?q=foo&type=bogus",
		"/api/v1/search?q=foo&visibility=bogus",
		"/api/v1/search?q=foo&limit=0",
		"/api/v1/mission-control?limit=0",
		"/api/v1/users?role=superadmin",
		"/api/v1/users?status=unknown",
	}
	for _, u := range badURLs {
		st, _, _, raw := h.do(http.MethodGet, u, h.ownerPAT, nil, nil, nil)
		if st != http.StatusBadRequest {
			t.Errorf("GET %s got %d (%s), want 400", u, st, string(raw))
		}
	}

	// Empty query on /search returns 200 with empty arrays
	st, _, _, rawEmpty := h.do(http.MethodGet, "/api/v1/search?q=", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("GET /search?q= got %d: %s", st, string(rawEmpty))
	}
	var emptyResp api.GlobalSearchResponse
	_ = json.Unmarshal(rawEmpty, &emptyResp)
	if emptyResp.Counts.Repos != 0 || emptyResp.Repositories == nil || emptyResp.Code == nil || emptyResp.Users == nil {
		t.Fatalf("expected initialized empty arrays on empty search, got %+v", emptyResp)
	}

	// Missing user profile returns 404
	st, _, _, _ = h.do(http.MethodGet, "/api/v1/users/does-not-exist/profile", h.ownerPAT, nil, nil, nil)
	if st != http.StatusNotFound {
		t.Fatalf("GET missing user profile got %d, want 404", st)
	}

	// Tampered DSSE envelope must report dsse_verified=false in compare-stacks
	repo := h.createRepo("dsse-check", domain.VisibilityPublic, nil)
	in := &domain.Intent{
		ID: domain.MustNewID(), RepoID: repo.ID, Title: "DSSE Integrity Check",
		OriginKind: domain.IntentOriginWebUI, Status: domain.IntentPlanApproved,
		CreatedByUserID: h.ownerUser.ID, PlanApprovedByUserID: &h.ownerUser.ID, PlanApprovedAt: &now,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := h.store.CreateIntent(ctx, in); err != nil {
		t.Fatalf("CreateIntent: %v", err)
	}
	stack := &domain.ChangeStack{
		ID: domain.MustNewID(), RepoID: repo.ID, IntentID: &in.ID, Title: "Tampered Stack",
		TargetBranch: "main", BaseCommitSHA: "0000001", Status: domain.StackOpen,
		SourceKind: domain.StackSourceMCP, OperatorID: h.ownerUser.ID, IsSelected: true,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := h.store.CreateStack(ctx, stack); err != nil {
		t.Fatalf("CreateStack: %v", err)
	}
	ch := &domain.Change{
		ID: domain.MustNewID(), RepoID: repo.ID, StackID: stack.ID,
		JJChangeID: "zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzk", Position: 1, Title: "Tampered Change",
		CurrentRevisionNo: 1, CurrentCommitSHA: "1234567", CurrentTreeSHA: "tree_tamp",
		ConflictState: domain.ConflictClean, ConflictPaths: []string{}, ReviewState: domain.ReviewPending,
		LatestVerificationStatus: domain.VerificationPassed, OperatorID: h.ownerUser.ID,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := h.store.CreateChange(ctx, ch); err != nil {
		t.Fatalf("CreateChange: %v", err)
	}
	rev := &domain.ChangeRevision{
		ID: domain.MustNewID(), RepoID: repo.ID, ChangeID: ch.ID, RevisionNo: 1,
		CommitSHA: "1234567", TreeSHA: "tree_tamp", ParentCommitSHAs: []string{"0000001"},
		OperatorID: h.ownerUser.ID, ChangeSource: domain.ChangeSourceMCP, ConflictState: domain.ConflictClean,
		TouchedPaths: []string{"a.go"}, ProvenanceJSON: "{}", CreatedAt: now,
	}
	if err := h.store.CreateChangeRevision(ctx, rev); err != nil {
		t.Fatalf("CreateChangeRevision: %v", err)
	}
	tamperedSHA, _, err := h.blobs.PutBlob(ctx, strings.NewReader(`{"payloadType":"application/vnd.in-toto+json","payload":"e30=","signatures":[{"keyid":"fake","sig":"AAAA"}]}`))
	if err != nil {
		t.Fatalf("PutBlob tampered: %v", err)
	}
	if err := h.store.CreateVerificationBundle(ctx, &domain.VerificationBundle{
		ID: domain.MustNewID(), RepoID: repo.ID, StackID: stack.ID, ChangeID: ch.ID,
		ChangeRevisionID: rev.ID, IntentID: &in.ID, CommitSHA: "1234567", TreeSHA: "tree_tamp",
		RunnerKind: domain.RunnerRootlessContainer, Status: domain.VerificationPassed,
		NetworkPolicy: domain.NetworkPolicyNone, Command: []string{"go", "test"},
		FlakyTests: []string{}, SASTSummaryJSON: "{}", Artifacts: []domain.VerificationArtifact{},
		AttestationFormat: domain.AttestationInTotoDSSEV1, AttestationBlobSHA256: &tamperedSHA,
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateVerificationBundle: %v", err)
	}

	st, _, _, rawCmp := h.do(http.MethodGet, "/api/v1/repositories/alice/dsse-check/intents/"+in.ID+"/compare-stacks", h.ownerPAT, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("compare-stacks tampered (%d): %s", st, string(rawCmp))
	}
	var cmp struct {
		Candidates []domain.BestOfNCandidate `json:"candidates"`
	}
	_ = json.Unmarshal(rawCmp, &cmp)
	if len(cmp.Candidates) != 1 || cmp.Candidates[0].DSSEVerified {
		t.Fatalf("tampered DSSE envelope must yield dsse_verified=false, got %+v", cmp.Candidates)
	}
}
