package repomap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/lska367/verset/internal/config"
	"github.com/lska367/verset/internal/domain"
)

const (
	defaultSearchTimeout   = 2000 * time.Millisecond
	defaultRefreshTimeout  = 15 * time.Second
	maxSummaryInlineBytes  = 16 * 1024
	topologySchemaVersion  = 1
)

// Option configures optional repomap.Service behaviors.
type Option func(*Service)

// WithRegistry overrides the default pure-Go SymbolExtractor registry.
func WithRegistry(reg *ExtractorRegistry) Option {
	return func(s *Service) {
		if reg != nil {
			s.registry = reg
		}
	}
}

// WithSearchTimeout overrides the default 2000ms wall-clock timeout for SearchLexical.
func WithSearchTimeout(d time.Duration) Option {
	return func(s *Service) {
		if d > 0 {
			s.searchTimeout = d
		}
	}
}

// WithMaxFileBytes overrides the default 512 KiB per-file ceiling for parsing and lexical search.
func WithMaxFileBytes(n int64) Option {
	return func(s *Service) {
		if n > 0 {
			s.maxFileBytes = n
		}
	}
}

type buildFlight struct {
	done chan struct{}
	snap *domain.ContextSnapshot
	topo *RepoTopologySnapshot
	err  error
}

// Service implements pure-Go RepoMap indexing, Personalized PageRank compression,
// content-addressed snapshot caching, AGENTS.md lookup, and RE2 lexical search.
type Service struct {
	cfg           *config.Config
	store         domain.Store
	blobs         domain.BlobStore
	registry      *ExtractorRegistry
	gitBin        string
	searchTimeout time.Duration
	maxFileBytes  int64

	flightMu sync.Mutex
	flights  map[string]*buildFlight
}

