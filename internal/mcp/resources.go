package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/config"
	"github.com/lska367/verset/internal/context/repomap"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/vcs/jjengine"
)

const (
	uriSessionContext = "verset://session/context"
	tmplAgentsMD      = "verset://repo/{owner}/{repo}/agents-md{?subpath}"
	tmplRepoMap       = "verset://repo/{owner}/{repo}/repomap{?focus_paths,max_tokens,ref}"
	tmplIntentDetail  = "verset://repo/{owner}/{repo}/intent/{intent_id}"
	tmplStackDetail   = "verset://repo/{owner}/{repo}/stack/{stack_id}"
	tmplChangeDiff    = "verset://repo/{owner}/{repo}/change/{jj_change_id}/diff{?revision_id,max_tokens}"
	tmplExternalCtx   = "verset://repo/{owner}/{repo}/external/{source_kind}/{external_id}"
	tmplRepoMemory    = "verset://repo/{owner}/{repo}/memory{?max_tokens,category}"
)

func (s *Service) registerResources(srv *sdkmcp.Server) {
	srv.AddResource(&sdkmcp.Resource{
		Name:        "session-context",
		Title:       "Active MCP Capability Session Context",
		Description: "Bound identity triple, repository, intent, allowed globs, remaining verification/token budgets, and live taint state.",
		URI:         uriSessionContext,
		MIMEType:    "application/json",
	}, s.handleSessionContextResource)

	srv.AddResourceTemplate(&sdkmcp.ResourceTemplate{
		Name:        "repo-agents-md",
		Title:       "Repository AGENTS.md Policy & Instructions",
		Description: "Reads root or monorepo subpath AGENTS.md instructions within token budget.",
		URITemplate: tmplAgentsMD,
		MIMEType:    "text/markdown",
	}, s.handleAgentsMDResource)

	srv.AddResourceTemplate(&sdkmcp.ResourceTemplate{
		Name:        "repo-map",
		Title:       "Compressed Repository Symbol Map",
		Description: "Personalized PageRank symbol skeleton map bounded to 1k-2k tokens.",
		URITemplate: tmplRepoMap,
		MIMEType:    "application/json",
	}, s.handleRepoMapResource)

	srv.AddResourceTemplate(&sdkmcp.ResourceTemplate{
		Name:        "intent-detail",
		Title:       "Intent Specification & HITL-1 Plan Detail",
		Description: "Returns Intent acceptance criteria, HITL-1 plan snapshot, and path scope; marks session tainted if origin is external unreviewed.",
		URITemplate: tmplIntentDetail,
		MIMEType:    "application/json",
	}, s.handleIntentResource)

	srv.AddResourceTemplate(&sdkmcp.ResourceTemplate{
		Name:        "stack-detail",
		Title:       "ChangeStack Graph Detail",
		Description: "Returns ordered Changes, jj_change_id nodes, conflict/review state, and verification status.",
		URITemplate: tmplStackDetail,
		MIMEType:    "application/json",
	}, s.handleStackResource)

	srv.AddResourceTemplate(&sdkmcp.ResourceTemplate{
		Name:        "change-diff",
		Title:       "Bounded Unified Diff for a Change",
		Description: "Returns bounded unified diff for a jj_change_id within max_tokens budget.",
		URITemplate: tmplChangeDiff,
		MIMEType:    "application/json",
	}, s.handleChangeDiffResource)

	srv.AddResourceTemplate(&sdkmcp.ResourceTemplate{
		Name:        "external-context",
		Title:       "Untrusted External Context (PR / Issue / Mirror)",
		Description: "Controlled read of untrusted external Forge metadata; permanently taints the active capability token session.",
		URITemplate: tmplExternalCtx,
		MIMEType:    "application/json",
	}, s.handleExternalResource)

	srv.AddResourceTemplate(&sdkmcp.ResourceTemplate{
		Name:        "repo-memory",
		Title:       "Repository Persistent Memory Summary",
		Description: "Returns bounded Markdown summary of structured persistent repo_memory entries for this repository.",
		URITemplate: tmplRepoMemory,
		MIMEType:    "text/markdown",
	}, s.handleRepoMemoryResource)
}

