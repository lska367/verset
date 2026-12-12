package jjengine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/verset-dev/verset/internal/config"
	"github.com/verset-dev/verset/internal/domain"
)

const (
	minGitMajor = 2
	minGitMinor = 42
	minGitPatch = 0

	minJJMajor = 0
	minJJMinor = 48
	minJJPatch = 0

	defaultCommandTimeout = 60 * time.Second
	maxCmdOutputBytes     = 32 * 1024 * 1024 // 32 MiB cap for command stdout/stderr safety
)

var semverRe = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

type semver struct {
	major int
	minor int
	patch int
}

func (v semver) atLeast(min semver) bool {
	if v.major != min.major {
		return v.major > min.major
	}
	if v.minor != min.minor {
		return v.minor > min.minor
	}
	return v.patch >= min.patch
}

func (v semver) String() string {
	return fmt.Sprintf("%d.%d.%d", v.major, v.minor, v.patch)
}

func parseSemver(out string) (semver, error) {
	m := semverRe.FindStringSubmatch(out)
	if len(m) != 4 {
		return semver{}, fmt.Errorf("cannot parse version from %q", strings.TrimSpace(out))
	}
	maj, _ := strconv.Atoi(m[1])
	min, _ := strconv.Atoi(m[2])
	pat, _ := strconv.Atoi(m[3])
	return semver{major: maj, minor: min, patch: pat}, nil
}

// ResolvedBinaries holds validated absolute executable paths and versions for git and jj.
type ResolvedBinaries struct {
	GitBin     string
	GitVersion string
	JJBin      string
	JJVersion  string
}

// ResolveBinaries locates and validates git (>= 2.42.0) and jj (>= 0.48.0).
// jj lookup order: cfg.JJBin -> exec.LookPath("jj") -> $HOME/.local/bin/jj.
func ResolveBinaries(ctx context.Context, cfg *config.Config) (*ResolvedBinaries, error) {
	if cfg == nil {
		cfg = config.DefaultConfig()
	}

	gitPath, err := resolveBinaryPath(cfg.GitBin, "git")
	if err != nil {
		return nil, fmt.Errorf("%w: locate git: %v", ErrVersionUnsupported, err)
	}
	gitVerOut, err := execVersion(ctx, gitPath, "--version")
	if err != nil {
		return nil, fmt.Errorf("%w: check git --version: %v", ErrVersionUnsupported, err)
	}
	gitVer, err := parseSemver(gitVerOut)
	if err != nil {
		return nil, fmt.Errorf("%w: parse git version %q: %v", ErrVersionUnsupported, gitVerOut, err)
	}
	if !gitVer.atLeast(semver{minGitMajor, minGitMinor, minGitPatch}) {
		return nil, fmt.Errorf("%w: git %s < minimum %d.%d.%d", ErrVersionUnsupported, gitVer, minGitMajor, minGitMinor, minGitPatch)
	}

	jjPath, err := resolveJJPath(cfg.JJBin)
	if err != nil {
		return nil, fmt.Errorf("%w: locate jj: %v", ErrVersionUnsupported, err)
	}
	jjVerOut, err := execVersion(ctx, jjPath, "--version")
	if err != nil {
		return nil, fmt.Errorf("%w: check jj --version: %v", ErrVersionUnsupported, err)
	}
	jjVer, err := parseSemver(jjVerOut)
	if err != nil {
		return nil, fmt.Errorf("%w: parse jj version %q: %v", ErrVersionUnsupported, jjVerOut, err)
	}
	if !jjVer.atLeast(semver{minJJMajor, minJJMinor, minJJPatch}) {
		return nil, fmt.Errorf("%w: jj %s < minimum %d.%d.%d", ErrVersionUnsupported, jjVer, minJJMajor, minJJMinor, minJJPatch)
	}

	return &ResolvedBinaries{
		GitBin:     gitPath,
		GitVersion: gitVer.String(),
		JJBin:      jjPath,
		JJVersion:  jjVer.String(),
	}, nil
}

