package sqlite_test

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/store/sqlite"
)

func TestUsersAdminAndSessions(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)
	fx := seedFixtures(t, st)
	ts := domain.NowUTC()

	// Create a third user to exercise ListUsers pagination, password/SSH updates, and DeleteUser.
	charlie := &domain.User{
		ID:                domain.MustNewID(),
		Username:          "charlie",
		Email:             "charlie@verset.dev",
		DisplayName:       "Charlie",
		Role:              domain.UserRoleViewer,
		IsActive:          true,
		SSHPublicKeysJSON: "[]",
		CreatedAt:         ts,
		UpdatedAt:         ts,
	}
	if err := st.CreateUser(ctx, charlie); err != nil {
		t.Fatalf("CreateUser(charlie): %v", err)
	}

	page1, nextCur, err := st.ListUsers(ctx, "", 2)
	if err != nil || len(page1) != 2 || nextCur == "" {
		t.Fatalf("ListUsers(page1) = (len=%d, cursor=%q, err=%v)", len(page1), nextCur, err)
	}
	page2, nextCur2, err := st.ListUsers(ctx, nextCur, 2)
	if err != nil || len(page2) != 1 || nextCur2 != "" {
		t.Fatalf("ListUsers(page2) = (len=%d, cursor=%q, err=%v)", len(page2), nextCur2, err)
	}

	pwHash := "$argon2id$v=19$m=65536,t=1,p=4$salt$hash"
	if err := st.UpdateUserPasswordHash(ctx, charlie.ID, &pwHash, domain.NowUTC()); err != nil {
		t.Fatalf("UpdateUserPasswordHash: %v", err)
	}
	keysJSON := `[{"id":"k1","title":"laptop","fingerprint_sha256":"SHA256:charlieFP","public_key":"ssh-ed25519 AAAA"}]`
	if err := st.UpdateUserSSHKeys(ctx, charlie.ID, keysJSON, domain.NowUTC()); err != nil {
		t.Fatalf("UpdateUserSSHKeys: %v", err)
	}
	gotCharlie, err := st.GetUserByUsername(ctx, "charlie")
	if err != nil {
		t.Fatalf("GetUserByUsername(charlie): %v", err)
	}
	if gotCharlie.PasswordHash == nil || *gotCharlie.PasswordHash != pwHash || gotCharlie.SSHPublicKeysJSON != keysJSON {
		t.Fatalf("unexpected charlie after updates: %+v", gotCharlie)
	}

	// Sessions lifecycle: create, lookup by token hash, list, revoke single, revoke all, delete expired.
	s1 := &domain.UserSession{
		SessionID: domain.MustNewID(),
		UserID:    charlie.ID,
		TokenHash: "sess_hash_1",
		CSRFToken: "csrf_1",
		UserAgent: "Mozilla/5.0",
		IPAddr:    "127.0.0.1",
		ExpiresAt: "2030-01-01T00:00:00.000000Z",
		CreatedAt: ts,
	}
	s2 := &domain.UserSession{
		SessionID: domain.MustNewID(),
		UserID:    charlie.ID,
		TokenHash: "sess_hash_2",
		CSRFToken: "csrf_2",
		UserAgent: "curl/8.0",
		IPAddr:    "127.0.0.1",
		ExpiresAt: "2020-01-01T00:00:00.000000Z", // already expired
		CreatedAt: ts,
	}
	sAlice := &domain.UserSession{
		SessionID: domain.MustNewID(),
		UserID:    fx.userAlice.ID,
		TokenHash: "sess_hash_alice",
		CSRFToken: "csrf_a",
		ExpiresAt: "2030-01-01T00:00:00.000000Z",
		CreatedAt: ts,
	}
	for _, s := range []*domain.UserSession{s1, s2, sAlice} {
		if err := st.CreateSession(ctx, s); err != nil {
			t.Fatalf("CreateSession(%s): %v", s.TokenHash, err)
		}
	}

	gotS1, err := st.GetSessionByTokenHash(ctx, "sess_hash_1")
	if err != nil || gotS1.SessionID != s1.SessionID || gotS1.CSRFToken != "csrf_1" {
		t.Fatalf("GetSessionByTokenHash = (%+v, %v)", gotS1, err)
	}
	listC, err := st.ListSessionsByUser(ctx, charlie.ID)
	if err != nil || len(listC) != 2 {
		t.Fatalf("ListSessionsByUser = (len=%d, err=%v)", len(listC), err)
	}

	if err := st.RevokeSession(ctx, s1.SessionID, ts); err != nil {
		t.Fatalf("RevokeSession: %v", err)
	}
	gotS1, _ = st.GetSessionByID(ctx, s1.SessionID)
	if gotS1.RevokedAt == nil || *gotS1.RevokedAt != ts {
		t.Fatalf("expected revoked_at=%q, got %+v", ts, gotS1.RevokedAt)
	}

	if err := st.RevokeAllUserSessions(ctx, charlie.ID, domain.NowUTC()); err != nil {
		t.Fatalf("RevokeAllUserSessions: %v", err)
	}
	gotS2, _ := st.GetSessionByID(ctx, s2.SessionID)
	if gotS2.RevokedAt == nil {
		t.Fatalf("expected s2 revoked after RevokeAllUserSessions")
	}
	gotAliceSess, _ := st.GetSessionByID(ctx, sAlice.SessionID)
	if gotAliceSess.RevokedAt != nil {
		t.Fatalf("RevokeAllUserSessions(charlie) must not affect alice")
	}

	deleted, err := st.DeleteExpiredSessions(ctx, domain.NowUTC())
	if err != nil || deleted != 1 {
		t.Fatalf("DeleteExpiredSessions = (%d, %v), want (1, nil)", deleted, err)
	}
	if _, err := st.GetSessionByID(ctx, s2.SessionID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected expired s2 deleted, got: %v", err)
	}

	// DeleteUser cascades remaining sessions cleanly.
	if err := st.DeleteUser(ctx, charlie.ID); err != nil {
		t.Fatalf("DeleteUser(charlie): %v", err)
	}
	if _, err := st.GetSessionByID(ctx, s1.SessionID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected s1 cascaded on user delete, got: %v", err)
	}
}

