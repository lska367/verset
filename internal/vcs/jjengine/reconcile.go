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

// ReconcileOnStartup scans all repositories under $VERSET_DATA_DIR/repos/, cleans stale
// Git *.lock files while holding .repo.lock, and repairs any crash-interrupted tx_journal.json
// transactions back into a consistent Git Bare + .jj + SQLite state.
func (s *Service) ReconcileOnStartup(ctx context.Context) error {
	reposRoot := s.cfg.ReposDir()
	entries, err := os.ReadDir(reposRoot)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("jjengine: read repos dir %q: %w", reposRoot, err)
	}

	var errs []error
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		repoID := entry.Name()
		if err := s.reconcileRepo(ctx, repoID); err != nil {
			errs = append(errs, fmt.Errorf("repo %s: %w", repoID, err))
		}
	}
	return errors.Join(errs...)
}

func (s *Service) reconcileRepo(ctx context.Context, repoID string) error {
	paths, err := s.repoPaths(repoID)
	if err != nil {
		return err
	}

	lock, err := s.locks.AcquireWriteLock(ctx, repoID)
	if err != nil {
		return err
	}
	defer lock.Unlock()

	// Remove any orphaned git *.lock files inside repo.git while holding exclusive .repo.lock.
	if _, statErr := os.Stat(paths.gitDir); statErr == nil {
		if err := cleanStaleGitLockFiles(paths.gitDir); err != nil {
			return err
		}
	}

	journal, err := readTxJournal(paths.journalPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}

	repo, dbErr := s.store.GetRepositoryByID(ctx, repoID)
	if dbErr != nil {
		// Repository has no DB row; restore jj/git state conservatively and clear journal.
		if journal.PreJJOpID != "" {
			_ = s.opRestoreAndExport(ctx, paths, journal.PreJJOpID)
		}
		if len(journal.PreGitRefs) > 0 {
			_ = s.restoreGitRefs(ctx, paths.gitDir, journal.PreGitRefs)
		}
		return removeTxJournal(paths.journalPath)
	}
	if err := s.ensureRepoConfig(ctx, paths, repo.DefaultBranch); err != nil {
		return err
	}

	currentOpID, opErr := s.getCurrentJJOpID(ctx, paths)
	if opErr != nil {
		return opErr
	}
	currentRefs, refErr := s.gitShowRefsMap(ctx, paths.gitDir)
	if refErr != nil {
		return refErr
	}

	// If SQLite already reflects a newer operation than PreJJOpID, commit had succeeded prior to journal unlink.
	dbAlreadyCommitted := repo.JJLastOpID != nil && *repo.JJLastOpID != "" && *repo.JJLastOpID != journal.PreJJOpID && *repo.JJLastOpID == currentOpID
	if dbAlreadyCommitted {
		return removeTxJournal(paths.journalPath)
	}

	actionTaken := "rolled_back_to_pre_op"
	switch journal.TxKind {
	case "git_push":
		// If git refs changed (git-receive-pack committed refs before crash), replay jj git import and
		// synchronize stacks/head without discarding client-acknowledged refs.
		changedRefs := findChangedRefs(journal.PreGitRefs, currentRefs)
		if len(changedRefs) > 0 {
			if _, impErr := s.runJJ(ctx, paths, "git", "import"); impErr == nil {
				if syncedOpID, sErr := s.getCurrentJJOpID(ctx, paths); sErr == nil {
					if syncErr := s.replayPushRefsToSQLite(ctx, paths, repo, changedRefs, syncedOpID); syncErr == nil {
						actionTaken = "replayed_git_push_import"
						break
					}
				}
			}
		}
		if journal.PreJJOpID != "" {
			if err := s.opRestoreAndExport(ctx, paths, journal.PreJJOpID); err != nil {
				return err
			}
		}
		if len(journal.PreGitRefs) > 0 {
			if err := s.restoreGitRefs(ctx, paths.gitDir, journal.PreGitRefs); err != nil {
				return err
			}
		}

	default:
		// mcp_patch, stack_merge, mirror_sync: SQLite did not commit -> restore pre-tx jj op & git refs.
		if journal.PreJJOpID != "" {
			if err := s.opRestoreAndExport(ctx, paths, journal.PreJJOpID); err != nil {
				return err
			}
		}
		if len(journal.PreGitRefs) > 0 {
			if err := s.restoreGitRefs(ctx, paths.gitDir, journal.PreGitRefs); err != nil {
				return err
			}
		}
		if journal.TxKind == "stack_merge" && journal.StackID != "" {
			if st, gErr := s.store.GetStackByID(ctx, journal.StackID); gErr == nil && st.Status == domain.StackMerging {
				st.Status = domain.StackOpen
				st.UpdatedAt = domain.NowUTC()
				_ = s.store.UpdateStack(ctx, st)
			}
		}
	}

	s.appendAuditEvent(ctx, s.store, domain.AuditEvent{
		RepoID:       &repo.ID,
		EventType:    "vcs.crash_recovered",
		Severity:     domain.AuditSeverityWarning,
		ResourceType: "repository",
		ResourceID:   &repo.ID,
		Outcome:      domain.AuditOutcomeSucceeded,
		MetadataJSON: marshalAuditMeta(map[string]any{
			"tx_id":        journal.TxID,
			"tx_kind":      journal.TxKind,
			"pre_jj_op_id": journal.PreJJOpID,
			"action_taken": actionTaken,
		}),
	})
	return removeTxJournal(paths.journalPath)
}

