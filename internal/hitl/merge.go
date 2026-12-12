package hitl

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/verset-dev/verset/internal/domain"
	"github.com/verset-dev/verset/internal/vcs/jjengine"
)

// MergeStrategyRebaseSerial is the canonical Phase 1 serial rebase+merge strategy.
const MergeStrategyRebaseSerial = "rebase_serial"

// MergeStackRequest defines inputs for Human-Only stack merge execution.
type MergeStackRequest struct {
	RepoID                    string
	StackID                   string
	MergedByUserID            string
	ActorClaims               *domain.TokenClaims
	Strategy                  string
	ThroughJJChangeID         *string
	ExpectedHeadRevisionIDs   []string
	RequireCleanRebaseReverify bool
	Meta                      ActorMeta
}

// MergeStack enforces Human-Only execution and optimistic concurrency checks on
// expected_head_revision_ids before delegating transactional rebase+merge and
// merge-gate validation to jjengine.Engine.MergeStack.
func (s *Service) MergeStack(ctx context.Context, req MergeStackRequest) (*jjengine.MergeStackResult, error) {
	if s.engine == nil {
		return nil, errors.New("hitl: jjengine dependency is required for MergeStack")
	}
	if strings.TrimSpace(req.RepoID) == "" {
		return nil, fmt.Errorf("%w: repo_id is required", domain.ErrInvalidInput)
	}
	if strings.TrimSpace(req.StackID) == "" {
		return nil, fmt.Errorf("%w: stack_id is required", domain.ErrInvalidInput)
	}

	strategy := strings.TrimSpace(req.Strategy)
	if strategy == "" {
		strategy = MergeStrategyRebaseSerial
	}
	if strategy != MergeStrategyRebaseSerial {
		return nil, fmt.Errorf("%w: unsupported merge strategy %q", domain.ErrInvalidInput, req.Strategy)
	}

	humanUser, err := s.resolveHumanActor(
		ctx,
		req.MergedByUserID,
		req.ActorClaims,
		"hitl.merge_denied",
		"change_stack",
		&req.StackID,
		&req.RepoID,
		req.Meta,
	)
	if err != nil {
		return nil, err
	}

	stack, err := s.store.GetStackByID(ctx, req.StackID)
	if err != nil {
		return nil, err
	}
	if stack.RepoID != req.RepoID {
		return nil, fmt.Errorf("%w: stack %s does not belong to repository %s", domain.ErrNotFound, stack.ID, req.RepoID)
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
		target := strings.TrimSpace(*req.ThroughJJChangeID)
		found := false
		for i, ch := range allChanges {
			if ch.JJChangeID == target {
				mergeEndIdx = i
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("%w: change %s not found in stack %s", domain.ErrNotFound, target, stack.ID)
		}
	}
	mergeSlice := allChanges[:mergeEndIdx+1]

	if len(req.ExpectedHeadRevisionIDs) > 0 {
		if err := s.verifyExpectedRevisions(ctx, humanUser.ID, stack, mergeSlice, req.ExpectedHeadRevisionIDs, req.Meta); err != nil {
			return nil, err
		}
	}

	return s.engine.MergeStack(ctx, jjengine.MergeStackRequest{
		RepoID:                     req.RepoID,
		StackID:                    req.StackID,
		MergedByUserID:             humanUser.ID,
		ThroughJJChangeID:          req.ThroughJJChangeID,
		RequireCleanRebaseReverify: req.RequireCleanRebaseReverify,
		RequestID:                  ptrIfNonEmpty(req.Meta.RequestID),
	})
}

func (s *Service) verifyExpectedRevisions(
	ctx context.Context,
	actorUserID string,
	stack *domain.ChangeStack,
	mergeSlice []domain.Change,
	expected []string,
	meta ActorMeta,
) error {
	actual := make([]string, len(mergeSlice))
	for i, ch := range mergeSlice {
		if ch.CurrentRevisionID != nil {
			actual[i] = *ch.CurrentRevisionID
		}
	}

	switch len(expected) {
	case len(mergeSlice):
		for i, exp := range expected {
			if actual[i] == "" || actual[i] != strings.TrimSpace(exp) {
				s.recordOptimisticMergeConflict(ctx, actorUserID, stack, expected, actual, meta)
				return fmt.Errorf("%w: change %s head revision mismatch: expected %s, got %s",
					domain.ErrConflict, mergeSlice[i].JJChangeID, exp, actual[i])
			}
		}
		return nil
	case 1:
		topActual := actual[len(actual)-1]
		exp := strings.TrimSpace(expected[0])
		if topActual == "" || topActual != exp {
			s.recordOptimisticMergeConflict(ctx, actorUserID, stack, expected, actual, meta)
			return fmt.Errorf("%w: stack head revision mismatch: expected %s, got %s",
				domain.ErrConflict, exp, topActual)
		}
		return nil
	default:
		s.recordOptimisticMergeConflict(ctx, actorUserID, stack, expected, actual, meta)
		return fmt.Errorf("%w: expected_head_revision_ids length %d does not match slice length %d or head (1)",
			domain.ErrConflict, len(expected), len(mergeSlice))
	}
}

func (s *Service) recordOptimisticMergeConflict(
	ctx context.Context,
	actorUserID string,
	stack *domain.ChangeStack,
	expected []string,
	actual []string,
	meta ActorMeta,
) {
	s.appendAudit(ctx, s.store, domain.AuditEvent{
		RepoID:       &stack.RepoID,
		ActorUserID:  &actorUserID,
		EventType:    "hitl.merge_conflict",
		Severity:     domain.AuditSeverityWarning,
		ResourceType: "change_stack",
		ResourceID:   &stack.ID,
		Outcome:      domain.AuditOutcomeDenied,
		ClientIP:     ptrIfNonEmpty(meta.ClientIP),
		RequestID:    ptrIfNonEmpty(meta.RequestID),
		MetadataJSON: marshalMetadata(map[string]any{
			"expected_head_revision_ids": expected,
			"actual_head_revision_ids":   actual,
		}),
	})
}