func resolveBinaryPath(configured, fallbackName string) (string, error) {
	candidate := strings.TrimSpace(configured)
	if candidate != "" {
		if strings.ContainsRune(candidate, filepath.Separator) || filepath.IsAbs(candidate) {
			info, err := os.Stat(candidate)
			if err != nil {
				return "", err
			}
			if info.IsDir() {
				return "", fmt.Errorf("%q is a directory", candidate)
			}
			return candidate, nil
		}
		if p, err := exec.LookPath(candidate); err == nil {
			return p, nil
		}
	}
	if fallbackName != "" && fallbackName != candidate {
		if p, err := exec.LookPath(fallbackName); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("binary %q not found in PATH", configured)
}

func resolveJJPath(configured string) (string, error) {
	if p, err := resolveBinaryPath(configured, "jj"); err == nil {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		localJJ := filepath.Join(home, ".local", "bin", "jj")
		if info, statErr := os.Stat(localJJ); statErr == nil && !info.IsDir() {
			return localJJ, nil
		}
	}
	return "", errors.New("jj executable not found via cfg.JJBin, PATH, or $HOME/.local/bin/jj")
}

func execVersion(ctx context.Context, bin string, arg string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, arg)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

func (s *Service) withCmdTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, s.cmdTimeout)
}

func (s *Service) jjEnv(paths repoLayout) []string {
	env := filteredBaseEnv("JJ_CONFIG", "XDG_CONFIG_HOME", "HOME", "PAGER", "JJ_EDITOR", "EDITOR", "VISUAL")
	env = append(env,
		"JJ_CONFIG="+paths.jjConfigPath,
		"XDG_CONFIG_HOME="+paths.jjXDGDir,
		"HOME="+paths.jjHomeDir,
		"LC_ALL=C",
		"PAGER=cat",
		"GIT_TERMINAL_PROMPT=0",
	)
	return env
}

