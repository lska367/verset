package repomap

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/lska367/verset/internal/config"
	"github.com/lska367/verset/internal/domain"
)

var validHexSHARegex = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)

type gitTreeEntry struct {
	Mode string
	OID  string
	Path string
}

func (s *Service) repoBareGitDir(repoID string) (string, error) {
	if repoID == "" || strings.ContainsAny(repoID, "/\\\x00") || repoID == "." || repoID == ".." {
		return "", fmt.Errorf("%w: invalid repository id %q", domain.ErrInvalidInput, repoID)
	}
	gitDir := filepath.Join(s.cfg.ReposDir(), repoID, "repo.git")
	info, err := os.Stat(gitDir)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("%w: repository storage missing for %s", domain.ErrNotFound, repoID)
	}
	return gitDir, nil
}

func (s *Service) resolveRefTree(ctx context.Context, gitDir string, repo *domain.Repository, ref string) (branchName, commitSHA, treeSHA, trustTier string, err error) {
	trimmed := strings.TrimSpace(ref)
	if strings.HasPrefix(trimmed, "-") || strings.ContainsAny(trimmed, "\x00\r\n") {
		return "", "", "", "", fmt.Errorf("%w: invalid ref %q", domain.ErrInvalidInput, ref)
	}

	branchName = repo.DefaultBranch
	if branchName == "" {
		branchName = "main"
	}
	trustTier = TrustTierTrustedLocal

	switch {
	case trimmed == "" || trimmed == "trunk":
		refTarget := "refs/heads/" + branchName
		commitSHA, err = s.gitRevParseVerify(ctx, gitDir, refTarget+"^{commit}")
		if err != nil && repo.HeadCommitSHA != nil && *repo.HeadCommitSHA != "" {
			commitSHA = *repo.HeadCommitSHA
			err = nil
		}
		if err != nil || commitSHA == "" {
			return "", "", "", "", fmt.Errorf("%w: trunk %q has no commits", domain.ErrNotFound, branchName)
		}

	case strings.HasPrefix(trimmed, "jj_change_id:"):
		jjID := strings.TrimPrefix(trimmed, "jj_change_id:")
		if !domain.ValidateJJChangeID(jjID) {
			return "", "", "", "", fmt.Errorf("%w: invalid jj_change_id %q", domain.ErrInvalidInput, jjID)
		}
		ch, gErr := s.store.GetChangeByJJID(ctx, repo.ID, jjID)
		if gErr != nil {
			return "", "", "", "", gErr
		}
		if ch.CurrentCommitSHA == "" {
			return "", "", "", "", fmt.Errorf("%w: change %s has no commit", domain.ErrNotFound, jjID)
		}
		commitSHA = ch.CurrentCommitSHA
		if ch.TaintedOrigin {
			trustTier = TrustTierUntrustedExternal
		}
		branchName = "change/" + jjID
		if ch.CurrentTreeSHA != "" {
			return branchName, commitSHA, ch.CurrentTreeSHA, trustTier, nil
		}

	case strings.HasPrefix(trimmed, "commit:"):
		rawSHA := strings.TrimPrefix(trimmed, "commit:")
		if !validHexSHARegex.MatchString(rawSHA) {
			return "", "", "", "", fmt.Errorf("%w: invalid commit sha %q", domain.ErrInvalidInput, rawSHA)
		}
		commitSHA, err = s.gitRevParseVerify(ctx, gitDir, rawSHA+"^{commit}")
		if err != nil {
			return "", "", "", "", fmt.Errorf("%w: commit %q not found", domain.ErrNotFound, rawSHA)
		}
		branchName = "commit"

	default:
		if strings.HasPrefix(trimmed, "refs/mirrors/") {
			trustTier = TrustTierUntrustedExternal
		}
		if validHexSHARegex.MatchString(trimmed) {
			commitSHA, err = s.gitRevParseVerify(ctx, gitDir, trimmed+"^{commit}")
		} else if strings.HasPrefix(trimmed, "refs/") {
			commitSHA, err = s.gitRevParseVerify(ctx, gitDir, trimmed+"^{commit}")
		} else {
			commitSHA, err = s.gitRevParseVerify(ctx, gitDir, "refs/heads/"+trimmed+"^{commit}")
			if err != nil {
				commitSHA, err = s.gitRevParseVerify(ctx, gitDir, trimmed+"^{commit}")
			}
		}
		if err != nil {
			return "", "", "", "", fmt.Errorf("%w: ref %q not found", domain.ErrNotFound, trimmed)
		}
		branchName = trimmed
	}

	treeSHA, err = s.gitRevParseVerify(ctx, gitDir, commitSHA+"^{tree}")
	if err != nil {
		return "", "", "", "", fmt.Errorf("%w: tree for commit %s not found: %v", domain.ErrNotFound, commitSHA, err)
	}
	return branchName, commitSHA, treeSHA, trustTier, nil
}