func TestOrgsTeamsRepoRBACAndAccessibleRepos(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)
	fx := seedFixtures(t, st)
	ts := domain.NowUTC()

	// Create additional users: charlie (team child member) and dave (outsider).
	charlie := &domain.User{
		ID: domain.MustNewID(), Username: "charlie", Email: "charlie@verset.dev",
		DisplayName: "Charlie", Role: domain.UserRoleMember, IsActive: true,
		SSHPublicKeysJSON: "[]", CreatedAt: ts, UpdatedAt: ts,
	}
	dave := &domain.User{
		ID: domain.MustNewID(), Username: "dave", Email: "dave@verset.dev",
		DisplayName: "Dave", Role: domain.UserRoleMember, IsActive: true,
		SSHPublicKeysJSON: "[]", CreatedAt: ts, UpdatedAt: ts,
	}
	if err := st.CreateUser(ctx, charlie); err != nil {
		t.Fatalf("CreateUser(charlie): %v", err)
	}
	if err := st.CreateUser(ctx, dave); err != nil {
		t.Fatalf("CreateUser(dave): %v", err)
	}

	// Create organization and members.
	org := &domain.Organization{
		OrgID:           domain.MustNewID(),
		Slug:            "acme",
		DisplayName:     "Acme Corp",
		Description:     "Engineering org",
		PolicyJSON:      `{"require_verification":true}`,
		CreatedByUserID: fx.userAlice.ID,
		CreatedAt:       ts,
		UpdatedAt:       ts,
	}
	if err := st.CreateOrganization(ctx, org); err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	gotOrg, err := st.GetOrganizationBySlug(ctx, "acme")
	if err != nil || gotOrg.OrgID != org.OrgID {
		t.Fatalf("GetOrganizationBySlug = (%+v, %v)", gotOrg, err)
	}
	org.DisplayName = "Acme Engineering"
	org.UpdatedAt = domain.NowUTC()
	if err := st.UpdateOrganization(ctx, org); err != nil {
		t.Fatalf("UpdateOrganization: %v", err)
	}
	if err := st.UpsertOrgMember(ctx, &domain.OrgMember{
		OrgID: org.OrgID, UserID: fx.userAlice.ID, Role: domain.OrgRoleOwner, CreatedAt: ts,
	}); err != nil {
		t.Fatalf("UpsertOrgMember(alice): %v", err)
	}
	if err := st.UpsertOrgMember(ctx, &domain.OrgMember{
		OrgID: org.OrgID, UserID: fx.userBob.ID, Role: domain.OrgRoleMember, CreatedAt: ts,
	}); err != nil {
		t.Fatalf("UpsertOrgMember(bob): %v", err)
	}

	// Create parent team -> child team hierarchy.
	parentTeam := &domain.Team{
		TeamID: domain.MustNewID(), OrgID: org.OrgID, Slug: "platform",
		Name: "Platform", CreatedAt: ts, UpdatedAt: ts,
	}
	if err := st.CreateTeam(ctx, parentTeam); err != nil {
		t.Fatalf("CreateTeam(parent): %v", err)
	}
	childTeam := &domain.Team{
		TeamID: domain.MustNewID(), OrgID: org.OrgID, Slug: "platform-storage",
		Name: "Platform Storage", ParentTeamID: &parentTeam.TeamID, CreatedAt: ts, UpdatedAt: ts,
	}
	if err := st.CreateTeam(ctx, childTeam); err != nil {
		t.Fatalf("CreateTeam(child): %v", err)
	}
	if err := st.UpsertTeamMember(ctx, &domain.TeamMember{
		TeamID: childTeam.TeamID, UserID: charlie.ID, Role: domain.TeamRoleMember, CreatedAt: ts,
	}); err != nil {
		t.Fatalf("UpsertTeamMember(charlie): %v", err)
	}

	// Attach fx.repo (private, owned by alice) to org + mirror extended fields.
	fx.repo.OrgID = &org.OrgID
	fx.repo.MirrorProvider = "github"
	fx.repo.MirrorUpstreamTrunkBranch = "main"
	fx.repo.MirrorWebhookSecretRef = "env:GITHUB_WEBHOOK_SECRET"
	fx.repo.MirrorBidirectional = true
	fx.repo.MirrorRemoteAPIBase = "https://api.github.com"
	fx.repo.UpdatedAt = domain.NowUTC()
	if err := st.UpdateRepository(ctx, fx.repo); err != nil {
		t.Fatalf("UpdateRepository(org+mirror): %v", err)
	}
	reloadedRepo, err := st.GetRepositoryByID(ctx, fx.repo.ID)
	if err != nil {
		t.Fatalf("GetRepositoryByID: %v", err)
	}
	if reloadedRepo.OrgID == nil || *reloadedRepo.OrgID != org.OrgID ||
		reloadedRepo.MirrorProvider != "github" ||
		reloadedRepo.MirrorUpstreamTrunkBranch != "main" ||
		reloadedRepo.MirrorWebhookSecretRef != "env:GITHUB_WEBHOOK_SECRET" ||
		!reloadedRepo.MirrorBidirectional ||
		reloadedRepo.MirrorRemoteAPIBase != "https://api.github.com" {
		t.Fatalf("extended repository columns did not round-trip: %+v", reloadedRepo)
	}

	// Grant parentTeam "write" on fx.repo -> charlie (in childTeam) inherits "write"!
	if err := st.UpsertRepoTeamAccess(ctx, &domain.RepoTeamAccess{
		RepoID: fx.repo.ID, TeamID: parentTeam.TeamID, Permission: domain.RepoPermissionWrite,
		CreatedAt: ts, UpdatedAt: ts,
	}); err != nil {
		t.Fatalf("UpsertRepoTeamAccess: %v", err)
	}

	// Verify effective permissions across owner, org member, nested team member, outsider.
	assertPerm := func(userID string, want domain.RepoPermission) {
		t.Helper()
		got, err := st.GetEffectiveRepoPermission(ctx, fx.repo.ID, userID)
		if err != nil {
			t.Fatalf("GetEffectiveRepoPermission(%q): %v", userID, err)
		}
		if got != want {
			t.Fatalf("GetEffectiveRepoPermission(%q) = %q, want %q", userID, got, want)
		}
	}

	assertPerm(fx.userAlice.ID, domain.RepoPermissionAdmin) // repo owner & org owner
	assertPerm(fx.userBob.ID, domain.RepoPermissionRead)    // org member baseline
	assertPerm(charlie.ID, domain.RepoPermissionWrite)      // inherited from parent team
	assertPerm(dave.ID, domain.RepoPermissionNone)          // private repo outsider

	// Elevate bob via direct collaborator to maintain -> max(read, maintain) == maintain.
	if err := st.UpsertRepoCollaborator(ctx, &domain.RepoCollaborator{
		RepoID: fx.repo.ID, UserID: fx.userBob.ID, Permission: domain.RepoPermissionMaintain,
		CreatedAt: ts, UpdatedAt: ts,
	}); err != nil {
		t.Fatalf("UpsertRepoCollaborator(bob): %v", err)
	}
	assertPerm(fx.userBob.ID, domain.RepoPermissionMaintain)

	// Elevate bob to org owner -> max(maintain, admin) == admin.
	if err := st.UpsertOrgMember(ctx, &domain.OrgMember{
		OrgID: org.OrgID, UserID: fx.userBob.ID, Role: domain.OrgRoleOwner, CreatedAt: ts,
	}); err != nil {
		t.Fatalf("UpsertOrgMember(bob owner): %v", err)
	}
	assertPerm(fx.userBob.ID, domain.RepoPermissionAdmin)

	// Add a public repo and verify ListRepositoriesAccessibleByUser for dave, charlie, anonymous, admin.
	pubRepoID := domain.MustNewID()
	pubRepo := &domain.Repository{
		ID: pubRepoID, OwnerID: fx.userAlice.ID, OwnerSlug: fx.userAlice.Username,
		Name: "docs-public", Visibility: domain.VisibilityPublic, DefaultBranch: "main",
		StorageRelPath: filepath.Join("repos", pubRepoID), PolicyJSON: "{}",
		MirrorAuthKind: domain.MirrorAuthNone, MirrorLastStatus: domain.MirrorSyncNever,
		CreatedAt: ts, UpdatedAt: ts,
	}
	if err := st.CreateRepository(ctx, pubRepo); err != nil {
		t.Fatalf("CreateRepository(public): %v", err)
	}

	daveRepos, err := st.ListRepositoriesAccessibleByUser(ctx, dave.ID, false)
	if err != nil || len(daveRepos) != 1 || daveRepos[0].ID != pubRepo.ID {
		t.Fatalf("dave accessible repos unexpected: %+v err=%v", daveRepos, err)
	}
	charlieRepos, err := st.ListRepositoriesAccessibleByUser(ctx, charlie.ID, false)
	if err != nil || len(charlieRepos) != 2 {
		t.Fatalf("charlie accessible repos expected 2 (private via team + public), got %d err=%v", len(charlieRepos), err)
	}
	anonRepos, err := st.ListRepositoriesAccessibleByUser(ctx, "", false)
	if err != nil || len(anonRepos) != 1 || anonRepos[0].ID != pubRepo.ID {
		t.Fatalf("anon accessible repos unexpected: %+v err=%v", anonRepos, err)
	}
	adminRepos, err := st.ListRepositoriesAccessibleByUser(ctx, dave.ID, true)
	if err != nil || len(adminRepos) != 2 {
		t.Fatalf("admin accessible repos expected 2, got %d err=%v", len(adminRepos), err)
	}

	// DeleteRepository removes public repo cleanly.
	if err := st.DeleteRepository(ctx, pubRepo.ID); err != nil {
		t.Fatalf("DeleteRepository: %v", err)
	}
	if _, err := st.GetRepositoryByID(ctx, pubRepo.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected deleted repo ErrNotFound, got: %v", err)
	}

	// Verify DeleteOrganization sets repositories.org_id back to NULL without deleting repo.
	if err := st.DeleteOrganization(ctx, org.OrgID); err != nil {
		t.Fatalf("DeleteOrganization: %v", err)
	}
	afterOrgDel, err := st.GetRepositoryByID(ctx, fx.repo.ID)
	if err != nil || afterOrgDel.OrgID != nil {
		t.Fatalf("expected repo org_id=nil after org delete, got %+v err=%v", afterOrgDel, err)
	}
}