func filteredBaseEnv(dropKeys ...string) []string {
	drop := make(map[string]struct{}, len(dropKeys))
	for _, k := range dropKeys {
		drop[k] = struct{}{}
	}
	base := os.Environ()
	out := make([]string, 0, len(base))
	for _, kv := range base {
		idx := strings.IndexByte(kv, '=')
		if idx <= 0 {
			continue
		}
		if _, skip := drop[kv[:idx]]; skip {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func (s *Service) runJJ(ctx context.Context, paths repoLayout, args ...string) (string, error) {
	fullArgs := make([]string, 0, 7+len(args))
	fullArgs = append(fullArgs,
		"-R", paths.jjDir,
		"--ignore-working-copy",
		"--no-pager",
		"--color=never",
		"--config", "ui.log-word-wrap=false",
	)
	fullArgs = append(fullArgs, args...)
	return s.execCmd(ctx, paths.jjDir, s.jjEnv(paths), "", s.jjBin, fullArgs...)
}

func (s *Service) runJJWorkspace(ctx context.Context, paths repoLayout, workDir string, stdin string, args ...string) (string, error) {
	fullArgs := make([]string, 0, 6+len(args))
	fullArgs = append(fullArgs,
		"-R", workDir,
		"--no-pager",
		"--color=never",
		"--config", "ui.log-word-wrap=false",
	)
	fullArgs = append(fullArgs, args...)
	return s.execCmd(ctx, workDir, s.jjEnv(paths), stdin, s.jjBin, fullArgs...)
}

func (s *Service) runJJBare(ctx context.Context, paths repoLayout, workDir string, args ...string) (string, error) {
	fullArgs := make([]string, 0, 4+len(args))
	fullArgs = append(fullArgs, "--no-pager", "--color=never", "--config", "ui.log-word-wrap=false")
	fullArgs = append(fullArgs, args...)
	return s.execCmd(ctx, workDir, s.jjEnv(paths), "", s.jjBin, fullArgs...)
}

func (s *Service) runGit(ctx context.Context, gitDir string, extraEnv []string, args ...string) (string, error) {
	env := filteredBaseEnv("GIT_TERMINAL_PROMPT", "LC_ALL")
	env = append(env, "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	env = append(env, extraEnv...)

	fullArgs := make([]string, 0, 2+len(args))
	if gitDir != "" {
		fullArgs = append(fullArgs, "-C", gitDir)
	}
	fullArgs = append(fullArgs, args...)
	return s.execCmd(ctx, "", env, "", s.gitBin, fullArgs...)
}

func (s *Service) execCmd(ctx context.Context, dir string, env []string, stdin string, bin string, args ...string) (string, error) {
	cctx, cancel := s.withCmdTimeout(ctx)
	defer cancel()

	cmd := exec.CommandContext(cctx, bin, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	if env != nil {
		cmd.Env = env
	}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}

	var stdout, stderr limitedBuffer
	stdout.limit = maxCmdOutputBytes
	stderr.limit = 4 * 1024 * 1024
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if err != nil {
		errMsg := strings.TrimSpace(stderr.String())
		if errMsg == "" {
			errMsg = strings.TrimSpace(stdout.String())
		}
		return stdout.String(), fmt.Errorf("%s %s failed: %w: %s", filepath.Base(bin), strings.Join(args, " "), err, errMsg)
	}
	return stdout.String(), nil
}

type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.limit <= 0 {
		return b.buf.Write(p)
	}
	remain := b.limit - b.buf.Len()
	if remain > 0 {
		n := len(p)
		if n > remain {
			n = remain
			b.truncated = true
		}
		_, _ = b.buf.Write(p[:n])
	} else {
		b.truncated = true
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	return b.buf.String()
}

const jjLogNDJSONTemplate = `"{\"commit_id\":" ++ json(commit_id) ++ ",\"change_id\":" ++ json(change_id) ++ ",\"parents\":" ++ json(parents.map(|c| c.commit_id())) ++ ",\"conflict\":" ++ json(conflict) ++ ",\"empty\":" ++ json(empty) ++ ",\"description\":" ++ json(description) ++ ",\"author\":" ++ json(author) ++ ",\"bookmarks\":" ++ json(bookmarks.map(|b| b.name())) ++ "}\n"`

func (s *Service) jjLogCommits(ctx context.Context, paths repoLayout, revset string) ([]JJCommitInfo, error) {
	out, err := s.runJJ(ctx, paths, "log", "-r", revset, "--no-graph", "-T", jjLogNDJSONTemplate)
	if err != nil {
		return nil, err
	}
	return parseJJLogNDJSON(out)
}

func (s *Service) jjLogReversedCommits(ctx context.Context, paths repoLayout, revset string) ([]JJCommitInfo, error) {
	out, err := s.runJJ(ctx, paths, "log", "-r", revset, "--no-graph", "--reversed", "-T", jjLogNDJSONTemplate)
	if err != nil {
		return nil, err
	}
	return parseJJLogNDJSON(out)
}

func parseJJLogNDJSON(raw string) ([]JJCommitInfo, error) {
	var commits []JJCommitInfo
	sc := bufio.NewScanner(strings.NewReader(raw))
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var item JJCommitInfo
		if err := json.Unmarshal([]byte(line), &item); err != nil {
			return nil, fmt.Errorf("jjengine: parse jj log NDJSON line %q: %w", line, err)
		}
		commits = append(commits, item)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("jjengine: scan jj log NDJSON: %w", err)
	}
	return commits, nil
}

func (s *Service) getCurrentJJOpID(ctx context.Context, paths repoLayout) (string, error) {
	out, err := s.runJJ(ctx, paths, "op", "log", "-n", "1", "--no-graph", "-T", `self.id() ++ "\n"`)
	if err != nil {
		return "", err
	}
	opID := strings.TrimSpace(out)
	if opID == "" {
		return "", errors.New("jjengine: empty jj operation id")
	}
	return opID, nil
}

func (s *Service) opRestoreAndExport(ctx context.Context, paths repoLayout, opID string) error {
	if strings.TrimSpace(opID) == "" {
		return errors.New("jjengine: cannot restore empty operation id")
	}
	if _, err := s.runJJ(ctx, paths, "op", "restore", opID, "--what", "repo"); err != nil {
		return fmt.Errorf("jjengine: op restore %s: %w", opID, err)
	}
	if _, err := s.runJJ(ctx, paths, "git", "export"); err != nil {
		return fmt.Errorf("jjengine: git export after restore %s: %w", opID, err)
	}
	return nil
}

func (s *Service) getConflictPaths(ctx context.Context, paths repoLayout, rev string) ([]string, error) {
	out, err := s.runJJ(ctx, paths, "resolve", "--list", "-r", rev)
	if err != nil {
		// jj resolve --list exits non-zero if there are no conflicts on the target revision.
		if strings.Contains(err.Error(), "No conflicts found") {
			return []string{}, nil
		}
		return nil, err
	}
	var conflictPaths []string
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) > 0 {
			p := filepath.ToSlash(strings.TrimPrefix(fields[0], "./"))
			conflictPaths = append(conflictPaths, p)
		}
	}
	if conflictPaths == nil {
		conflictPaths = []string{}
	}
	return conflictPaths, nil
}

type gitCommitMeta struct {
	TreeSHA       string
	ChangeIDHdr   string
	ChangeIDTrail string
	Message       string
}

func (s *Service) readGitCommitMeta(ctx context.Context, gitDir, commitSHA string) (*gitCommitMeta, error) {
	raw, err := s.runGit(ctx, gitDir, nil, "cat-file", "commit", commitSHA)
	if err != nil {
		return nil, err
	}
	meta := &gitCommitMeta{}
	splitIdx := strings.Index(raw, "\n\n")
	headerPart := raw
	if splitIdx >= 0 {
		headerPart = raw[:splitIdx]
		meta.Message = raw[splitIdx+2:]
	}
	for _, line := range strings.Split(headerPart, "\n") {
		if strings.HasPrefix(line, "tree ") {
			meta.TreeSHA = strings.TrimSpace(strings.TrimPrefix(line, "tree "))
		} else if strings.HasPrefix(line, "change-id ") {
			meta.ChangeIDHdr = strings.TrimSpace(strings.TrimPrefix(line, "change-id "))
		}
	}
	if meta.TreeSHA == "" {
		return nil, fmt.Errorf("jjengine: missing tree sha in git commit %s", commitSHA)
	}
	meta.ChangeIDTrail = extractChangeIDTrailer(meta.Message)
	return meta, nil
}

func extractChangeIDTrailer(msg string) string {
	lines := strings.Split(strings.TrimSpace(msg), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			break
		}
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "change-id:") {
			return strings.TrimSpace(line[len("change-id:"):])
		}
	}
	return ""
}

