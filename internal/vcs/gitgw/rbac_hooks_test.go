package gitgw_test

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/domain"
)

func (h *gwHarness) createUserWithPAT(username string, role domain.UserRole) (*domain.User, string) {
	h.t.Helper()
	now := domain.NowUTC()
	u := &domain.User{
		ID:                domain.MustNewID(),
		Username:          username,
		Email:             username + "@verset.dev",
		DisplayName:       username,
		Role:              role,
		IsActive:          true,
		SSHPublicKeysJSON: "[]",
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := h.store.CreateUser(h.ctx, u); err != nil {
		h.t.Fatalf("CreateUser(%s): %v", username, err)
	}
	pat, err := h.tokens.MintCapabilityToken(h.ctx, auth.MintTokenRequest{
		TokenKind:  domain.TokenKindHumanCLIPAT,
		OperatorID: u.ID,
		Scopes:     domain.CloneDefaultCapabilityScopes(),
	})
	if err != nil {
		h.t.Fatalf("MintCapabilityToken(%s): %v", username, err)
	}
	return u, pat.PlaintextToken
}

func (h *gwHarness) infoRefsStatus(service, token string) int {
	h.t.Helper()
	req, err := http.NewRequest(http.MethodGet, h.httpURL("")+"/info/refs?service="+service, nil)
	if err != nil {
		h.t.Fatalf("NewRequest: %v", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatalf("Do info/refs: %v", err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

func TestRepoRBAC_PrivateInternalPublic_HTTPAndSSH(t *testing.T) {
	policy := domain.DefaultRepoPolicy()
	policy.RequirePlanGate = false
	h := newGatewayHarness(t, &policy)
	h.seedMainCommit(map[string]string{"README.md": "# RBAC Test\n"})

	// Create unrelated member, direct read collaborator, nested-team write collaborator, and org maintainer.
	bob, bobPAT := h.createUserWithPAT("bob-unrelated", domain.UserRoleMember)
	carol, carolPAT := h.createUserWithPAT("carol-reader", domain.UserRoleMember)
	dave, davePAT := h.createUserWithPAT("dave-team-writer", domain.UserRoleMember)
	_, viewerPAT := h.createUserWithPAT("eve-viewer", domain.UserRoleViewer)

	_, port, _ := net.SplitHostPort(h.sshSrv.Addr())
	bobKey, bobKH, _ := attachSSHKeyForUser(t, h, bob)
	bobSSHEnv := sshGitEnv(bobKey, bobKH, port)
	carolKey, carolKH, _ := attachSSHKeyForUser(t, h, carol)
	carolSSHEnv := sshGitEnv(carolKey, carolKH, port)
	daveKey, daveKH, _ := attachSSHKeyForUser(t, h, dave)
	daveSSHEnv := sshGitEnv(daveKey, daveKH, port)

	now := domain.NowUTC()
	// Grant Carol direct Read permission on the private repo.
	if err := h.store.UpsertRepoCollaborator(h.ctx, &domain.RepoCollaborator{
		RepoID:     h.repo.ID,
		UserID:     carol.ID,
		Permission: domain.RepoPermissionRead,
		CreatedAt:  now,
		UpdatedAt:  now,
	}); err != nil {
		t.Fatalf("UpsertRepoCollaborator(carol): %v", err)
	}

	// Grant Dave Write permission via a parent team -> child team hierarchy!
	org := &domain.Organization{
		OrgID:           domain.MustNewID(),
		Slug:            "acme",
		DisplayName:     "Acme",
		PolicyJSON:      "{}",
		CreatedByUserID: h.user.ID,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := h.store.CreateOrganization(h.ctx, org); err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	parentTeam := &domain.Team{
		TeamID:    domain.MustNewID(),
		OrgID:     org.OrgID,
		Slug:      "eng",
		Name:      "Engineering",
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := h.store.CreateTeam(h.ctx, parentTeam); err != nil {
		t.Fatalf("CreateTeam(parent): %v", err)
	}
	childTeam := &domain.Team{
		TeamID:       domain.MustNewID(),
		OrgID:        org.OrgID,
		Slug:         "backend",
		Name:         "Backend",
		ParentTeamID: &parentTeam.TeamID,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := h.store.CreateTeam(h.ctx, childTeam); err != nil {
		t.Fatalf("CreateTeam(child): %v", err)
	}
	if err := h.store.UpsertTeamMember(h.ctx, &domain.TeamMember{
		TeamID:    childTeam.TeamID,
		UserID:    dave.ID,
		Role:      domain.TeamRoleMember,
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("UpsertTeamMember(dave): %v", err)
	}
	if err := h.store.UpsertRepoTeamAccess(h.ctx, &domain.RepoTeamAccess{
		RepoID:     h.repo.ID,
		TeamID:     parentTeam.TeamID,
		Permission: domain.RepoPermissionWrite,
		CreatedAt:  now,
		UpdatedAt:  now,
	}); err != nil {
		t.Fatalf("UpsertRepoTeamAccess: %v", err)
	}

	// --- 1. VisibilityPrivate ---
	if code := h.infoRefsStatus("git-upload-pack", ""); code != http.StatusUnauthorized {
		t.Fatalf("private anon read = %d, want 401", code)
	}
	if code := h.infoRefsStatus("git-upload-pack", bobPAT); code != http.StatusForbidden {
		t.Fatalf("private unrelated member read = %d, want 403", code)
	}
	if code := h.infoRefsStatus("git-receive-pack", bobPAT); code != http.StatusForbidden {
		t.Fatalf("private unrelated member write = %d, want 403", code)
	}
	if code := h.infoRefsStatus("git-upload-pack", viewerPAT); code != http.StatusForbidden {
		t.Fatalf("private unrelated viewer read = %d, want 403", code)
	}
	if code := h.infoRefsStatus("git-upload-pack", carolPAT); code != http.StatusOK {
		t.Fatalf("private direct read collaborator read = %d, want 200", code)
	}
	if code := h.infoRefsStatus("git-receive-pack", carolPAT); code != http.StatusForbidden {
		t.Fatalf("private direct read collaborator write = %d, want 403", code)
	}
	if code := h.infoRefsStatus("git-upload-pack", davePAT); code != http.StatusOK {
		t.Fatalf("private nested-team writer read = %d, want 200", code)
	}
	if code := h.infoRefsStatus("git-receive-pack", davePAT); code != http.StatusOK {
		t.Fatalf("private nested-team writer write = %d, want 200", code)
	}

	// SSH enforcement on private repo: Bob denied clone, Carol allowed clone but denied push, Dave allowed clone & push.
	if _, err := runGitCmdErr("", bobSSHEnv, "clone", h.sshURL(), filepath.Join(t.TempDir(), "bob-priv")); err == nil {
		t.Fatalf("expected unrelated member Bob SSH clone on private repo to be denied")
	}
	carolClone := filepath.Join(t.TempDir(), "carol-priv")
	runGitCmd(t, "", carolSSHEnv, "clone", h.sshURL(), carolClone)
	runGitCmd(t, carolClone, carolSSHEnv, "checkout", "-b", "carol-branch")
	_ = os.WriteFile(filepath.Join(carolClone, "c.txt"), []byte("nope\n"), 0o644)
	runGitCmd(t, carolClone, carolSSHEnv, "add", "c.txt")
	runGitCmd(t, carolClone, carolSSHEnv, "commit", "-m", "carol commit")
	if _, err := runGitCmdErr(carolClone, carolSSHEnv, "push", "origin", "carol-branch"); err == nil {
		t.Fatalf("expected read-only collaborator Carol SSH push on private repo to be denied")
	}

	daveClone := filepath.Join(t.TempDir(), "dave-priv")
	runGitCmd(t, "", daveSSHEnv, "clone", h.sshURL(), daveClone)
	runGitCmd(t, daveClone, daveSSHEnv, "checkout", "-b", "dave-branch")
	_ = os.WriteFile(filepath.Join(daveClone, "d.txt"), []byte("ok\n"), 0o644)
	runGitCmd(t, daveClone, daveSSHEnv, "add", "d.txt")
	runGitCmd(t, daveClone, daveSSHEnv, "commit", "-m", "dave commit")
	runGitCmd(t, daveClone, daveSSHEnv, "push", "origin", "dave-branch")

	// --- 2. VisibilityInternal ---
	h.repo.Visibility = domain.VisibilityInternal
	h.repo.UpdatedAt = domain.NowUTC()
	if err := h.store.UpdateRepository(h.ctx, h.repo); err != nil {
		t.Fatalf("UpdateRepository(internal): %v", err)
	}
	if code := h.infoRefsStatus("git-upload-pack", ""); code != http.StatusUnauthorized {
		t.Fatalf("internal anon read = %d, want 401", code)
	}
	if code := h.infoRefsStatus("git-upload-pack", bobPAT); code != http.StatusOK {
		t.Fatalf("internal authenticated member read = %d, want 200", code)
	}
	if code := h.infoRefsStatus("git-upload-pack", viewerPAT); code != http.StatusOK {
		t.Fatalf("internal authenticated viewer read = %d, want 200", code)
	}
	if code := h.infoRefsStatus("git-receive-pack", bobPAT); code != http.StatusForbidden {
		t.Fatalf("internal unrelated member write = %d, want 403", code)
	}
	if code := h.infoRefsStatus("git-receive-pack", davePAT); code != http.StatusOK {
		t.Fatalf("internal team writer write = %d, want 200", code)
	}
	// Bob can now clone over SSH on internal repo, but still cannot push.
	bobInternalClone := filepath.Join(t.TempDir(), "bob-internal")
	runGitCmd(t, "", bobSSHEnv, "clone", h.sshURL(), bobInternalClone)
	runGitCmd(t, bobInternalClone, bobSSHEnv, "checkout", "-b", "bob-nope")
	_ = os.WriteFile(filepath.Join(bobInternalClone, "b.txt"), []byte("nope\n"), 0o644)
	runGitCmd(t, bobInternalClone, bobSSHEnv, "add", "b.txt")
	runGitCmd(t, bobInternalClone, bobSSHEnv, "commit", "-m", "bob commit")
	if _, err := runGitCmdErr(bobInternalClone, bobSSHEnv, "push", "origin", "bob-nope"); err == nil {
		t.Fatalf("expected unrelated member Bob SSH push on internal repo to be denied")
	}

	// --- 3. VisibilityPublic ---
	h.repo.Visibility = domain.VisibilityPublic
	h.repo.UpdatedAt = domain.NowUTC()
	if err := h.store.UpdateRepository(h.ctx, h.repo); err != nil {
		t.Fatalf("UpdateRepository(public): %v", err)
	}
	if code := h.infoRefsStatus("git-upload-pack", ""); code != http.StatusOK {
		t.Fatalf("public anon read = %d, want 200", code)
	}
	if code := h.infoRefsStatus("git-receive-pack", bobPAT); code != http.StatusForbidden {
		t.Fatalf("public unrelated member write = %d, want 403", code)
	}
	if code := h.infoRefsStatus("git-receive-pack", davePAT); code != http.StatusOK {
		t.Fatalf("public team writer write = %d, want 200", code)
	}

	assertNoLeaseLeaks(t, h)
}

func TestPreReceive_ImmutableReleaseTagProtection(t *testing.T) {
	policy := domain.DefaultRepoPolicy()
	policy.RequirePlanGate = false
	h := newGatewayHarness(t, &policy)
	h.seedMainCommit(map[string]string{"README.md": "# Releases\n"})

	work := filepath.Join(t.TempDir(), "rel-work")
	runGitCmd(t, "", nil, "clone", h.httpURL(h.vspToken), work)

	// Push initial tag v1.0.0 before locking it as immutable.
	runGitCmd(t, work, nil, "tag", "v1.0.0")
	runGitCmd(t, work, nil, "push", "origin", "refs/tags/v1.0.0")

	// Create and lock an immutable release for v1.0.0.
	now := domain.NowUTC()
	rel := &domain.Release{
		ReleaseID:       domain.MustNewID(),
		RepoID:          h.repo.ID,
		TagName:         "v1.0.0",
		TargetCommitish: "main",
		Name:            "Release 1.0.0",
		BodyMarkdown:    "Initial release",
		CreatedByUserID: h.user.ID,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := h.store.CreateRelease(h.ctx, rel); err != nil {
		t.Fatalf("CreateRelease: %v", err)
	}
	if err := h.store.LockReleaseImmutable(h.ctx, rel.ReleaseID, "sha256-attestation-digest"); err != nil {
		t.Fatalf("LockReleaseImmutable: %v", err)
	}

	// Create a new commit and attempt to force-move locked tag v1.0.0 as human admin -> MUST FAIL.
	_ = os.WriteFile(filepath.Join(work, "README.md"), []byte("# Releases v2\n"), 0o644)
	runGitCmd(t, work, nil, "add", "README.md")
	runGitCmd(t, work, nil, "commit", "-m", "Second commit")
	runGitCmd(t, work, nil, "tag", "-f", "v1.0.0")

	if out, err := runGitCmdErr(work, nil, "push", "--force", "origin", "refs/tags/v1.0.0"); err == nil {
		t.Fatalf("expected force-push to immutable release tag v1.0.0 to fail, output:\n%s", out)
	} else if !strings.Contains(strings.ToLower(out), "immutable") {
		t.Fatalf("expected immutable release error message, got:\n%s", out)
	}

	// Attempt to delete locked tag v1.0.0 as human admin -> MUST FAIL.
	if out, err := runGitCmdErr(work, nil, "push", "origin", ":refs/tags/v1.0.0"); err == nil {
		t.Fatalf("expected deletion of immutable release tag v1.0.0 to fail, output:\n%s", out)
	} else if !strings.Contains(strings.ToLower(out), "immutable") {
		t.Fatalf("expected immutable release error on delete, got:\n%s", out)
	}

	// Pushing an unlocked tag v1.1.0 MUST SUCCEED.
	runGitCmd(t, work, nil, "tag", "v1.1.0")
	runGitCmd(t, work, nil, "push", "origin", "refs/tags/v1.1.0")

	// Verify audit event recorded.
	events, _, err := h.store.ListAuditEventsByRepo(h.ctx, h.repo.ID, "", 50)
	if err != nil {
		t.Fatalf("ListAuditEventsByRepo: %v", err)
	}
	foundAudit := false
	for _, ev := range events {
		if ev.EventType == "vcs.push_immutable_tag_denied" {
			foundAudit = true
			break
		}
	}
	if !foundAudit {
		t.Fatalf("expected vcs.push_immutable_tag_denied audit event")
	}

	assertNoLeaseLeaks(t, h)
}

func TestPreReceive_PushSecretScanning(t *testing.T) {
	policy := domain.DefaultRepoPolicy()
	policy.RequirePlanGate = false
	h := newGatewayHarness(t, &policy)
	h.seedMainCommit(map[string]string{"README.md": "# Secrets Test\n"})

	work := filepath.Join(t.TempDir(), "secret-work")
	runGitCmd(t, "", nil, "clone", h.httpURL(h.vspToken), work)

	// 1. Default built-in regex scanner rejects synthetic AWS key and redacts raw secret.
	awsSecret := "AKIA1234567890ABCDEF"
	runGitCmd(t, work, nil, "checkout", "-b", "feat/aws-leak", "origin/main")
	_ = os.WriteFile(filepath.Join(work, "config.env"), []byte("APP=demo\nAWS_ACCESS_KEY_ID="+awsSecret+"\n"), 0o644)
	runGitCmd(t, work, nil, "add", "config.env")
	runGitCmd(t, work, nil, "commit", "-m", "Accidental AWS key")
	if out, err := runGitCmdErr(work, nil, "push", "origin", "feat/aws-leak"); err == nil {
		t.Fatalf("expected push with AWS key to be rejected, output:\n%s", out)
	} else {
		if !strings.Contains(out, "aws-access-key-id") || !strings.Contains(out, "config.env") || !strings.Contains(out, "line=2") {
			t.Fatalf("expected rule, path, and line in rejection output, got:\n%s", out)
		}
		if strings.Contains(out, awsSecret) {
			t.Fatalf("raw secret leaked in rejection output:\n%s", out)
		}
	}

	// Verify audit event recorded WITHOUT raw secret.
	events, _, err := h.store.ListAuditEventsByRepo(h.ctx, h.repo.ID, "", 50)
	if err != nil {
		t.Fatalf("ListAuditEventsByRepo: %v", err)
	}
	foundSecretAudit := false
	for _, ev := range events {
		if strings.Contains(ev.MetadataJSON, awsSecret) {
			t.Fatalf("raw secret leaked in audit_events metadata: %s", ev.MetadataJSON)
		}
		if ev.EventType == "vcs.push_secret_detected" {
			foundSecretAudit = true
		}
	}
	if !foundSecretAudit {
		t.Fatalf("expected vcs.push_secret_detected audit event")
	}

	// 2. Placeholder key (`EXAMPLE`) is allowlisted and allowed through.
	runGitCmd(t, work, nil, "checkout", "-b", "feat/example-doc", "origin/main")
	_ = os.WriteFile(filepath.Join(work, "docs.md"), []byte("Example key: AKIAIOSFODNN7EXAMPLE\n"), 0o644)
	runGitCmd(t, work, nil, "add", "docs.md")
	runGitCmd(t, work, nil, "commit", "-m", "Add docs example")
	runGitCmd(t, work, nil, "push", "origin", "feat/example-doc")

	// 3. Injectable custom SecretScanner overrides built-in scanner cleanly.
	h.hooks.SecretScanner = func(content []byte, path string) (string, string, bool) {
		if strings.Contains(string(content), "CUSTOM_CORP_TOKEN_999") {
			return "corp-internal-token", "CUST****", true
		}
		return "", "", false
	}
	runGitCmd(t, work, nil, "checkout", "-b", "feat/custom-leak", "origin/main")
	_ = os.WriteFile(filepath.Join(work, "corp.txt"), []byte("token=CUSTOM_CORP_TOKEN_999\n"), 0o644)
	runGitCmd(t, work, nil, "add", "corp.txt")
	runGitCmd(t, work, nil, "commit", "-m", "Custom secret")
	if out, err := runGitCmdErr(work, nil, "push", "origin", "feat/custom-leak"); err == nil {
		t.Fatalf("expected custom secret scanner rejection, output:\n%s", out)
	} else if !strings.Contains(out, "corp-internal-token") || !strings.Contains(out, "CUST****") {
		t.Fatalf("expected custom rule id and redacted preview, got:\n%s", out)
	}

	// 4. Per-repo policy override SecretScanPushEnabled=false disables scanning even when global is true.
	disabled := false
	policy.SecretScanPushEnabled = &disabled
	policyBytes, _ := json.Marshal(policy)
	h.repo.PolicyJSON = string(policyBytes)
	h.repo.UpdatedAt = domain.NowUTC()
	if err := h.store.UpdateRepository(h.ctx, h.repo); err != nil {
		t.Fatalf("UpdateRepository(disable secret scan): %v", err)
	}
	runGitCmd(t, work, nil, "push", "origin", "feat/custom-leak")

	// 5. GlobalSecretScanEnabled=false with repo override SecretScanPushEnabled=true still scans.
	h.hooks.GlobalSecretScanEnabled = false
	enabled := true
	policy.SecretScanPushEnabled = &enabled
	policyBytes, _ = json.Marshal(policy)
	h.repo.PolicyJSON = string(policyBytes)
	h.repo.UpdatedAt = domain.NowUTC()
	if err := h.store.UpdateRepository(h.ctx, h.repo); err != nil {
		t.Fatalf("UpdateRepository(enable secret scan): %v", err)
	}
	runGitCmd(t, work, nil, "checkout", "-b", "feat/override-enabled", "origin/main")
	_ = os.WriteFile(filepath.Join(work, "override.txt"), []byte("CUSTOM_CORP_TOKEN_999\n"), 0o644)
	runGitCmd(t, work, nil, "add", "override.txt")
	runGitCmd(t, work, nil, "commit", "-m", "Override scan check")
	if out, err := runGitCmdErr(work, nil, "push", "origin", "feat/override-enabled"); err == nil {
		t.Fatalf("expected repo override secret scan to reject push, output:\n%s", out)
	}

	assertNoLeaseLeaks(t, h)
}
