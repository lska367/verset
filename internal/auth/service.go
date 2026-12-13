package auth

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/lska367/verset/internal/domain"
)

const (
	defaultAgentTokenTTL = 4 * time.Hour
	defaultPATTokenTTL   = 30 * 24 * time.Hour
)

// Dependencies enumerates the domain storage ports used by TokenService.
type Dependencies struct {
	Tokens        domain.TokenStore
	Audits        domain.AuditStore
	Users         domain.UserStore
	Agents        domain.AgentIdentityStore
	Repos         domain.RepositoryStore
	Intents       domain.IntentStore
	Changes       domain.ChangeStore
	Reviews       domain.ReviewStore
	Runs          domain.AgentRunStore
	Verifications domain.VerificationStore
	Quotas        domain.QuotaStore
	Clock         func() time.Time
}

// TokenService orchestrates token minting, authentication, revocation, sticky taint
// isolation, path scope verification, and Author/Approver review authorization.
type TokenService struct {
	tokens        domain.TokenStore
	audits        domain.AuditStore
	users         domain.UserStore
	agents        domain.AgentIdentityStore
	repos         domain.RepositoryStore
	intents       domain.IntentStore
	changes       domain.ChangeStore
	reviews       domain.ReviewStore
	runs          domain.AgentRunStore
	verifications domain.VerificationStore
	quotas        domain.QuotaStore
	clock         func() time.Time
}

// NewTokenService constructs a TokenService from explicit domain dependencies.
func NewTokenService(deps Dependencies) *TokenService {
	clk := deps.Clock
	if clk == nil {
		clk = func() time.Time { return time.Now().UTC() }
	}
	quotas := deps.Quotas
	if quotas == nil {
		if q, ok := deps.Tokens.(domain.QuotaStore); ok {
			quotas = q
		} else if q, ok := deps.Runs.(domain.QuotaStore); ok {
			quotas = q
		} else if q, ok := deps.Verifications.(domain.QuotaStore); ok {
			quotas = q
		}
	}
	return &TokenService{
		tokens:        deps.Tokens,
		audits:        deps.Audits,
		users:         deps.Users,
		agents:        deps.Agents,
		repos:         deps.Repos,
		intents:       deps.Intents,
		changes:       deps.Changes,
		reviews:       deps.Reviews,
		runs:          deps.Runs,
		verifications: deps.Verifications,
		quotas:        quotas,
		clock:         clk,
	}
}

// NewTokenServiceFromStore constructs a TokenService backed by a unified domain.Store.
func NewTokenServiceFromStore(store domain.Store) *TokenService {
	var qStore domain.QuotaStore
	if q, ok := store.(domain.QuotaStore); ok {
		qStore = q
	}
	return NewTokenService(Dependencies{
		Tokens:        store,
		Audits:        store,
		Users:         store,
		Agents:        store,
		Repos:         store,
		Intents:       store,
		Changes:       store,
		Reviews:       store,
		Runs:          store,
		Verifications: store,
		Quotas:        qStore,
	})
}

func (s *TokenService) now() time.Time {
	return s.clock().UTC()
}

func (s *TokenService) nowUTC() string {
	return domain.FormatUTC(s.now())
}

// MintTokenRequest defines parameters for creating a new vsc_ capability token or vsp_ PAT.
type MintTokenRequest struct {
	TokenKind              domain.TokenKind
	OperatorID             string
	AgentIdentityID        *string
	RepoID                 *string
	IntentID               *string
	Scopes                 []domain.Scope
	WritePathGlobs         []string
	DenyPathGlobs          []string
	AllowedBranches        []string
	EgressPolicy           *domain.EgressPolicy
	MaxCostUSD             *float64
	MaxTokens              *int64
	MaxVerificationRuns    *int
	MaxConcurrentSandboxes int
	TTL                    time.Duration
	Audit                  AuditMeta
}

// MintTokenResult carries the persisted token metadata and the one-time plaintext bearer token.
type MintTokenResult struct {
	Token          *domain.CapabilityToken
	PlaintextToken string
}

// AuthOptions configures token authentication validation.
type AuthOptions struct {
	ExpectedRepoID string
	ClientIP       string
	RequestID      string
}

// ReviewAuthRequest carries inputs to AuthorizeReviewDecision.
type ReviewAuthRequest struct {
	RepoID                   string
	ChangeID                 string
	ReviewerUserID           string
	ReviewerAgentClaims      *domain.TokenClaims
	Decision                 domain.ReviewDecisionValue
	AcknowledgeTaintedOrigin bool
	ClientIP                 string
	RequestID                string
}

