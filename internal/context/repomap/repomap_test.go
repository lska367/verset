package repomap_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/verset-dev/verset/internal/config"
	"github.com/verset-dev/verset/internal/context/repomap"
	"github.com/verset-dev/verset/internal/domain"
	"github.com/verset-dev/verset/internal/store/sqlite"
)

type countingExtractor struct {
	inner repomap.SymbolExtractor
	calls *atomic.Int32
}

func (c *countingExtractor) Name() string { return c.inner.Name() }
func (c *countingExtractor) Match(relPath string) (string, bool) {
	return c.inner.Match(relPath)
}
func (c *countingExtractor) Extract(ctx context.Context, relPath string, content []byte) (*repomap.ExtractedFile, error) {
	c.calls.Add(1)
	return c.inner.Extract(ctx, relPath, content)
}

type repomapHarness struct {
	t      *testing.T
	ctx    context.Context
	cfg    *config.Config
	store  *sqlite.Store
	blobs  *sqlite.BlobStore
	user   *domain.User
	repo   *domain.Repository
	work   string
	calls  *atomic.Int32
	svc    *repomap.Service
}

func newRepomapHarness(t *testing.T) *repomapHarness {
	t.Helper()
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.DefaultConfig()
	cfg.DataDir = filepath.Join(tmpDir, "data")
	cfg.SQLiteBusyTimeoutMS = 5000
	if err := cfg.EnsureDataDirs(); err != nil {
		t.Fatalf("EnsureDataDirs: %v", err)
	}

	store, err := sqlite.Open(ctx, cfg)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("store.Migrate: %v", err)
	}

	blobs, err := sqlite.NewBlobStoreFromConfig(cfg)
	if err != nil {
		t.Fatalf("NewBlobStoreFromConfig: %v", err)
	}

	now := domain.NowUTC()
	user := &domain.User{
		ID:                domain.MustNewID(),
		Username:          "alice",
		Email:             "alice@verset.local",
		DisplayName:       "Alice",
		Role:              domain.UserRoleAdmin,
		IsActive:          true,
		SSHPublicKeysJSON: "[]",
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := store.CreateUser(ctx, user); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	repoID := domain.MustNewID()
	bareDir := filepath.Join(cfg.ReposDir(), repoID, "repo.git")
	if err := os.MkdirAll(filepath.Dir(bareDir), 0o750); err != nil {
		t.Fatal(err)
	}
	runGit(t, tmpDir, "init", "--bare", "--initial-branch=main", bareDir)

	workDir := filepath.Join(tmpDir, "work")
	runGit(t, tmpDir, "clone", bareDir, workDir)
	runGit(t, workDir, "checkout", "-B", "main")
	runGit(t, workDir, "config", "user.name", "Alice")
	runGit(t, workDir, "config", "user.email", "alice@verset.local")

	repo := &domain.Repository{
		ID:               repoID,
		OwnerID:          user.ID,
		OwnerSlug:        user.Username,
		Name:             "platform",
		Description:      "repomap test repo",
		Visibility:       domain.VisibilityPrivate,
		DefaultBranch:    "main",
		StorageRelPath:   "repos/" + repoID,
		PolicyJSON:       "{}",
		MirrorAuthKind:   domain.MirrorAuthNone,
		MirrorLastStatus: domain.MirrorSyncNever,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := store.CreateRepository(ctx, repo); err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}

	var calls atomic.Int32
	reg := repomap.NewExtractorRegistry(
		&countingExtractor{inner: repomap.NewGoExtractor(), calls: &calls},
		&countingExtractor{inner: repomap.NewTSExtractor(), calls: &calls},
		&countingExtractor{inner: repomap.NewPythonExtractor(), calls: &calls},
		&countingExtractor{inner: repomap.NewRustExtractor(), calls: &calls},
		&countingExtractor{inner: repomap.NewGenericExtractor(), calls: &calls},
	)
	svc := repomap.NewService(cfg, store, blobs, repomap.WithRegistry(reg))

	return &repomapHarness{
		t:     t,
		ctx:   ctx,
		cfg:   cfg,
		store: store,
		blobs: blobs,
		user:  user,
		repo:  repo,
		work:  workDir,
		calls: &calls,
		svc:   svc,
	}
}

