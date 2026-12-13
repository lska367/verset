package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/config"
	"github.com/lska367/verset/internal/context/repomap"
	"github.com/lska367/verset/internal/domain"
	vmcp "github.com/lska367/verset/internal/mcp"
	"github.com/lska367/verset/internal/vcs/jjengine"
	"github.com/lska367/verset/internal/verify"
)

// repomapContextAdapter adapts *repomap.Service to vmcp.ContextProvider,
// vmcp.AgentsMDWithDenyProvider, and vmcp.FileContentProvider so internal/mcp
// stays cleanly wired to repository-scoped read-deny enforcement.
type repomapContextAdapter struct {
	svc *repomap.Service
}

var (
	_ vmcp.ContextProvider          = (*repomapContextAdapter)(nil)
	_ vmcp.AgentsMDWithDenyProvider = (*repomapContextAdapter)(nil)
	_ vmcp.FileContentProvider      = (*repomapContextAdapter)(nil)
)

func newRepomapContextAdapter(svc *repomap.Service) *repomapContextAdapter {
	return &repomapContextAdapter{svc: svc}
}

func (a *repomapContextAdapter) GetRepoMap(ctx context.Context, req vmcp.RepoMapRequest) (*vmcp.RepoMapResult, error) {
	res, err := a.svc.GetRepoMap(ctx, repomap.RepoMapRequest{
		RepoID:            req.RepoID,
		Ref:               req.Ref,
		FocusPaths:        req.FocusPaths,
		SymbolHints:       req.SymbolHints,
		MaxTokens:         req.MaxTokens,
		ReadDenyPathGlobs: req.ReadDenyPathGlobs,
	})
	if err != nil {
		return nil, err
	}

	entries := make([]vmcp.RepoMapFileEntry, len(res.Entries))
	for i, entry := range res.Entries {
		syms := make([]vmcp.RepoMapSymbol, len(entry.Symbols))
		for j, sym := range entry.Symbols {
			syms[j] = vmcp.RepoMapSymbol{
				Kind:      sym.Kind,
				Name:      sym.Name,
				Signature: sym.Signature,
				Line:      sym.Line,
			}
		}
		entries[i] = vmcp.RepoMapFileEntry{
			Path:      entry.Path,
			Language:  entry.Language,
			RankScore: entry.RankScore,
			Symbols:   syms,
		}
	}

	return &vmcp.RepoMapResult{
		SnapshotID:      res.SnapshotID,
		TreeSHA:         res.TreeSHA,
		CacheHit:        res.CacheHit,
		EstimatedTokens: res.EstimatedTokens,
		MaxTokens:       res.MaxTokens,
		Truncated:       res.Truncated,
		OmittedFiles:    res.OmittedFiles,
		RepoMapText:     res.RepoMapText,
		Entries:         entries,
	}, nil
}

func (a *repomapContextAdapter) SearchLexical(ctx context.Context, req vmcp.LexicalSearchRequest) (*vmcp.LexicalSearchResult, error) {
	res, err := a.svc.SearchLexical(ctx, repomap.LexicalSearchRequest{
		RepoID:            req.RepoID,
		Query:             req.Query,
		IsRegex:           req.IsRegex,
		CaseSensitive:     req.CaseSensitive,
		Ref:               req.Ref,
		PathGlobs:         req.PathGlobs,
		ReadDenyPathGlobs: req.ReadDenyPathGlobs,
		MaxResults:        req.MaxResults,
		MaxTokens:         req.MaxTokens,
	})
	if err != nil {
		return nil, err
	}

	matches := make([]vmcp.LexicalMatch, len(res.Matches))
	for i, m := range res.Matches {
		matches[i] = vmcp.LexicalMatch{
			Path:      m.Path,
			Line:      m.Line,
			Snippet:   m.Snippet,
			TrustTier: m.TrustTier,
		}
	}

	return &vmcp.LexicalSearchResult{
		TreeSHA:              res.TreeSHA,
		EstimatedTokens:      res.EstimatedTokens,
		Truncated:            res.Truncated,
		TotalMatchesEstimate: res.TotalMatchesEstimate,
		Matches:              matches,
	}, nil
}

