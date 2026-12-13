package jjengine

import (
	"bufio"
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/lska367/verset/internal/domain"
)

const maxCodeOwnersFileBytes = 512 * 1024 // 512 KiB safety cap

var codeOwnersSearchOrder = []string{
	".github/CODEOWNERS",
	"CODEOWNERS",
	"docs/CODEOWNERS",
}

// CodeOwnerRule represents one parsed pattern -> owners mapping in a CODEOWNERS file.
type CodeOwnerRule struct {
	LineNumber int      `json:"line_number"`
	Pattern    string   `json:"pattern"`
	Owners     []string `json:"owners"`
}

// CodeOwnersFile represents a parsed CODEOWNERS file loaded from a repository ref.
type CodeOwnersFile struct {
	Path  string          `json:"path"`
	Ref   string          `json:"ref"`
	Rules []CodeOwnerRule `json:"rules"`
}

// LoadCodeOwners locates and parses the repository CODEOWNERS file at ref, checking
// `.github/CODEOWNERS`, `CODEOWNERS`, and `docs/CODEOWNERS` in standard precedence order.
// Returns domain.ErrNotFound if none of those files exist at ref.
func (s *Service) LoadCodeOwners(ctx context.Context, repoPath, ref string) (*CodeOwnersFile, error) {
	if strings.TrimSpace(ref) == "" {
		ref = "HEAD"
	}
	for _, candidate := range codeOwnersSearchOrder {
		blob, err := s.ReadFile(ctx, repoPath, ref, candidate, maxCodeOwnersFileBytes)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				continue
			}
			return nil, err
		}
		if blob.IsBinary {
			continue
		}
		return ParseCodeOwners(blob.Content, candidate, blob.Ref), nil
	}
	return nil, domain.ErrNotFound
}

// MatchOwnersForPaths resolves the deduplicated required code owners for paths at ref.
// If the repository has no CODEOWNERS file at ref, it returns an empty slice and nil error.
func (s *Service) MatchOwnersForPaths(ctx context.Context, repoPath, ref string, paths []string) ([]string, error) {
	if len(paths) == 0 {
		return []string{}, nil
	}
	co, err := s.LoadCodeOwners(ctx, repoPath, ref)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return []string{}, nil
		}
		return nil, err
	}
	return co.RequiredOwners(paths), nil
}

// ParseCodeOwners parses GitHub-compatible CODEOWNERS syntax into a CodeOwnersFile.
func ParseCodeOwners(content, sourcePath, ref string) *CodeOwnersFile {
	file := &CodeOwnersFile{
		Path:  sourcePath,
		Ref:   ref,
		Rules: make([]CodeOwnerRule, 0),
	}
	sc := bufio.NewScanner(strings.NewReader(content))
	sc.Buffer(make([]byte, 0, 64*1024), maxCodeOwnersFileBytes+1024)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		raw := strings.TrimRight(sc.Text(), "\r")
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		pattern, owners := parseCodeOwnersLine(trimmed)
		if pattern == "" {
			continue
		}
		// Negation patterns starting with '!' are ignored by GitHub CODEOWNERS semantics.
		if strings.HasPrefix(pattern, "!") {
			continue
		}
		file.Rules = append(file.Rules, CodeOwnerRule{
			LineNumber: lineNo,
			Pattern:    pattern,
			Owners:     owners,
		})
	}
	return file
}

func parseCodeOwnersLine(line string) (string, []string) {
	// Parse first token supporting backslash-escaped spaces (`\ `) in file paths.
	var patBuf strings.Builder
	i := 0
	for i < len(line) {
		ch := line[i]
		if ch == '\\' && i+1 < len(line) && line[i+1] == ' ' {
			patBuf.WriteByte(' ')
			i += 2
			continue
		}
		if ch == ' ' || ch == '\t' {
			break
		}
		patBuf.WriteByte(ch)
		i++
	}
	pattern := patBuf.String()
	if pattern == "" {
		return "", nil
	}

	rest := strings.TrimSpace(line[i:])
	owners := make([]string, 0)
	seen := make(map[string]struct{})
	for _, tok := range strings.Fields(rest) {
		if strings.HasPrefix(tok, "#") {
			break
		}
		if _, dup := seen[tok]; !dup {
			seen[tok] = struct{}{}
			owners = append(owners, tok)
		}
	}
	return pattern, owners
}