// MintCapabilityToken validates identities, scopes, and glob patterns, stores only the
// SHA-256 hash of a freshly minted token, and logs an audit event.
func (s *TokenService) MintCapabilityToken(ctx context.Context, req MintTokenRequest) (*MintTokenResult, error) {
	kind := req.TokenKind
	if kind == "" {
		kind = domain.TokenKindAgentCapability
	}
	if !kind.Valid() {
		return nil, fmt.Errorf("%w: invalid token_kind %q", domain.ErrInvalidInput, kind)
	}
	if !domain.ValidateUUIDv7(req.OperatorID) {
		return nil, fmt.Errorf("%w: invalid operator_id %q", domain.ErrInvalidInput, req.OperatorID)
	}
	if req.TTL < 0 {
		return nil, fmt.Errorf("%w: ttl cannot be negative", domain.ErrInvalidInput)
	}
	if req.MaxCostUSD != nil && *req.MaxCostUSD < 0 {
		return nil, fmt.Errorf("%w: max_cost_usd cannot be negative", domain.ErrInvalidInput)
	}
	if req.MaxTokens != nil && *req.MaxTokens < 0 {
		return nil, fmt.Errorf("%w: max_tokens cannot be negative", domain.ErrInvalidInput)
	}
	if req.MaxVerificationRuns != nil && *req.MaxVerificationRuns < 0 {
		return nil, fmt.Errorf("%w: max_verification_runs cannot be negative", domain.ErrInvalidInput)
	}

	user, err := s.users.GetUserByID(ctx, req.OperatorID)
	if err != nil {
		return nil, err
	}
	if !user.IsActive {
		return nil, fmt.Errorf("%w: operator user %s is inactive", domain.ErrForbidden, user.ID)
	}

	var prefix domain.TokenPrefix
	var ttl time.Duration
	if kind == domain.TokenKindAgentCapability {
		prefix = domain.TokenPrefixAgentCapability
		ttl = defaultAgentTokenTTL
		if req.AgentIdentityID == nil || !domain.ValidateUUIDv7(*req.AgentIdentityID) {
			return nil, fmt.Errorf("%w: agent_identity_id is required for agent capability tokens", domain.ErrInvalidInput)
		}
		if req.RepoID == nil || !domain.ValidateUUIDv7(*req.RepoID) {
			return nil, fmt.Errorf("%w: repo_id is required for agent capability tokens", domain.ErrInvalidInput)
		}
		agent, err := s.agents.GetAgentIdentityByID(ctx, *req.AgentIdentityID)
		if err != nil {
			return nil, err
		}
		if !agent.IsActive {
			return nil, fmt.Errorf("%w: agent identity %s is inactive", domain.ErrForbidden, agent.ID)
		}
		repo, err := s.repos.GetRepositoryByID(ctx, *req.RepoID)
		if err != nil {
			return nil, err
		}
		if repo.IsArchived {
			return nil, fmt.Errorf("%w: repository %s is archived", domain.ErrForbidden, repo.ID)
		}
		if req.IntentID != nil {
			if !domain.ValidateUUIDv7(*req.IntentID) {
				return nil, fmt.Errorf("%w: invalid intent_id %q", domain.ErrInvalidInput, *req.IntentID)
			}
			intent, err := s.intents.GetIntentByID(ctx, *req.IntentID)
			if err != nil {
				return nil, err
			}
			if intent.RepoID != repo.ID {
				return nil, fmt.Errorf("%w: intent %s does not belong to repo %s", domain.ErrForbidden, intent.ID, repo.ID)
			}
		}
	} else {
		prefix = domain.TokenPrefixHumanCLIPAT
		ttl = defaultPATTokenTTL
		if req.AgentIdentityID != nil {
			return nil, fmt.Errorf("%w: human_cli_pat must not bind an agent_identity_id", domain.ErrInvalidInput)
		}
		if req.RepoID != nil {
			if !domain.ValidateUUIDv7(*req.RepoID) {
				return nil, fmt.Errorf("%w: invalid repo_id %q", domain.ErrInvalidInput, *req.RepoID)
			}
			repo, err := s.repos.GetRepositoryByID(ctx, *req.RepoID)
			if err != nil {
				return nil, err
			}
			if repo.IsArchived {
				return nil, fmt.Errorf("%w: repository %s is archived", domain.ErrForbidden, repo.ID)
			}
		}
	}

	if req.TTL > 0 {
		ttl = req.TTL
	}

	scopes := slices.Clone(req.Scopes)
	if len(scopes) == 0 {
		scopes = domain.CloneDefaultCapabilityScopes()
	}
	for _, sc := range scopes {
		if !sc.Valid() {
			return nil, fmt.Errorf("%w: invalid scope %q", domain.ErrInvalidInput, sc)
		}
	}

	writeGlobs := slices.Clone(req.WritePathGlobs)
	if req.WritePathGlobs == nil {
		writeGlobs = []string{"**"}
	}
	if err := ValidateGlobPatterns(writeGlobs); err != nil {
		return nil, err
	}

	denyGlobs := slices.Clone(req.DenyPathGlobs)
	if req.DenyPathGlobs == nil {
		denyGlobs = domain.CloneDefaultDenyPathGlobs()
	}
	if err := ValidateGlobPatterns(denyGlobs); err != nil {
		return nil, err
	}

	egress := domain.DefaultEgressPolicy()
	if req.EgressPolicy != nil {
		egress = domain.EgressPolicy{
			Mode:      req.EgressPolicy.Mode,
			Allowlist: slices.Clone(req.EgressPolicy.Allowlist),
		}
	}

	maxSandboxes := req.MaxConcurrentSandboxes
	if maxSandboxes <= 0 {
		maxSandboxes = 1
	}

	plaintext, hint, hashHex, err := GenerateToken(prefix)
	if err != nil {
		return nil, err
	}

	now := s.now()
	nowStr := domain.FormatUTC(now)
	expStr := domain.FormatUTC(now.Add(ttl))

	tok := &domain.CapabilityToken{
		ID:                     domain.MustNewID(),
		TokenKind:              kind,
		TokenPrefix:            prefix,
		TokenHint:              hint,
		TokenHash:              hashHex,
		OperatorID:             req.OperatorID,
		AgentIdentityID:        req.AgentIdentityID,
		RepoID:                 req.RepoID,
		IntentID:               req.IntentID,
		Scopes:                 scopes,
		WritePathGlobs:         writeGlobs,
		DenyPathGlobs:          denyGlobs,
		AllowedBranches:        slices.Clone(req.AllowedBranches),
		EgressPolicy:           egress,
		MaxCostUSD:             req.MaxCostUSD,
		MaxTokens:              req.MaxTokens,
		MaxVerificationRuns:    req.MaxVerificationRuns,
		MaxConcurrentSandboxes: maxSandboxes,
		TaintState:             domain.TaintClean,
		ExpiresAt:              expStr,
		CreatedAt:              nowStr,
	}

	if err := s.tokens.CreateToken(ctx, tok); err != nil {
		return nil, err
	}

	_ = s.appendAudit(ctx, auditRecord{
		repoID:            tok.RepoID,
		actorUserID:       &tok.OperatorID,
		actorAgentID:      tok.AgentIdentityID,
		capabilityTokenID: &tok.ID,
		eventType:         "token.minted",
		severity:          domain.AuditSeverityInfo,
		resourceType:      "capability_token",
		resourceID:        &tok.ID,
		outcome:           domain.AuditOutcomeSucceeded,
		meta:              req.Audit,
		details: map[string]any{
			"token_kind":   string(tok.TokenKind),
			"token_prefix": string(tok.TokenPrefix),
			"token_hint":   tok.TokenHint,
			"intent_id":    derefString(tok.IntentID),
			"expires_at":   tok.ExpiresAt,
		},
	})

	return &MintTokenResult{
		Token:          tok,
		PlaintextToken: plaintext,
	}, nil
}

