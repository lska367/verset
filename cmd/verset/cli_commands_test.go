package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/config"
	"github.com/lska367/verset/internal/context/repomap"
	"github.com/lska367/verset/internal/domain"
	vmcp "github.com/lska367/verset/internal/mcp"
	"github.com/lska367/verset/internal/store/sqlite"
	"github.com/lska367/verset/internal/vcs/jjengine"
	"github.com/lska367/verset/internal/verify"
)

func TestTokenMintBootstrapCreatesOnDiskStorage(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "bootstrap-data")
	t.Setenv("VERSET_DATA_DIR", dataDir)
	t.Setenv("VERSET_HTTP_ADDR", "127.0.0.1:0")
	t.Setenv("VERSET_SSH_ADDR", "127.0.0.1:0")
	t.Setenv("VERSET_LOG_LEVEL", "error")

	var stdout, stderr bytes.Buffer
	code := run([]string{
		"token", "mint",
		"--bootstrap=true",
		"--operator=bootop",
		"--agent=bootagent",
		"--repo=bootop/bootrepo",
		"--json",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("token mint --bootstrap failed (code=%d): stderr=%s", code, stderr.String())
	}

	var out struct {
		TokenID        string `json:"token_id"`
		PlaintextToken string `json:"plaintext_token"`
		RepoID         string `json:"repo_id"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("decode mint json: %v (raw=%q)", err, stdout.String())
	}
	if !domain.ValidateUUIDv7(out.RepoID) {
		t.Fatalf("expected valid repo_id UUIDv7, got %q", out.RepoID)
	}

	repoBase := filepath.Join(dataDir, "repos", out.RepoID)
	for _, rel := range []string{
		filepath.Join("repo.git", "HEAD"),
		filepath.Join("repo.git", "hooks", "pre-receive"),
		filepath.Join("jj", ".jj"),
	} {
		if _, err := os.Stat(filepath.Join(repoBase, rel)); err != nil {
			t.Fatalf("expected bootstrapped storage artifact %s: %v", rel, err)
		}
	}

	// Second mint against the same repo should succeed cleanly and reuse the same repo_id.
	stdout.Reset()
	stderr.Reset()
	code = run([]string{
		"token", "mint",
		"--bootstrap=true",
		"--operator=bootop",
		"--agent=bootagent",
		"--repo=bootop/bootrepo",
		"--json",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("second token mint failed (code=%d): stderr=%s", code, stderr.String())
	}
	var out2 struct {
		RepoID string `json:"repo_id"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &out2); err != nil {
		t.Fatalf("decode second mint json: %v", err)
	}
	if out2.RepoID != out.RepoID {
		t.Fatalf("expected reused repo_id %s, got %s", out.RepoID, out2.RepoID)
	}

	// --bootstrap=false must reject unknown repo.
	stdout.Reset()
	stderr.Reset()
	code = run([]string{
		"token", "mint",
		"--bootstrap=false",
		"--operator=bootop",
		"--agent=bootagent",
		"--repo=bootop/nonexistent",
	}, &stdout, &stderr)
	if code == 0 {
		t.Fatalf("expected --bootstrap=false for missing repo to fail, stdout=%q", stdout.String())
	}
}