func (s *Service) handleSessionContextResource(ctx context.Context, req *sdkmcp.ReadResourceRequest) (*sdkmcp.ReadResourceResult, error) {
	claims, _, rpcErr := s.requireFreshClaims(ctx, auth.ActionReadRepo, domain.ScopeReadRepo, "", "", "", nil)
	if rpcErr != nil {
		return nil, rpcErr
	}
	summary := s.buildSessionContextSummary(ctx, claims)
	raw, _ := json.Marshal(summary)
	text, est, truncated := truncateToTokens(string(raw), 512)
	return singleResourceResult(req.Params.URI, "application/json", text, TrustTierTrustedLocal, claims.IsTainted(), est, truncated), nil
}

func (s *Service) handleAgentsMDResource(ctx context.Context, req *sdkmcp.ReadResourceRequest) (*sdkmcp.ReadResourceResult, error) {
	u, parts, rpcErr := parseRepoResourceURI(req.Params.URI, 3)
	if rpcErr != nil {
		return nil, rpcErr
	}
	claims, _, rpcErr := s.requireFreshClaims(ctx, auth.ActionReadRepo, domain.ScopeReadRepo, "", "", "", nil)
	if rpcErr != nil {
		return nil, rpcErr
	}
	repo, rpcErr := s.verifyRepoSlugAccess(ctx, claims, parts[0], parts[1])
	if rpcErr != nil {
		return nil, rpcErr
	}

	subpath := strings.TrimSpace(u.Query().Get("subpath"))
	if subpath != "" {
		if strings.HasPrefix(subpath, "/") || strings.Contains(subpath, "\\") || strings.Contains(subpath, "..") {
			return nil, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "subpath must be a safe relative repository path", nil)
		}
		subpath = path.Clean(subpath)
		if subpath == "." {
			subpath = ""
		}
	}

	policy, err := repo.Policy()
	if err != nil {
		return nil, mapDomainErr(err)
	}
	if subpath != "" && repomap.IsReadPathDenied(subpath, policy.ReadDenyPathGlobs) {
		return nil, newMCPError(CodePathScopeDenied, "PATH_SCOPE_DENIED",
			fmt.Sprintf("subpath %q is blocked by repository read_deny_path_globs", subpath), nil)
	}
	if subpath == "" && repomap.IsReadPathDenied("AGENTS.md", policy.ReadDenyPathGlobs) {
		return nil, newMCPError(CodePathScopeDenied, "PATH_SCOPE_DENIED",
			"AGENTS.md is blocked by repository read_deny_path_globs", nil)
	}

	var content string
	tier := TrustTierTrustedLocal
	truncated := false
	if s.context != nil {
		var res *AgentsMDResult
		if denyProv, ok := s.context.(AgentsMDWithDenyProvider); ok {
			res, err = denyProv.ReadAgentsMDWithDeny(ctx, repo.ID, repo.DefaultBranch, subpath, 4096, policy.ReadDenyPathGlobs)
		} else {
			res, err = s.context.ReadAgentsMD(ctx, repo.ID, repo.DefaultBranch, subpath, 4096)
		}
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return nil, sdkmcp.ResourceNotFoundError(req.Params.URI)
			}
			return nil, mapDomainErr(err)
		}
		if res.Path != "" && repomap.IsReadPathDenied(res.Path, policy.ReadDenyPathGlobs) {
			return nil, newMCPError(CodePathScopeDenied, "PATH_SCOPE_DENIED",
				fmt.Sprintf("%s is blocked by repository read_deny_path_globs", res.Path), nil)
		}
		content = res.Content
		if res.TrustTier == TrustTierUntrustedExternal {
			tier = TrustTierUntrustedExternal
		}
		truncated = res.Truncated
	} else if subpath == "" {
		content = repo.AgentsMDCached
	} else {
		return nil, newMCPError(CodeInvalidParams, "CONTEXT_UNAVAILABLE", "context provider not configured for subpath AGENTS.md read", nil)
	}

	if tier == TrustTierUntrustedExternal {
		s.taintOnUntrustedRead(ctx, claims, "read_untrusted:agents_md:"+repo.Slug())
	}

	trimmed, est, extraTrunc := truncateToTokens(content, 4096)
	return singleResourceResult(req.Params.URI, "text/markdown", trimmed, tier, claims.IsTainted(), est, truncated || extraTrunc), nil
}

