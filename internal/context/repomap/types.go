// Package repomap implements Verset's pure-Go AST and state-machine structured code context engine,
// Personalized PageRank token-budget compression, content-addressed snapshot caching, and RE2-safe
// lexical search strictly sandboxed to bare Git tree objects.
package repomap

import "context"

const (
	// TrustTierTrustedLocal marks context read from vetted repository refs.
	TrustTierTrustedLocal = "trusted_local"
	// TrustTierUntrustedExternal marks context read from unvetted external mirror refs.
	TrustTierUntrustedExternal = "untrusted_external"

	// DefaultRepoMapTokens matches config.DefaultRepoMapMaxTokens (1500).
	DefaultRepoMapTokens = 1500
	MinRepoMapTokens     = 256
	MaxRepoMapTokens     = 2048

	// DefaultLexicalTokens and limits align with 03-mcp-and-api-contracts.md Tool 4.
	DefaultLexicalTokens  = 2048
	MinLexicalTokens      = 256
	MaxLexicalTokens      = 4096
	DefaultLexicalResults = 25
	MaxLexicalResults     = 50
	MaxLexicalLineChars   = 240

	// DefaultAgentsMDTokens caps AGENTS.md reads.
	DefaultAgentsMDTokens = 4096

	// DefaultMaxFileReadBytes is the default byte ceiling for ReadFileContent.
	DefaultMaxFileReadBytes = 64 * 1024

	// DefaultMemorySummaryTokens is the default token budget for RenderMemorySummary.
	DefaultMemorySummaryTokens = 2048

	// MaxSourceFileBytes skips oversized generated/minified blobs during indexing & search (512 KiB).
	MaxSourceFileBytes int64 = 512 * 1024
)

// RepoMapRequest configures compressed structural skeleton generation for a repository snapshot.
type RepoMapRequest struct {
	RepoID            string   `json:"repo_id"`
	Ref               string   `json:"ref,omitempty"`
	FocusPaths        []string `json:"focus_paths,omitempty"`
	SymbolHints       []string `json:"symbol_hints,omitempty"`
	MaxTokens         int      `json:"max_tokens,omitempty"`
	ReadDenyPathGlobs []string `json:"read_deny_path_globs,omitempty"`
}

// GenerateRequest is a backwards-compatible alias for RepoMapRequest.
type GenerateRequest = RepoMapRequest

// RepoMapSymbol represents a single extracted language declaration at a 1-based line number.
type RepoMapSymbol struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Signature string `json:"signature"`
	Line      int    `json:"line"`
}

// RepoMapEntry summarizes a ranked repository file and its rendered symbols.
type RepoMapEntry struct {
	Path      string          `json:"path"`
	Language  string          `json:"language"`
	RankScore float64         `json:"rank_score"`
	Symbols   []RepoMapSymbol `json:"symbols"`
}

// RepoMapResult matches Tool 3 (`repo_map_get`) structuredContent output schema.
type RepoMapResult struct {
	SnapshotID      string         `json:"snapshot_id"`
	TreeSHA         string         `json:"tree_sha"`
	CacheHit        bool           `json:"cache_hit"`
	EstimatedTokens int            `json:"estimated_tokens"`
	MaxTokens       int            `json:"max_tokens"`
	Truncated       bool           `json:"truncated"`
	OmittedFiles    int            `json:"omitted_files"`
	RepoMapText     string         `json:"repo_map_text"`
	Entries         []RepoMapEntry `json:"entries"`
}

// LexicalSearchRequest configures RE2-safe search across a resolved repository tree.
type LexicalSearchRequest struct {
	RepoID            string   `json:"repo_id"`
	Query             string   `json:"query"`
	IsRegex           bool     `json:"is_regex,omitempty"`
	CaseSensitive     bool     `json:"case_sensitive,omitempty"`
	Ref               string   `json:"ref,omitempty"`
	PathGlobs         []string `json:"path_globs,omitempty"`
	ReadDenyPathGlobs []string `json:"read_deny_path_globs,omitempty"`
	MaxResults        int      `json:"max_results,omitempty"`
	MaxTokens         int      `json:"max_tokens,omitempty"`
}

// LexicalMatch describes a single line match truncated safely within snippet bounds.
type LexicalMatch struct {
	Path      string `json:"path"`
	Line      int    `json:"line"`
	Snippet   string `json:"snippet"`
	TrustTier string `json:"trust_tier"`
}

// LexicalSearchResult matches Tool 4 (`code_search_lexical`) structuredContent output schema.
type LexicalSearchResult struct {
	TreeSHA              string         `json:"tree_sha"`
	EstimatedTokens      int            `json:"estimated_tokens"`
	Truncated            bool           `json:"truncated"`
	TotalMatchesEstimate int            `json:"total_matches_estimate"`
	Matches              []LexicalMatch `json:"matches"`
}

// AgentsMDResult contains resolved repository or nearest-ancestor AGENTS.md policy instructions.
type AgentsMDResult struct {
	TreeSHA         string `json:"tree_sha"`
	Path            string `json:"path"`
	Content         string `json:"content"`
	TrustTier       string `json:"trust_tier"`
	EstimatedTokens int    `json:"estimated_tokens"`
	Truncated       bool   `json:"truncated"`
}

// FileContentResult holds bounded text/binary metadata read safely from a Git repository tree blob.
type FileContentResult struct {
	Path      string `json:"path"`
	Ref       string `json:"ref"`
	TreeSHA   string `json:"tree_sha"`
	BlobSHA   string `json:"blob_sha"`
	SizeBytes int64  `json:"size_bytes"`
	IsBinary  bool   `json:"is_binary"`
	Content   string `json:"content"`
	Truncated bool   `json:"truncated"`
	TrustTier string `json:"trust_tier"`
}

// ExtractedFile captures parsed declarations and cross-file dependency signals for one source file.
type ExtractedFile struct {
	Language string          `json:"language"`
	Symbols  []RepoMapSymbol `json:"symbols"`
	Imports  []string        `json:"imports,omitempty"`
	Refs     []string        `json:"refs,omitempty"`
}

// FileTopology stores per-file AST/structural symbols and dependency edges inside the cached blob.
type FileTopology struct {
	Path     string          `json:"path"`
	Language string          `json:"language"`
	Symbols  []RepoMapSymbol `json:"symbols"`
	Imports  []string        `json:"imports,omitempty"`
	Refs     []string        `json:"refs,omitempty"`
	ByteSize int64           `json:"byte_size"`
}

// RepoTopologySnapshot is the content-addressed AST/symbol graph stored in BlobStore per tree_sha.
type RepoTopologySnapshot struct {
	SchemaVersion int            `json:"schema_version"`
	RepoID        string         `json:"repo_id"`
	TreeSHA       string         `json:"tree_sha"`
	Files         []FileTopology `json:"files"`
}

// SymbolExtractor defines a pluggable pure-Go symbol and reference parser for a language family.
type SymbolExtractor interface {
	Name() string
	Match(relPath string) (lang string, ok bool)
	Extract(ctx context.Context, relPath string, content []byte) (*ExtractedFile, error)
}
