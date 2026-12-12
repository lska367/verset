package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/verset-dev/verset/internal/auth"
	"github.com/verset-dev/verset/internal/config"
	"github.com/verset-dev/verset/internal/domain"
	"github.com/verset-dev/verset/internal/vcs/jjengine"
)

const (
	ProtocolVersion20250326 = "2025-03-26"
	ProtocolVersion20250618 = "2025-06-18"
	ProtocolVersion20251125 = "2025-11-25"
	ProtocolVersion20260728 = "2026-07-28"
)

type clientIPCtxKey struct{}

func contextWithClientIP(ctx context.Context, ip string) context.Context {
	return context.WithValue(ctx, clientIPCtxKey{}, ip)
}

func clientIPFromCtx(ctx context.Context) string {
	ip, _ := ctx.Value(clientIPCtxKey{}).(string)
	return ip
}

// Dependencies collects control-plane stores, engines, and adapters required by the MCP gateway.
type Dependencies struct {
	Config        *config.Config
	Store         domain.Store
	Blobs         domain.BlobStore
	Tokens        *auth.TokenService
	Engine        jjengine.Engine
	Context       ContextProvider
	Verifications VerificationTriggerer
	External      ExternalContextProvider
	Clock         func() time.Time
}

// Service implements Verset's dual-mode Streamable HTTP zero-trust MCP server.
type Service struct {
	cfg           *config.Config
	store         domain.Store
	blobs         domain.BlobStore
	tokens        *auth.TokenService
	engine        jjengine.Engine
	context       ContextProvider
	verifications VerificationTriggerer
	external      ExternalContextProvider
	clock         func() time.Time
	schemaCache   *sdkmcp.SchemaCache
	versions      []string
}

// NewService validates required dependencies and constructs an MCP Service.
func NewService(deps Dependencies) (*Service, error) {
	if deps.Config == nil {
		return nil, fmt.Errorf("%w: nil config", domain.ErrInvalidInput)
	}
	if deps.Store == nil {
		return nil, fmt.Errorf("%w: nil Store", domain.ErrInvalidInput)
	}
	if deps.Tokens == nil {
		return nil, fmt.Errorf("%w: nil TokenService", domain.ErrInvalidInput)
	}
	if deps.Engine == nil {
		return nil, fmt.Errorf("%w: nil jjengine.Engine", domain.ErrInvalidInput)
	}
	clk := deps.Clock
	if clk == nil {
		clk = func() time.Time { return time.Now().UTC() }
	}
	verifs := deps.Verifications
	if verifs == nil {
		verifs = NewDefaultVerificationTriggerer(deps.Store, deps.Tokens)
	}
	ext := deps.External
	if ext == nil {
		ext = NewDefaultExternalContextProvider(deps.Store)
	}

	return &Service{
		cfg:           deps.Config,
		store:         deps.Store,
		blobs:         deps.Blobs,
		tokens:        deps.Tokens,
		engine:        deps.Engine,
		context:       deps.Context,
		verifications: verifs,
		external:      ext,
		clock:         clk,
		schemaCache:   sdkmcp.NewSchemaCache(),
		versions: []string{
			ProtocolVersion20260728,
			ProtocolVersion20251125,
			ProtocolVersion20250618,
			ProtocolVersion20250326,
		},
	}, nil
}