// AuthenticateAgentToken validates a vsc_ Scoped Capability Token, enforces operator/agent/repo
// bindings and optional expectedRepoID match, and projects runtime TokenClaims.
func (s *TokenService) AuthenticateAgentToken(ctx context.Context, plaintext string, opts AuthOptions) (*domain.TokenClaims, error) {
	meta := AuditMeta{ClientIP: opts.ClientIP, RequestID: opts.RequestID}
	prefix, kind, err := ClassifyTokenPrefix(plaintext)
	if err != nil || prefix != domain.TokenPrefixAgentCapability || kind != domain.TokenKindAgentCapability {
		_ = s.appendAudit(ctx, auditRecord{
			repoID:       nonEmptyPtr(opts.ExpectedRepoID),
			eventType:    "auth.denied",
			severity:     domain.AuditSeveritySecurityBlock,
			resourceType: "capability_token",
			outcome:      domain.AuditOutcomeDenied,
			meta:         meta,
			details:      map[string]any{"reason": "invalid_agent_token_prefix"},
		})
		return nil, domain.ErrTokenInvalid
	}

	tok, err := s.lookupAndVerify(ctx, plaintext, meta, opts.ExpectedRepoID)
	if err != nil {
		return nil, err
	}
	if tok.TokenKind != domain.TokenKindAgentCapability || tok.AgentIdentityID == nil || tok.RepoID == nil {
		_ = s.appendAudit(ctx, auditRecord{
			repoID:            tok.RepoID,
			actorUserID:       &tok.OperatorID,
			actorAgentID:      tok.AgentIdentityID,
			capabilityTokenID: &tok.ID,
			eventType:         "auth.denied",
			severity:          domain.AuditSeveritySecurityBlock,
			resourceType:      "capability_token",
			resourceID:        &tok.ID,
			outcome:           domain.AuditOutcomeDenied,
			meta:              meta,
			details:           map[string]any{"reason": "invalid_agent_token_binding"},
		})
		return nil, domain.ErrTokenInvalid
	}

	user, err := s.users.GetUserByID(ctx, tok.OperatorID)
	if err != nil || !user.IsActive {
		_ = s.appendAudit(ctx, auditRecord{
			repoID:            tok.RepoID,
			actorUserID:       &tok.OperatorID,
			actorAgentID:      tok.AgentIdentityID,
			capabilityTokenID: &tok.ID,
			eventType:         "auth.denied",
			severity:          domain.AuditSeveritySecurityBlock,
			resourceType:      "user",
			resourceID:        &tok.OperatorID,
			outcome:           domain.AuditOutcomeDenied,
			meta:              meta,
			details:           map[string]any{"reason": "operator_inactive_or_missing"},
		})
		return nil, fmt.Errorf("%w: operator unavailable", domain.ErrForbidden)
	}

	agent, err := s.agents.GetAgentIdentityByID(ctx, *tok.AgentIdentityID)
	if err != nil || !agent.IsActive {
		_ = s.appendAudit(ctx, auditRecord{
			repoID:            tok.RepoID,
			actorUserID:       &tok.OperatorID,
			actorAgentID:      tok.AgentIdentityID,
			capabilityTokenID: &tok.ID,
			eventType:         "auth.denied",
			severity:          domain.AuditSeveritySecurityBlock,
			resourceType:      "agent_identity",
			resourceID:        tok.AgentIdentityID,
			outcome:           domain.AuditOutcomeDenied,
			meta:              meta,
			details:           map[string]any{"reason": "agent_inactive_or_missing"},
		})
		return nil, fmt.Errorf("%w: agent identity unavailable", domain.ErrForbidden)
	}

	repo, err := s.repos.GetRepositoryByID(ctx, *tok.RepoID)
	if err != nil || repo.IsArchived {
		_ = s.appendAudit(ctx, auditRecord{
			repoID:            tok.RepoID,
			actorUserID:       &tok.OperatorID,
			actorAgentID:      tok.AgentIdentityID,
			capabilityTokenID: &tok.ID,
			eventType:         "auth.denied",
			severity:          domain.AuditSeveritySecurityBlock,
			resourceType:      "repository",
			resourceID:        tok.RepoID,
			outcome:           domain.AuditOutcomeDenied,
			meta:              meta,
			details:           map[string]any{"reason": "repo_archived_or_missing"},
		})
		return nil, fmt.Errorf("%w: repository unavailable", domain.ErrForbidden)
	}

	if opts.ExpectedRepoID != "" && repo.ID != opts.ExpectedRepoID {
		_ = s.appendAudit(ctx, auditRecord{
			repoID:            tok.RepoID,
			actorUserID:       &tok.OperatorID,
			actorAgentID:      tok.AgentIdentityID,
			capabilityTokenID: &tok.ID,
			eventType:         "auth.cross_repo_denied",
			severity:          domain.AuditSeveritySecurityBlock,
			resourceType:      "repository",
			resourceID:        &opts.ExpectedRepoID,
			outcome:           domain.AuditOutcomeDenied,
			meta:              meta,
			details: map[string]any{
				"bound_repo_id":    repo.ID,
				"expected_repo_id": opts.ExpectedRepoID,
			},
		})
		return nil, fmt.Errorf("%w: token scoped to repo %s, denied for %s", domain.ErrForbidden, repo.ID, opts.ExpectedRepoID)
	}

	_ = s.tokens.MarkTokenUsed(ctx, tok.ID, s.nowUTC())
	claims := tok.ToClaims(repo.Slug())
	return &claims, nil
}