func (s *Service) handleRepoMapResource(ctx context.Context, req *sdkmcp.ReadResourceRequest) (*sdkmcp.ReadResourceResult, error) {
	u, parts, rpcErr := parseRepoResourceURI(req.Params.URI, 3)
	if rpcErr != nil {
		return nil, rpcErr
	}
	claims, _, rpcErr := s.requireFreshClaims(ctx, auth.ActionReadRepo, domain.ScopeReadRepo, "", "", "", nil)
	if rpcErr != nil {
		return nil, rpcErr
	}
	repo, rpcErr := s.verifyRepoSlugAccess(ctx, claims, parts[0], parts[1])
	if rpcErr != nil {
		return nil, rpcErr
	}
	if s.context == nil {
		return nil, newMCPError(CodeInvalidParams, "CONTEXT_UNAVAILABLE", "context provider not configured", nil)
	}

	q := u.Query()
	ref := strings.TrimSpace(q.Get("ref"))
	if ref == "" {
		ref = "trunk"
	}
	maxTokens := clampInt(parseOptionalInt(q.Get("max_tokens"), s.cfg.RepoMapMaxTokens), config.MinRepoMapMaxTokens, config.MaxRepoMapMaxTokens)
	focusPaths := splitCSV(q.Get("focus_paths"), 20)

	policy, err := repo.Policy()
	if err != nil {
		return nil, mapDomainErr(err)
	}

	res, err := s.context.GetRepoMap(ctx, RepoMapRequest{
		RepoID:            repo.ID,
		Ref:               ref,
		FocusPaths:        focusPaths,
		MaxTokens:         maxTokens,
		ReadDenyPathGlobs: policy.ReadDenyPathGlobs,
	})
	if err != nil {
		return nil, mapDomainErr(err)
	}
	filterRepoMapResultDenied(res, policy.ReadDenyPathGlobs)
	raw, _ := json.Marshal(res)
	return singleResourceResult(req.Params.URI, "application/json", string(raw), TrustTierTrustedLocal, claims.IsTainted(), res.EstimatedTokens, res.Truncated), nil
}

func (s *Service) handleIntentResource(ctx context.Context, req *sdkmcp.ReadResourceRequest) (*sdkmcp.ReadResourceResult, error) {
	_, parts, rpcErr := parseRepoResourceURI(req.Params.URI, 4)
	if rpcErr != nil {
		return nil, rpcErr
	}
	intentID := parts[3]
	if !domain.ValidateUUIDv7(intentID) {
		return nil, newMCPError(CodeInvalidParams, "INVALID_PARAMS", fmt.Sprintf("invalid intent_id %q", intentID), nil)
	}

	claims, _, rpcErr := s.requireFreshClaims(ctx, auth.ActionReadRepo, domain.ScopeReadRepo, "", "", "", nil)
	if rpcErr != nil {
		return nil, rpcErr
	}
	repo, rpcErr := s.verifyRepoSlugAccess(ctx, claims, parts[0], parts[1])
	if rpcErr != nil {
		return nil, rpcErr
	}
	claims, _, rpcErr = s.requireFreshClaims(ctx, auth.ActionReadRepo, domain.ScopeReadRepo, repo.ID, intentID, "", nil)
	if rpcErr != nil {
		return nil, rpcErr
	}

	intent, err := s.store.GetIntentByID(ctx, intentID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, sdkmcp.ResourceNotFoundError(req.Params.URI)
		}
		return nil, mapDomainErr(err)
	}
	if intent.RepoID != repo.ID {
		s.recordCrossRepoDeny(ctx, claims, intent.RepoID)
		return nil, newMCPError(CodeForbiddenCrossRepo, "FORBIDDEN_CROSS_REPO",
			fmt.Sprintf("intent %s does not belong to %s", intent.ID, repo.Slug()), nil)
	}

	tier := TrustTierTrustedLocal
	if intent.IsTainted || intent.OriginKind == domain.IntentOriginExternalIssue {
		tier = TrustTierUntrustedExternal
		s.taintOnUntrustedRead(ctx, claims, "read_untrusted:intent:"+intent.ID)
	}

	out := buildIntentGetOutput(intent, claims, true)
	raw, _ := json.Marshal(out)
	text, est, truncated := truncateToTokens(string(raw), 4096)
	return singleResourceResult(req.Params.URI, "application/json", text, tier, claims.IsTainted(), est, truncated), nil
}