func TestGCBlobsCLI(t *testing.T) {
	ctx := context.Background()
	dataDir := filepath.Join(t.TempDir(), "gc-data")
	t.Setenv("VERSET_DATA_DIR", dataDir)
	t.Setenv("VERSET_HTTP_ADDR", "127.0.0.1:0")
	t.Setenv("VERSET_SSH_ADDR", "127.0.0.1:0")
	t.Setenv("VERSET_LOG_LEVEL", "error")

	cfg, store, err := openAndMigrateStore(ctx)
	if err != nil {
		t.Fatalf("openAndMigrateStore: %v", err)
	}

	blobs, err := sqlite.NewBlobStore(cfg.DataDir)
	if err != nil {
		t.Fatalf("NewBlobStore: %v", err)
	}

	refContent := []byte("referenced-snapshot-blob-payload")
	refSHA, _, err := blobs.PutBlob(ctx, bytes.NewReader(refContent))
	if err != nil {
		t.Fatalf("PutBlob referenced: %v", err)
	}
	oldOrphanContent := []byte("old-unreferenced-blob-to-be-reclaimed")
	oldOrphanSHA, oldOrphanSize, err := blobs.PutBlob(ctx, bytes.NewReader(oldOrphanContent))
	if err != nil {
		t.Fatalf("PutBlob old orphan: %v", err)
	}
	freshOrphanContent := []byte("fresh-unreferenced-blob")
	freshOrphanSHA, _, err := blobs.PutBlob(ctx, bytes.NewReader(freshOrphanContent))
	if err != nil {
		t.Fatalf("PutBlob fresh orphan: %v", err)
	}

	// Insert owner, repo, and context_snapshot referencing refSHA so GC protects it.
	now := domain.NowUTC()
	owner := &domain.User{
		ID:                domain.MustNewID(),
		Username:          "gcowner",
		Email:             "gcowner@verset.local",
		DisplayName:       "GC Owner",
		Role:              domain.UserRoleAdmin,
		IsActive:          true,
		SSHPublicKeysJSON: "[]",
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := store.CreateUser(ctx, owner); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	repo := &domain.Repository{
		ID:                domain.MustNewID(),
		OwnerID:           owner.ID,
		OwnerSlug:         owner.Username,
		Name:              "gcrepo",
		Visibility:        domain.VisibilityPrivate,
		DefaultBranch:     "main",
		StorageRelPath:    "repos/gcrepo",
		PolicyJSON:        "{}",
		MirrorAuthKind:    domain.MirrorAuthNone,
		MirrorLastStatus:  domain.MirrorSyncNever,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := store.CreateRepository(ctx, repo); err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}
	if err := store.UpsertContextSnapshot(ctx, &domain.ContextSnapshot{
		ID:                 domain.MustNewID(),
		RepoID:             repo.ID,
		BranchName:         "main",
		CommitSHA:          strings.Repeat("a", 40),
		TreeSHA:            strings.Repeat("b", 40),
		IndexKind:          domain.ContextIndexTreeSitterRepoMap,
		Status:             domain.ContextSnapshotReady,
		TokenBudget:        1500,
		TokenCount:         10,
		FileCount:          1,
		SymbolCount:        1,
		SummaryInline:      "summary",
		SnapshotBlobSHA256: &refSHA,
		SnapshotSizeBytes:  int64(len(refContent)),
		CreatedAt:          now,
	}); err != nil {
		t.Fatalf("UpsertContextSnapshot: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close store: %v", err)
	}

	// Age both refSHA and oldOrphanSHA by 2 hours; keep freshOrphanSHA recent.
	twoHoursAgo := time.Now().Add(-2 * time.Hour)
	for _, sha := range []string{refSHA, oldOrphanSHA} {
		p := filepath.Join(dataDir, "blobs", "sha256", sha[0:2], sha[2:4], sha)
		if err := os.Chtimes(p, twoHoursAgo, twoHoursAgo); err != nil {
			t.Fatalf("Chtimes %s: %v", sha, err)
		}
	}

	// 1. Dry-run with 3600s grace period: reports 1 eligible blob, deletes 0.
	var stdout, stderr bytes.Buffer
	if code := run([]string{"gc", "blobs", "--grace-sec=3600", "--dry-run", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("gc blobs --dry-run failed (code=%d): stderr=%s", code, stderr.String())
	}
	var dryReport blobGCReport
	if err := json.Unmarshal(stdout.Bytes(), &dryReport); err != nil {
		t.Fatalf("decode dry-run report: %v (raw=%q)", err, stdout.String())
	}
	if !dryReport.DryRun || dryReport.Scanned != 3 || dryReport.Unreferenced != 2 || dryReport.Eligible != 1 || dryReport.Deleted != 0 || dryReport.BytesReclaimed != 0 || dryReport.BytesReclaimable != oldOrphanSize {
		t.Fatalf("unexpected dry-run report: %+v", dryReport)
	}
	if exists, _, _ := blobs.StatBlob(ctx, oldOrphanSHA); !exists {
		t.Fatalf("expected dry-run not to delete oldOrphanSHA")
	}

	// 2. Live run with 3600s grace period: deletes only oldOrphanSHA.
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"gc", "blobs", "--grace-sec=3600", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("gc blobs failed (code=%d): stderr=%s", code, stderr.String())
	}
	var liveReport blobGCReport
	if err := json.Unmarshal(stdout.Bytes(), &liveReport); err != nil {
		t.Fatalf("decode live report: %v (raw=%q)", err, stdout.String())
	}
	if liveReport.DryRun || liveReport.Scanned != 3 || liveReport.Deleted != 1 || liveReport.BytesReclaimed != oldOrphanSize {
		t.Fatalf("unexpected live report: %+v", liveReport)
	}
	if exists, _, _ := blobs.StatBlob(ctx, oldOrphanSHA); exists {
		t.Fatalf("expected oldOrphanSHA to be deleted")
	}
	if exists, _, _ := blobs.StatBlob(ctx, refSHA); !exists {
		t.Fatalf("expected referenced refSHA to remain")
	}
	if exists, _, _ := blobs.StatBlob(ctx, freshOrphanSHA); !exists {
		t.Fatalf("expected freshOrphanSHA within grace period to remain")
	}

	// 3. Human output with --grace-sec=0 deletes freshOrphanSHA while keeping refSHA.
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"gc", "blobs", "--grace-sec=0"}, &stdout, &stderr); code != 0 {
		t.Fatalf("gc blobs --grace-sec=0 failed (code=%d): stderr=%s", code, stderr.String())
	}
	humanOut := stdout.String()
	if !strings.Contains(humanOut, "scanned:") || !strings.Contains(humanOut, "deleted:") || !strings.Contains(humanOut, "bytes_reclaimed:") {
		t.Fatalf("unexpected human gc output: %q", humanOut)
	}
	if exists, _, _ := blobs.StatBlob(ctx, freshOrphanSHA); exists {
		t.Fatalf("expected freshOrphanSHA to be deleted with --grace-sec=0")
	}
	if exists, _, _ := blobs.StatBlob(ctx, refSHA); !exists {
		t.Fatalf("expected referenced refSHA to remain after --grace-sec=0")
	}
}