// AuthenticateHumanPAT validates a vsp_ Human CLI Personal Access Token.
func (s *TokenService) AuthenticateHumanPAT(ctx context.Context, plaintext string, opts AuthOptions) (*domain.User, *domain.TokenClaims, error) {
	meta := AuditMeta{ClientIP: opts.ClientIP, RequestID: opts.RequestID}
	prefix, kind, err := ClassifyTokenPrefix(plaintext)
	if err != nil || prefix != domain.TokenPrefixHumanCLIPAT || kind != domain.TokenKindHumanCLIPAT {
		_ = s.appendAudit(ctx, auditRecord{
			repoID:       nonEmptyPtr(opts.ExpectedRepoID),
			eventType:    "auth.denied",
			severity:     domain.AuditSeveritySecurityBlock,
			resourceType: "capability_token",
			outcome:      domain.AuditOutcomeDenied,
			meta:         meta,
			details:      map[string]any{"reason": "invalid_human_pat_prefix"},
		})
		return nil, nil, domain.ErrTokenInvalid
	}

	tok, err := s.lookupAndVerify(ctx, plaintext, meta, opts.ExpectedRepoID)
	if err != nil {
		return nil, nil, err
	}
	if tok.TokenKind != domain.TokenKindHumanCLIPAT || tok.AgentIdentityID != nil {
		return nil, nil, domain.ErrTokenInvalid
	}

	user, err := s.users.GetUserByID(ctx, tok.OperatorID)
	if err != nil || !user.IsActive {
		_ = s.appendAudit(ctx, auditRecord{
			repoID:            tok.RepoID,
			actorUserID:       &tok.OperatorID,
			capabilityTokenID: &tok.ID,
			eventType:         "auth.denied",
			severity:          domain.AuditSeveritySecurityBlock,
			resourceType:      "user",
			resourceID:        &tok.OperatorID,
			outcome:           domain.AuditOutcomeDenied,
			meta:              meta,
			details:           map[string]any{"reason": "user_inactive_or_missing"},
		})
		return nil, nil, fmt.Errorf("%w: user unavailable", domain.ErrForbidden)
	}

	var repoSlug string
	if tok.RepoID != nil {
		if opts.ExpectedRepoID != "" && *tok.RepoID != opts.ExpectedRepoID {
			_ = s.appendAudit(ctx, auditRecord{
				repoID:            tok.RepoID,
				actorUserID:       &tok.OperatorID,
				capabilityTokenID: &tok.ID,
				eventType:         "auth.cross_repo_denied",
				severity:          domain.AuditSeveritySecurityBlock,
				resourceType:      "repository",
				resourceID:        &opts.ExpectedRepoID,
				outcome:           domain.AuditOutcomeDenied,
				meta:              meta,
			})
			return nil, nil, fmt.Errorf("%w: PAT scoped to repo %s", domain.ErrForbidden, *tok.RepoID)
		}
		if repo, repoErr := s.repos.GetRepositoryByID(ctx, *tok.RepoID); repoErr == nil {
			repoSlug = repo.Slug()
		}
	}

	_ = s.tokens.MarkTokenUsed(ctx, tok.ID, s.nowUTC())
	claims := tok.ToClaims(repoSlug)
	return user, &claims, nil
}