func (s *Service) gitRevParseVerify(ctx context.Context, gitDir, rev string) (string, error) {
	out, err := s.runGitReadOnly(ctx, gitDir, "rev-parse", "--verify", "--quiet", rev)
	if err != nil {
		return "", err
	}
	sha := strings.TrimSpace(string(out))
	if sha == "" {
		return "", domain.ErrNotFound
	}
	return sha, nil
}

func (s *Service) listTreeEntries(ctx context.Context, gitDir, treeSHA string) ([]gitTreeEntry, error) {
	if !validHexSHARegex.MatchString(treeSHA) {
		return nil, fmt.Errorf("%w: invalid tree sha %q", domain.ErrInvalidInput, treeSHA)
	}
	raw, err := s.runGitReadOnly(ctx, gitDir, "ls-tree", "-r", "-z", treeSHA)
	if err != nil {
		return nil, fmt.Errorf("repomap: ls-tree %s: %w", treeSHA, err)
	}

	var entries []gitTreeEntry
	parts := bytes.Split(raw, []byte{0})
	for _, rec := range parts {
		if len(rec) == 0 {
			continue
		}
		tabIdx := bytes.IndexByte(rec, '\t')
		if tabIdx <= 0 {
			continue
		}
		metaFields := strings.Fields(string(rec[:tabIdx]))
		if len(metaFields) != 3 {
			continue
		}
		mode, objType, oid := metaFields[0], metaFields[1], metaFields[2]
		relPath := string(rec[tabIdx+1:])
		// Only inspect normal regular blobs; skip submodules (160000) and symlinks (120000).
		if objType != "blob" || mode == "120000" || relPath == "" {
			continue
		}
		entries = append(entries, gitTreeEntry{
			Mode: mode,
			OID:  oid,
			Path: relPath,
		})
	}
	return entries, nil
}

func (s *Service) streamTreeBlobs(ctx context.Context, gitDir string, entries []gitTreeEntry, maxBytes int64, fn func(entry gitTreeEntry, content []byte) error) error {
	if len(entries) == 0 {
		return nil
	}

	cmd := exec.CommandContext(ctx, s.gitBin, "-C", gitDir, "cat-file", "--batch")
	cmd.Env = cleanGitEnv()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("repomap: start cat-file --batch: %w", err)
	}

	writeErrCh := make(chan error, 1)
	go func() {
		defer close(writeErrCh)
		bw := bufio.NewWriterSize(stdin, 16*1024)
		for _, e := range entries {
			if ctx.Err() != nil {
				_ = stdin.Close()
				return
			}
			if _, wErr := fmt.Fprintln(bw, e.OID); wErr != nil {
				_ = stdin.Close()
				writeErrCh <- wErr
				return
			}
		}
		if fErr := bw.Flush(); fErr != nil {
			_ = stdin.Close()
			writeErrCh <- fErr
			return
		}
		_ = stdin.Close()
	}()

	reader := bufio.NewReaderSize(stdout, 64*1024)
	var cbErr error
	for _, entry := range entries {
		line, rErr := reader.ReadString('\n')
		if rErr != nil {
			if cbErr == nil {
				cbErr = fmt.Errorf("repomap: read cat-file header for %s: %w", entry.Path, rErr)
			}
			break
		}
		header := strings.TrimRight(line, "\r\n")
		fields := strings.Fields(header)
		if len(fields) < 3 || fields[1] == "missing" {
			continue
		}
		objType := fields[1]
		size, pErr := strconv.ParseInt(fields[2], 10, 64)
		if pErr != nil || size < 0 {
			continue
		}

		if objType != "blob" || (maxBytes > 0 && size > maxBytes) {
			if _, dErr := io.CopyN(io.Discard, reader, size+1); dErr != nil {
				cbErr = dErr
				break
			}
			continue
		}

		buf := make([]byte, int(size)+1)
		if _, fErr := io.ReadFull(reader, buf); fErr != nil {
			cbErr = fErr
			break
		}
		content := buf[:size]
		if cbErr == nil {
			if err := fn(entry, content); err != nil {
				cbErr = err
				break
			}
		}
	}

	// Drain remaining pipe output cleanly if early stop occurred (e.g. lexical max_results).
	_, _ = io.Copy(io.Discard, reader)
	waitErr := cmd.Wait()
	<-writeErrCh

	if cbErr != nil {
		return cbErr
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if waitErr != nil && !errors.Is(ctx.Err(), context.Canceled) {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = waitErr.Error()
		}
		return fmt.Errorf("repomap: cat-file --batch failed: %s", msg)
	}
	return nil
}