func generateTestEd25519AuthorizedKey(t *testing.T, comment string) (authorizedKey string, fingerprint string) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatalf("ssh.NewPublicKey: %v", err)
	}
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub)))
	if comment != "" {
		line = line + " " + comment
	}
	return line, ssh.FingerprintSHA256(sshPub)
}

func generateTestDSAAuthorizedKey(t *testing.T) string {
	t.Helper()
	wire := ssh.Marshal(struct {
		KeyType string
		P, Q, G *big.Int
		Y       *big.Int
	}{
		KeyType: ssh.KeyAlgoDSA,
		P:       big.NewInt(17),
		Q:       big.NewInt(3),
		G:       big.NewInt(5),
		Y:       big.NewInt(7),
	})
	return ssh.KeyAlgoDSA + " " + base64.StdEncoding.EncodeToString(wire) + " legacy@dsa"
}

func TestUserAndSSHKeyCLI(t *testing.T) {
	ctx := context.Background()
	dataDir := filepath.Join(t.TempDir(), "user-cli-data")
	t.Setenv("VERSET_DATA_DIR", dataDir)
	t.Setenv("VERSET_HTTP_ADDR", "127.0.0.1:0")
	t.Setenv("VERSET_SSH_ADDR", "127.0.0.1:0")
	t.Setenv("VERSET_LOG_LEVEL", "error")
	t.Setenv("VERSET_TEST_ADMIN_PW", "SuperSecret123!")

	var stdout, stderr bytes.Buffer

	// user create via --password-env
	if code := run([]string{
		"user", "create",
		"--username=alice",
		"--display-name=Alice Dev",
		"--email=alice@example.com",
		"--role=admin",
		"--password-env=VERSET_TEST_ADMIN_PW",
		"--json",
	}, &stdout, &stderr); code != 0 {
		t.Fatalf("user create alice failed (code=%d): stderr=%s", code, stderr.String())
	}
	var aliceView userCLIView
	if err := json.Unmarshal(stdout.Bytes(), &aliceView); err != nil {
		t.Fatalf("decode user create json: %v", err)
	}
	if aliceView.Username != "alice" || aliceView.Role != domain.UserRoleAdmin || !aliceView.HasPassword {
		t.Fatalf("unexpected alice view: %+v", aliceView)
	}

	// user create via --password
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{
		"user", "create",
		"--username=bob",
		"--display-name=Bob Viewer",
		"--role=viewer",
		"--password=OldPassword!",
	}, &stdout, &stderr); code != 0 {
		t.Fatalf("user create bob failed (code=%d): stderr=%s", code, stderr.String())
	}

	// user list
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"user", "list", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("user list failed (code=%d): stderr=%s", code, stderr.String())
	}
	var listResp struct {
		Items []userCLIView `json:"items"`
		Count int           `json:"count"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &listResp); err != nil || listResp.Count != 2 {
		t.Fatalf("unexpected user list response: raw=%q err=%v", stdout.String(), err)
	}

	// user set-password
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{
		"user", "set-password",
		"--username=bob",
		"--password=NewPassword456!",
		"--json",
	}, &stdout, &stderr); code != 0 {
		t.Fatalf("user set-password failed (code=%d): stderr=%s", code, stderr.String())
	}

	// Verify bcrypt hashes directly in SQLite.
	_, store, err := openAndMigrateStore(ctx)
	if err != nil {
		t.Fatalf("openAndMigrateStore: %v", err)
	}
	aliceDB, err := store.GetUserByUsername(ctx, "alice")
	if err != nil || aliceDB.PasswordHash == nil || !auth.VerifyPassword(*aliceDB.PasswordHash, "SuperSecret123!") {
		t.Fatalf("alice password verification failed: err=%v user=%+v", err, aliceDB)
	}
	bobDB, err := store.GetUserByUsername(ctx, "bob")
	if err != nil || bobDB.PasswordHash == nil || !auth.VerifyPassword(*bobDB.PasswordHash, "NewPassword456!") || auth.VerifyPassword(*bobDB.PasswordHash, "OldPassword!") {
		t.Fatalf("bob updated password verification failed: err=%v", err)
	}
	_ = store.Close()

	// ssh-key add via --key and --key-file, rejecting ssh-dss and duplicates.
	key1, fp1 := generateTestEd25519AuthorizedKey(t, "alice@laptop")
	key2, fp2 := generateTestEd25519AuthorizedKey(t, "alice@workstation")
	dsaKey := generateTestDSAAuthorizedKey(t)

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"ssh-key", "add", "--username=alice", "--key=" + key1, "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("ssh-key add key1 failed (code=%d): stderr=%s", code, stderr.String())
	}

	key2Path := filepath.Join(t.TempDir(), "id_ed25519.pub")
	if err := os.WriteFile(key2Path, []byte(key2+"\n"), 0o600); err != nil {
		t.Fatalf("write key2 file: %v", err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"ssh-key", "add", "--username=alice", "--key-file=" + key2Path}, &stdout, &stderr); code != 0 {
		t.Fatalf("ssh-key add key2 via --key-file failed (code=%d): stderr=%s", code, stderr.String())
	}

	// Reject duplicate key.
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"ssh-key", "add", "--username=alice", "--key=" + key1}, &stdout, &stderr); code == 0 {
		t.Fatalf("expected duplicate ssh-key add to fail")
	}

	// Reject weak ssh-dss key.
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"ssh-key", "add", "--username=alice", "--key=" + dsaKey}, &stdout, &stderr); code == 0 {
		t.Fatalf("expected ssh-dss key add to be rejected")
	}
	if !strings.Contains(stderr.String(), "ssh-dss") {
		t.Fatalf("expected ssh-dss rejection reason, got stderr=%q", stderr.String())
	}

	// Verify SSH fingerprint lookup in SQLite works immediately for Git SSH gateway.
	_, store, err = openAndMigrateStore(ctx)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	matchedUser, err := store.GetUserBySSHKeyFingerprint(ctx, fp1)
	if err != nil || matchedUser.Username != "alice" {
		t.Fatalf("GetUserBySSHKeyFingerprint(fp1) = (%+v, %v), want alice", matchedUser, err)
	}
	_ = store.Close()

	// ssh-key list
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"ssh-key", "list", "--username=alice", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("ssh-key list failed (code=%d): stderr=%s", code, stderr.String())
	}
	var sshListResp struct {
		Count int `json:"count"`
		Items []struct {
			Index             int    `json:"index"`
			FingerprintSHA256 string `json:"fingerprint_sha256"`
		} `json:"items"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &sshListResp); err != nil || sshListResp.Count != 2 || sshListResp.Items[0].FingerprintSHA256 != fp1 || sshListResp.Items[1].FingerprintSHA256 != fp2 {
		t.Fatalf("unexpected ssh-key list output: raw=%q err=%v", stdout.String(), err)
	}

	// ssh-key remove by --index
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"ssh-key", "remove", "--username=alice", "--index=0", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("ssh-key remove --index=0 failed (code=%d): stderr=%s", code, stderr.String())
	}

	// ssh-key remove by --key
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"ssh-key", "remove", "--username=alice", "--key=" + key2, "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("ssh-key remove --key failed (code=%d): stderr=%s", code, stderr.String())
	}

	// Confirm 0 keys remain.
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"ssh-key", "list", "--username=alice", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("ssh-key list after remove failed: stderr=%s", stderr.String())
	}
	sshListResp.Count = -1
	if err := json.Unmarshal(stdout.Bytes(), &sshListResp); err != nil || sshListResp.Count != 0 {
		t.Fatalf("expected 0 ssh keys remaining, got raw=%q", stdout.String())
	}

	// user delete
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"user", "delete", "--username=bob", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("user delete bob failed (code=%d): stderr=%s", code, stderr.String())
	}
	_, store, err = openAndMigrateStore(ctx)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	_, err = store.GetUserByUsername(ctx, "bob")
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected bob deleted (ErrNotFound), got %v", err)
	}
	_ = store.Close()
}