func (a *repomapContextAdapter) ReadAgentsMD(ctx context.Context, repoID, ref, subpath string, maxTokens int) (*vmcp.AgentsMDResult, error) {
	return a.ReadAgentsMDWithDeny(ctx, repoID, ref, subpath, maxTokens, nil)
}

func (a *repomapContextAdapter) ReadAgentsMDWithDeny(ctx context.Context, repoID, ref, subpath string, maxTokens int, denyGlobs []string) (*vmcp.AgentsMDResult, error) {
	res, err := a.svc.ReadAgentsMD(ctx, repoID, ref, subpath, maxTokens, denyGlobs...)
	if err != nil {
		return nil, err
	}

	tier := vmcp.TrustTierTrustedLocal
	if res.TrustTier == repomap.TrustTierUntrustedExternal {
		tier = vmcp.TrustTierUntrustedExternal
	}

	return &vmcp.AgentsMDResult{
		Content:         res.Content,
		Path:            res.Path,
		TreeSHA:         res.TreeSHA,
		TrustTier:       tier,
		EstimatedTokens: res.EstimatedTokens,
		Truncated:       res.Truncated,
	}, nil
}

func (a *repomapContextAdapter) ReadFileContent(ctx context.Context, req vmcp.FileContentRequest) (*vmcp.FileContentResult, error) {
	res, err := a.svc.ReadFileContent(ctx, req.RepoID, req.Ref, req.Path, req.ReadDenyPathGlobs, req.MaxBytes)
	if err != nil {
		return nil, err
	}

	tier := vmcp.TrustTierTrustedLocal
	if res.TrustTier == repomap.TrustTierUntrustedExternal {
		tier = vmcp.TrustTierUntrustedExternal
	}

	return &vmcp.FileContentResult{
		Path:      res.Path,
		Ref:       res.Ref,
		TreeSHA:   res.TreeSHA,
		BlobSHA:   res.BlobSHA,
		SizeBytes: res.SizeBytes,
		IsBinary:  res.IsBinary,
		Content:   res.Content,
		Truncated: res.Truncated,
		TrustTier: tier,
	}, nil
}

// jjCodeOwnersAdapter bridges *jjengine.Service CODEOWNERS parsing to vmcp.CodeOwnersPort
// while enforcing repository read_deny_path_globs and resolving jj_change_id:/trunk refs.
type jjCodeOwnersAdapter struct {
	jjSvc *jjengine.Service
	store domain.Store
}

var _ vmcp.CodeOwnersPort = (*jjCodeOwnersAdapter)(nil)

func newJJCodeOwnersAdapter(jjSvc *jjengine.Service, store domain.Store) *jjCodeOwnersAdapter {
	return &jjCodeOwnersAdapter{jjSvc: jjSvc, store: store}
}

func (a *jjCodeOwnersAdapter) MatchCodeOwners(ctx context.Context, repo *domain.Repository, ref string, paths []string) (*vmcp.CodeOwnersResult, error) {
	if a == nil || a.jjSvc == nil || repo == nil {
		return nil, fmt.Errorf("%w: codeowners adapter not initialized", domain.ErrInvalidInput)
	}
	policy, err := repo.Policy()
	if err != nil {
		return nil, err
	}

	gitRef, err := a.resolveGitRef(ctx, repo, ref)
	if err != nil {
		return nil, err
	}

	co, err := a.loadNonDeniedCodeOwners(ctx, repo.ID, gitRef, policy.ReadDenyPathGlobs)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return nil, err
	}

	pathOwners := make(map[string][]string, len(paths))
	if co == nil {
		for _, p := range paths {
			pathOwners[p] = []string{}
		}
		return &vmcp.CodeOwnersResult{
			SourcePath:     "",
			Found:          false,
			PathOwners:     pathOwners,
			RequiredOwners: []string{},
		}, nil
	}

	for _, p := range paths {
		matched := co.MatchPath(p)
		if matched == nil {
			pathOwners[p] = []string{}
		} else {
			pathOwners[p] = slices.Clone(matched)
		}
	}
	return &vmcp.CodeOwnersResult{
		SourcePath:     co.Path,
		Found:          true,
		PathOwners:     pathOwners,
		RequiredOwners: co.RequiredOwners(paths),
	}, nil
}

