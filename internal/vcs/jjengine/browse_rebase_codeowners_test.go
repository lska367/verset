package jjengine_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/vcs/jjengine"
)

func seedMainForBrowseTest(t *testing.T, h *testHarness, files map[string]string) string {
	t.Helper()
	work := cloneWorkDir(t, h.bareGitDir())
	runGitLocal(t, work, "checkout", "-B", "main")
	for rel, content := range files {
		writeWorkFile(t, work, rel, content)
	}
	runGitLocal(t, work, "add", ".")
	runGitLocal(t, work, "commit", "-m", "Initial commit")
	if _, err := h.simulateDirectPush(work, "HEAD:refs/heads/main", "refs/heads/main", jjengine.ZeroOID, nil, nil); err != nil {
		t.Fatalf("seed main push: %v", err)
	}
	return work
}

func pushBranchDirectNoHook(t *testing.T, h *testHarness, work, branch string) {
	t.Helper()
	oldOID := jjengine.ZeroOID
	if out, err := exec.Command("git", "-C", h.bareGitDir(), "rev-parse", "--verify", "--quiet", "refs/heads/"+branch).Output(); err == nil {
		if trimmed := strings.TrimSpace(string(out)); trimmed != "" {
			oldOID = trimmed
		}
	}
	if _, err := h.simulateDirectPush(work, "HEAD:refs/heads/"+branch, "refs/heads/"+branch, oldOID, nil, nil); err != nil {
		t.Fatalf("push %s: %v", branch, err)
	}
}

