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
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/verset-dev/verset/internal/domain"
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
