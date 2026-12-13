package repomap

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/lska367/verset/internal/domain"
)

var errLexicalStop = errors.New("lexical search limit reached")

// SearchLexical performs linear-time RE2 lexical or regex search strictly inside the resolved
// tree_sha object store, enforcing wall-clock timeout, line truncation, result cap, and token budget.
func (s *Service) SearchLexical(ctx context.Context, req LexicalSearchRequest) (*LexicalSearchResult, error) {
	if s.cfg == nil || s.store == nil {
		return nil, fmt.Errorf("%w: repomap service not configured", domain.ErrInvalidInput)
	}
	query := req.Query
	if strings.TrimSpace(query) == "" {
		return nil, fmt.Errorf("%w: query must not be empty", domain.ErrInvalidInput)
	}
	if len(query) > 256 {
		return nil, fmt.Errorf("%w: query exceeds 256 byte limit", domain.ErrInvalidInput)
	}

	maxResults := req.MaxResults
	if maxResults <= 0 {
		maxResults = DefaultLexicalResults
	}
	if maxResults > MaxLexicalResults {
		maxResults = MaxLexicalResults
	}
	maxTokens := ClampLexicalTokens(req.MaxTokens)

	pattern := query
	if !req.IsRegex {
		pattern = regexp.QuoteMeta(query)
	}
	if !req.CaseSensitive {
		pattern = "(?i)" + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid regex pattern: %v", domain.ErrInvalidInput, err)
	}

	for _, g := range req.PathGlobs {
		if strings.ContainsRune(g, 0) || strings.ContainsRune(g, '\\') || strings.HasPrefix(strings.TrimSpace(g), "/") {
			return nil, fmt.Errorf("%w: invalid path glob %q", domain.ErrPathDenied, g)
		}
		for _, seg := range strings.Split(strings.TrimSpace(g), "/") {
			if seg == ".." {
				return nil, fmt.Errorf("%w: path traversal in path glob %q", domain.ErrPathDenied, g)
			}
		}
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
	_, _, treeSHA, trustTier, err := s.resolveRefTree(ctx, gitDir, repo, req.Ref)
	if err != nil {
		return nil, err
	}

	entries, err := s.listTreeEntries(ctx, gitDir, treeSHA)
	if err != nil {
		return nil, err
	}
	// Enforce read_deny_path_globs BEFORE reading any blob content or matching results.
	entries = filterEntriesByReadDeny(entries, effectiveDeny)
	filtered := filterEntriesByGlobs(entries, req.PathGlobs)

	searchCtx, cancel := context.WithTimeout(ctx, s.searchTimeout)
	defer cancel()

	var (
		matches              []LexicalMatch
		totalMatchesEstimate int
		truncated            bool
		usedTokens           = 16 // base JSON envelope overhead estimate
	)

	streamErr := s.streamTreeBlobs(searchCtx, gitDir, filtered, s.maxFileBytes, func(entry gitTreeEntry, content []byte) error {
		if isBinaryContent(content) {
			return nil
		}
		scanner := bufio.NewScanner(bytes.NewReader(content))
		buf := make([]byte, 0, 64*1024)
		scanner.Buffer(buf, int(s.maxFileBytes)+1024)

		lineNo := 0
		for scanner.Scan() {
			lineNo++
			if searchCtx.Err() != nil {
				truncated = true
				return errLexicalStop
			}
			lineBytes := scanner.Bytes()
			if !re.Match(lineBytes) {
				continue
			}

			totalMatchesEstimate++
			if len(matches) >= maxResults {
				truncated = true
				continue
			}

			snippet := TruncateSnippetUTF8(strings.TrimRight(string(lineBytes), "\r"), MaxLexicalLineChars)
			candidate := LexicalMatch{
				Path:      entry.Path,
				Line:      lineNo,
				Snippet:   snippet,
				TrustTier: trustTier,
			}
			entryCost := EstimateTokens(fmt.Sprintf("%s:%d:%s:%s", candidate.Path, candidate.Line, candidate.Snippet, candidate.TrustTier)) + 8
			if len(matches) > 0 && usedTokens+entryCost > maxTokens {
				truncated = true
				return errLexicalStop
			}
			matches = append(matches, candidate)
			usedTokens += entryCost
		}
		if sErr := scanner.Err(); sErr != nil && !errors.Is(sErr, bufio.ErrTooLong) {
			return nil
		}
		return nil
	})

	if streamErr != nil && !errors.Is(streamErr, errLexicalStop) {
		if errors.Is(searchCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			truncated = true
		} else {
			return nil, streamErr
		}
	}
	if matches == nil {
		matches = []LexicalMatch{}
	}
	if len(matches) == 0 {
		usedTokens = EstimateTokens(treeSHA) + 8
	}

	return &LexicalSearchResult{
		TreeSHA:              treeSHA,
		EstimatedTokens:      usedTokens,
		Truncated:            truncated,
		TotalMatchesEstimate: totalMatchesEstimate,
		Matches:              matches,
	}, nil
}

func filterEntriesByGlobs(entries []gitTreeEntry, globs []string) []gitTreeEntry {
	var cleanGlobs []string
	for _, g := range globs {
		g = strings.TrimSpace(strings.TrimPrefix(strings.ReplaceAll(g, "\\", "/"), "./"))
		g = strings.TrimPrefix(g, "/")
		if g != "" {
			cleanGlobs = append(cleanGlobs, g)
		}
		if len(cleanGlobs) >= 16 {
			break
		}
	}
	if len(cleanGlobs) == 0 {
		return entries
	}
	var matched []gitTreeEntry
	for _, entry := range entries {
		for _, g := range cleanGlobs {
			if matchRepoGlob(g, entry.Path) {
				matched = append(matched, entry)
				break
			}
		}
	}
	return matched
}

func matchRepoGlob(pattern, relPath string) bool {
	if pattern == "**" {
		return true
	}
	if !strings.ContainsAny(pattern, "*?[") {
		p := strings.TrimSuffix(pattern, "/")
		return relPath == p || strings.HasPrefix(relPath, p+"/")
	}
	if ok, err := doublestar.Match(pattern, relPath); err == nil && ok {
		return true
	}
	if strings.HasSuffix(pattern, "/**") {
		prefix := strings.TrimSuffix(pattern, "/**")
		return relPath == prefix || strings.HasPrefix(relPath, prefix+"/")
	}
	if strings.HasPrefix(pattern, "**/") {
		sub := strings.TrimPrefix(pattern, "**/")
		if ok, _ := path.Match(sub, path.Base(relPath)); ok {
			return true
		}
	}
	return false
}
