package jjengine

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lska367/verset/internal/domain"
)

const (
	defaultReadFileMaxBytes = 1024 * 1024      // 1 MiB default file read cap
	maxCompareUnifiedBytes  = 2 * 1024 * 1024  // 2 MiB combined unified diff cap
	defaultCommitListLimit  = 50
	maxCommitListLimit      = 500
	maxCompareCommits       = 250
)

// TreeEntry represents a single entry in a Git tree directory listing.
type TreeEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Type string `json:"type"` // "blob" | "tree" | "commit"
	Mode string `json:"mode"`
	SHA  string `json:"sha"`
	Size int64  `json:"size"`
}

// FileBlob represents the bounded read result of a Git blob at a specific ref and path.
type FileBlob struct {
	Path      string `json:"path"`
	Ref       string `json:"ref"`
	SHA       string `json:"sha"`
	Size      int64  `json:"size"`
	IsBinary  bool   `json:"is_binary"`
	Content   string `json:"content"`
	Truncated bool   `json:"truncated"`
}

// BranchInfo describes a Git branch under refs/heads/.
type BranchInfo struct {
	Name      string `json:"name"`
	CommitSHA string `json:"commit_sha"`
	IsDefault bool   `json:"is_default"`
	Subject   string `json:"subject,omitempty"`
	Author    string `json:"author,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

// TagInfo describes a lightweight or annotated Git tag under refs/tags/.
type TagInfo struct {
	Name        string `json:"name"`
	ObjectSHA   string `json:"object_sha"`
	CommitSHA   string `json:"commit_sha"`
	IsAnnotated bool   `json:"is_annotated"`
	Message     string `json:"message,omitempty"`
	TaggerName  string `json:"tagger_name,omitempty"`
	TaggerEmail string `json:"tagger_email,omitempty"`
	TaggedAt    string `json:"tagged_at,omitempty"`
}

// CommitInfo describes a Git commit returned by ListCommits or CompareRefs.
type CommitInfo struct {
	SHA         string   `json:"sha"`
	Parents     []string `json:"parents"`
	AuthorName  string   `json:"author_name"`
	AuthorEmail string   `json:"author_email"`
	AuthoredAt  string   `json:"authored_at"`
	Subject     string   `json:"subject"`
	Body        string   `json:"body"`
}

// BlameLine represents a single attributed source line parsed from `git blame --line-porcelain`.
type BlameLine struct {
	LineNo      int    `json:"line_no"`
	OrigLineNo  int    `json:"orig_line_no"`
	CommitSHA   string `json:"commit_sha"`
	AuthorName  string `json:"author_name"`
	AuthorEmail string `json:"author_email"`
	AuthoredAt  string `json:"authored_at"`
	Summary     string `json:"summary"`
	Content     string `json:"content"`
}

// CompareResult summarizes commits, file stats, and diffs between two Git refs.
type CompareResult struct {
	BaseSHA     string       `json:"base_sha"`
	HeadSHA     string       `json:"head_sha"`
	MergeBase   string       `json:"merge_base,omitempty"`
	AheadBy     int          `json:"ahead_by"`
	BehindBy    int          `json:"behind_by"`
	Commits     []CommitInfo `json:"commits"`
	Files       []DiffFile   `json:"files"`
	UnifiedDiff string       `json:"unified_diff"`
	Truncated   bool         `json:"truncated,omitempty"`
}

type resolvedRepoTarget struct {
	paths     repoLayout
	gitDir    string
	repoID    string
	isManaged bool
	hasJJ     bool
}

// resolveRepoTarget resolves repoPath whether the caller passed a repoID, a Verset repo base
// directory ($VERSET_DATA_DIR/repos/<repo_id>), or directly a bare Git directory (repo.git).
func (s *Service) resolveRepoTarget(repoPath string) (resolvedRepoTarget, error) {
	raw := strings.TrimSpace(repoPath)
	if raw == "" || strings.ContainsAny(raw, "\x00\r\n") {
		return resolvedRepoTarget{}, fmt.Errorf("%w: invalid repo path %q", domain.ErrInvalidInput, repoPath)
	}
	if strings.HasPrefix(raw, "-") {
		return resolvedRepoTarget{}, fmt.Errorf("%w: repo path must not start with '-'", domain.ErrInvalidInput)
	}

	// Case 1: Plain repoID (no path separators).
	if !strings.ContainsAny(raw, `/\`) {
		paths, err := s.repoPaths(raw)
		if err != nil {
			return resolvedRepoTarget{}, err
		}
		if _, err := os.Stat(filepath.Join(paths.gitDir, "HEAD")); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return resolvedRepoTarget{}, fmt.Errorf("%w: repository %q not initialized", domain.ErrNotFound, raw)
			}
			return resolvedRepoTarget{}, err
		}
		_, jjErr := os.Stat(filepath.Join(paths.jjDir, ".jj"))
		return resolvedRepoTarget{
			paths:     paths,
			gitDir:    paths.gitDir,
			repoID:    raw,
			isManaged: true,
			hasJJ:     jjErr == nil,
		}, nil
	}

	absPath, err := filepath.Abs(raw)
	if err != nil {
		return resolvedRepoTarget{}, fmt.Errorf("%w: resolve repo path %q: %v", domain.ErrInvalidInput, repoPath, err)
	}
	absReposRoot, _ := filepath.Abs(s.cfg.ReposDir())

	// Case 2: Base repo directory containing repo.git/HEAD.
	candidateGit := filepath.Join(absPath, "repo.git")
	if _, err := os.Stat(filepath.Join(candidateGit, "HEAD")); err == nil {
		repoID := filepath.Base(absPath)
		isManaged := absReposRoot != "" && filepath.Clean(filepath.Dir(absPath)) == filepath.Clean(absReposRoot) && validateRepoID(repoID) == nil
		paths := s.layoutFromBaseDir(absPath, repoID)
		_, jjErr := os.Stat(filepath.Join(paths.jjDir, ".jj"))
		return resolvedRepoTarget{
			paths:     paths,
			gitDir:    candidateGit,
			repoID:    repoID,
			isManaged: isManaged,
			hasJJ:     jjErr == nil,
		}, nil
	}

	// Case 3: Direct bare git directory containing HEAD.
	if _, err := os.Stat(filepath.Join(absPath, "HEAD")); err == nil {
		if filepath.Base(absPath) == "repo.git" {
			baseDir := filepath.Dir(absPath)
			repoID := filepath.Base(baseDir)
			isManaged := absReposRoot != "" && filepath.Clean(filepath.Dir(baseDir)) == filepath.Clean(absReposRoot) && validateRepoID(repoID) == nil
			paths := s.layoutFromBaseDir(baseDir, repoID)
			_, jjErr := os.Stat(filepath.Join(paths.jjDir, ".jj"))
			return resolvedRepoTarget{
				paths:     paths,
				gitDir:    absPath,
				repoID:    repoID,
				isManaged: isManaged,
				hasJJ:     jjErr == nil,
			}, nil
		}
		return resolvedRepoTarget{
			gitDir: absPath,
		}, nil
	}

	return resolvedRepoTarget{}, fmt.Errorf("%w: git repository not found at %q", domain.ErrNotFound, repoPath)
}

func (s *Service) layoutFromBaseDir(baseDir, repoID string) repoLayout {
	return repoLayout{
		repoID:         repoID,
		baseDir:        baseDir,
		lockPath:       filepath.Join(baseDir, ".repo.lock"),
		journalPath:    filepath.Join(baseDir, "tx_journal.json"),
		gitDir:         filepath.Join(baseDir, "repo.git"),
		jjDir:          filepath.Join(baseDir, "jj"),
		jjConfigPath:   filepath.Join(baseDir, "jj.config.toml"),
		jjXDGDir:       filepath.Join(baseDir, ".jj_xdg"),
		jjHomeDir:      filepath.Join(baseDir, ".jj_home"),
		workspacesRoot: filepath.Join(s.cfg.TmpDir(), "workspaces"),
	}
}

func validateGitRefArg(ref string) (string, error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return "", fmt.Errorf("%w: ref must not be empty", domain.ErrInvalidInput)
	}
	if strings.HasPrefix(trimmed, "-") || strings.HasPrefix(trimmed, "/") || strings.HasSuffix(trimmed, "/") {
		return "", fmt.Errorf("%w: invalid git ref %q", domain.ErrInvalidInput, ref)
	}
	if strings.Contains(trimmed, "..") || strings.Contains(trimmed, "@{") || strings.Contains(trimmed, "//") {
		return "", fmt.Errorf("%w: invalid git ref %q", domain.ErrInvalidInput, ref)
	}
	if strings.ContainsAny(trimmed, " \t\r\n\x00:\\?*[]") {
		return "", fmt.Errorf("%w: invalid git ref %q", domain.ErrInvalidInput, ref)
	}
	return trimmed, nil
}

func validateBrowseDirPath(dirPath string) (string, error) {
	raw := strings.TrimSpace(dirPath)
	if raw == "" || raw == "." || raw == "/" {
		return "", nil
	}
	if strings.ContainsAny(raw, "\x00\r\n\\") {
		return "", fmt.Errorf("%w: invalid path %q", domain.ErrInvalidInput, dirPath)
	}
	if strings.HasPrefix(raw, "-") {
		return "", fmt.Errorf("%w: path %q must not start with '-'", domain.ErrInvalidInput, dirPath)
	}
	trimmed := strings.TrimPrefix(raw, "/")
	trimmed = strings.TrimPrefix(trimmed, "./")
	trimmed = strings.TrimSuffix(trimmed, "/")
	if trimmed == "" || trimmed == "." {
		return "", nil
	}
	if strings.HasPrefix(trimmed, "-") {
		return "", fmt.Errorf("%w: path %q must not start with '-'", domain.ErrInvalidInput, dirPath)
	}
	parts := strings.Split(trimmed, "/")
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("%w: invalid path traversal segment in %q", domain.ErrInvalidInput, dirPath)
		}
	}
	return strings.Join(parts, "/"), nil
}

func validateBrowseFilePath(filePath string) (string, error) {
	norm, err := validateBrowseDirPath(filePath)
	if err != nil {
		return "", err
	}
	if norm == "" {
		return "", fmt.Errorf("%w: file path must not be empty", domain.ErrInvalidInput)
	}
	return norm, nil
}

func (s *Service) validateTagName(ctx context.Context, name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed != name {
		return fmt.Errorf("%w: invalid tag name %q", domain.ErrInvalidInput, name)
	}
	if strings.HasPrefix(trimmed, "-") || strings.Contains(trimmed, "..") || strings.ContainsAny(trimmed, " \t\r\n\x00\"'\\") {
		return fmt.Errorf("%w: invalid tag name %q", domain.ErrInvalidInput, name)
	}
	cctx, cancel := s.withCmdTimeout(ctx)
	defer cancel()
	cmd := exec.CommandContext(cctx, s.gitBin, "check-ref-format", "refs/tags/"+trimmed)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: invalid git tag name %q: %s", domain.ErrInvalidInput, name, strings.TrimSpace(string(out)))
	}
	return nil
}

func (s *Service) resolveCommitSHA(ctx context.Context, gitDir, ref string) (string, error) {
	cctx, cancel := s.withCmdTimeout(ctx)
	defer cancel()
	cmd := exec.CommandContext(cctx, s.gitBin, "-C", gitDir, "rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}")
	cmd.Env = append(filteredBaseEnv("GIT_TERMINAL_PROMPT", "LC_ALL"), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return "", fmt.Errorf("%w: ref %q not found", domain.ErrNotFound, ref)
		}
		return "", fmt.Errorf("jjengine: rev-parse %q: %w: %s", ref, err, strings.TrimSpace(string(out)))
	}
	sha := strings.TrimSpace(string(out))
	if sha == "" {
		return "", fmt.Errorf("%w: ref %q not found", domain.ErrNotFound, ref)
	}
	return sha, nil
}

func (s *Service) resolveTreeSHA(ctx context.Context, gitDir, ref string) (string, error) {
	cctx, cancel := s.withCmdTimeout(ctx)
	defer cancel()
	cmd := exec.CommandContext(cctx, s.gitBin, "-C", gitDir, "rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{tree}")
	cmd.Env = append(filteredBaseEnv("GIT_TERMINAL_PROMPT", "LC_ALL"), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return "", fmt.Errorf("%w: ref %q not found", domain.ErrNotFound, ref)
		}
		return "", fmt.Errorf("jjengine: rev-parse tree %q: %w: %s", ref, err, strings.TrimSpace(string(out)))
	}
	sha := strings.TrimSpace(string(out))
	if sha == "" {
		return "", fmt.Errorf("%w: ref %q not found", domain.ErrNotFound, ref)
	}
	return sha, nil
}

func (s *Service) resolveDefaultBranchName(ctx context.Context, gitDir string) string {
	out, err := s.runGit(ctx, gitDir, nil, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// ListTree lists direct entries of dirPath at ref in the repository.
func (s *Service) ListTree(ctx context.Context, repoPath, ref, dirPath string) ([]TreeEntry, error) {
	target, err := s.resolveRepoTarget(repoPath)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(ref) == "" {
		ref = "HEAD"
	}
	cleanRef, err := validateGitRefArg(ref)
	if err != nil {
		return nil, err
	}
	normDir, err := validateBrowseDirPath(dirPath)
	if err != nil {
		return nil, err
	}

	rootTreeSHA, err := s.resolveTreeSHA(ctx, target.gitDir, cleanRef)
	if err != nil {
		return nil, err
	}

	treeSpec := rootTreeSHA
	if normDir != "" {
		// Verify sub-tree exists and is a tree object via ls-tree on parent or rev-parse on tree:path.
		spec := rootTreeSHA + ":" + normDir
		objType, tErr := s.runGit(ctx, target.gitDir, nil, "cat-file", "-t", spec)
		if tErr != nil {
			return nil, fmt.Errorf("%w: directory %q not found at ref %q", domain.ErrNotFound, normDir, cleanRef)
		}
		if strings.TrimSpace(objType) != "tree" {
			return nil, fmt.Errorf("%w: path %q is a %s, not a directory", domain.ErrInvalidInput, normDir, strings.TrimSpace(objType))
		}
		treeSpec = spec
	}

	raw, err := s.runGit(ctx, target.gitDir, nil, "ls-tree", "-l", "-z", treeSpec)
	if err != nil {
		return nil, fmt.Errorf("jjengine: ls-tree %q: %w", treeSpec, err)
	}

	entries := make([]TreeEntry, 0)
	for _, rec := range strings.Split(raw, "\x00") {
		if rec == "" {
			continue
		}
		metaPart, namePart, ok := strings.Cut(rec, "\t")
		if !ok {
			continue
		}
		fields := strings.Fields(metaPart)
		if len(fields) < 4 {
			continue
		}
		var sizeVal int64
		if fields[3] != "-" {
			if n, pErr := strconv.ParseInt(fields[3], 10, 64); pErr == nil {
				sizeVal = n
			}
		}
		entryPath := namePart
		if normDir != "" {
			entryPath = normDir + "/" + namePart
		}
		entries = append(entries, TreeEntry{
			Name: namePart,
			Path: entryPath,
			Type: fields[1],
			Mode: fields[0],
			SHA:  fields[2],
			Size: sizeVal,
		})
	}

	// Deterministic directory-first lexicographical sorting.
	sort.Slice(entries, func(i, j int) bool {
		iTree := entries[i].Type == "tree"
		jTree := entries[j].Type == "tree"
		if iTree != jTree {
			return iTree
		}
		return entries[i].Name < entries[j].Name
	})
	return entries, nil
}

// ReadFile reads a single Git blob at ref and filePath, bounding content to maxBytes and
// flagging binary payloads safely without emitting corrupted text.
func (s *Service) ReadFile(ctx context.Context, repoPath, ref, filePath string, maxBytes int64) (*FileBlob, error) {
	target, err := s.resolveRepoTarget(repoPath)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(ref) == "" {
		ref = "HEAD"
	}
	cleanRef, err := validateGitRefArg(ref)
	if err != nil {
		return nil, err
	}
	normPath, err := validateBrowseFilePath(filePath)
	if err != nil {
		return nil, err
	}
	if maxBytes <= 0 {
		maxBytes = defaultReadFileMaxBytes
	}

	rootTreeSHA, err := s.resolveTreeSHA(ctx, target.gitDir, cleanRef)
	if err != nil {
		return nil, err
	}

	lsOut, err := s.runGit(ctx, target.gitDir, nil, "ls-tree", "-l", "-z", rootTreeSHA, "--", normPath)
	if err != nil {
		return nil, fmt.Errorf("jjengine: lookup %q at %q: %w", normPath, cleanRef, err)
	}
	var blobSHA string
	var objType string
	var objSize int64
	for _, rec := range strings.Split(lsOut, "\x00") {
		if rec == "" {
			continue
		}
		metaPart, namePart, ok := strings.Cut(rec, "\t")
		if !ok || namePart != normPath {
			continue
		}
		fields := strings.Fields(metaPart)
		if len(fields) >= 4 {
			objType = fields[1]
			blobSHA = fields[2]
			if fields[3] != "-" {
				objSize, _ = strconv.ParseInt(fields[3], 10, 64)
			}
			break
		}
	}
	if blobSHA == "" {
		return nil, fmt.Errorf("%w: file %q not found at ref %q", domain.ErrNotFound, normPath, cleanRef)
	}
	if objType != "blob" {
		return nil, fmt.Errorf("%w: path %q is a %s, not a file", domain.ErrInvalidInput, normPath, objType)
	}

	data, truncated, err := s.readGitBlobBounded(ctx, target.gitDir, blobSHA, objSize, maxBytes)
	if err != nil {
		return nil, err
	}
	isBinary := isLikelyBinaryBlob(data)
	content := ""
	if !isBinary {
		content = string(data)
	}
	return &FileBlob{
		Path:      normPath,
		Ref:       cleanRef,
		SHA:       blobSHA,
		Size:      objSize,
		IsBinary:  isBinary,
		Content:   content,
		Truncated: truncated,
	}, nil
}

func (s *Service) readGitBlobBounded(ctx context.Context, gitDir, blobSHA string, knownSize, maxBytes int64) ([]byte, bool, error) {
	cctx, cancel := s.withCmdTimeout(ctx)
	defer cancel()

	cmd := exec.CommandContext(cctx, s.gitBin, "-C", gitDir, "cat-file", "blob", blobSHA)
	cmd.Env = append(filteredBaseEnv("GIT_TERMINAL_PROMPT", "LC_ALL"), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	var stderr limitedBuffer
	stderr.limit = 1024 * 1024
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, false, fmt.Errorf("jjengine: start git cat-file blob %s: %w", blobSHA, err)
	}

	data, readErr := io.ReadAll(io.LimitReader(stdout, maxBytes+1))
	truncated := int64(len(data)) > maxBytes || knownSize > maxBytes
	if int64(len(data)) > maxBytes {
		data = data[:maxBytes]
		cancel()
	}
	waitErr := cmd.Wait()
	if readErr != nil {
		return nil, false, fmt.Errorf("jjengine: read blob %s: %w", blobSHA, readErr)
	}
	if waitErr != nil && !truncated {
		return nil, false, fmt.Errorf("jjengine: git cat-file blob %s: %w: %s", blobSHA, waitErr, strings.TrimSpace(stderr.String()))
	}
	return data, truncated, nil
}

func isLikelyBinaryBlob(data []byte) bool {
	limit := min(len(data), 8192)
	return bytes.IndexByte(data[:limit], 0) >= 0
}

// ListBranches returns all branches under refs/heads/ sorted by committer date descending.
func (s *Service) ListBranches(ctx context.Context, repoPath string) ([]BranchInfo, error) {
	target, err := s.resolveRepoTarget(repoPath)
	if err != nil {
		return nil, err
	}
	defaultBranch := s.resolveDefaultBranchName(ctx, target.gitDir)
	out, err := s.runGit(
		ctx,
		target.gitDir,
		nil,
		"for-each-ref",
		"--sort=-committerdate",
		"--format=%(refname:short)%1f%(objectname)%1f%(subject)%1f%(authorname)%1f%(committerdate:iso-strict)%00",
		"refs/heads",
	)
	if err != nil {
		return nil, fmt.Errorf("jjengine: list branches: %w", err)
	}

	branches := make([]BranchInfo, 0)
	for _, rec := range strings.Split(out, "\x00") {
		rec = strings.TrimLeft(rec, "\r\n")
		if rec == "" {
			continue
		}
		parts := strings.Split(rec, "\x1f")
		if len(parts) < 5 {
			continue
		}
		name := parts[0]
		branches = append(branches, BranchInfo{
			Name:      name,
			CommitSHA: parts[1],
			IsDefault: defaultBranch != "" && name == defaultBranch,
			Subject:   parts[2],
			Author:    parts[3],
			UpdatedAt: parts[4],
		})
	}
	return branches, nil
}

// CreateBranch creates a new branch refs/heads/<name> pointing to targetRef (default HEAD).
func (s *Service) CreateBranch(ctx context.Context, repoPath, name, targetRef string) (*BranchInfo, error) {
	target, err := s.resolveRepoTarget(repoPath)
	if err != nil {
		return nil, err
	}
	if err := s.validateBranchName(ctx, name); err != nil {
		return nil, err
	}
	if strings.TrimSpace(targetRef) == "" {
		targetRef = "HEAD"
	}
	cleanTarget, err := validateGitRefArg(targetRef)
	if err != nil {
		return nil, err
	}

	if target.isManaged {
		lock, lErr := s.locks.AcquireWriteLock(ctx, target.repoID)
		if lErr != nil {
			return nil, lErr
		}
		defer lock.Unlock()
	}

	fullRef := "refs/heads/" + name
	if _, exists, rErr := s.gitRevParseOptional(ctx, target.gitDir, fullRef); rErr != nil {
		return nil, rErr
	} else if exists {
		return nil, fmt.Errorf("%w: branch %q already exists", domain.ErrConflict, name)
	}

	commitSHA, err := s.resolveCommitSHA(ctx, target.gitDir, cleanTarget)
	if err != nil {
		return nil, err
	}

	if _, err := s.runGit(ctx, target.gitDir, nil, "update-ref", fullRef, commitSHA, ZeroOID); err != nil {
		return nil, fmt.Errorf("jjengine: create branch %q: %w", name, err)
	}
	if target.hasJJ {
		_, _ = s.runJJ(ctx, target.paths, "git", "import")
	}

	defaultBranch := s.resolveDefaultBranchName(ctx, target.gitDir)
	return &BranchInfo{
		Name:      name,
		CommitSHA: commitSHA,
		IsDefault: defaultBranch != "" && name == defaultBranch,
	}, nil
}

// DeleteBranch deletes a non-default, non-protected Git branch refs/heads/<name>.
func (s *Service) DeleteBranch(ctx context.Context, repoPath, name string) error {
	target, err := s.resolveRepoTarget(repoPath)
	if err != nil {
		return err
	}
	if err := s.validateBranchName(ctx, name); err != nil {
		return err
	}

	if target.isManaged {
		lock, lErr := s.locks.AcquireWriteLock(ctx, target.repoID)
		if lErr != nil {
			return lErr
		}
		defer lock.Unlock()
	}

	defaultBranch := s.resolveDefaultBranchName(ctx, target.gitDir)
	if defaultBranch != "" && name == defaultBranch {
		return fmt.Errorf("%w: cannot delete default branch %q", ErrBranchProtected, name)
	}
	if target.isManaged && s.store != nil {
		if repo, rErr := s.store.GetRepositoryByID(ctx, target.repoID); rErr == nil && repo != nil {
			if name == repo.DefaultBranch {
				return fmt.Errorf("%w: cannot delete default branch %q", ErrBranchProtected, name)
			}
			if policy, pErr := repo.Policy(); pErr == nil {
				for _, pb := range policy.ProtectedBranches {
					if pb == name {
						return fmt.Errorf("%w: cannot delete protected branch %q", ErrBranchProtected, name)
					}
				}
			}
		}
	}

	fullRef := "refs/heads/" + name
	curSHA, exists, err := s.gitRevParseOptional(ctx, target.gitDir, fullRef)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("%w: branch %q not found", domain.ErrNotFound, name)
	}

	if _, err := s.runGit(ctx, target.gitDir, nil, "update-ref", "-d", fullRef, curSHA); err != nil {
		return fmt.Errorf("jjengine: delete branch %q: %w", name, err)
	}
	if target.hasJJ {
		_, _ = s.runJJ(ctx, target.paths, "git", "import")
	}
	return nil
}

// ListTags returns all Git tags under refs/tags/ sorted by creator date descending.
func (s *Service) ListTags(ctx context.Context, repoPath string) ([]TagInfo, error) {
	target, err := s.resolveRepoTarget(repoPath)
	if err != nil {
		return nil, err
	}
	out, err := s.runGit(
		ctx,
		target.gitDir,
		nil,
		"for-each-ref",
		"--sort=-creatordate",
		"--format=%(refname:short)%1f%(objecttype)%1f%(objectname)%1f%(*objectname)%1f%(taggername)%1f%(taggeremail)%1f%(creatordate:iso-strict)%1f%(contents:subject)%00",
		"refs/tags",
	)
	if err != nil {
		return nil, fmt.Errorf("jjengine: list tags: %w", err)
	}

	tags := make([]TagInfo, 0)
	for _, rec := range strings.Split(out, "\x00") {
		rec = strings.TrimLeft(rec, "\r\n")
		if rec == "" {
			continue
		}
		parts := strings.Split(rec, "\x1f")
		if len(parts) < 8 {
			continue
		}
		isAnnotated := parts[1] == "tag"
		objSHA := parts[2]
		commitSHA := parts[3]
		if commitSHA == "" {
			commitSHA = objSHA
		}
		tags = append(tags, TagInfo{
			Name:        parts[0],
			ObjectSHA:   objSHA,
			CommitSHA:   commitSHA,
			IsAnnotated: isAnnotated,
			TaggerName:  parts[4],
			TaggerEmail: strings.Trim(parts[5], "<>"),
			TaggedAt:    parts[6],
			Message:     parts[7],
		})
	}
	return tags, nil
}

// CreateTag creates a lightweight tag (when message is empty) or an annotated tag (when message
// is non-empty) pointing to targetRef (default HEAD).
func (s *Service) CreateTag(ctx context.Context, repoPath, name, targetRef, message, taggerName, taggerEmail string) (*TagInfo, error) {
	target, err := s.resolveRepoTarget(repoPath)
	if err != nil {
		return nil, err
	}
	if err := s.validateTagName(ctx, name); err != nil {
		return nil, err
	}
	if strings.TrimSpace(targetRef) == "" {
		targetRef = "HEAD"
	}
	cleanTarget, err := validateGitRefArg(targetRef)
	if err != nil {
		return nil, err
	}

	if target.isManaged {
		lock, lErr := s.locks.AcquireWriteLock(ctx, target.repoID)
		if lErr != nil {
			return nil, lErr
		}
		defer lock.Unlock()
	}

	if target.isManaged && s.store != nil {
		if relStore, ok := s.store.(domain.ReleaseStore); ok {
			locked, lockErr := relStore.IsTagLockedImmutable(ctx, target.repoID, name)
			if lockErr != nil {
				return nil, lockErr
			}
			if locked {
				return nil, fmt.Errorf("%w: tag %q is locked by an immutable release", domain.ErrReleaseImmutable, name)
			}
		}
	}

	fullRef := "refs/tags/" + name
	if _, exists, rErr := s.gitRevParseOptional(ctx, target.gitDir, fullRef); rErr != nil {
		return nil, rErr
	} else if exists {
		return nil, fmt.Errorf("%w: tag %q already exists", domain.ErrConflict, name)
	}

	commitSHA, err := s.resolveCommitSHA(ctx, target.gitDir, cleanTarget)
	if err != nil {
		return nil, err
	}

	trimmedMsg := strings.TrimSpace(message)
	var tagObjSHA string
	isAnnotated := trimmedMsg != ""
	if isAnnotated {
		tName := strings.TrimSpace(taggerName)
		if tName == "" {
			tName = "Verset"
		}
		tEmail := strings.TrimSpace(taggerEmail)
		if tEmail == "" {
			tEmail = "vcs@verset.local"
		}
		env := append(filteredBaseEnv("GIT_TERMINAL_PROMPT", "LC_ALL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL"),
			"GIT_TERMINAL_PROMPT=0",
			"LC_ALL=C",
			"GIT_COMMITTER_NAME="+tName,
			"GIT_COMMITTER_EMAIL="+tEmail,
		)
		if _, err := s.execCmd(ctx, "", env, message, s.gitBin, "-C", target.gitDir, "tag", "-a", "-F", "-", "--", name, commitSHA); err != nil {
			return nil, fmt.Errorf("jjengine: create annotated tag %q: %w", name, err)
		}
		tagObjSHA, _, _ = s.gitRevParseOptional(ctx, target.gitDir, fullRef)
		taggerName = tName
		taggerEmail = tEmail
	} else {
		if _, err := s.runGit(ctx, target.gitDir, nil, "update-ref", fullRef, commitSHA, ZeroOID); err != nil {
			return nil, fmt.Errorf("jjengine: create lightweight tag %q: %w", name, err)
		}
		tagObjSHA = commitSHA
	}

	if target.hasJJ {
		_, _ = s.runJJ(ctx, target.paths, "git", "import")
	}

	return &TagInfo{
		Name:        name,
		ObjectSHA:   tagObjSHA,
		CommitSHA:   commitSHA,
		IsAnnotated: isAnnotated,
		Message:     trimmedMsg,
		TaggerName:  taggerName,
		TaggerEmail: taggerEmail,
		TaggedAt:    domain.NowUTC(),
	}, nil
}

// DeleteTag deletes refs/tags/<name>, refusing to delete tags locked by an immutable release.
func (s *Service) DeleteTag(ctx context.Context, repoPath, name string) error {
	target, err := s.resolveRepoTarget(repoPath)
	if err != nil {
		return err
	}
	if err := s.validateTagName(ctx, name); err != nil {
		return err
	}

	if target.isManaged {
		lock, lErr := s.locks.AcquireWriteLock(ctx, target.repoID)
		if lErr != nil {
			return lErr
		}
		defer lock.Unlock()
	}

	if target.isManaged && s.store != nil {
		if relStore, ok := s.store.(domain.ReleaseStore); ok {
			locked, lockErr := relStore.IsTagLockedImmutable(ctx, target.repoID, name)
			if lockErr != nil {
				return lockErr
			}
			if locked {
				return fmt.Errorf("%w: tag %q is locked by an immutable release", domain.ErrReleaseImmutable, name)
			}
		}
	}

	fullRef := "refs/tags/" + name
	curSHA, exists, err := s.gitRevParseOptional(ctx, target.gitDir, fullRef)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("%w: tag %q not found", domain.ErrNotFound, name)
	}
	if _, err := s.runGit(ctx, target.gitDir, nil, "update-ref", "-d", fullRef, curSHA); err != nil {
		return fmt.Errorf("jjengine: delete tag %q: %w", name, err)
	}
	if target.hasJJ {
		_, _ = s.runJJ(ctx, target.paths, "git", "import")
	}
	return nil
}

// ListCommits lists commit history reachable from ref with optional path filtering and pagination.
func (s *Service) ListCommits(ctx context.Context, repoPath, ref, pathFilter string, limit, offset int) ([]CommitInfo, error) {
	target, err := s.resolveRepoTarget(repoPath)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(ref) == "" {
		ref = "HEAD"
	}
	cleanRef, err := validateGitRefArg(ref)
	if err != nil {
		return nil, err
	}
	normFilter, err := validateBrowseDirPath(pathFilter)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = defaultCommitListLimit
	}
	if limit > maxCommitListLimit {
		limit = maxCommitListLimit
	}
	if offset < 0 {
		offset = 0
	}

	commitSHA, err := s.resolveCommitSHA(ctx, target.gitDir, cleanRef)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) && cleanRef == "HEAD" {
			if refs, rErr := s.gitShowRefsMap(ctx, target.gitDir); rErr == nil && len(refs) == 0 {
				return []CommitInfo{}, nil
			}
		}
		return nil, err
	}

	args := []string{
		"log",
		fmt.Sprintf("--max-count=%d", limit),
		fmt.Sprintf("--skip=%d", offset),
		"--format=%H%x1f%P%x1f%an%x1f%ae%x1f%aI%x1f%s%x1f%b%x00",
		commitSHA,
		"--",
	}
	if normFilter != "" {
		args = append(args, normFilter)
	}
	out, err := s.runGit(ctx, target.gitDir, nil, args...)
	if err != nil {
		return nil, fmt.Errorf("jjengine: git log: %w", err)
	}
	return parseNULGitLog(out), nil
}

func parseNULGitLog(raw string) []CommitInfo {
	commits := make([]CommitInfo, 0)
	for _, rec := range strings.Split(raw, "\x00") {
		rec = strings.TrimLeft(rec, "\r\n")
		if rec == "" {
			continue
		}
		parts := strings.SplitN(rec, "\x1f", 7)
		if len(parts) < 7 {
			continue
		}
		parents := strings.Fields(parts[1])
		if parents == nil {
			parents = []string{}
		}
		commits = append(commits, CommitInfo{
			SHA:         parts[0],
			Parents:     parents,
			AuthorName:  parts[2],
			AuthorEmail: parts[3],
			AuthoredAt:  parts[4],
			Subject:     parts[5],
			Body:        strings.TrimRight(parts[6], "\r\n"),
		})
	}
	return commits
}

// BlameFile returns line-by-line commit attribution parsed from `git blame --line-porcelain`.
func (s *Service) BlameFile(ctx context.Context, repoPath, ref, filePath string) ([]BlameLine, error) {
	target, err := s.resolveRepoTarget(repoPath)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(ref) == "" {
		ref = "HEAD"
	}
	cleanRef, err := validateGitRefArg(ref)
	if err != nil {
		return nil, err
	}
	normPath, err := validateBrowseFilePath(filePath)
	if err != nil {
		return nil, err
	}

	commitSHA, err := s.resolveCommitSHA(ctx, target.gitDir, cleanRef)
	if err != nil {
		return nil, err
	}
	objType, tErr := s.runGit(ctx, target.gitDir, nil, "cat-file", "-t", commitSHA+":"+normPath)
	if tErr != nil {
		return nil, fmt.Errorf("%w: file %q not found at ref %q", domain.ErrNotFound, normPath, cleanRef)
	}
	if strings.TrimSpace(objType) != "blob" {
		return nil, fmt.Errorf("%w: path %q is a %s, not a file", domain.ErrInvalidInput, normPath, strings.TrimSpace(objType))
	}

	out, err := s.runGit(ctx, target.gitDir, nil, "blame", "--line-porcelain", commitSHA, "--", normPath)
	if err != nil {
		return nil, fmt.Errorf("jjengine: git blame %q: %w", normPath, err)
	}
	return parseBlameLinePorcelain(out), nil
}

func parseBlameLinePorcelain(raw string) []BlameLine {
	lines := make([]BlameLine, 0)
	if raw == "" {
		return lines
	}
	type commitMeta struct {
		authorName  string
		authorEmail string
		authorTime  int64
		summary     string
	}
	cache := make(map[string]*commitMeta)

	sc := bufio.NewScanner(strings.NewReader(raw))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	var (
		inBlock    bool
		curSHA     string
		origLine   int
		finalLine  int
		curMeta    *commitMeta
	)

	for sc.Scan() {
		line := sc.Text()
		if !inBlock {
			fields := strings.Fields(line)
			if len(fields) < 3 || len(fields[0]) < 40 {
				continue
			}
			curSHA = fields[0]
			origLine, _ = strconv.Atoi(fields[1])
			finalLine, _ = strconv.Atoi(fields[2])
			m, ok := cache[curSHA]
			if !ok {
				m = &commitMeta{}
				cache[curSHA] = m
			}
			curMeta = m
			inBlock = true
			continue
		}

		if strings.HasPrefix(line, "\t") {
			authoredAt := ""
			if curMeta.authorTime > 0 {
				authoredAt = time.Unix(curMeta.authorTime, 0).UTC().Format(time.RFC3339)
			}
			lines = append(lines, BlameLine{
				LineNo:      finalLine,
				OrigLineNo:  origLine,
				CommitSHA:   curSHA,
				AuthorName:  curMeta.authorName,
				AuthorEmail: curMeta.authorEmail,
				AuthoredAt:  authoredAt,
				Summary:     curMeta.summary,
				Content:     strings.TrimSuffix(line[1:], "\r"),
			})
			inBlock = false
			continue
		}

		switch {
		case strings.HasPrefix(line, "author "):
			curMeta.authorName = strings.TrimPrefix(line, "author ")
		case strings.HasPrefix(line, "author-mail "):
			curMeta.authorEmail = strings.Trim(strings.TrimPrefix(line, "author-mail "), "<>")
		case strings.HasPrefix(line, "author-time "):
			if ts, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(line, "author-time ")), 10, 64); err == nil {
				curMeta.authorTime = ts
			}
		case strings.HasPrefix(line, "summary "):
			curMeta.summary = strings.TrimPrefix(line, "summary ")
		}
	}
	return lines
}

// CompareRefs compares baseRef and headRef, returning divergence counts, commits in base..head,
// changed file summaries, and a bounded unified diff.
func (s *Service) CompareRefs(ctx context.Context, repoPath, baseRef, headRef string) (*CompareResult, error) {
	target, err := s.resolveRepoTarget(repoPath)
	if err != nil {
		return nil, err
	}
	cleanBase, err := validateGitRefArg(baseRef)
	if err != nil {
		return nil, fmt.Errorf("%w: base_ref: %v", domain.ErrInvalidInput, err)
	}
	cleanHead, err := validateGitRefArg(headRef)
	if err != nil {
		return nil, fmt.Errorf("%w: head_ref: %v", domain.ErrInvalidInput, err)
	}

	baseSHA, err := s.resolveCommitSHA(ctx, target.gitDir, cleanBase)
	if err != nil {
		return nil, err
	}
	headSHA, err := s.resolveCommitSHA(ctx, target.gitDir, cleanHead)
	if err != nil {
		return nil, err
	}

	var behindBy, aheadBy int
	if lrOut, lrErr := s.runGit(ctx, target.gitDir, nil, "rev-list", "--left-right", "--count", baseSHA+"..."+headSHA); lrErr == nil {
		fields := strings.Fields(lrOut)
		if len(fields) == 2 {
			behindBy, _ = strconv.Atoi(fields[0])
			aheadBy, _ = strconv.Atoi(fields[1])
		}
	}

	mergeBase := ""
	if mbOut, mbErr := s.runGit(ctx, target.gitDir, nil, "merge-base", baseSHA, headSHA); mbErr == nil {
		mergeBase = strings.TrimSpace(mbOut)
	}

	commitsOut, err := s.runGit(
		ctx,
		target.gitDir,
		nil,
		"log",
		fmt.Sprintf("--max-count=%d", maxCompareCommits),
		"--format=%H%x1f%P%x1f%an%x1f%ae%x1f%aI%x1f%s%x1f%b%x00",
		baseSHA+".."+headSHA,
		"--",
	)
	if err != nil {
		return nil, fmt.Errorf("jjengine: compare log %s..%s: %w", baseSHA, headSHA, err)
	}
	commits := parseNULGitLog(commitsOut)

	rawDiff, err := s.runGit(ctx, target.gitDir, nil, "diff", "--raw", "--no-renames", "-z", baseSHA, headSHA, "--")
	if err != nil {
		return nil, fmt.Errorf("jjengine: compare diff --raw: %w", err)
	}
	rawEntries, err := parseRawDiffTreeZ([]byte(rawDiff))
	if err != nil {
		return nil, err
	}

	files := make([]DiffFile, 0, len(rawEntries))
	var combinedDiff bytes.Buffer
	combinedTruncated := false
	for _, entry := range rawEntries {
		df := DiffFile{
			Path:       entry.DstPath,
			OldPath:    entry.SrcPath,
			ChangeType: mapGitStatusToChangeType(entry.Status),
		}
		if numOut, nErr := s.runGit(ctx, target.gitDir, nil, "diff", "--numstat", baseSHA, headSHA, "--", entry.DstPath); nErr == nil {
			for _, line := range strings.Split(strings.TrimSpace(numOut), "\n") {
				parts := strings.SplitN(line, "\t", 3)
				if len(parts) >= 2 {
					if a, aErr := strconv.Atoi(parts[0]); aErr == nil {
						df.Additions = a
					}
					if d, dErr := strconv.Atoi(parts[1]); dErr == nil {
						df.Deletions = d
					}
				}
			}
		}
		diffBytes, dErr := s.runGitBoundedDiff(ctx, target.gitDir, baseSHA, headSHA, entry.DstPath, MaxFileDiffBytes+1)
		if dErr != nil {
			return nil, dErr
		}
		if len(diffBytes) > MaxFileDiffBytes {
			df.Truncated = true
			df.UnifiedDiff = string(diffBytes[:MaxFileDiffBytes])
		} else {
			df.UnifiedDiff = string(diffBytes)
		}
		files = append(files, df)

		if !combinedTruncated {
			remain := maxCompareUnifiedBytes - combinedDiff.Len()
			if remain <= 0 {
				combinedTruncated = true
			} else if len(df.UnifiedDiff) > remain {
				combinedDiff.WriteString(df.UnifiedDiff[:remain])
				combinedTruncated = true
			} else {
				combinedDiff.WriteString(df.UnifiedDiff)
			}
		}
	}

	return &CompareResult{
		BaseSHA:     baseSHA,
		HeadSHA:     headSHA,
		MergeBase:   mergeBase,
		AheadBy:     aheadBy,
		BehindBy:    behindBy,
		Commits:     commits,
		Files:       files,
		UnifiedDiff: combinedDiff.String(),
		Truncated:   combinedTruncated,
	}, nil
}

// ArchiveRef streams a `git archive` of ref in "tar.gz" (or "tgz"), "zip", or "tar" format to w.
func (s *Service) ArchiveRef(ctx context.Context, repoPath, ref, format string, w io.Writer) error {
	if w == nil {
		return fmt.Errorf("%w: archive writer is required", domain.ErrInvalidInput)
	}
	target, err := s.resolveRepoTarget(repoPath)
	if err != nil {
		return err
	}
	if strings.TrimSpace(ref) == "" {
		ref = "HEAD"
	}
	cleanRef, err := validateGitRefArg(ref)
	if err != nil {
		return err
	}

	var gitFormat string
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "tar.gz", "tgz":
		gitFormat = "tar.gz"
	case "zip":
		gitFormat = "zip"
	case "tar":
		gitFormat = "tar"
	default:
		return fmt.Errorf("%w: unsupported archive format %q (expected tar.gz, zip, or tar)", domain.ErrInvalidInput, format)
	}

	treeishSHA, err := s.resolveCommitSHA(ctx, target.gitDir, cleanRef)
	if err != nil {
		// Allow archiving by explicit tree SHA as fallback when ref is not a commit.
		treeSHA, tErr := s.resolveTreeSHA(ctx, target.gitDir, cleanRef)
		if tErr != nil {
			return err
		}
		treeishSHA = treeSHA
	}

	cctx, cancel := s.withCmdTimeout(ctx)
	defer cancel()

	cmd := exec.CommandContext(cctx, s.gitBin, "-C", target.gitDir, "archive", "--format="+gitFormat, treeishSHA)
	cmd.Env = append(filteredBaseEnv("GIT_TERMINAL_PROMPT", "LC_ALL"), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	cmd.Stdout = w
	var stderr limitedBuffer
	stderr.limit = 1024 * 1024
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("jjengine: git archive (%s) %q: %w: %s", gitFormat, cleanRef, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}
