package hitl

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/events"
	"github.com/lska367/verset/internal/vcs/jjengine"
)

const maxAttestationEnvelopeBytes = 4 << 20 // 4 MiB safety bound

// MergeStrategyRebaseSerial is the canonical Phase 1 serial rebase+merge strategy.
const MergeStrategyRebaseSerial = "rebase_serial"

// MergeStackRequest defines inputs for Human-Only stack merge execution.
type MergeStackRequest struct {
	RepoID                     string
	StackID                    string
	MergedByUserID             string
	ActorClaims                *domain.TokenClaims
	Strategy                   string
	ThroughJJChangeID          *string
	ExpectedHeadRevisionIDs    []string
	RequireCleanRebaseReverify bool
	Meta                       ActorMeta
}

// MergeStack enforces Human-Only execution, optimistic concurrency checks on
// expected_head_revision_ids, cryptographic attestation gates, and CODEOWNERS gates
// before delegating transactional rebase+merge and merge-gate validation to
// jjengine.Engine.MergeStack.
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

	repo, policy, err := s.resolveRepoAndPolicy(ctx, req.RepoID)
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

	if policy.RequireAttestationOnMerge {
		if err := s.verifyAttestationMergeGate(ctx, repo, stack, mergeSlice, humanUser.ID, req.Meta); err != nil {
			return nil, err
		}
	}

	if policy.RequireCodeOwners && s.codeOwners != nil {
		if err := s.verifyCodeOwnersMergeGate(ctx, repo, stack, mergeSlice, humanUser.ID, req.Meta); err != nil {
			return nil, err
		}
	}

	mergeRes, err := s.engine.MergeStack(ctx, jjengine.MergeStackRequest{
		RepoID:                     req.RepoID,
		StackID:                    req.StackID,
		MergedByUserID:             humanUser.ID,
		ThroughJJChangeID:          req.ThroughJJChangeID,
		RequireCleanRebaseReverify: req.RequireCleanRebaseReverify,
		RequestID:                  ptrIfNonEmpty(req.Meta.RequestID),
	})
	if err != nil {
		return nil, err
	}

	s.emitEvent(
		ctx,
		events.Event{
			Type:   events.EventStackMerged,
			RepoID: repo.ID,
			Payload: map[string]any{
				"stack_id":             mergeRes.StackID,
				"sequence_no":          stack.SequenceNo,
				"title":                stack.Title,
				"merge_commit_sha":     mergeRes.MergeCommitSHA,
				"merged_jj_change_ids": mergeRes.MergedJJChangeIDs,
				"trunk_branch":         mergeRes.TrunkBranch,
				"merged_by_user_id":    humanUser.ID,
				"jj_op_id":             mergeRes.JJOpID,
			},
		},
		notifyIfDifferent(stack.OperatorID, humanUser.ID),
		fmt.Sprintf("Stack merged: %s", stack.Title),
		fmt.Sprintf("Stack #%d was merged into %s (%s).", stack.SequenceNo, mergeRes.TrunkBranch, mergeRes.MergeCommitSHA),
		"change_stack",
		mergeRes.StackID,
	)

	return mergeRes, nil
}

