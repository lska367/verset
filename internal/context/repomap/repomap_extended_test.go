package repomap_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/lska367/verset/internal/context/repomap"
	"github.com/lska367/verset/internal/domain"
)

func TestReadDenyPathGlobs_RepoMapLexicalAgentsMDAndFileRead(t *testing.T) {
	h := newRepomapHarness(t)

	denyGlobs := []string{".env*", "**/*.pem", "**/*.key", "**/secrets/**", "restricted/**"}
	pol := domain.DefaultRepoPolicy()
	pol.ReadDenyPathGlobs = denyGlobs
	polBytes, _ := json.Marshal(pol)
	h.repo.PolicyJSON = string(polBytes)
	h.repo.UpdatedAt = domain.NowUTC()
	if err := h.store.UpdateRepository(h.ctx, h.repo); err != nil {
		t.Fatalf("UpdateRepository: %v", err)
	}

	h.commitFiles(map[string]string{
		"AGENTS.md":                "# Root Policy\nKeep tests green.\n",
		"restricted/AGENTS.md":     "# Secret Subdir Policy\nTOP_SECRET_NEEDLE\n",
		".env":                     "API_KEY=TOP_SECRET_NEEDLE\n",
		".env.local":               "LOCAL_KEY=TOP_SECRET_NEEDLE\n",
		"apps/web/.env.production": "PROD_KEY=TOP_SECRET_NEEDLE\n",
		"certs/tls.pem":            "-----BEGIN CERTIFICATE-----\nTOP_SECRET_NEEDLE\n",
		"keys/server.key":          "PRIVATE_KEY=TOP_SECRET_NEEDLE\n",
		"deploy/secrets/db.yaml":   "password: TOP_SECRET_NEEDLE\n",
		"deploy/secrets/secret.go": "package secrets\n\nfunc LeakSecret() string { return \"TOP_SECRET_NEEDLE\" }\n",
		"src/app.go":               "package app\n\n// TOP_SECRET_NEEDLE in safe public code\nfunc SafePublicFunc() string { return \"ok\" }\n",
		"src/extra_excluded.go":    "package app\n\nfunc ExtraExcludedFunc() {}\n",
		"assets/logo.bin":          "PNG\x00\x01\x02binarydata",
	}, "seed sensitive and safe files")

	// 1. RepoMap via repo.Policy.ReadDenyPathGlobs: denied files must NOT be extracted or returned.
	h.calls.Store(0)
	mapRes, err := h.svc.GetRepoMap(h.ctx, repomap.GenerateRequest{
		RepoID:    h.repo.ID,
		Ref:       "trunk",
		MaxTokens: 1500,
	})
	if err != nil {
		t.Fatalf("GetRepoMap: %v", err)
	}
	for _, entry := range mapRes.Entries {
		if strings.Contains(entry.Path, "secrets") || strings.Contains(entry.Path, ".env") ||
			strings.HasSuffix(entry.Path, ".pem") || strings.HasSuffix(entry.Path, ".key") ||
			strings.HasPrefix(entry.Path, "restricted/") {
			t.Fatalf("RepoMap leaked denied path %q", entry.Path)
		}
	}
	if strings.Contains(mapRes.RepoMapText, "LeakSecret") {
		t.Fatalf("RepoMap text leaked denied symbol LeakSecret:\n%s", mapRes.RepoMapText)
	}
	if !strings.Contains(mapRes.RepoMapText, "SafePublicFunc") {
		t.Fatalf("RepoMap missing allowed symbol SafePublicFunc:\n%s", mapRes.RepoMapText)
	}

	// Extra request-level ReadDenyPathGlobs must also filter on cache hit!
	mapResFiltered, err := h.svc.GetRepoMap(h.ctx, repomap.RepoMapRequest{
		RepoID:            h.repo.ID,
		Ref:               "trunk",
		MaxTokens:         1500,
		ReadDenyPathGlobs: []string{"src/extra_excluded.go"},
	})
	if err != nil {
		t.Fatalf("GetRepoMap with extra deny globs: %v", err)
	}
	if strings.Contains(mapResFiltered.RepoMapText, "ExtraExcludedFunc") {
		t.Fatalf("RepoMap leaked request-denied symbol ExtraExcludedFunc:\n%s", mapResFiltered.RepoMapText)
	}

	// 2. LexicalSearch must exclude denied files BEFORE reading/returning matches.
	lexRes, err := h.svc.SearchLexical(h.ctx, repomap.LexicalSearchRequest{
		RepoID: h.repo.ID,
		Query:  "TOP_SECRET_NEEDLE",
		Ref:    "trunk",
	})
	if err != nil {
		t.Fatalf("SearchLexical: %v", err)
	}
	if len(lexRes.Matches) != 1 || lexRes.Matches[0].Path != "src/app.go" {
		t.Fatalf("SearchLexical leaked denied paths or missed safe file: %+v", lexRes.Matches)
	}

	// Request-level ReadDenyPathGlobs on LexicalSearch excludes src/app.go too.
	lexResEmpty, err := h.svc.SearchLexical(h.ctx, repomap.LexicalSearchRequest{
		RepoID:            h.repo.ID,
		Query:             "TOP_SECRET_NEEDLE",
		Ref:               "trunk",
		ReadDenyPathGlobs: []string{"src/*.go"},
	})
	if err != nil {
		t.Fatalf("SearchLexical with req deny globs: %v", err)
	}
	if len(lexResEmpty.Matches) != 0 {
		t.Fatalf("expected 0 matches when src/*.go denied, got %+v", lexResEmpty.Matches)
	}

	// LexicalSearch must reject path traversal in PathGlobs.
	if _, err := h.svc.SearchLexical(h.ctx, repomap.LexicalSearchRequest{
		RepoID:    h.repo.ID,
		Query:     "SafePublicFunc",
		PathGlobs: []string{"../etc/**"},
	}); !errors.Is(err, domain.ErrPathDenied) {
		t.Fatalf("expected ErrPathDenied for traversal PathGlob, got %v", err)
	}

	// 3. ReadAgentsMD enforces ReadDenyPathGlobs and rejects traversal.
	rootAgents, err := h.svc.ReadAgentsMD(h.ctx, h.repo.ID, "trunk", "", 4096)
	if err != nil || rootAgents.Path != "AGENTS.md" {
		t.Fatalf("ReadAgentsMD root failed: res=%+v err=%v", rootAgents, err)
	}
	if _, err := h.svc.ReadAgentsMD(h.ctx, h.repo.ID, "trunk", "restricted", 4096); !errors.Is(err, domain.ErrPathDenied) {
		t.Fatalf("expected ErrPathDenied for denied restricted/AGENTS.md, got %v", err)
	}
	if _, err := h.svc.ReadAgentsMD(h.ctx, h.repo.ID, "trunk", "", 4096, "AGENTS.md"); !errors.Is(err, domain.ErrPathDenied) {
		t.Fatalf("expected ErrPathDenied when caller denies AGENTS.md, got %v", err)
	}
	if _, err := h.svc.ReadAgentsMD(h.ctx, h.repo.ID, "trunk", "../../etc", 4096); !errors.Is(err, domain.ErrPathDenied) {
		t.Fatalf("expected ErrPathDenied for AGENTS.md traversal, got %v", err)
	}

	// 4. Standalone repomap.ReadFileContent AND (*Service).ReadFileContent.
	for _, blocked := range []string{
		".env",
		".env.local",
		"apps/web/.env.production",
		"certs/tls.pem",
		"keys/server.key",
		"deploy/secrets/db.yaml",
		"deploy/secrets/secret.go",
		"../etc/passwd",
		"/etc/passwd",
		"src/../../.env",
		`src\app.go`,
	} {
		if _, err := repomap.ReadFileContent(h.ctx, h.bareDir(), "main", blocked, denyGlobs, 4096); !errors.Is(err, domain.ErrPathDenied) {
			t.Fatalf("ReadFileContent(%q) expected ErrPathDenied, got %v", blocked, err)
		}
		if _, err := h.svc.ReadFileContent(h.ctx, h.repo.ID, "trunk", blocked, nil, 4096); !errors.Is(err, domain.ErrPathDenied) {
			t.Fatalf("svc.ReadFileContent(%q) expected ErrPathDenied, got %v", blocked, err)
		}
	}

	safeFile, err := repomap.ReadFileContent(h.ctx, h.bareDir(), "main", "src/app.go", denyGlobs, 4096)
	if err != nil {
		t.Fatalf("ReadFileContent(src/app.go): %v", err)
	}
	if safeFile.Path != "src/app.go" || safeFile.IsBinary || safeFile.Truncated || !strings.Contains(safeFile.Content, "SafePublicFunc") {
		t.Fatalf("unexpected ReadFileContent result: %+v", safeFile)
	}

	// Enforce maxBytes truncation accurately.
	truncFile, err := h.svc.ReadFileContent(h.ctx, h.repo.ID, "trunk", "src/app.go", nil, 20)
	if err != nil {
		t.Fatalf("svc.ReadFileContent truncated: %v", err)
	}
	if !truncFile.Truncated || len(truncFile.Content) > 20 || truncFile.SizeBytes <= 20 {
		t.Fatalf("expected truncated file <=20 bytes with larger SizeBytes, got %+v", truncFile)
	}

	// Binary file detection avoids returning raw binary bytes.
	binFile, err := repomap.ReadFileContent(h.ctx, h.bareDir(), "main", "assets/logo.bin", denyGlobs, 4096)
	if err != nil {
		t.Fatalf("ReadFileContent(assets/logo.bin): %v", err)
	}
	if !binFile.IsBinary || binFile.Content != "" {
		t.Fatalf("expected IsBinary=true and empty Content, got %+v", binFile)
	}
}

