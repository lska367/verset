package jjengine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/verset-dev/verset/internal/auth"
	"github.com/verset-dev/verset/internal/domain"
)

// BeginPushLease acquires the per-repository write lock and opens a time-bounded lease
// bridging pre-receive/proc-receive validation and post-receive jj git import.
func (s *Service) BeginPushLease(ctx context.Context, req PushLeaseRequest) (*PushLease, error) {
	if err := validateRepoID(req.RepoID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.OperatorID) == "" {
		return nil, fmt.Errorf("%w: operator_id is required", domain.ErrInvalidInput)
	}
	if _, err := s.store.GetRepositoryByID(ctx, req.RepoID); err != nil {
		return nil, err
	}

	lock, err := s.locks.AcquireWriteLock(ctx, req.RepoID)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	lease := &PushLease{
		PushTxID:        domain.MustNewID(),
		RepoID:          req.RepoID,
		OperatorID:      req.OperatorID,
		AgentIdentityID: req.AgentIdentityID,
		TokenClaims:     req.TokenClaims,
		PushOptions:     cloneStringMap(req.PushOptions),
		QuarantineDir:   req.QuarantineDir,
		AlternateDirs:   req.AlternateDirs,
		ClientIP:        req.ClientIP,
		RequestID:       req.RequestID,
		AcquiredAt:      domain.FormatUTC(now),
		ExpiresAt:       domain.FormatUTC(now.Add(s.leaseTTL)),
	}
	s.locks.registerPushLease(lease, lock)
	return lease, nil
}

// AbortPushLease idempotently releases any write lock held by pushTxID.
func (s *Service) AbortPushLease(_ context.Context, pushTxID string) error {
	s.locks.releasePushLease(pushTxID)
	return nil
}

// ValidatePushObjects inspects incoming objects inside GIT_QUARANTINE_PATH during pre-receive/proc-receive,
// enforcing branch protection, agent scope/Plan Gate/taint rules, full commit-chain path_globs
// (anti-history-smuggling), and 120000 symlink escape prevention.
func (s *Service) ValidatePushObjects(ctx context.Context, lease *PushLease, updates []RefUpdate) error {
	if lease == nil {
		return fmt.Errorf("%w: nil push lease", domain.ErrInvalidInput)
	}
	if _, ok := s.locks.lookupPushLease(lease.PushTxID); !ok {
		return ErrPushLeaseNotFound
	}
	if len(updates) == 0 {
		return fmt.Errorf("%w: at least one ref update is required", domain.ErrInvalidInput)
	}

	paths, err := s.repoPaths(lease.RepoID)
	if err != nil {
		return err
	}
	repo, err := s.store.GetRepositoryByID(ctx, lease.RepoID)
	if err != nil {
		return err
	}
	policy, err := repo.Policy()
	if err != nil {
		return err
	}

	isAgent := lease.TokenClaims != nil && lease.TokenClaims.TokenKind == domain.TokenKindAgentCapability
	if isAgent {
		if err := s.validateAgentPushIdentity(ctx, lease, repo, policy); err != nil {
			return err
		}
	}

	qEnv := buildQuarantineGitEnv(paths.gitDir, lease.QuarantineDir, lease.AlternateDirs)
	existingRefs, err := s.gitShowRefsMap(ctx, paths.gitDir)
	if err != nil {
		return err
	}

	for _, upd := range updates {
		refKind, targetBranch, _, err := parsePushRef(upd.RefName, repo.DefaultBranch)
		if err != nil {
			s.recordPushSecurityDeny(ctx, lease, "vcs.push_ref_denied", map[string]any{
				"ref_name": upd.RefName,
				"reason":   err.Error(),
			})
			return err
		}

		if err := s.validateRefTarget(ctx, lease, repo, policy, existingRefs, refKind, targetBranch, upd); err != nil {
			return err
		}

		if upd.NewOID == "" || upd.NewOID == ZeroOID {
			continue
		}

		commits, err := s.collectQuarantineCommits(ctx, paths.gitDir, repo.DefaultBranch, qEnv, upd.OldOID, upd.NewOID, existingRefs)
		if err != nil {
			return err
		}
		if err := s.inspectCommitChain(ctx, paths.gitDir, qEnv, lease, policy, isAgent, commits); err != nil {
			return err
		}
	}

	return nil
}

func (s *Service) validateAgentPushIdentity(ctx context.Context, lease *PushLease, repo *domain.Repository, policy domain.RepoPolicy) error {
	claims := lease.TokenClaims
	if claims.RepoID != "" && claims.RepoID != repo.ID {
		s.recordPushSecurityDeny(ctx, lease, "vcs.push_cross_repo_denied", map[string]any{
			"token_repo_id": claims.RepoID,
			"repo_id":       repo.ID,
		})
		return fmt.Errorf("%w: token scoped to repo %s, got %s", domain.ErrForbidden, claims.RepoID, repo.ID)
	}
	if !claims.HasScope(domain.ScopeWriteChanges) {
		s.recordPushSecurityDeny(ctx, lease, "vcs.push_scope_denied", map[string]any{
			"required_scope": domain.ScopeWriteChanges,
		})
		return fmt.Errorf("%w: token missing write:changes scope", domain.ErrForbidden)
	}
	if claims.IsTainted() && policy.RequireHITLUntaintBeforeWrite {
		s.recordPushSecurityDeny(ctx, lease, "vcs.push_tainted_blocked", map[string]any{
			"taint_state": claims.TaintState,
		})
		return fmt.Errorf("%w: repository requires human untaint before tainted agent writes", domain.ErrTaintedForbidden)
	}
	if policy.RequirePlanGate {
		if claims.IntentID == nil || strings.TrimSpace(*claims.IntentID) == "" {
			s.recordPushSecurityDeny(ctx, lease, "vcs.push_plan_gate_denied", map[string]any{
				"reason": "missing intent_id on token while require_plan_gate=true",
			})
			return fmt.Errorf("%w: approved intent_id required by repository plan gate", domain.ErrForbidden)
		}
		intent, err := s.store.GetIntentByID(ctx, *claims.IntentID)
		if err != nil {
			return err
		}
		if intent.RepoID != repo.ID {
			return fmt.Errorf("%w: intent %s does not belong to repo %s", domain.ErrForbidden, intent.ID, repo.ID)
		}
		if intent.Status != domain.IntentPlanApproved && intent.Status != domain.IntentInProgress {
			s.recordPushSecurityDeny(ctx, lease, "vcs.push_plan_gate_denied", map[string]any{
				"intent_id":     intent.ID,
				"intent_status": intent.Status,
			})
			return fmt.Errorf("%w: intent %s status is %s; plan_approved or in_progress required", domain.ErrForbidden, intent.ID, intent.Status)
		}
	}
	return nil
}