func (h *repomapHarness) bareDir() string {
	return filepath.Join(h.cfg.ReposDir(), h.repo.ID, "repo.git")
}

func (h *repomapHarness) commitFiles(files map[string]string, msg string) (commitSHA, treeSHA string) {
	h.t.Helper()
	for rel, content := range files {
		full := filepath.Join(h.work, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			h.t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			h.t.Fatal(err)
		}
	}
	runGit(h.t, h.work, "add", "-A")
	runGit(h.t, h.work, "commit", "-m", msg)
	runGit(h.t, h.work, "push", "origin", "main")
	commitSHA = runGit(h.t, h.work, "rev-parse", "HEAD")
	treeSHA = runGit(h.t, h.work, "rev-parse", "HEAD^{tree}")
	return commitSHA, treeSHA
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Alice",
		"GIT_AUTHOR_EMAIL=alice@verset.local",
		"GIT_COMMITTER_NAME=Alice",
		"GIT_COMMITTER_EMAIL=alice@verset.local",
		"GIT_TERMINAL_PROMPT=0",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git -C %s %v failed: %v\n%s", dir, args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func hasSymbol(syms []repomap.RepoMapSymbol, kind, name string) bool {
	for _, s := range syms {
		if (kind == "" || s.Kind == kind) && s.Name == name {
			return true
		}
	}
	return false
}

func hasAnySymbolNamed(syms []repomap.RepoMapSymbol, substr string) bool {
	for _, s := range syms {
		if strings.Contains(s.Name, substr) {
			return true
		}
	}
	return false
}