func TestBrowse_TreeFileBranchesTagsCommitsBlameCompareArchive(t *testing.T) {
	h := newTestHarness(t)
	seedWork := seedMainForBrowseTest(t, h, map[string]string{
		"README.md":           "# Verset Browser\nline two\n",
		"src/main.go":         "package main\n\nfunc main() {\n\tprintln(\"v1\")\n}\n",
		"assets/logo.bin":     "PNG\x00\x01\x02binarydata",
		"docs/guide/intro.md": "Intro guide\n",
	})

	// Add a second commit touching src/main.go and README.md so blame & log have multiple commits.
	writeWorkFile(t, seedWork, "src/main.go", "package main\n\nfunc main() {\n\tprintln(\"v2\")\n\tprintln(\"extra\")\n}\n")
	writeWorkFile(t, seedWork, "docs/changelog.md", "v1.0\n")
	runGitLocal(t, seedWork, "add", ".")
	runGitLocal(t, seedWork, "commit", "-m", "Update main output\n\nDetailed commit body.")
	pushBranchDirectNoHook(t, h, seedWork, "main")
	c2SHA := runGitLocal(t, seedWork, "rev-parse", "HEAD")

	// Also verify repoPath works across repoID, base dir, AND bare repo.git path.
	baseDir := filepath.Join(h.cfg.ReposDir(), h.repo.ID)
	bareDir := filepath.Join(baseDir, "repo.git")

	// 1. ListTree at root and nested dir.
	rootEntries, err := h.engine.ListTree(h.ctx, h.repo.ID, "main", "")
	if err != nil {
		t.Fatalf("ListTree root: %v", err)
	}
	if len(rootEntries) != 4 {
		t.Fatalf("root entries = %d, want 4: %+v", len(rootEntries), rootEntries)
	}
	// Directories must sort before files.
	if rootEntries[0].Type != "tree" || rootEntries[3].Name != "README.md" || rootEntries[3].Type != "blob" {
		t.Fatalf("unexpected tree sort/entries: %+v", rootEntries)
	}
	docsEntries, err := h.engine.ListTree(h.ctx, baseDir, "main", "docs")
	if err != nil {
		t.Fatalf("ListTree docs: %v", err)
	}
	if len(docsEntries) != 2 || docsEntries[0].Path != "docs/guide" || docsEntries[1].Path != "docs/changelog.md" {
		t.Fatalf("unexpected docs entries: %+v", docsEntries)
	}

	// Path-traversal & flag-injection rejection.
	for _, badPath := range []string{"../etc", "docs/../../etc", "--all"} {
		if _, err := h.engine.ListTree(h.ctx, bareDir, "main", badPath); !errors.Is(err, domain.ErrInvalidInput) {
			t.Fatalf("ListTree(%q) err = %v, want ErrInvalidInput", badPath, err)
		}
	}
	for _, badRef := range []string{"--all", "main..HEAD", "-v"} {
		if _, err := h.engine.ListTree(h.ctx, bareDir, badRef, ""); !errors.Is(err, domain.ErrInvalidInput) {
			t.Fatalf("ListTree ref(%q) err = %v, want ErrInvalidInput", badRef, err)
		}
	}

	// 2. ReadFile: text, truncated, binary, missing.
	blob, err := h.engine.ReadFile(h.ctx, bareDir, "main", "src/main.go", 4096)
	if err != nil {
		t.Fatalf("ReadFile src/main.go: %v", err)
	}
	if blob.IsBinary || blob.Truncated || !strings.Contains(blob.Content, "println(\"v2\")") || blob.SHA == "" {
		t.Fatalf("unexpected text blob: %+v", blob)
	}
	truncBlob, err := h.engine.ReadFile(h.ctx, h.repo.ID, "main", "src/main.go", 12)
	if err != nil {
		t.Fatalf("ReadFile truncated: %v", err)
	}
	if !truncBlob.Truncated || len(truncBlob.Content) != 12 || truncBlob.Size <= 12 {
		t.Fatalf("expected truncated blob len=12, got %+v", truncBlob)
	}
	binBlob, err := h.engine.ReadFile(h.ctx, h.repo.ID, "main", "assets/logo.bin", 4096)
	if err != nil {
		t.Fatalf("ReadFile binary: %v", err)
	}
	if !binBlob.IsBinary || binBlob.Content != "" || binBlob.Size == 0 {
		t.Fatalf("expected binary blob with empty content, got %+v", binBlob)
	}
	if _, err := h.engine.ReadFile(h.ctx, h.repo.ID, "main", "does/not/exist.txt", 1024); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("ReadFile missing err = %v, want ErrNotFound", err)
	}

	// 3. Branches: List, Create, duplicate conflict, Delete (reject default, allow feature).
	branches, err := h.engine.ListBranches(h.ctx, h.repo.ID)
	if err != nil {
		t.Fatalf("ListBranches: %v", err)
	}
	if len(branches) != 1 || branches[0].Name != "main" || !branches[0].IsDefault || branches[0].CommitSHA != c2SHA {
		t.Fatalf("unexpected initial branches: %+v", branches)
	}
	createdBr, err := h.engine.CreateBranch(h.ctx, h.repo.ID, "feat/browser", "main")
	if err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	if createdBr.Name != "feat/browser" || createdBr.CommitSHA != c2SHA {
		t.Fatalf("unexpected created branch: %+v", createdBr)
	}
	if _, err := h.engine.CreateBranch(h.ctx, h.repo.ID, "feat/browser", "main"); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("duplicate CreateBranch err = %v, want ErrConflict", err)
	}
	if err := h.engine.DeleteBranch(h.ctx, h.repo.ID, "main"); !errors.Is(err, jjengine.ErrBranchProtected) {
		t.Fatalf("DeleteBranch(main) err = %v, want ErrBranchProtected", err)
	}
	if err := h.engine.DeleteBranch(h.ctx, h.repo.ID, "feat/browser"); err != nil {
		t.Fatalf("DeleteBranch(feat/browser): %v", err)
	}

	// 4. Tags: lightweight, annotated, immutable lock protection, delete.
	lwTag, err := h.engine.CreateTag(h.ctx, h.repo.ID, "v0.1.0", "main", "", "", "")
	if err != nil {
		t.Fatalf("CreateTag lightweight: %v", err)
	}
	if lwTag.IsAnnotated || lwTag.CommitSHA != c2SHA {
		t.Fatalf("unexpected lightweight tag: %+v", lwTag)
	}
	annTag, err := h.engine.CreateTag(h.ctx, h.repo.ID, "v1.0.0", "main", "First stable release", "Alice", "alice@verset.dev")
	if err != nil {
		t.Fatalf("CreateTag annotated: %v", err)
	}
	if !annTag.IsAnnotated || annTag.CommitSHA != c2SHA || annTag.ObjectSHA == c2SHA {
		t.Fatalf("unexpected annotated tag: %+v", annTag)
	}
	tags, err := h.engine.ListTags(h.ctx, h.repo.ID)
	if err != nil || len(tags) != 2 {
		t.Fatalf("ListTags = %+v, err=%v", tags, err)
	}

	// Lock v1.0.0 as immutable release -> DeleteTag MUST reject with ErrReleaseImmutable.
	now := domain.NowUTC()
	rel := &domain.Release{
		ReleaseID:       domain.MustNewID(),
		RepoID:          h.repo.ID,
		TagName:         "v1.0.0",
		TargetCommitish: "main",
		Name:            "v1.0.0",
		CreatedByUserID: h.user.ID,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := h.store.CreateRelease(h.ctx, rel); err != nil {
		t.Fatalf("CreateRelease: %v", err)
	}
	if err := h.store.LockReleaseImmutable(h.ctx, rel.ReleaseID, "att-sha"); err != nil {
		t.Fatalf("LockReleaseImmutable: %v", err)
	}
	if err := h.engine.DeleteTag(h.ctx, h.repo.ID, "v1.0.0"); !errors.Is(err, domain.ErrReleaseImmutable) {
		t.Fatalf("DeleteTag immutable err = %v, want ErrReleaseImmutable", err)
	}
	if err := h.engine.DeleteTag(h.ctx, h.repo.ID, "v0.1.0"); err != nil {
		t.Fatalf("DeleteTag v0.1.0: %v", err)
	}

	// 5. ListCommits with pathFilter and pagination.
	allCommits, err := h.engine.ListCommits(h.ctx, h.repo.ID, "main", "", 10, 0)
	if err != nil || len(allCommits) != 2 {
		t.Fatalf("ListCommits all = %+v, err=%v", allCommits, err)
	}
	if allCommits[0].Subject != "Update main output" || !strings.Contains(allCommits[0].Body, "Detailed commit body.") {
		t.Fatalf("unexpected commit[0]: %+v", allCommits[0])
	}
	paged, err := h.engine.ListCommits(h.ctx, h.repo.ID, "main", "", 1, 1)
	if err != nil || len(paged) != 1 || paged[0].SHA == allCommits[0].SHA {
		t.Fatalf("ListCommits paginated = %+v, err=%v", paged, err)
	}
	filtered, err := h.engine.ListCommits(h.ctx, h.repo.ID, "main", "docs/changelog.md", 10, 0)
	if err != nil || len(filtered) != 1 || filtered[0].SHA != c2SHA {
		t.Fatalf("ListCommits pathFilter = %+v, err=%v", filtered, err)
	}

	// 6. BlameFile across 2 commits.
	blameLines, err := h.engine.BlameFile(h.ctx, h.repo.ID, "main", "src/main.go")
	if err != nil {
		t.Fatalf("BlameFile: %v", err)
	}
	if len(blameLines) != 6 {
		t.Fatalf("BlameFile len = %d, want 6: %+v", len(blameLines), blameLines)
	}
	if blameLines[0].CommitSHA == c2SHA || blameLines[3].CommitSHA != c2SHA || !strings.Contains(blameLines[3].Content, "v2") {
		t.Fatalf("unexpected blame attribution: line1=%+v line4=%+v", blameLines[0], blameLines[3])
	}

	// 7. CompareRefs across diverged branch.
	runGitLocal(t, seedWork, "checkout", "-b", "feat/compare")
	writeWorkFile(t, seedWork, "src/feature.go", "package main\nfunc Feature() {}\n")
	runGitLocal(t, seedWork, "add", "src/feature.go")
	runGitLocal(t, seedWork, "commit", "-m", "Add feature")
	pushBranchDirectNoHook(t, h, seedWork, "feat/compare")
	runGitLocal(t, seedWork, "checkout", "main")
	writeWorkFile(t, seedWork, "README.md", "# Verset Browser\nline two\nmain ahead\n")
	runGitLocal(t, seedWork, "add", "README.md")
	runGitLocal(t, seedWork, "commit", "-m", "Advance main")
	pushBranchDirectNoHook(t, h, seedWork, "main")

	cmpRes, err := h.engine.CompareRefs(h.ctx, h.repo.ID, "main", "feat/compare")
	if err != nil {
		t.Fatalf("CompareRefs: %v", err)
	}
	if cmpRes.AheadBy != 1 || cmpRes.BehindBy != 1 || cmpRes.MergeBase != c2SHA {
		t.Fatalf("unexpected compare counts: ahead=%d behind=%d mergeBase=%s want 1/1/%s", cmpRes.AheadBy, cmpRes.BehindBy, cmpRes.MergeBase, c2SHA)
	}
	if len(cmpRes.Commits) != 1 || cmpRes.Commits[0].Subject != "Add feature" {
		t.Fatalf("unexpected compare commits: %+v", cmpRes.Commits)
	}
	if len(cmpRes.Files) == 0 || !strings.Contains(cmpRes.UnifiedDiff, "src/feature.go") {
		t.Fatalf("unexpected compare diff: files=%+v diff=%q", cmpRes.Files, cmpRes.UnifiedDiff)
	}

	// 8. ArchiveRef: tar.gz and zip.
	var targzBuf bytes.Buffer
	if err := h.engine.ArchiveRef(h.ctx, h.repo.ID, "main", "tar.gz", &targzBuf); err != nil {
		t.Fatalf("ArchiveRef tar.gz: %v", err)
	}
	gzr, err := gzip.NewReader(&targzBuf)
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	tr := tar.NewReader(gzr)
	var tarFiles []string
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("tar.Next: %v", err)
		}
		tarFiles = append(tarFiles, hdr.Name)
	}
	_ = gzr.Close()
	if !slices.Contains(tarFiles, "README.md") || !slices.Contains(tarFiles, "src/main.go") {
		t.Fatalf("tar.gz archive missing expected files: %v", tarFiles)
	}

	var zipBuf bytes.Buffer
	if err := h.engine.ArchiveRef(h.ctx, h.repo.ID, "main", "zip", &zipBuf); err != nil {
		t.Fatalf("ArchiveRef zip: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBuf.Bytes()), int64(zipBuf.Len()))
	if err != nil {
		t.Fatalf("zip.NewReader: %v", err)
	}
	var zipFiles []string
	for _, f := range zr.File {
		zipFiles = append(zipFiles, f.Name)
	}
	if !slices.Contains(zipFiles, "README.md") || !slices.Contains(zipFiles, "docs/changelog.md") {
		t.Fatalf("zip archive missing expected files: %v", zipFiles)
	}
	if err := h.engine.ArchiveRef(h.ctx, h.repo.ID, "main", "rar", &zipBuf); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("ArchiveRef invalid format err = %v, want ErrInvalidInput", err)
	}
}

