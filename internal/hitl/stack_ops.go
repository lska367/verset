package hitl

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/events"
)

// RebasedChangeSummary describes the database and review-state impact of rebasing
// an individual Change within a stack.
type RebasedChangeSummary struct {
	ChangeID              string               `json:"change_id"`
	JJChangeID            string               `json:"jj_change_id"`
	NewRevisionID         string               `json:"new_revision_id,omitempty"`
	NewRevisionNo         int                  `json:"new_revision_no"`
	CommitChanged         bool                 `json:"commit_changed"`
	TreeChanged           bool                 `json:"tree_changed"`
	ApprovalPreserved     bool                 `json:"approval_preserved"`
	ConflictState         domain.ConflictState `json:"conflict_state"`
	ConflictFiles         []string             `json:"conflict_files,omitempty"`
	OutdatedCommentsCount int64                `json:"outdated_comments_count"`
}

// RebaseStackResult summarizes the outcome of RebaseStack across all changes in a stack.
type RebaseStackResult struct {
	StackID               string                 `json:"stack_id"`
	NewBaseCommitSHA      string                 `json:"new_base_commit_sha,omitempty"`
	JJOpID                string                 `json:"jj_op_id,omitempty"`
	HasConflicts          bool                   `json:"has_conflicts"`
	OutdatedCommentsTotal int64                  `json:"outdated_comments_total"`
	Changes               []RebasedChangeSummary `json:"changes"`
}