func TestDeveloperClientCLICommands(t *testing.T) {
	type recordedReq struct {
		Method string
		Path   string
		Query  string
		Auth   string
		Body   map[string]any
	}

	var (
		mu       sync.Mutex
		recorded []recordedReq
	)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var decoded map[string]any
		if len(bytes.TrimSpace(raw)) > 0 {
			_ = json.Unmarshal(raw, &decoded)
		}
		mu.Lock()
		recorded = append(recorded, recordedReq{
			Method: r.Method,
			Path:   r.URL.Path,
			Query:  r.URL.RawQuery,
			Auth:   r.Header.Get("Authorization"),
			Body:   decoded,
		})
		mu.Unlock()

		if r.URL.Path == "/api/v1/repositories/acme/app/stacks/forbidden/close" {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":   "FORBIDDEN",
				"detail": "insufficient repository permission",
			})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":     true,
			"method": r.Method,
			"path":   r.URL.Path,
		})
	}))
	defer ts.Close()

	t.Setenv("VERSET_API_URL", ts.URL)
	t.Setenv("VERSET_TOKEN", "vsp_test_token_123")

	cases := []struct {
		name       string
		args       []string
		wantMethod string
		wantPath   string
		wantQuery  string
		wantBodyK  string
	}{
		{
			name:       "stack list",
			args:       []string{"stack", "list", "--repo=acme/app", "--status=open", "--limit=15"},
			wantMethod: http.MethodGet,
			wantPath:   "/api/v1/repositories/acme/app/stacks",
			wantQuery:  "limit=15&status=open",
		},
		{
			name:       "stack get",
			args:       []string{"stack", "get", "--repo=acme/app", "--stack-id=st-1"},
			wantMethod: http.MethodGet,
			wantPath:   "/api/v1/repositories/acme/app/stacks/st-1",
		},
		{
			name:       "stack close",
			args:       []string{"stack", "close", "--repo=acme/app", "--stack-id=st-1", "--reason=superseded"},
			wantMethod: http.MethodPost,
			wantPath:   "/api/v1/repositories/acme/app/stacks/st-1/close",
			wantBodyK:  "reason",
		},
		{
			name:       "stack reopen",
			args:       []string{"stack", "reopen", "--repo=acme/app", "--stack-id=st-1"},
			wantMethod: http.MethodPost,
			wantPath:   "/api/v1/repositories/acme/app/stacks/st-1/reopen",
		},
		{
			name:       "stack rebase",
			args:       []string{"stack", "rebase", "--repo=acme/app", "--stack-id=st-1"},
			wantMethod: http.MethodPost,
			wantPath:   "/api/v1/repositories/acme/app/stacks/st-1/rebase",
		},
		{
			name:       "stack merge",
			args:       []string{"stack", "merge", "--repo=acme/app", "--stack-id=st-1", "--strategy=rebase_serial", "--through=ch1"},
			wantMethod: http.MethodPost,
			wantPath:   "/api/v1/repositories/acme/app/stacks/st-1/merge",
			wantBodyK:  "through_jj_change_id",
		},
		{
			name:       "stack select",
			args:       []string{"stack", "select", "--repo=acme/app", "--stack-id=st-1", "--intent-id=in-1", "--rank=1"},
			wantMethod: http.MethodPost,
			wantPath:   "/api/v1/repositories/acme/app/stacks/st-1/select",
			wantBodyK:  "intent_id",
		},
		{
			name:       "intent list",
			args:       []string{"intent", "list", "--repo=acme/app", "--status=approved"},
			wantMethod: http.MethodGet,
			wantPath:   "/api/v1/repositories/acme/app/intents",
			wantQuery:  "status=approved",
		},
		{
			name:       "intent get",
			args:       []string{"intent", "get", "--repo=acme/app", "--intent-id=in-1"},
			wantMethod: http.MethodGet,
			wantPath:   "/api/v1/repositories/acme/app/intents/in-1",
		},
		{
			name:       "intent create",
			args:       []string{"intent", "create", "--repo=acme/app", "--title=Add Auth", "--spec=Spec text"},
			wantMethod: http.MethodPost,
			wantPath:   "/api/v1/repositories/acme/app/intents",
			wantBodyK:  "title",
		},
		{
			name:       "intent decide",
			args:       []string{"intent", "decide", "--repo=acme/app", "--intent-id=in-1", "--decision=approve", "--plan-version=2", "--comment=LGTM", "--grant-token-unlock"},
			wantMethod: http.MethodPost,
			wantPath:   "/api/v1/repositories/acme/app/intents/in-1/plan/decision",
			wantBodyK:  "decision",
		},
		{
			name:       "verify trigger",
			args:       []string{"verify", "trigger", "--repo=acme/app", "--stack-id=st-1", "--jj-change-id=ch1", "--runner=dagger", "--suite=unit"},
			wantMethod: http.MethodPost,
			wantPath:   "/api/v1/repositories/acme/app/verifications/trigger",
			wantBodyK:  "runner_kind",
		},
		{
			name:       "verify get",
			args:       []string{"verify", "get", "--repo=acme/app", "--bundle-id=vb-1"},
			wantMethod: http.MethodGet,
			wantPath:   "/api/v1/repositories/acme/app/verifications/vb-1",
		},
		{
			name:       "verify attestation get",
			args:       []string{"verify", "attestation", "--repo=acme/app", "--bundle-id=vb-1"},
			wantMethod: http.MethodGet,
			wantPath:   "/api/v1/repositories/acme/app/verifications/vb-1/attestation",
		},
		{
			name:       "verify attestation verify",
			args:       []string{"verify", "attestation", "--repo=acme/app", "--bundle-id=vb-1", "--verify"},
			wantMethod: http.MethodPost,
			wantPath:   "/api/v1/repositories/acme/app/verifications/vb-1/attestation/verify",
		},
		{
			name:       "release list",
			args:       []string{"release", "list", "--repo=acme/app"},
			wantMethod: http.MethodGet,
			wantPath:   "/api/v1/repositories/acme/app/releases",
		},
		{
			name:       "release create",
			args:       []string{"release", "create", "--repo=acme/app", "--tag=v1.0.0", "--name=Release 1.0", "--body=Notes", "--prerelease"},
			wantMethod: http.MethodPost,
			wantPath:   "/api/v1/repositories/acme/app/releases",
			wantBodyK:  "tag_name",
		},
		{
			name:       "release lock",
			args:       []string{"release", "lock", "--repo=acme/app", "--release-id=rel-1"},
			wantMethod: http.MethodPost,
			wantPath:   "/api/v1/repositories/acme/app/releases/rel-1/lock",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(tc.args, &stdout, &stderr)
			if code != 0 {
				t.Fatalf("%s exited %d: stderr=%s", tc.name, code, stderr.String())
			}
			mu.Lock()
			got := recorded[len(recorded)-1]
			mu.Unlock()
			if got.Method != tc.wantMethod || got.Path != tc.wantPath {
				t.Fatalf("%s request = %s %s, want %s %s", tc.name, got.Method, got.Path, tc.wantMethod, tc.wantPath)
			}
			if tc.wantQuery != "" && got.Query != tc.wantQuery {
				t.Fatalf("%s query = %q, want %q", tc.name, got.Query, tc.wantQuery)
			}
			if got.Auth != "Bearer vsp_test_token_123" {
				t.Fatalf("%s auth = %q, want Bearer token", tc.name, got.Auth)
			}
			if tc.wantBodyK != "" {
				if _, ok := got.Body[tc.wantBodyK]; !ok {
					t.Fatalf("%s expected body key %q in %+v", tc.name, tc.wantBodyK, got.Body)
				}
			}
		})
	}

	// Verify API error formatting returns non-zero exit code with problem details.
	var stdout, stderr bytes.Buffer
	if code := run([]string{"stack", "close", "--api-url=" + ts.URL, "--token=vsp_override", "--repo=acme/app", "--stack-id=forbidden"}, &stdout, &stderr); code == 0 {
		t.Fatalf("expected HTTP 403 to return non-zero exit code")
	}
	if !strings.Contains(stderr.String(), "HTTP 403") || !strings.Contains(stderr.String(), "FORBIDDEN") {
		t.Fatalf("expected RFC 9457 error detail in stderr, got %q", stderr.String())
	}
}

