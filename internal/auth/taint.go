package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/lska367/verset/internal/domain"
)

// ActionKind enumerates protected control-plane and MCP operations evaluated by the
// zero-trust policy engine.
type ActionKind string

const (
	ActionReadRepo            ActionKind = "read_repo"
	ActionReadExternalContext ActionKind = "read_external_context"
	ActionProposePlan         ActionKind = "propose_plan"
	ActionWriteFiles          ActionKind = "write_files"
	ActionTriggerVerification ActionKind = "trigger_verification"
	ActionReportTelemetry     ActionKind = "report_telemetry"
	ActionSubmitReview        ActionKind = "submit_review"
	ActionOutboundWebhook     ActionKind = "outbound_webhook"
)

// ActionAuthRequest captures the full authorization context for a single tool or API action.
type ActionAuthRequest struct {
	Action           ActionKind
	RequiredScope    domain.Scope
	TargetRepoID     string
	TargetIntentID   string
	WritePaths       []string
	RunnerKind       domain.RunnerKind
	NetworkMode      domain.NetworkPolicy
	InputTokenDelta  int64
	OutputTokenDelta int64
	CostUSDDelta     float64
	UntrustedSource  string
	ClientIP         string
	RequestID        string
}

// AuditMeta carries optional request provenance attached to audit ledger records.
type AuditMeta struct {
	ClientIP  string
	RequestID string
}

// MarkTainted transitions a capability token monotonically into tainted or quarantined state
// and writes an audit_events record. Quarantine cannot be downgraded back to tainted.
func (s *TokenService) MarkTainted(ctx context.Context, tokenID string, state domain.TaintState, reason string, meta AuditMeta) error {
	if !domain.ValidateUUIDv7(tokenID) {
		return fmt.Errorf("%w: invalid token_id %q", domain.ErrInvalidInput, tokenID)
	}
	if state != domain.TaintTainted && state != domain.TaintQuarantined {
		return fmt.Errorf("%w: taint transition must target tainted or quarantined, got %q", domain.ErrInvalidInput, state)
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "untrusted_external_input"
	}

	tok, err := s.tokens.GetTokenByID(ctx, tokenID)
	if err != nil {
		return err
	}

	effectiveState := state
	if tok.TaintState == domain.TaintQuarantined {
		effectiveState = domain.TaintQuarantined
	}

	now := s.nowUTC()
	if err := s.tokens.MarkTokenTainted(ctx, tok.ID, effectiveState, reason, now); err != nil {
		return err
	}

	_ = s.appendAudit(ctx, auditRecord{
		repoID:            tok.RepoID,
		actorUserID:       &tok.OperatorID,
		actorAgentID:      tok.AgentIdentityID,
		capabilityTokenID: &tok.ID,
		eventType:         "policy.session_tainted",
		severity:          domain.AuditSeverityWarning,
		resourceType:      "capability_token",
		resourceID:        &tok.ID,
		outcome:           domain.AuditOutcomeSucceeded,
		meta:              meta,
		details: map[string]any{
			"previous_taint_state": string(tok.TaintState),
			"new_taint_state":      string(effectiveState),
			"reason":               reason,
		},
	})
	return nil
}