// RevokeToken immediately revokes an issued token when requested by its operator or an admin.
func (s *TokenService) RevokeToken(ctx context.Context, actorUserID, tokenID string, meta AuditMeta) error {
	if !domain.ValidateUUIDv7(actorUserID) || !domain.ValidateUUIDv7(tokenID) {
		return fmt.Errorf("%w: invalid actorUserID or tokenID", domain.ErrInvalidInput)
	}
	actor, err := s.users.GetUserByID(ctx, actorUserID)
	if err != nil {
		return err
	}
	if !actor.IsActive {
		return fmt.Errorf("%w: inactive user", domain.ErrForbidden)
	}
	tok, err := s.tokens.GetTokenByID(ctx, tokenID)
	if err != nil {
		return err
	}
	if actor.Role != domain.UserRoleAdmin && actor.ID != tok.OperatorID {
		return fmt.Errorf("%w: user %s cannot revoke token owned by %s", domain.ErrForbidden, actor.ID, tok.OperatorID)
	}
	if err := s.tokens.RevokeToken(ctx, tok.ID, s.nowUTC()); err != nil {
		return err
	}

	_ = s.appendAudit(ctx, auditRecord{
		repoID:            tok.RepoID,
		actorUserID:       &actor.ID,
		actorAgentID:      tok.AgentIdentityID,
		capabilityTokenID: &tok.ID,
		eventType:         "token.revoked",
		severity:          domain.AuditSeverityInfo,
		resourceType:      "capability_token",
		resourceID:        &tok.ID,
		outcome:           domain.AuditOutcomeSucceeded,
		meta:              meta,
	})
	return nil
}