func (s *Service) handleStackResource(ctx context.Context, req *sdkmcp.ReadResourceRequest) (*sdkmcp.ReadResourceResult, error) {
	_, parts, rpcErr := parseRepoResourceURI(req.Params.URI, 4)
	if rpcErr != nil {
		return nil, rpcErr
	}
	stackID := parts[3]
	if !domain.ValidateUUIDv7(stackID) {
		return nil, newMCPError(CodeInvalidParams, "INVALID_PARAMS", fmt.Sprintf("invalid stack_id %q", stackID), nil)
	}

	claims, _, rpcErr := s.requireFreshClaims(ctx, auth.ActionReadRepo, domain.ScopeReadRepo, "", "", "", nil)
	if rpcErr != nil {
		return nil, rpcErr
	}
	repo, rpcErr := s.verifyRepoSlugAccess(ctx, claims, parts[0], parts[1])
	if rpcErr != nil {
		return nil, rpcErr
	}

	stack, err := s.store.GetStackByID(ctx, stackID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, sdkmcp.ResourceNotFoundError(req.Params.URI)
		}
		return nil, mapDomainErr(err)
	}
	if stack.RepoID != repo.ID {
		s.recordCrossRepoDeny(ctx, claims, stack.RepoID)
		return nil, newMCPError(CodeForbiddenCrossRepo, "FORBIDDEN_CROSS_REPO",
			fmt.Sprintf("stack %s does not belong to %s", stack.ID, repo.Slug()), nil)
	}

	tier := TrustTierTrustedLocal
	if stack.SourceKind == domain.StackSourceMirror {
		tier = TrustTierUntrustedExternal
		s.taintOnUntrustedRead(ctx, claims, "read_untrusted:stack:"+stack.ID)
	}

	detail, err := s.buildStackView(ctx, repo.ID, stack, true, nil)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	raw, _ := json.Marshal(detail)
	text, est, truncated := truncateToTokens(string(raw), 4096)
	return singleResourceResult(req.Params.URI, "application/json", text, tier, claims.IsTainted(), est, truncated), nil
}

func (s *Service) handleChangeDiffResource(ctx context.Context, req *sdkmcp.ReadResourceRequest) (*sdkmcp.ReadResourceResult, error) {
	u, parts, rpcErr := parseRepoResourceURI(req.Params.URI, 5)
	if rpcErr != nil {
		return nil, rpcErr
	}
	jjChangeID := strings.TrimSpace(parts[3])
	if jjChangeID == "" {
		return nil, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "jj_change_id is required", nil)
	}

	claims, _, rpcErr := s.requireFreshClaims(ctx, auth.ActionReadRepo, domain.ScopeReadRepo, "", "", "", nil)
	if rpcErr != nil {
		return nil, rpcErr
	}
	repo, rpcErr := s.verifyRepoSlugAccess(ctx, claims, parts[0], parts[1])
	if rpcErr != nil {
		return nil, rpcErr
	}

	change, err := s.store.GetChangeByJJID(ctx, repo.ID, jjChangeID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, sdkmcp.ResourceNotFoundError(req.Params.URI)
		}
		return nil, mapDomainErr(err)
	}

	q := u.Query()
	revID := strings.TrimSpace(q.Get("revision_id"))
	if revID == "" {
		if change.CurrentRevisionID == nil || *change.CurrentRevisionID == "" {
			return nil, sdkmcp.ResourceNotFoundError(req.Params.URI)
		}
		revID = *change.CurrentRevisionID
	}
	rev, err := s.store.GetChangeRevisionByID(ctx, revID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, sdkmcp.ResourceNotFoundError(req.Params.URI)
		}
		return nil, mapDomainErr(err)
	}
	if rev.ChangeID != change.ID {
		return nil, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "revision_id does not belong to target change", nil)
	}

	baseCommitSHA := ""
	if len(rev.ParentCommitSHAs) > 0 {
		baseCommitSHA = rev.ParentCommitSHAs[0]
	} else if st, err := s.store.GetStackByID(ctx, change.StackID); err == nil && st != nil {
		baseCommitSHA = st.BaseCommitSHA
	}

	diffRes, err := s.engine.GetDiff(ctx, repo.ID, baseCommitSHA, rev.CommitSHA)
	if err != nil {
		return nil, mapDomainErr(err)
	}

	maxTokens := clampInt(parseOptionalInt(q.Get("max_tokens"), 4096), 256, 4096)
	payload, est, truncated := formatBoundedDiffPayload(jjChangeID, rev.ID, diffRes, maxTokens)

	tier := TrustTierTrustedLocal
	if change.TaintedOrigin {
		tier = TrustTierUntrustedExternal
		s.taintOnUntrustedRead(ctx, claims, "read_untrusted:change:"+change.JJChangeID)
	}

	return singleResourceResult(req.Params.URI, "application/json", payload, tier, claims.IsTainted(), est, truncated), nil
}