func (s *Service) readSingleBlob(ctx context.Context, gitDir, oid string, maxBytes int64) ([]byte, error) {
	if !validHexSHARegex.MatchString(oid) {
		return nil, fmt.Errorf("%w: invalid object id %q", domain.ErrInvalidInput, oid)
	}
	out, err := s.runGitReadOnly(ctx, gitDir, "cat-file", "blob", oid)
	if err != nil {
		return nil, err
	}
	if maxBytes > 0 && int64(len(out)) > maxBytes {
		return out[:maxBytes], nil
	}
	return out, nil
}

func (s *Service) runGitReadOnly(ctx context.Context, gitDir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, s.gitBin, append([]string{"-C", gitDir}, args...)...)
	cmd.Env = cleanGitEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("%w (%s)", err, msg)
	}
	return stdout.Bytes(), nil
}

func cleanGitEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		key, _, ok := strings.Cut(kv, "=")
		if !ok || strings.HasPrefix(key, "GIT_") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "LC_ALL=C", "LANG=C", "GIT_TERMINAL_PROMPT=0")
}

// ValidateSafeRepoPath validates and normalizes a repository-relative POSIX file path,
// strictly rejecting empty paths, NUL bytes, Windows backslashes, absolute paths, and
// "." / ".." traversal segments.
func ValidateSafeRepoPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%w: empty repository path", domain.ErrPathDenied)
	}
	if strings.ContainsRune(trimmed, 0) {
		return "", fmt.Errorf("%w: NUL byte in path %q", domain.ErrPathDenied, raw)
	}
	if strings.ContainsRune(trimmed, '\\') {
		return "", fmt.Errorf("%w: backslash not permitted in repository path %q", domain.ErrPathDenied, raw)
	}
	if strings.HasPrefix(trimmed, "/") || strings.HasSuffix(trimmed, "/") {
		return "", fmt.Errorf("%w: path %q must be relative without leading or trailing slash", domain.ErrPathDenied, raw)
	}
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("%w: path traversal or non-canonical segment in %q", domain.ErrPathDenied, raw)
		}
	}
	cleaned := path.Clean(trimmed)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") || cleaned != trimmed {
		return "", fmt.Errorf("%w: non-canonical path %q", domain.ErrPathDenied, raw)
	}
	return cleaned, nil
}