// AuthorizeReviewDecision enforces the Author/Approver separation rules across humans,
// operators supervising agents, and independent review bots.
func (s *TokenService) AuthorizeReviewDecision(ctx context.Context, req ReviewAuthRequest) (*domain.ReviewEligibilityResult, error) {
	if !req.Decision.Valid() {
		return nil, fmt.Errorf("%w: invalid review decision %q", domain.ErrInvalidInput, req.Decision)
	}
	if !domain.ValidateUUIDv7(req.ChangeID) {
		return nil, fmt.Errorf("%w: invalid change_id %q", domain.ErrInvalidInput, req.ChangeID)
	}

	meta := AuditMeta{ClientIP: req.ClientIP, RequestID: req.RequestID}
	change, err := s.changes.GetChangeByID(ctx, req.ChangeID)
	if err != nil {
		return nil, err
	}
	if req.RepoID != "" && change.RepoID != req.RepoID {
		return nil, fmt.Errorf("%w: change %s does not belong to repo %s", domain.ErrForbidden, change.ID, req.RepoID)
	}

	repo, err := s.repos.GetRepositoryByID(ctx, change.RepoID)
	if err != nil {
		return nil, err
	}
	policy, err := repo.Policy()
	if err != nil {
		return nil, err
	}

	// Branch A: Request authenticated with an Agent Capability Token (vsc_).
	if req.ReviewerAgentClaims != nil {
		claims := req.ReviewerAgentClaims
		if claims.TokenKind != domain.TokenKindAgentCapability {
			return nil, fmt.Errorf("%w: expected agent capability claims", domain.ErrForbidden)
		}
		if _, err := s.refreshAgentClaims(ctx, claims, "submit_review", meta); err != nil {
			return nil, err
		}
		if claims.RepoID != change.RepoID {
			_ = s.appendAudit(ctx, auditRecord{
				repoID:            &change.RepoID,
				actorUserID:       &claims.OperatorID,
				actorAgentID:      nonEmptyPtr(claims.AgentIdentityID),
				capabilityTokenID: nonEmptyPtr(claims.TokenID),
				eventType:         "policy.cross_repo_blocked",
				severity:          domain.AuditSeveritySecurityBlock,
				resourceType:      "change",
				resourceID:        &change.ID,
				outcome:           domain.AuditOutcomeDenied,
				meta:              meta,
			})
			return nil, fmt.Errorf("%w: agent token bound to repo %s cannot review change in %s", domain.ErrForbidden, claims.RepoID, change.RepoID)
		}
		if !claims.HasScope(domain.ScopeWriteReviewFeedback) {
			_ = s.appendAudit(ctx, auditRecord{
				repoID:            &change.RepoID,
				actorUserID:       &claims.OperatorID,
				actorAgentID:      nonEmptyPtr(claims.AgentIdentityID),
				capabilityTokenID: nonEmptyPtr(claims.TokenID),
				eventType:         "policy.scope_denied",
				severity:          domain.AuditSeveritySecurityBlock,
				resourceType:      "change",
				resourceID:        &change.ID,
				outcome:           domain.AuditOutcomeDenied,
				meta:              meta,
				details:           map[string]any{"required_scope": string(domain.ScopeWriteReviewFeedback)},
			})
			return nil, fmt.Errorf("%w: missing scope %s", domain.ErrForbidden, domain.ScopeWriteReviewFeedback)
		}
		if claims.IsTainted() {
			_ = s.appendAudit(ctx, auditRecord{
				repoID:            &change.RepoID,
				actorUserID:       &claims.OperatorID,
				actorAgentID:      nonEmptyPtr(claims.AgentIdentityID),
				capabilityTokenID: nonEmptyPtr(claims.TokenID),
				eventType:         "policy.taint_blocked",
				severity:          domain.AuditSeveritySecurityBlock,
				resourceType:      "change",
				resourceID:        &change.ID,
				outcome:           domain.AuditOutcomeDenied,
				meta:              meta,
				details:           map[string]any{"action": "submit_review"},
			})
			return nil, fmt.Errorf("%w: tainted agent session cannot submit review decisions", domain.ErrTaintedForbidden)
		}
		if req.Decision == domain.ReviewDecisionApproved {
			res := &domain.ReviewEligibilityResult{
				ChangeID: change.ID,
				Verdict:  domain.ReviewEligibilityDenyAgentApprovalForbidden,
			}
			_ = s.appendAudit(ctx, auditRecord{
				repoID:            &change.RepoID,
				actorUserID:       &claims.OperatorID,
				actorAgentID:      nonEmptyPtr(claims.AgentIdentityID),
				capabilityTokenID: nonEmptyPtr(claims.TokenID),
				eventType:         "review.agent_approval_denied",
				severity:          domain.AuditSeveritySecurityBlock,
				resourceType:      "change",
				resourceID:        &change.ID,
				outcome:           domain.AuditOutcomeDenied,
				meta:              meta,
			})
			return res, fmt.Errorf("%w: agent identities cannot issue approved review decisions", domain.ErrSelfApprovalForbidden)
		}
		if change.AgentIdentityID != nil && *change.AgentIdentityID == claims.AgentIdentityID {
			res := &domain.ReviewEligibilityResult{
				ChangeID: change.ID,
				Verdict:  domain.ReviewEligibilityDenySameAgentSelfReview,
			}
			_ = s.appendAudit(ctx, auditRecord{
				repoID:            &change.RepoID,
				actorUserID:       &claims.OperatorID,
				actorAgentID:      nonEmptyPtr(claims.AgentIdentityID),
				capabilityTokenID: nonEmptyPtr(claims.TokenID),
				eventType:         "review.same_agent_denied",
				severity:          domain.AuditSeveritySecurityBlock,
				resourceType:      "change",
				resourceID:        &change.ID,
				outcome:           domain.AuditOutcomeDenied,
				meta:              meta,
			})
			return res, fmt.Errorf("%w: agent %s cannot review its own change", domain.ErrSelfApprovalForbidden, claims.AgentIdentityID)
		}
		return s.confirmWithReviewStore(ctx, domain.ReviewEligibilityParams{
			ChangeID:                  change.ID,
			ReviewerUserID:            claims.OperatorID,
			ReviewerAgentID:           nonEmptyPtr(claims.AgentIdentityID),
			Decision:                  req.Decision,
			AllowOperatorApproveAgent: policy.AllowOperatorApproveAgent,
			AllowHumanSelfApprove:     policy.AllowHumanSelfApprove,
			AcknowledgeTaintedOrigin:  req.AcknowledgeTaintedOrigin,
		})
	}

	// Branch B: Request authenticated as an active Human user.
	if !domain.ValidateUUIDv7(req.ReviewerUserID) {
		return nil, fmt.Errorf("%w: invalid reviewer_user_id", domain.ErrInvalidInput)
	}
	reviewer, err := s.users.GetUserByID(ctx, req.ReviewerUserID)
	if err != nil {
		return nil, err
	}
	if !reviewer.IsActive {
		return nil, fmt.Errorf("%w: reviewer user %s is inactive", domain.ErrForbidden, reviewer.ID)
	}

	if req.Decision != domain.ReviewDecisionApproved {
		return s.confirmWithReviewStore(ctx, domain.ReviewEligibilityParams{
			ChangeID:                  change.ID,
			ReviewerUserID:            reviewer.ID,
			Decision:                  req.Decision,
			AllowOperatorApproveAgent: policy.AllowOperatorApproveAgent,
			AllowHumanSelfApprove:     policy.AllowHumanSelfApprove,
			AcknowledgeTaintedOrigin:  req.AcknowledgeTaintedOrigin,
		})
	}

	if change.TaintedOrigin && !req.AcknowledgeTaintedOrigin {
		res := &domain.ReviewEligibilityResult{
			ChangeID: change.ID,
			Verdict:  domain.ReviewEligibilityDenyTaintedOriginAckRequired,
		}
		_ = s.appendAudit(ctx, auditRecord{
			repoID:       &change.RepoID,
			actorUserID:  &reviewer.ID,
			eventType:    "review.taint_ack_required",
			severity:     domain.AuditSeverityWarning,
			resourceType: "change",
			resourceID:   &change.ID,
			outcome:      domain.AuditOutcomeDenied,
			meta:         meta,
		})
		return res, fmt.Errorf("%w: acknowledge_tainted_origin=true required to approve tainted change", domain.ErrTaintedForbidden)
	}

	requiresIndependentHuman := s.changeTouchesSensitivePaths(ctx, change, policy.SensitivePathGlobs)

	// Pure human-authored change: block human self-approval unless policy explicitly permits it.
	if change.AgentIdentityID == nil && change.OperatorID == reviewer.ID && !policy.AllowHumanSelfApprove {
		res := &domain.ReviewEligibilityResult{
			ChangeID: change.ID,
			Verdict:  domain.ReviewEligibilityDenyHumanSelfApproval,
		}
		_ = s.appendAudit(ctx, auditRecord{
			repoID:       &change.RepoID,
			actorUserID:  &reviewer.ID,
			eventType:    "review.human_self_approval_denied",
			severity:     domain.AuditSeveritySecurityBlock,
			resourceType: "change",
			resourceID:   &change.ID,
			outcome:      domain.AuditOutcomeDenied,
			meta:         meta,
		})
		return res, fmt.Errorf("%w: human author cannot self-approve under repository policy", domain.ErrSelfApprovalForbidden)
	}

	// Human operator approving an Agent-authored change (resolving GitHub #213014 paradox).
	if change.AgentIdentityID != nil && change.OperatorID == reviewer.ID {
		if !policy.AllowOperatorApproveAgent || requiresIndependentHuman {
			res := &domain.ReviewEligibilityResult{
				ChangeID: change.ID,
				Verdict:  domain.ReviewEligibilityDenyRequiresIndependentHumanApprover,
			}
			_ = s.appendAudit(ctx, auditRecord{
				repoID:       &change.RepoID,
				actorUserID:  &reviewer.ID,
				actorAgentID: change.AgentIdentityID,
				eventType:    "review.independent_human_required",
				severity:     domain.AuditSeveritySecurityBlock,
				resourceType: "change",
				resourceID:   &change.ID,
				outcome:      domain.AuditOutcomeDenied,
				meta:         meta,
				details:      map[string]any{"sensitive_paths_hit": requiresIndependentHuman},
			})
			return res, fmt.Errorf("%w: independent second human reviewer required", domain.ErrSelfApprovalForbidden)
		}
		if policy.RequireVerification && change.LatestVerificationStatus != domain.VerificationPassed {
			_ = s.appendAudit(ctx, auditRecord{
				repoID:       &change.RepoID,
				actorUserID:  &reviewer.ID,
				actorAgentID: change.AgentIdentityID,
				eventType:    "review.verification_required",
				severity:     domain.AuditSeverityWarning,
				resourceType: "change",
				resourceID:   &change.ID,
				outcome:      domain.AuditOutcomeDenied,
				meta:         meta,
				details:      map[string]any{"verification_status": string(change.LatestVerificationStatus)},
			})
			return nil, fmt.Errorf("%w: verification status is %s, must be passed before operator approval",
				domain.ErrForbidden, change.LatestVerificationStatus)
		}
	}

	return s.confirmWithReviewStore(ctx, domain.ReviewEligibilityParams{
		ChangeID:                  change.ID,
		ReviewerUserID:            reviewer.ID,
		Decision:                  req.Decision,
		AllowOperatorApproveAgent: policy.AllowOperatorApproveAgent,
		AllowHumanSelfApprove:     policy.AllowHumanSelfApprove,
		RequiresIndependentHuman:  requiresIndependentHuman,
		AcknowledgeTaintedOrigin:  req.AcknowledgeTaintedOrigin,
	})
}