func TestAgentsTokensQuotasStacksReviewsAndVerifications(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)
	fx := seedFixtures(t, st)
	ts := domain.NowUTC()

	// 1. UpdateAgentIdentity.
	pubPEM := "-----BEGIN PUBLIC KEY-----\nTEST\n-----END PUBLIC KEY-----"
	fx.agentCode.DisplayName = "Claude Code v2"
	fx.agentCode.AgentCardJSON = `{"capabilities":["mcp","jj"]}`
	fx.agentCode.PublicKeyPEM = &pubPEM
	fx.agentCode.IsActive = false
	fx.agentCode.UpdatedAt = domain.NowUTC()
	if err := st.UpdateAgentIdentity(ctx, fx.agentCode); err != nil {
		t.Fatalf("UpdateAgentIdentity: %v", err)
	}
	gotAgent, err := st.GetAgentIdentityByID(ctx, fx.agentCode.ID)
	if err != nil || gotAgent.IsActive || gotAgent.DisplayName != "Claude Code v2" || gotAgent.PublicKeyPEM == nil || *gotAgent.PublicKeyPEM != pubPEM {
		t.Fatalf("unexpected updated agent: %+v err=%v", gotAgent, err)
	}

	// 2. ListUserPATs (only human_cli_pat returned, not agent_capability tokens).
	pat := &domain.CapabilityToken{
		ID: domain.MustNewID(), TokenKind: domain.TokenKindHumanCLIPAT,
		TokenPrefix: domain.TokenPrefixHumanCLIPAT, TokenHint: "vsp_abcd...9999",
		TokenHash: "pat_hash_" + domain.MustNewID(), OperatorID: fx.userAlice.ID,
		Scopes: []domain.Scope{domain.ScopeReadRepo, domain.ScopeWriteChanges},
		WritePathGlobs: []string{"**"}, DenyPathGlobs: []string{}, AllowedBranches: []string{},
		EgressPolicy: domain.DefaultEgressPolicy(), MaxConcurrentSandboxes: 2,
		TaintState: domain.TaintClean, ExpiresAt: "2030-01-01T00:00:00.000000Z", CreatedAt: ts,
	}
	if err := st.CreateToken(ctx, pat); err != nil {
		t.Fatalf("CreateToken(pat): %v", err)
	}
	pats, err := st.ListUserPATs(ctx, fx.userAlice.ID)
	if err != nil || len(pats) != 1 || pats[0].ID != pat.ID {
		t.Fatalf("ListUserPATs = (%+v, %v), want only PAT %q", pats, err, pat.ID)
	}

	// 3. SumAgentRunCostForToken.
	for _, cost := range []float64{0.25, 0.75} {
		if err := st.CreateAgentRun(ctx, &domain.AgentRun{
			ID: domain.MustNewID(), RepoID: fx.repo.ID, ChangeID: &fx.change.ID,
			OperatorID: fx.userAlice.ID, AgentIdentityID: fx.agentCode.ID,
			CapabilityTokenID: &fx.tokenAgent.ID, Status: domain.AgentRunCompleted,
			CostUSD: cost, TrajectoryFormat: domain.TrajectoryOTelGenAIJSONL,
			AgentTraceJSON: "{}", StartedAt: ts, CreatedAt: ts, UpdatedAt: ts,
		}); err != nil {
			t.Fatalf("CreateAgentRun: %v", err)
		}
	}
	totalCost, err := st.SumAgentRunCostForToken(ctx, fx.tokenAgent.ID)
	if err != nil || totalCost != 1.0 {
		t.Fatalf("SumAgentRunCostForToken = (%v, %v), want 1.0", totalCost, err)
	}

	// 4. UpdateChangeStackStatus (Close & Reopen) + SelectBestOfNStack + UpdateChangeStackRank.
	if err := st.UpdateChangeStackStatus(ctx, fx.stack.ID, domain.StackClosed, ts); err != nil {
		t.Fatalf("UpdateChangeStackStatus(closed): %v", err)
	}
	closedStack, _ := st.GetStackByID(ctx, fx.stack.ID)
	if closedStack.Status != domain.StackClosed || closedStack.ClosedAt == nil {
		t.Fatalf("expected closed stack with closed_at set, got %+v", closedStack)
	}
	if err := st.UpdateChangeStackStatus(ctx, fx.stack.ID, domain.StackOpen, domain.NowUTC()); err != nil {
		t.Fatalf("UpdateChangeStackStatus(reopen): %v", err)
	}
	reopenedStack, _ := st.GetStackByID(ctx, fx.stack.ID)
	if reopenedStack.Status != domain.StackOpen || reopenedStack.ClosedAt != nil {
		t.Fatalf("expected reopened stack with closed_at=nil, got %+v", reopenedStack)
	}

	sibling := &domain.ChangeStack{
		ID: domain.MustNewID(), RepoID: fx.repo.ID, IntentID: &fx.intent.ID,
		Title: "Candidate #2", TargetBranch: "main", BaseCommitSHA: fx.stack.BaseCommitSHA,
		Status: domain.StackOpen, SourceKind: domain.StackSourceMCP, OperatorID: fx.userAlice.ID,
		IsSelected: false, CreatedAt: ts, UpdatedAt: ts,
	}
	if err := st.CreateStack(ctx, sibling); err != nil {
		t.Fatalf("CreateStack(sibling): %v", err)
	}
	rankOne := 1
	if err := st.SelectBestOfNStack(ctx, fx.repo.ID, fx.intent.ID, sibling.ID, &rankOne); err != nil {
		t.Fatalf("SelectBestOfNStack: %v", err)
	}
	oldStack, _ := st.GetStackByID(ctx, fx.stack.ID)
	newSelected, _ := st.GetStackByID(ctx, sibling.ID)
	if oldStack.IsSelected || !newSelected.IsSelected || newSelected.Rank == nil || *newSelected.Rank != 1 {
		t.Fatalf("SelectBestOfNStack did not flip selection atomically: old=%+v new=%+v", oldStack, newSelected)
	}
	rankTwo := 2
	if err := st.UpdateChangeStackRank(ctx, fx.stack.ID, &rankTwo, domain.NowUTC()); err != nil {
		t.Fatalf("UpdateChangeStackRank: %v", err)
	}
	oldStack, _ = st.GetStackByID(ctx, fx.stack.ID)
	if oldStack.Rank == nil || *oldStack.Rank != 2 {
		t.Fatalf("expected rank=2, got %+v", oldStack.Rank)
	}

	// 5. ReviewComments: suggested_patch, suggestion_applied_rev_id, MarkCommentsOutdatedForChange.
	fpAuth := "internal/auth/token.go"
	fpOther := "internal/other/file.go"
	cTouched := &domain.ReviewComment{
		ID: domain.MustNewID(), RepoID: fx.repo.ID, ChangeID: fx.change.ID,
		ChangeRevisionID: fx.rev.ID, AuthorUserID: fx.userBob.ID, FilePath: &fpAuth,
		BodyMarkdown: "Use constant-time compare", Severity: domain.CommentSeveritySuggestion,
		Status: domain.CommentStatusOpen, SuggestedPatch: "subtle.ConstantTimeCompare(a, b) == 1",
		CreatedAt: ts, UpdatedAt: ts,
	}
	cUntouched := &domain.ReviewComment{
		ID: domain.MustNewID(), RepoID: fx.repo.ID, ChangeID: fx.change.ID,
		ChangeRevisionID: fx.rev.ID, AuthorUserID: fx.userBob.ID, FilePath: &fpOther,
		BodyMarkdown: "Keep open", Severity: domain.CommentSeverityInfo,
		Status: domain.CommentStatusOpen, CreatedAt: ts, UpdatedAt: ts,
	}
	cGeneral := &domain.ReviewComment{
		ID: domain.MustNewID(), RepoID: fx.repo.ID, ChangeID: fx.change.ID,
		ChangeRevisionID: fx.rev.ID, AuthorUserID: fx.userBob.ID,
		BodyMarkdown: "General change-level note", Severity: domain.CommentSeverityInfo,
		Status: domain.CommentStatusOpen, CreatedAt: ts, UpdatedAt: ts,
	}
	for _, c := range []*domain.ReviewComment{cTouched, cUntouched, cGeneral} {
		if err := st.CreateReviewComment(ctx, c); err != nil {
			t.Fatalf("CreateReviewComment: %v", err)
		}
	}
	gotCTouched, err := st.GetReviewCommentByID(ctx, cTouched.ID)
	if err != nil || gotCTouched.SuggestedPatch != cTouched.SuggestedPatch {
		t.Fatalf("SuggestedPatch did not round-trip: %+v err=%v", gotCTouched, err)
	}
	if err := st.UpdateCommentSuggestionApplied(ctx, cTouched.ID, fx.rev.ID); err != nil {
		t.Fatalf("UpdateCommentSuggestionApplied: %v", err)
	}
	gotCTouched, _ = st.GetReviewCommentByID(ctx, cTouched.ID)
	if gotCTouched.SuggestionAppliedRevID != fx.rev.ID {
		t.Fatalf("expected SuggestionAppliedRevID=%q, got %q", fx.rev.ID, gotCTouched.SuggestionAppliedRevID)
	}

	outdatedCount, err := st.MarkCommentsOutdatedForChange(ctx, fx.change.ID, []string{fpAuth})
	if err != nil || outdatedCount != 1 {
		t.Fatalf("MarkCommentsOutdatedForChange = (%d, %v), want (1, nil)", outdatedCount, err)
	}
	gotCTouched, _ = st.GetReviewCommentByID(ctx, cTouched.ID)
	gotCUntouched, _ := st.GetReviewCommentByID(ctx, cUntouched.ID)
	gotCGeneral, _ := st.GetReviewCommentByID(ctx, cGeneral.ID)
	if gotCTouched.Status != domain.CommentStatusOutdated ||
		gotCUntouched.Status != domain.CommentStatusOpen ||
		gotCGeneral.Status != domain.CommentStatusOpen {
		t.Fatalf("unexpected comment statuses: touched=%s untouched=%s general=%s",
			gotCTouched.Status, gotCUntouched.Status, gotCGeneral.Status)
	}

	// 6. VerificationBundles: diagnostics, coverage_report, active counts, attestation lookup.
	delta := 2.5
	vbPending := &domain.VerificationBundle{
		ID: domain.MustNewID(), RepoID: fx.repo.ID, StackID: fx.stack.ID,
		ChangeID: fx.change.ID, ChangeRevisionID: fx.rev.ID,
		CommitSHA: fx.rev.CommitSHA, TreeSHA: fx.rev.TreeSHA,
		RunnerKind: domain.RunnerRootlessContainer, Status: domain.VerificationPending,
		TriggeredByTokenID: &fx.tokenAgent.ID, NetworkPolicy: domain.NetworkPolicyNone,
		Command: []string{"go", "test", "-cover", "./..."}, SASTSummaryJSON: "{}",
		Artifacts: []domain.VerificationArtifact{}, AttestationFormat: domain.AttestationNone,
		Diagnostics: []domain.DiagnosticAnnotation{
			{Path: fpAuth, StartLine: 42, EndLine: 42, Severity: domain.DiagnosticSeverityWarning, Code: "SA1019", Source: "staticcheck", Message: "deprecated call"},
		},
		CoverageReport: &domain.CoverageReport{
			Format: "go-cover", TotalLines: 100, CoveredLines: 85, LineRatePct: 85.0, DeltaPct: &delta,
			Files: []domain.FileCoverage{{Path: fpAuth, LinesTotal: 50, LinesCovered: 45, LineRatePct: 90.0, UncoveredLines: []int{12, 13}}},
		},
		CreatedAt: ts, UpdatedAt: ts,
	}
	if err := st.CreateVerificationBundle(ctx, vbPending); err != nil {
		t.Fatalf("CreateVerificationBundle(pending): %v", err)
	}
	activeTok, err := st.CountActiveVerificationsForToken(ctx, fx.tokenAgent.ID)
	if err != nil || activeTok != 1 {
		t.Fatalf("CountActiveVerificationsForToken = (%d, %v), want 1", activeTok, err)
	}
	activeRepo, err := st.CountActiveVerificationsForRepo(ctx, fx.repo.ID)
	if err != nil || activeRepo != 1 {
		t.Fatalf("CountActiveVerificationsForRepo = (%d, %v), want 1", activeRepo, err)
	}

	// Not yet passed with attestation -> ErrNotFound.
	if _, err := st.GetLatestPassedVerificationWithAttestation(ctx, fx.change.ID, fx.rev.TreeSHA); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound before attested pass, got: %v", err)
	}

	attestSHA := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	vbPending.Status = domain.VerificationPassed
	vbPending.AttestationFormat = domain.AttestationInTotoDSSEV1
	vbPending.AttestationBlobSHA256 = &attestSHA
	vbPending.UpdatedAt = domain.NowUTC()
	if err := st.UpdateVerificationBundleStatus(ctx, vbPending); err != nil {
		t.Fatalf("UpdateVerificationBundleStatus: %v", err)
	}

	activeTokAfter, _ := st.CountActiveVerificationsForToken(ctx, fx.tokenAgent.ID)
	if activeTokAfter != 0 {
		t.Fatalf("expected 0 active verifications after pass, got %d", activeTokAfter)
	}
	attested, err := st.GetLatestPassedVerificationWithAttestation(ctx, fx.change.ID, fx.rev.TreeSHA)
	if err != nil || attested.ID != vbPending.ID || len(attested.Diagnostics) != 1 ||
		attested.Diagnostics[0].Code != "SA1019" ||
		attested.CoverageReport == nil || attested.CoverageReport.CoveredLines != 85 ||
		len(attested.CoverageReport.Files) != 1 || !slices.Equal(attested.CoverageReport.Files[0].UncoveredLines, []int{12, 13}) {
		t.Fatalf("unexpected attested verification bundle: %+v err=%v", attested, err)
	}
}