func TestExtractors_MultiLanguageAndCommentStringIsolation(t *testing.T) {
	ctx := context.Background()
	reg := repomap.DefaultExtractorRegistry()

	// 1. Go source with fake declarations inside comments & string literals.
	goSrc := `package auth

import (
	"context"
	"github.com/verset-dev/verset/internal/domain"
)

// func FakeLineComment() error
/*
type FakeBlockComment struct {}
func FakeInsideBlock() {}
*/
const noise = "func FakeInString() {} \n type FakeStruct struct {}"

type Authorizer interface {
	VerifyToken(ctx context.Context, raw string) (*domain.TokenClaims, error)
}

type TokenService struct {
	issuer string
}

func NewTokenService(issuer string) *TokenService {
	return &TokenService{issuer: issuer}
}

func (s *TokenService) VerifyToken(ctx context.Context, raw string) (*domain.TokenClaims, error) {
	return nil, nil
}
`
	goRes, err := reg.Extract(ctx, "internal/auth/service.go", []byte(goSrc))
	if err != nil {
		t.Fatalf("Go Extract failed: %v", err)
	}
	if goRes.Language != "go" ||
		!hasSymbol(goRes.Symbols, "package", "auth") ||
		!hasSymbol(goRes.Symbols, "interface", "Authorizer") ||
		!hasSymbol(goRes.Symbols, "struct", "TokenService") ||
		!hasSymbol(goRes.Symbols, "func", "NewTokenService") ||
		!hasSymbol(goRes.Symbols, "method", "VerifyToken") {
		t.Fatalf("missing Go symbols: %+v", goRes.Symbols)
	}
	if hasAnySymbolNamed(goRes.Symbols, "Fake") {
		t.Fatalf("Go extractor leaked fake symbols from comments/strings: %+v", goRes.Symbols)
	}

	// 2. TypeScript with template literals, regexes, block comments, classes & arrow funcs.
	tsSrc := `import { AuthClient } from './auth';

// import { FakeLine } from './fake_line_comment';
// export function FakeTSLine() {}
/*
import { FakeBlock } from './fake_block_comment';
export class FakeTSBlock {
  fakeMethod() {}
}
*/
const tpl = ` + "`import { FakeTpl } from './fake_template'; export function FakeTemplate() {} ${realHelper(AuthClient)}`" + `;
const pattern = /export class FakeRegex {}/g;
const str = "import { FakeStr } from './fake_string'; export interface FakeQuoted {}";

export interface StackView {
  id: string;
}

export type StackID = string;

export class StackController {
  async fetchStack(id: StackID): Promise<StackView> {
    return { id };
  }
}

export async function renderStack(view: StackView): Promise<string> {
  return view.id;
}

export const summarize = (s: StackView): string => s.id;
`
	tsRes, err := reg.Extract(ctx, "web/src/stack.ts", []byte(tsSrc))
	if err != nil {
		t.Fatalf("TS Extract failed: %v", err)
	}
	if tsRes.Language != "typescript" ||
		!hasSymbol(tsRes.Symbols, "interface", "StackView") ||
		!hasSymbol(tsRes.Symbols, "type", "StackID") ||
		!hasSymbol(tsRes.Symbols, "class", "StackController") ||
		!hasSymbol(tsRes.Symbols, "method", "fetchStack") ||
		!hasSymbol(tsRes.Symbols, "func", "renderStack") ||
		!hasSymbol(tsRes.Symbols, "func", "summarize") {
		t.Fatalf("missing TS symbols: %+v", tsRes.Symbols)
	}
	if hasAnySymbolNamed(tsRes.Symbols, "Fake") {
		t.Fatalf("TS extractor leaked fake symbols from comments/strings/regex: %+v", tsRes.Symbols)
	}
	if len(tsRes.Imports) != 1 || tsRes.Imports[0] != "./auth" {
		t.Fatalf("expected TS imports strictly [./auth] without comments/strings leaks, got %+v", tsRes.Imports)
	}

	// 3. Python with docstrings, raw triple-quotes, multiline signatures, and class methods.
	pySrc := `from billing.ledger import Ledger

"""
class FakeDocstringClass:
    def fake_docstring_method(self):
        pass
"""
RAW_SQL = r'''def fake_raw_triple(): pass'''
# def fake_comment_fn(): pass

class InvoiceEngine:
    def __init__(self, ledger: Ledger):
        self.ledger = ledger

    async def compute_total(
        self,
        account_id: str,
        tax_rate: float = 0.0,
    ) -> float:
        return 0.0

def reconcile_all(limit: int) -> int:
    return limit
`
	pyRes, err := reg.Extract(ctx, "billing/invoice.py", []byte(pySrc))
	if err != nil {
		t.Fatalf("Python Extract failed: %v", err)
	}
	if pyRes.Language != "python" ||
		!hasSymbol(pyRes.Symbols, "class", "InvoiceEngine") ||
		!hasSymbol(pyRes.Symbols, "method", "__init__") ||
		!hasSymbol(pyRes.Symbols, "method", "compute_total") ||
		!hasSymbol(pyRes.Symbols, "func", "reconcile_all") {
		t.Fatalf("missing Python symbols: %+v", pyRes.Symbols)
	}
	if hasAnySymbolNamed(pyRes.Symbols, "Fake") || hasAnySymbolNamed(pyRes.Symbols, "fake_") {
		t.Fatalf("Python extractor leaked fake symbols from comments/docstrings: %+v", pyRes.Symbols)
	}

	// 4. Rust with nested /* /* ... */ */ comments, raw r#"..."# strings, and lifetimes 'a.
	rsSrc := `use crate::graph::NodeId;

pub mod planner;

/* outer comment
   /* nested comment pub fn fake_nested_rs() {} */
   pub struct FakeOuterComment {}
*/
const NOISE: &str = r#"pub fn fake_raw_rs() {} trait FakeTrait {}"#;

pub struct GraphConfig<'a> {
    pub root: &'a str,
}

pub trait Runner {
    fn execute(&self, node: NodeId) -> bool;
}

impl Runner for GraphConfig<'_> {
    fn execute(&self, node: NodeId) -> bool {
        true
    }
}

pub async fn build_graph<'a>(cfg: &GraphConfig<'a>) -> usize {
    1
}
`
	rsRes, err := reg.Extract(ctx, "crates/engine/src/lib.rs", []byte(rsSrc))
	if err != nil {
		t.Fatalf("Rust Extract failed: %v", err)
	}
	if rsRes.Language != "rust" ||
		!hasSymbol(rsRes.Symbols, "mod", "planner") ||
		!hasSymbol(rsRes.Symbols, "struct", "GraphConfig") ||
		!hasSymbol(rsRes.Symbols, "trait", "Runner") ||
		!hasSymbol(rsRes.Symbols, "impl", "GraphConfig") ||
		!hasSymbol(rsRes.Symbols, "method", "execute") ||
		!hasSymbol(rsRes.Symbols, "func", "build_graph") {
		t.Fatalf("missing Rust symbols: %+v", rsRes.Symbols)
	}
	if hasAnySymbolNamed(rsRes.Symbols, "fake_") || hasAnySymbolNamed(rsRes.Symbols, "Fake") {
		t.Fatalf("Rust extractor leaked fake symbols from nested comments/raw strings: %+v", rsRes.Symbols)
	}

	// 5. Generic SQL + Markdown + YAML + TOML + Binary skip.
	sqlSrc := `-- CREATE TABLE fake_comment (id TEXT);
/* CREATE VIEW fake_block AS SELECT 1; */
CREATE TABLE IF NOT EXISTS invoices (
    id TEXT PRIMARY KEY
);
CREATE INDEX idx_invoices_created ON invoices (id);
`
	sqlRes, err := reg.Extract(ctx, "migrations/001.sql", []byte(sqlSrc))
	if err != nil {
		t.Fatal(err)
	}
	if !hasSymbol(sqlRes.Symbols, "table", "invoices") || !hasSymbol(sqlRes.Symbols, "index", "idx_invoices_created") || hasAnySymbolNamed(sqlRes.Symbols, "fake_") {
		t.Fatalf("unexpected SQL symbols: %+v", sqlRes.Symbols)
	}

	mdSrc := "# Architecture\n```markdown\n# FakeHeadingInCodeFence\n```\n## Security Model\n"
	mdRes, err := reg.Extract(ctx, "docs/arch.md", []byte(mdSrc))
	if err != nil {
		t.Fatal(err)
	}
	if !hasSymbol(mdRes.Symbols, "heading", "Architecture") || !hasSymbol(mdRes.Symbols, "heading", "Security Model") || hasAnySymbolNamed(mdRes.Symbols, "Fake") {
		t.Fatalf("unexpected Markdown symbols: %+v", mdRes.Symbols)
	}

	if binRes, err := reg.Extract(ctx, "assets/blob.go", []byte("package bin\x00\x01\x02")); err != nil || binRes != nil {
		t.Fatalf("expected binary file skipped cleanly, got res=%v err=%v", binRes, err)
	}
}