// UntaintByHuman clears a capability token's taint state. Only an active human user
// (authorized operator, repository owner, or admin) may invoke this after reviewing
// the untrusted input; agent tokens must never reach this operation.
func (s *TokenService) UntaintByHuman(ctx context.Context, actorUserID, tokenID, justification string, meta AuditMeta) error {
	if !domain.ValidateUUIDv7(actorUserID) || !domain.ValidateUUIDv7(tokenID) {
		return fmt.Errorf("%w: invalid user_id or token_id", domain.ErrInvalidInput)
	}
	justification = strings.TrimSpace(justification)
	if justification == "" {
		return fmt.Errorf("%w: untaint justification is required", domain.ErrInvalidInput)
	}

	actor, err := s.users.GetUserByID(ctx, actorUserID)
	if err != nil {
		return err
	}
	if !actor.IsActive {
		return fmt.Errorf("%w: inactive user cannot untaint token", domain.ErrForbidden)
	}

	tok, err := s.tokens.GetTokenByID(ctx, tokenID)
	if err != nil {
		return err
	}

	allowed := actor.Role == domain.UserRoleAdmin || actor.ID == tok.OperatorID
	if !allowed && tok.RepoID != nil && s.repos != nil {
		repo, repoErr := s.repos.GetRepositoryByID(ctx, *tok.RepoID)
		if repoErr == nil && repo.OwnerID == actor.ID {
			allowed = true
		}
	}
	if !allowed {
		_ = s.appendAudit(ctx, auditRecord{
			repoID:            tok.RepoID,
			actorUserID:       &actor.ID,
			actorAgentID:      tok.AgentIdentityID,
			capabilityTokenID: &tok.ID,
			eventType:         "policy.untaint_denied",
			severity:          domain.AuditSeveritySecurityBlock,
			resourceType:      "capability_token",
			resourceID:        &tok.ID,
			outcome:           domain.AuditOutcomeDenied,
			meta:              meta,
			details: map[string]any{
				"reason": "actor_not_authorized_to_untaint",
			},
		})
		return fmt.Errorf("%w: user %s is not authorized to untaint token %s", domain.ErrForbidden, actor.ID, tok.ID)
	}

	if err := s.tokens.UntaintToken(ctx, tok.ID); err != nil {
		return err
	}

	_ = s.appendAudit(ctx, auditRecord{
		repoID:            tok.RepoID,
		actorUserID:       &actor.ID,
		actorAgentID:      tok.AgentIdentityID,
		capabilityTokenID: &tok.ID,
		eventType:         "policy.session_untainted",
		severity:          domain.AuditSeverityInfo,
		resourceType:      "capability_token",
		resourceID:        &tok.ID,
		outcome:           domain.AuditOutcomeSucceeded,
		meta:              meta,
		details: map[string]any{
			"previous_taint_state": string(tok.TaintState),
			"previous_taint_reason": derefString(tok.TaintReason),
			"justification":        justification,
		},
	})
	return nil
}