// MatchPath returns the owners matched by the last matching CODEOWNERS rule for filePath,
// or nil if no rule matches or the last matching rule explicitly clears ownership.
func (f *CodeOwnersFile) MatchPath(filePath string) []string {
	if f == nil || len(f.Rules) == 0 {
		return nil
	}
	norm := normalizeCodeOwnerCandidatePath(filePath)
	if norm == "" {
		return nil
	}
	var matched []string
	for _, rule := range f.Rules {
		if matchCodeOwnerPattern(rule.Pattern, norm) {
			if len(rule.Owners) == 0 {
				matched = nil
			} else {
				matched = rule.Owners
			}
		}
	}
	if len(matched) == 0 {
		return nil
	}
	return slices.Clone(matched)
}

// MatchPaths evaluates last-match-wins CODEOWNERS rules for every path in paths,
// returning a map from path to its matched owners (paths with no owners are omitted).
func (f *CodeOwnersFile) MatchPaths(paths []string) map[string][]string {
	res := make(map[string][]string)
	if f == nil || len(paths) == 0 {
		return res
	}
	for _, p := range paths {
		if owners := f.MatchPath(p); len(owners) > 0 {
			res[p] = owners
		}
	}
	return res
}

// RequiredOwners returns the sorted, deduplicated union of owners required across paths.
func (f *CodeOwnersFile) RequiredOwners(paths []string) []string {
	if f == nil || len(paths) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{})
	out := make([]string, 0)
	for _, p := range paths {
		for _, owner := range f.MatchPath(p) {
			if _, ok := seen[owner]; !ok {
				seen[owner] = struct{}{}
				out = append(out, owner)
			}
		}
	}
	sort.Strings(out)
	return out
}

func normalizeCodeOwnerCandidatePath(p string) string {
	s := strings.TrimSpace(filepath.ToSlash(p))
	for strings.HasPrefix(s, "./") {
		s = strings.TrimPrefix(s, "./")
	}
	s = strings.TrimPrefix(s, "/")
	s = strings.TrimSuffix(s, "/")
	if s == "" || s == "." {
		return ""
	}
	return s
}

func matchCodeOwnerPattern(rawPattern, relPath string) bool {
	if rawPattern == "" || relPath == "" {
		return false
	}
	isDirOnly := strings.HasSuffix(rawPattern, "/")
	patNoTrail := strings.TrimSuffix(rawPattern, "/")
	hasLeadingSlash := strings.HasPrefix(patNoTrail, "/")
	trimmed := strings.TrimPrefix(patNoTrail, "/")
	if trimmed == "" {
		return false
	}
	hasMiddleSlash := strings.Contains(trimmed, "/")
	anchored := hasLeadingSlash || hasMiddleSlash

	matchGlob := func(glob string) bool {
		ok, err := doublestar.Match(glob, relPath)
		return err == nil && ok
	}

	if anchored {
		if isDirOnly {
			return matchGlob(trimmed + "/**")
		}
		if matchGlob(trimmed) {
			return true
		}
		// An anchored path without a wildcard in its final segment (e.g. `/docs` or `**/logs`)
		// also matches files inside a directory with that name, while `docs/*` matches direct children only.
		lastSeg := trimmed
		if idx := strings.LastIndexByte(trimmed, '/'); idx >= 0 {
			lastSeg = trimmed[idx+1:]
		}
		if !strings.ContainsAny(lastSeg, "*?[") {
			return matchGlob(trimmed + "/**")
		}
		return false
	}

	// Unanchored pattern (no leading or middle slash): matches at any directory depth.
	if isDirOnly {
		return matchGlob(trimmed+"/**") || matchGlob("**/"+trimmed+"/**")
	}
	if matchGlob(trimmed) || matchGlob("**/"+trimmed) {
		return true
	}
	if !strings.ContainsAny(trimmed, "*?[") {
		return matchGlob(trimmed+"/**") || matchGlob("**/"+trimmed+"/**")
	}
	return false
}