func (s *Service) handleExternalResource(ctx context.Context, req *sdkmcp.ReadResourceRequest) (*sdkmcp.ReadResourceResult, error) {
	_, parts, rpcErr := parseRepoResourceURI(req.Params.URI, 5)
	if rpcErr != nil {
		return nil, rpcErr
	}
	sourceKind := strings.TrimSpace(parts[3])
	externalID := strings.TrimSpace(parts[4])

	// Validate repo isolation and read:external_context BEFORE reading or tainting.
	claims, _, rpcErr := s.requireFreshClaims(ctx, auth.ActionReadExternalContext, domain.ScopeReadExternalContext, "", "", "", nil)
	if rpcErr != nil {
		return nil, rpcErr
	}
	repo, rpcErr := s.verifyRepoSlugAccess(ctx, claims, parts[0], parts[1])
	if rpcErr != nil {
		return nil, rpcErr
	}
	if s.external == nil {
		return nil, newMCPError(CodeInvalidParams, "EXTERNAL_UNAVAILABLE", "external context provider not configured", nil)
	}

	extRes, err := s.external.GetExternalContext(ctx, repo, sourceKind, externalID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, sdkmcp.ResourceNotFoundError(req.Params.URI)
		}
		return nil, mapDomainErr(err)
	}
	extRes.TrustTier = TrustTierUntrustedExternal

	// Enforce irreversible sticky taint persistence immediately on successful read of untrusted input.
	taintReason := fmt.Sprintf("read_untrusted:external:%s/%s", sourceKind, externalID)
	if err := s.taintOnUntrustedRead(ctx, claims, taintReason); err != nil {
		return nil, mapDomainErr(err)
	}

	raw, _ := json.Marshal(extRes)
	text, est, truncated := truncateToTokens(string(raw), 3072)
	return singleResourceResult(req.Params.URI, "application/json", text, TrustTierUntrustedExternal, true, est, truncated), nil
}

func (s *Service) handleRepoMemoryResource(ctx context.Context, req *sdkmcp.ReadResourceRequest) (*sdkmcp.ReadResourceResult, error) {
	u, parts, rpcErr := parseRepoResourceURI(req.Params.URI, 3)
	if rpcErr != nil {
		return nil, rpcErr
	}
	claims, _, rpcErr := s.requireFreshClaims(ctx, auth.ActionReadRepo, domain.ScopeReadRepo, "", "", "", nil)
	if rpcErr != nil {
		return nil, rpcErr
	}
	repo, rpcErr := s.verifyRepoSlugAccess(ctx, claims, parts[0], parts[1])
	if rpcErr != nil {
		return nil, rpcErr
	}
	memStore, ok := s.store.(domain.RepoMemoryStore)
	if !ok {
		return nil, newMCPError(CodeInvalidParams, "MEMORY_UNAVAILABLE", "repository memory store not configured", nil)
	}

	q := u.Query()
	maxTokens := clampInt(parseOptionalInt(q.Get("max_tokens"), repomap.DefaultMemorySummaryTokens), 64, 4096)
	category := strings.TrimSpace(q.Get("category"))

	memSvc := repomap.NewMemoryService(memStore)
	summary, est, truncated, err := memSvc.RenderMemorySummaryDetailed(ctx, repo.ID, category, maxTokens)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	return singleResourceResult(req.Params.URI, "text/markdown", summary, TrustTierTrustedLocal, claims.IsTainted(), est, truncated), nil
}