// NewMCPServer constructs an initialized go-sdk Server wired with all 7 Verset resources
// and 10 tools using a shared schema cache for low-overhead stateless operation.
func (s *Service) NewMCPServer() *sdkmcp.Server {
	srv := sdkmcp.NewServer(&sdkmcp.Implementation{
		Name:    "verset",
		Title:   "Verset Zero-Trust MCP Server",
		Version: "0.1.0",
	}, &sdkmcp.ServerOptions{
		Instructions: "Verset AI-Native Code Hosting & Review Plane. All writes are scoped by capability token, HITL-1 plan gate, and path_globs.",
		SchemaCache:  s.schemaCache,
		SupportedProtocolVersions: slices.Clone(s.versions),
		Capabilities: &sdkmcp.ServerCapabilities{
			Resources: &sdkmcp.ResourceCapabilities{},
			Tools:     &sdkmcp.ToolCapabilities{},
		},
	})

	srv.AddReceivingMiddleware(func(next sdkmcp.MethodHandler) sdkmcp.MethodHandler {
		return func(ctx context.Context, method string, req sdkmcp.Request) (sdkmcp.Result, error) {
			if method == "resources/read" {
				if rr, ok := req.GetParams().(*sdkmcp.ReadResourceParams); ok && rr != nil && strings.Contains(rr.URI, "?") {
					rr.URI = normalizeResourceQueryURI(rr.URI)
				}
			}
			res, err := next(ctx, method, req)
			if err != nil || res == nil {
				return res, err
			}
			if initRes, ok := res.(*sdkmcp.InitializeResult); ok {
				if claims, hasClaims := auth.ClaimsFromContext(ctx); hasClaims {
					summary := s.buildSessionContextSummary(ctx, claims)
					if initRes.Meta == nil {
						initRes.Meta = make(sdkmcp.Meta)
					}
					initRes.Meta["io.verset/session_context"] = summary
				}
			}
			return res, nil
		}
	})

	s.registerResources(srv)
	s.registerReadTools(srv)
	s.registerWriteTools(srv)
	return srv
}

type sessionContextSummary struct {
	TokenID                   string            `json:"token_id"`
	OperatorID                string            `json:"operator_id"`
	AgentIdentityID           string            `json:"agent_identity_id"`
	RepoID                    string            `json:"repo_id"`
	RepoSlug                  string            `json:"repo_slug"`
	IntentID                  *string           `json:"intent_id"`
	TrunkBranch               string            `json:"trunk_branch"`
	Scopes                    []string          `json:"scopes"`
	PathGlobs                 []string          `json:"path_globs"`
	DenyPathGlobs             []string          `json:"deny_path_globs"`
	AllowedBranches           []string          `json:"allowed_branches"`
	TaintState                domain.TaintState `json:"taint_state"`
	TaintReason               string            `json:"taint_reason,omitempty"`
	RemainingVerificationRuns *int              `json:"remaining_verification_runs"`
	TokenBudgetRemaining      *int64            `json:"token_budget_remaining"`
	ExpiresAt                 string            `json:"expires_at"`
}

func (s *Service) buildSessionContextSummary(ctx context.Context, claims *domain.TokenClaims) sessionContextSummary {
	cp := cloneClaims(claims)
	_ = s.tokens.AuthorizeToolOrAction(ctx, cp, auth.ActionAuthRequest{
		Action:        auth.ActionReadRepo,
		RequiredScope: domain.ScopeReadRepo,
		TargetRepoID:  cp.RepoID,
		ClientIP:      clientIPFromCtx(ctx),
		RequestID:     auth.RequestIDFromContext(ctx),
	})

	trunkBranch := "main"
	if repo, err := s.store.GetRepositoryByID(ctx, cp.RepoID); err == nil && repo != nil {
		trunkBranch = repo.DefaultBranch
		if cp.RepoSlug == "" {
			cp.RepoSlug = repo.Slug()
		}
	}

	var remRuns *int
	if cp.MaxVerificationRuns != nil {
		used, err := s.store.CountVerificationRunsByToken(ctx, cp.TokenID)
		if err == nil {
			v := max(*cp.MaxVerificationRuns-used, 0)
			remRuns = &v
		}
	}

	var remBudget *int64
	if cp.MaxTokenBudget != nil {
		inTok, outTok, _, err := s.store.SumTokenUsageByCapabilityToken(ctx, cp.TokenID)
		if err == nil {
			v := max(*cp.MaxTokenBudget-(inTok+outTok), 0)
			remBudget = &v
		}
	}

	return sessionContextSummary{
		TokenID:                   cp.TokenID,
		OperatorID:                cp.OperatorID,
		AgentIdentityID:           cp.AgentIdentityID,
		RepoID:                    cp.RepoID,
		RepoSlug:                  cp.RepoSlug,
		IntentID:                  cp.IntentID,
		TrunkBranch:               trunkBranch,
		Scopes:                    nonNilSlice(cp.Scopes),
		PathGlobs:                 nonNilSlice(cp.PathGlobs),
		DenyPathGlobs:             nonNilSlice(cp.DenyPathGlobs),
		AllowedBranches:           nonNilSlice(cp.AllowedBranches),
		TaintState:                cp.TaintState,
		TaintReason:               cp.TaintReason,
		RemainingVerificationRuns: remRuns,
		TokenBudgetRemaining:      remBudget,
		ExpiresAt:                 cp.ExpiresAt,
	}
}