func (a *jjCodeOwnersAdapter) loadNonDeniedCodeOwners(ctx context.Context, repoID, gitRef string, denyGlobs []string) (*jjengine.CodeOwnersFile, error) {
	if len(denyGlobs) == 0 {
		return a.jjSvc.LoadCodeOwners(ctx, repoID, gitRef)
	}
	for _, cand := range []string{".github/CODEOWNERS", "CODEOWNERS", "docs/CODEOWNERS"} {
		if repomap.IsReadPathDenied(cand, denyGlobs) {
			continue
		}
		blob, err := a.jjSvc.ReadFile(ctx, repoID, gitRef, cand, 512*1024)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				continue
			}
			return nil, err
		}
		if blob.IsBinary {
			continue
		}
		return jjengine.ParseCodeOwners(blob.Content, cand, blob.Ref), nil
	}
	return nil, domain.ErrNotFound
}

func (a *jjCodeOwnersAdapter) resolveGitRef(ctx context.Context, repo *domain.Repository, ref string) (string, error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" || trimmed == "trunk" {
		branch := strings.TrimSpace(repo.DefaultBranch)
		if branch == "" {
			branch = "main"
		}
		return "refs/heads/" + branch, nil
	}
	if strings.HasPrefix(trimmed, "jj_change_id:") {
		jjID := strings.TrimPrefix(trimmed, "jj_change_id:")
		if !domain.ValidateJJChangeID(jjID) {
			return "", fmt.Errorf("%w: invalid jj_change_id %q", domain.ErrInvalidInput, jjID)
		}
		if a.store == nil {
			return "", fmt.Errorf("%w: store unavailable to resolve jj_change_id", domain.ErrInvalidInput)
		}
		ch, err := a.store.GetChangeByJJID(ctx, repo.ID, jjID)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(ch.CurrentCommitSHA) == "" {
			return "", fmt.Errorf("%w: change %s has no commit", domain.ErrNotFound, jjID)
		}
		return ch.CurrentCommitSHA, nil
	}
	if strings.HasPrefix(trimmed, "commit:") {
		return strings.TrimSpace(strings.TrimPrefix(trimmed, "commit:")), nil
	}
	return trimmed, nil
}

// buildMCPPatchRequest constructs a vmcp.PatchRequest preserving InsertAfter/InsertBefore positioning.
func buildMCPPatchRequest(req vmcp.PatchRequest, insertAfter, insertBefore *string) vmcp.PatchRequest {
	req.InsertAfterJJChangeID = insertAfter
	req.InsertBeforeJJChangeID = insertBefore
	return req
}

// newWiredMCPService constructs a fully wired *vmcp.Service shared by HTTP (`/mcp`) and `verset mcp stdio`.
func newWiredMCPService(
	cfg *config.Config,
	store domain.Store,
	blobs domain.BlobStore,
	tokenSvc *auth.TokenService,
	jjSvc *jjengine.Service,
	repomapSvc *repomap.Service,
	verifyOrch *verify.Orchestrator,
) (*vmcp.Service, error) {
	ctxAdapter := newRepomapContextAdapter(repomapSvc)
	return vmcp.NewService(vmcp.Dependencies{
		Config:              cfg,
		DefaultVerifyRunner: cfg.VerifyRunner,
		Store:               store,
		Blobs:               blobs,
		Tokens:              tokenSvc,
		Engine:              jjSvc,
		Context:             ctxAdapter,
		Files:               ctxAdapter,
		CodeOwners:          newJJCodeOwnersAdapter(jjSvc, store),
		Verifications:       newVerifyTriggerAdapter(verifyOrch, store),
	})
}
