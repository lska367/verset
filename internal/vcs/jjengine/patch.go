package jjengine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/domain"
)

// ApplyPatch executes a controlled MCP/UI mutation against an existing Change (Path A) or
// creates a new child Change (Path B) inside an ephemeral jj workspace, cascades descendant
// rebases, exports clean Git refs, and records immutable ChangeRevisions in SQLite.
func (s *Service) ApplyPatch(ctx context.Context, req ApplyPatchRequest) (*ApplyPatchResult, error) {
	if err := validateRepoID(req.RepoID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.OperatorID) == "" {
		return nil, fmt.Errorf("%w: operator_id is required", domain.ErrInvalidInput)
	}
	if req.PatchMode != "unified_diff" && req.PatchMode != "file_ops" {
		return nil, fmt.Errorf("%w: unsupported patch_mode %q", domain.ErrInvalidInput, req.PatchMode)
	}

	paths, err := s.repoPaths(req.RepoID)
	if err != nil {
		return nil, err
	}
	repo, err := s.store.GetRepositoryByID(ctx, req.RepoID)
	if err != nil {
		return nil, err
	}
	policy, err := repo.Policy()
	if err != nil {
		return nil, err
	}

	isAgent := req.Claims != nil && req.Claims.TokenKind == domain.TokenKindAgentCapability
	if isAgent {
		if err := s.validateAgentPatchAuth(ctx, req, repo, policy); err != nil {
			return nil, err
		}
	}

	touchedPaths, err := s.validatePatchPayload(req, policy, isAgent)
	if err != nil {
		return nil, err
	}

	lock, err := s.locks.AcquireWriteLock(ctx, req.RepoID)
	if err != nil {
		return nil, err
	}
	defer lock.Unlock()

	// Re-fetch repo inside write lock for latest state.
	repo, err = s.store.GetRepositoryByID(ctx, req.RepoID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureRepoConfig(ctx, paths, repo.DefaultBranch); err != nil {
		return nil, err
	}

	preOpID, err := s.getCurrentJJOpID(ctx, paths)
	if err != nil {
		return nil, err
	}
	preRefs, err := s.gitShowRefsMap(ctx, paths.gitDir)
	if err != nil {
		return nil, err
	}

	var stack *domain.ChangeStack
	var existingChanges []domain.Change
	var targetExisting *domain.Change

	if req.TargetJJChangeID != nil && strings.TrimSpace(*req.TargetJJChangeID) != "" {
		ch, err := s.store.GetChangeByJJID(ctx, req.RepoID, *req.TargetJJChangeID)
		if err != nil {
			return nil, err
		}
		if req.StackID != nil && *req.StackID != ch.StackID {
			return nil, fmt.Errorf("%w: change %s does not belong to stack %s", domain.ErrInvalidInput, ch.JJChangeID, *req.StackID)
		}
		if ch.ReviewState == domain.ReviewMerged {
			return nil, fmt.Errorf("%w: cannot mutate already merged change %s", domain.ErrInvalidTransition, ch.JJChangeID)
		}
		if req.ExpectedBaseRevisionID != nil && (ch.CurrentRevisionID == nil || *ch.CurrentRevisionID != *req.ExpectedBaseRevisionID) {
			return nil, ErrRevisionConflict
		}
		targetExisting = ch
		st, err := s.store.GetStackByID(ctx, ch.StackID)
		if err != nil {
			return nil, err
		}
		stack = st
	} else if req.StackID != nil && strings.TrimSpace(*req.StackID) != "" {
		st, err := s.store.GetStackByID(ctx, *req.StackID)
		if err != nil {
			return nil, err
		}
		if st.RepoID != req.RepoID {
			return nil, fmt.Errorf("%w: stack %s does not belong to repo %s", domain.ErrForbidden, st.ID, req.RepoID)
		}
		stack = st
	}

	if stack != nil {
		if stack.Status != domain.StackOpen {
			return nil, fmt.Errorf("%w: stack %s status is %s, expected open", domain.ErrInvalidTransition, stack.ID, stack.Status)
		}
		existingChanges, err = s.store.ListChangesByStack(ctx, stack.ID)
		if err != nil {
			return nil, err
		}
	}

	txID := domain.MustNewID()
	if err := writeTxJournal(paths.journalPath, txJournal{
		TxID:       txID,
		TxKind:     "mcp_patch",
		RepoID:     req.RepoID,
		PreJJOpID:  preOpID,
		PreGitRefs: preRefs,
	}); err != nil {
		return nil, err
	}

	res, err := s.applyPatchLocked(ctx, paths, repo, req, stack, existingChanges, targetExisting, touchedPaths)
	if err != nil {
		_ = s.opRestoreAndExport(context.Background(), paths, preOpID)
		_ = s.restoreGitRefs(context.Background(), paths.gitDir, preRefs)
		_ = removeTxJournal(paths.journalPath)
		return nil, err
	}

	_ = removeTxJournal(paths.journalPath)
	s.notifyPostMutation(req.RepoID, "refs/verset/stacks/"+res.StackID, res.CommitSHA, res.TreeSHA)
	return res, nil
}

func (s *Service) validateAgentPatchAuth(ctx context.Context, req ApplyPatchRequest, repo *domain.Repository, policy domain.RepoPolicy) error {
	claims := req.Claims
	if claims.RepoID != "" && claims.RepoID != repo.ID {
		return fmt.Errorf("%w: token scoped to repo %s, got %s", domain.ErrForbidden, claims.RepoID, repo.ID)
	}
	if !claims.HasScope(domain.ScopeWriteChanges) {
		return fmt.Errorf("%w: token missing write:changes scope", domain.ErrForbidden)
	}
	if claims.IsTainted() && policy.RequireHITLUntaintBeforeWrite {
		return fmt.Errorf("%w: tainted session requires human untaint before write", domain.ErrTaintedForbidden)
	}
	effectiveIntent := req.IntentID
	if effectiveIntent == nil {
		effectiveIntent = claims.IntentID
	}
	if policy.RequirePlanGate {
		if effectiveIntent == nil || strings.TrimSpace(*effectiveIntent) == "" {
			return fmt.Errorf("%w: approved intent_id required by repository plan gate", domain.ErrForbidden)
		}
		intent, err := s.store.GetIntentByID(ctx, *effectiveIntent)
		if err != nil {
			return err
		}
		if intent.RepoID != repo.ID {
			return fmt.Errorf("%w: intent %s does not belong to repo %s", domain.ErrForbidden, intent.ID, repo.ID)
		}
		if intent.Status != domain.IntentPlanApproved && intent.Status != domain.IntentInProgress {
			return fmt.Errorf("%w: intent %s status is %s; plan_approved or in_progress required", domain.ErrForbidden, intent.ID, intent.Status)
		}
	}
	return nil
}

func (s *Service) validatePatchPayload(req ApplyPatchRequest, policy domain.RepoPolicy, isAgent bool) ([]string, error) {
	var rawPaths []string
	if req.PatchMode == "file_ops" {
		if len(req.FileOps) == 0 {
			return nil, fmt.Errorf("%w: file_ops must not be empty", domain.ErrInvalidInput)
		}
		for _, op := range req.FileOps {
			switch op.Op {
			case "upsert", "delete":
				rawPaths = append(rawPaths, op.Path)
			case "rename":
				rawPaths = append(rawPaths, op.FromPath, op.Path)
			default:
				return nil, fmt.Errorf("%w: unsupported file_op %q", domain.ErrInvalidInput, op.Op)
			}
		}
	} else {
		if strings.TrimSpace(req.UnifiedDiff) == "" {
			return nil, fmt.Errorf("%w: unified_diff must not be empty", domain.ErrInvalidInput)
		}
		diffPaths, err := extractAndValidateUnifiedDiffPaths(req.UnifiedDiff)
		if err != nil {
			return nil, err
		}
		rawPaths = diffPaths
	}

	if isAgent {
		opts := auth.PathCheckOptions{
			WritePathGlobs:      req.Claims.PathGlobs,
			DenyPathGlobs:       req.Claims.DenyPathGlobs,
			ExtraProtectedGlobs: policy.SensitivePathGlobs,
			TaintState:          req.Claims.TaintState,
			AllowCleanAgentsMD:  policy.AllowCleanAgentsMDEdit,
		}
		return auth.ValidateWritePaths(rawPaths, opts)
	}

	// For non-agent callers, still normalize paths and protect internal .git/.jj/.verset roots.
	cleaned := make([]string, 0, len(rawPaths))
	for _, p := range rawPaths {
		norm, err := auth.NormalizeRepoPath(p)
		if err != nil {
			return nil, err
		}
		if norm == ".git" || strings.HasPrefix(norm, ".git/") ||
			norm == ".jj" || strings.HasPrefix(norm, ".jj/") ||
			norm == ".verset" || strings.HasPrefix(norm, ".verset/") {
			return nil, fmt.Errorf("%w: protected internal path %q", domain.ErrPathDenied, norm)
		}
		cleaned = append(cleaned, norm)
	}
	return cleaned, nil
}

func extractAndValidateUnifiedDiffPaths(diffText string) ([]string, error) {
	if strings.Contains(diffText, "GIT binary patch") || strings.Contains(diffText, "\nBinary files ") {
		return nil, fmt.Errorf("%w: binary patches are not supported in unified_diff mode", domain.ErrInvalidInput)
	}
	var paths []string
	seen := make(map[string]struct{})
	addPath := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" || p == "/dev/null" {
			return
		}
		p = strings.TrimPrefix(p, "a/")
		p = strings.TrimPrefix(p, "b/")
		if _, ok := seen[p]; !ok {
			seen[p] = struct{}{}
			paths = append(paths, p)
		}
	}

	for _, line := range strings.Split(diffText, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.HasPrefix(line, "new file mode 120000") || strings.HasPrefix(line, "index ") && strings.HasSuffix(line, " 120000") {
			return nil, fmt.Errorf("%w: symlink mode 120000 is disallowed in unified_diff mode", ErrSymlinkEscape)
		}
		switch {
		case strings.HasPrefix(line, "diff --git "):
			rest := strings.TrimPrefix(line, "diff --git ")
			parts := strings.SplitN(rest, " ", 2)
			if len(parts) == 2 {
				addPath(parts[0])
				addPath(parts[1])
			}
		case strings.HasPrefix(line, "--- "):
			addPath(strings.TrimPrefix(line, "--- "))
		case strings.HasPrefix(line, "+++ "):
			addPath(strings.TrimPrefix(line, "+++ "))
		case strings.HasPrefix(line, "rename from "):
			addPath(strings.TrimPrefix(line, "rename from "))
		case strings.HasPrefix(line, "rename to "):
			addPath(strings.TrimPrefix(line, "rename to "))
		}
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("%w: unified_diff contains no valid file headers", domain.ErrInvalidInput)
	}
	return paths, nil
}