// requireFreshClaims reloads persisted capability token state from SQLite on every call
// (preventing taint laundering across stateful or stateless modes) and resolves the bound repo.
func (s *Service) requireFreshClaims(
	ctx context.Context,
	action auth.ActionKind,
	requiredScope domain.Scope,
	targetRepoID string,
	targetIntentID string,
	untrustedSource string,
	writePaths []string,
) (*domain.TokenClaims, *domain.Repository, *jsonrpc.Error) {
	ctxClaims, ok := auth.ClaimsFromContext(ctx)
	if !ok || ctxClaims == nil {
		return nil, nil, newMCPError(CodeForbiddenCrossRepo, "UNAUTHORIZED", "missing authenticated capability claims", nil)
	}
	claims := cloneClaims(ctxClaims)
	if targetRepoID == "" {
		targetRepoID = claims.RepoID
	}

	if err := s.tokens.AuthorizeToolOrAction(ctx, claims, auth.ActionAuthRequest{
		Action:          action,
		RequiredScope:   requiredScope,
		TargetRepoID:    targetRepoID,
		TargetIntentID:  targetIntentID,
		WritePaths:      writePaths,
		UntrustedSource: untrustedSource,
		ClientIP:        clientIPFromCtx(ctx),
		RequestID:       auth.RequestIDFromContext(ctx),
	}); err != nil {
		return nil, nil, mapDomainErr(err)
	}

	repo, err := s.store.GetRepositoryByID(ctx, claims.RepoID)
	if err != nil {
		return nil, nil, mapDomainErr(err)
	}
	if claims.RepoSlug == "" {
		claims.RepoSlug = repo.Slug()
	}
	return claims, repo, nil
}

// verifyRepoSlugAccess rejects any {owner}/{repo} resource request targeting another repository
// with -32003 FORBIDDEN_CROSS_REPO and records an immutable security audit ledger event.
func (s *Service) verifyRepoSlugAccess(ctx context.Context, claims *domain.TokenClaims, owner, repoName string) (*domain.Repository, *jsonrpc.Error) {
	owner = strings.TrimSpace(owner)
	repoName = strings.TrimSuffix(strings.TrimSpace(repoName), ".git")
	if owner == "" || repoName == "" {
		return nil, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "owner and repo URI variables are required", nil)
	}
	reqSlug := owner + "/" + repoName

	boundRepo, err := s.store.GetRepositoryByID(ctx, claims.RepoID)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	expectedSlug := claims.RepoSlug
	if expectedSlug == "" {
		expectedSlug = boundRepo.Slug()
	}

	if reqSlug != expectedSlug {
		s.recordCrossRepoDeny(ctx, claims, reqSlug)
		return nil, newMCPError(CodeForbiddenCrossRepo, "FORBIDDEN_CROSS_REPO",
			fmt.Sprintf("token bound to %s cannot access repository %s", expectedSlug, reqSlug),
			map[string]any{"bound_repo": expectedSlug, "requested_repo": reqSlug})
	}

	resolved, err := s.store.GetRepositoryBySlug(ctx, owner, repoName)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			s.recordCrossRepoDeny(ctx, claims, reqSlug)
			return nil, newMCPError(CodeForbiddenCrossRepo, "FORBIDDEN_CROSS_REPO",
				fmt.Sprintf("repository %s inaccessible for token", reqSlug), nil)
		}
		return nil, mapDomainErr(err)
	}
	if resolved.ID != claims.RepoID {
		s.recordCrossRepoDeny(ctx, claims, reqSlug)
		return nil, newMCPError(CodeForbiddenCrossRepo, "FORBIDDEN_CROSS_REPO",
			fmt.Sprintf("token bound to repo %s cannot access %s", claims.RepoID, resolved.ID), nil)
	}
	return resolved, nil
}

