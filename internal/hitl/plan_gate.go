package hitl

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/events"
)

// CreateIntentRequest defines inputs to create a new Intent/Spec.
type CreateIntentRequest struct {
	RepoID                 string
	Title                  string
	SpecMarkdown           string
	OriginKind             domain.IntentOriginKind
	ExternalRef            *string
	CreatedByUserID        string
	AssignedAgentID        *string
	AcceptanceCriteriaJSON string
	TrustTier              domain.TrustTier
	UntrustedSource        string
	IsTainted              bool
	ActorClaims            *domain.TokenClaims
	Meta                   ActorMeta
}

// ProposePlanRequest defines inputs to submit or revise a plan proposal for HITL-1 review.
type ProposePlanRequest struct {
	IntentID               string
	PlanMarkdown           string
	PlanStructuredJSON     string
	AcceptanceCriteriaJSON *string
	ActorUserID            string
	ActorAgentID           *string
	ActorClaims            *domain.TokenClaims
	Meta                   ActorMeta
}

// PlanDecisionRequest defines inputs for the Human-Only HITL-1 plan gate decision.
type PlanDecisionRequest struct {
	RepoID            string
	IntentID          string
	ActorUserID       string
	ActorClaims       *domain.TokenClaims
	Decision          domain.PlanDecisionValue
	PlanVersion       int
	Comment           string
	GrantTokenUnlock  bool
	TokenIDToUnlock   *string
	ApprovedPathGlobs []string
	Meta              ActorMeta
}

// PlanDecisionResult summarizes the outcome of DecidePlan.
type PlanDecisionResult struct {
	Intent        *domain.Intent          `json:"intent"`
	UnlockedToken *domain.CapabilityToken `json:"unlocked_token,omitempty"`
	RevokedTokens bool                    `json:"revoked_tokens,omitempty"`
}