func TestMCPStdioRejectsInvalidTokensAndAdaptersWireNewPorts(t *testing.T) {
	ctx := context.Background()
	dataDir := filepath.Join(t.TempDir(), "mcp-stdio-data")
	t.Setenv("VERSET_DATA_DIR", dataDir)
	t.Setenv("VERSET_HTTP_ADDR", "127.0.0.1:0")
	t.Setenv("VERSET_SSH_ADDR", "127.0.0.1:0")
	t.Setenv("VERSET_LOG_LEVEL", "error")
	t.Setenv("VERSET_MCP_TOKEN", "")

	var stdout, stderr bytes.Buffer
	if code := run([]string{"mcp", "stdio"}, &stdout, &stderr); code == 0 {
		t.Fatalf("expected verset mcp stdio without token to fail")
	}

	// Human PAT (vsp_) must be rejected by mcp stdio before blocking on stdin.
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"mcp", "stdio", "--token=vsp_human_not_allowed"}, &stdout, &stderr); code == 0 {
		t.Fatalf("expected verset mcp stdio with vsp_ token to fail")
	}

	// Verify newWiredMCPService, repomapContextAdapter, jjCodeOwnersAdapter, and verifyTriggerAdapter.
	cfg, err := config.LoadFromEnv()
	if err != nil {
		t.Fatalf("LoadFromEnv: %v", err)
	}
	if err := cfg.EnsureDataDirs(); err != nil {
		t.Fatalf("EnsureDataDirs: %v", err)
	}
	store, err := sqlite.Open(ctx, cfg)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = store.Close() }()
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	blobs, err := sqlite.NewBlobStore(cfg.DataDir)
	if err != nil {
		t.Fatalf("NewBlobStore: %v", err)
	}
	repomapSvc := repomap.NewService(cfg, store, blobs)
	jjSvc, err := jjengine.NewEngine(ctx, cfg, store)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	tokSvc := auth.NewTokenServiceFromStore(store)
	signer, err := verify.LoadOrCreateAttestationSigner(cfg.EffectiveAttestationKeyPath())
	if err != nil {
		t.Fatalf("LoadOrCreateAttestationSigner: %v", err)
	}
	orch := verify.NewOrchestrator(cfg, store, blobs, jjSvc, nil,
		verify.WithTokenService(tokSvc),
		verify.WithOrchestratorConfig(buildOrchestratorConfig(cfg, store, signer)),
	)
	defer func() { _ = orch.Shutdown(ctx) }()

	mcpSvc, err := newWiredMCPService(cfg, store, blobs, tokSvc, jjSvc, repomapSvc, orch)
	if err != nil || mcpSvc == nil {
		t.Fatalf("newWiredMCPService failed: svc=%v err=%v", mcpSvc, err)
	}

	after := "ch-after"
	before := "ch-before"
	pr := buildMCPPatchRequest(vmcp.PatchRequest{RepoID: "repo-1"}, &after, &before)
	if pr.InsertAfterJJChangeID == nil || *pr.InsertAfterJJChangeID != after || pr.InsertBeforeJJChangeID == nil || *pr.InsertBeforeJJChangeID != before {
		t.Fatalf("buildMCPPatchRequest did not preserve InsertAfter/InsertBefore: %+v", pr)
	}
}