// IsReadPathDenied reports whether rawPath is unsafe (traversal/invalid) or matches any
// pattern in denyGlobs using doublestar/v4 glob semantics.
// Unanchored filename globs without a slash (e.g. ".env*", "*.key") match both root and
// nested basenames; globs with a slash or explicit leading "/"/"./" match full relative paths.
func IsReadPathDenied(rawPath string, denyGlobs []string) bool {
	cleanPath, err := ValidateSafeRepoPath(rawPath)
	if err != nil {
		return true
	}
	if len(denyGlobs) == 0 {
		return false
	}
	base := path.Base(cleanPath)
	for _, rawGlob := range denyGlobs {
		g := strings.TrimSpace(rawGlob)
		if g == "" {
			continue
		}
		g = strings.ReplaceAll(g, "\\", "/")
		anchored := strings.HasPrefix(g, "/") || strings.HasPrefix(g, "./")
		g = strings.TrimPrefix(g, "./")
		g = strings.TrimPrefix(g, "/")
		if g == "" {
			continue
		}
		if strings.HasSuffix(g, "/") {
			g += "**"
		}
		if ok, err := doublestar.Match(g, cleanPath); err == nil && ok {
			return true
		}
		// Match directory itself if glob ends with "/**" (e.g. "secrets/**" vs "secrets").
		if strings.HasSuffix(g, "/**") {
			prefix := strings.TrimSuffix(g, "/**")
			if cleanPath == prefix {
				return true
			}
		}
		// Unanchored basename globs (e.g. ".env*", "*.pem") match in any subdirectory too.
		if !anchored && !strings.Contains(g, "/") {
			if ok, err := doublestar.Match(g, base); err == nil && ok {
				return true
			}
		}
	}
	return false
}

func mergeDenyGlobs(a, b []string) []string {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, list := range [][]string{a, b} {
		for _, g := range list {
			trimmed := strings.TrimSpace(g)
			if trimmed == "" {
				continue
			}
			if _, ok := seen[trimmed]; ok {
				continue
			}
			seen[trimmed] = struct{}{}
			out = append(out, trimmed)
		}
	}
	return out
}

func filterEntriesByReadDeny(entries []gitTreeEntry, denyGlobs []string) []gitTreeEntry {
	if len(denyGlobs) == 0 || len(entries) == 0 {
		return entries
	}
	out := make([]gitTreeEntry, 0, len(entries))
	for _, entry := range entries {
		if IsReadPathDenied(entry.Path, denyGlobs) {
			continue
		}
		out = append(out, entry)
	}
	return out
}

// ReadFileContent reads a single file at ref directly from a Git repository path (either a
// bare repo.git directory, a parent repo directory containing repo.git, or a working repo),
// strictly rejecting path traversal ("..") and checking denyGlobs BEFORE reading blob content.
func ReadFileContent(ctx context.Context, repoPath, ref, filePath string, denyGlobs []string, maxBytes int) (*FileContentResult, error) {
	cleanPath, err := ValidateSafeRepoPath(filePath)
	if err != nil {
		return nil, err
	}
	if IsReadPathDenied(cleanPath, denyGlobs) {
		return nil, fmt.Errorf("%w: path %q is blocked by read_deny_path_globs", domain.ErrPathDenied, cleanPath)
	}

	gitDir, err := resolveGitRepoDir(repoPath)
	if err != nil {
		return nil, err
	}

	trimmedRef := strings.TrimSpace(ref)
	if strings.HasPrefix(trimmedRef, "-") || strings.ContainsAny(trimmedRef, "\x00\r\n") {
		return nil, fmt.Errorf("%w: invalid ref %q", domain.ErrInvalidInput, ref)
	}

	gitBin := config.DefaultGitBin
	if resolved, lErr := exec.LookPath(gitBin); lErr == nil {
		gitBin = resolved
	}

	trustTier := TrustTierTrustedLocal
	if strings.HasPrefix(trimmedRef, "refs/mirrors/") {
		trustTier = TrustTierUntrustedExternal
	}

	commitSHA, resolvedRef, err := resolveStandaloneGitCommit(ctx, gitBin, gitDir, trimmedRef)
	if err != nil {
		return nil, err
	}
	treeSHAOut, err := runGitReadOnlyBin(ctx, gitBin, gitDir, "rev-parse", "--verify", "--quiet", commitSHA+"^{tree}")
	if err != nil {
		return nil, fmt.Errorf("%w: tree for commit %s not found: %v", domain.ErrNotFound, commitSHA, err)
	}
	treeSHA := strings.TrimSpace(string(treeSHAOut))
	if !validHexSHARegex.MatchString(treeSHA) {
		return nil, fmt.Errorf("%w: invalid resolved tree sha", domain.ErrNotFound)
	}
	return readTreeFileContent(ctx, gitBin, gitDir, treeSHA, resolvedRef, cleanPath, trustTier, maxBytes)
}