// CloseStack transitions an open ChangeStack to closed (validating domain.CanCloseStack),
// appends an immutable `stack.closed` audit event, and emits a `stack.closed` event.
func (s *Service) CloseStack(
	ctx context.Context,
	repo *domain.Repository,
	stackID, actorUserID, reason string,
) (*domain.ChangeStack, error) {
	if repo == nil || strings.TrimSpace(repo.ID) == "" {
		return nil, fmt.Errorf("%w: repository is required", domain.ErrInvalidInput)
	}
	stackID = strings.TrimSpace(stackID)
	if stackID == "" {
		return nil, fmt.Errorf("%w: stack_id is required", domain.ErrInvalidInput)
	}
	reason = strings.TrimSpace(reason)

	humanUser, err := s.resolveHumanActor(
		ctx,
		actorUserID,
		nil,
		"stack.close_denied",
		"change_stack",
		&stackID,
		&repo.ID,
		ActorMeta{},
	)
	if err != nil {
		return nil, err
	}

	now := s.nowUTC()
	var updated *domain.ChangeStack
	err = s.store.WithTx(ctx, func(tx domain.Store) error {
		stack, err := tx.GetStackByID(ctx, stackID)
		if err != nil {
			return err
		}
		if stack.RepoID != repo.ID {
			return fmt.Errorf("%w: stack %s does not belong to repository %s", domain.ErrNotFound, stack.ID, repo.ID)
		}
		if !domain.CanCloseStack(stack.Status) {
			return fmt.Errorf("%w: stack %s in status %s cannot be closed", domain.ErrInvalidTransition, stack.ID, stack.Status)
		}
		prevStatus := stack.Status

		if cw, ok := tx.(domain.ChangeWorkflowStore); ok {
			if err := cw.UpdateChangeStackStatus(ctx, stack.ID, domain.StackClosed, now); err != nil {
				return err
			}
			reloaded, err := tx.GetStackByID(ctx, stack.ID)
			if err != nil {
				return err
			}
			updated = reloaded
		} else {
			stack.Status = domain.StackClosed
			stack.ClosedAt = &now
			stack.UpdatedAt = now
			if err := tx.UpdateStack(ctx, stack); err != nil {
				return err
			}
			updated = stack
		}

		s.appendAudit(ctx, tx, domain.AuditEvent{
			RepoID:       &repo.ID,
			ActorUserID:  &humanUser.ID,
			EventType:    "stack.closed",
			Severity:     domain.AuditSeverityInfo,
			ResourceType: "change_stack",
			ResourceID:   &updated.ID,
			Outcome:      domain.AuditOutcomeSucceeded,
			MetadataJSON: marshalMetadata(map[string]any{
				"previous_status": prevStatus,
				"new_status":      updated.Status,
				"reason":          reason,
				"closed_at":       updated.ClosedAt,
			}),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}

	body := fmt.Sprintf("Stack #%d (%s) was closed by %s.", updated.SequenceNo, updated.Title, humanUser.Username)
	if reason != "" {
		body = fmt.Sprintf("%s Reason: %s", body, reason)
	}
	s.emitEvent(
		ctx,
		events.Event{
			Type:   events.EventStackClosed,
			RepoID: repo.ID,
			Payload: map[string]any{
				"stack_id":      updated.ID,
				"sequence_no":   updated.SequenceNo,
				"title":         updated.Title,
				"status":        string(updated.Status),
				"actor_user_id": humanUser.ID,
				"reason":        reason,
			},
		},
		notifyIfDifferent(updated.OperatorID, humanUser.ID),
		fmt.Sprintf("Stack closed: %s", updated.Title),
		body,
		"change_stack",
		updated.ID,
	)
	return updated, nil
}

// ReopenStack transitions a closed ChangeStack back to open (validating domain.CanReopenStack),
// appends an immutable `stack.reopened` audit event, and emits a `stack.reopened` event.
func (s *Service) ReopenStack(
	ctx context.Context,
	repo *domain.Repository,
	stackID, actorUserID string,
) (*domain.ChangeStack, error) {
	if repo == nil || strings.TrimSpace(repo.ID) == "" {
		return nil, fmt.Errorf("%w: repository is required", domain.ErrInvalidInput)
	}
	stackID = strings.TrimSpace(stackID)
	if stackID == "" {
		return nil, fmt.Errorf("%w: stack_id is required", domain.ErrInvalidInput)
	}

	humanUser, err := s.resolveHumanActor(
		ctx,
		actorUserID,
		nil,
		"stack.reopen_denied",
		"change_stack",
		&stackID,
		&repo.ID,
		ActorMeta{},
	)
	if err != nil {
		return nil, err
	}

	now := s.nowUTC()
	var updated *domain.ChangeStack
	err = s.store.WithTx(ctx, func(tx domain.Store) error {
		stack, err := tx.GetStackByID(ctx, stackID)
		if err != nil {
			return err
		}
		if stack.RepoID != repo.ID {
			return fmt.Errorf("%w: stack %s does not belong to repository %s", domain.ErrNotFound, stack.ID, repo.ID)
		}
		if !domain.CanReopenStack(stack.Status) {
			return fmt.Errorf("%w: stack %s in status %s cannot be reopened", domain.ErrInvalidTransition, stack.ID, stack.Status)
		}
		prevStatus := stack.Status

		if cw, ok := tx.(domain.ChangeWorkflowStore); ok {
			if err := cw.UpdateChangeStackStatus(ctx, stack.ID, domain.StackOpen, now); err != nil {
				return err
			}
			reloaded, err := tx.GetStackByID(ctx, stack.ID)
			if err != nil {
				return err
			}
			updated = reloaded
		} else {
			stack.Status = domain.StackOpen
			stack.ClosedAt = nil
			stack.UpdatedAt = now
			if err := tx.UpdateStack(ctx, stack); err != nil {
				return err
			}
			updated = stack
		}

		s.appendAudit(ctx, tx, domain.AuditEvent{
			RepoID:       &repo.ID,
			ActorUserID:  &humanUser.ID,
			EventType:    "stack.reopened",
			Severity:     domain.AuditSeverityInfo,
			ResourceType: "change_stack",
			ResourceID:   &updated.ID,
			Outcome:      domain.AuditOutcomeSucceeded,
			MetadataJSON: marshalMetadata(map[string]any{
				"previous_status": prevStatus,
				"new_status":      updated.Status,
			}),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}

	s.emitEvent(
		ctx,
		events.Event{
			Type:   events.EventStackReopened,
			RepoID: repo.ID,
			Payload: map[string]any{
				"stack_id":      updated.ID,
				"sequence_no":   updated.SequenceNo,
				"title":         updated.Title,
				"status":        string(updated.Status),
				"actor_user_id": humanUser.ID,
			},
		},
		notifyIfDifferent(updated.OperatorID, humanUser.ID),
		fmt.Sprintf("Stack reopened: %s", updated.Title),
		fmt.Sprintf("Stack #%d (%s) was reopened by %s.", updated.SequenceNo, updated.Title, humanUser.Username),
		"change_stack",
		updated.ID,
	)
	return updated, nil
}

// RebaseStack rebases an open ChangeStack onto its target trunk branch via StackRebaser,
// records new immutable ChangeRevisions for any change whose commit SHA changed, preserves
// approvals whenever tree_sha is unchanged, marks open comments outdated on modified files,
// updates conflict flags, writes a `stack.rebased` audit event, and emits a `stack.rebased` event.
func (s *Service) RebaseStack(
	ctx context.Context,
	repo *domain.Repository,
	stackID, actorUserID string,
) (*RebaseStackResult, error) {
	if s.stackRebaser == nil {
		return nil, errors.New("hitl: stack rebaser dependency is required for RebaseStack")
	}
	if repo == nil || strings.TrimSpace(repo.ID) == "" {
		return nil, fmt.Errorf("%w: repository is required", domain.ErrInvalidInput)
	}
	stackID = strings.TrimSpace(stackID)
	if stackID == "" {
		return nil, fmt.Errorf("%w: stack_id is required", domain.ErrInvalidInput)
	}

	humanUser, err := s.resolveHumanActor(
		ctx,
		actorUserID,
		nil,
		"stack.rebase_denied",
		"change_stack",
		&stackID,
		&repo.ID,
		ActorMeta{},
	)
	if err != nil {
		return nil, err
	}

	stack, err := s.store.GetStackByID(ctx, stackID)
	if err != nil {
		return nil, err
	}
	if stack.RepoID != repo.ID {
		return nil, fmt.Errorf("%w: stack %s does not belong to repository %s", domain.ErrNotFound, stack.ID, repo.ID)
	}
	if stack.Status != domain.StackOpen {
		return nil, fmt.Errorf("%w: stack %s status is %s, expected open", domain.ErrInvalidTransition, stack.ID, stack.Status)
	}

	changes, err := s.store.ListChangesByStack(ctx, stack.ID)
	if err != nil {
		return nil, err
	}
	if len(changes) == 0 {
		return nil, fmt.Errorf("%w: stack %s has no changes to rebase", domain.ErrInvalidInput, stack.ID)
	}

	orderedJJIDs := make([]string, len(changes))
	for i, ch := range changes {
		orderedJJIDs[i] = ch.JJChangeID
	}

	trunkBranch := strings.TrimSpace(stack.TargetBranch)
	if trunkBranch == "" {
		trunkBranch = strings.TrimSpace(repo.DefaultBranch)
	}
	if trunkBranch == "" {
		trunkBranch = "main"
	}

	outcome, err := s.stackRebaser.RebaseStackOntoTrunk(ctx, s.resolveRepoPath(repo), trunkBranch, orderedJJIDs)
	if err != nil {
		s.appendAudit(ctx, s.store, domain.AuditEvent{
			RepoID:       &repo.ID,
			ActorUserID:  &humanUser.ID,
			EventType:    "stack.rebase_failed",
			Severity:     domain.AuditSeverityWarning,
			ResourceType: "change_stack",
			ResourceID:   &stack.ID,
			Outcome:      domain.AuditOutcomeFailed,
			MetadataJSON: marshalMetadata(map[string]any{
				"trunk_branch": trunkBranch,
				"error":        err.Error(),
			}),
		})
		return nil, err
	}
	if outcome == nil {
		outcome = &StackRebaseOutcome{}
	}

	rebasedByJJ := make(map[string]RebasedChangeResult, len(outcome.Changes))
	for _, rc := range outcome.Changes {
		rebasedByJJ[rc.JJChangeID] = rc
	}

	now := s.nowUTC()
	res := &RebaseStackResult{
		StackID:          stack.ID,
		NewBaseCommitSHA: strings.TrimSpace(outcome.NewBaseCommitSHA),
		JJOpID:           strings.TrimSpace(outcome.JJOpID),
		Changes:          make([]RebasedChangeSummary, 0, len(changes)),
	}

	err = s.store.WithTx(ctx, func(tx domain.Store) error {
		latestStack, err := tx.GetStackByID(ctx, stack.ID)
		if err != nil {
			return err
		}
		if latestStack.Status != domain.StackOpen {
			return fmt.Errorf("%w: stack %s status changed concurrently to %s", domain.ErrConflict, latestStack.ID, latestStack.Status)
		}
		latestChanges, err := tx.ListChangesByStack(ctx, latestStack.ID)
		if err != nil {
			return err
		}

		cwTx, hasCW := tx.(domain.ChangeWorkflowStore)

		for i := range latestChanges {
			ch := latestChanges[i]
			rc, ok := rebasedByJJ[ch.JJChangeID]
			if !ok {
				continue
			}

			newCommitSHA := strings.TrimSpace(rc.NewCommitSHA)
			if newCommitSHA == "" {
				newCommitSHA = ch.CurrentCommitSHA
			}
			newTreeSHA := strings.TrimSpace(rc.NewTreeSHA)
			if newTreeSHA == "" {
				newTreeSHA = ch.CurrentTreeSHA
			}

			commitChanged := newCommitSHA != ch.CurrentCommitSHA
			treeChanged := newTreeSHA != ch.CurrentTreeSHA

			newConflictState := domain.ConflictClean
			conflictFiles := []string{}
			if rc.HasConflicts || len(rc.ConflictFiles) > 0 {
				newConflictState = domain.ConflictConflicted
				conflictFiles = normalizeUniquePaths(rc.ConflictFiles)
				res.HasConflicts = true
			}

			wasApproved := ch.ReviewState == domain.ReviewApproved
			approvalPreserved := false
			if !treeChanged && newConflictState == domain.ConflictClean {
				// Tree SHA is identical and conflict-free: preserve existing approvals
				// and latest verification status (which are bound to tree_sha).
				approvalPreserved = wasApproved
			} else {
				if ch.ReviewState == domain.ReviewApproved {
					ch.ReviewState = domain.ReviewPending
				}
				if treeChanged {
					ch.LatestVerificationStatus = domain.VerificationPending
				}
			}

			var prevRev *domain.ChangeRevision
			if ch.CurrentRevisionID != nil && *ch.CurrentRevisionID != "" {
				if loaded, revErr := tx.GetChangeRevisionByID(ctx, *ch.CurrentRevisionID); revErr == nil {
					prevRev = loaded
				}
			}

			summary := RebasedChangeSummary{
				ChangeID:          ch.ID,
				JJChangeID:        ch.JJChangeID,
				NewRevisionNo:     ch.CurrentRevisionNo,
				CommitChanged:     commitChanged,
				TreeChanged:       treeChanged,
				ApprovalPreserved: approvalPreserved,
				ConflictState:     newConflictState,
				ConflictFiles:     conflictFiles,
			}

			if commitChanged || treeChanged {
				commitMsg := ch.Title
				var touchedPaths []string
				if prevRev != nil {
					if strings.TrimSpace(prevRev.CommitMessage) != "" {
						commitMsg = prevRev.CommitMessage
					}
					if len(rc.ChangedFiles) == 0 && !treeChanged {
						touchedPaths = slices.Clone(prevRev.TouchedPaths)
					}
				}
				if len(rc.ChangedFiles) > 0 {
					touchedPaths = normalizeUniquePaths(rc.ChangedFiles)
				}
				if touchedPaths == nil {
					touchedPaths = []string{}
				}
				parents := slices.Clone(rc.ParentSHAs)
				if parents == nil {
					parents = []string{}
				}

				newRev := domain.ChangeRevision{
					ID:               domain.MustNewID(),
					RepoID:           repo.ID,
					ChangeID:         ch.ID,
					RevisionNo:       ch.CurrentRevisionNo + 1,
					CommitSHA:        newCommitSHA,
					TreeSHA:          newTreeSHA,
					ParentCommitSHAs: parents,
					JJOpID:           ptrIfNonEmpty(outcome.JJOpID),
					OperatorID:       humanUser.ID,
					ChangeSource:     domain.ChangeSourceServerRebase,
					ConflictState:    newConflictState,
					IsDivergent:      false,
					TaintedOrigin:    ch.TaintedOrigin,
					CommitMessage:    commitMsg,
					TouchedPaths:     touchedPaths,
					ProvenanceJSON: marshalMetadata(map[string]any{
						"source":              "stack_rebase",
						"rebased_by_user_id":  humanUser.ID,
						"previous_commit_sha": ch.CurrentCommitSHA,
						"previous_tree_sha":   ch.CurrentTreeSHA,
						"trunk_branch":        trunkBranch,
					}),
					CreatedAt: now,
				}
				if err := tx.CreateChangeRevision(ctx, &newRev); err != nil {
					return err
				}

				ch.CurrentRevisionID = &newRev.ID
				ch.CurrentRevisionNo = newRev.RevisionNo
				ch.CurrentCommitSHA = newRev.CommitSHA
				ch.CurrentTreeSHA = newRev.TreeSHA
				summary.NewRevisionID = newRev.ID
				summary.NewRevisionNo = newRev.RevisionNo
			}

			if commitChanged || treeChanged || newConflictState != ch.ConflictState || !slices.Equal(conflictFiles, ch.ConflictPaths) {
				ch.ConflictState = newConflictState
				ch.ConflictPaths = conflictFiles
				ch.UpdatedAt = now
				if err := tx.UpdateChange(ctx, &ch); err != nil {
					return err
				}
			}

			// Mark open line-anchored comments outdated when files were modified or conflicted by the rebase.
			var outdatedPaths []string
			if treeChanged {
				outdatedPaths = append(outdatedPaths, rc.ChangedFiles...)
			}
			if len(conflictFiles) > 0 {
				outdatedPaths = append(outdatedPaths, conflictFiles...)
			}
			outdatedPaths = normalizeUniquePaths(outdatedPaths)
			if len(outdatedPaths) > 0 && hasCW {
				count, err := cwTx.MarkCommentsOutdatedForChange(ctx, ch.ID, outdatedPaths)
				if err != nil {
					return err
				}
				summary.OutdatedCommentsCount = count
				res.OutdatedCommentsTotal += count
			}

			res.Changes = append(res.Changes, summary)
		}

		if res.NewBaseCommitSHA != "" {
			latestStack.BaseCommitSHA = res.NewBaseCommitSHA
		}
		latestStack.UpdatedAt = now
		if err := tx.UpdateStack(ctx, latestStack); err != nil {
			return err
		}

		s.appendAudit(ctx, tx, domain.AuditEvent{
			RepoID:       &repo.ID,
			ActorUserID:  &humanUser.ID,
			EventType:    "stack.rebased",
			Severity:     domain.AuditSeverityInfo,
			ResourceType: "change_stack",
			ResourceID:   &latestStack.ID,
			Outcome:      domain.AuditOutcomeSucceeded,
			MetadataJSON: marshalMetadata(map[string]any{
				"trunk_branch":            trunkBranch,
				"new_base_commit_sha":     res.NewBaseCommitSHA,
				"jj_op_id":                res.JJOpID,
				"has_conflicts":           res.HasConflicts,
				"outdated_comments_total": res.OutdatedCommentsTotal,
				"changes":                 res.Changes,
			}),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}

	s.emitEvent(
		ctx,
		events.Event{
			Type:   events.EventStackRebased,
			RepoID: repo.ID,
			Payload: map[string]any{
				"stack_id":                stack.ID,
				"sequence_no":             stack.SequenceNo,
				"title":                   stack.Title,
				"trunk_branch":            trunkBranch,
				"new_base_commit_sha":     res.NewBaseCommitSHA,
				"has_conflicts":           res.HasConflicts,
				"outdated_comments_total": res.OutdatedCommentsTotal,
				"actor_user_id":           humanUser.ID,
			},
		},
		notifyIfDifferent(stack.OperatorID, humanUser.ID),
		fmt.Sprintf("Stack rebased: %s", stack.Title),
		fmt.Sprintf("Stack #%d was rebased onto %s (conflicts=%t).", stack.SequenceNo, trunkBranch, res.HasConflicts),
		"change_stack",
		stack.ID,
	)
	return res, nil
}

// SelectBestOfNStack marks stackID as the selected Best-of-N candidate for (repo, intentID)
// with an optional rank via domain.ChangeWorkflowStore.SelectBestOfNStack and appends an
// immutable `stack.best_of_n_selected` audit event.
func (s *Service) SelectBestOfNStack(
	ctx context.Context,
	repo *domain.Repository,
	intentID, stackID string,
	rank *int,
	actorUserID string,
) (*domain.ChangeStack, error) {
	if repo == nil || strings.TrimSpace(repo.ID) == "" {
		return nil, fmt.Errorf("%w: repository is required", domain.ErrInvalidInput)
	}
	intentID = strings.TrimSpace(intentID)
	stackID = strings.TrimSpace(stackID)
	if intentID == "" || stackID == "" {
		return nil, fmt.Errorf("%w: intent_id and stack_id are required", domain.ErrInvalidInput)
	}
	if rank != nil && *rank < 1 {
		return nil, fmt.Errorf("%w: rank must be >= 1", domain.ErrInvalidInput)
	}

	if _, ok := s.store.(domain.ChangeWorkflowStore); !ok {
		return nil, errors.New("hitl: store does not implement domain.ChangeWorkflowStore")
	}

	humanUser, err := s.resolveHumanActor(
		ctx,
		actorUserID,
		nil,
		"stack.best_of_n_denied",
		"change_stack",
		&stackID,
		&repo.ID,
		ActorMeta{},
	)
	if err != nil {
		return nil, err
	}

	var selected *domain.ChangeStack
	err = s.store.WithTx(ctx, func(tx domain.Store) error {
		intent, err := tx.GetIntentByID(ctx, intentID)
		if err != nil {
			return err
		}
		if intent.RepoID != repo.ID {
			return fmt.Errorf("%w: intent %s does not belong to repository %s", domain.ErrNotFound, intentID, repo.ID)
		}

		stack, err := tx.GetStackByID(ctx, stackID)
		if err != nil {
			return err
		}
		if stack.RepoID != repo.ID || stack.IntentID == nil || *stack.IntentID != intentID {
			return fmt.Errorf("%w: stack %s does not belong to intent %s in repository %s", domain.ErrNotFound, stackID, intentID, repo.ID)
		}

		cwTx, ok := tx.(domain.ChangeWorkflowStore)
		if !ok {
			return errors.New("hitl: transactional store does not implement domain.ChangeWorkflowStore")
		}
		if err := cwTx.SelectBestOfNStack(ctx, repo.ID, intentID, stackID, rank); err != nil {
			return err
		}

		reloaded, err := tx.GetStackByID(ctx, stackID)
		if err != nil {
			return err
		}
		selected = reloaded

		s.appendAudit(ctx, tx, domain.AuditEvent{
			RepoID:       &repo.ID,
			ActorUserID:  &humanUser.ID,
			EventType:    "stack.best_of_n_selected",
			Severity:     domain.AuditSeverityInfo,
			ResourceType: "change_stack",
			ResourceID:   &selected.ID,
			Outcome:      domain.AuditOutcomeSucceeded,
			MetadataJSON: marshalMetadata(map[string]any{
				"intent_id":   intentID,
				"stack_id":    selected.ID,
				"rank":        selected.Rank,
				"is_selected": selected.IsSelected,
			}),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}

	s.emitEvent(
		ctx,
		events.Event{
			Type:   events.EventStackBestOfNSelected,
			RepoID: repo.ID,
			Payload: map[string]any{
				"intent_id":     intentID,
				"stack_id":      selected.ID,
				"rank":          selected.Rank,
				"actor_user_id": humanUser.ID,
			},
		},
		notifyIfDifferent(selected.OperatorID, humanUser.ID),
		fmt.Sprintf("Candidate stack selected: %s", selected.Title),
		fmt.Sprintf("Stack #%d was selected as the Best-of-N candidate for intent %s.", selected.SequenceNo, intentID),
		"change_stack",
		selected.ID,
	)
	return selected, nil
}

func normalizeUniquePaths(paths []string) []string {
	if len(paths) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(paths))
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	return out
}