func TestReleasesImmutabilityAndBlobGCProtection(t *testing.T) {
	ctx := context.Background()
	st, cfg := openTestStore(t)
	fx := seedFixtures(t, st)
	ts := domain.NowUTC()

	bs, err := sqlite.NewBlobStoreFromConfig(cfg)
	if err != nil {
		t.Fatalf("NewBlobStoreFromConfig: %v", err)
	}
	assetSHA, assetSize, err := bs.PutBlob(ctx, bytes.NewBufferString("verset-release-tarball"))
	if err != nil {
		t.Fatalf("PutBlob(asset): %v", err)
	}
	relAttestSHA, _, err := bs.PutBlob(ctx, bytes.NewBufferString("release-dsse-attestation"))
	if err != nil {
		t.Fatalf("PutBlob(attest): %v", err)
	}
	orphanSHA, _, err := bs.PutBlob(ctx, bytes.NewBufferString("orphan-garbage"))
	if err != nil {
		t.Fatalf("PutBlob(orphan): %v", err)
	}

	rel := &domain.Release{
		ReleaseID:       domain.MustNewID(),
		RepoID:          fx.repo.ID,
		TagName:         "v1.0.0",
		TargetCommitish: "main",
		Name:            "Verset 1.0.0",
		BodyMarkdown:    "Initial release",
		IsDraft:         true,
		CreatedByUserID: fx.userAlice.ID,
		CreatedAt:       ts,
		UpdatedAt:       ts,
	}
	if err := st.CreateRelease(ctx, rel); err != nil {
		t.Fatalf("CreateRelease: %v", err)
	}

	asset := &domain.ReleaseAsset{
		AssetID:     domain.MustNewID(),
		ReleaseID:   rel.ReleaseID,
		RepoID:      fx.repo.ID,
		Name:        "verset_linux_amd64.tar.gz",
		ContentType: "application/gzip",
		SizeBytes:   assetSize,
		BlobSHA256:  assetSHA,
		CreatedAt:   ts,
	}
	if err := st.CreateReleaseAsset(ctx, asset); err != nil {
		t.Fatalf("CreateReleaseAsset: %v", err)
	}
	if err := st.IncrementReleaseAssetDownloads(ctx, asset.AssetID); err != nil {
		t.Fatalf("IncrementReleaseAssetDownloads: %v", err)
	}
	gotAsset, err := st.GetReleaseAssetByID(ctx, asset.AssetID)
	if err != nil || gotAsset.DownloadCount != 1 {
		t.Fatalf("unexpected release asset after download increment: %+v err=%v", gotAsset, err)
	}

	locked, err := st.IsTagLockedImmutable(ctx, fx.repo.ID, "v1.0.0")
	if err != nil || locked {
		t.Fatalf("expected v1.0.0 unlocked initially, got locked=%v err=%v", locked, err)
	}

	// Lock release immutable with attestation blob.
	if err := st.LockReleaseImmutable(ctx, rel.ReleaseID, relAttestSHA); err != nil {
		t.Fatalf("LockReleaseImmutable: %v", err)
	}
	locked, err = st.IsTagLockedImmutable(ctx, fx.repo.ID, "v1.0.0")
	if err != nil || !locked {
		t.Fatalf("expected v1.0.0 locked immutable, got locked=%v err=%v", locked, err)
	}
	gotRel, err := st.GetReleaseByTag(ctx, fx.repo.ID, "v1.0.0")
	if err != nil || !gotRel.IsImmutable || gotRel.IsDraft || gotRel.PublishedAt == nil || gotRel.AttestationBlobSHA256 != relAttestSHA {
		t.Fatalf("unexpected locked release: %+v err=%v", gotRel, err)
	}

	// Mutating/deleting locked release or its assets MUST fail with ErrReleaseImmutable.
	gotRel.Name = "Tampered"
	if err := st.UpdateRelease(ctx, gotRel); !errors.Is(err, domain.ErrReleaseImmutable) {
		t.Fatalf("UpdateRelease(immutable) expected ErrReleaseImmutable, got: %v", err)
	}
	if err := st.DeleteRelease(ctx, rel.ReleaseID); !errors.Is(err, domain.ErrReleaseImmutable) {
		t.Fatalf("DeleteRelease(immutable) expected ErrReleaseImmutable, got: %v", err)
	}
	if err := st.DeleteReleaseAsset(ctx, asset.AssetID); !errors.Is(err, domain.ErrReleaseImmutable) {
		t.Fatalf("DeleteReleaseAsset(immutable) expected ErrReleaseImmutable, got: %v", err)
	}
	if err := st.CreateReleaseAsset(ctx, &domain.ReleaseAsset{
		AssetID: domain.MustNewID(), ReleaseID: rel.ReleaseID, RepoID: fx.repo.ID,
		Name: "extra.bin", BlobSHA256: assetSHA, CreatedAt: ts,
	}); !errors.Is(err, domain.ErrReleaseImmutable) {
		t.Fatalf("CreateReleaseAsset(immutable) expected ErrReleaseImmutable, got: %v", err)
	}

	// BlobStore GC MUST preserve both release_assets.blob_sha256 and releases.attestation_blob_sha256,
	// deleting ONLY the orphan blob!
	deleted, err := bs.GCUnreferencedBlobs(ctx, st, 0)
	if err != nil || deleted != 1 {
		t.Fatalf("GCUnreferencedBlobs = (%d, %v), want (1, nil)", deleted, err)
	}
	if exists, _, _ := bs.StatBlob(ctx, orphanSHA); exists {
		t.Fatalf("expected orphan blob deleted")
	}
	if exists, _, _ := bs.StatBlob(ctx, assetSHA); !exists {
		t.Fatalf("expected release asset blob protected from GC")
	}
	if exists, _, _ := bs.StatBlob(ctx, relAttestSHA); !exists {
		t.Fatalf("expected release attestation blob protected from GC")
	}
}