type pushRefKind string

const (
	pushRefBranch pushRefKind = "branch"
	pushRefAGit   pushRefKind = "agit"
	pushRefTag    pushRefKind = "tag"
)

func parsePushRef(refName, defaultBranch string) (kind pushRefKind, branchOrTarget, topic string, err error) {
	switch {
	case strings.HasPrefix(refName, "refs/for/"):
		rest := strings.TrimPrefix(refName, "refs/for/")
		if rest == "" {
			return "", "", "", fmt.Errorf("%w: empty AGit target in %q", domain.ErrInvalidInput, refName)
		}
		parts := strings.SplitN(rest, "/", 2)
		target := parts[0]
		if len(parts) == 2 {
			topic = parts[1]
		}
		if target == "" {
			return "", "", "", fmt.Errorf("%w: invalid AGit ref %q", domain.ErrInvalidInput, refName)
		}
		return pushRefAGit, target, topic, nil
	case strings.HasPrefix(refName, "refs/heads/"):
		branch := strings.TrimPrefix(refName, "refs/heads/")
		if branch == "" {
			return "", "", "", fmt.Errorf("%w: empty branch ref %q", domain.ErrInvalidInput, refName)
		}
		return pushRefBranch, branch, "", nil
	case strings.HasPrefix(refName, "refs/tags/"):
		tag := strings.TrimPrefix(refName, "refs/tags/")
		if tag == "" {
			return "", "", "", fmt.Errorf("%w: empty tag ref %q", domain.ErrInvalidInput, refName)
		}
		return pushRefTag, tag, "", nil
	default:
		return "", "", "", fmt.Errorf("%w: ref namespace %q is reserved and cannot be pushed directly", ErrBranchProtected, refName)
	}
}

func (s *Service) validateRefTarget(
	ctx context.Context,
	lease *PushLease,
	repo *domain.Repository,
	policy domain.RepoPolicy,
	existingRefs map[string]string,
	kind pushRefKind,
	target string,
	upd RefUpdate,
) error {
	isAgent := lease.TokenClaims != nil && lease.TokenClaims.TokenKind == domain.TokenKindAgentCapability

	if kind == pushRefAGit {
		if err := s.validateBranchName(ctx, target); err != nil {
			return err
		}
		if _, exists := existingRefs["refs/heads/"+target]; !exists && target != repo.DefaultBranch {
			return fmt.Errorf("%w: AGit target branch %q does not exist", domain.ErrNotFound, target)
		}
		if isAgent && len(lease.TokenClaims.AllowedBranches) > 0 && !branchInAllowlist(target, lease.TokenClaims.AllowedBranches) {
			s.recordPushSecurityDeny(ctx, lease, "vcs.push_branch_denied", map[string]any{
				"ref_name": upd.RefName,
				"target":   target,
			})
			return fmt.Errorf("%w: target branch %q not in token allowed_branches", ErrBranchProtected, target)
		}
		return nil
	}

	if kind == pushRefTag {
		if isAgent {
			s.recordPushSecurityDeny(ctx, lease, "vcs.push_tag_denied", map[string]any{"ref_name": upd.RefName})
			return fmt.Errorf("%w: agent capability tokens cannot push tags (%s)", ErrBranchProtected, upd.RefName)
		}
		return nil
	}

	// Standard branch push (`refs/heads/<target>`).
	isProtected := target == repo.DefaultBranch || slices.Contains(policy.ProtectedBranches, target)
	if upd.NewOID == ZeroOID && isProtected {
		s.recordPushSecurityDeny(ctx, lease, "vcs.delete_protected_branch_denied", map[string]any{"ref_name": upd.RefName})
		return fmt.Errorf("%w: cannot delete protected branch %q", ErrBranchProtected, target)
	}
	if isAgent {
		if isProtected {
			s.recordPushSecurityDeny(ctx, lease, "vcs.push_protected_branch_denied", map[string]any{
				"ref_name": upd.RefName,
				"branch":   target,
			})
			return fmt.Errorf("%w: agent tokens cannot push directly to protected branch %q; use a feature branch or refs/for/%s/<topic>", ErrBranchProtected, target, target)
		}
		if len(lease.TokenClaims.AllowedBranches) > 0 && !branchInAllowlist(target, lease.TokenClaims.AllowedBranches) {
			s.recordPushSecurityDeny(ctx, lease, "vcs.push_branch_denied", map[string]any{
				"ref_name": upd.RefName,
				"branch":   target,
			})
			return fmt.Errorf("%w: branch %q is outside token allowed_branches", ErrBranchProtected, target)
		}
	}
	return nil
}

func branchInAllowlist(branch string, allowed []string) bool {
	return slices.Contains(allowed, branch) || slices.Contains(allowed, "refs/heads/"+branch)
}