func TestRepoMemoryService_CRUDAndTokenBoundedSummary(t *testing.T) {
	h := newRepomapHarness(t)
	memSvc, err := h.svc.MemoryService()
	if err != nil {
		t.Fatalf("MemoryService: %v", err)
	}

	// Empty summary renders cleanly.
	emptySummary, err := memSvc.RenderMemorySummary(h.ctx, h.repo.ID, 512)
	if err != nil {
		t.Fatalf("RenderMemorySummary(empty): %v", err)
	}
	if !strings.Contains(emptySummary, "No repository memory entries") {
		t.Fatalf("unexpected empty summary: %q", emptySummary)
	}

	// Upsert multiple entries across categories.
	e1 := &domain.RepoMemoryEntry{
		RepoID:    h.repo.ID,
		Key:       "build-command",
		Category:  "build",
		Content:   "Always run `go test -race ./...` and `./scripts/license-audit.sh` before push.",
		UpdatedBy: h.user.ID,
	}
	e2 := &domain.RepoMemoryEntry{
		RepoID:    h.repo.ID,
		Key:       "license-redline",
		Category:  "policy",
		Content:   "Zero tolerance for GPL/LGPL/MPL/CC-BY dependencies across Go and NPM.",
		UpdatedBy: h.user.ID,
	}
	if err := memSvc.UpsertMemory(h.ctx, e1); err != nil {
		t.Fatalf("UpsertMemory(e1): %v", err)
	}
	if err := memSvc.UpsertMemory(h.ctx, e2); err != nil {
		t.Fatalf("UpsertMemory(e2): %v", err)
	}

	got1, err := memSvc.GetMemory(h.ctx, h.repo.ID, "build-command")
	if err != nil || got1.Category != "build" || !strings.Contains(got1.Content, "license-audit") {
		t.Fatalf("GetMemory(build-command): got=%+v err=%v", got1, err)
	}

	// Update existing key in place.
	e1Updated := &domain.RepoMemoryEntry{
		RepoID:    h.repo.ID,
		Key:       "build-command",
		Category:  "build",
		Content:   "Run `go vet ./...` then `go test -count=1 -race ./...`.",
		UpdatedBy: h.user.ID,
	}
	if err := memSvc.UpsertMemory(h.ctx, e1Updated); err != nil {
		t.Fatalf("UpsertMemory(update): %v", err)
	}
	gotUpdated, err := memSvc.GetMemory(h.ctx, h.repo.ID, "build-command")
	if err != nil || !strings.Contains(gotUpdated.Content, "go vet") {
		t.Fatalf("expected updated content, got %+v (err=%v)", gotUpdated, err)
	}

	allEntries, err := memSvc.ListMemory(h.ctx, h.repo.ID, "")
	if err != nil || len(allEntries) != 2 {
		t.Fatalf("ListMemory(all) = (%d, %v), want 2", len(allEntries), err)
	}
	policyOnly, err := memSvc.ListMemory(h.ctx, h.repo.ID, "policy")
	if err != nil || len(policyOnly) != 1 || policyOnly[0].Key != "license-redline" {
		t.Fatalf("ListMemory(policy) = (%+v, %v), want 1 policy entry", policyOnly, err)
	}

	// Add bulky entries and verify strict token-budget bounding.
	for i := 0; i < 6; i++ {
		if err := memSvc.UpsertMemory(h.ctx, &domain.RepoMemoryEntry{
			RepoID:    h.repo.ID,
			Key:       "long-note-" + string(rune('a'+i)),
			Category:  "notes",
			Content:   strings.Repeat("Architectural invariant detail and verification guidance. ", 12),
			UpdatedBy: h.user.ID,
		}); err != nil {
			t.Fatalf("UpsertMemory(bulk %d): %v", i, err)
		}
	}

	const tightBudget = 120
	bounded, est, truncated, err := memSvc.RenderMemorySummaryDetailed(h.ctx, h.repo.ID, "", tightBudget)
	if err != nil {
		t.Fatalf("RenderMemorySummaryDetailed: %v", err)
	}
	if !truncated || est > tightBudget || repomap.EstimateTokens(bounded) > tightBudget {
		t.Fatalf("expected truncated summary within %d tokens, got est=%d truncated=%v text=%q", tightBudget, est, truncated, bounded)
	}

	// Delete entry and confirm ErrNotFound.
	if err := memSvc.DeleteMemory(h.ctx, h.repo.ID, "license-redline"); err != nil {
		t.Fatalf("DeleteMemory: %v", err)
	}
	if _, err := memSvc.GetMemory(h.ctx, h.repo.ID, "license-redline"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after DeleteMemory, got %v", err)
	}
}