func (s *TokenService) lookupAndVerify(ctx context.Context, plaintext string, meta AuditMeta, expectedRepoID string) (*domain.CapabilityToken, error) {
	hashHex := HashToken(plaintext)
	tok, err := s.tokens.GetTokenByHash(ctx, hashHex)
	if err != nil {
		_ = s.appendAudit(ctx, auditRecord{
			repoID:       nonEmptyPtr(expectedRepoID),
			eventType:    "auth.denied",
			severity:     domain.AuditSeveritySecurityBlock,
			resourceType: "capability_token",
			outcome:      domain.AuditOutcomeDenied,
			meta:         meta,
			details:      map[string]any{"reason": "token_not_found"},
		})
		return nil, domain.ErrTokenInvalid
	}
	if !VerifyTokenHash(plaintext, tok.TokenHash) {
		_ = s.appendAudit(ctx, auditRecord{
			repoID:            tok.RepoID,
			actorUserID:       &tok.OperatorID,
			actorAgentID:      tok.AgentIdentityID,
			capabilityTokenID: &tok.ID,
			eventType:         "auth.denied",
			severity:          domain.AuditSeveritySecurityBlock,
			resourceType:      "capability_token",
			resourceID:        &tok.ID,
			outcome:           domain.AuditOutcomeDenied,
			meta:              meta,
			details:           map[string]any{"reason": "hash_mismatch"},
		})
		return nil, domain.ErrTokenInvalid
	}
	if tok.RevokedAt != nil {
		_ = s.appendAudit(ctx, auditRecord{
			repoID:            tok.RepoID,
			actorUserID:       &tok.OperatorID,
			actorAgentID:      tok.AgentIdentityID,
			capabilityTokenID: &tok.ID,
			eventType:         "auth.denied",
			severity:          domain.AuditSeveritySecurityBlock,
			resourceType:      "capability_token",
			resourceID:        &tok.ID,
			outcome:           domain.AuditOutcomeDenied,
			meta:              meta,
			details:           map[string]any{"reason": "token_revoked"},
		})
		return nil, domain.ErrTokenRevoked
	}
	expiresAt, err := domain.ParseUTC(tok.ExpiresAt)
	if err != nil || !s.now().Before(expiresAt) {
		_ = s.appendAudit(ctx, auditRecord{
			repoID:            tok.RepoID,
			actorUserID:       &tok.OperatorID,
			actorAgentID:      tok.AgentIdentityID,
			capabilityTokenID: &tok.ID,
			eventType:         "auth.denied",
			severity:          domain.AuditSeveritySecurityBlock,
			resourceType:      "capability_token",
			resourceID:        &tok.ID,
			outcome:           domain.AuditOutcomeDenied,
			meta:              meta,
			details:           map[string]any{"reason": "token_expired"},
		})
		return nil, domain.ErrTokenExpired
	}
	return tok, nil
}