func (s *Service) replayPushRefsToSQLite(ctx context.Context, paths repoLayout, repo *domain.Repository, updates []RefUpdate, opID string) error {
	syntheticLease := &PushLease{
		PushTxID:   domain.MustNewID(),
		RepoID:     repo.ID,
		OperatorID: repo.OwnerID,
	}
	for _, upd := range updates {
		if upd.RefName == "refs/heads/"+repo.DefaultBranch && upd.NewOID != ZeroOID {
			repo.HeadCommitSHA = &upd.NewOID
		}
	}
	// Run import mapping on branch updates (skipping internal verset/* and mirrors/* refs).
	var branchUpdates []RefUpdate
	for _, u := range updates {
		if strings.HasPrefix(u.RefName, "refs/heads/") || strings.HasPrefix(u.RefName, "refs/for/") {
			branchUpdates = append(branchUpdates, u)
		}
	}
	if len(branchUpdates) > 0 {
		// Temporarily register dummy lease entry only via direct helper call inside existing lock.
		if _, err := s.importPushLocked(ctx, paths, repo, syntheticLease, branchUpdates); err != nil {
			return err
		}
		return nil
	}
	repo.JJLastOpID = &opID
	repo.UpdatedAt = domain.NowUTC()
	return s.store.UpdateRepository(ctx, repo)
}

func findChangedRefs(before, after map[string]string) []RefUpdate {
	var out []RefUpdate
	for ref, newOID := range after {
		if strings.HasPrefix(ref, "refs/jj/") || strings.HasPrefix(ref, "refs/verset/") || strings.HasPrefix(ref, "refs/mirrors/") {
			continue
		}
		oldOID := before[ref]
		if oldOID != newOID {
			if oldOID == "" {
				oldOID = ZeroOID
			}
			out = append(out, RefUpdate{OldOID: oldOID, NewOID: newOID, RefName: ref})
		}
	}
	return out
}

func cleanStaleGitLockFiles(gitDir string) error {
	return filepath.WalkDir(gitDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if strings.HasSuffix(d.Name(), ".lock") {
			if rmErr := os.Remove(p); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				return fmt.Errorf("jjengine: remove stale git lock %q: %w", p, rmErr)
			}
		}
		return nil
	})
}
