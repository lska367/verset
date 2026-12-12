package jjengine

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/verset-dev/verset/internal/auth"
	"github.com/verset-dev/verset/internal/domain"
)

const emptyGitTreeSHA = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

// GetDiff computes bounded per-file unified diffs between baseCommitSHA and headCommitSHA,
// truncating any single file diff payload exceeding MaxFileDiffBytes (512 KiB).
func (s *Service) GetDiff(ctx context.Context, repoID, baseCommitSHA, headCommitSHA string) (*UnifiedDiffResult, error) {
	paths, err := s.repoPaths(repoID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(headCommitSHA) == "" || headCommitSHA == ZeroOID {
		return nil, fmt.Errorf("%w: head_commit_sha is required", domain.ErrInvalidInput)
	}
	baseArg := baseCommitSHA
	if strings.TrimSpace(baseArg) == "" || baseArg == ZeroOID {
		baseArg = emptyGitTreeSHA
	}

	rawOut, err := s.runGit(ctx, paths.gitDir, nil, "diff", "--raw", "--no-renames", "-z", baseArg, headCommitSHA)
	if err != nil {
		return nil, fmt.Errorf("jjengine: git diff --raw %s..%s: %w", baseArg, headCommitSHA, err)
	}
	rawEntries, err := parseRawDiffTreeZ([]byte(rawOut))
	if err != nil {
		return nil, err
	}

	files := make([]DiffFile, 0, len(rawEntries))
	for _, entry := range rawEntries {
		df := DiffFile{
			Path:       entry.DstPath,
			ChangeType: mapGitStatusToChangeType(entry.Status),
		}
		if entry.SrcPath != "" {
			df.OldPath = entry.SrcPath
		}

		numOut, numErr := s.runGit(ctx, paths.gitDir, nil, "diff", "--numstat", baseArg, headCommitSHA, "--", entry.DstPath)
		if numErr == nil {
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

		diffOut, diffErr := s.runGitBoundedDiff(ctx, paths.gitDir, baseArg, headCommitSHA, entry.DstPath, MaxFileDiffBytes+1)
		if diffErr != nil {
			return nil, diffErr
		}
		if len(diffOut) > MaxFileDiffBytes {
			df.Truncated = true
			df.UnifiedDiff = string(diffOut[:MaxFileDiffBytes])
		} else {
			df.UnifiedDiff = string(diffOut)
		}
		files = append(files, df)
	}

	return &UnifiedDiffResult{
		BaseCommitSHA: baseCommitSHA,
		HeadCommitSHA: headCommitSHA,
		Files:         files,
	}, nil
}

func (s *Service) runGitBoundedDiff(ctx context.Context, gitDir, baseArg, headSHA, filePath string, capBytes int) ([]byte, error) {
	cctx, cancel := s.withCmdTimeout(ctx)
	defer cancel()

	cmd := exec.CommandContext(cctx, s.gitBin, "-C", gitDir, "diff", "--no-color", "--no-ext-diff", "-U3", baseArg, headSHA, "--", filePath)
	cmd.Env = append(filteredBaseEnv("GIT_TERMINAL_PROMPT", "LC_ALL"), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	var stdout, stderr limitedBuffer
	stdout.limit = capBytes
	stderr.limit = 1024 * 1024
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("jjengine: git diff %q: %w: %s", filePath, err, strings.TrimSpace(stderr.String()))
	}
	return stdout.buf.Bytes(), nil
}

func mapGitStatusToChangeType(status string) string {
	switch {
	case strings.HasPrefix(status, "A"):
		return "added"
	case strings.HasPrefix(status, "D"):
		return "deleted"
	case strings.HasPrefix(status, "R"):
		return "renamed"
	default:
		return "modified"
	}
}

// ExportTreeSnapshot exports an immutable Git tree_sha into destDir using `git archive`,
// guaranteeing zero .git/, .jj/, or escaping symlinks enter sandbox verification directories.
func (s *Service) ExportTreeSnapshot(ctx context.Context, repoID, treeSHA, destDir string) error {
	paths, err := s.repoPaths(repoID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(treeSHA) == "" || strings.TrimSpace(destDir) == "" {
		return fmt.Errorf("%w: tree_sha and dest_dir are required", domain.ErrInvalidInput)
	}
	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(absDest, 0o750); err != nil {
		return fmt.Errorf("jjengine: create export destDir %q: %w", absDest, err)
	}

	cctx, cancel := s.withCmdTimeout(ctx)
	defer cancel()

	cmd := exec.CommandContext(cctx, s.gitBin, "-C", paths.gitDir, "archive", "--format=tar", treeSHA)
	cmd.Env = append(filteredBaseEnv("GIT_TERMINAL_PROMPT", "LC_ALL"), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr limitedBuffer
	stderr.limit = 1024 * 1024
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("jjengine: start git archive: %w", err)
	}

	extractErr := extractSafeTar(stdoutPipe, absDest)
	waitErr := cmd.Wait()
	if extractErr != nil {
		return extractErr
	}
	if waitErr != nil {
		return fmt.Errorf("jjengine: git archive %s: %w: %s", treeSHA, waitErr, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func extractSafeTar(r io.Reader, absDest string) error {
	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("jjengine: read tar stream: %w", err)
		}
		cleanName := strings.TrimSuffix(filepath.ToSlash(hdr.Name), "/")
		cleanName = strings.TrimPrefix(cleanName, "./")
		if cleanName == "" || cleanName == "." || hdr.Typeflag == tar.TypeXGlobalHeader || hdr.Typeflag == tar.TypeXHeader {
			continue
		}
		norm, normErr := auth.NormalizeRepoPath(cleanName)
		if normErr != nil {
			return normErr
		}
		// Never allow .git or .jj metadata inside exported verification snapshots.
		if norm == ".git" || strings.HasPrefix(norm, ".git/") || norm == ".jj" || strings.HasPrefix(norm, ".jj/") {
			continue
		}

		outPath := filepath.Join(absDest, filepath.FromSlash(norm))
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(outPath, 0o750); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if err := os.MkdirAll(filepath.Dir(outPath), 0o750); err != nil {
				return err
			}
			perm := os.FileMode(hdr.Mode) & 0o755
			if perm == 0 {
				perm = 0o644
			}
			f, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(f, tr)
			closeErr := f.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		case tar.TypeSymlink:
			if err := validateRepoSymlinkTarget(norm, hdr.Linkname); err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(outPath), 0o750); err != nil {
				return err
			}
			_ = os.Remove(outPath)
			if err := os.Symlink(hdr.Linkname, outPath); err != nil {
				return err
			}
		}
	}
}

// ImportMirrorRefs safely fast-forwards local default_branch from isolated refs/mirrors/upstream/*
// inside RepoWriteLock, imports into jj, and computes needs_rebase/behind_trunk_count for open stacks.
func (s *Service) ImportMirrorRefs(ctx context.Context, req MirrorImportRequest) (*MirrorImportResult, error) {
	if err := validateRepoID(req.RepoID); err != nil {
		return nil, err
	}
	paths, err := s.repoPaths(req.RepoID)
	if err != nil {
		return nil, err
	}

	lock, err := s.locks.AcquireWriteLock(ctx, req.RepoID)
	if err != nil {
		return nil, err
	}
	defer lock.Unlock()

	repo, err := s.store.GetRepositoryByID(ctx, req.RepoID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureRepoConfig(ctx, paths, repo.DefaultBranch); err != nil {
		return nil, err
	}

	upstreamRef := strings.TrimSpace(req.UpstreamTrunkRef)
	if upstreamRef == "" {
		upstreamRef = "refs/mirrors/upstream/heads/" + repo.DefaultBranch
	}
	upstreamSHA, hasUpstream, err := s.gitRevParseOptional(ctx, paths.gitDir, upstreamRef)
	if err != nil {
		return nil, err
	}
	if !hasUpstream || upstreamSHA == "" {
		return nil, fmt.Errorf("%w: mirror ref %q not found", domain.ErrNotFound, upstreamRef)
	}

	localTrunkRef := "refs/heads/" + repo.DefaultBranch
	oldHeadSHA, hasLocal, err := s.gitRevParseOptional(ctx, paths.gitDir, localTrunkRef)
	if err != nil {
		return nil, err
	}

	now := domain.NowUTC()
	if hasLocal && oldHeadSHA == upstreamSHA {
		opID, _ := s.getCurrentJJOpID(ctx, paths)
		affected, err := s.computeStackRebaseStatusLocked(ctx, paths, repo.ID, upstreamSHA)
		if err != nil {
			return nil, err
		}
		_ = s.store.WithTx(ctx, func(tx domain.Store) error {
			latestRepo, gErr := tx.GetRepositoryByID(ctx, repo.ID)
			if gErr != nil {
				return gErr
			}
			latestRepo.MirrorLastSyncedAt = &now
			latestRepo.MirrorLastStatus = domain.MirrorSyncOK
			latestRepo.MirrorLastError = nil
			if latestRepo.HeadCommitSHA == nil {
				latestRepo.HeadCommitSHA = &upstreamSHA
			}
			latestRepo.UpdatedAt = now
			return tx.UpdateRepository(ctx, latestRepo)
		})
		return &MirrorImportResult{
			Updated:        false,
			Diverged:       false,
			OldHeadSHA:     oldHeadSHA,
			NewHeadSHA:     upstreamSHA,
			JJOpID:         opID,
			AffectedStacks: affected,
		}, nil
	}

	canFF := !hasLocal || oldHeadSHA == ""
	if !canFF {
		canFF, err = s.gitIsAncestor(ctx, paths.gitDir, oldHeadSHA, upstreamSHA)
		if err != nil {
			return nil, err
		}
	}

	if !canFF {
		errMsg := fmt.Sprintf("MIRROR_TRUNK_DIVERGED: local %s (%s) is not an ancestor of upstream %s (%s)", repo.DefaultBranch, oldHeadSHA, upstreamRef, upstreamSHA)
		_ = s.store.WithTx(ctx, func(tx domain.Store) error {
			latestRepo, gErr := tx.GetRepositoryByID(ctx, repo.ID)
			if gErr != nil {
				return gErr
			}
			latestRepo.MirrorLastSyncedAt = &now
			latestRepo.MirrorLastStatus = domain.MirrorSyncFailed
			latestRepo.MirrorLastError = &errMsg
			latestRepo.UpdatedAt = now
			if uErr := tx.UpdateRepository(ctx, latestRepo); uErr != nil {
				return uErr
			}
			s.appendAuditEvent(ctx, tx, domain.AuditEvent{
				RepoID:       &repo.ID,
				EventType:    "vcs.mirror_diverged",
				Severity:     domain.AuditSeverityWarning,
				ResourceType: "repository",
				ResourceID:   &repo.ID,
				Outcome:      domain.AuditOutcomeFailed,
				RequestID:    req.RequestID,
				MetadataJSON: marshalAuditMeta(map[string]any{
					"old_head_sha":     oldHeadSHA,
					"upstream_sha":     upstreamSHA,
					"upstream_ref":     upstreamRef,
					"default_branch":   repo.DefaultBranch,
				}),
			})
			return nil
		})
		return &MirrorImportResult{
			Updated:    false,
			Diverged:   true,
			OldHeadSHA: oldHeadSHA,
			NewHeadSHA: oldHeadSHA,
		}, ErrMirrorDiverged
	}

	preOpID, err := s.getCurrentJJOpID(ctx, paths)
	if err != nil {
		return nil, err
	}
	preRefs, err := s.gitShowRefsMap(ctx, paths.gitDir)
	if err != nil {
		return nil, err
	}
	if err := writeTxJournal(paths.journalPath, txJournal{
		TxID:       domain.MustNewID(),
		TxKind:     "mirror_sync",
		RepoID:     repo.ID,
		PreJJOpID:  preOpID,
		PreGitRefs: preRefs,
	}); err != nil {
		return nil, err
	}

	rollbackMirror := func() {
		_ = s.opRestoreAndExport(context.Background(), paths, preOpID)
		_ = s.restoreGitRefs(context.Background(), paths.gitDir, preRefs)
		_ = removeTxJournal(paths.journalPath)
	}

	if err := s.gitUpdateRef(ctx, paths.gitDir, localTrunkRef, upstreamSHA); err != nil {
		rollbackMirror()
		return nil, err
	}
	if _, err := s.runJJ(ctx, paths, "git", "import"); err != nil {
		rollbackMirror()
		return nil, fmt.Errorf("jjengine: jj git import on mirror sync: %w", err)
	}
	newOpID, err := s.getCurrentJJOpID(ctx, paths)
	if err != nil {
		rollbackMirror()
		return nil, err
	}
	affected, err := s.computeStackRebaseStatusLocked(ctx, paths, repo.ID, upstreamSHA)
	if err != nil {
		rollbackMirror()
		return nil, err
	}

	err = s.store.WithTx(ctx, func(tx domain.Store) error {
		latestRepo, gErr := tx.GetRepositoryByID(ctx, repo.ID)
		if gErr != nil {
			return gErr
		}
		latestRepo.HeadCommitSHA = &upstreamSHA
		latestRepo.JJLastOpID = &newOpID
		latestRepo.MirrorLastSyncedAt = &now
		latestRepo.MirrorLastStatus = domain.MirrorSyncOK
		latestRepo.MirrorLastError = nil
		latestRepo.UpdatedAt = now
		if uErr := tx.UpdateRepository(ctx, latestRepo); uErr != nil {
			return uErr
		}
		s.appendAuditEvent(ctx, tx, domain.AuditEvent{
			RepoID:       &repo.ID,
			EventType:    "vcs.mirror_synced",
			Severity:     domain.AuditSeverityInfo,
			ResourceType: "repository",
			ResourceID:   &repo.ID,
			Outcome:      domain.AuditOutcomeSucceeded,
			RequestID:    req.RequestID,
			MetadataJSON: marshalAuditMeta(map[string]any{
				"old_head_sha":    oldHeadSHA,
				"new_head_sha":    upstreamSHA,
				"jj_op_id":        newOpID,
				"affected_stacks": len(affected),
			}),
		})
		return nil
	})
	if err != nil {
		rollbackMirror()
		return nil, err
	}
	_ = removeTxJournal(paths.journalPath)

	if meta, mErr := s.readGitCommitMeta(ctx, paths.gitDir, upstreamSHA); mErr == nil {
		s.notifyPostMutation(repo.ID, localTrunkRef, upstreamSHA, meta.TreeSHA)
	}
	return &MirrorImportResult{
		Updated:        true,
		Diverged:       false,
		OldHeadSHA:     oldHeadSHA,
		NewHeadSHA:     upstreamSHA,
		JJOpID:         newOpID,
		AffectedStacks: affected,
	}, nil
}

// ComputeStackRebaseStatus dynamically calculates needs_rebase and behind_trunk_count for
// all active open ChangeStacks in the given repository without mutating stack commits.
func (s *Service) ComputeStackRebaseStatus(ctx context.Context, repoID string) ([]StackRebaseStatus, error) {
	paths, err := s.repoPaths(repoID)
	if err != nil {
		return nil, err
	}
	repo, err := s.store.GetRepositoryByID(ctx, repoID)
	if err != nil {
		return nil, err
	}
	trunkSHA, hasTrunk, err := s.gitRevParseOptional(ctx, paths.gitDir, "refs/heads/"+repo.DefaultBranch)
	if err != nil {
		return nil, err
	}
	if !hasTrunk && repo.HeadCommitSHA != nil {
		trunkSHA = *repo.HeadCommitSHA
	}
	return s.computeStackRebaseStatusLocked(ctx, paths, repoID, trunkSHA)
}

func (s *Service) computeStackRebaseStatusLocked(ctx context.Context, paths repoLayout, repoID, trunkSHA string) ([]StackRebaseStatus, error) {
	openStatus := domain.StackOpen
	var out []StackRebaseStatus
	cursor := ""
	for {
		stacks, next, err := s.store.ListStacksByRepo(ctx, repoID, &openStatus, cursor, 100)
		if err != nil {
			return nil, err
		}
		for _, st := range stacks {
			status := StackRebaseStatus{
				StackID:       st.ID,
				BaseCommitSHA: st.BaseCommitSHA,
				TrunkHeadSHA:  trunkSHA,
			}
			if trunkSHA != "" && st.BaseCommitSHA != trunkSHA {
				status.NeedsRebase = true
				if st.BaseCommitSHA == "" || st.BaseCommitSHA == ZeroOID {
					if cnt, cErr := s.gitRevCount(ctx, paths.gitDir, trunkSHA); cErr == nil {
						status.BehindTrunkCount = cnt
					}
				} else {
					if cnt, cErr := s.gitRevCount(ctx, paths.gitDir, st.BaseCommitSHA+".."+trunkSHA); cErr == nil {
						status.BehindTrunkCount = cnt
					}
				}
			}
			out = append(out, status)
		}
		if next == "" {
			break
		}
		cursor = next
	}
	if out == nil {
		out = []StackRebaseStatus{}
	}
	return out, nil
}