func TestWebhooksNotificationsIdempotencyMemoryAndGlobalAudit(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)
	fx := seedFixtures(t, st)
	ts := domain.NowUTC()

	// 1. Outbound Webhooks & Deliveries.
	wh := &domain.OutboundWebhook{
		WebhookID: domain.MustNewID(), RepoID: fx.repo.ID,
		URL: "https://hooks.example.test/verset", Secret: "shh",
		Events: []string{"stack.merged", "release.published"}, IsActive: true,
		CreatedByUserID: fx.userAlice.ID, CreatedAt: ts, UpdatedAt: ts,
	}
	if err := st.CreateOutboundWebhook(ctx, wh); err != nil {
		t.Fatalf("CreateOutboundWebhook: %v", err)
	}
	del := &domain.WebhookDelivery{
		DeliveryID: domain.MustNewID(), WebhookID: wh.WebhookID, RepoID: fx.repo.ID,
		EventType: "stack.merged", PayloadJSON: `{"stack_id":"s1"}`,
		StatusCode: 500, ResponseBody: "retry later", AttemptCount: 1,
		ErrorMessage: "HTTP 500", CreatedAt: ts,
	}
	if err := st.CreateWebhookDelivery(ctx, del); err != nil {
		t.Fatalf("CreateWebhookDelivery: %v", err)
	}
	deliveredAt := domain.NowUTC()
	del.StatusCode = 200
	del.ResponseBody = "ok"
	del.AttemptCount = 2
	del.DeliveredAt = &deliveredAt
	del.ErrorMessage = ""
	if err := st.UpdateWebhookDelivery(ctx, del); err != nil {
		t.Fatalf("UpdateWebhookDelivery: %v", err)
	}
	dels, err := st.ListWebhookDeliveries(ctx, wh.WebhookID, 10)
	if err != nil || len(dels) != 1 || dels[0].StatusCode != 200 || dels[0].AttemptCount != 2 {
		t.Fatalf("unexpected deliveries: %+v err=%v", dels, err)
	}
	wh.IsActive = false
	wh.UpdatedAt = domain.NowUTC()
	if err := st.UpdateOutboundWebhook(ctx, wh); err != nil {
		t.Fatalf("UpdateOutboundWebhook: %v", err)
	}
	activeHooks, err := st.ListOutboundWebhooksByRepo(ctx, fx.repo.ID, true)
	if err != nil || len(activeHooks) != 0 {
		t.Fatalf("expected 0 active webhooks, got %d err=%v", len(activeHooks), err)
	}

	// 2. Notifications.
	n1 := &domain.Notification{
		NotificationID: domain.MustNewID(), UserID: fx.userBob.ID, RepoID: &fx.repo.ID,
		Kind: "review.requested", Title: "Review stack #1", TargetType: "change_stack", TargetID: fx.stack.ID,
		CreatedAt: ts,
	}
	n2 := &domain.Notification{
		NotificationID: domain.MustNewID(), UserID: fx.userBob.ID, RepoID: &fx.repo.ID,
		Kind: "plan.proposed", Title: "Approve plan #1", TargetType: "intent", TargetID: fx.intent.ID,
		CreatedAt: domain.NowUTC(),
	}
	if err := st.CreateNotification(ctx, n1); err != nil {
		t.Fatalf("CreateNotification(n1): %v", err)
	}
	if err := st.CreateNotification(ctx, n2); err != nil {
		t.Fatalf("CreateNotification(n2): %v", err)
	}
	unread, err := st.CountUnreadNotifications(ctx, fx.userBob.ID)
	if err != nil || unread != 2 {
		t.Fatalf("CountUnreadNotifications = (%d, %v), want 2", unread, err)
	}
	if err := st.MarkNotificationRead(ctx, n1.NotificationID, fx.userBob.ID, domain.NowUTC()); err != nil {
		t.Fatalf("MarkNotificationRead: %v", err)
	}
	unreadItems, _, err := st.ListNotificationsByUser(ctx, fx.userBob.ID, true, "", 10)
	if err != nil || len(unreadItems) != 1 || unreadItems[0].NotificationID != n2.NotificationID {
		t.Fatalf("ListNotificationsByUser(unread) unexpected: %+v err=%v", unreadItems, err)
	}
	marked, err := st.MarkAllNotificationsRead(ctx, fx.userBob.ID, domain.NowUTC())
	if err != nil || marked != 1 {
		t.Fatalf("MarkAllNotificationsRead = (%d, %v), want 1", marked, err)
	}
	unread, _ = st.CountUnreadNotifications(ctx, fx.userBob.ID)
	if unread != 0 {
		t.Fatalf("expected 0 unread after MarkAllNotificationsRead, got %d", unread)
	}

	// 3. Idempotency Records.
	expRec := &domain.IdempotencyRecord{
		CacheKey: "idem:expired", Method: "POST", Path: "/api/v1/repos",
		RequestHash: "req1", StatusCode: 201, ContentType: "application/json",
		ResponseBody: []byte(`{"id":"1"}`), ExpiresAt: "2020-01-01T00:00:00.000000Z", CreatedAt: ts,
	}
	liveRec := &domain.IdempotencyRecord{
		CacheKey: "idem:live", Method: "POST", Path: "/api/v1/repos",
		RequestHash: "req2", StatusCode: 201, ContentType: "application/json",
		ResponseBody: []byte(`{"id":"2"}`), ExpiresAt: "2030-01-01T00:00:00.000000Z", CreatedAt: ts,
	}
	if err := st.CreateIdempotencyRecord(ctx, expRec); err != nil {
		t.Fatalf("CreateIdempotencyRecord(exp): %v", err)
	}
	if err := st.UpsertIdempotencyRecord(ctx, liveRec); err != nil {
		t.Fatalf("UpsertIdempotencyRecord(live): %v", err)
	}
	gotLive, err := st.GetIdempotencyRecord(ctx, "idem:live")
	if err != nil || !bytes.Equal(gotLive.ResponseBody, []byte(`{"id":"2"}`)) {
		t.Fatalf("GetIdempotencyRecord unexpected: %+v err=%v", gotLive, err)
	}
	pruned, err := st.DeleteExpiredIdempotencyRecords(ctx, domain.NowUTC())
	if err != nil || pruned != 1 {
		t.Fatalf("DeleteExpiredIdempotencyRecords = (%d, %v), want 1", pruned, err)
	}

	// 4. Repo Memory Entries.
	mem1 := &domain.RepoMemoryEntry{
		MemoryID: domain.MustNewID(), RepoID: fx.repo.ID, Key: "build.command",
		Category: "convention", Content: "Run go test -race ./...",
		UpdatedBy: fx.userAlice.Username, CreatedAt: ts, UpdatedAt: ts,
	}
	if err := st.UpsertRepoMemoryEntry(ctx, mem1); err != nil {
		t.Fatalf("UpsertRepoMemoryEntry(1): %v", err)
	}
	origMemID := mem1.MemoryID
	memUpdate := *mem1
	memUpdate.MemoryID = domain.MustNewID()
	memUpdate.Content = "Run go test -count=1 -race ./..."
	memUpdate.UpdatedAt = domain.NowUTC()
	if err := st.UpsertRepoMemoryEntry(ctx, &memUpdate); err != nil {
		t.Fatalf("UpsertRepoMemoryEntry(update): %v", err)
	}
	if memUpdate.MemoryID != origMemID {
		t.Fatalf("expected upsert RETURNING original memory_id %q, got %q", origMemID, memUpdate.MemoryID)
	}
	mems, err := st.ListRepoMemoryEntries(ctx, fx.repo.ID, "convention")
	if err != nil || len(mems) != 1 || mems[0].Content != memUpdate.Content {
		t.Fatalf("ListRepoMemoryEntries unexpected: %+v err=%v", mems, err)
	}
	if err := st.DeleteRepoMemoryEntry(ctx, fx.repo.ID, "build.command"); err != nil {
		t.Fatalf("DeleteRepoMemoryEntry: %v", err)
	}
	if _, err := st.GetRepoMemoryEntry(ctx, fx.repo.ID, "build.command"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got: %v", err)
	}

	// 5. ListGlobalAuditEvents with Since / Until / Severity / EventType filtering.
	t1 := domain.FormatUTC(time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC))
	t2 := domain.FormatUTC(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))
	t3 := domain.FormatUTC(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))
	for _, ev := range []*domain.AuditEvent{
		{ID: domain.MustNewID(), RepoID: &fx.repo.ID, ActorUserID: &fx.userAlice.ID, EventType: "auth.login", Severity: domain.AuditSeverityInfo, ResourceType: "session", Outcome: domain.AuditOutcomeSucceeded, MetadataJSON: "{}", CreatedAt: t1},
		{ID: domain.MustNewID(), RepoID: &fx.repo.ID, ActorUserID: &fx.userBob.ID, EventType: "secret.blocked", Severity: domain.AuditSeveritySecurityBlock, ResourceType: "push", Outcome: domain.AuditOutcomeDenied, MetadataJSON: "{}", CreatedAt: t2},
		{ID: domain.MustNewID(), ActorUserID: &fx.userAlice.ID, EventType: "admin.user_deleted", Severity: domain.AuditSeverityWarning, ResourceType: "user", Outcome: domain.AuditOutcomeSucceeded, MetadataJSON: "{}", CreatedAt: t3},
	} {
		if err := st.AppendAuditEvent(ctx, ev); err != nil {
			t.Fatalf("AppendAuditEvent: %v", err)
		}
	}

	filtered, _, err := st.ListGlobalAuditEvents(ctx, domain.AuditEventFilter{
		Severity: domain.AuditSeveritySecurityBlock,
		Since:    domain.FormatUTC(time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)),
		Until:    domain.FormatUTC(time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)),
		Limit:    10,
	})
	if err != nil || len(filtered) != 1 || filtered[0].EventType != "secret.blocked" {
		t.Fatalf("ListGlobalAuditEvents(window+severity) unexpected: %+v err=%v", filtered, err)
	}

	allEvents, _, err := st.ListGlobalAuditEvents(ctx, domain.AuditEventFilter{Limit: 10})
	if err != nil || len(allEvents) != 3 {
		t.Fatalf("ListGlobalAuditEvents(all) expected 3 events, got %d err=%v", len(allEvents), err)
	}
}
