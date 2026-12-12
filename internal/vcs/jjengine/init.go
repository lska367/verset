package jjengine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/verset-dev/verset/internal/domain"
)

// InitRepo initializes the on-disk Bare Git repository (repo.git) and paired non-colocated
// Jujutsu directory (jj/.jj) under $VERSET_DATA_DIR/repos/<repo_id>/, installs thin server
// hooks, and pins jj's default@ working copy onto an empty commit off root().
func (s *Service) InitRepo(ctx context.Context, repoID, defaultBranch string) error {
	if strings.TrimSpace(defaultBranch) == "" {
		defaultBranch = "main"
	}
	if err := s.validateBranchName(ctx, defaultBranch); err != nil {
		return err
	}
	paths, err := s.repoPaths(repoID)
	if err != nil {
		return err
	}

	lock, err := s.locks.AcquireWriteLock(ctx, repoID)
	if err != nil {
		return err
	}
	defer lock.Unlock()

	if err := os.MkdirAll(paths.jjDir, 0o750); err != nil {
		return fmt.Errorf("jjengine: create jj dir %q: %w", paths.jjDir, err)
	}
	if err := s.ensureRepoConfig(ctx, paths, defaultBranch); err != nil {
		return err
	}

	if _, err := os.Stat(filepath.Join(paths.gitDir, "HEAD")); errors.Is(err, os.ErrNotExist) {
		if _, err := s.runGit(ctx, "", nil, "init", "--bare", "--initial-branch="+defaultBranch, paths.gitDir); err != nil {
			return fmt.Errorf("jjengine: init bare git repo: %w", err)
		}
	} else if err != nil {
		return fmt.Errorf("jjengine: stat repo.git/HEAD: %w", err)
	}

	if _, err := s.runGit(ctx, paths.gitDir, nil, "config", "receive.procReceiveRefs", "refs/for/"); err != nil {
		return err
	}
	if _, err := s.runGit(ctx, paths.gitDir, nil, "config", "receive.advertisePushOptions", "true"); err != nil {
		return err
	}
	if _, err := s.runGit(ctx, paths.gitDir, nil, "config", "gc.pruneExpire", "90.days.ago"); err != nil {
		return err
	}
	if err := s.installHookScripts(paths); err != nil {
		return err
	}

	if _, err := os.Stat(filepath.Join(paths.jjDir, ".jj")); errors.Is(err, os.ErrNotExist) {
		absGitDir, err := filepath.Abs(paths.gitDir)
		if err != nil {
			return err
		}
		absJJDir, err := filepath.Abs(paths.jjDir)
		if err != nil {
			return err
		}
		if _, err := s.runJJBare(ctx, paths, paths.baseDir, "git", "init", "--git-repo", absGitDir, absJJDir); err != nil {
			return fmt.Errorf("jjengine: jj git init: %w", err)
		}
		// Keep default@ isolated on an empty commit off root() so jj/ never contains checked-out source files.
		if err := s.pinDefaultWorkspaceToRoot(ctx, paths); err != nil {
			return err
		}
	} else if err != nil {
		return fmt.Errorf("jjengine: stat jj/.jj: %w", err)
	}

	opID, err := s.getCurrentJJOpID(ctx, paths)
	if err == nil {
		if repo, getErr := s.store.GetRepositoryByID(ctx, repoID); getErr == nil && repo != nil {
			repo.JJLastOpID = &opID
			repo.UpdatedAt = domain.NowUTC()
			_ = s.store.UpdateRepository(ctx, repo)
		}
	}
	return nil
}

func (s *Service) installHookScripts(paths repoLayout) error {
	hooksDir := filepath.Join(paths.gitDir, "hooks")
	if err := os.MkdirAll(hooksDir, 0o750); err != nil {
		return fmt.Errorf("jjengine: mkdir hooks %q: %w", hooksDir, err)
	}
	escapedHookBin := strings.ReplaceAll(s.hookBin, `"`, `\"`)
	for _, hookName := range []string{"pre-receive", "proc-receive", "post-receive"} {
		script := fmt.Sprintf("#!/bin/sh\nexec \"${VERSET_HOOK_BIN:-%s}\" internal-hook %s \"$@\"\n", escapedHookBin, hookName)
		hookPath := filepath.Join(hooksDir, hookName)
		if err := atomicWriteFile(hookPath, []byte(script), 0o755); err != nil {
			return fmt.Errorf("jjengine: write hook %s: %w", hookName, err)
		}
	}
	return nil
}

func (s *Service) pinDefaultWorkspaceToRoot(ctx context.Context, paths repoLayout) error {
	entries, err := os.ReadDir(paths.jjDir)
	if err != nil {
		return err
	}
	hasCheckedOutFiles := false
	for _, e := range entries {
		if e.Name() != ".jj" {
			hasCheckedOutFiles = true
			break
		}
	}
	refs, err := s.gitShowRefsMap(ctx, paths.gitDir)
	if err != nil {
		return err
	}
	if !hasCheckedOutFiles && len(refs) == 0 {
		return nil
	}
	// Run without --ignore-working-copy so jj cleanly removes checked-out files from jj/ while reparenting default@ onto root().
	if _, err := s.runJJWorkspace(ctx, paths, paths.jjDir, "", "new", "root()"); err != nil {
		return fmt.Errorf("jjengine: pin default@ to root(): %w", err)
	}
	return nil
}