type commitDiffStats struct {
	Additions    int
	Deletions    int
	FilesChanged int
	TouchedPaths []string
}

func (s *Service) readCommitDiffStats(ctx context.Context, gitDir, commitSHA string) (commitDiffStats, error) {
	out, err := s.runGit(ctx, gitDir, nil, "diff-tree", "--no-commit-id", "--numstat", "--first-parent", "--root", "-z", commitSHA)
	if err != nil {
		return commitDiffStats{}, err
	}
	var stats commitDiffStats
	tokens := strings.Split(out, "\x00")
	for i := 0; i < len(tokens); i++ {
		rec := tokens[i]
		if rec == "" {
			continue
		}
		parts := strings.SplitN(rec, "\t", 3)
		if len(parts) < 3 {
			continue
		}
		if parts[0] != "-" {
			if n, err := strconv.Atoi(parts[0]); err == nil {
				stats.Additions += n
			}
		}
		if parts[1] != "-" {
			if n, err := strconv.Atoi(parts[1]); err == nil {
				stats.Deletions += n
			}
		}
		p := parts[2]
		if p == "" && i+2 < len(tokens) {
			// -z rename format emits two NUL-terminated paths after empty third tab column.
			src := tokens[i+1]
			dst := tokens[i+2]
			i += 2
			if src != "" {
				stats.TouchedPaths = append(stats.TouchedPaths, src)
			}
			if dst != "" {
				stats.TouchedPaths = append(stats.TouchedPaths, dst)
			}
			stats.FilesChanged++
			continue
		}
		if p != "" {
			stats.TouchedPaths = append(stats.TouchedPaths, p)
			stats.FilesChanged++
		}
	}
	if stats.TouchedPaths == nil {
		stats.TouchedPaths = []string{}
	}
	return stats, nil
}