func buildQuarantineGitEnv(gitDir, quarantineDir, alternateDirs string) []string {
	env := append(filteredBaseEnv("GIT_DIR", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_TERMINAL_PROMPT", "LC_ALL"),
		"GIT_TERMINAL_PROMPT=0",
		"LC_ALL=C",
		"GIT_DIR="+gitDir,
	)
	if strings.TrimSpace(quarantineDir) != "" {
		env = append(env, "GIT_OBJECT_DIRECTORY="+quarantineDir)
		alt := strings.TrimSpace(alternateDirs)
		if alt == "" {
			alt = filepath.Join(gitDir, "objects")
		}
		env = append(env, "GIT_ALTERNATE_OBJECT_DIRECTORIES="+alt)
	}
	return env
}

func (s *Service) runGitWithEnv(ctx context.Context, env []string, args ...string) ([]byte, error) {
	cctx, cancel := s.withCmdTimeout(ctx)
	defer cancel()
	cmd := exec.CommandContext(cctx, s.gitBin, args...)
	cmd.Env = env
	var stdout, stderr limitedBuffer
	stdout.limit = maxCmdOutputBytes
	stderr.limit = 4 * 1024 * 1024
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git %s failed: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.buf.Bytes(), nil
}

func (s *Service) collectQuarantineCommits(ctx context.Context, gitDir, defaultBranch string, qEnv []string, oldOID, newOID string, existingRefs map[string]string) ([]string, error) {
	seen := make(map[string]struct{})
	var commits []string

	// 1. Collect all newly introduced commits not reachable from any existing ref in repo.git.
	argsNew := []string{"rev-list", newOID}
	if len(existingRefs) > 0 {
		argsNew = append(argsNew, "--not", "--all")
	}
	outNew, err := s.runGitWithEnv(ctx, qEnv, argsNew...)
	if err != nil {
		return nil, fmt.Errorf("jjengine: rev-list quarantined commits: %w", err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(outNew)), "\n") {
		sha := strings.TrimSpace(line)
		if sha != "" {
			if _, ok := seen[sha]; !ok {
				seen[sha] = struct{}{}
				commits = append(commits, sha)
			}
		}
	}

	// 2. If updating an existing ref, also inspect OldOID..NewOID in case commits moved between branches.
	if oldOID != "" && oldOID != ZeroOID {
		outRange, err := s.runGitWithEnv(ctx, qEnv, "rev-list", oldOID+".."+newOID)
		if err == nil {
			for _, line := range strings.Split(strings.TrimSpace(string(outRange)), "\n") {
				sha := strings.TrimSpace(line)
				if sha != "" {
					if _, ok := seen[sha]; !ok {
						seen[sha] = struct{}{}
						commits = append(commits, sha)
					}
				}
			}
		}
	}

	// 3. For new branches/AGit pushes, also check all commits not yet on default_branch
	// so commits cherry-picked from another unmerged branch cannot bypass path_globs.
	if oldOID == "" || oldOID == ZeroOID {
		argsTrunk := []string{"rev-list", newOID}
		if _, hasTrunk := existingRefs["refs/heads/"+defaultBranch]; hasTrunk {
			argsTrunk = append(argsTrunk, "--not", "refs/heads/"+defaultBranch)
		}
		outTrunk, err := s.runGitWithEnv(ctx, qEnv, argsTrunk...)
		if err == nil {
			for _, line := range strings.Split(strings.TrimSpace(string(outTrunk)), "\n") {
				sha := strings.TrimSpace(line)
				if sha != "" {
					if _, ok := seen[sha]; !ok {
						seen[sha] = struct{}{}
						commits = append(commits, sha)
					}
				}
			}
		}
	}

	_ = gitDir
	return commits, nil
}

type rawDiffEntry struct {
	OldMode   string
	NewMode   string
	OldBlob   string
	NewBlob   string
	Status    string
	SrcPath   string
	DstPath   string
}

func (s *Service) inspectCommitChain(ctx context.Context, gitDir string, qEnv []string, lease *PushLease, policy domain.RepoPolicy, isAgent bool, commits []string) error {
	var pathOpts auth.PathCheckOptions
	if isAgent {
		pathOpts = auth.PathCheckOptions{
			WritePathGlobs:      lease.TokenClaims.PathGlobs,
			DenyPathGlobs:       lease.TokenClaims.DenyPathGlobs,
			ExtraProtectedGlobs: policy.SensitivePathGlobs,
			TaintState:          lease.TokenClaims.TaintState,
			AllowCleanAgentsMD:  policy.AllowCleanAgentsMDEdit,
		}
	}

	for _, commitSHA := range commits {
		out, err := s.runGitWithEnv(ctx, qEnv, "diff-tree", "--no-commit-id", "--raw", "-r", "--first-parent", "--root", "-z", commitSHA)
		if err != nil {
			return fmt.Errorf("jjengine: inspect commit %s: %w", commitSHA, err)
		}
		entries, err := parseRawDiffTreeZ(out)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := s.validateRawDiffEntry(ctx, qEnv, lease, isAgent, pathOpts, commitSHA, entry); err != nil {
				return err
			}
		}
	}
	_ = gitDir
	return nil
}