// AuthorizeToolOrAction enforces single-repo scoping, intent binding, scope checks,
// Lethal-Trifecta taint isolation, write path globs, plan gate, and token/verification budgets.
// All denials are atomically recorded to audit_events.
func (s *TokenService) AuthorizeToolOrAction(ctx context.Context, claims *domain.TokenClaims, req ActionAuthRequest) error {
	if claims == nil {
		return fmt.Errorf("%w: missing token claims", domain.ErrTokenInvalid)
	}
	if claims.TokenKind != domain.TokenKindAgentCapability {
		return fmt.Errorf("%w: action requires agent capability token", domain.ErrForbidden)
	}

	meta := AuditMeta{ClientIP: req.ClientIP, RequestID: req.RequestID}
	repoIDPtr := nonEmptyPtr(claims.RepoID)
	agentIDPtr := nonEmptyPtr(claims.AgentIdentityID)
	tokenIDPtr := nonEmptyPtr(claims.TokenID)

	// Refresh persisted token state so taint, untaint, scope, and revocation changes take effect
	// immediately even under stateless MCP 2026-07-28 requests.
	persisted, err := s.refreshAgentClaims(ctx, claims, string(req.Action), meta)
	if err != nil {
		return err
	}

	// 1. Cross-repo private read/write isolation (Lethal Trifecta Leg 1).
	if req.TargetRepoID != "" && req.TargetRepoID != claims.RepoID {
		_ = s.appendAudit(ctx, auditRecord{
			repoID:            repoIDPtr,
			actorUserID:       &claims.OperatorID,
			actorAgentID:      agentIDPtr,
			capabilityTokenID: tokenIDPtr,
			eventType:         "policy.cross_repo_blocked",
			severity:          domain.AuditSeveritySecurityBlock,
			resourceType:      "repository",
			resourceID:        &req.TargetRepoID,
			outcome:           domain.AuditOutcomeDenied,
			meta:              meta,
			details: map[string]any{
				"bound_repo_id":  claims.RepoID,
				"target_repo_id": req.TargetRepoID,
				"action":         string(req.Action),
			},
		})
		return fmt.Errorf("%w: token bound to repo %s cannot access repo %s", domain.ErrForbidden, claims.RepoID, req.TargetRepoID)
	}

	// 2. Intent scope isolation if token is pinned to a specific intent_id.
	if claims.IntentID != nil && *claims.IntentID != "" && req.TargetIntentID != "" && req.TargetIntentID != *claims.IntentID {
		_ = s.appendAudit(ctx, auditRecord{
			repoID:            repoIDPtr,
			actorUserID:       &claims.OperatorID,
			actorAgentID:      agentIDPtr,
			capabilityTokenID: tokenIDPtr,
			eventType:         "policy.intent_scope_denied",
			severity:          domain.AuditSeveritySecurityBlock,
			resourceType:      "intent",
			resourceID:        &req.TargetIntentID,
			outcome:           domain.AuditOutcomeDenied,
			meta:              meta,
			details: map[string]any{
				"bound_intent_id":  *claims.IntentID,
				"target_intent_id": req.TargetIntentID,
				"action":           string(req.Action),
			},
		})
		return fmt.Errorf("%w: token bound to intent %s cannot access intent %s", domain.ErrForbidden, *claims.IntentID, req.TargetIntentID)
	}

	// 3. Required Scope validation.
	requiredScope := req.RequiredScope
	if requiredScope == "" {
		requiredScope = defaultScopeForAction(req.Action)
	}
	if requiredScope != "" && !claims.HasScope(requiredScope) {
		_ = s.appendAudit(ctx, auditRecord{
			repoID:            repoIDPtr,
			actorUserID:       &claims.OperatorID,
			actorAgentID:      agentIDPtr,
			capabilityTokenID: tokenIDPtr,
			eventType:         "policy.scope_denied",
			severity:          domain.AuditSeveritySecurityBlock,
			resourceType:      "capability_token",
			resourceID:        tokenIDPtr,
			outcome:           domain.AuditOutcomeDenied,
			meta:              meta,
			details: map[string]any{
				"required_scope": string(requiredScope),
				"action":         string(req.Action),
			},
		})
		return fmt.Errorf("%w: missing required scope %q", domain.ErrForbidden, requiredScope)
	}

	// 4. Propagate taint if targeting a tainted intent or untrusted input source BEFORE
	// evaluating write/verify/egress gates (Lethal Trifecta Leg 2).
	taintReason := strings.TrimSpace(req.UntrustedSource)
	effectiveIntentID := req.TargetIntentID
	if effectiveIntentID == "" && claims.IntentID != nil {
		effectiveIntentID = *claims.IntentID
	}
	var loadedIntent *domain.Intent
	if effectiveIntentID != "" && s.intents != nil {
		intent, err := s.intents.GetIntentByID(ctx, effectiveIntentID)
		if err != nil {
			return err
		}
		if intent.RepoID != claims.RepoID {
			return fmt.Errorf("%w: intent %s does not belong to repo %s", domain.ErrForbidden, intent.ID, claims.RepoID)
		}
		loadedIntent = intent
		if taintReason == "" && intent.IsTainted {
			taintReason = "read_untrusted:intent:" + intent.ID
		}
	}
	if taintReason != "" && claims.TokenID != "" && s.tokens != nil {
		if err := s.MarkTainted(ctx, claims.TokenID, domain.TaintTainted, taintReason, meta); err != nil {
			return err
		}
		claims.TaintState = domain.TaintTainted
		claims.TaintReason = taintReason
	}

	// 5. Quarantined sessions disallow all state mutations, verifications, and outbound calls.
	if claims.TaintState == domain.TaintQuarantined && req.Action != ActionReadRepo {
		_ = s.appendAudit(ctx, auditRecord{
			repoID:            repoIDPtr,
			actorUserID:       &claims.OperatorID,
			actorAgentID:      agentIDPtr,
			capabilityTokenID: tokenIDPtr,
			eventType:         "policy.quarantine_blocked",
			severity:          domain.AuditSeveritySecurityBlock,
			resourceType:      "capability_token",
			resourceID:        tokenIDPtr,
			outcome:           domain.AuditOutcomeDenied,
			meta:              meta,
			details:           map[string]any{"action": string(req.Action)},
		})
		return fmt.Errorf("%w: quarantined session blocks action %s", domain.ErrTaintedForbidden, req.Action)
	}

	// 6. Outbound webhook / verification runner & network policy checks under taint (Lethal Trifecta Leg 3).
	if req.Action == ActionOutboundWebhook ||
		(req.Action == ActionTriggerVerification && req.RunnerKind == domain.RunnerExternalWebhook) {
		if claims.IsTainted() {
			_ = s.appendAudit(ctx, auditRecord{
				repoID:            repoIDPtr,
				actorUserID:       &claims.OperatorID,
				actorAgentID:      agentIDPtr,
				capabilityTokenID: tokenIDPtr,
				eventType:         "policy.taint_blocked",
				severity:          domain.AuditSeveritySecurityBlock,
				resourceType:      "capability_token",
				resourceID:        tokenIDPtr,
				outcome:           domain.AuditOutcomeDenied,
				meta:              meta,
				details: map[string]any{
					"action":      string(req.Action),
					"runner_kind": string(req.RunnerKind),
					"taint_state": string(claims.TaintState),
					"reason":      "outbound_blocked_under_taint",
				},
			})
			return fmt.Errorf("%w: external_webhook/outbound action blocked for tainted session", domain.ErrTaintedForbidden)
		}
	}

	if req.Action == ActionTriggerVerification {
		if claims.IsTainted() && req.NetworkMode == domain.NetworkPolicyAllowlistProxy {
			_ = s.appendAudit(ctx, auditRecord{
				repoID:            repoIDPtr,
				actorUserID:       &claims.OperatorID,
				actorAgentID:      agentIDPtr,
				capabilityTokenID: tokenIDPtr,
				eventType:         "policy.taint_blocked",
				severity:          domain.AuditSeveritySecurityBlock,
				resourceType:      "capability_token",
				resourceID:        tokenIDPtr,
				outcome:           domain.AuditOutcomeDenied,
				meta:              meta,
				details: map[string]any{
					"action":       string(req.Action),
					"network_mode": string(req.NetworkMode),
					"reason":       "egress_allowlist_blocked_under_taint",
				},
			})
			return fmt.Errorf("%w: network_mode=allowlist_proxy is forbidden under tainted session", domain.ErrTaintedForbidden)
		}
		if qStore := s.resolveQuotaStore(); qStore != nil && persisted != nil {
			if err := CheckCostQuota(ctx, qStore, persisted); err != nil {
				_ = s.appendAudit(ctx, auditRecord{
					repoID:            repoIDPtr,
					actorUserID:       &claims.OperatorID,
					actorAgentID:      agentIDPtr,
					capabilityTokenID: tokenIDPtr,
					eventType:         "policy.quota_cost_exceeded",
					severity:          domain.AuditSeverityWarning,
					resourceType:      "capability_token",
					resourceID:        tokenIDPtr,
					outcome:           domain.AuditOutcomeDenied,
					meta:              meta,
					details: map[string]any{
						"action":       string(req.Action),
						"max_cost_usd": *persisted.MaxCostUSD,
					},
				})
				return err
			}
			if err := CheckSandboxQuota(ctx, qStore, persisted); err != nil {
				_ = s.appendAudit(ctx, auditRecord{
					repoID:            repoIDPtr,
					actorUserID:       &claims.OperatorID,
					actorAgentID:      agentIDPtr,
					capabilityTokenID: tokenIDPtr,
					eventType:         "policy.quota_sandbox_exceeded",
					severity:          domain.AuditSeverityWarning,
					resourceType:      "capability_token",
					resourceID:        tokenIDPtr,
					outcome:           domain.AuditOutcomeDenied,
					meta:              meta,
					details: map[string]any{
						"action":                   string(req.Action),
						"max_concurrent_sandboxes": persisted.MaxConcurrentSandboxes,
					},
				})
				return err
			}
		}
		if claims.MaxVerificationRuns != nil && s.verifications != nil {
			count, err := s.verifications.CountVerificationRunsByToken(ctx, claims.TokenID)
			if err != nil {
				return err
			}
			if count >= *claims.MaxVerificationRuns {
				_ = s.appendAudit(ctx, auditRecord{
					repoID:            repoIDPtr,
					actorUserID:       &claims.OperatorID,
					actorAgentID:      agentIDPtr,
					capabilityTokenID: tokenIDPtr,
					eventType:         "policy.budget_exceeded",
					severity:          domain.AuditSeverityWarning,
					resourceType:      "capability_token",
					resourceID:        tokenIDPtr,
					outcome:           domain.AuditOutcomeDenied,
					meta:              meta,
					details: map[string]any{
						"budget_kind": "max_verification_runs",
						"used":        count,
						"limit":       *claims.MaxVerificationRuns,
					},
				})
				return fmt.Errorf("%w: verification run limit %d reached", domain.ErrBudgetExceeded, *claims.MaxVerificationRuns)
			}
		}
	}

	// 7. Token consumption and USD cost budget enforcement on telemetry reporting.
	if req.Action == ActionReportTelemetry {
		if qStore := s.resolveQuotaStore(); qStore != nil && persisted != nil {
			if err := CheckCostQuotaWithDelta(ctx, qStore, persisted, req.CostUSDDelta); err != nil {
				_ = s.appendAudit(ctx, auditRecord{
					repoID:            repoIDPtr,
					actorUserID:       &claims.OperatorID,
					actorAgentID:      agentIDPtr,
					capabilityTokenID: tokenIDPtr,
					eventType:         "policy.quota_cost_exceeded",
					severity:          domain.AuditSeverityWarning,
					resourceType:      "capability_token",
					resourceID:        tokenIDPtr,
					outcome:           domain.AuditOutcomeDenied,
					meta:              meta,
					details: map[string]any{
						"action":         string(req.Action),
						"cost_usd_delta": req.CostUSDDelta,
						"max_cost_usd":   *persisted.MaxCostUSD,
					},
				})
				return err
			}
		}
	}
	if req.Action == ActionReportTelemetry && claims.MaxTokenBudget != nil && s.runs != nil {
		inUsed, outUsed, _, err := s.runs.SumTokenUsageByCapabilityToken(ctx, claims.TokenID)
		if err != nil {
			return err
		}
		projected := inUsed + outUsed + req.InputTokenDelta + req.OutputTokenDelta
		if projected > *claims.MaxTokenBudget {
			_ = s.appendAudit(ctx, auditRecord{
				repoID:            repoIDPtr,
				actorUserID:       &claims.OperatorID,
				actorAgentID:      agentIDPtr,
				capabilityTokenID: tokenIDPtr,
				eventType:         "policy.budget_exceeded",
				severity:          domain.AuditSeverityWarning,
				resourceType:      "capability_token",
				resourceID:        tokenIDPtr,
				outcome:           domain.AuditOutcomeDenied,
				meta:              meta,
				details: map[string]any{
					"budget_kind": "max_token_budget",
					"projected":   projected,
					"limit":       *claims.MaxTokenBudget,
				},
			})
			return fmt.Errorf("%w: token budget %d exceeded (projected %d)", domain.ErrBudgetExceeded, *claims.MaxTokenBudget, projected)
		}
	}

	// 8. Write path enforcement + HITL-1 Plan Gate + RepoPolicy checks + USD cost quota.
	if req.Action == ActionWriteFiles {
		if qStore := s.resolveQuotaStore(); qStore != nil && persisted != nil {
			if err := CheckCostQuota(ctx, qStore, persisted); err != nil {
				_ = s.appendAudit(ctx, auditRecord{
					repoID:            repoIDPtr,
					actorUserID:       &claims.OperatorID,
					actorAgentID:      agentIDPtr,
					capabilityTokenID: tokenIDPtr,
					eventType:         "policy.quota_cost_exceeded",
					severity:          domain.AuditSeverityWarning,
					resourceType:      "capability_token",
					resourceID:        tokenIDPtr,
					outcome:           domain.AuditOutcomeDenied,
					meta:              meta,
					details: map[string]any{
						"action":       string(req.Action),
						"max_cost_usd": *persisted.MaxCostUSD,
					},
				})
				return err
			}
		}
		policy := domain.DefaultRepoPolicy()
		if s.repos != nil && claims.RepoID != "" {
			repo, err := s.repos.GetRepositoryByID(ctx, claims.RepoID)
			if err != nil {
				return err
			}
			parsed, err := repo.Policy()
			if err != nil {
				return err
			}
			policy = parsed
		}

		if policy.RequirePlanGate && s.intents != nil {
			if loadedIntent == nil {
				_ = s.appendAudit(ctx, auditRecord{
					repoID:            repoIDPtr,
					actorUserID:       &claims.OperatorID,
					actorAgentID:      agentIDPtr,
					capabilityTokenID: tokenIDPtr,
					eventType:         "policy.plan_gate_required",
					severity:          domain.AuditSeveritySecurityBlock,
					resourceType:      "intent",
					outcome:           domain.AuditOutcomeDenied,
					meta:              meta,
					details:           map[string]any{"reason": "intent_id_required_by_plan_gate"},
				})
				return fmt.Errorf("%w: %w: intent_id and plan_approved status required before write",
					domain.ErrForbidden, domain.ErrInvalidTransition)
			}
			if loadedIntent.Status != domain.IntentPlanApproved && loadedIntent.Status != domain.IntentInProgress {
				_ = s.appendAudit(ctx, auditRecord{
					repoID:            repoIDPtr,
					actorUserID:       &claims.OperatorID,
					actorAgentID:      agentIDPtr,
					capabilityTokenID: tokenIDPtr,
					eventType:         "policy.plan_gate_required",
					severity:          domain.AuditSeveritySecurityBlock,
					resourceType:      "intent",
					resourceID:        &loadedIntent.ID,
					outcome:           domain.AuditOutcomeDenied,
					meta:              meta,
					details:           map[string]any{"intent_status": string(loadedIntent.Status)},
				})
				return fmt.Errorf("%w: %w: intent %s status is %s, requires plan_approved",
					domain.ErrForbidden, domain.ErrInvalidTransition, loadedIntent.ID, loadedIntent.Status)
			}
		}

		if claims.IsTainted() && policy.RequireHITLUntaintBeforeWrite {
			_ = s.appendAudit(ctx, auditRecord{
				repoID:            repoIDPtr,
				actorUserID:       &claims.OperatorID,
				actorAgentID:      agentIDPtr,
				capabilityTokenID: tokenIDPtr,
				eventType:         "policy.taint_blocked",
				severity:          domain.AuditSeveritySecurityBlock,
				resourceType:      "capability_token",
				resourceID:        tokenIDPtr,
				outcome:           domain.AuditOutcomeDenied,
				meta:              meta,
				details:           map[string]any{"reason": "require_hitl_untaint_before_write"},
			})
			return fmt.Errorf("%w: human untaint required before writing in tainted session", domain.ErrTaintedForbidden)
		}

		if _, err := ValidateWritePaths(req.WritePaths, PathCheckOptions{
			WritePathGlobs:      claims.PathGlobs,
			DenyPathGlobs:       claims.DenyPathGlobs,
			ExtraProtectedGlobs: policy.SensitivePathGlobs,
			TaintState:          claims.TaintState,
			AllowCleanAgentsMD:  policy.AllowCleanAgentsMDEdit,
		}); err != nil {
			eventType := "policy.path_denied"
			if errors.Is(err, domain.ErrTaintedForbidden) {
				eventType = "policy.taint_blocked"
			}
			_ = s.appendAudit(ctx, auditRecord{
				repoID:            repoIDPtr,
				actorUserID:       &claims.OperatorID,
				actorAgentID:      agentIDPtr,
				capabilityTokenID: tokenIDPtr,
				eventType:         eventType,
				severity:          domain.AuditSeveritySecurityBlock,
				resourceType:      "repository",
				resourceID:        repoIDPtr,
				outcome:           domain.AuditOutcomeDenied,
				meta:              meta,
				details: map[string]any{
					"paths":       req.WritePaths,
					"taint_state": string(claims.TaintState),
					"error":       err.Error(),
				},
			})
			return err
		}
	}

	// 9. Sticky taint propagation after reading external untrusted context (Lethal Trifecta Leg 2).
	if req.Action == ActionReadExternalContext && taintReason == "" && claims.TokenID != "" && s.tokens != nil {
		reason := "read_untrusted:external_context"
		if err := s.MarkTainted(ctx, claims.TokenID, domain.TaintTainted, reason, meta); err != nil {
			return err
		}
		claims.TaintState = domain.TaintTainted
		claims.TaintReason = reason
	}

	return nil
}