func (s *Service) gitShowRefsMap(ctx context.Context, gitDir string) (map[string]string, error) {
	cctx, cancel := s.withCmdTimeout(ctx)
	defer cancel()

	cmd := exec.CommandContext(cctx, s.gitBin, "-C", gitDir, "show-ref")
	cmd.Env = append(filteredBaseEnv("GIT_TERMINAL_PROMPT", "LC_ALL"), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	refs := make(map[string]string)
	if err != nil {
		// `git show-ref` exits 1 when an empty repository has zero refs.
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 && len(bytes.TrimSpace(out)) == 0 {
			return refs, nil
		}
		return nil, fmt.Errorf("jjengine: git show-ref in %q: %w: %s", gitDir, err, strings.TrimSpace(string(out)))
	}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) == 2 {
			refs[fields[1]] = fields[0]
		}
	}
	return refs, nil
}

func (s *Service) gitRevParseOptional(ctx context.Context, gitDir, ref string) (string, bool, error) {
	cctx, cancel := s.withCmdTimeout(ctx)
	defer cancel()

	cmd := exec.CommandContext(cctx, s.gitBin, "-C", gitDir, "rev-parse", "--verify", "--quiet", ref)
	cmd.Env = append(filteredBaseEnv("GIT_TERMINAL_PROMPT", "LC_ALL"), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return "", false, nil
		}
		return "", false, fmt.Errorf("jjengine: rev-parse %s: %w: %s", ref, err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), true, nil
}

func (s *Service) gitUpdateRef(ctx context.Context, gitDir, refName, newOID string) error {
	_, err := s.runGit(ctx, gitDir, nil, "update-ref", refName, newOID)
	return err
}

func (s *Service) gitDeleteRef(ctx context.Context, gitDir, refName string) error {
	_, err := s.runGit(ctx, gitDir, nil, "update-ref", "-d", refName)
	return err
}

func (s *Service) gitIsAncestor(ctx context.Context, gitDir, ancestorSHA, descendantSHA string) (bool, error) {
	cctx, cancel := s.withCmdTimeout(ctx)
	defer cancel()

	cmd := exec.CommandContext(cctx, s.gitBin, "-C", gitDir, "merge-base", "--is-ancestor", ancestorSHA, descendantSHA)
	cmd.Env = append(filteredBaseEnv("GIT_TERMINAL_PROMPT", "LC_ALL"), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	if err == nil {
		return true, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return false, nil
	}
	return false, fmt.Errorf("jjengine: merge-base --is-ancestor: %w: %s", err, strings.TrimSpace(string(out)))
}

func (s *Service) gitRevCount(ctx context.Context, gitDir, rangeSpec string) (int, error) {
	out, err := s.runGit(ctx, gitDir, nil, "rev-list", "--count", rangeSpec)
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return 0, fmt.Errorf("jjengine: parse rev-list count %q: %w", out, err)
	}
	return n, nil
}

func (s *Service) validateBranchName(ctx context.Context, branch string) error {
	if strings.TrimSpace(branch) == "" || strings.ContainsAny(branch, "\n\r\t \"'\\") {
		return fmt.Errorf("%w: invalid branch name %q", domain.ErrInvalidInput, branch)
	}
	cctx, cancel := s.withCmdTimeout(ctx)
	defer cancel()
	cmd := exec.CommandContext(cctx, s.gitBin, "check-ref-format", "--branch", branch)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: invalid git branch name %q: %s", domain.ErrInvalidInput, branch, strings.TrimSpace(string(out)))
	}
	return nil
}

func (s *Service) restoreGitRefs(ctx context.Context, gitDir string, targetRefs map[string]string) error {
	currentRefs, err := s.gitShowRefsMap(ctx, gitDir)
	if err != nil {
		return err
	}
	var errs []error
	for ref := range currentRefs {
		if _, wanted := targetRefs[ref]; !wanted {
			if err := s.gitDeleteRef(ctx, gitDir, ref); err != nil {
				errs = append(errs, err)
			}
		}
	}
	for ref, oid := range targetRefs {
		if cur, ok := currentRefs[ref]; !ok || cur != oid {
			if err := s.gitUpdateRef(ctx, gitDir, ref, oid); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}