func parseRawDiffTreeZ(raw []byte) ([]rawDiffEntry, error) {
	parts := bytes.Split(raw, []byte{0})
	var entries []rawDiffEntry
	for i := 0; i < len(parts); i++ {
		metaBytes := parts[i]
		if len(metaBytes) == 0 {
			continue
		}
		if metaBytes[0] != ':' {
			continue
		}
		fields := strings.Fields(string(metaBytes[1:]))
		if len(fields) < 5 {
			return nil, fmt.Errorf("jjengine: unexpected git diff-tree --raw header %q", string(metaBytes))
		}
		status := fields[4]
		entry := rawDiffEntry{
			OldMode: fields[0],
			NewMode: fields[1],
			OldBlob: fields[2],
			NewBlob: fields[3],
			Status:  status,
		}
		if strings.HasPrefix(status, "R") || strings.HasPrefix(status, "C") {
			if i+2 >= len(parts) {
				return nil, fmt.Errorf("jjengine: truncated rename record in git diff-tree")
			}
			entry.SrcPath = string(parts[i+1])
			entry.DstPath = string(parts[i+2])
			i += 2
		} else {
			if i+1 >= len(parts) {
				return nil, fmt.Errorf("jjengine: truncated path record in git diff-tree")
			}
			entry.DstPath = string(parts[i+1])
			i++
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func (s *Service) validateRawDiffEntry(
	ctx context.Context,
	qEnv []string,
	lease *PushLease,
	isAgent bool,
	pathOpts auth.PathCheckOptions,
	commitSHA string,
	entry rawDiffEntry,
) error {
	checkPaths := []string{entry.DstPath}
	if entry.SrcPath != "" {
		checkPaths = append([]string{entry.SrcPath}, checkPaths...)
	}

	for _, rawPath := range checkPaths {
		if _, err := auth.NormalizeRepoPath(rawPath); err != nil {
			s.recordPushSecurityDeny(ctx, lease, "vcs.push_invalid_path", map[string]any{
				"commit_sha": commitSHA,
				"path":       rawPath,
				"reason":     err.Error(),
			})
			return err
		}
		if isAgent {
			if _, err := auth.ValidateWritePath(rawPath, pathOpts); err != nil {
				s.recordPushSecurityDeny(ctx, lease, "vcs.push_path_scope_denied", map[string]any{
					"commit_sha": commitSHA,
					"path":       rawPath,
					"reason":     err.Error(),
				})
				return err
			}
		}
	}

	// Reject any 120000 symlink whose target is absolute or resolves outside the repository root.
	if entry.NewMode == "120000" && !strings.HasPrefix(entry.Status, "D") {
		targetBytes, err := s.runGitWithEnv(ctx, qEnv, "cat-file", "blob", entry.NewBlob)
		if err != nil {
			return fmt.Errorf("jjengine: read symlink blob %s: %w", entry.NewBlob, err)
		}
		if err := validateRepoSymlinkTarget(entry.DstPath, string(targetBytes)); err != nil {
			s.recordPushSecurityDeny(ctx, lease, "vcs.symlink_escape_denied", map[string]any{
				"commit_sha":     commitSHA,
				"symlink_path":   entry.DstPath,
				"symlink_target": string(targetBytes),
			})
			return err
		}
	}
	return nil
}

func validateRepoSymlinkTarget(linkRelPath, rawTarget string) error {
	if rawTarget == "" || strings.ContainsRune(rawTarget, 0) {
		return fmt.Errorf("%w: empty or NUL symlink target on %q", ErrSymlinkEscape, linkRelPath)
	}
	if strings.ContainsRune(rawTarget, '\\') {
		return fmt.Errorf("%w: backslash in symlink target %q on %q", ErrSymlinkEscape, rawTarget, linkRelPath)
	}
	if strings.HasPrefix(rawTarget, "/") {
		return fmt.Errorf("%w: absolute symlink target %q on %q", ErrSymlinkEscape, rawTarget, linkRelPath)
	}
	linkDir := path.Dir(linkRelPath)
	resolved := path.Clean(path.Join(linkDir, rawTarget))
	if resolved == ".." || strings.HasPrefix(resolved, "../") || strings.HasPrefix(resolved, "/") {
		return fmt.Errorf("%w: symlink %q -> %q escapes repository root (%q)", ErrSymlinkEscape, linkRelPath, rawTarget, resolved)
	}
	return nil
}

func (s *Service) recordPushSecurityDeny(ctx context.Context, lease *PushLease, eventType string, meta map[string]any) {
	var tokenID *string
	if lease.TokenClaims != nil && lease.TokenClaims.TokenID != "" {
		id := lease.TokenClaims.TokenID
		tokenID = &id
	}
	s.appendAuditEvent(ctx, s.store, domain.AuditEvent{
		RepoID:            &lease.RepoID,
		ActorUserID:       &lease.OperatorID,
		ActorAgentID:      lease.AgentIdentityID,
		CapabilityTokenID: tokenID,
		EventType:         eventType,
		Severity:          domain.AuditSeveritySecurityBlock,
		ResourceType:      "repository",
		ResourceID:        &lease.RepoID,
		Outcome:           domain.AuditOutcomeDenied,
		ClientIP:          lease.ClientIP,
		RequestID:         lease.RequestID,
		MetadataJSON:      marshalAuditMeta(meta),
	})
}

// CommitPushLease finalizes a validated Git push inside the active RepoWriteLock lease:
// records tx_journal.json, imports into jj, maps commits into ChangeStack/Change/ChangeRevision,
// pins anti-GC keep refs, and commits to SQLite (or compensates via jj op restore on failure).
func (s *Service) CommitPushLease(ctx context.Context, lease *PushLease, updates []RefUpdate) (*ImportResult, error) {
	if lease == nil {
		return nil, fmt.Errorf("%w: nil push lease", domain.ErrInvalidInput)
	}
	if _, ok := s.locks.lookupPushLease(lease.PushTxID); !ok {
		return nil, ErrPushLeaseNotFound
	}
	defer s.locks.releasePushLease(lease.PushTxID)

	if len(updates) == 0 {
		return nil, fmt.Errorf("%w: at least one ref update is required", domain.ErrInvalidInput)
	}

	paths, err := s.repoPaths(lease.RepoID)
	if err != nil {
		return nil, err
	}
	repo, err := s.store.GetRepositoryByID(ctx, lease.RepoID)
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

	if err := writeTxJournal(paths.journalPath, txJournal{
		TxID:       lease.PushTxID,
		TxKind:     "git_push",
		RepoID:     lease.RepoID,
		PreJJOpID:  preOpID,
		PreGitRefs: preRefs,
	}); err != nil {
		return nil, err
	}

	res, err := s.importPushLocked(ctx, paths, repo, lease, updates)
	if err != nil {
		_ = s.opRestoreAndExport(context.Background(), paths, preOpID)
		_ = s.restoreGitRefs(context.Background(), paths.gitDir, preRefs)
		_ = removeTxJournal(paths.journalPath)
		return nil, err
	}

	_ = removeTxJournal(paths.journalPath)
	for _, st := range res.Stacks {
		if len(st.Changes) > 0 {
			last := st.Changes[len(st.Changes)-1]
			s.notifyPostMutation(repo.ID, st.SourceRef, last.CurrentCommitSHA, last.CurrentTreeSHA)
		}
	}
	if repo.HeadCommitSHA != nil && *repo.HeadCommitSHA != "" {
		if meta, mErr := s.readGitCommitMeta(ctx, paths.gitDir, *repo.HeadCommitSHA); mErr == nil {
			s.notifyPostMutation(repo.ID, "refs/heads/"+repo.DefaultBranch, *repo.HeadCommitSHA, meta.TreeSHA)
		}
	}
	return res, nil
}

func (s *Service) importPushLocked(ctx context.Context, paths repoLayout, repo *domain.Repository, lease *PushLease, updates []RefUpdate) (*ImportResult, error) {
	// Stage AGit refs temporarily under refs/heads/_verset_import_<tx>_<i> so `jj git import`
	// indexes their commits and assigns native Change IDs without leaving refs/heads/* pollution.
	var tempAGitBranches []string
	cleanupTempRefs := func() {
		for _, tmpBranch := range tempAGitBranches {
			_, _ = s.runJJ(ctx, paths, "bookmark", "forget", tmpBranch)
			_ = s.gitDeleteRef(ctx, paths.gitDir, "refs/heads/"+tmpBranch)
		}
	}

	for i, upd := range updates {
		if strings.HasPrefix(upd.RefName, "refs/for/") && upd.NewOID != "" && upd.NewOID != ZeroOID {
			tmpBranch := fmt.Sprintf("_verset_import_%s_%d", strings.ReplaceAll(lease.PushTxID, "-", ""), i)
			if err := s.gitUpdateRef(ctx, paths.gitDir, "refs/heads/"+tmpBranch, upd.NewOID); err != nil {
				cleanupTempRefs()
				return nil, err
			}
			tempAGitBranches = append(tempAGitBranches, tmpBranch)
		}
	}

	if _, err := s.runJJ(ctx, paths, "git", "import"); err != nil {
		cleanupTempRefs()
		return nil, fmt.Errorf("jjengine: jj git import: %w", err)
	}
	cleanupTempRefs()

	newOpID, err := s.getCurrentJJOpID(ctx, paths)
	if err != nil {
		return nil, err
	}

	var importedStacks []ImportedStack
	var createdKeepRefs []struct{ revID, sha string }
	now := domain.NowUTC()
	var newHeadSHA *string

	for _, upd := range updates {
		kind, targetOrBranch, topicFromRef, err := parsePushRef(upd.RefName, repo.DefaultBranch)
		if err != nil {
			return nil, err
		}
		if upd.NewOID == "" || upd.NewOID == ZeroOID {
			// Branch/tag deletion: handled cleanly without creating a ChangeStack.
			continue
		}
		if kind == pushRefTag {
			continue
		}
		if kind == pushRefBranch && targetOrBranch == repo.DefaultBranch {
			sha := upd.NewOID
			newHeadSHA = &sha
			continue
		}

		// Map branch or AGit push to a ChangeStack + ordered Changes + ChangeRevisions.
		var targetBranch, sourceRef string
		var stackSourceKind domain.StackSourceKind
		var changeSource domain.ChangeSource
		if kind == pushRefAGit {
			targetBranch = targetOrBranch
			topic := strings.TrimSpace(topicFromRef)
			if topic == "" {
				topic = strings.TrimSpace(lease.PushOptions["topic"])
			}
			if topic == "" {
				topic = upd.NewOID[:min(12, len(upd.NewOID))]
			}
			sourceRef = fmt.Sprintf("refs/for/%s/%s", targetBranch, topic)
			stackSourceKind = domain.StackSourceAGit
			changeSource = domain.ChangeSourceAGit
		} else {
			targetBranch = repo.DefaultBranch
			sourceRef = upd.RefName
			stackSourceKind = domain.StackSourceGitPush
			changeSource = domain.ChangeSourceGitPush
		}

		baseCommitSHA, commits, err := s.loadStackCommitsForTip(ctx, paths, targetBranch, upd.NewOID)
		if err != nil {
			return nil, err
		}
		if len(commits) == 0 {
			continue
		}

		// Collect git metadata & stats for every commit before entering the short SQLite write tx.
		type enrichedCommit struct {
			jjInfo JJCommitInfo
			meta   *gitCommitMeta
			stats  commitDiffStats
			title  string
			body   string
			cPaths []string
		}
		enriched := make([]enrichedCommit, 0, len(commits))
		allJJHeader := true
		for _, c := range commits {
			meta, err := s.readGitCommitMeta(ctx, paths.gitDir, c.CommitID)
			if err != nil {
				return nil, err
			}
			if meta.ChangeIDHdr == "" {
				allJJHeader = false
			}
			stats, err := s.readCommitDiffStats(ctx, paths.gitDir, c.CommitID)
			if err != nil {
				return nil, err
			}
			var cPaths []string
			if c.Conflict {
				cPaths, err = s.getConflictPaths(ctx, paths, c.CommitID)
				if err != nil {
					return nil, err
				}
			} else {
				cPaths = []string{}
			}
			title, body := splitCommitTitleAndBody(meta.Message)
			enriched = append(enriched, enrichedCommit{
				jjInfo: c,
				meta:   meta,
				stats:  stats,
				title:  title,
				body:   body,
				cPaths: cPaths,
			})
		}
		if kind == pushRefBranch && allJJHeader {
			stackSourceKind = domain.StackSourceJJSync
			changeSource = domain.ChangeSourceJJSync
		}

		var intentID *string
		if lease.TokenClaims != nil && lease.TokenClaims.IntentID != nil {
			intentID = lease.TokenClaims.IntentID
		} else if optIntent := strings.TrimSpace(lease.PushOptions["intent"]); optIntent != "" && domain.ValidateUUIDv7(optIntent) {
			intentID = &optIntent
		}

		taintedOrigin := lease.TokenClaims != nil && lease.TokenClaims.IsTainted()

		var outStack *domain.ChangeStack
		var outChanges []domain.Change
		var outRevisions []domain.ChangeRevision

		err = s.store.WithTx(ctx, func(tx domain.Store) error {
			existingStack, err := tx.GetOpenStackBySourceRef(ctx, repo.ID, sourceRef)
			if err != nil && !errors.Is(err, domain.ErrNotFound) {
				return err
			}

			var existingChanges []domain.Change
			isNewStack := existingStack == nil
			if isNewStack {
				stackTitle := strings.TrimSpace(lease.PushOptions["title"])
				if stackTitle == "" {
					stackTitle = enriched[0].title
				}
				existingStack = &domain.ChangeStack{
					ID:              domain.MustNewID(),
					RepoID:          repo.ID,
					IntentID:        intentID,
					Title:           stackTitle,
					Description:     "",
					TargetBranch:    targetBranch,
					BaseCommitSHA:   baseCommitSHA,
					Status:          domain.StackOpen,
					SourceKind:      stackSourceKind,
					SourceRef:       &sourceRef,
					OperatorID:      lease.OperatorID,
					AgentIdentityID: lease.AgentIdentityID,
					IsSelected:      true,
					CreatedAt:       now,
					UpdatedAt:       now,
				}
				if err := tx.CreateStack(ctx, existingStack); err != nil {
					return err
				}
			} else {
				existingChanges, err = tx.ListChangesByStack(ctx, existingStack.ID)
				if err != nil {
					return err
				}
				existingStack.BaseCommitSHA = baseCommitSHA
				existingStack.SourceKind = stackSourceKind
				existingStack.UpdatedAt = now
				if t := strings.TrimSpace(lease.PushOptions["title"]); t != "" {
					existingStack.Title = t
				}
			}

			// Match incoming commits against existing stack Changes using 3-tier stable jj_change_id preservation:
			// 1. Native jj change-id header / imported jj_change_id
			// 2. Commit trailer Change-Id: (stored in revision provenance_json)
			// 3. Normalized title or slot position heuristic inside the same open ChangeStack
			existingByJJ := make(map[string]domain.Change, len(existingChanges))
			existingTrailerMap := make(map[string]domain.Change)
			matchedIDs := make(map[string]bool)

			for _, ec := range existingChanges {
				existingByJJ[ec.JJChangeID] = ec
				if ec.CurrentRevisionID != nil {
					if rev, rErr := tx.GetChangeRevisionByID(ctx, *ec.CurrentRevisionID); rErr == nil {
						if tr := extractProvenanceTrailer(rev.ProvenanceJSON); tr != "" {
							existingTrailerMap[tr] = ec
						}
					}
				}
			}

			var prevChangeID *string
			for idx, item := range enriched {
				var matched *domain.Change

				// Tier 1: Imported jj_change_id match in this stack (or repo).
				if ec, ok := existingByJJ[item.jjInfo.ChangeID]; ok && !matchedIDs[ec.ID] {
					copyEC := ec
					matched = &copyEC
				}
				// Tier 2: Commit message Change-Id trailer match.
				if matched == nil && item.meta.ChangeIDTrail != "" {
					if ec, ok := existingByJJ[item.meta.ChangeIDTrail]; ok && !matchedIDs[ec.ID] {
						copyEC := ec
						matched = &copyEC
					} else if ec, ok := existingTrailerMap[item.meta.ChangeIDTrail]; ok && !matchedIDs[ec.ID] {
						copyEC := ec
						matched = &copyEC
					}
				}
				// Tier 3a: Exact normalized title match among unmatched slots.
				if matched == nil {
					for _, ec := range existingChanges {
						if !matchedIDs[ec.ID] && strings.EqualFold(strings.TrimSpace(ec.Title), strings.TrimSpace(item.title)) {
							copyEC := ec
							matched = &copyEC
							break
						}
					}
				}
				// Tier 3b: Positional slot heuristic for `git commit --amend` changing both code & title.
				if matched == nil && idx < len(existingChanges) && !matchedIDs[existingChanges[idx].ID] {
					copyEC := existingChanges[idx]
					matched = &copyEC
				}

				conflictState := domain.ConflictClean
				if item.jjInfo.Conflict {
					conflictState = domain.ConflictConflicted
				}

				provJSON := buildRevisionProvenanceJSON(item.meta.ChangeIDTrail, item.meta.ChangeIDHdr)

				if matched != nil {
					matchedIDs[matched.ID] = true
					matched.ParentChangeID = prevChangeID
					matched.Position = idx + 1
					matched.Title = item.title
					matched.Description = item.body
					matched.ConflictState = conflictState
					matched.ConflictPaths = item.cPaths
					matched.Additions = item.stats.Additions
					matched.Deletions = item.stats.Deletions
					matched.FilesChanged = item.stats.FilesChanged
					matched.UpdatedAt = now

					if matched.CurrentCommitSHA != item.jjInfo.CommitID {
						revID := domain.MustNewID()
						rev := domain.ChangeRevision{
							ID:               revID,
							RepoID:           repo.ID,
							ChangeID:         matched.ID,
							RevisionNo:       matched.CurrentRevisionNo + 1,
							CommitSHA:        item.jjInfo.CommitID,
							TreeSHA:          item.meta.TreeSHA,
							ParentCommitSHAs: item.jjInfo.Parents,
							JJOpID:           &newOpID,
							OperatorID:       lease.OperatorID,
							AgentIdentityID:  lease.AgentIdentityID,
							ChangeSource:     changeSource,
							ConflictState:    conflictState,
							TaintedOrigin:    taintedOrigin,
							CommitMessage:    item.meta.Message,
							TouchedPaths:     item.stats.TouchedPaths,
							ProvenanceJSON:   provJSON,
							CreatedAt:        now,
						}
						if err := tx.CreateChangeRevision(ctx, &rev); err != nil {
							return err
						}
						createdKeepRefs = append(createdKeepRefs, struct{ revID, sha string }{revID, item.jjInfo.CommitID})
						outRevisions = append(outRevisions, rev)

						if matched.CurrentTreeSHA != item.meta.TreeSHA {
							matched.ReviewState = domain.ReviewPending
							matched.LatestVerificationStatus = domain.VerificationPending
						}
						matched.CurrentRevisionID = &revID
						matched.CurrentRevisionNo = rev.RevisionNo
						matched.CurrentCommitSHA = item.jjInfo.CommitID
						matched.CurrentTreeSHA = item.meta.TreeSHA
						if taintedOrigin {
							matched.TaintedOrigin = true
						}
					}

					if err := tx.UpdateChange(ctx, matched); err != nil {
						return err
					}
					outChanges = append(outChanges, *matched)
					idCopy := matched.ID
					prevChangeID = &idCopy
					continue
				}

				// Allocate a new Change; ensure unique valid 32-char jj_change_id in this repo.
				jjChangeID := item.jjInfo.ChangeID
				if existingRepoChange, gErr := tx.GetChangeByJJID(ctx, repo.ID, jjChangeID); gErr == nil && existingRepoChange != nil {
					// Already bound to another stack in the same repo; generate a deterministic non-colliding reverse-hex ID.
					jjChangeID = deriveFreshJJChangeID(item.jjInfo.CommitID, idx)
				}

				changeID := domain.MustNewID()
				revID := domain.MustNewID()
				newChange := domain.Change{
					ID:                       changeID,
					RepoID:                   repo.ID,
					StackID:                  existingStack.ID,
					JJChangeID:               jjChangeID,
					ParentChangeID:           prevChangeID,
					Position:                 idx + 1,
					Title:                    item.title,
					Description:              item.body,
					CurrentRevisionNo:        1,
					CurrentCommitSHA:         item.jjInfo.CommitID,
					CurrentTreeSHA:           item.meta.TreeSHA,
					ConflictState:            conflictState,
					ConflictPaths:            item.cPaths,
					ReviewState:              domain.ReviewPending,
					LatestVerificationStatus: domain.VerificationPending,
					OperatorID:               lease.OperatorID,
					AgentIdentityID:          lease.AgentIdentityID,
					TaintedOrigin:            taintedOrigin,
					Additions:                item.stats.Additions,
					Deletions:                item.stats.Deletions,
					FilesChanged:             item.stats.FilesChanged,
					CreatedAt:                now,
					UpdatedAt:                now,
				}
				if err := tx.CreateChange(ctx, &newChange); err != nil {
					return err
				}

				rev := domain.ChangeRevision{
					ID:               revID,
					RepoID:           repo.ID,
					ChangeID:         changeID,
					RevisionNo:       1,
					CommitSHA:        item.jjInfo.CommitID,
					TreeSHA:          item.meta.TreeSHA,
					ParentCommitSHAs: item.jjInfo.Parents,
					JJOpID:           &newOpID,
					OperatorID:       lease.OperatorID,
					AgentIdentityID:  lease.AgentIdentityID,
					ChangeSource:     changeSource,
					ConflictState:    conflictState,
					TaintedOrigin:    taintedOrigin,
					CommitMessage:    item.meta.Message,
					TouchedPaths:     item.stats.TouchedPaths,
					ProvenanceJSON:   provJSON,
					CreatedAt:        now,
				}
				if err := tx.CreateChangeRevision(ctx, &rev); err != nil {
					return err
				}
				newChange.CurrentRevisionID = &revID
				if err := tx.UpdateChange(ctx, &newChange); err != nil {
					return err
				}
				createdKeepRefs = append(createdKeepRefs, struct{ revID, sha string }{revID, item.jjInfo.CommitID})
				outChanges = append(outChanges, newChange)
				outRevisions = append(outRevisions, rev)
				prevChangeID = &changeID
			}

			if len(outChanges) > 0 {
				lastJJ := outChanges[len(outChanges)-1].JJChangeID
				existingStack.HeadJJChangeID = &lastJJ
			}

			// If a force-push shrunk/squashed commits out of this stack, move unmatched changes
			// into a closed archival stack so EvaluateMergeGate only evaluates active stack commits.
			var droppedChanges []domain.Change
			for _, ec := range existingChanges {
				if !matchedIDs[ec.ID] {
					droppedChanges = append(droppedChanges, ec)
				}
			}
			if len(droppedChanges) > 0 {
				closedAt := now
				archiveStack := &domain.ChangeStack{
					ID:              domain.MustNewID(),
					RepoID:          repo.ID,
					IntentID:        existingStack.IntentID,
					Title:           "[superseded] " + existingStack.Title,
					Description:     "Archived changes superseded by force-push rewrite",
					TargetBranch:    existingStack.TargetBranch,
					BaseCommitSHA:   existingStack.BaseCommitSHA,
					Status:          domain.StackClosed,
					SourceKind:      existingStack.SourceKind,
					OperatorID:      existingStack.OperatorID,
					AgentIdentityID: existingStack.AgentIdentityID,
					IsSelected:      false,
					ClosedAt:        &closedAt,
					CreatedAt:       now,
					UpdatedAt:       now,
				}
				if err := tx.CreateStack(ctx, archiveStack); err != nil {
					return err
				}
				var prevDropID *string
				for dropIdx, dc := range droppedChanges {
					dc.StackID = archiveStack.ID
					dc.ParentChangeID = prevDropID
					dc.Position = dropIdx + 1
					dc.UpdatedAt = now
					if err := tx.UpdateChange(ctx, &dc); err != nil {
						return err
					}
					idCopy := dc.ID
					prevDropID = &idCopy
				}
			}

			if err := tx.UpdateStack(ctx, existingStack); err != nil {
				return err
			}
			if err := s.transitionIntentInProgressTx(ctx, tx, existingStack.IntentID, now); err != nil {
				return err
			}
			outStack = existingStack

			var tokID *string
			if lease.TokenClaims != nil && lease.TokenClaims.TokenID != "" {
				id := lease.TokenClaims.TokenID
				tokID = &id
			}
			s.appendAuditEvent(ctx, tx, domain.AuditEvent{
				RepoID:            &repo.ID,
				ActorUserID:       &lease.OperatorID,
				ActorAgentID:      lease.AgentIdentityID,
				CapabilityTokenID: tokID,
				EventType:         "vcs.push_imported",
				Severity:          domain.AuditSeverityInfo,
				ResourceType:      "change_stack",
				ResourceID:        &existingStack.ID,
				Outcome:           domain.AuditOutcomeSucceeded,
				ClientIP:          lease.ClientIP,
				RequestID:         lease.RequestID,
				MetadataJSON: marshalAuditMeta(map[string]any{
					"source_ref":    sourceRef,
					"source_kind":   stackSourceKind,
					"change_count":  len(outChanges),
					"jj_op_id":      newOpID,
					"tainted_input": taintedOrigin,
				}),
			})
			return nil
		})
		if err != nil {
			return nil, err
		}

		// Pin clean tip ref at refs/verset/stacks/<stack_id> (never past conflicted layers).
		exportRef := "refs/verset/stacks/" + outStack.ID
		cleanTip := latestCleanTipCommit(outChanges)
		if cleanTip != "" {
			if err := s.gitUpdateRef(ctx, paths.gitDir, exportRef, cleanTip); err != nil {
				return nil, err
			}
		}

		reviewURL := fmt.Sprintf("%s/%s/%s/stacks/%s", strings.TrimRight(s.cfg.BaseURL, "/"), repo.OwnerSlug, repo.Name, outStack.ID)
		importedStacks = append(importedStacks, ImportedStack{
			Stack:     outStack,
			Changes:   outChanges,
			Revisions: outRevisions,
			ReviewURL: reviewURL,
			SourceRef: sourceRef,
			ExportRef: exportRef,
		})
	}

	for _, kr := range createdKeepRefs {
		if err := s.recordKeepRef(ctx, paths, kr.revID, kr.sha); err != nil {
			return nil, err
		}
	}

	// Persist repository jj_last_op_id and (if trunk pushed) head_commit_sha in a short tx.
	err = s.store.WithTx(ctx, func(tx domain.Store) error {
		latestRepo, err := tx.GetRepositoryByID(ctx, repo.ID)
		if err != nil {
			return err
		}
		latestRepo.JJLastOpID = &newOpID
		if newHeadSHA != nil {
			latestRepo.HeadCommitSHA = newHeadSHA
		}
		latestRepo.UpdatedAt = now
		if err := tx.UpdateRepository(ctx, latestRepo); err != nil {
			return err
		}
		if newHeadSHA != nil {
			s.appendAuditEvent(ctx, tx, domain.AuditEvent{
				RepoID:       &repo.ID,
				ActorUserID:  &lease.OperatorID,
				ActorAgentID: lease.AgentIdentityID,
				EventType:    "vcs.trunk_pushed",
				Severity:     domain.AuditSeverityInfo,
				ResourceType: "repository",
				ResourceID:   &repo.ID,
				Outcome:      domain.AuditOutcomeSucceeded,
				ClientIP:     lease.ClientIP,
				RequestID:    lease.RequestID,
				MetadataJSON: marshalAuditMeta(map[string]any{
					"branch":          repo.DefaultBranch,
					"head_commit_sha": *newHeadSHA,
					"jj_op_id":        newOpID,
				}),
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if newHeadSHA != nil {
		repo.HeadCommitSHA = newHeadSHA
	}

	return &ImportResult{
		Stacks: importedStacks,
		JJOpID: newOpID,
	}, nil
}

func (s *Service) loadStackCommitsForTip(ctx context.Context, paths repoLayout, targetBranch, tipSHA string) (baseCommitSHA string, commits []JJCommitInfo, err error) {
	trunkSHA, hasTrunk, err := s.gitRevParseOptional(ctx, paths.gitDir, "refs/heads/"+targetBranch)
	if err != nil {
		return "", nil, err
	}

	var revset string
	if hasTrunk && trunkSHA != "" {
		mbOut, mbErr := s.runGit(ctx, paths.gitDir, nil, "merge-base", trunkSHA, tipSHA)
		if mbErr == nil {
			baseCommitSHA = strings.TrimSpace(mbOut)
		}
	}
	if baseCommitSHA != "" {
		if baseCommitSHA == tipSHA {
			return baseCommitSHA, nil, nil
		}
		revset = fmt.Sprintf("(::%s) & ~(::%s)", tipSHA, baseCommitSHA)
	} else {
		baseCommitSHA = ZeroOID
		revset = fmt.Sprintf("(::%s) & ~root()", tipSHA)
	}

	commits, err = s.jjLogReversedCommits(ctx, paths, revset)
	if err != nil {
		return "", nil, err
	}
	return baseCommitSHA, commits, nil
}

func latestCleanTipCommit(changes []domain.Change) string {
	tip := ""
	for _, c := range changes {
		if c.ConflictState != domain.ConflictClean {
			break
		}
		tip = c.CurrentCommitSHA
	}
	return tip
}

func buildRevisionProvenanceJSON(trailer, header string) string {
	m := map[string]string{}
	if trailer != "" {
		m["change_id_trailer"] = trailer
	}
	if header != "" {
		m["git_change_id_header"] = header
	}
	if len(m) == 0 {
		return "{}"
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func extractProvenanceTrailer(raw string) string {
	if raw == "" || raw == "{}" {
		return ""
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return ""
	}
	return m["change_id_trailer"]
}

// deriveFreshJJChangeID maps an arbitrary hex commit SHA + salt into a valid 32-char
// reverse-hex ('k'..'z') Jujutsu Change ID when avoiding a rare intra-repo Change ID collision.
func deriveFreshJJChangeID(commitSHA string, salt int) string {
	seed := fmt.Sprintf("%s:%d:%s", commitSHA, salt, domain.MustNewID())
	var out [32]byte
	for i := 0; i < 32; i++ {
		b := seed[i%len(seed)]
		nib := (int(b) + i*7 + salt*13) % 16
		out[i] = byte('k' + nib)
	}
	return string(out[:])
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return map[string]string{}
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