func (s *Service) taintOnUntrustedRead(ctx context.Context, claims *domain.TokenClaims, reason string) error {
	if claims == nil || claims.TokenID == "" {
		return nil
	}
	meta := auth.AuditMeta{
		ClientIP:  clientIPFromCtx(ctx),
		RequestID: auth.RequestIDFromContext(ctx),
	}
	if err := s.tokens.MarkTainted(ctx, claims.TokenID, domain.TaintTainted, reason, meta); err != nil {
		return err
	}
	if claims.TaintState != domain.TaintQuarantined {
		claims.TaintState = domain.TaintTainted
		claims.TaintReason = reason
	}
	return nil
}

func singleResourceResult(
	uri, mimeType, text string,
	trustTier TrustTier,
	taintedSession bool,
	estTokens int,
	truncated bool,
) *sdkmcp.ReadResourceResult {
	meta := sdkmcp.Meta{
		"io.verset/trust_tier":       string(trustTier),
		"io.verset/tainted_session":  taintedSession,
		"io.verset/estimated_tokens": estTokens,
		"io.verset/truncated":        truncated,
	}
	return &sdkmcp.ReadResourceResult{
		Meta: meta,
		Contents: []*sdkmcp.ResourceContents{{
			URI:      uri,
			MIMEType: mimeType,
			Text:     text,
			Meta:     meta,
		}},
	}
}

func parseRepoResourceURI(rawURI string, minParts int) (*url.URL, []string, *jsonrpc.Error) {
	u, err := url.Parse(rawURI)
	if err != nil || u.Scheme != "verset" || u.Host != "repo" {
		return nil, nil, newMCPError(CodeInvalidParams, "INVALID_URI", fmt.Sprintf("invalid verset repo URI %q", rawURI), nil)
	}
	trimmed := strings.TrimPrefix(u.Path, "/")
	parts := strings.Split(trimmed, "/")
	if len(parts) < minParts {
		return nil, nil, newMCPError(CodeInvalidParams, "INVALID_URI", fmt.Sprintf("malformed repo URI %q", rawURI), nil)
	}
	return u, parts, nil
}

func formatBoundedDiffPayload(jjChangeID, revisionID string, diffRes *jjengine.UnifiedDiffResult, maxTokens int) (string, int, bool) {
	type diffEnvelope struct {
		JJChangeID      string              `json:"jj_change_id"`
		RevisionID      string              `json:"revision_id"`
		BaseCommitSHA   string              `json:"base_commit_sha"`
		HeadCommitSHA   string              `json:"head_commit_sha"`
		Truncated       bool                `json:"truncated"`
		OmittedFiles    int                 `json:"omitted_files"`
		Files           []jjengine.DiffFile `json:"files"`
	}

	env := diffEnvelope{
		JJChangeID:    jjChangeID,
		RevisionID:    revisionID,
		BaseCommitSHA: diffRes.BaseCommitSHA,
		HeadCommitSHA: diffRes.HeadCommitSHA,
		Files:         make([]jjengine.DiffFile, 0, len(diffRes.Files)),
	}

	usedTokens := 64 // envelope overhead
	for _, f := range diffRes.Files {
		fileCost := estimateTokens(f.Path) + estimateTokens(f.UnifiedDiff) + 24
		if usedTokens+fileCost > maxTokens && len(env.Files) > 0 {
			env.Truncated = true
			env.OmittedFiles++
			continue
		}
		if usedTokens+fileCost > maxTokens {
			budgetForPatch := max(maxTokens-usedTokens-estimateTokens(f.Path)-32, 64)
			trimmedPatch, _, didTrim := truncateToTokens(f.UnifiedDiff, budgetForPatch)
			f.UnifiedDiff = trimmedPatch
			f.Truncated = f.Truncated || didTrim
			env.Truncated = true
		}
		env.Files = append(env.Files, f)
		usedTokens += estimateTokens(f.Path) + estimateTokens(f.UnifiedDiff) + 24
	}

	raw, _ := json.Marshal(env)
	return string(raw), estimateTokens(string(raw)), env.Truncated
}

func splitCSV(raw string, maxItems int) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, min(len(parts), maxItems))
	for _, p := range parts {
		v := strings.TrimSpace(p)
		if v == "" {
			continue
		}
		out = append(out, v)
		if maxItems > 0 && len(out) >= maxItems {
			break
		}
	}
	return out
}

func parseOptionalInt(raw string, fallback int) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return v
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