func (s *Service) verifyAttestationMergeGate(
	ctx context.Context,
	repo *domain.Repository,
	stack *domain.ChangeStack,
	mergeSlice []domain.Change,
	actorUserID string,
	meta ActorMeta,
) error {
	if s.blobs == nil || s.attestationVerifier == nil {
		s.recordMergeGateDenied(ctx, actorUserID, stack, "hitl.merge_attestation_failed", meta, map[string]any{
			"reason": "require_attestation_on_merge is enabled but blob store or attestation verifier is not configured",
		})
		return fmt.Errorf("%w: attestation verification required by repository policy but verifier/blob store not configured", domain.ErrAttestationInvalid)
	}

	vaStore, hasVAStore := s.store.(domain.VerificationAttestationStore)

	for _, ch := range mergeSlice {
		var bundle *domain.VerificationBundle
		latest, err := s.store.GetLatestVerificationBundle(ctx, ch.ID, ch.CurrentTreeSHA)
		if err == nil && latest != nil && latest.Status == domain.VerificationPassed {
			bundle = latest
		} else if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		} else if hasVAStore {
			attested, aErr := vaStore.GetLatestPassedVerificationWithAttestation(ctx, ch.ID, ch.CurrentTreeSHA)
			if aErr == nil && attested != nil {
				bundle = attested
			} else if aErr != nil && !errors.Is(aErr, domain.ErrNotFound) {
				return aErr
			}
		}

		if bundle == nil {
			s.recordMergeGateDenied(ctx, actorUserID, stack, "hitl.merge_attestation_failed", meta, map[string]any{
				"change_id":    ch.ID,
				"jj_change_id": ch.JJChangeID,
				"tree_sha":     ch.CurrentTreeSHA,
				"reason":       "no passed verification bundle found",
			})
			return fmt.Errorf("%w: change %s has no passed verification bundle with %s attestation",
				domain.ErrAttestationInvalid, ch.JJChangeID, domain.AttestationInTotoDSSEV1)
		}

		if bundle.AttestationFormat != domain.AttestationInTotoDSSEV1 ||
			bundle.AttestationBlobSHA256 == nil ||
			strings.TrimSpace(*bundle.AttestationBlobSHA256) == "" {
			s.recordMergeGateDenied(ctx, actorUserID, stack, "hitl.merge_attestation_failed", meta, map[string]any{
				"change_id":          ch.ID,
				"jj_change_id":       ch.JJChangeID,
				"bundle_id":          bundle.ID,
				"attestation_format": bundle.AttestationFormat,
				"reason":             "missing in-toto-dsse-v1 attestation blob",
			})
			return fmt.Errorf("%w: change %s latest passed verification bundle %s lacks %s attestation",
				domain.ErrAttestationInvalid, ch.JJChangeID, bundle.ID, domain.AttestationInTotoDSSEV1)
		}

		blobDigest := strings.TrimSpace(*bundle.AttestationBlobSHA256)
		rc, _, err := s.blobs.OpenBlob(ctx, blobDigest)
		if err != nil {
			s.recordMergeGateDenied(ctx, actorUserID, stack, "hitl.merge_attestation_failed", meta, map[string]any{
				"change_id":               ch.ID,
				"bundle_id":               bundle.ID,
				"attestation_blob_sha256": blobDigest,
				"reason":                  err.Error(),
			})
			return fmt.Errorf("%w: open attestation blob %s for change %s: %v",
				domain.ErrAttestationInvalid, blobDigest, ch.JJChangeID, err)
		}
		envelope, readErr := io.ReadAll(io.LimitReader(rc, maxAttestationEnvelopeBytes+1))
		_ = rc.Close()
		if readErr != nil {
			return fmt.Errorf("%w: read attestation blob %s: %v", domain.ErrAttestationInvalid, blobDigest, readErr)
		}
		if len(envelope) == 0 || len(envelope) > maxAttestationEnvelopeBytes {
			return fmt.Errorf("%w: invalid attestation envelope size (%d bytes) for bundle %s",
				domain.ErrAttestationInvalid, len(envelope), bundle.ID)
		}

		if err := s.attestationVerifier.VerifyDSSE(envelope); err != nil {
			s.recordMergeGateDenied(ctx, actorUserID, stack, "hitl.merge_attestation_failed", meta, map[string]any{
				"change_id":               ch.ID,
				"jj_change_id":            ch.JJChangeID,
				"bundle_id":               bundle.ID,
				"attestation_blob_sha256": blobDigest,
				"reason":                  err.Error(),
			})
			return fmt.Errorf("%w: DSSE signature verification failed for change %s bundle %s: %v",
				domain.ErrAttestationInvalid, ch.JJChangeID, bundle.ID, err)
		}
	}
	_ = repo
	return nil
}

func (s *Service) verifyCodeOwnersMergeGate(
	ctx context.Context,
	repo *domain.Repository,
	stack *domain.ChangeStack,
	mergeSlice []domain.Change,
	actorUserID string,
	meta ActorMeta,
) error {
	ref := strings.TrimSpace(stack.TargetBranch)
	if ref == "" {
		ref = strings.TrimSpace(repo.DefaultBranch)
	}
	if ref == "" {
		ref = "main"
	}
	repoPath := s.resolveRepoPath(repo)

	for _, ch := range mergeSlice {
		paths, err := s.collectTouchedPathsForChange(ctx, repo, &ch)
		if err != nil {
			return err
		}
		if len(paths) == 0 {
			continue
		}

		owners, err := s.codeOwners.MatchOwnersForPaths(ctx, repoPath, ref, paths)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				continue
			}
			return err
		}
		owners = normalizeUniquePaths(owners)
		if len(owners) == 0 {
			continue
		}

		decisions, err := s.store.ListReviewDecisionsByChange(ctx, ch.ID)
		if err != nil {
			return err
		}

		matched := false
		for _, d := range decisions {
			if d.IsSuperseded ||
				d.Decision != domain.ReviewDecisionApproved ||
				d.ReviewerAgentID != nil ||
				d.ApprovedTreeSHA != ch.CurrentTreeSHA {
				continue
			}
			reviewer, uErr := s.store.GetUserByID(ctx, d.ReviewerUserID)
			if uErr != nil || reviewer == nil || !reviewer.IsActive {
				continue
			}
			if s.userMatchesAnyCodeOwner(ctx, reviewer, owners) {
				matched = true
				break
			}
		}

		if !matched {
			s.recordMergeGateDenied(ctx, actorUserID, stack, "hitl.merge_codeowner_missing", meta, map[string]any{
				"change_id":       ch.ID,
				"jj_change_id":    ch.JJChangeID,
				"touched_paths":   paths,
				"required_owners": owners,
			})
			return fmt.Errorf("%w: change %s requires approval from a CODEOWNER (%s)",
				domain.ErrCodeOwnerRequired, ch.JJChangeID, strings.Join(owners, ", "))
		}
	}
	return nil
}