// NewService constructs a repomap.Service backed by cfg, store, and content-addressed blobs.
func NewService(cfg *config.Config, store domain.Store, blobs domain.BlobStore, opts ...Option) *Service {
	gitBin := config.DefaultGitBin
	if cfg != nil && strings.TrimSpace(cfg.GitBin) != "" {
		gitBin = strings.TrimSpace(cfg.GitBin)
	}
	s := &Service{
		cfg:           cfg,
		store:         store,
		blobs:         blobs,
		registry:      DefaultExtractorRegistry(),
		gitBin:        gitBin,
		searchTimeout: defaultSearchTimeout,
		maxFileBytes:  MaxSourceFileBytes,
		flights:       make(map[string]*buildFlight),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	if resolved, err := exec.LookPath(s.gitBin); err == nil {
		s.gitBin = resolved
	}
	return s
}

// GetRepoMap retrieves or builds the AST/structural topology snapshot for the resolved tree_sha,
// then runs Personalized PageRank weighted by focus_paths and symbol_hints within max_tokens.
func (s *Service) GetRepoMap(ctx context.Context, req RepoMapRequest) (*RepoMapResult, error) {
	if s.cfg == nil || s.store == nil || s.blobs == nil {
		return nil, fmt.Errorf("%w: repomap service missing required dependencies", domain.ErrInvalidInput)
	}
	repo, err := s.store.GetRepositoryByID(ctx, req.RepoID)
	if err != nil {
		return nil, err
	}
	policy, err := repo.Policy()
	if err != nil {
		return nil, err
	}
	effectiveDeny := mergeDenyGlobs(policy.ReadDenyPathGlobs, req.ReadDenyPathGlobs)

	gitDir, err := s.repoBareGitDir(repo.ID)
	if err != nil {
		return nil, err
	}

	branchName, commitSHA, treeSHA, _, err := s.resolveRefTree(ctx, gitDir, repo, req.Ref)
	if err != nil {
		return nil, err
	}

	if snap, topo, ok := s.loadCachedTopology(ctx, repo.ID, treeSHA); ok {
		filteredTopo := filterTopologyByDenyGlobs(topo, effectiveDeny)
		return rankAndRenderRepoMap(filteredTopo, req, snap.ID, true, s.defaultMaxTokens()), nil
	}

	if hasAdditionalGlobs(policy.ReadDenyPathGlobs, req.ReadDenyPathGlobs) {
		topo, err := s.buildTopologyEphemeral(ctx, repo.ID, gitDir, treeSHA, effectiveDeny)
		if err != nil {
			return nil, err
		}
		return rankAndRenderRepoMap(topo, req, domain.MustNewID(), false, s.defaultMaxTokens()), nil
	}

	snap, topo, err := s.buildAndCacheTopology(ctx, repo.ID, gitDir, branchName, commitSHA, treeSHA, policy.ReadDenyPathGlobs)
	if err != nil {
		return nil, err
	}
	return rankAndRenderRepoMap(topo, req, snap.ID, false, s.defaultMaxTokens()), nil
}

// RefreshAsync matches jjengine.PostMutationFunc so VCS mutations asynchronously pre-warm
// context_snapshots for new commit/tree states without holding repository write locks.
func (s *Service) RefreshAsync(ctx context.Context, repoID, refOrBranch, commitSHA, treeSHA string) {
	if s.cfg == nil || s.store == nil || s.blobs == nil || repoID == "" {
		return
	}
	workCtx, cancel := context.WithTimeout(ctx, defaultRefreshTimeout)
	defer cancel()

	gitDir, err := s.repoBareGitDir(repoID)
	if err != nil {
		return
	}
	resolvedTree := strings.TrimSpace(treeSHA)
	if resolvedTree == "" && commitSHA != "" {
		if t, gErr := s.gitRevParseVerify(workCtx, gitDir, commitSHA+"^{tree}"); gErr == nil {
			resolvedTree = t
		}
	}
	if resolvedTree == "" {
		return
	}
	if _, _, ok := s.loadCachedTopology(workCtx, repoID, resolvedTree); ok {
		return
	}
	branch := strings.TrimPrefix(strings.TrimSpace(refOrBranch), "refs/heads/")
	if branch == "" {
		branch = "main"
	}
	var denyGlobs []string
	if repo, rErr := s.store.GetRepositoryByID(workCtx, repoID); rErr == nil && repo != nil {
		if pol, pErr := repo.Policy(); pErr == nil {
			denyGlobs = pol.ReadDenyPathGlobs
		}
	}
	_, _, _ = s.buildAndCacheTopology(workCtx, repoID, gitDir, branch, commitSHA, resolvedTree, denyGlobs)
}

// ReadAgentsMD resolves the nearest AGENTS.md policy file at or above subpath within the
// target repository tree without ever traversing outside the bare repository object database.
// Optional denyGlobs supplement repo.Policy().ReadDenyPathGlobs and are checked BEFORE reading blobs.
func (s *Service) ReadAgentsMD(ctx context.Context, repoID, ref, subpath string, maxTokens int, denyGlobs ...string) (*AgentsMDResult, error) {
	if s.cfg == nil || s.store == nil {
		return nil, fmt.Errorf("%w: repomap service missing required dependencies", domain.ErrInvalidInput)
	}
	cleanSub, err := sanitizeRepoSubpath(subpath)
	if err != nil {
		return nil, err
	}

	repo, err := s.store.GetRepositoryByID(ctx, repoID)
	if err != nil {
		return nil, err
	}
	policy, err := repo.Policy()
	if err != nil {
		return nil, err
	}
	effectiveDeny := mergeDenyGlobs(policy.ReadDenyPathGlobs, denyGlobs)
	if cleanSub != "" && IsReadPathDenied(cleanSub, effectiveDeny) {
		return nil, fmt.Errorf("%w: subpath %q is blocked by read_deny_path_globs", domain.ErrPathDenied, cleanSub)
	}

	gitDir, err := s.repoBareGitDir(repo.ID)
	if err != nil {
		return nil, err
	}
	_, _, treeSHA, trustTier, err := s.resolveRefTree(ctx, gitDir, repo, ref)
	if err != nil {
		return nil, err
	}

	entries, err := s.listTreeEntries(ctx, gitDir, treeSHA)
	if err != nil {
		return nil, err
	}
	agentsByPath := make(map[string]gitTreeEntry)
	for _, entry := range entries {
		if path.Base(entry.Path) == "AGENTS.md" {
			agentsByPath[entry.Path] = entry
		}
	}

	candidates := buildAgentsMDCandidates(cleanSub)
	var chosen *gitTreeEntry
	for _, cand := range candidates {
		if e, ok := agentsByPath[cand]; ok {
			if IsReadPathDenied(e.Path, effectiveDeny) {
				return nil, fmt.Errorf("%w: %s is blocked by read_deny_path_globs", domain.ErrPathDenied, e.Path)
			}
			copyE := e
			chosen = &copyE
			break
		}
	}
	if chosen == nil {
		return nil, fmt.Errorf("%w: no AGENTS.md found in tree %s", domain.ErrNotFound, treeSHA)
	}

	raw, err := s.readSingleBlob(ctx, gitDir, chosen.OID, s.maxFileBytes)
	if err != nil {
		return nil, err
	}
	if isBinaryContent(raw) {
		return nil, fmt.Errorf("%w: %s is binary", domain.ErrInvalidInput, chosen.Path)
	}

	budget := ClampAgentsMDTokens(maxTokens)
	text, estTokens, truncated := TruncateToTokenBudget(string(raw), budget)
	return &AgentsMDResult{
		TreeSHA:         treeSHA,
		Path:            chosen.Path,
		Content:         text,
		TrustTier:       trustTier,
		EstimatedTokens: estTokens,
		Truncated:       truncated,
	}, nil
}

// ReadFileContent reads a single file at ref (supporting trunk, jj_change_id:<id>, commit:<sha>,
// and branch refs) while rejecting path traversal ("..") and enforcing merged repository and
// caller read_deny_path_globs BEFORE reading blob content.
func (s *Service) ReadFileContent(ctx context.Context, repoID, ref, filePath string, denyGlobs []string, maxBytes int) (*FileContentResult, error) {
	if s.cfg == nil || s.store == nil {
		return nil, fmt.Errorf("%w: repomap service missing required dependencies", domain.ErrInvalidInput)
	}
	cleanPath, err := ValidateSafeRepoPath(filePath)
	if err != nil {
		return nil, err
	}

	repo, err := s.store.GetRepositoryByID(ctx, repoID)
	if err != nil {
		return nil, err
	}
	policy, err := repo.Policy()
	if err != nil {
		return nil, err
	}
	effectiveDeny := mergeDenyGlobs(policy.ReadDenyPathGlobs, denyGlobs)
	if IsReadPathDenied(cleanPath, effectiveDeny) {
		return nil, fmt.Errorf("%w: path %q is blocked by read_deny_path_globs", domain.ErrPathDenied, cleanPath)
	}

	gitDir, err := s.repoBareGitDir(repo.ID)
	if err != nil {
		return nil, err
	}
	_, _, treeSHA, trustTier, err := s.resolveRefTree(ctx, gitDir, repo, ref)
	if err != nil {
		return nil, err
	}
	displayRef := strings.TrimSpace(ref)
	if displayRef == "" {
		displayRef = "trunk"
	}
	return readTreeFileContent(ctx, s.gitBin, gitDir, treeSHA, displayRef, cleanPath, trustTier, maxBytes)
}

func (s *Service) defaultMaxTokens() int {
	if s.cfg != nil && s.cfg.RepoMapMaxTokens > 0 {
		return ClampRepoMapTokens(s.cfg.RepoMapMaxTokens, DefaultRepoMapTokens)
	}
	return DefaultRepoMapTokens
}

func (s *Service) loadCachedTopology(ctx context.Context, repoID, treeSHA string) (*domain.ContextSnapshot, *RepoTopologySnapshot, bool) {
	snap, err := s.store.GetContextSnapshot(ctx, repoID, treeSHA, domain.ContextIndexTreeSitterRepoMap)
	if err != nil || snap == nil || snap.Status != domain.ContextSnapshotReady || snap.SnapshotBlobSHA256 == nil {
		return nil, nil, false
	}
	rc, _, err := s.blobs.OpenBlob(ctx, *snap.SnapshotBlobSHA256)
	if err != nil {
		return nil, nil, false
	}
	defer rc.Close()

	raw, err := io.ReadAll(rc)
	if err != nil {
		return nil, nil, false
	}
	var topo RepoTopologySnapshot
	if err := json.Unmarshal(raw, &topo); err != nil {
		return nil, nil, false
	}
	return snap, &topo, true
}

func (s *Service) buildAndCacheTopology(ctx context.Context, repoID, gitDir, branchName, commitSHA, treeSHA string, denyGlobs []string) (*domain.ContextSnapshot, *RepoTopologySnapshot, error) {
	key := repoID + ":" + treeSHA
	s.flightMu.Lock()
	if existing, ok := s.flights[key]; ok {
		s.flightMu.Unlock()
		select {
		case <-existing.done:
			return existing.snap, existing.topo, existing.err
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
	}
	flight := &buildFlight{done: make(chan struct{})}
	s.flights[key] = flight
	s.flightMu.Unlock()

	defer func() {
		s.flightMu.Lock()
		delete(s.flights, key)
		s.flightMu.Unlock()
		close(flight.done)
	}()

	// Check DB once more inside single-flight in case another caller finished just before us.
	if snap, topo, ok := s.loadCachedTopology(ctx, repoID, treeSHA); ok {
		filtered := filterTopologyByDenyGlobs(topo, denyGlobs)
		flight.snap, flight.topo = snap, filtered
		return snap, filtered, nil
	}

	start := time.Now()
	topo, symbolTotal, err := s.extractTopologyForTree(ctx, repoID, gitDir, treeSHA, denyGlobs)
	if err != nil {
		flight.err = err
		return nil, nil, err
	}
	payload, err := json.Marshal(topo)
	if err != nil {
		flight.err = err
		return nil, nil, err
	}

	blobSHA, blobSize, err := s.blobs.PutBlob(ctx, strings.NewReader(string(payload)))
	if err != nil {
		flight.err = err
		return nil, nil, err
	}

	defaultBudget := s.defaultMaxTokens()
	baseline := rankAndRenderRepoMap(topo, RepoMapRequest{RepoID: repoID, MaxTokens: defaultBudget}, "", false, defaultBudget)
	summaryInline := baseline.RepoMapText
	if len(summaryInline) > maxSummaryInlineBytes {
		summaryInline, _, _ = TruncateToTokenBudget(summaryInline, (maxSummaryInlineBytes*2)/7)
	}

	durationMS := time.Since(start).Milliseconds()
	if durationMS < 0 {
		durationMS = 0
	}
	snap := &domain.ContextSnapshot{
		ID:                 domain.MustNewID(),
		RepoID:             repoID,
		BranchName:         branchName,
		CommitSHA:          commitSHA,
		TreeSHA:            treeSHA,
		IndexKind:          domain.ContextIndexTreeSitterRepoMap,
		Status:             domain.ContextSnapshotReady,
		TokenBudget:        defaultBudget,
		TokenCount:         baseline.EstimatedTokens,
		FileCount:          len(topo.Files),
		SymbolCount:        symbolTotal,
		SummaryInline:      summaryInline,
		SnapshotBlobSHA256: &blobSHA,
		SnapshotSizeBytes:  blobSize,
		BuildDurationMS:    durationMS,
		CreatedAt:          domain.NowUTC(),
	}
	if err := s.store.UpsertContextSnapshot(ctx, snap); err != nil {
		flight.err = err
		return nil, nil, err
	}

	flight.snap = snap
	flight.topo = topo
	return snap, topo, nil
}

func (s *Service) buildTopologyEphemeral(ctx context.Context, repoID, gitDir, treeSHA string, denyGlobs []string) (*RepoTopologySnapshot, error) {
	topo, _, err := s.extractTopologyForTree(ctx, repoID, gitDir, treeSHA, denyGlobs)
	return topo, err
}

func (s *Service) extractTopologyForTree(ctx context.Context, repoID, gitDir, treeSHA string, denyGlobs []string) (*RepoTopologySnapshot, int, error) {
	entries, err := s.listTreeEntries(ctx, gitDir, treeSHA)
	if err != nil {
		return nil, 0, err
	}
	// Filter out denied paths BEFORE reading blobs or indexing into RepoMap.
	entries = filterEntriesByReadDeny(entries, denyGlobs)

	var indexable []gitTreeEntry
	for _, entry := range entries {
		if _, _, ok := s.registry.Match(entry.Path); ok {
			indexable = append(indexable, entry)
		}
	}

	files := make([]FileTopology, 0, len(indexable))
	symbolTotal := 0
	if err := s.streamTreeBlobs(ctx, gitDir, indexable, s.maxFileBytes, func(entry gitTreeEntry, content []byte) error {
		ext, err := s.registry.Extract(ctx, entry.Path, content)
		if err != nil || ext == nil {
			return nil // Skip malformed/binary files gracefully without aborting whole tree index.
		}
		if ext.Symbols == nil {
			ext.Symbols = []RepoMapSymbol{}
		}
		symbolTotal += len(ext.Symbols)
		files = append(files, FileTopology{
			Path:     entry.Path,
			Language: ext.Language,
			Symbols:  ext.Symbols,
			Imports:  ext.Imports,
			Refs:     ext.Refs,
			ByteSize: int64(len(content)),
		})
		return nil
	}); err != nil {
		return nil, 0, err
	}

	return &RepoTopologySnapshot{
		SchemaVersion: topologySchemaVersion,
		RepoID:        repoID,
		TreeSHA:       treeSHA,
		Files:         files,
	}, symbolTotal, nil
}

func filterTopologyByDenyGlobs(topo *RepoTopologySnapshot, denyGlobs []string) *RepoTopologySnapshot {
	if topo == nil || len(denyGlobs) == 0 {
		return topo
	}
	filtered := make([]FileTopology, 0, len(topo.Files))
	for _, f := range topo.Files {
		if IsReadPathDenied(f.Path, denyGlobs) {
			continue
		}
		filtered = append(filtered, f)
	}
	return &RepoTopologySnapshot{
		SchemaVersion: topo.SchemaVersion,
		RepoID:        topo.RepoID,
		TreeSHA:       topo.TreeSHA,
		Files:         filtered,
	}
}

func hasAdditionalGlobs(base, extra []string) bool {
	if len(extra) == 0 {
		return false
	}
	seen := make(map[string]struct{}, len(base))
	for _, g := range base {
		if t := strings.TrimSpace(g); t != "" {
			seen[t] = struct{}{}
		}
	}
	for _, g := range extra {
		if t := strings.TrimSpace(g); t != "" {
			if _, ok := seen[t]; !ok {
				return true
			}
		}
	}
	return false
}

func sanitizeRepoSubpath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "." {
		return "", nil
	}
	if strings.ContainsRune(trimmed, 0) || strings.ContainsRune(trimmed, '\\') {
		return "", fmt.Errorf("%w: invalid subpath %q", domain.ErrPathDenied, raw)
	}
	if strings.HasPrefix(trimmed, "/") {
		return "", fmt.Errorf("%w: absolute subpath %q is forbidden", domain.ErrPathDenied, raw)
	}
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == ".." {
			return "", fmt.Errorf("%w: path traversal in subpath %q is forbidden", domain.ErrPathDenied, raw)
		}
	}
	cleaned := path.Clean(trimmed)
	if cleaned == "." {
		return "", nil
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", fmt.Errorf("%w: normalized subpath %q escapes root", domain.ErrPathDenied, raw)
	}
	return cleaned, nil
}

func buildAgentsMDCandidates(cleanSub string) []string {
	var candidates []string
	if cleanSub != "" {
		cur := strings.TrimSuffix(cleanSub, "/")
		for cur != "" && cur != "." {
			if strings.HasSuffix(cur, "/AGENTS.md") || cur == "AGENTS.md" {
				candidates = append(candidates, cur)
			} else {
				candidates = append(candidates, cur+"/AGENTS.md")
			}
			parent := path.Dir(cur)
			if parent == cur {
				break
			}
			cur = parent
		}
	}
	candidates = append(candidates, "AGENTS.md")
	return dedupePreserveOrder(candidates)
}

func dedupePreserveOrder(items []string) []string {
	seen := make(map[string]struct{}, len(items))
	var out []string
	for _, item := range items {
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out
}

var _ = errors.Is