func TestRebaseStackOntoTrunk_CleanConflictAndRollback(t *testing.T) {
	h := newTestHarness(t)
	seedWork := seedMainForBrowseTest(t, h, map[string]string{
		"README.md":   "# Rebase Test\n",
		"shared.txt":  "base line\n",
		"src/base.go": "package src\n",
	})

	// Create a 2-change stack off initial main using ApplyPatch.
	intent := h.createApprovedIntent("Stack rebase test")
	claims := h.newAgentClaims(&intent.ID, []string{"src/**", "shared.txt"}, domain.TaintClean)

	c1, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:          h.repo.ID,
		IntentID:        &intent.ID,
		Title:           "change 1: add alpha",
		PatchMode:       "file_ops",
		FileOps:         []jjengine.FileOp{{Op: "upsert", Path: "src/alpha.go", Content: "package src\nfunc Alpha() {}\n"}},
		Claims:          claims,
		OperatorID:      h.user.ID,
		AgentIdentityID: &h.agent.ID,
	})
	if err != nil {
		t.Fatalf("ApplyPatch c1: %v", err)
	}
	c2, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:          h.repo.ID,
		IntentID:        &intent.ID,
		StackID:         &c1.StackID,
		Title:           "change 2: add beta",
		PatchMode:       "file_ops",
		FileOps:         []jjengine.FileOp{{Op: "upsert", Path: "src/beta.go", Content: "package src\nfunc Beta() {}\n"}},
		Claims:          claims,
		OperatorID:      h.user.ID,
		AgentIdentityID: &h.agent.ID,
	})
	if err != nil {
		t.Fatalf("ApplyPatch c2: %v", err)
	}

	// Advance main on a non-conflicting file so clean rebase succeeds.
	writeWorkFile(t, seedWork, "README.md", "# Rebase Test (updated trunk)\n")
	runGitLocal(t, seedWork, "add", "README.md")
	runGitLocal(t, seedWork, "commit", "-m", "Trunk advance non-conflicting")
	pushBranchDirectNoHook(t, h, seedWork, "main")
	newTrunkSHA := runGitLocal(t, seedWork, "rev-parse", "HEAD")

	rebaseRes, err := h.engine.RebaseStackOntoTrunk(h.ctx, h.repo.ID, "main", []string{c1.JJChangeID, c2.JJChangeID})
	if err != nil {
		t.Fatalf("RebaseStackOntoTrunk clean: %v", err)
	}
	if rebaseRes.HasConflicts || rebaseRes.TrunkHeadSHA != newTrunkSHA || len(rebaseRes.Changes) != 2 {
		t.Fatalf("unexpected clean rebase result: %+v", rebaseRes)
	}
	if rebaseRes.Changes[0].JJChangeID != c1.JJChangeID || rebaseRes.Changes[0].NewCommitSHA == c1.CommitSHA {
		t.Fatalf("expected c1 rebased to new commit SHA: old=%s new=%+v", c1.CommitSHA, rebaseRes.Changes[0])
	}
	if !slices.Contains(rebaseRes.Changes[0].ChangedFiles, "src/alpha.go") {
		t.Fatalf("expected c1 ChangedFiles to contain src/alpha.go, got %v", rebaseRes.Changes[0].ChangedFiles)
	}
	if !slices.Contains(rebaseRes.Changes[1].ChangedFiles, "src/beta.go") {
		t.Fatalf("expected c2 ChangedFiles to contain src/beta.go, got %v", rebaseRes.Changes[1].ChangedFiles)
	}

	// Now create a conflicting stack touching shared.txt, advance trunk on shared.txt, and rebase -> HasConflicts=true.
	confCh, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:          h.repo.ID,
		IntentID:        &intent.ID,
		Title:           "change: edit shared.txt",
		PatchMode:       "file_ops",
		FileOps:         []jjengine.FileOp{{Op: "upsert", Path: "shared.txt", Content: "stack version\n"}},
		Claims:          claims,
		OperatorID:      h.user.ID,
		AgentIdentityID: &h.agent.ID,
	})
	if err != nil {
		t.Fatalf("ApplyPatch conflict change: %v", err)
	}

	writeWorkFile(t, seedWork, "shared.txt", "trunk conflicting version\n")
	runGitLocal(t, seedWork, "add", "shared.txt")
	runGitLocal(t, seedWork, "commit", "-m", "Trunk conflicting edit to shared.txt")
	pushBranchDirectNoHook(t, h, seedWork, "main")

	confRes, err := h.engine.RebaseStackOntoTrunk(h.ctx, h.repo.ID, "main", []string{confCh.JJChangeID})
	if err != nil {
		t.Fatalf("RebaseStackOntoTrunk conflict: %v", err)
	}
	if !confRes.HasConflicts || len(confRes.Changes) != 1 || !confRes.Changes[0].HasConflicts {
		t.Fatalf("expected conflict status from jj rebase, got %+v", confRes)
	}
	if !slices.Contains(confRes.Changes[0].ConflictFiles, "shared.txt") {
		t.Fatalf("expected shared.txt in ConflictFiles, got %v", confRes.Changes[0].ConflictFiles)
	}

	// Unexpected failure (unknown change ID) rolls back cleanly without leaving tx_journal.json behind.
	if _, err := h.engine.RebaseStackOntoTrunk(h.ctx, h.repo.ID, "main", []string{"zzzzzzzzzzzz"}); err == nil {
		t.Fatalf("expected error rebasing non-existent change ID")
	}
	journalPath := filepath.Join(h.cfg.ReposDir(), h.repo.ID, "tx_journal.json")
	if _, err := os.Stat(journalPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected tx_journal.json cleaned up on rollback, stat err=%v", err)
	}
}