func (s *TokenService) refreshAgentClaims(ctx context.Context, claims *domain.TokenClaims, actionName string, meta AuditMeta) (*domain.CapabilityToken, error) {
	if s.tokens == nil {
		return nil, nil
	}
	repoIDPtr := nonEmptyPtr(claims.RepoID)
	agentIDPtr := nonEmptyPtr(claims.AgentIdentityID)
	if claims.TokenID == "" {
		_ = s.appendAudit(ctx, auditRecord{
			repoID:       repoIDPtr,
			actorUserID:  nonEmptyPtr(claims.OperatorID),
			actorAgentID: agentIDPtr,
			eventType:    "auth.denied",
			severity:     domain.AuditSeveritySecurityBlock,
			resourceType: "capability_token",
			outcome:      domain.AuditOutcomeDenied,
			meta:         meta,
			details:      map[string]any{"reason": "missing_token_id", "action": actionName},
		})
		return nil, fmt.Errorf("%w: missing token_id", domain.ErrTokenInvalid)
	}

	tokenIDPtr := nonEmptyPtr(claims.TokenID)
	persisted, err := s.tokens.GetTokenByID(ctx, claims.TokenID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			_ = s.appendAudit(ctx, auditRecord{
				repoID:            repoIDPtr,
				actorUserID:       nonEmptyPtr(claims.OperatorID),
				actorAgentID:      agentIDPtr,
				capabilityTokenID: tokenIDPtr,
				eventType:         "auth.denied",
				severity:          domain.AuditSeveritySecurityBlock,
				resourceType:      "capability_token",
				resourceID:        tokenIDPtr,
				outcome:           domain.AuditOutcomeDenied,
				meta:              meta,
				details:           map[string]any{"reason": "token_not_found", "action": actionName},
			})
			return nil, domain.ErrTokenInvalid
		}
		return nil, err
	}
	if persisted.TokenKind != domain.TokenKindAgentCapability {
		return nil, domain.ErrTokenInvalid
	}
	if persisted.RevokedAt != nil {
		_ = s.appendAudit(ctx, auditRecord{
			repoID:            persisted.RepoID,
			actorUserID:       &persisted.OperatorID,
			actorAgentID:      persisted.AgentIdentityID,
			capabilityTokenID: &persisted.ID,
			eventType:         "auth.denied",
			severity:          domain.AuditSeveritySecurityBlock,
			resourceType:      "capability_token",
			resourceID:        &persisted.ID,
			outcome:           domain.AuditOutcomeDenied,
			meta:              meta,
			details:           map[string]any{"reason": "token_revoked", "action": actionName},
		})
		return nil, domain.ErrTokenRevoked
	}
	expTime, parseErr := domain.ParseUTC(persisted.ExpiresAt)
	if parseErr != nil || !s.now().Before(expTime) {
		_ = s.appendAudit(ctx, auditRecord{
			repoID:            persisted.RepoID,
			actorUserID:       &persisted.OperatorID,
			actorAgentID:      persisted.AgentIdentityID,
			capabilityTokenID: &persisted.ID,
			eventType:         "auth.denied",
			severity:          domain.AuditSeveritySecurityBlock,
			resourceType:      "capability_token",
			resourceID:        &persisted.ID,
			outcome:           domain.AuditOutcomeDenied,
			meta:              meta,
			details:           map[string]any{"reason": "token_expired", "action": actionName},
		})
		return nil, domain.ErrTokenExpired
	}

	claims.TaintState = persisted.TaintState
	if persisted.TaintReason != nil {
		claims.TaintReason = *persisted.TaintReason
	} else {
		claims.TaintReason = ""
	}
	claims.Scopes = scopesToStrings(persisted.Scopes)
	claims.PathGlobs = slices.Clone(persisted.WritePathGlobs)
	claims.DenyPathGlobs = slices.Clone(persisted.DenyPathGlobs)
	claims.MaxTokenBudget = persisted.MaxTokens
	claims.MaxCostUSD = persisted.MaxCostUSD
	claims.MaxVerificationRuns = persisted.MaxVerificationRuns
	claims.ExpiresAt = persisted.ExpiresAt
	return persisted, nil
}