func TestServerPhaseBWiringMetricsSessionAndBlobGC(t *testing.T) {
	ctx := context.Background()
	dataDir := filepath.Join(t.TempDir(), "phaseb-serve-data")
	t.Setenv("VERSET_DATA_DIR", dataDir)
	t.Setenv("VERSET_HTTP_ADDR", "127.0.0.1:0")
	t.Setenv("VERSET_SSH_ADDR", "127.0.0.1:0")
	t.Setenv("VERSET_LOG_LEVEL", "info")
	t.Setenv("VERSET_BLOB_GC_INTERVAL_SEC", "1")
	t.Setenv("VERSET_BLOB_GC_GRACE_SEC", "0")

	// Pre-create a password-enabled admin user and an unreferenced blob to verify
	// both session login and the background Blob GC ticker inside runServe.
	var stdout, stderr bytes.Buffer
	if code := run([]string{
		"user", "create",
		"--username=srvadmin",
		"--display-name=Server Admin",
		"--role=admin",
		"--password=PhaseBPassword!1",
	}, &stdout, &stderr); code != 0 {
		t.Fatalf("user create failed: code=%d stderr=%s", code, stderr.String())
	}

	blobs, err := sqlite.NewBlobStore(dataDir)
	if err != nil {
		t.Fatalf("NewBlobStore: %v", err)
	}
	orphanSHA, _, err := blobs.PutBlob(ctx, bytes.NewReader([]byte("background-gc-target-blob")))
	if err != nil {
		t.Fatalf("PutBlob: %v", err)
	}

	serveCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var serveOut, serveErr safeBuffer
	errCh := make(chan error, 1)
	go func() {
		errCh <- runServe(serveCtx, nil, &serveOut, &serveErr)
	}()

	var httpAddr string
	listenDeadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(listenDeadline) {
		for _, line := range strings.Split(serveOut.String(), "\n") {
			if strings.Contains(line, "verset server listening") {
				var rec struct {
					HTTPAddr string `json:"http_addr"`
				}
				if json.Unmarshal([]byte(line), &rec) == nil && rec.HTTPAddr != "" {
					httpAddr = rec.HTTPAddr
				}
			}
		}
		if httpAddr != "" {
			break
		}
		select {
		case err := <-errCh:
			t.Fatalf("runServe exited prematurely: %v (stderr=%s)", err, serveErr.String())
		case <-time.After(25 * time.Millisecond):
		}
	}
	if httpAddr == "" {
		t.Fatalf("timed out waiting for http_addr in server logs:\n%s", serveOut.String())
	}
	baseURL := "http://" + httpAddr

	// 1. Verify Ed25519 attestation key was generated on startup.
	cfg, err := config.LoadFromEnv()
	if err != nil {
		t.Fatalf("LoadFromEnv: %v", err)
	}
	if _, err := os.Stat(cfg.EffectiveAttestationKeyPath()); err != nil {
		t.Fatalf("expected attestation key at %s: %v", cfg.EffectiveAttestationKeyPath(), err)
	}

	// 2. Verify Prometheus /metrics is mounted at root.
	resp, err := http.Get(baseURL + "/metrics")
	if err != nil {
		t.Fatalf("GET /metrics: %v", err)
	}
	metricsBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(metricsBody), "verset_http_requests_total") {
		t.Fatalf("GET /metrics = %d, body=%q", resp.StatusCode, string(metricsBody))
	}

	// 3. Verify SessionService login + cookie auth works end-to-end.
	loginBody := bytes.NewBufferString(`{"username":"srvadmin","password":"PhaseBPassword!1"}`)
	loginResp, err := http.Post(baseURL+"/api/v1/auth/login", "application/json", loginBody)
	if err != nil {
		t.Fatalf("POST /api/v1/auth/login: %v", err)
	}
	loginRaw, _ := io.ReadAll(loginResp.Body)
	_ = loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/auth/login = %d: %s", loginResp.StatusCode, string(loginRaw))
	}
	cookies := loginResp.Cookies()
	if len(cookies) == 0 {
		t.Fatalf("expected session cookies from /api/v1/auth/login")
	}
	sessReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/v1/auth/session", nil)
	for _, c := range cookies {
		sessReq.AddCookie(c)
	}
	sessResp, err := http.DefaultClient.Do(sessReq)
	if err != nil {
		t.Fatalf("GET /api/v1/auth/session: %v", err)
	}
	sessRaw, _ := io.ReadAll(sessResp.Body)
	_ = sessResp.Body.Close()
	if sessResp.StatusCode != http.StatusOK || !strings.Contains(string(sessRaw), "srvadmin") {
		t.Fatalf("GET /api/v1/auth/session = %d: %s", sessResp.StatusCode, string(sessRaw))
	}

	// 4. Wait up to 4s for the 1s background Blob GC ticker to reclaim orphanSHA.
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		exists, _, _ := blobs.StatBlob(ctx, orphanSHA)
		if !exists {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if exists, _, _ := blobs.StatBlob(ctx, orphanSHA); exists {
		t.Fatalf("expected background blob GC ticker to delete unreferenced blob %s", orphanSHA)
	}

	// 5. Verify graceful shutdown completes cleanly.
	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("runServe shutdown error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for runServe shutdown")
	}
}