func (s *Service) recordCrossRepoDeny(ctx context.Context, claims *domain.TokenClaims, requestedSlug string) {
	if s.store == nil || claims == nil {
		return
	}
	metaBytes, _ := json.Marshal(map[string]any{
		"bound_repo_id":   claims.RepoID,
		"bound_repo_slug": claims.RepoSlug,
		"requested_slug":  requestedSlug,
	})
	var repoIDPtr, agentIDPtr, tokIDPtr, ipPtr, reqIDPtr *string
	if claims.RepoID != "" {
		v := claims.RepoID
		repoIDPtr = &v
	}
	if claims.AgentIdentityID != "" {
		v := claims.AgentIdentityID
		agentIDPtr = &v
	}
	if claims.TokenID != "" {
		v := claims.TokenID
		tokIDPtr = &v
	}
	if ip := clientIPFromCtx(ctx); ip != "" {
		ipPtr = &ip
	}
	if reqID := auth.RequestIDFromContext(ctx); reqID != "" {
		reqIDPtr = &reqID
	}
	_ = s.store.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:                domain.MustNewID(),
		RepoID:            repoIDPtr,
		ActorUserID:       &claims.OperatorID,
		ActorAgentID:      agentIDPtr,
		CapabilityTokenID: tokIDPtr,
		EventType:         "policy.cross_repo_blocked",
		Severity:          domain.AuditSeveritySecurityBlock,
		ResourceType:      "repository",
		ResourceID:        &requestedSlug,
		Outcome:           domain.AuditOutcomeDenied,
		ClientIP:          ipPtr,
		RequestID:         reqIDPtr,
		MetadataJSON:      string(metaBytes),
		CreatedAt:         domain.FormatUTC(s.clock()),
	})
}

func (s *Service) reviewURL(repo *domain.Repository, stackID string) string {
	base := strings.TrimRight(s.cfg.BaseURL, "/")
	return fmt.Sprintf("%s/%s/%s/stacks/%s", base, repo.OwnerSlug, repo.Name, stackID)
}

func (s *Service) hitlPlanURL(repo *domain.Repository, intentID string) string {
	base := strings.TrimRight(s.cfg.BaseURL, "/")
	return fmt.Sprintf("%s/%s/%s/intents/%s", base, repo.OwnerSlug, repo.Name, intentID)
}

func cloneClaims(c *domain.TokenClaims) *domain.TokenClaims {
	if c == nil {
		return nil
	}
	cp := *c
	cp.Scopes = slices.Clone(c.Scopes)
	cp.PathGlobs = slices.Clone(c.PathGlobs)
	cp.DenyPathGlobs = slices.Clone(c.DenyPathGlobs)
	cp.AllowedBranches = slices.Clone(c.AllowedBranches)
	if c.IntentID != nil {
		v := *c.IntentID
		cp.IntentID = &v
	}
	if c.MaxTokenBudget != nil {
		v := *c.MaxTokenBudget
		cp.MaxTokenBudget = &v
	}
	if c.MaxCostUSD != nil {
		v := *c.MaxCostUSD
		cp.MaxCostUSD = &v
	}
	if c.MaxVerificationRuns != nil {
		v := *c.MaxVerificationRuns
		cp.MaxVerificationRuns = &v
	}
	return &cp
}

func nonNilSlice[T any](in []T) []T {
	if in == nil {
		return []T{}
	}
	return in
}

func normalizeResourceQueryURI(rawURI string) string {
	base, rawQuery, found := strings.Cut(rawURI, "?")
	if !found || rawQuery == "" {
		return rawURI
	}
	pairs := strings.Split(rawQuery, "&")
	outPairs := make([]string, 0, len(pairs))
	for _, pair := range pairs {
		k, v, hasEq := strings.Cut(pair, "=")
		ek := escapeRFC6570QueryToken(k)
		if hasEq {
			outPairs = append(outPairs, ek+"="+escapeRFC6570QueryToken(v))
		} else {
			outPairs = append(outPairs, ek)
		}
	}
	return base + "?" + strings.Join(outPairs, "&")
}

func escapeRFC6570QueryToken(raw string) string {
	if dec, err := url.QueryUnescape(raw); err == nil {
		raw = dec
	}
	// Preserve comma separators while encoding slashes/colons/spaces as %XX so uritemplate matches {?var}.
	escaped := url.QueryEscape(raw)
	escaped = strings.ReplaceAll(escaped, "+", "%20")
	escaped = strings.ReplaceAll(escaped, "%2C", ",")
	escaped = strings.ReplaceAll(escaped, "%2c", ",")
	return escaped
}