func defaultScopeForAction(action ActionKind) domain.Scope {
	switch action {
	case ActionReadRepo:
		return domain.ScopeReadRepo
	case ActionReadExternalContext:
		return domain.ScopeReadExternalContext
	case ActionProposePlan:
		return domain.ScopeWriteIntentPlan
	case ActionWriteFiles:
		return domain.ScopeWriteChanges
	case ActionTriggerVerification:
		return domain.ScopeExecVerify
	case ActionReportTelemetry:
		return domain.ScopeWriteTelemetry
	case ActionSubmitReview:
		return domain.ScopeWriteReviewFeedback
	default:
		return ""
	}
}

func scopesToStrings(scopes []domain.Scope) []string {
	out := make([]string, len(scopes))
	for i, s := range scopes {
		out[i] = string(s)
	}
	return out
}

func nonEmptyPtr(s string) *string {
	if s == "" {
		return nil
	}
	cp := s
	return &cp
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

type auditRecord struct {
	repoID            *string
	actorUserID       *string
	actorAgentID      *string
	capabilityTokenID *string
	eventType         string
	severity          domain.AuditSeverity
	resourceType      string
	resourceID        *string
	outcome           domain.AuditOutcome
	meta              AuditMeta
	details           map[string]any
}

func (s *TokenService) appendAudit(ctx context.Context, rec auditRecord) error {
	if s.audits == nil {
		return nil
	}
	metaJSON := "{}"
	if len(rec.details) > 0 {
		if raw, err := json.Marshal(rec.details); err == nil {
			metaJSON = string(raw)
		}
	}
	event := &domain.AuditEvent{
		ID:                domain.MustNewID(),
		RepoID:            rec.repoID,
		ActorUserID:       rec.actorUserID,
		ActorAgentID:      rec.actorAgentID,
		CapabilityTokenID: rec.capabilityTokenID,
		EventType:         rec.eventType,
		Severity:          rec.severity,
		ResourceType:      rec.resourceType,
		ResourceID:        rec.resourceID,
		Outcome:           rec.outcome,
		ClientIP:          nonEmptyPtr(rec.meta.ClientIP),
		RequestID:         nonEmptyPtr(rec.meta.RequestID),
		MetadataJSON:      metaJSON,
		CreatedAt:         s.nowUTC(),
	}
	return s.audits.AppendAuditEvent(ctx, event)
}