func (s *Service) collectTouchedPathsForChange(
	ctx context.Context,
	repo *domain.Repository,
	ch *domain.Change,
) ([]string, error) {
	if ch.CurrentRevisionID != nil && strings.TrimSpace(*ch.CurrentRevisionID) != "" {
		rev, err := s.store.GetChangeRevisionByID(ctx, *ch.CurrentRevisionID)
		if err != nil {
			return nil, err
		}
		if len(rev.TouchedPaths) > 0 {
			return normalizeUniquePaths(rev.TouchedPaths), nil
		}
		if s.engine != nil && len(rev.ParentCommitSHAs) > 0 && ch.CurrentCommitSHA != "" {
			if diffRes, diffErr := s.engine.GetDiff(ctx, repo.ID, rev.ParentCommitSHAs[0], ch.CurrentCommitSHA); diffErr == nil && diffRes != nil {
				paths := make([]string, 0, len(diffRes.Files))
				for _, f := range diffRes.Files {
					if f.Path != "" {
						paths = append(paths, f.Path)
					}
					if f.OldPath != "" {
						paths = append(paths, f.OldPath)
					}
				}
				return normalizeUniquePaths(paths), nil
			}
		}
	}
	return nil, nil
}

func (s *Service) userMatchesAnyCodeOwner(ctx context.Context, user *domain.User, owners []string) bool {
	if user == nil {
		return false
	}
	orgStore, hasOrg := s.store.(domain.OrganizationStore)
	teamStore, hasTeam := s.store.(domain.TeamStore)

	for _, rawOwner := range owners {
		trimmed := strings.TrimSpace(rawOwner)
		if trimmed == "" {
			continue
		}
		// Match email owner entry (e.g. "alice@example.com").
		if strings.Contains(trimmed, "@") && !strings.HasPrefix(trimmed, "@") {
			if strings.EqualFold(trimmed, user.Email) {
				return true
			}
			continue
		}

		ident := strings.TrimPrefix(trimmed, "@")
		// Match team owner entry (e.g. "@org/team-slug") when org/team stores are wired.
		if orgSlug, teamSlug, isTeam := strings.Cut(ident, "/"); isTeam {
			if hasOrg && hasTeam {
				org, err := orgStore.GetOrganizationBySlug(ctx, orgSlug)
				if err != nil || org == nil {
					continue
				}
				team, err := teamStore.GetTeamBySlug(ctx, org.OrgID, teamSlug)
				if err != nil || team == nil {
					continue
				}
				members, err := teamStore.ListTeamMembers(ctx, team.TeamID)
				if err != nil {
					continue
				}
				for _, m := range members {
					if m.UserID == user.ID {
						return true
					}
				}
			}
			continue
		}

		// Match username owner entry (e.g. "@alice" or "alice").
		if strings.EqualFold(ident, user.Username) {
			return true
		}
	}
	return false
}

func (s *Service) recordMergeGateDenied(
	ctx context.Context,
	actorUserID string,
	stack *domain.ChangeStack,
	eventType string,
	meta ActorMeta,
	details map[string]any,
) {
	s.appendAudit(ctx, s.store, domain.AuditEvent{
		RepoID:       &stack.RepoID,
		ActorUserID:  &actorUserID,
		EventType:    eventType,
		Severity:     domain.AuditSeveritySecurityBlock,
		ResourceType: "change_stack",
		ResourceID:   &stack.ID,
		Outcome:      domain.AuditOutcomeDenied,
		ClientIP:     ptrIfNonEmpty(meta.ClientIP),
		RequestID:    ptrIfNonEmpty(meta.RequestID),
		MetadataJSON: marshalMetadata(details),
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
