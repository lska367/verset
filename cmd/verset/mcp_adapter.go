package main

import (
	"context"

	"github.com/verset-dev/verset/internal/context/repomap"
	vmcp "github.com/verset-dev/verset/internal/mcp"
)

// repomapContextAdapter adapts *repomap.Service to the narrow vmcp.ContextProvider interface
// so internal/mcp stays decoupled from internal/context/repomap.
type repomapContextAdapter struct {
	svc *repomap.Service
}

var _ vmcp.ContextProvider = (*repomapContextAdapter)(nil)

func newRepomapContextAdapter(svc *repomap.Service) *repomapContextAdapter {
	return &repomapContextAdapter{svc: svc}
}

func (a *repomapContextAdapter) GetRepoMap(ctx context.Context, req vmcp.RepoMapRequest) (*vmcp.RepoMapResult, error) {
	res, err := a.svc.GetRepoMap(ctx, repomap.RepoMapRequest{
		RepoID:      req.RepoID,
		Ref:         req.Ref,
		FocusPaths:  req.FocusPaths,
		SymbolHints: req.SymbolHints,
		MaxTokens:   req.MaxTokens,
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
		RepoID:        req.RepoID,
		Query:         req.Query,
		IsRegex:       req.IsRegex,
		CaseSensitive: req.CaseSensitive,
		Ref:           req.Ref,
		PathGlobs:     req.PathGlobs,
		MaxResults:    req.MaxResults,
		MaxTokens:     req.MaxTokens,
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
	res, err := a.svc.ReadAgentsMD(ctx, repoID, ref, subpath, maxTokens)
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
