package auth

import (
	"fmt"
	"path"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/lska367/verset/internal/domain"
)

// systemRootExactDeny lists hidden VCS and control directories whose exact root name
// must also be blocked (since doublestar "<dir>/**" matches children, not the file/symlink itself).
var systemRootExactDeny = []string{
	".git",
	".jj",
	".verset",
	".forge",
}

// taintedAdditionalGlobs supplements domain.TaintedExtraDenyPathGlobs with shell scripts,
// GitHub config files, and VCS/CI definitions unconditionally denied under tainted sessions.
var taintedAdditionalGlobs = []string{
	".github/**",
	".gitlab-ci.yml",
	"*.sh",
	"**/*.sh",
	"*.bash",
	"**/*.bash",
	"*.mk",
	"**/*.mk",
}

// PathCheckOptions configures write path enforcement for a repository mutation.
type PathCheckOptions struct {
	WritePathGlobs      []string
	DenyPathGlobs       []string
	ExtraProtectedGlobs []string
	TaintState          domain.TaintState
	AllowCleanAgentsMD  bool
}

// NormalizeRepoPath validates and normalizes a repository-relative POSIX path,
// rejecting empty values, traversal segments (".." / "."), leading/trailing slashes,
// duplicate slashes, NUL bytes, Windows backslashes, and unnormalized fragments.
func NormalizeRepoPath(raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("%w: empty repository path", domain.ErrPathDenied)
	}
	if strings.ContainsRune(raw, 0) {
		return "", fmt.Errorf("%w: NUL byte in path %q", domain.ErrPathDenied, raw)
	}
	if strings.ContainsRune(raw, '\\') {
		return "", fmt.Errorf("%w: backslash not permitted in POSIX path %q", domain.ErrPathDenied, raw)
	}
	if strings.HasPrefix(raw, "/") || strings.HasSuffix(raw, "/") {
		return "", fmt.Errorf("%w: path %q must be relative without leading or trailing slash", domain.ErrPathDenied, raw)
	}

	segments := strings.Split(raw, "/")
	for _, seg := range segments {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("%w: unnormalized or traversal segment in path %q", domain.ErrPathDenied, raw)
		}
	}

	cleaned := path.Clean(raw)
	if cleaned != raw || cleaned == "." {
		return "", fmt.Errorf("%w: non-canonical path %q", domain.ErrPathDenied, raw)
	}
	return cleaned, nil
}

// ValidateGlobPatterns checks that every glob pattern is valid doublestar syntax.
func ValidateGlobPatterns(patterns []string) error {
	for _, p := range patterns {
		if p == "" {
			return fmt.Errorf("%w: empty glob pattern", domain.ErrInvalidInput)
		}
		if strings.ContainsRune(p, '\\') || strings.ContainsRune(p, 0) {
			return fmt.Errorf("%w: invalid character in glob %q", domain.ErrInvalidInput, p)
		}
		if !doublestar.ValidatePathPattern(p) {
			return fmt.Errorf("%w: invalid doublestar glob %q", domain.ErrInvalidInput, p)
		}
	}
	return nil
}

// ValidateWritePath verifies that rawPath is a clean relative POSIX path allowed by
// WritePathGlobs and not blocked by system defaults, token DenyPathGlobs, repo sensitive
// globs, or tainted-session escalations.
func ValidateWritePath(rawPath string, opts PathCheckOptions) (string, error) {
	cleanPath, err := NormalizeRepoPath(rawPath)
	if err != nil {
		return "", err
	}
	if !opts.TaintState.Valid() {
		return "", fmt.Errorf("%w: invalid taint state %q", domain.ErrInvalidInput, opts.TaintState)
	}

	isTainted := opts.TaintState.IsTainted()

	// 1. Always enforce root exact hidden directories/symlinks (.git, .jj, .verset, .forge).
	if matchAnyGlob(systemRootExactDeny, cleanPath) {
		return "", fmt.Errorf("%w: protected VCS/control path %q", domain.ErrPathDenied, cleanPath)
	}

	// 2. Under tainted or quarantined sessions, unconditionally escalate protection
	// to block AGENTS.md, CI workflows, build definitions, and shell scripts.
	if isTainted {
		if matchAnyGlob(domain.TaintedExtraDenyPathGlobs, cleanPath) ||
			matchAnyGlob(taintedAdditionalGlobs, cleanPath) ||
			cleanPath == "AGENTS.md" {
			return "", fmt.Errorf("%w: %w: path %q is blocked while session taint_state=%s",
				domain.ErrTaintedForbidden, domain.ErrPathDenied, cleanPath, opts.TaintState)
		}
	}

	// 3. Enforce system default deny globs (with conditional clean AGENTS.md exception).
	for _, pat := range domain.DefaultDenyPathGlobs {
		if pat == "AGENTS.md" && !isTainted && opts.AllowCleanAgentsMD {
			continue
		}
		if matchGlob(pat, cleanPath) {
			return "", fmt.Errorf("%w: protected default deny path %q (pattern %q)", domain.ErrPathDenied, cleanPath, pat)
		}
	}

	// 4. Enforce explicit token deny globs and repository sensitive globs.
	// Note: explicit token deny_path_globs always take precedence over clean repo-level AllowCleanAgentsMD.
	if matchAnyGlob(opts.DenyPathGlobs, cleanPath) {
		return "", fmt.Errorf("%w: path %q matches token deny_path_globs", domain.ErrPathDenied, cleanPath)
	}
	if matchAnyGlob(opts.ExtraProtectedGlobs, cleanPath) {
		return "", fmt.Errorf("%w: path %q matches repository sensitive_path_globs", domain.ErrPathDenied, cleanPath)
	}

	// 5. Require positive match in write_path_globs allowlist.
	if !matchAnyGlob(opts.WritePathGlobs, cleanPath) {
		return "", fmt.Errorf("%w: path %q is outside write_path_globs", domain.ErrPathDenied, cleanPath)
	}

	return cleanPath, nil
}