func resolveGitRepoDir(repoPath string) (string, error) {
	trimmed := strings.TrimSpace(repoPath)
	if trimmed == "" || strings.ContainsRune(trimmed, 0) {
		return "", fmt.Errorf("%w: invalid repository path", domain.ErrInvalidInput)
	}
	nestedBare := filepath.Join(trimmed, "repo.git")
	if info, err := os.Stat(nestedBare); err == nil && info.IsDir() {
		return nestedBare, nil
	}
	info, err := os.Stat(trimmed)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("%w: repository path %q not found", domain.ErrNotFound, trimmed)
	}
	return trimmed, nil
}

func resolveStandaloneGitCommit(ctx context.Context, gitBin, gitDir, trimmedRef string) (commitSHA, displayRef string, err error) {
	if trimmedRef == "" || trimmedRef == "trunk" {
		for _, candidate := range []string{"HEAD", "refs/heads/main", "refs/heads/master"} {
			if out, gErr := runGitReadOnlyBin(ctx, gitBin, gitDir, "rev-parse", "--verify", "--quiet", candidate+"^{commit}"); gErr == nil {
				if sha := strings.TrimSpace(string(out)); sha != "" {
					if trimmedRef == "" {
						return sha, candidate, nil
					}
					return sha, trimmedRef, nil
				}
			}
		}
		return "", "", fmt.Errorf("%w: repository has no commits on default ref", domain.ErrNotFound)
	}
	if strings.HasPrefix(trimmedRef, "commit:") {
		rawSHA := strings.TrimPrefix(trimmedRef, "commit:")
		if !validHexSHARegex.MatchString(rawSHA) {
			return "", "", fmt.Errorf("%w: invalid commit sha %q", domain.ErrInvalidInput, rawSHA)
		}
		out, gErr := runGitReadOnlyBin(ctx, gitBin, gitDir, "rev-parse", "--verify", "--quiet", rawSHA+"^{commit}")
		if gErr != nil {
			return "", "", fmt.Errorf("%w: commit %q not found", domain.ErrNotFound, rawSHA)
		}
		return strings.TrimSpace(string(out)), trimmedRef, nil
	}

	var candidates []string
	if validHexSHARegex.MatchString(trimmedRef) || strings.HasPrefix(trimmedRef, "refs/") {
		candidates = []string{trimmedRef}
	} else {
		candidates = []string{"refs/heads/" + trimmedRef, "refs/tags/" + trimmedRef, trimmedRef}
	}
	for _, cand := range candidates {
		if out, gErr := runGitReadOnlyBin(ctx, gitBin, gitDir, "rev-parse", "--verify", "--quiet", cand+"^{commit}"); gErr == nil {
			if sha := strings.TrimSpace(string(out)); sha != "" {
				return sha, trimmedRef, nil
			}
		}
	}
	return "", "", fmt.Errorf("%w: ref %q not found", domain.ErrNotFound, trimmedRef)
}