func (s *Service) applyPatchLocked(
	ctx context.Context,
	paths repoLayout,
	repo *domain.Repository,
	req ApplyPatchRequest,
	stack *domain.ChangeStack,
	existingChanges []domain.Change,
	targetExisting *domain.Change,
	touchedPaths []string,
) (*ApplyPatchResult, error) {
	wsName := "ws-" + strings.ReplaceAll(domain.MustNewID(), "-", "")
	tmpWsDir := filepath.Join(paths.workspacesRoot, wsName)
	defer func() {
		_, _ = s.runJJWorkspace(context.Background(), paths, paths.jjDir, "", "workspace", "forget", wsName)
		_ = os.RemoveAll(tmpWsDir)
	}()

	var targetJJChangeID string
	commitDesc := formatCommitDescription(req.Title, req.Description)
	if commitDesc == "" && targetExisting == nil {
		commitDesc = "chore: apply patch"
	}

	if targetExisting != nil {
		// Path A: Update an existing Change by checking out a child workspace on -r <target>
		// and immediately switching @ onto <target> via `jj edit`.
		targetJJChangeID = targetExisting.JJChangeID
		if _, err := s.runJJWorkspace(ctx, paths, paths.jjDir, "", "workspace", "add", "--name", wsName, "-r", targetExisting.CurrentCommitSHA, tmpWsDir); err != nil {
			return nil, fmt.Errorf("jjengine: workspace add for update: %w", err)
		}
		if _, err := s.runJJWorkspace(ctx, paths, tmpWsDir, "", "edit", targetExisting.CurrentCommitSHA, "--ignore-immutable"); err != nil {
			return nil, fmt.Errorf("jjengine: edit target change %s: %w", targetJJChangeID, err)
		}
		if err := s.applyMutationsInWorkspace(ctx, tmpWsDir, req); err != nil {
			return nil, err
		}
		if _, err := s.runJJWorkspace(ctx, paths, tmpWsDir, "", "status"); err != nil {
			return nil, fmt.Errorf("jjengine: snapshot workspace status: %w", err)
		}
		if commitDesc != "" {
			if _, err := s.runJJWorkspace(ctx, paths, tmpWsDir, commitDesc, "describe", "--stdin", targetJJChangeID); err != nil {
				return nil, fmt.Errorf("jjengine: describe %s: %w", targetJJChangeID, err)
			}
		}
	} else if req.InsertAfterJJChangeID != nil || req.InsertBeforeJJChangeID != nil {
		// Path B (insert between existing stack nodes): create node via `jj new --no-edit -A/-B` then run Path A.
		var (
			newArgs []string
			findRev string
		)
		if req.InsertAfterJJChangeID != nil {
			parentCh, err := s.store.GetChangeByJJID(ctx, req.RepoID, *req.InsertAfterJJChangeID)
			if err != nil {
				return nil, err
			}
			newArgs = []string{"new", "--no-edit", "-A", parentCh.CurrentCommitSHA}
			findRev = fmt.Sprintf("children(%s)", parentCh.CurrentCommitSHA)
		} else {
			beforeCh, err := s.store.GetChangeByJJID(ctx, req.RepoID, *req.InsertBeforeJJChangeID)
			if err != nil {
				return nil, err
			}
			oldParents, _ := s.jjLogCommits(ctx, paths, fmt.Sprintf("parents(%s)", beforeCh.CurrentCommitSHA))
			newArgs = []string{"new", "--no-edit", "-B", beforeCh.CurrentCommitSHA}
			if len(oldParents) > 0 {
				var excludes []string
				for _, op := range oldParents {
					excludes = append(excludes, op.CommitID)
				}
				findRev = fmt.Sprintf("parents(%s) & ~(%s)", beforeCh.CurrentCommitSHA, strings.Join(excludes, " | "))
			} else {
				findRev = fmt.Sprintf("parents(%s) & empty()", beforeCh.CurrentCommitSHA)
			}
		}
		if _, err := s.runJJ(ctx, paths, newArgs...); err != nil {
			return nil, fmt.Errorf("jjengine: insert change node: %w", err)
		}
		createdCommits, err := s.jjLogCommits(ctx, paths, findRev)
		if err != nil || len(createdCommits) == 0 {
			return nil, fmt.Errorf("jjengine: locate newly inserted node: %v", err)
		}
		targetJJChangeID = createdCommits[0].ChangeID
		if _, err := s.runJJWorkspace(ctx, paths, paths.jjDir, "", "workspace", "add", "--name", wsName, "-r", createdCommits[0].CommitID, tmpWsDir); err != nil {
			return nil, fmt.Errorf("jjengine: workspace add for inserted change: %w", err)
		}
		if _, err := s.runJJWorkspace(ctx, paths, tmpWsDir, "", "edit", createdCommits[0].CommitID, "--ignore-immutable"); err != nil {
			return nil, fmt.Errorf("jjengine: edit inserted change %s: %w", targetJJChangeID, err)
		}
		if err := s.applyMutationsInWorkspace(ctx, tmpWsDir, req); err != nil {
			return nil, err
		}
		if _, err := s.runJJWorkspace(ctx, paths, tmpWsDir, "", "status"); err != nil {
			return nil, fmt.Errorf("jjengine: snapshot inserted workspace: %w", err)
		}
		if _, err := s.runJJWorkspace(ctx, paths, tmpWsDir, commitDesc, "describe", "--stdin", targetJJChangeID); err != nil {
			return nil, fmt.Errorf("jjengine: describe inserted change: %w", err)
		}
	} else {
		// Path B (append at tail or start new stack on trunk): `workspace add -r <parentRev>` creates @ directly.
		parentRev := "trunk()"
		if req.ParentJJChangeID != nil && strings.TrimSpace(*req.ParentJJChangeID) != "" {
			parentCh, err := s.store.GetChangeByJJID(ctx, req.RepoID, *req.ParentJJChangeID)
			if err != nil {
				return nil, err
			}
			parentRev = parentCh.CurrentCommitSHA
		} else if stack != nil && len(existingChanges) > 0 {
			parentRev = existingChanges[len(existingChanges)-1].CurrentCommitSHA
		}
		if _, err := s.runJJWorkspace(ctx, paths, paths.jjDir, "", "workspace", "add", "--name", wsName, "-r", parentRev, tmpWsDir); err != nil {
			return nil, fmt.Errorf("jjengine: workspace add -r %s: %w", parentRev, err)
		}
		if err := s.applyMutationsInWorkspace(ctx, tmpWsDir, req); err != nil {
			return nil, err
		}
		if _, err := s.runJJWorkspace(ctx, paths, tmpWsDir, "", "status"); err != nil {
			return nil, fmt.Errorf("jjengine: snapshot new workspace: %w", err)
		}
		if _, err := s.runJJWorkspace(ctx, paths, tmpWsDir, commitDesc, "describe", "--stdin"); err != nil {
			return nil, fmt.Errorf("jjengine: describe new change: %w", err)
		}
		wsCommits, err := s.jjLogCommitsForWorkspace(ctx, paths, tmpWsDir, "@")
		if err != nil || len(wsCommits) == 0 {
			return nil, fmt.Errorf("jjengine: inspect new workspace commit: %v", err)
		}
		targetJJChangeID = wsCommits[0].ChangeID
	}

	// Forget temporary workspace before inspecting final stack DAG and exporting to Git.
	if _, err := s.runJJWorkspace(ctx, paths, paths.jjDir, "", "workspace", "forget", wsName); err != nil {
		return nil, fmt.Errorf("jjengine: workspace forget %s: %w", wsName, err)
	}
	_ = os.RemoveAll(tmpWsDir)

	// Query target change and all cascaded rebased descendants in topological parent-first order.
	affectedCommits, err := s.jjLogReversedCommits(ctx, paths, targetJJChangeID+"::")
	if err != nil {
		return nil, fmt.Errorf("jjengine: query target descendants %s::: %w", targetJJChangeID, err)
	}
	if len(affectedCommits) == 0 {
		return nil, fmt.Errorf("jjengine: target change %s not found after snapshot", targetJJChangeID)
	}

	// Resolve stack base commit SHA (trunk commit or ZeroOID on initial empty repo).
	baseCommitSHA := ZeroOID
	if trunkSHA, hasTrunk, _ := s.gitRevParseOptional(ctx, paths.gitDir, "refs/heads/"+repo.DefaultBranch); hasTrunk && trunkSHA != "" {
		baseCommitSHA = trunkSHA
	}
	if stack != nil && stack.BaseCommitSHA != "" {
		baseCommitSHA = stack.BaseCommitSHA
	}

	// If stack tracks a physical Git branch and all nodes are clean, sync that branch bookmark too.
	if stack != nil && stack.SourceRef != nil && strings.HasPrefix(*stack.SourceRef, "refs/heads/") {
		tipCommit := affectedCommits[len(affectedCommits)-1]
		hasConflict := false
		for _, ac := range affectedCommits {
			if ac.Conflict {
				hasConflict = true
				break
			}
		}
		if !hasConflict {
			branchName := strings.TrimPrefix(*stack.SourceRef, "refs/heads/")
			_, _ = s.runJJ(ctx, paths, "bookmark", "set", branchName, "-r", tipCommit.CommitID)
		}
	}

	if _, err := s.runJJ(ctx, paths, "git", "export"); err != nil {
		return nil, fmt.Errorf("jjengine: git export after ApplyPatch: %w", err)
	}
	newOpID, err := s.getCurrentJJOpID(ctx, paths)
	if err != nil {
		return nil, err
	}

	type commitSnapshot struct {
		info   JJCommitInfo
		meta   *gitCommitMeta
		stats  commitDiffStats
		cPaths []string
		title  string
		body   string
	}
	snapshots := make([]commitSnapshot, 0, len(affectedCommits))
	for _, ac := range affectedCommits {
		meta, err := s.readGitCommitMeta(ctx, paths.gitDir, ac.CommitID)
		if err != nil {
			return nil, err
		}
		stats, err := s.readCommitDiffStats(ctx, paths.gitDir, ac.CommitID)
		if err != nil {
			return nil, err
		}
		cPaths := []string{}
		if ac.Conflict {
			cPaths, err = s.getConflictPaths(ctx, paths, ac.CommitID)
			if err != nil {
				return nil, err
			}
		}
		title, body := splitCommitTitleAndBody(meta.Message)
		snapshots = append(snapshots, commitSnapshot{
			info:   ac,
			meta:   meta,
			stats:  stats,
			cPaths: cPaths,
			title:  title,
			body:   body,
		})
	}

	now := domain.NowUTC()
	taintedOrigin := req.Claims != nil && req.Claims.IsTainted()
	intentID := req.IntentID
	if intentID == nil && req.Claims != nil {
		intentID = req.Claims.IntentID
	}

	var result *ApplyPatchResult
	var keepRefs []struct{ revID, sha string }
	var stackExportTip string

	err = s.store.WithTx(ctx, func(tx domain.Store) error {
		if stack == nil {
			stackTitle := strings.TrimSpace(req.Title)
			if stackTitle == "" {
				stackTitle = snapshots[0].title
			}
			stack = &domain.ChangeStack{
				ID:              domain.MustNewID(),
				RepoID:          repo.ID,
				IntentID:        intentID,
				Title:           stackTitle,
				Description:     req.Description,
				TargetBranch:    repo.DefaultBranch,
				BaseCommitSHA:   baseCommitSHA,
				Status:          domain.StackOpen,
				SourceKind:      domain.StackSourceMCP,
				OperatorID:      req.OperatorID,
				AgentIdentityID: req.AgentIdentityID,
				IsSelected:      true,
				CreatedAt:       now,
				UpdatedAt:       now,
			}
			if err := tx.CreateStack(ctx, stack); err != nil {
				return err
			}
		}

		existingByJJ := make(map[string]domain.Change, len(existingChanges))
		for _, ec := range existingChanges {
			existingByJJ[ec.JJChangeID] = ec
		}

		// Determine parent & position when creating a new child Change in an existing stack.
		var prevID *string
		insertIdx := len(existingChanges)
		if req.InsertAfterJJChangeID != nil {
			if pCh, ok := existingByJJ[*req.InsertAfterJJChangeID]; ok {
				id := pCh.ID
				prevID = &id
				for idx, ec := range existingChanges {
					if ec.ID == pCh.ID {
						insertIdx = idx + 1
						break
					}
				}
			}
		} else if req.InsertBeforeJJChangeID != nil {
			if bCh, ok := existingByJJ[*req.InsertBeforeJJChangeID]; ok {
				prevID = bCh.ParentChangeID
				for idx, ec := range existingChanges {
					if ec.ID == bCh.ID {
						insertIdx = idx
						break
					}
				}
			}
		} else if req.ParentJJChangeID != nil {
			if pCh, ok := existingByJJ[*req.ParentJJChangeID]; ok {
				id := pCh.ID
				prevID = &id
				for idx, ec := range existingChanges {
					if ec.ID == pCh.ID {
						insertIdx = idx + 1
						break
					}
				}
			}
		} else if targetExisting == nil && len(existingChanges) > 0 {
			id := existingChanges[len(existingChanges)-1].ID
			prevID = &id
		}
		nextPos := insertIdx + 1

		rebasedDescendants := make([]string, 0)
		var targetChangeOut domain.Change
		var targetRevOut domain.ChangeRevision

		for i, snap := range snapshots {
			conflictState := domain.ConflictClean
			if snap.info.Conflict {
				conflictState = domain.ConflictConflicted
			}

			existing, hasExisting := existingByJJ[snap.info.ChangeID]
			if !hasExisting && i == 0 && targetExisting != nil {
				existing = *targetExisting
				hasExisting = true
			}
			if !hasExisting {
				if dbCh, gErr := tx.GetChangeByJJID(ctx, repo.ID, snap.info.ChangeID); gErr == nil && dbCh != nil {
					existing = *dbCh
					hasExisting = true
				}
			}

			if hasExisting {
				isPrimaryTarget := snap.info.ChangeID == targetJJChangeID
				src := domain.ChangeSourceServerRebase
				if isPrimaryTarget {
					src = domain.ChangeSourceMCP
				} else {
					rebasedDescendants = append(rebasedDescendants, snap.info.ChangeID)
				}

				revID := domain.MustNewID()
				rev := domain.ChangeRevision{
					ID:               revID,
					RepoID:           repo.ID,
					ChangeID:         existing.ID,
					RevisionNo:       existing.CurrentRevisionNo + 1,
					CommitSHA:        snap.info.CommitID,
					TreeSHA:          snap.meta.TreeSHA,
					ParentCommitSHAs: snap.info.Parents,
					JJOpID:           &newOpID,
					OperatorID:       req.OperatorID,
					AgentIdentityID:  req.AgentIdentityID,
					AgentRunID:       req.AgentRunID,
					ChangeSource:     src,
					ConflictState:    conflictState,
					TaintedOrigin:    taintedOrigin,
					CommitMessage:    snap.meta.Message,
					TouchedPaths:     snap.stats.TouchedPaths,
					ProvenanceJSON:   buildRevisionProvenanceJSON(snap.meta.ChangeIDTrail, snap.meta.ChangeIDHdr),
					CreatedAt:        now,
				}
				if err := tx.CreateChangeRevision(ctx, &rev); err != nil {
					return err
				}
				keepRefs = append(keepRefs, struct{ revID, sha string }{revID, snap.info.CommitID})

				// Preserve review approval/state if pure base rebase left tree_sha identical.
				if existing.CurrentTreeSHA != snap.meta.TreeSHA {
					existing.ReviewState = domain.ReviewPending
					existing.LatestVerificationStatus = domain.VerificationPending
				}
				existing.Title = snap.title
				existing.Description = snap.body
				existing.CurrentRevisionID = &revID
				existing.CurrentRevisionNo = rev.RevisionNo
				existing.CurrentCommitSHA = snap.info.CommitID
				existing.CurrentTreeSHA = snap.meta.TreeSHA
				existing.ConflictState = conflictState
				existing.ConflictPaths = snap.cPaths
				existing.Additions = snap.stats.Additions
				existing.Deletions = snap.stats.Deletions
				existing.FilesChanged = snap.stats.FilesChanged
				if isPrimaryTarget {
					existing.OperatorID = req.OperatorID
					existing.AgentIdentityID = req.AgentIdentityID
					if taintedOrigin {
						existing.TaintedOrigin = true
					}
				}
				existing.UpdatedAt = now
				if err := tx.UpdateChange(ctx, &existing); err != nil {
					return err
				}
				if isPrimaryTarget {
					targetChangeOut = existing
					targetRevOut = rev
				}
				prevCopy := existing.ID
				prevID = &prevCopy
				if existing.Position > 0 {
					nextPos = existing.Position + 1
				} else {
					nextPos++
				}
				continue
			}

			// New Change node (Path B). If inserting into middle of existing stack, fix Position first
			// so the displaced child does not reference changeID before ch is inserted in SQLite.
			changeID := domain.MustNewID()
			revID := domain.MustNewID()
			hasDisplaced := i == 0 && insertIdx < len(existingChanges)
			if hasDisplaced {
				for shiftIdx := len(existingChanges) - 1; shiftIdx >= insertIdx; shiftIdx-- {
					shifted := existingChanges[shiftIdx]
					shifted.Position = shiftIdx + 2
					shifted.UpdatedAt = now
					if err := tx.UpdateChange(ctx, &shifted); err != nil {
						return err
					}
					existingChanges[shiftIdx] = shifted
					existingByJJ[shifted.JJChangeID] = shifted
				}
			}
			ch := domain.Change{
				ID:                       changeID,
				RepoID:                   repo.ID,
				StackID:                  stack.ID,
				JJChangeID:               snap.info.ChangeID,
				ParentChangeID:           prevID,
				Position:                 nextPos,
				Title:                    snap.title,
				Description:              snap.body,
				CurrentRevisionNo:        1,
				CurrentCommitSHA:         snap.info.CommitID,
				CurrentTreeSHA:           snap.meta.TreeSHA,
				ConflictState:            conflictState,
				ConflictPaths:            snap.cPaths,
				ReviewState:              domain.ReviewPending,
				LatestVerificationStatus: domain.VerificationPending,
				OperatorID:               req.OperatorID,
				AgentIdentityID:          req.AgentIdentityID,
				TaintedOrigin:            taintedOrigin,
				Additions:                snap.stats.Additions,
				Deletions:                snap.stats.Deletions,
				FilesChanged:             snap.stats.FilesChanged,
				CreatedAt:                now,
				UpdatedAt:                now,
			}
			if err := tx.CreateChange(ctx, &ch); err != nil {
				return err
			}
			if hasDisplaced {
				displaced := existingChanges[insertIdx]
				displaced.ParentChangeID = &changeID
				displaced.UpdatedAt = now
				if err := tx.UpdateChange(ctx, &displaced); err != nil {
					return err
				}
				existingChanges[insertIdx] = displaced
				existingByJJ[displaced.JJChangeID] = displaced
			}
			rev := domain.ChangeRevision{
				ID:               revID,
				RepoID:           repo.ID,
				ChangeID:         changeID,
				RevisionNo:       1,
				CommitSHA:        snap.info.CommitID,
				TreeSHA:          snap.meta.TreeSHA,
				ParentCommitSHAs: snap.info.Parents,
				JJOpID:           &newOpID,
				OperatorID:       req.OperatorID,
				AgentIdentityID:  req.AgentIdentityID,
				AgentRunID:       req.AgentRunID,
				ChangeSource:     domain.ChangeSourceMCP,
				ConflictState:    conflictState,
				TaintedOrigin:    taintedOrigin,
				CommitMessage:    snap.meta.Message,
				TouchedPaths:     touchedPaths,
				ProvenanceJSON:   buildRevisionProvenanceJSON(snap.meta.ChangeIDTrail, snap.meta.ChangeIDHdr),
				CreatedAt:        now,
			}
			if err := tx.CreateChangeRevision(ctx, &rev); err != nil {
				return err
			}
			ch.CurrentRevisionID = &revID
			if err := tx.UpdateChange(ctx, &ch); err != nil {
				return err
			}
			keepRefs = append(keepRefs, struct{ revID, sha string }{revID, snap.info.CommitID})

			if i == 0 {
				targetChangeOut = ch
				targetRevOut = rev
			}
			prevID = &changeID
			nextPos++
		}

		// Refresh stack ordering & clean tip.
		allStackChanges, err := tx.ListChangesByStack(ctx, stack.ID)
		if err != nil {
			return err
		}
		if len(allStackChanges) > 0 {
			headJJ := allStackChanges[len(allStackChanges)-1].JJChangeID
			stack.HeadJJChangeID = &headJJ
			stackExportTip = latestCleanTipCommit(allStackChanges)
		}
		stack.UpdatedAt = now
		if err := tx.UpdateStack(ctx, stack); err != nil {
			return err
		}
		if err := s.transitionIntentInProgressTx(ctx, tx, stack.IntentID, now); err != nil {
			return err
		}

		latestRepo, err := tx.GetRepositoryByID(ctx, repo.ID)
		if err != nil {
			return err
		}
		latestRepo.JJLastOpID = &newOpID
		latestRepo.UpdatedAt = now
		if err := tx.UpdateRepository(ctx, latestRepo); err != nil {
			return err
		}

		var tokID *string
		if req.Claims != nil && req.Claims.TokenID != "" {
			id := req.Claims.TokenID
			tokID = &id
		}
		s.appendAuditEvent(ctx, tx, domain.AuditEvent{
			RepoID:            &repo.ID,
			ActorUserID:       &req.OperatorID,
			ActorAgentID:      req.AgentIdentityID,
			CapabilityTokenID: tokID,
			EventType:         "vcs.patch_applied",
			Severity:          domain.AuditSeverityInfo,
			ResourceType:      "change",
			ResourceID:        &targetChangeOut.ID,
			Outcome:           domain.AuditOutcomeSucceeded,
			RequestID:         req.RequestID,
			MetadataJSON: marshalAuditMeta(map[string]any{
				"stack_id":            stack.ID,
				"jj_change_id":        targetChangeOut.JJChangeID,
				"revision_no":         targetRevOut.RevisionNo,
				"rebased_descendants": rebasedDescendants,
				"jj_op_id":            newOpID,
			}),
		})

		result = &ApplyPatchResult{
			StackID:                    stack.ID,
			ChangeID:                   targetChangeOut.ID,
			JJChangeID:                 targetChangeOut.JJChangeID,
			RevisionID:                 targetRevOut.ID,
			RevisionNo:                 targetRevOut.RevisionNo,
			CommitSHA:                  targetRevOut.CommitSHA,
			TreeSHA:                    targetRevOut.TreeSHA,
			ConflictState:              targetChangeOut.ConflictState,
			ConflictPaths:              targetChangeOut.ConflictPaths,
			RebasedDescendantChangeIDs: rebasedDescendants,
			TaintedOrigin:              targetChangeOut.TaintedOrigin,
			JJOpID:                     newOpID,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	if stackExportTip != "" {
		if err := s.gitUpdateRef(ctx, paths.gitDir, "refs/verset/stacks/"+stack.ID, stackExportTip); err != nil {
			return nil, err
		}
	}
	for _, kr := range keepRefs {
		if err := s.recordKeepRef(ctx, paths, kr.revID, kr.sha); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func (s *Service) jjLogCommitsForWorkspace(ctx context.Context, paths repoLayout, workDir, revset string) ([]JJCommitInfo, error) {
	out, err := s.runJJWorkspace(ctx, paths, workDir, "", "--ignore-working-copy", "log", "-r", revset, "--no-graph", "-T", jjLogNDJSONTemplate)
	if err != nil {
		return nil, err
	}
	return parseJJLogNDJSON(out)
}

func (s *Service) applyMutationsInWorkspace(ctx context.Context, wsDir string, req ApplyPatchRequest) error {
	if req.PatchMode == "unified_diff" {
		if _, err := s.execCmd(ctx, wsDir, append(filteredBaseEnv("GIT_TERMINAL_PROMPT", "LC_ALL"), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C"), req.UnifiedDiff, s.gitBin, "apply", "--whitespace=nowarn"); err != nil {
			return fmt.Errorf("jjengine: git apply failed: %w", err)
		}
		return ensureNoEscapingSymlinks(wsDir)
	}

	for _, op := range req.FileOps {
		switch op.Op {
		case "upsert":
			absTarget, err := safeWorkspacePath(wsDir, op.Path)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(absTarget), 0o750); err != nil {
				return err
			}
			if err := ensureParentNotSymlink(wsDir, op.Path); err != nil {
				return err
			}
			if err := atomicWriteFile(absTarget, []byte(op.Content), 0o644); err != nil {
				return err
			}
		case "delete":
			absTarget, err := safeWorkspacePath(wsDir, op.Path)
			if err != nil {
				return err
			}
			if err := ensureParentNotSymlink(wsDir, op.Path); err != nil {
				return err
			}
			if err := os.Remove(absTarget); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		case "rename":
			absFrom, err := safeWorkspacePath(wsDir, op.FromPath)
			if err != nil {
				return err
			}
			absTo, err := safeWorkspacePath(wsDir, op.Path)
			if err != nil {
				return err
			}
			if err := ensureParentNotSymlink(wsDir, op.FromPath); err != nil {
				return err
			}
			if err := ensureParentNotSymlink(wsDir, op.Path); err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(absTo), 0o750); err != nil {
				return err
			}
			if err := os.Rename(absFrom, absTo); err != nil {
				return err
			}
			if op.Content != "" {
				if err := atomicWriteFile(absTo, []byte(op.Content), 0o644); err != nil {
					return err
				}
			}
		}
	}
	return ensureNoEscapingSymlinks(wsDir)
}

func safeWorkspacePath(wsDir, relPath string) (string, error) {
	norm, err := auth.NormalizeRepoPath(relPath)
	if err != nil {
		return "", err
	}
	absRoot, err := filepath.Abs(wsDir)
	if err != nil {
		return "", err
	}
	joined := filepath.Join(absRoot, filepath.FromSlash(norm))
	relCheck, err := filepath.Rel(absRoot, joined)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: path %q escapes workspace", domain.ErrPathDenied, relPath)
	}
	return joined, nil
}

func ensureParentNotSymlink(wsDir, relPath string) error {
	parts := strings.Split(filepath.ToSlash(relPath), "/")
	cur := wsDir
	for i := 0; i < len(parts); i++ {
		cur = filepath.Join(cur, parts[i])
		info, err := os.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink encountered at %q during workspace mutation", ErrSymlinkEscape, strings.Join(parts[:i+1], "/"))
		}
	}
	return nil
}

func ensureNoEscapingSymlinks(wsDir string) error {
	absRoot, err := filepath.Abs(wsDir)
	if err != nil {
		return err
	}
	return filepath.WalkDir(absRoot, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() && (d.Name() == ".jj" || d.Name() == ".git") {
			return filepath.SkipDir
		}
		if d.Type()&os.ModeSymlink != 0 {
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(absRoot, p)
			if err != nil {
				return err
			}
			if err := validateRepoSymlinkTarget(filepath.ToSlash(rel), target); err != nil {
				return err
			}
		}
		return nil
	})
}

func formatCommitDescription(title, body string) string {
	t := strings.TrimSpace(title)
	b := strings.TrimSpace(body)
	switch {
	case t != "" && b != "":
		return t + "\n\n" + b
	case t != "":
		return t
	case b != "":
		return b
	default:
		return ""
	}
}

// MergeStack evaluates the repository MergeGate, rebases the open ChangeStack onto the
// current trunk (aborting atomically via jj op restore if any conflict arises), advances the
// trunk bookmark via jj git export, and transitions SQLite stack/change/intent records.
func (s *Service) MergeStack(ctx context.Context, req MergeStackRequest) (*MergeStackResult, error) {
	if err := validateRepoID(req.RepoID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.StackID) == "" || strings.TrimSpace(req.MergedByUserID) == "" {
		return nil, fmt.Errorf("%w: stack_id and merged_by_user_id are required", domain.ErrInvalidInput)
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
	policy, err := repo.Policy()
	if err != nil {
		return nil, err
	}
	if err := s.ensureRepoConfig(ctx, paths, repo.DefaultBranch); err != nil {
		return nil, err
	}

	stack, err := s.store.GetStackByID(ctx, req.StackID)
	if err != nil {
		return nil, err
	}
	if stack.RepoID != repo.ID {
		return nil, fmt.Errorf("%w: stack %s does not belong to repo %s", domain.ErrForbidden, stack.ID, repo.ID)
	}
	if stack.Status != domain.StackOpen {
		return nil, fmt.Errorf("%w: stack %s status is %s, expected open", domain.ErrInvalidTransition, stack.ID, stack.Status)
	}

	allChanges, err := s.store.ListChangesByStack(ctx, stack.ID)
	if err != nil {
		return nil, err
	}
	if len(allChanges) == 0 {
		return nil, fmt.Errorf("%w: stack %s has no changes", domain.ErrInvalidInput, stack.ID)
	}

	mergeEndIdx := len(allChanges) - 1
	if req.ThroughJJChangeID != nil && strings.TrimSpace(*req.ThroughJJChangeID) != "" {
		found := false
		for i, ch := range allChanges {
			if ch.JJChangeID == *req.ThroughJJChangeID {
				mergeEndIdx = i
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("%w: change %s not found in stack %s", domain.ErrNotFound, *req.ThroughJJChangeID, stack.ID)
		}
	}
	mergeSlice := allChanges[:mergeEndIdx+1]
	isPartialPrefix := mergeEndIdx < len(allChanges)-1

	gate, err := s.store.EvaluateMergeGate(ctx, domain.MergeGateParams{
		StackID:                   stack.ID,
		AllowOperatorApproveAgent: policy.AllowOperatorApproveAgent,
		AllowHumanSelfApprove:     policy.AllowHumanSelfApprove,
		RequiresIndependentHuman:  false,
		RequireVerification:       policy.RequireVerification,
		RequirePlanGate:           policy.RequirePlanGate,
	})
	if err != nil {
		return nil, err
	}
	for i := range mergeSlice {
		if i >= len(gate.Changes) || !gate.Changes[i].Passed() {
			return nil, fmt.Errorf("%w: change %s failed merge gate checks", ErrMergeGateFailed, mergeSlice[i].JJChangeID)
		}
		if mergeSlice[i].ConflictState != domain.ConflictClean {
			return nil, fmt.Errorf("%w: change %s has unresolved conflicts", ErrMergeConflict, mergeSlice[i].JJChangeID)
		}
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
		TxKind:     "stack_merge",
		RepoID:     repo.ID,
		StackID:    stack.ID,
		PreJJOpID:  preOpID,
		PreGitRefs: preRefs,
	}); err != nil {
		return nil, err
	}

	// Mark stack status='merging' briefly before running jj rebase.
	stack.Status = domain.StackMerging
	stack.UpdatedAt = domain.NowUTC()
	if err := s.store.UpdateStack(ctx, stack); err != nil {
		_ = removeTxJournal(paths.journalPath)
		return nil, err
	}

	revertToOpen := func() {
		_ = s.opRestoreAndExport(context.Background(), paths, preOpID)
		_ = s.restoreGitRefs(context.Background(), paths.gitDir, preRefs)
		stack.Status = domain.StackOpen
		stack.UpdatedAt = domain.NowUTC()
		_ = s.store.UpdateStack(context.Background(), stack)
		_ = removeTxJournal(paths.journalPath)
	}

	bottom := mergeSlice[0]
	top := mergeSlice[len(mergeSlice)-1]

	trunkSHA, hasTrunk, err := s.gitRevParseOptional(ctx, paths.gitDir, "refs/heads/"+repo.DefaultBranch)
	if err != nil {
		revertToOpen()
		return nil, err
	}

	if hasTrunk && trunkSHA != "" && stack.BaseCommitSHA != trunkSHA {
		if _, err := s.runJJ(ctx, paths, "rebase", "-s", bottom.JJChangeID, "--onto", repo.DefaultBranch); err != nil {
			revertToOpen()
			return nil, fmt.Errorf("jjengine: rebase stack onto %s: %w", repo.DefaultBranch, err)
		}
	}

	// Check for any conflict in the rebased range.
	conflicted, err := s.jjLogCommits(ctx, paths, fmt.Sprintf("(%s::%s) & conflicts()", bottom.JJChangeID, top.JJChangeID))
	if err != nil {
		revertToOpen()
		return nil, err
	}
	if len(conflicted) > 0 {
		var cFiles []string
		for _, cc := range conflicted {
			if cp, cpErr := s.getConflictPaths(ctx, paths, cc.CommitID); cpErr == nil {
				cFiles = append(cFiles, cp...)
			}
		}
		revertToOpen()
		s.appendAuditEvent(ctx, s.store, domain.AuditEvent{
			RepoID:       &repo.ID,
			ActorUserID:  &req.MergedByUserID,
			EventType:    "vcs.merge_conflict",
			Severity:     domain.AuditSeverityWarning,
			ResourceType: "change_stack",
			ResourceID:   &stack.ID,
			Outcome:      domain.AuditOutcomeFailed,
			RequestID:    req.RequestID,
			MetadataJSON: marshalAuditMeta(map[string]any{
				"conflict_paths": cFiles,
			}),
		})
		return nil, fmt.Errorf("%w: conflicts in %v", ErrMergeConflict, cFiles)
	}

	// Inspect rebased commits in topological order.
	rebasedRange, err := s.jjLogReversedCommits(ctx, paths, fmt.Sprintf("%s::%s", bottom.JJChangeID, allChanges[len(allChanges)-1].JJChangeID))
	if err != nil {
		revertToOpen()
		return nil, err
	}
	rebasedByJJ := make(map[string]JJCommitInfo, len(rebasedRange))
	for _, rc := range rebasedRange {
		rebasedByJJ[rc.ChangeID] = rc
	}

	newTopInfo, ok := rebasedByJJ[top.JJChangeID]
	if !ok {
		revertToOpen()
		return nil, fmt.Errorf("jjengine: missing top change %s after rebase", top.JJChangeID)
	}
	newTopMeta, err := s.readGitCommitMeta(ctx, paths.gitDir, newTopInfo.CommitID)
	if err != nil {
		revertToOpen()
		return nil, err
	}
	if req.RequireCleanRebaseReverify && hasTrunk && stack.BaseCommitSHA != trunkSHA && newTopMeta.TreeSHA != top.CurrentTreeSHA {
		revertToOpen()
		return nil, fmt.Errorf("%w: trunk advanced and rebased tree_sha changed; re-verification required", ErrMergeGateFailed)
	}

	if _, err := s.runJJ(ctx, paths, "bookmark", "set", repo.DefaultBranch, "-r", newTopInfo.CommitID); err != nil {
		revertToOpen()
		return nil, fmt.Errorf("jjengine: update %s bookmark: %w", repo.DefaultBranch, err)
	}
	if _, err := s.runJJ(ctx, paths, "git", "export"); err != nil {
		revertToOpen()
		return nil, fmt.Errorf("jjengine: git export on merge: %w", err)
	}

	newOpID, err := s.getCurrentJJOpID(ctx, paths)
	if err != nil {
		revertToOpen()
		return nil, err
	}

	now := domain.NowUTC()
	mergedJJIDs := make([]string, 0, len(mergeSlice))
	var keepRefs []struct{ revID, sha string }

	// Pre-collect Git metadata for all rebased changes before opening short SQLite write tx.
	rebasedMetas := make(map[string]*gitCommitMeta, len(rebasedRange))
	for _, rc := range rebasedRange {
		m, err := s.readGitCommitMeta(ctx, paths.gitDir, rc.CommitID)
		if err != nil {
			revertToOpen()
			return nil, err
		}
		rebasedMetas[rc.ChangeID] = m
	}

	err = s.store.WithTx(ctx, func(tx domain.Store) error {
		for _, ch := range mergeSlice {
			mergedJJIDs = append(mergedJJIDs, ch.JJChangeID)
			rc, hasRC := rebasedByJJ[ch.JJChangeID]
			if hasRC && rc.CommitID != ch.CurrentCommitSHA {
				rm := rebasedMetas[ch.JJChangeID]
				revID := domain.MustNewID()
				rev := domain.ChangeRevision{
					ID:               revID,
					RepoID:           repo.ID,
					ChangeID:         ch.ID,
					RevisionNo:       ch.CurrentRevisionNo + 1,
					CommitSHA:        rc.CommitID,
					TreeSHA:          rm.TreeSHA,
					ParentCommitSHAs: rc.Parents,
					JJOpID:           &newOpID,
					OperatorID:       ch.OperatorID,
					AgentIdentityID:  ch.AgentIdentityID,
					ChangeSource:     domain.ChangeSourceServerRebase,
					ConflictState:    domain.ConflictClean,
					TaintedOrigin:    ch.TaintedOrigin,
					CommitMessage:    rm.Message,
					TouchedPaths:     []string{},
					ProvenanceJSON:   buildRevisionProvenanceJSON(rm.ChangeIDTrail, rm.ChangeIDHdr),
					CreatedAt:        now,
				}
				if err := tx.CreateChangeRevision(ctx, &rev); err != nil {
					return err
				}
				keepRefs = append(keepRefs, struct{ revID, sha string }{revID, rc.CommitID})
				ch.CurrentRevisionID = &revID
				ch.CurrentRevisionNo = rev.RevisionNo
				ch.CurrentCommitSHA = rc.CommitID
				ch.CurrentTreeSHA = rm.TreeSHA
			}
			ch.ReviewState = domain.ReviewMerged
			ch.MergedAt = &now
			ch.UpdatedAt = now
			if err := tx.UpdateChange(ctx, &ch); err != nil {
				return err
			}
		}

		if isPartialPrefix {
			// Re-anchor remaining unmerged tail changes onto the newly merged trunk tip.
			for tailIdx := mergeEndIdx + 1; tailIdx < len(allChanges); tailIdx++ {
				tailCh := allChanges[tailIdx]
				if tailIdx == mergeEndIdx+1 {
					tailCh.ParentChangeID = nil
				}
				tailCh.Position = tailIdx - mergeEndIdx
				if rc, ok := rebasedByJJ[tailCh.JJChangeID]; ok && rc.CommitID != tailCh.CurrentCommitSHA {
					rm := rebasedMetas[tailCh.JJChangeID]
					revID := domain.MustNewID()
					rev := domain.ChangeRevision{
						ID:               revID,
						RepoID:           repo.ID,
						ChangeID:         tailCh.ID,
						RevisionNo:       tailCh.CurrentRevisionNo + 1,
						CommitSHA:        rc.CommitID,
						TreeSHA:          rm.TreeSHA,
						ParentCommitSHAs: rc.Parents,
						JJOpID:           &newOpID,
						OperatorID:       tailCh.OperatorID,
						AgentIdentityID:  tailCh.AgentIdentityID,
						ChangeSource:     domain.ChangeSourceServerRebase,
						ConflictState:    domain.ConflictClean,
						TaintedOrigin:    tailCh.TaintedOrigin,
						CommitMessage:    rm.Message,
						TouchedPaths:     []string{},
						ProvenanceJSON:   buildRevisionProvenanceJSON(rm.ChangeIDTrail, rm.ChangeIDHdr),
						CreatedAt:        now,
					}
					if err := tx.CreateChangeRevision(ctx, &rev); err != nil {
						return err
					}
					keepRefs = append(keepRefs, struct{ revID, sha string }{revID, rc.CommitID})
					tailCh.CurrentRevisionID = &revID
					tailCh.CurrentRevisionNo = rev.RevisionNo
					tailCh.CurrentCommitSHA = rc.CommitID
					tailCh.CurrentTreeSHA = rm.TreeSHA
				}
				tailCh.UpdatedAt = now
				if err := tx.UpdateChange(ctx, &tailCh); err != nil {
					return err
				}
			}
			stack.BaseCommitSHA = newTopInfo.CommitID
			stack.Status = domain.StackOpen
		} else {
			stack.Status = domain.StackMerged
			stack.MergeCommitSHA = &newTopInfo.CommitID
			stack.MergedByUserID = &req.MergedByUserID
			stack.MergedAt = &now
		}
		stack.UpdatedAt = now
		if err := tx.UpdateStack(ctx, stack); err != nil {
			return err
		}
		if err := s.transitionIntentInProgressTx(ctx, tx, stack.IntentID, now); err != nil {
			return err
		}

		// Transition linked Intent to completed if no other open/merging stacks remain for it.
		if !isPartialPrefix && stack.IntentID != nil {
			if intent, iErr := tx.GetIntentByID(ctx, *stack.IntentID); iErr == nil && intent != nil {
				if intent.Status == domain.IntentPlanApproved && domain.CanTransitionIntent(intent.Status, domain.IntentInProgress) {
					intent.Status = domain.IntentInProgress
				}
				if domain.CanTransitionIntent(intent.Status, domain.IntentCompleted) {
					intentStacks, lsErr := tx.ListStacksByIntent(ctx, intent.ID)
					if lsErr == nil {
						hasRemainingActive := false
						for _, is := range intentStacks {
							if is.ID != stack.ID && (is.Status == domain.StackOpen || is.Status == domain.StackMerging) {
								hasRemainingActive = true
								break
							}
						}
						if !hasRemainingActive {
							intent.Status = domain.IntentCompleted
							intent.CompletedAt = &now
							intent.UpdatedAt = now
							if err := tx.UpdateIntent(ctx, intent); err != nil {
								return err
							}
						}
					}
				}
			}
		}

		latestRepo, err := tx.GetRepositoryByID(ctx, repo.ID)
		if err != nil {
			return err
		}
		latestRepo.HeadCommitSHA = &newTopInfo.CommitID
		latestRepo.JJLastOpID = &newOpID
		latestRepo.UpdatedAt = now
		if err := tx.UpdateRepository(ctx, latestRepo); err != nil {
			return err
		}

		s.appendAuditEvent(ctx, tx, domain.AuditEvent{
			RepoID:       &repo.ID,
			ActorUserID:  &req.MergedByUserID,
			EventType:    "vcs.stack_merged",
			Severity:     domain.AuditSeverityInfo,
			ResourceType: "change_stack",
			ResourceID:   &stack.ID,
			Outcome:      domain.AuditOutcomeSucceeded,
			RequestID:    req.RequestID,
			MetadataJSON: marshalAuditMeta(map[string]any{
				"merge_commit_sha":   newTopInfo.CommitID,
				"merged_change_ids":  mergedJJIDs,
				"partial_prefix":     isPartialPrefix,
				"default_branch":     repo.DefaultBranch,
				"jj_op_id":           newOpID,
			}),
		})
		return nil
	})
	if err != nil {
		revertToOpen()
		return nil, err
	}

	for _, kr := range keepRefs {
		_ = s.recordKeepRef(ctx, paths, kr.revID, kr.sha)
	}
	if slices.Contains([]domain.StackStatus{domain.StackMerged}, stack.Status) {
		_ = s.gitUpdateRef(ctx, paths.gitDir, "refs/verset/stacks/"+stack.ID, newTopInfo.CommitID)
	}
	_ = removeTxJournal(paths.journalPath)

	s.notifyPostMutation(repo.ID, "refs/heads/"+repo.DefaultBranch, newTopInfo.CommitID, newTopMeta.TreeSHA)
	return &MergeStackResult{
		StackID:           stack.ID,
		MergeCommitSHA:    newTopInfo.CommitID,
		MergedJJChangeIDs: mergedJJIDs,
		TrunkBranch:       repo.DefaultBranch,
		JJOpID:            newOpID,
	}, nil
}

// RebasedChangeInfo captures the post-rebase commit metadata, changed files, and conflict status
// for a single Jujutsu change inside a rebased ChangeStack.
type RebasedChangeInfo struct {
	JJChangeID    string   `json:"jj_change_id"`
	NewCommitSHA  string   `json:"new_commit_sha"`
	NewTreeSHA    string   `json:"new_tree_sha"`
	ParentSHAs    []string `json:"parent_shas,omitempty"`
	HasConflicts  bool     `json:"has_conflicts"`
	ConflictFiles []string `json:"conflict_files"`
	ChangedFiles  []string `json:"changed_files"`
}

// RebaseStackResult summarizes the outcome of an explicit stack rebase onto trunk.
type RebaseStackResult struct {
	TrunkBranch  string              `json:"trunk_branch"`
	TrunkHeadSHA string              `json:"trunk_head_sha"`
	JJOpID       string              `json:"jj_op_id"`
	HasConflicts bool                `json:"has_conflicts"`
	Changes      []RebasedChangeInfo `json:"changes"`
}

func validateJJChangeIDArg(id string) (string, error) {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" || strings.HasPrefix(trimmed, "-") {
		return "", fmt.Errorf("%w: invalid jj change id %q", domain.ErrInvalidInput, id)
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum {
			return "", fmt.Errorf("%w: invalid character in jj change id %q", domain.ErrInvalidInput, id)
		}
	}
	return trimmed, nil
}

// RebaseStackOntoTrunk acquires the repository write lock, imports any fresh Git refs into jj,
// rebases the ordered change stack starting at orderedChangeIDs[0] onto trunkBranch (rolling back
// transactionally via jj op restore on unexpected failure), exports Git refs, and returns per-change
// commit/tree SHAs, changed file paths, and conflict status so HITL can preserve unchanged-tree
// approvals and mark outdated review comments.
func (s *Service) RebaseStackOntoTrunk(ctx context.Context, repoPath, trunkBranch string, orderedChangeIDs []string) (*RebaseStackResult, error) {
	if len(orderedChangeIDs) == 0 {
		return nil, fmt.Errorf("%w: orderedChangeIDs must not be empty", domain.ErrInvalidInput)
	}
	cleanChangeIDs := make([]string, 0, len(orderedChangeIDs))
	seen := make(map[string]struct{}, len(orderedChangeIDs))
	for _, rawID := range orderedChangeIDs {
		cid, err := validateJJChangeIDArg(rawID)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[cid]; !dup {
			seen[cid] = struct{}{}
			cleanChangeIDs = append(cleanChangeIDs, cid)
		}
	}

	target, err := s.resolveRepoTarget(repoPath)
	if err != nil {
		return nil, err
	}
	if !target.hasJJ {
		return nil, fmt.Errorf("%w: jj repository not initialized at %q", domain.ErrNotFound, repoPath)
	}

	if target.isManaged {
		lock, lErr := s.locks.AcquireWriteLock(ctx, target.repoID)
		if lErr != nil {
			return nil, lErr
		}
		defer lock.Unlock()
	}

	trunkBranch = strings.TrimSpace(trunkBranch)
	if trunkBranch == "" {
		if target.isManaged && s.store != nil {
			if repo, rErr := s.store.GetRepositoryByID(ctx, target.repoID); rErr == nil && repo != nil {
				trunkBranch = repo.DefaultBranch
			}
		}
		if trunkBranch == "" {
			trunkBranch = s.resolveDefaultBranchName(ctx, target.gitDir)
		}
	}
	if err := s.validateBranchName(ctx, trunkBranch); err != nil {
		return nil, err
	}

	if err := s.ensureRepoConfig(ctx, target.paths, trunkBranch); err != nil {
		return nil, err
	}

	preOpID, err := s.getCurrentJJOpID(ctx, target.paths)
	if err != nil {
		return nil, err
	}
	preRefs, err := s.gitShowRefsMap(ctx, target.gitDir)
	if err != nil {
		return nil, err
	}

	if err := writeTxJournal(target.paths.journalPath, txJournal{
		TxID:       domain.MustNewID(),
		TxKind:     "stack_rebase",
		RepoID:     target.repoID,
		PreJJOpID:  preOpID,
		PreGitRefs: preRefs,
	}); err != nil {
		return nil, err
	}

	rollback := func() {
		_ = s.opRestoreAndExport(context.Background(), target.paths, preOpID)
		_ = s.restoreGitRefs(context.Background(), target.gitDir, preRefs)
		_ = removeTxJournal(target.paths.journalPath)
	}

	// Ensure jj sees any commits pushed/merged into trunkBranch before rebasing.
	if _, err := s.runJJ(ctx, target.paths, "git", "import"); err != nil {
		rollback()
		return nil, fmt.Errorf("jjengine: jj git import before stack rebase: %w", err)
	}

	trunkSHA, hasTrunk, err := s.gitRevParseOptional(ctx, target.gitDir, "refs/heads/"+trunkBranch)
	if err != nil {
		rollback()
		return nil, err
	}
	if !hasTrunk || trunkSHA == "" {
		rollback()
		return nil, fmt.Errorf("%w: trunk branch %q not found", domain.ErrNotFound, trunkBranch)
	}

	bottomChangeID := cleanChangeIDs[0]
	if _, err := s.runJJ(ctx, target.paths, "rebase", "-s", bottomChangeID, "--onto", trunkSHA); err != nil {
		rollback()
		return nil, fmt.Errorf("jjengine: rebase stack from %s onto %s: %w", bottomChangeID, trunkBranch, err)
	}

	revset := strings.Join(cleanChangeIDs, " | ")
	rebasedCommits, err := s.jjLogCommits(ctx, target.paths, revset)
	if err != nil {
		rollback()
		return nil, fmt.Errorf("jjengine: inspect rebased stack changes: %w", err)
	}
	byChangeID := make(map[string]JJCommitInfo, len(rebasedCommits))
	for _, c := range rebasedCommits {
		// If a change became divergent, prefer the non-empty/first resolved entry only if unambiguous.
		if _, exists := byChangeID[c.ChangeID]; !exists {
			byChangeID[c.ChangeID] = c
		}
	}

	anyConflicts := false
	for _, cid := range cleanChangeIDs {
		info, ok := byChangeID[cid]
		if !ok {
			rollback()
			return nil, fmt.Errorf("%w: change %s not found after rebase", domain.ErrNotFound, cid)
		}
		if info.Conflict {
			anyConflicts = true
		}
	}

	// Export updated Git refs. When conflicts exist on a bookmarked commit, jj still writes commit
	// objects to repo.git and only warns/skips updating the conflicted bookmark.
	if _, expErr := s.runJJ(ctx, target.paths, "git", "export"); expErr != nil && !anyConflicts {
		rollback()
		return nil, fmt.Errorf("jjengine: jj git export after stack rebase: %w", expErr)
	}

	changesOut := make([]RebasedChangeInfo, 0, len(cleanChangeIDs))
	for _, cid := range cleanChangeIDs {
		info := byChangeID[cid]
		meta, err := s.readGitCommitMeta(ctx, target.gitDir, info.CommitID)
		if err != nil {
			rollback()
			return nil, fmt.Errorf("jjengine: read rebased commit %s (%s): %w", cid, info.CommitID, err)
		}
		stats, err := s.readCommitDiffStats(ctx, target.gitDir, info.CommitID)
		if err != nil {
			rollback()
			return nil, fmt.Errorf("jjengine: diff stats for rebased commit %s (%s): %w", cid, info.CommitID, err)
		}
		conflictFiles := []string{}
		if info.Conflict {
			conflictFiles, err = s.getConflictPaths(ctx, target.paths, info.CommitID)
			if err != nil {
				rollback()
				return nil, fmt.Errorf("jjengine: resolve --list for %s (%s): %w", cid, info.CommitID, err)
			}
		}
		parents := info.Parents
		if parents == nil {
			parents = []string{}
		}
		changesOut = append(changesOut, RebasedChangeInfo{
			JJChangeID:    cid,
			NewCommitSHA:  info.CommitID,
			NewTreeSHA:    meta.TreeSHA,
			ParentSHAs:    parents,
			HasConflicts:  info.Conflict,
			ConflictFiles: conflictFiles,
			ChangedFiles:  stats.TouchedPaths,
		})
	}

	newOpID, err := s.getCurrentJJOpID(ctx, target.paths)
	if err != nil {
		rollback()
		return nil, err
	}

	if target.isManaged && s.store != nil {
		if repo, rErr := s.store.GetRepositoryByID(ctx, target.repoID); rErr == nil && repo != nil {
			repo.JJLastOpID = &newOpID
			repo.UpdatedAt = domain.NowUTC()
			_ = s.store.UpdateRepository(ctx, repo)
		}
	}

	_ = removeTxJournal(target.paths.journalPath)
	return &RebaseStackResult{
		TrunkBranch:  trunkBranch,
		TrunkHeadSHA: trunkSHA,
		JJOpID:       newOpID,
		HasConflicts: anyConflicts,
		Changes:      changesOut,
	}, nil
}