// ValidateWritePaths validates and normalizes an entire batch of paths atomically.
func ValidateWritePaths(rawPaths []string, opts PathCheckOptions) ([]string, error) {
	if len(rawPaths) == 0 {
		return nil, fmt.Errorf("%w: at least one write path is required", domain.ErrInvalidInput)
	}
	normalized := make([]string, 0, len(rawPaths))
	for _, raw := range rawPaths {
		clean, err := ValidateWritePath(raw, opts)
		if err != nil {
			return nil, err
		}
		normalized = append(normalized, clean)
	}
	return normalized, nil
}

// normalizeReadPath cleans a repo-relative POSIX path for read-exclusion evaluation,
// failing closed on empty paths, NUL bytes, Windows backslashes, absolute paths,
// and any ".." traversal segment.
func normalizeReadPath(raw string) (string, bool) {
	if raw == "" {
		return "", false
	}
	if strings.ContainsRune(raw, 0) || strings.ContainsRune(raw, '\\') {
		return "", false
	}
	if strings.HasPrefix(raw, "/") {
		return "", false
	}
	for _, seg := range strings.Split(raw, "/") {
		if seg == ".." {
			return "", false
		}
	}
	cleaned := path.Clean(raw)
	if cleaned == "" || cleaned == "." || cleaned == ".." ||
		strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", false
	}
	return cleaned, true
}

// IsReadDenied reports whether rawPath is forbidden to read under denyGlobs.
// Path traversal (".."), absolute paths, backslashes, NUL bytes, and empty paths
// always fail closed (returning true), even when denyGlobs is empty.
func IsReadDenied(rawPath string, denyGlobs []string) bool {
	cleanPath, ok := normalizeReadPath(rawPath)
	if !ok {
		return true
	}
	for _, rawPat := range denyGlobs {
		pat := strings.TrimSpace(rawPat)
		if pat == "" {
			continue
		}
		pat = strings.TrimPrefix(pat, "./")
		pat = strings.TrimPrefix(pat, "/")
		if pat == "" {
			continue
		}
		if matchGlob(pat, cleanPath) {
			return true
		}
		// If a deny glob targets a directory subtree (e.g. "secrets/**" or "**/secrets/**"),
		// also deny the directory entry itself ("secrets" or "a/secrets").
		if strings.HasSuffix(pat, "/**") {
			dirPat := strings.TrimSuffix(pat, "/**")
			if dirPat != "" && matchGlob(dirPat, cleanPath) {
				return true
			}
		}
	}
	return false
}

// ValidateReadPath returns the clean normalized repo-relative path if allowed,
// or domain.ErrPathDenied if rawPath is malformed, traverses outside the repo,
// or matches denyGlobs.
func ValidateReadPath(rawPath string, denyGlobs []string) (string, error) {
	cleanPath, ok := normalizeReadPath(rawPath)
	if !ok {
		return "", fmt.Errorf("%w: invalid or traversal read path %q", domain.ErrPathDenied, rawPath)
	}
	if IsReadDenied(cleanPath, denyGlobs) {
		return "", fmt.Errorf("%w: path %q matches read_deny_path_globs", domain.ErrPathDenied, cleanPath)
	}
	return cleanPath, nil
}

func matchAnyGlob(patterns []string, target string) bool {
	for _, pat := range patterns {
		if matchGlob(pat, target) {
			return true
		}
	}
	return false
}

func matchGlob(pattern, target string) bool {
	if pattern == "" {
		return false
	}
	matched, err := doublestar.Match(pattern, target)
	if err != nil {
		return false
	}
	return matched
}