func TestRepoMap_PageRankFocusBudgetAndSnapshotCacheHit(t *testing.T) {
	h := newRepomapHarness(t)

	files := map[string]string{
		"AGENTS.md": "# Root Repo Policy\nAlways run tests.\n",
		"services/auth/token.go": `package auth

type TokenClaims struct {
	Subject string
}

func VerifySpecialToken(raw string) (*TokenClaims, error) {
	return &TokenClaims{Subject: raw}, nil
}
`,
		"services/billing/invoice.go": `package billing

import "platform/services/auth"

type InvoiceService struct{}

func (s *InvoiceService) ChargeInvoice(tok string) error {
	_, err := auth.VerifySpecialToken(tok)
	return err
}
`,
		"web/dashboard.ts": `export class DashboardWidget {
  render(): string { return "ok"; }
}
`,
		"jobs/cleanup.py": `class StaleCleaner:
    def sweep(self) -> int:
        return 0
`,
		"crates/core/hasher.rs": `pub struct ContentHasher {}
impl ContentHasher {
    pub fn digest(&self) -> u64 { 42 }
}
`,
		"schema/001.sql": `CREATE TABLE ledger_entries (id TEXT PRIMARY KEY);`,
		// Exceeds MaxSourceFileBytes (512 KiB) so indexer skips it safely.
		"generated/huge.go": "package gen\n// " + strings.Repeat("A", 560*1024) + "\nfunc HugeSkipped() {}\n",
	}
	for i := 0; i < 20; i++ {
		files[fmt.Sprintf("internal/filler/f%02d.go", i)] = fmt.Sprintf("package filler\n\ntype Helper%02d struct { Value int }\nfunc RunHelper%02d(v int) int { return v }\n", i, i)
	}

	commit1, tree1 := h.commitFiles(files, "c1: multi-lang repository")

	// 1. Cache miss build + focus_paths ranking priority.
	res1, err := h.svc.GetRepoMap(h.ctx, repomap.RepoMapRequest{
		RepoID:     h.repo.ID,
		Ref:        "trunk",
		FocusPaths: []string{"services/billing"},
		MaxTokens:  1500,
	})
	if err != nil {
		t.Fatalf("GetRepoMap #1 failed: %v", err)
	}
	if res1.CacheHit {
		t.Fatalf("expected CacheHit=false on first cold build")
	}
	if res1.TreeSHA != tree1 || res1.SnapshotID == "" || res1.EstimatedTokens > 1500 || res1.EstimatedTokens == 0 {
		t.Fatalf("unexpected res1 metadata: %+v", res1)
	}
	if len(res1.Entries) == 0 || res1.Entries[0].Path != "services/billing/invoice.go" {
		t.Fatalf("expected focused file services/billing/invoice.go ranked first, got entries=%+v", res1.Entries)
	}
	if strings.Contains(res1.RepoMapText, "HugeSkipped") {
		t.Fatalf("expected >512KiB generated/huge.go to be skipped")
	}
	parseCountAfterFirst := h.calls.Load()
	if parseCountAfterFirst < 25 {
		t.Fatalf("expected all indexable source files parsed once, got %d", parseCountAfterFirst)
	}

	// Verify ContextSnapshot & BlobStore persistence.
	snap, err := h.store.GetContextSnapshot(h.ctx, h.repo.ID, tree1, domain.ContextIndexTreeSitterRepoMap)
	if err != nil || snap.Status != domain.ContextSnapshotReady || snap.SnapshotBlobSHA256 == nil {
		t.Fatalf("expected ready ContextSnapshot in SQLite, got snap=%+v err=%v", snap, err)
	}
	if exists, _, stErr := h.blobs.StatBlob(h.ctx, *snap.SnapshotBlobSHA256); stErr != nil || !exists {
		t.Fatalf("expected snapshot blob on disk, exists=%v err=%v", exists, stErr)
	}

	// 2. Second request on same tree_sha with symbol_hints + tight 280-token budget: MUST be cache hit with ZERO re-parses!
	res2, err := h.svc.GetRepoMap(h.ctx, repomap.RepoMapRequest{
		RepoID:      h.repo.ID,
		Ref:         "commit:" + commit1,
		SymbolHints: []string{"VerifySpecialToken"},
		MaxTokens:   280,
	})
	if err != nil {
		t.Fatalf("GetRepoMap #2 failed: %v", err)
	}
	if !res2.CacheHit {
		t.Fatalf("expected CacheHit=true on same tree_sha")
	}
	if h.calls.Load() != parseCountAfterFirst {
		t.Fatalf("cache hit triggered unexpected re-parsing: before=%d after=%d", parseCountAfterFirst, h.calls.Load())
	}
	if res2.EstimatedTokens > 280 || !res2.Truncated || res2.OmittedFiles == 0 {
		t.Fatalf("expected strict 280-token budget truncation, got est=%d max=%d truncated=%v omitted=%d",
			res2.EstimatedTokens, res2.MaxTokens, res2.Truncated, res2.OmittedFiles)
	}
	if len(res2.Entries) == 0 || res2.Entries[0].Path != "services/auth/token.go" {
		t.Fatalf("expected symbol_hints target services/auth/token.go boosted to rank #1, got %+v", res2.Entries)
	}

	// 3. MaxTokens hard clamping [256, 2048].
	resLow, err := h.svc.GetRepoMap(h.ctx, repomap.RepoMapRequest{RepoID: h.repo.ID, MaxTokens: 10})
	if err != nil || resLow.MaxTokens != 256 || resLow.EstimatedTokens > 256 {
		t.Fatalf("expected clamp to 256, got max=%d est=%d err=%v", resLow.MaxTokens, resLow.EstimatedTokens, err)
	}
	resHigh, err := h.svc.GetRepoMap(h.ctx, repomap.RepoMapRequest{RepoID: h.repo.ID, MaxTokens: 99999})
	if err != nil || resHigh.MaxTokens != 2048 || resHigh.EstimatedTokens > 2048 {
		t.Fatalf("expected clamp to 2048, got max=%d est=%d err=%v", resHigh.MaxTokens, resHigh.EstimatedTokens, err)
	}

	// 4. RefreshAsync (jjengine.PostMutationFunc signature) pre-warms new commit tree cleanly.
	commit2, tree2 := h.commitFiles(map[string]string{
		"services/billing/refund.go": "package billing\n\nfunc IssueRefund(id string) error { return nil }\n",
	}, "c2: add refund.go")
	h.svc.RefreshAsync(h.ctx, h.repo.ID, "refs/heads/main", commit2, tree2)
	parsesAfterAsync := h.calls.Load()

	res3, err := h.svc.GetRepoMap(h.ctx, repomap.RepoMapRequest{RepoID: h.repo.ID, Ref: "trunk"})
	if err != nil {
		t.Fatalf("GetRepoMap after RefreshAsync failed: %v", err)
	}
	if !res3.CacheHit || res3.TreeSHA != tree2 || h.calls.Load() != parsesAfterAsync {
		t.Fatalf("expected RefreshAsync pre-warmed CacheHit=true for tree2=%s, got hit=%v tree=%s", tree2, res3.CacheHit, res3.TreeSHA)
	}

	// 5. Verify jj_change_id:<id> ref resolution via domain.ChangeStore.
	now := domain.NowUTC()
	jjID := "kmnoqrstuvwxzykmnoqrstuvwxzykmno"
	st := &domain.ChangeStack{
		ID: domain.MustNewID(), RepoID: h.repo.ID, Title: "stack", TargetBranch: "main",
		BaseCommitSHA: commit1, Status: domain.StackOpen, SourceKind: domain.StackSourceMCP,
		OperatorID: h.user.ID, IsSelected: true, CreatedAt: now, UpdatedAt: now,
	}
	if err := h.store.CreateStack(h.ctx, st); err != nil {
		t.Fatal(err)
	}
	ch := &domain.Change{
		ID: domain.MustNewID(), RepoID: h.repo.ID, StackID: st.ID, JJChangeID: jjID, Position: 1,
		Title: "c1 change", CurrentRevisionNo: 1, CurrentCommitSHA: commit1, CurrentTreeSHA: tree1,
		ConflictState: domain.ConflictClean, ReviewState: domain.ReviewPending,
		LatestVerificationStatus: domain.VerificationPending, OperatorID: h.user.ID,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := h.store.CreateChange(h.ctx, ch); err != nil {
		t.Fatal(err)
	}
	resJJ, err := h.svc.GetRepoMap(h.ctx, repomap.RepoMapRequest{
		RepoID: h.repo.ID,
		Ref:    "jj_change_id:" + jjID,
	})
	if err != nil || resJJ.TreeSHA != tree1 || !resJJ.CacheHit {
		t.Fatalf("expected jj_change_id ref resolution to tree1=%s with cache hit, got res=%+v err=%v", tree1, resJJ, err)
	}
}

func TestSearchLexical_RE2SafetyGlobsTruncationAndTimeout(t *testing.T) {
	h := newRepomapHarness(t)

	longLine := "func LongMatch() { /* " + strings.Repeat("x", 400) + " */ }"
	var multiMatches strings.Builder
	multiMatches.WriteString("package bulk\n")
	for i := 0; i < 70; i++ {
		fmt.Fprintf(&multiMatches, "func BulkTarget_%02d() { _ = \"NEEDLE_%02d\" }\n", i, i)
	}

	files := map[string]string{
		"services/billing/calc.go":   "package billing\nfunc ComputeTax() int { return 1 }\n",
		"services/auth/verify.go":    "package auth\nfunc VerifyToken() bool { return true }\n",
		"services/billing/long.go":   "package billing\n" + longLine + "\n",
		"internal/bulk/many.go":      multiMatches.String(),
		"adversarial/redos_input.txt": strings.Repeat("a", 2000) + "c\n",
	}
	h.commitFiles(files, "c1: lexical search corpus")

	// 1. Path globs isolation + RE2 regex matching.
	res1, err := h.svc.SearchLexical(h.ctx, repomap.LexicalSearchRequest{
		RepoID:        h.repo.ID,
		Query:         `func\s+(Compute|Verify)\w+`,
		IsRegex:       true,
		CaseSensitive: true,
		PathGlobs:     []string{"services/billing/**"},
	})
	if err != nil {
		t.Fatalf("SearchLexical #1 failed: %v", err)
	}
	if len(res1.Matches) != 1 || res1.Matches[0].Path != "services/billing/calc.go" || res1.Matches[0].TrustTier != repomap.TrustTierTrustedLocal {
		t.Fatalf("expected exactly 1 match in services/billing/**, got %+v", res1.Matches)
	}

	// 2. Single line > 240 chars is safely truncated.
	resLong, err := h.svc.SearchLexical(h.ctx, repomap.LexicalSearchRequest{
		RepoID:        h.repo.ID,
		Query:         "LongMatch",
		CaseSensitive: true,
	})
	if err != nil || len(resLong.Matches) != 1 {
		t.Fatalf("SearchLexical long line failed: %v %+v", err, resLong)
	}
	if len(resLong.Matches[0].Snippet) > repomap.MaxLexicalLineChars {
		t.Fatalf("snippet exceeded %d chars: got %d", repomap.MaxLexicalLineChars, len(resLong.Matches[0].Snippet))
	}

	// 3. Hard cap max_results <= 50 & truncated + total_matches_estimate.
	resCap, err := h.svc.SearchLexical(h.ctx, repomap.LexicalSearchRequest{
		RepoID:        h.repo.ID,
		Query:         "NEEDLE_",
		CaseSensitive: true,
		MaxResults:    999,
		MaxTokens:     4096,
	})
	if err != nil {
		t.Fatalf("SearchLexical cap failed: %v", err)
	}
	if len(resCap.Matches) != repomap.MaxLexicalResults || !resCap.Truncated || resCap.TotalMatchesEstimate != 70 {
		t.Fatalf("expected 50 matches truncated=true total=70, got len=%d trunc=%v total=%d",
			len(resCap.Matches), resCap.Truncated, resCap.TotalMatchesEstimate)
	}
	if resCap.EstimatedTokens > 4096 {
		t.Fatalf("lexical tokens exceeded 4096 cap: %d", resCap.EstimatedTokens)
	}

	// 4. ReDoS immunity: pathological nested quantifier pattern finishes cleanly in linear RE2 time.
	start := time.Now()
	_, err = h.svc.SearchLexical(h.ctx, repomap.LexicalSearchRequest{
		RepoID:        h.repo.ID,
		Query:         `(a+)+b`,
		IsRegex:       true,
		CaseSensitive: true,
	})
	if err != nil {
		t.Fatalf("RE2 pathological pattern failed: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("RE2 took unexpectedly long (%s) on pathological pattern", elapsed)
	}

	// 5. Reject invalid inputs cleanly.
	if _, err := h.svc.SearchLexical(h.ctx, repomap.LexicalSearchRequest{RepoID: h.repo.ID, Query: "   "}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for empty query, got %v", err)
	}
	if _, err := h.svc.SearchLexical(h.ctx, repomap.LexicalSearchRequest{RepoID: h.repo.ID, Query: strings.Repeat("x", 257)}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for >256 query, got %v", err)
	}
}

func TestReadAgentsMD_SubdirNearestOverrideAndPathTraversal(t *testing.T) {
	h := newRepomapHarness(t)
	h.commitFiles(map[string]string{
		"AGENTS.md":                  "# Root Policy\nRoot rule.\n",
		"services/billing/AGENTS.md": "# Billing Policy\n" + strings.Repeat("Keep ledger immutable. ", 80),
		"services/payments/pay.go":   "package payments\n",
	}, "c1: agents files")

	// 1. Subdir with own AGENTS.md wins nearest lookup.
	resSub, err := h.svc.ReadAgentsMD(h.ctx, h.repo.ID, "trunk", "services/billing/invoice.go", 4096)
	if err != nil {
		t.Fatalf("ReadAgentsMD billing failed: %v", err)
	}
	if resSub.Path != "services/billing/AGENTS.md" || resSub.TrustTier != repomap.TrustTierTrustedLocal || !strings.Contains(resSub.Content, "Billing Policy") {
		t.Fatalf("unexpected billing AGENTS.md result: %+v", resSub)
	}

	// 2. Subdir without local AGENTS.md falls back cleanly to root AGENTS.md.
	resFallback, err := h.svc.ReadAgentsMD(h.ctx, h.repo.ID, "trunk", "services/payments/pay.go", 4096)
	if err != nil {
		t.Fatalf("ReadAgentsMD fallback failed: %v", err)
	}
	if resFallback.Path != "AGENTS.md" || !strings.Contains(resFallback.Content, "Root Policy") {
		t.Fatalf("expected root fallback AGENTS.md, got %+v", resFallback)
	}

	// 3. Token truncation enforced at clamped maxTokens.
	resTrunc, err := h.svc.ReadAgentsMD(h.ctx, h.repo.ID, "trunk", "services/billing", 256)
	if err != nil {
		t.Fatalf("ReadAgentsMD truncated failed: %v", err)
	}
	if !resTrunc.Truncated || resTrunc.EstimatedTokens > 256 {
		t.Fatalf("expected truncated <= 256 tokens, got trunc=%v est=%d", resTrunc.Truncated, resTrunc.EstimatedTokens)
	}

	// 4. Mirror ref marks trust_tier = untrusted_external.
	headSHA := runGit(t, h.bareDir(), "rev-parse", "refs/heads/main")
	runGit(t, h.bareDir(), "update-ref", "refs/mirrors/upstream/heads/main", headSHA)
	resExt, err := h.svc.ReadAgentsMD(h.ctx, h.repo.ID, "refs/mirrors/upstream/heads/main", "", 4096)
	if err != nil {
		t.Fatalf("ReadAgentsMD mirror ref failed: %v", err)
	}
	if resExt.TrustTier != repomap.TrustTierUntrustedExternal {
		t.Fatalf("expected untrusted_external on mirror ref, got %s", resExt.TrustTier)
	}

	// 5. Reject path traversal and backslash escape attempts.
	for _, bad := range []string{"../../etc/passwd", "/etc/passwd", `services\billing`, "services/../../AGENTS.md"} {
		if _, err := h.svc.ReadAgentsMD(h.ctx, h.repo.ID, "trunk", bad, 4096); !errors.Is(err, domain.ErrPathDenied) {
			t.Fatalf("expected ErrPathDenied for subpath %q, got %v", bad, err)
		}
	}
}

func TestConcurrentRepoMapAndLexical_RaceSafe(t *testing.T) {
	h := newRepomapHarness(t)
	h.commitFiles(map[string]string{
		"AGENTS.md":       "# Policy\n",
		"pkg/core/run.go": "package core\nfunc RunEngine() int { return 1 }\n",
		"web/app.ts":      "export function boot(): void {}\n",
	}, "c1: concurrent")

	var wg sync.WaitGroup
	errs := make(chan error, 36)
	for i := 0; i < 12; i++ {
		wg.Add(3)
		go func(idx int) {
			defer wg.Done()
			res, err := h.svc.GetRepoMap(h.ctx, repomap.RepoMapRequest{
				RepoID:     h.repo.ID,
				FocusPaths: []string{"pkg/core"},
				MaxTokens:  512 + (idx%4)*256,
			})
			if err != nil {
				errs <- err
				return
			}
			if len(res.Entries) == 0 {
				errs <- fmt.Errorf("empty repomap entries")
			}
		}(i)
		go func() {
			defer wg.Done()
			res, err := h.svc.SearchLexical(h.ctx, repomap.LexicalSearchRequest{
				RepoID:        h.repo.ID,
				Query:         "RunEngine",
				CaseSensitive: true,
			})
			if err != nil {
				errs <- err
				return
			}
			if len(res.Matches) != 1 {
				errs <- fmt.Errorf("expected 1 match, got %d", len(res.Matches))
			}
		}()
		go func() {
			defer wg.Done()
			res, err := h.svc.ReadAgentsMD(h.ctx, h.repo.ID, "trunk", "", 1024)
			if err != nil {
				errs <- err
				return
			}
			if res.Path != "AGENTS.md" {
				errs <- fmt.Errorf("unexpected agents path %s", res.Path)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent repomap operation failed: %v", err)
	}
}