func readTreeFileContent(ctx context.Context, gitBin, gitDir, treeSHA, displayRef, cleanPath, trustTier string, maxBytes int) (*FileContentResult, error) {
	if !validHexSHARegex.MatchString(treeSHA) {
		return nil, fmt.Errorf("%w: invalid tree sha %q", domain.ErrInvalidInput, treeSHA)
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxFileReadBytes
	}

	rawEntry, err := runGitReadOnlyBin(ctx, gitBin, gitDir, "ls-tree", "-z", treeSHA, "--", cleanPath)
	if err != nil {
		return nil, fmt.Errorf("repomap: ls-tree %s -- %s: %w", treeSHA, cleanPath, err)
	}
	var entry *gitTreeEntry
	for _, rec := range bytes.Split(rawEntry, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		tabIdx := bytes.IndexByte(rec, '\t')
		if tabIdx <= 0 {
			continue
		}
		fields := strings.Fields(string(rec[:tabIdx]))
		if len(fields) != 3 {
			continue
		}
		rel := string(rec[tabIdx+1:])
		if rel != cleanPath {
			continue
		}
		mode, objType, oid := fields[0], fields[1], fields[2]
		if mode == "120000" {
			return nil, fmt.Errorf("%w: reading symlink %q is forbidden", domain.ErrPathDenied, cleanPath)
		}
		if objType != "blob" {
			return nil, fmt.Errorf("%w: %q is not a regular file", domain.ErrInvalidInput, cleanPath)
		}
		entry = &gitTreeEntry{Mode: mode, OID: oid, Path: rel}
		break
	}
	if entry == nil {
		return nil, fmt.Errorf("%w: file %q not found at ref %q", domain.ErrNotFound, cleanPath, displayRef)
	}
	if !validHexSHARegex.MatchString(entry.OID) {
		return nil, fmt.Errorf("%w: invalid blob oid %q", domain.ErrInvalidInput, entry.OID)
	}

	// Determine exact blob size before streaming bounded bytes.
	var totalSize int64
	if sizeOut, sErr := runGitReadOnlyBin(ctx, gitBin, gitDir, "cat-file", "-s", entry.OID); sErr == nil {
		if parsed, pErr := strconv.ParseInt(strings.TrimSpace(string(sizeOut)), 10, 64); pErr == nil && parsed >= 0 {
			totalSize = parsed
		}
	}

	raw, truncated, err := readBlobBounded(ctx, gitBin, gitDir, entry.OID, int64(maxBytes))
	if err != nil {
		return nil, err
	}
	if totalSize == 0 && len(raw) > 0 {
		totalSize = int64(len(raw))
	}
	if totalSize > int64(maxBytes) {
		truncated = true
	}

	if isBinaryContent(raw) {
		return &FileContentResult{
			Path:      cleanPath,
			Ref:       displayRef,
			TreeSHA:   treeSHA,
			BlobSHA:   entry.OID,
			SizeBytes: totalSize,
			IsBinary:  true,
			Content:   "",
			Truncated: truncated,
			TrustTier: trustTier,
		}, nil
	}

	text := string(raw)
	if truncated {
		// Trim cleanly on UTF-8 rune boundary when capped at maxBytes.
		cut := len(text)
		for cut > 0 && !utf8.ValidString(text[:cut]) {
			cut--
		}
		text = text[:cut]
	}

	return &FileContentResult{
		Path:      cleanPath,
		Ref:       displayRef,
		TreeSHA:   treeSHA,
		BlobSHA:   entry.OID,
		SizeBytes: totalSize,
		IsBinary:  false,
		Content:   text,
		Truncated: truncated,
		TrustTier: trustTier,
	}, nil
}

func readBlobBounded(ctx context.Context, gitBin, gitDir, oid string, maxBytes int64) ([]byte, bool, error) {
	cmd := exec.CommandContext(ctx, gitBin, "-C", gitDir, "cat-file", "blob", oid)
	cmd.Env = cleanGitEnv()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}

	data, readErr := io.ReadAll(io.LimitReader(stdout, maxBytes+1))
	truncated := int64(len(data)) > maxBytes
	if truncated {
		data = data[:maxBytes]
		// Close pipe & terminate subprocess cleanly if blob is much larger than maxBytes.
		_ = stdout.Close()
	}
	waitErr := cmd.Wait()
	if readErr != nil {
		return nil, false, readErr
	}
	if waitErr != nil && !truncated {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = waitErr.Error()
		}
		return nil, false, fmt.Errorf("repomap: cat-file blob %s: %s", oid, msg)
	}
	return data, truncated, nil
}

func runGitReadOnlyBin(ctx context.Context, gitBin, gitDir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, gitBin, append([]string{"-C", gitDir}, args...)...)
	cmd.Env = cleanGitEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("%w (%s)", err, msg)
	}
	return stdout.Bytes(), nil
}