// CreateIntent creates a new Intent in draft status. Untrusted external origins
// automatically mark intent.IsTainted=true (and taint an agent caller token if clean)
// and emit an audit trail entry.
func (s *Service) CreateIntent(ctx context.Context, req CreateIntentRequest) (*domain.Intent, error) {
	if strings.TrimSpace(req.RepoID) == "" {
		return nil, fmt.Errorf("%w: repo_id is required", domain.ErrInvalidInput)
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		return nil, fmt.Errorf("%w: title is required", domain.ErrInvalidInput)
	}

	origin := req.OriginKind
	if origin == "" {
		if req.ActorClaims != nil && req.ActorClaims.TokenKind == domain.TokenKindAgentCapability {
			origin = domain.IntentOriginMCP
		} else {
			origin = domain.IntentOriginWebUI
		}
	}
	if !origin.Valid() {
		return nil, fmt.Errorf("%w: invalid origin_kind %q", domain.ErrInvalidInput, origin)
	}
	if req.TrustTier != "" && !req.TrustTier.Valid() {
		return nil, fmt.Errorf("%w: invalid trust_tier %q", domain.ErrInvalidInput, req.TrustTier)
	}

	acceptanceJSON, err := normalizeJSONObject(req.AcceptanceCriteriaJSON, "acceptance_criteria_json")
	if err != nil {
		return nil, err
	}

	if _, _, err := s.resolveRepoAndPolicy(ctx, req.RepoID); err != nil {
		return nil, err
	}

	actorUserID := strings.TrimSpace(req.CreatedByUserID)
	var actorAgentID *string
	var capabilityTokenID *string

	if req.ActorClaims != nil {
		if actorUserID == "" {
			actorUserID = strings.TrimSpace(req.ActorClaims.OperatorID)
		} else if actorUserID != strings.TrimSpace(req.ActorClaims.OperatorID) {
			return nil, fmt.Errorf("%w: created_by_user_id does not match token operator", domain.ErrForbidden)
		}
		if req.ActorClaims.TokenID != "" {
			tid := req.ActorClaims.TokenID
			capabilityTokenID = &tid
		}
		if req.ActorClaims.TokenKind == domain.TokenKindAgentCapability {
			if err := s.auth.AuthorizeToolOrAction(ctx, req.ActorClaims, auth.ActionAuthRequest{
				Action:          auth.ActionProposePlan,
				RequiredScope:   domain.ScopeWriteIntentPlan,
				TargetRepoID:    req.RepoID,
				UntrustedSource: req.UntrustedSource,
				ClientIP:        req.Meta.ClientIP,
				RequestID:       req.Meta.RequestID,
			}); err != nil {
				return nil, err
			}
			if req.ActorClaims.AgentIdentityID != "" {
				aid := req.ActorClaims.AgentIdentityID
				actorAgentID = &aid
			}
		}
	}
	if actorUserID == "" {
		return nil, fmt.Errorf("%w: created_by_user_id is required", domain.ErrInvalidInput)
	}
	user, err := s.store.GetUserByID(ctx, actorUserID)
	if err != nil {
		return nil, err
	}
	if !user.IsActive {
		return nil, fmt.Errorf("%w: user %s is inactive", domain.ErrForbidden, actorUserID)
	}

	var assignedAgentID *string
	if req.AssignedAgentID != nil && strings.TrimSpace(*req.AssignedAgentID) != "" {
		aid := strings.TrimSpace(*req.AssignedAgentID)
		ag, err := s.store.GetAgentIdentityByID(ctx, aid)
		if err != nil {
			return nil, err
		}
		if !ag.IsActive {
			return nil, fmt.Errorf("%w: assigned agent %s is inactive", domain.ErrForbidden, aid)
		}
		assignedAgentID = &aid
	} else if actorAgentID != nil {
		assignedAgentID = actorAgentID
	}

	isTainted := req.IsTainted ||
		origin == domain.IntentOriginExternalIssue ||
		req.TrustTier == domain.TrustTierUntrustedExternal ||
		(req.ActorClaims != nil && req.ActorClaims.IsTainted())

	if isTainted && req.ActorClaims != nil && req.ActorClaims.TokenKind == domain.TokenKindAgentCapability && !req.ActorClaims.IsTainted() {
		reason := strings.TrimSpace(req.UntrustedSource)
		if reason == "" {
			reason = fmt.Sprintf("created tainted intent from origin=%s trust_tier=%s", origin, req.TrustTier)
		}
		if err := s.auth.MarkTainted(ctx, req.ActorClaims.TokenID, domain.TaintTainted, reason, auth.AuditMeta{
			ClientIP:  req.Meta.ClientIP,
			RequestID: req.Meta.RequestID,
		}); err != nil {
			return nil, err
		}
	}

	now := s.nowUTC()
	var extRef *string
	if req.ExternalRef != nil {
		extRef = ptrIfNonEmpty(*req.ExternalRef)
	}

	intent := domain.Intent{
		ID:                     domain.MustNewID(),
		RepoID:                 req.RepoID,
		Title:                  title,
		SpecMarkdown:           req.SpecMarkdown,
		OriginKind:             origin,
		ExternalRef:            extRef,
		Status:                 domain.IntentDraft,
		PlanMarkdown:           "",
		PlanStructuredJSON:     "{}",
		PlanDigestSHA256:       nil,
		PlanVersion:            0,
		CreatedByUserID:        actorUserID,
		AssignedAgentID:        assignedAgentID,
		AcceptanceCriteriaJSON: acceptanceJSON,
		IsTainted:              isTainted,
		CreatedAt:              now,
		UpdatedAt:              now,
	}

	err = s.store.WithTx(ctx, func(tx domain.Store) error {
		if err := tx.CreateIntent(ctx, &intent); err != nil {
			return err
		}
		severity := domain.AuditSeverityInfo
		if intent.IsTainted {
			severity = domain.AuditSeverityWarning
		}
		s.appendAudit(ctx, tx, domain.AuditEvent{
			RepoID:            &intent.RepoID,
			ActorUserID:       &actorUserID,
			ActorAgentID:      actorAgentID,
			CapabilityTokenID: capabilityTokenID,
			EventType:         "hitl.intent_created",
			Severity:          severity,
			ResourceType:      "intent",
			ResourceID:        &intent.ID,
			Outcome:           domain.AuditOutcomeSucceeded,
			ClientIP:          ptrIfNonEmpty(req.Meta.ClientIP),
			RequestID:         ptrIfNonEmpty(req.Meta.RequestID),
			MetadataJSON: marshalMetadata(map[string]any{
				"origin_kind":     intent.OriginKind,
				"trust_tier":      req.TrustTier,
				"is_tainted":      intent.IsTainted,
				"external_ref":    intent.ExternalRef,
				"untrusted_src":   req.UntrustedSource,
				"sequence_no":     intent.SequenceNo,
				"initial_status":  intent.Status,
			}),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &intent, nil
}

// ProposePlan transitions an Intent from draft (or updates an already plan_pending
// proposal) into plan_pending, computes plan_digest_sha256, and atomically
// increments plan_version via the store optimistic lock.
func (s *Service) ProposePlan(ctx context.Context, req ProposePlanRequest) (*domain.Intent, error) {
	if strings.TrimSpace(req.IntentID) == "" {
		return nil, fmt.Errorf("%w: intent_id is required", domain.ErrInvalidInput)
	}
	if strings.TrimSpace(req.PlanMarkdown) == "" {
		return nil, fmt.Errorf("%w: plan_markdown is required", domain.ErrInvalidInput)
	}

	structuredJSON, err := normalizeJSONObject(req.PlanStructuredJSON, "plan_structured_json")
	if err != nil {
		return nil, err
	}
	var acceptanceUpdate *string
	if req.AcceptanceCriteriaJSON != nil {
		normalized, err := normalizeJSONObject(*req.AcceptanceCriteriaJSON, "acceptance_criteria_json")
		if err != nil {
			return nil, err
		}
		acceptanceUpdate = &normalized
	}

	intent, err := s.store.GetIntentByID(ctx, req.IntentID)
	if err != nil {
		return nil, err
	}

	actorUserID := strings.TrimSpace(req.ActorUserID)
	var actorAgentID *string
	var capabilityTokenID *string

	if req.ActorClaims != nil {
		if actorUserID == "" {
			actorUserID = strings.TrimSpace(req.ActorClaims.OperatorID)
		} else if actorUserID != strings.TrimSpace(req.ActorClaims.OperatorID) {
			return nil, fmt.Errorf("%w: actor_user_id does not match token operator", domain.ErrForbidden)
		}
		if req.ActorClaims.TokenID != "" {
			tid := req.ActorClaims.TokenID
			capabilityTokenID = &tid
		}
		if req.ActorClaims.TokenKind == domain.TokenKindAgentCapability {
			if req.ActorAgentID != nil && strings.TrimSpace(*req.ActorAgentID) != "" &&
				strings.TrimSpace(*req.ActorAgentID) != req.ActorClaims.AgentIdentityID {
				return nil, fmt.Errorf("%w: actor_agent_id does not match capability token identity", domain.ErrForbidden)
			}
			if err := s.auth.AuthorizeToolOrAction(ctx, req.ActorClaims, auth.ActionAuthRequest{
				Action:         auth.ActionProposePlan,
				RequiredScope:  domain.ScopeWriteIntentPlan,
				TargetRepoID:   intent.RepoID,
				TargetIntentID: intent.ID,
				ClientIP:       req.Meta.ClientIP,
				RequestID:      req.Meta.RequestID,
			}); err != nil {
				return nil, err
			}
			if req.ActorClaims.AgentIdentityID != "" {
				aid := req.ActorClaims.AgentIdentityID
				actorAgentID = &aid
			}
		}
	} else {
		if req.ActorAgentID != nil && strings.TrimSpace(*req.ActorAgentID) != "" {
			aid := strings.TrimSpace(*req.ActorAgentID)
			ag, err := s.store.GetAgentIdentityByID(ctx, aid)
			if err != nil {
				return nil, err
			}
			if !ag.IsActive {
				return nil, fmt.Errorf("%w: agent %s is inactive", domain.ErrForbidden, aid)
			}
			actorAgentID = &aid
		}
	}

	if actorUserID == "" {
		return nil, fmt.Errorf("%w: actor_user_id is required", domain.ErrInvalidInput)
	}
	user, err := s.store.GetUserByID(ctx, actorUserID)
	if err != nil {
		return nil, err
	}
	if !user.IsActive {
		return nil, fmt.Errorf("%w: user %s is inactive", domain.ErrForbidden, actorUserID)
	}

	digest := computePlanDigest(req.PlanMarkdown, structuredJSON)
	now := s.nowUTC()

	var updated *domain.Intent
	err = s.store.WithTx(ctx, func(tx domain.Store) error {
		latest, err := tx.GetIntentByID(ctx, req.IntentID)
		if err != nil {
			return err
		}
		if latest.Status != domain.IntentDraft && latest.Status != domain.IntentPlanPending {
			return fmt.Errorf("%w: intent %s in status %s cannot propose plan", domain.ErrInvalidTransition, latest.ID, latest.Status)
		}
		if latest.Status == domain.IntentDraft && !domain.CanTransitionIntent(latest.Status, domain.IntentPlanPending) {
			return fmt.Errorf("%w: cannot transition intent %s from %s to plan_pending", domain.ErrInvalidTransition, latest.ID, latest.Status)
		}

		// Keep latest.PlanVersion at the loaded DB value so tx.UpdateIntent validates
		// optimistic concurrency and atomically increments plan_version in SQLite.
		latest.Status = domain.IntentPlanPending
		latest.PlanMarkdown = req.PlanMarkdown
		latest.PlanStructuredJSON = structuredJSON
		latest.PlanDigestSHA256 = &digest
		latest.PlanProposedByAgentID = actorAgentID
		latest.PlanProposedAt = &now
		if acceptanceUpdate != nil {
			latest.AcceptanceCriteriaJSON = *acceptanceUpdate
		}
		latest.UpdatedAt = now

		if err := tx.UpdateIntent(ctx, latest); err != nil {
			return err
		}
		updated = latest

		s.appendAudit(ctx, tx, domain.AuditEvent{
			RepoID:            &latest.RepoID,
			ActorUserID:       &actorUserID,
			ActorAgentID:      actorAgentID,
			CapabilityTokenID: capabilityTokenID,
			EventType:         "hitl.plan_proposed",
			Severity:          domain.AuditSeverityInfo,
			ResourceType:      "intent",
			ResourceID:        &latest.ID,
			Outcome:           domain.AuditOutcomeSucceeded,
			ClientIP:          ptrIfNonEmpty(req.Meta.ClientIP),
			RequestID:         ptrIfNonEmpty(req.Meta.RequestID),
			MetadataJSON: marshalMetadata(map[string]any{
				"plan_version":       latest.PlanVersion,
				"plan_digest_sha256": digest,
			}),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}

	var planNotify []string
	if actorAgentID != nil || updated.CreatedByUserID != actorUserID {
		if strings.TrimSpace(updated.CreatedByUserID) != "" {
			planNotify = []string{updated.CreatedByUserID}
		}
	}
	s.emitEvent(
		ctx,
		events.Event{
			Type:   events.EventIntentPlanPending,
			RepoID: updated.RepoID,
			Payload: map[string]any{
				"intent_id":          updated.ID,
				"sequence_no":        updated.SequenceNo,
				"title":              updated.Title,
				"plan_version":       updated.PlanVersion,
				"plan_digest_sha256": digest,
				"actor_user_id":      actorUserID,
				"actor_agent_id":     actorAgentID,
			},
		},
		planNotify,
		fmt.Sprintf("Plan v%d pending approval: %s", updated.PlanVersion, updated.Title),
		"A plan proposal is ready for HITL-1 human approval.",
		"intent",
		updated.ID,
	)

	return updated, nil
}

// DecidePlan executes the strictly Human-Only HITL-1 Plan Gate decision
// (approve | request_revision | abandon) with optimistic version locking on
// plan_version and optional capability token write-scope unlocking on approve.
func (s *Service) DecidePlan(ctx context.Context, req PlanDecisionRequest) (*PlanDecisionResult, error) {
	if strings.TrimSpace(req.IntentID) == "" {
		return nil, fmt.Errorf("%w: intent_id is required", domain.ErrInvalidInput)
	}
	if !req.Decision.Valid() {
		return nil, fmt.Errorf("%w: invalid plan decision %q", domain.ErrInvalidInput, req.Decision)
	}
	if req.PlanVersion < 1 {
		return nil, fmt.Errorf("%w: plan_version must be >= 1", domain.ErrInvalidInput)
	}

	intent, err := s.store.GetIntentByID(ctx, req.IntentID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.RepoID) != "" && intent.RepoID != strings.TrimSpace(req.RepoID) {
		return nil, fmt.Errorf("%w: intent %s not found in repository %s", domain.ErrNotFound, intent.ID, req.RepoID)
	}

	// Strictly Human-Only: reject agent capability tokens with security audit log.
	humanUser, err := s.resolveHumanActor(
		ctx,
		req.ActorUserID,
		req.ActorClaims,
		"hitl.plan_decision_denied",
		"intent",
		&intent.ID,
		&intent.RepoID,
		req.Meta,
	)
	if err != nil {
		return nil, err
	}

	if intent.Status != domain.IntentPlanPending {
		return nil, fmt.Errorf("%w: intent %s status is %s, expected plan_pending", domain.ErrInvalidTransition, intent.ID, intent.Status)
	}
	if req.PlanVersion != intent.PlanVersion {
		return nil, fmt.Errorf("%w: plan_version mismatch: got %d, current %d", domain.ErrConflict, req.PlanVersion, intent.PlanVersion)
	}

	var targetStatus domain.IntentStatus
	var auditEventType string
	switch req.Decision {
	case domain.PlanDecisionApprove:
		targetStatus = domain.IntentPlanApproved
		auditEventType = "hitl.plan_approved"
	case domain.PlanDecisionRequestRevision:
		targetStatus = domain.IntentDraft
		auditEventType = "hitl.plan_revision_requested"
	case domain.PlanDecisionAbandon:
		targetStatus = domain.IntentAbandoned
		auditEventType = "hitl.plan_abandoned"
	default:
		return nil, fmt.Errorf("%w: unsupported plan decision %q", domain.ErrInvalidInput, req.Decision)
	}
	if !domain.CanTransitionIntent(intent.Status, targetStatus) {
		return nil, fmt.Errorf("%w: cannot transition intent %s from %s to %s", domain.ErrInvalidTransition, intent.ID, intent.Status, targetStatus)
	}

	var unlockToken *domain.CapabilityToken
	var unlockScopes []domain.Scope
	var unlockGlobs []string
	if req.Decision == domain.PlanDecisionApprove && req.GrantTokenUnlock {
		if req.TokenIDToUnlock == nil || strings.TrimSpace(*req.TokenIDToUnlock) == "" {
			return nil, fmt.Errorf("%w: token_id_to_unlock is required when grant_token_unlock is true", domain.ErrInvalidInput)
		}
		tokID := strings.TrimSpace(*req.TokenIDToUnlock)
		tok, err := s.store.GetTokenByID(ctx, tokID)
		if err != nil {
			return nil, err
		}
		if tok.TokenKind != domain.TokenKindAgentCapability {
			return nil, fmt.Errorf("%w: only agent capability tokens can be unlocked by plan approval", domain.ErrInvalidInput)
		}
		if tok.RevokedAt != nil {
			return nil, fmt.Errorf("%w: cannot unlock revoked token %s", domain.ErrTokenRevoked, tok.ID)
		}
		if tok.RepoID == nil || *tok.RepoID != intent.RepoID {
			return nil, fmt.Errorf("%w: token %s does not belong to intent repository %s", domain.ErrForbidden, tok.ID, intent.RepoID)
		}
		if tok.IntentID != nil && *tok.IntentID != intent.ID {
			return nil, fmt.Errorf("%w: token %s is bound to a different intent %s", domain.ErrForbidden, tok.ID, *tok.IntentID)
		}

		unlockGlobs = tok.WritePathGlobs
		if req.ApprovedPathGlobs != nil {
			if err := auth.ValidateGlobPatterns(req.ApprovedPathGlobs); err != nil {
				return nil, err
			}
			unlockGlobs = slices.Clone(req.ApprovedPathGlobs)
		} else if len(unlockGlobs) > 0 {
			if err := auth.ValidateGlobPatterns(unlockGlobs); err != nil {
				return nil, err
			}
		}

		unlockScopes = appendUniqueScope(tok.Scopes, domain.ScopeWriteChanges)
		unlockToken = tok
	}

	now := s.nowUTC()
	result := &PlanDecisionResult{}
	var patTokenID *string
	if req.ActorClaims != nil && req.ActorClaims.TokenID != "" {
		tid := req.ActorClaims.TokenID
		patTokenID = &tid
	}

	err = s.store.WithTx(ctx, func(tx domain.Store) error {
		latest, err := tx.GetIntentByID(ctx, req.IntentID)
		if err != nil {
			return err
		}
		if latest.Status != domain.IntentPlanPending {
			return fmt.Errorf("%w: intent %s status changed concurrently to %s", domain.ErrConflict, latest.ID, latest.Status)
		}
		if latest.PlanVersion != req.PlanVersion {
			return fmt.Errorf("%w: plan_version changed concurrently: got %d, current %d", domain.ErrConflict, req.PlanVersion, latest.PlanVersion)
		}

		latest.Status = targetStatus
		latest.UpdatedAt = now
		if req.Decision == domain.PlanDecisionApprove {
			latest.PlanApprovedByUserID = &humanUser.ID
			latest.PlanApprovedAt = &now
		}

		if err := tx.UpdateIntent(ctx, latest); err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return fmt.Errorf("%w: intent update conflict", domain.ErrConflict)
			}
			return err
		}
		result.Intent = latest

		if unlockToken != nil {
			if err := tx.UpdateTokenPlanUnlock(ctx, unlockToken.ID, unlockScopes, unlockGlobs); err != nil {
				return err
			}
			reloadedTok, err := tx.GetTokenByID(ctx, unlockToken.ID)
			if err != nil {
				return err
			}
			result.UnlockedToken = reloadedTok
			s.appendAudit(ctx, tx, domain.AuditEvent{
				RepoID:            &latest.RepoID,
				ActorUserID:       &humanUser.ID,
				ActorAgentID:      unlockToken.AgentIdentityID,
				CapabilityTokenID: &unlockToken.ID,
				EventType:         "token.plan_unlocked",
				Severity:          domain.AuditSeverityInfo,
				ResourceType:      "capability_token",
				ResourceID:        &unlockToken.ID,
				Outcome:           domain.AuditOutcomeSucceeded,
				ClientIP:          ptrIfNonEmpty(req.Meta.ClientIP),
				RequestID:         ptrIfNonEmpty(req.Meta.RequestID),
				MetadataJSON: marshalMetadata(map[string]any{
					"intent_id":           latest.ID,
					"plan_version":        latest.PlanVersion,
					"unlocked_scopes":     unlockScopes,
					"approved_path_globs": unlockGlobs,
				}),
			})
		}

		if req.Decision == domain.PlanDecisionAbandon {
			if err := tx.RevokeTokensByIntent(ctx, latest.ID, now); err != nil {
				return err
			}
			result.RevokedTokens = true
		}

		s.appendAudit(ctx, tx, domain.AuditEvent{
			RepoID:            &latest.RepoID,
			ActorUserID:       &humanUser.ID,
			CapabilityTokenID: patTokenID,
			EventType:         auditEventType,
			Severity:          domain.AuditSeverityInfo,
			ResourceType:      "intent",
			ResourceID:        &latest.ID,
			Outcome:           domain.AuditOutcomeSucceeded,
			ClientIP:          ptrIfNonEmpty(req.Meta.ClientIP),
			RequestID:         ptrIfNonEmpty(req.Meta.RequestID),
			MetadataJSON: marshalMetadata(map[string]any{
				"decision":           req.Decision,
				"plan_version":       latest.PlanVersion,
				"plan_digest_sha256": latest.PlanDigestSHA256,
				"comment":            req.Comment,
				"grant_token_unlock": req.GrantTokenUnlock,
				"revoked_tokens":     result.RevokedTokens,
			}),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}

	var evType string
	var notifTitle string
	switch req.Decision {
	case domain.PlanDecisionApprove:
		evType = events.EventIntentPlanApproved
		notifTitle = fmt.Sprintf("Plan approved: %s", result.Intent.Title)
	case domain.PlanDecisionRequestRevision:
		evType = events.EventIntentPlanRevised
		notifTitle = fmt.Sprintf("Plan revision requested: %s", result.Intent.Title)
	case domain.PlanDecisionAbandon:
		evType = events.EventIntentPlanAbandoned
		notifTitle = fmt.Sprintf("Intent abandoned: %s", result.Intent.Title)
	}
	if evType != "" {
		s.emitEvent(
			ctx,
			events.Event{
				Type:   evType,
				RepoID: result.Intent.RepoID,
				Payload: map[string]any{
					"intent_id":          result.Intent.ID,
					"sequence_no":        result.Intent.SequenceNo,
					"title":              result.Intent.Title,
					"decision":           string(req.Decision),
					"status":             string(result.Intent.Status),
					"plan_version":       result.Intent.PlanVersion,
					"actor_user_id":      humanUser.ID,
					"comment":            req.Comment,
					"grant_token_unlock": req.GrantTokenUnlock,
					"revoked_tokens":     result.RevokedTokens,
				},
			},
			notifyIfDifferent(result.Intent.CreatedByUserID, humanUser.ID),
			notifTitle,
			req.Comment,
			"intent",
			result.Intent.ID,
		)
	}

	return result, nil
}

func computePlanDigest(markdown, compactStructuredJSON string) string {
	h := sha256.New()
	h.Write([]byte(strings.ReplaceAll(strings.TrimSpace(markdown), "\r\n", "\n")))
	h.Write([]byte{0})
	h.Write([]byte(compactStructuredJSON))
	return hex.EncodeToString(h.Sum(nil))
}

func appendUniqueScope(existing []domain.Scope, add domain.Scope) []domain.Scope {
	out := make([]domain.Scope, 0, len(existing)+1)
	seen := make(map[domain.Scope]struct{}, len(existing)+1)
	for _, sc := range existing {
		if _, ok := seen[sc]; !ok {
			seen[sc] = struct{}{}
			out = append(out, sc)
		}
	}
	if _, ok := seen[add]; !ok {
		out = append(out, add)
	}
	return out
}