func TestCodeOwners_PrecedenceAndMatchingSemantics(t *testing.T) {
	// 1. Pure matcher tests covering GitHub CODEOWNERS semantics (last-match-wins).
	co := jjengine.ParseCodeOwners(`
# Global fallback
* @global-owner @team-default

# Extensions anywhere
*.go @go-team
*.js @frontend-team

# Anchored directory vs direct children
/docs/ @docs-team
docs/* @docs-root-only

# Unanchored directory name matches anywhere
apps/ @apps-team

# Recursive middle glob
doc/**/*.pdf @pdf-team

# Escaped space in path
notes/my\ file.md @notes-owner # inline comment

# Explicit unowning rule clears previous owners
docs/generated/
`, ".github/CODEOWNERS", "main")

	cases := map[string][]string{
		"README.md":             {"@global-owner", "@team-default"},
		"internal/vcs/a.go":     {"@go-team"},
		"web/src/app.js":        {"@frontend-team"},
		"docs/readme.md":        {"@docs-root-only"},
		"docs/sub/deep.md":      {"@docs-team"},
		"a/docs/sub/deep.md":    {"@global-owner", "@team-default"},
		"apps/web/index.ts":     {"@apps-team"},
		"pkg/apps/cli/main.py":  {"@apps-team"},
		"doc/a/b/manual.pdf":    {"@pdf-team"},
		"notes/my file.md":      {"@notes-owner"},
		"docs/generated/api.md": nil,
	}
	for path, want := range cases {
		got := co.MatchPath(path)
		if !slices.Equal(got, want) {
			t.Errorf("MatchPath(%q) = %v, want %v", path, got, want)
		}
	}

	matchedMap := co.MatchPaths([]string{"internal/vcs/a.go", "docs/generated/api.md", "notes/my file.md"})
	if len(matchedMap) != 2 || !slices.Equal(matchedMap["internal/vcs/a.go"], []string{"@go-team"}) {
		t.Fatalf("unexpected MatchPaths result: %+v", matchedMap)
	}
	reqOwners := co.RequiredOwners([]string{"internal/vcs/a.go", "notes/my file.md", "pkg/a.go"})
	wantReq := []string{"@go-team", "@notes-owner"}
	if !slices.Equal(reqOwners, wantReq) {
		t.Fatalf("RequiredOwners = %v, want %v", reqOwners, wantReq)
	}

	// 2. Repository loading precedence: .github/CODEOWNERS > CODEOWNERS > docs/CODEOWNERS.
	h := newTestHarness(t)
	seedWork := seedMainForBrowseTest(t, h, map[string]string{
		"README.md": "hi\n",
	})

	// No CODEOWNERS -> ErrNotFound from LoadCodeOwners, empty slice from MatchOwnersForPaths.
	if _, err := h.engine.LoadCodeOwners(h.ctx, h.repo.ID, "main"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("LoadCodeOwners missing err = %v, want ErrNotFound", err)
	}
	if owners, err := h.engine.MatchOwnersForPaths(h.ctx, h.repo.ID, "main", []string{"README.md"}); err != nil || len(owners) != 0 {
		t.Fatalf("MatchOwnersForPaths missing = %v, err=%v", owners, err)
	}

	// docs/CODEOWNERS lowest precedence.
	writeWorkFile(t, seedWork, "docs/CODEOWNERS", "* @from-docs\n")
	runGitLocal(t, seedWork, "add", ".")
	runGitLocal(t, seedWork, "commit", "-m", "Add docs/CODEOWNERS")
	pushBranchDirectNoHook(t, h, seedWork, "main")
	loaded, err := h.engine.LoadCodeOwners(h.ctx, h.repo.ID, "main")
	if err != nil || loaded.Path != "docs/CODEOWNERS" {
		t.Fatalf("LoadCodeOwners docs = %+v, err=%v", loaded, err)
	}

	// Root CODEOWNERS overrides docs/CODEOWNERS.
	writeWorkFile(t, seedWork, "CODEOWNERS", "* @from-root\n")
	runGitLocal(t, seedWork, "add", ".")
	runGitLocal(t, seedWork, "commit", "-m", "Add root CODEOWNERS")
	pushBranchDirectNoHook(t, h, seedWork, "main")
	loaded, err = h.engine.LoadCodeOwners(h.ctx, h.repo.ID, "main")
	if err != nil || loaded.Path != "CODEOWNERS" {
		t.Fatalf("LoadCodeOwners root = %+v, err=%v", loaded, err)
	}

	// .github/CODEOWNERS highest precedence.
	writeWorkFile(t, seedWork, ".github/CODEOWNERS", "*.go @from-github\n")
	runGitLocal(t, seedWork, "add", ".")
	runGitLocal(t, seedWork, "commit", "-m", "Add .github/CODEOWNERS")
	pushBranchDirectNoHook(t, h, seedWork, "main")
	loaded, err = h.engine.LoadCodeOwners(h.ctx, h.repo.ID, "main")
	if err != nil || loaded.Path != ".github/CODEOWNERS" {
		t.Fatalf("LoadCodeOwners .github = %+v, err=%v", loaded, err)
	}
	owners, err := h.engine.MatchOwnersForPaths(h.ctx, h.repo.ID, "main", []string{"cmd/main.go"})
	if err != nil || !slices.Equal(owners, []string{"@from-github"}) {
		t.Fatalf("MatchOwnersForPaths = %v, err=%v", owners, err)
	}
}