func (s *TokenService) confirmWithReviewStore(ctx context.Context, params domain.ReviewEligibilityParams) (*domain.ReviewEligibilityResult, error) {
	if s.reviews == nil {
		return &domain.ReviewEligibilityResult{
			ChangeID: params.ChangeID,
			Verdict:  domain.ReviewEligibilityAllow,
		}, nil
	}
	res, err := s.reviews.CheckReviewEligibility(ctx, params)
	if err != nil {
		return nil, err
	}
	if res == nil {
		return &domain.ReviewEligibilityResult{
			ChangeID: params.ChangeID,
			Verdict:  domain.ReviewEligibilityAllow,
		}, nil
	}
	if !res.Allowed() {
		switch res.Verdict {
		case domain.ReviewEligibilityDenyTaintedOriginAckRequired:
			return res, fmt.Errorf("%w: %s", domain.ErrTaintedForbidden, res.Verdict)
		default:
			return res, fmt.Errorf("%w: %s", domain.ErrSelfApprovalForbidden, res.Verdict)
		}
	}
	return res, nil
}

func (s *TokenService) changeTouchesSensitivePaths(ctx context.Context, change *domain.Change, sensitiveGlobs []string) bool {
	if len(sensitiveGlobs) == 0 || change.CurrentRevisionID == nil || s.changes == nil {
		return false
	}
	rev, err := s.changes.GetChangeRevisionByID(ctx, *change.CurrentRevisionID)
	if err != nil {
		return false
	}
	for _, p := range rev.TouchedPaths {
		if matchAnyGlob(sensitiveGlobs, p) {
			return true
		}
	}
	return false
}
