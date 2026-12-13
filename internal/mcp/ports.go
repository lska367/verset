package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"

	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/config"
	"github.com/lska367/verset/internal/context/repomap"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/vcs/jjengine"
)

const (
	// Verset-specific MCP JSON-RPC error codes defined in 03-mcp-and-api-contracts.md.
	CodeInvalidRequest             int64 = -32600
	CodeInvalidParams              int64 = -32602
	CodeForbiddenCrossRepo         int64 = -32003
	CodePolicyTaintBlocked         int64 = -32004
	CodePlanApprovalRequired       int64 = -32005
	CodePathScopeDenied            int64 = -32006
	CodeBudgetExceeded             int64 = -32007
	CodeConflict                   int64 = -32009
	CodeQuotaExceeded              int64 = -32018
	CodeHeaderMismatch             int64 = -32020
	CodeUnsupportedProtocolVersion int64 = -32022
)

// PatchRequest aliases jjengine.ApplyPatchRequest, including optional InsertAfterJJChangeID
// and InsertBeforeJJChangeID fields for mid-stack insertion.
type PatchRequest = jjengine.ApplyPatchRequest

// TrustTier distinguishes trusted local control-plane data from untrusted external content.
type TrustTier string

const (
	TrustTierTrustedLocal      TrustTier = "trusted_local"
	TrustTierUntrustedExternal TrustTier = "untrusted_external"
)

// ContextProvider decouples internal/mcp from internal/context/repomap to avoid package cycles
// and allow parallel development across M3 waves.
type ContextProvider interface {
	GetRepoMap(ctx context.Context, req RepoMapRequest) (*RepoMapResult, error)
	SearchLexical(ctx context.Context, req LexicalSearchRequest) (*LexicalSearchResult, error)
	ReadAgentsMD(ctx context.Context, repoID, ref, subpath string, maxTokens int) (*AgentsMDResult, error)
}

// AgentsMDWithDenyProvider is an optional extension of ContextProvider supporting explicit
// per-request read_deny_path_globs when reading AGENTS.md.
type AgentsMDWithDenyProvider interface {
	ReadAgentsMDWithDeny(ctx context.Context, repoID, ref, subpath string, maxTokens int, denyGlobs []string) (*AgentsMDResult, error)
}

// FileContentRequest specifies parameters for reading a single repository file at ref.
type FileContentRequest struct {
	RepoID            string   `json:"repo_id"`
	Ref               string   `json:"ref,omitempty"`
	Path              string   `json:"path"`
	ReadDenyPathGlobs []string `json:"read_deny_path_globs,omitempty"`
	MaxBytes          int      `json:"max_bytes,omitempty"`
}

// FileContentResult holds bounded file content read from a repository tree object.
type FileContentResult struct {
	Path      string    `json:"path"`
	Ref       string    `json:"ref"`
	TreeSHA   string    `json:"tree_sha"`
	BlobSHA   string    `json:"blob_sha"`
	SizeBytes int64     `json:"size_bytes"`
	IsBinary  bool      `json:"is_binary"`
	Content   string    `json:"content"`
	Truncated bool      `json:"truncated"`
	TrustTier TrustTier `json:"trust_tier"`
}

// FileContentProvider is an optional port for reading single files at a snapshot ref.
type FileContentProvider interface {
	ReadFileContent(ctx context.Context, req FileContentRequest) (*FileContentResult, error)
}

// CodeOwnersResult reports matched CODEOWNERS rules for a set of repository file paths.
type CodeOwnersResult struct {
	SourcePath     string              `json:"source_path"`
	Found          bool                `json:"found"`
	PathOwners     map[string][]string `json:"path_owners"`
	RequiredOwners []string            `json:"required_owners"`
}

// CodeOwnersPort resolves CODEOWNERS ownership for repository paths at a ref.
type CodeOwnersPort interface {
	MatchCodeOwners(ctx context.Context, repo *domain.Repository, ref string, paths []string) (*CodeOwnersResult, error)
}

// RepoMapRequest specifies inputs for generating a personalized PageRank compressed Repo Map.
type RepoMapRequest struct {
	RepoID            string   `json:"repo_id"`
	Ref               string   `json:"ref,omitempty"`
	FocusPaths        []string `json:"focus_paths,omitempty"`
	SymbolHints       []string `json:"symbol_hints,omitempty"`
	MaxTokens         int      `json:"max_tokens,omitempty"`
	ReadDenyPathGlobs []string `json:"read_deny_path_globs,omitempty"`
}

// RepoMapSymbol describes a single extracted symbol inside a RepoMapFileEntry.
type RepoMapSymbol struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Signature string `json:"signature"`
	Line      int    `json:"line"`
}

// RepoMapFileEntry describes ranked symbols for a single source file.
type RepoMapFileEntry struct {
	Path      string          `json:"path"`
	Language  string          `json:"language"`
	RankScore float64         `json:"rank_score"`
	Symbols   []RepoMapSymbol `json:"symbols"`
}

// RepoMapResult matches the structured output of `repo_map_get` and `repomap` resources.
type RepoMapResult struct {
	SnapshotID      string             `json:"snapshot_id"`
	TreeSHA         string             `json:"tree_sha"`
	CacheHit        bool               `json:"cache_hit"`
	EstimatedTokens int                `json:"estimated_tokens"`
	MaxTokens       int                `json:"max_tokens"`
	Truncated       bool               `json:"truncated"`
	OmittedFiles    int                `json:"omitted_files"`
	RepoMapText     string             `json:"repo_map_text"`
	Entries         []RepoMapFileEntry `json:"entries"`
}

// LexicalSearchRequest specifies RE2 lexical search parameters inside a repository snapshot.
type LexicalSearchRequest struct {
	RepoID            string   `json:"repo_id"`
	Query             string   `json:"query"`
	IsRegex           bool     `json:"is_regex,omitempty"`
	CaseSensitive     bool     `json:"case_sensitive"`
	Ref               string   `json:"ref,omitempty"`
	PathGlobs         []string `json:"path_globs,omitempty"`
	ReadDenyPathGlobs []string `json:"read_deny_path_globs,omitempty"`
	MaxResults        int      `json:"max_results,omitempty"`
	MaxTokens         int      `json:"max_tokens,omitempty"`
}

// LexicalMatch represents a single bounded matching line inside a snapshot tree.
type LexicalMatch struct {
	Path      string `json:"path"`
	Line      int    `json:"line"`
	Snippet   string `json:"snippet"`
	TrustTier string `json:"trust_tier"`
}

// LexicalSearchResult matches the structured output of `code_search_lexical`.
type LexicalSearchResult struct {
	TreeSHA              string         `json:"tree_sha"`
	EstimatedTokens      int            `json:"estimated_tokens"`
	Truncated            bool           `json:"truncated"`
	TotalMatchesEstimate int            `json:"total_matches_estimate"`
	Matches              []LexicalMatch `json:"matches"`
}

// AgentsMDResult carries AGENTS.md content resolved from a repository tree or monorepo subpath.
type AgentsMDResult struct {
	Content         string    `json:"content"`
	Path            string    `json:"path"`
	TreeSHA         string    `json:"tree_sha"`
	TrustTier       TrustTier `json:"trust_tier"`
	EstimatedTokens int       `json:"estimated_tokens"`
	Truncated       bool      `json:"truncated"`
}

// ExternalContextProvider retrieves untrusted external metadata (such as mirror PRs/issues).
type ExternalContextProvider interface {
	GetExternalContext(ctx context.Context, repo *domain.Repository, sourceKind, externalID string) (*ExternalContextResult, error)
}

// ExternalContextResult carries external Forge content always classified as untrusted_external.
type ExternalContextResult struct {
	SourceKind  string            `json:"source_kind"`
	ExternalID  string            `json:"external_id"`
	TrustTier   TrustTier         `json:"trust_tier"`
	Title       string            `json:"title"`
	Body        string            `json:"body"`
	ExternalRef *string           `json:"external_ref,omitempty"`
	Metadata    map[string]string `json:"metadata,omitempty"`
	UpdatedAt   string            `json:"updated_at"`
}

// VerificationTriggerRequest triggers or debounces a sandbox verification run.
type VerificationTriggerRequest struct {
	RepoID              string
	StackID             string
	JJChangeID          string
	RevisionID          string
	RunnerKind          domain.RunnerKind
	TargetSuite         string
	AffectedPathsOnly   bool
	ForceBypassDebounce bool
	TriggeredByTokenID  string
	ClientIP            string
	RequestID           string
}

// VerificationTriggerResult returns the triggered or coalesced bundle summary.
type VerificationTriggerResult struct {
	BundleID            string                    `json:"bundle_id"`
	Status              domain.VerificationStatus `json:"status"`
	RunnerKind          domain.RunnerKind         `json:"runner_kind"`
	TreeSHA             string                    `json:"tree_sha"`
	CoalescedByDebounce bool                      `json:"coalesced_by_debounce"`
	RemainingRuns       int                       `json:"remaining_runs"`
}

// VerificationTriggerer abstracts M3 queued/pending bundle scheduling and M4 live sandbox dispatch.
type VerificationTriggerer interface {
	TriggerVerification(ctx context.Context, claims *domain.TokenClaims, req VerificationTriggerRequest) (*VerificationTriggerResult, error)
}

const (
	defaultExternalFetchMaxBytes int64 = 256 * 1024
	defaultExternalFetchTimeout        = 10 * time.Second
	maxExternalFetchRedirects          = 3
)

// ExternalFetchConfig enables optional SSRF-protected live HTTP fetching when an external
// context resource is not found in local SQLite intents. Empty Allowlist keeps live fetch disabled.
type ExternalFetchConfig struct {
	Allowlist        []string
	URLTemplates     map[string]string
	HTTPClient       *http.Client
	MaxResponseBytes int64
	Timeout          time.Duration
}

// DefaultExternalContextProvider reads external_* intents stored in the repository database
// as the fast default path, and optionally fetches live allowlisted HTTP endpoints with SSRF defense.
type DefaultExternalContextProvider struct {
	store    domain.Store
	fetchCfg ExternalFetchConfig
}

// NewDefaultExternalContextProvider constructs a DefaultExternalContextProvider backed only by local SQLite intents.
func NewDefaultExternalContextProvider(store domain.Store) *DefaultExternalContextProvider {
	return &DefaultExternalContextProvider{store: store}
}

// NewDefaultExternalContextProviderWithFetch constructs a DefaultExternalContextProvider with
// local SQLite fast path plus optional SSRF-hardened live HTTP fetch when allowlist is non-empty.
func NewDefaultExternalContextProviderWithFetch(store domain.Store, cfg ExternalFetchConfig) *DefaultExternalContextProvider {
	if cfg.MaxResponseBytes <= 0 {
		cfg.MaxResponseBytes = defaultExternalFetchMaxBytes
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultExternalFetchTimeout
	}
	cfg.Allowlist = slices.Clone(cfg.Allowlist)
	if len(cfg.URLTemplates) > 0 {
		cloned := make(map[string]string, len(cfg.URLTemplates))
		for k, v := range cfg.URLTemplates {
			cloned[k] = v
		}
		cfg.URLTemplates = cloned
	}
	return &DefaultExternalContextProvider{
		store:    store,
		fetchCfg: cfg,
	}
}

// GetExternalContext locates external PR/Issue records bound to repo (local SQLite fast path first,
// then optional allowlisted SSRF-safe live HTTP fetch) and ALWAYS tags them untrusted_external.
func (p *DefaultExternalContextProvider) GetExternalContext(ctx context.Context, repo *domain.Repository, sourceKind, externalID string) (*ExternalContextResult, error) {
	if p == nil || p.store == nil || repo == nil {
		return nil, fmt.Errorf("%w: external context provider not initialized", domain.ErrInvalidInput)
	}
	sourceKind = strings.TrimSpace(sourceKind)
	externalID = strings.TrimSpace(externalID)
	if sourceKind == "" || externalID == "" {
		return nil, fmt.Errorf("%w: source_kind and external_id are required", domain.ErrInvalidInput)
	}

	candidates := []string{
		externalID,
		sourceKind + ":" + externalID,
		sourceKind + "/" + externalID,
		sourceKind + "#" + externalID,
	}

	var cursor string
	for page := 0; page < 10; page++ {
		intents, next, err := p.store.ListIntentsByRepo(ctx, repo.ID, nil, cursor, 100)
		if err != nil {
			return nil, err
		}
		for i := range intents {
			in := &intents[i]
			matched := in.ID == externalID
			if !matched && in.ExternalRef != nil {
				ext := strings.TrimSpace(*in.ExternalRef)
				for _, cand := range candidates {
					if ext == cand {
						matched = true
						break
					}
				}
			}
			if !matched {
				continue
			}
			// Only external_issue / spec_file / explicit ExternalRef / tainted intents expose via external resource.
			if !in.IsTainted && in.OriginKind != domain.IntentOriginExternalIssue && in.ExternalRef == nil {
				continue
			}
			meta := map[string]string{
				"origin_kind": string(in.OriginKind),
				"intent_id":   in.ID,
				"provider":    "local_sqlite",
			}
			return &ExternalContextResult{
				SourceKind:  sourceKind,
				ExternalID:  externalID,
				TrustTier:   TrustTierUntrustedExternal,
				Title:       in.Title,
				Body:        in.SpecMarkdown,
				ExternalRef: in.ExternalRef,
				Metadata:    meta,
				UpdatedAt:   in.UpdatedAt,
			}, nil
		}
		if next == "" {
			break
		}
		cursor = next
	}

	// Optional live HTTP fetch fallback when ExternalFetchAllowlist is configured.
	if len(p.fetchCfg.Allowlist) > 0 {
		targetURL, ok := p.resolveExternalFetchURL(repo, sourceKind, externalID)
		if ok {
			return p.fetchLiveExternalContext(ctx, sourceKind, externalID, targetURL)
		}
	}

	return nil, fmt.Errorf("%w: external context %s/%s not found", domain.ErrNotFound, sourceKind, externalID)
}

func (p *DefaultExternalContextProvider) resolveExternalFetchURL(repo *domain.Repository, sourceKind, externalID string) (string, bool) {
	if tpl, ok := p.fetchCfg.URLTemplates[sourceKind]; ok && strings.TrimSpace(tpl) != "" {
		repl := strings.NewReplacer(
			"{owner}", url.PathEscape(repo.OwnerSlug),
			"{repo}", url.PathEscape(repo.Name),
			"{source_kind}", url.PathEscape(sourceKind),
			"{external_id}", url.PathEscape(externalID),
			"{id}", url.PathEscape(externalID),
		)
		return repl.Replace(strings.TrimSpace(tpl)), true
	}

	// Allow explicit external URL when source_kind == "url" (or already http(s)://), strictly gated by allowlist + SSRF.
	decoded := externalID
	if unesc, err := url.PathUnescape(externalID); err == nil && unesc != "" {
		decoded = unesc
	}
	if sourceKind == "url" || strings.HasPrefix(decoded, "http://") || strings.HasPrefix(decoded, "https://") {
		return decoded, true
	}

	// Derive standard Forge API URL when repo.MirrorRemoteAPIBase is configured.
	apiBase := strings.TrimRight(strings.TrimSpace(repo.MirrorRemoteAPIBase), "/")
	if apiBase == "" {
		return "", false
	}
	escOwner := url.PathEscape(repo.OwnerSlug)
	escRepo := url.PathEscape(repo.Name)
	escID := url.PathEscape(externalID)
	switch strings.ToLower(sourceKind) {
	case "issue", "github_issue", "gitea_issue", "forgejo_issue":
		return fmt.Sprintf("%s/repos/%s/%s/issues/%s", apiBase, escOwner, escRepo, escID), true
	case "pr", "pull", "github_pr", "gitea_pr", "forgejo_pr":
		return fmt.Sprintf("%s/repos/%s/%s/pulls/%s", apiBase, escOwner, escRepo, escID), true
	case "gitlab_issue":
		return fmt.Sprintf("%s/api/v4/projects/%s%%2F%s/issues/%s", apiBase, escOwner, escRepo, escID), true
	case "gitlab_mr", "mr":
		return fmt.Sprintf("%s/api/v4/projects/%s%%2F%s/merge_requests/%s", apiBase, escOwner, escRepo, escID), true
	default:
		return "", false
	}
}

func (p *DefaultExternalContextProvider) fetchLiveExternalContext(ctx context.Context, sourceKind, externalID, rawURL string) (*ExternalContextResult, error) {
	parsedURL, err := ValidateExternalFetchURL(rawURL, p.fetchCfg.Allowlist)
	if err != nil {
		return nil, err
	}

	timeout := p.fetchCfg.Timeout
	if timeout <= 0 {
		timeout = defaultExternalFetchTimeout
	}
	maxBytes := p.fetchCfg.MaxResponseBytes
	if maxBytes <= 0 {
		maxBytes = defaultExternalFetchMaxBytes
	}

	client := p.buildHTTPClient(timeout)
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, parsedURL.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("%w: build external request: %v", domain.ErrInvalidInput, err)
	}
	req.Header.Set("Accept", "application/json, text/plain;q=0.9")
	req.Header.Set("User-Agent", "Verset-MCP-ExternalContext/0.1")

	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, domain.ErrForbidden) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: external context fetch failed: %v", domain.ErrInvalidInput, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("%w: external context %s/%s not found (HTTP 404)", domain.ErrNotFound, sourceKind, externalID)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%w: external context endpoint returned HTTP %d", domain.ErrInvalidInput, resp.StatusCode)
	}

	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil {
		return nil, fmt.Errorf("read external context body: %w", err)
	}

	title := fmt.Sprintf("%s/%s", sourceKind, externalID)
	body := string(rawBody)
	extRef := parsedURL.String()
	updatedAt := domain.NowUTC()

	var structured map[string]any
	if json.Unmarshal(rawBody, &structured) == nil && structured != nil {
		if t, ok := structured["title"].(string); ok && strings.TrimSpace(t) != "" {
			title = strings.TrimSpace(t)
		}
		if b, ok := structured["body"].(string); ok {
			body = b
		} else if d, ok := structured["description"].(string); ok {
			body = d
		}
		if u, ok := structured["html_url"].(string); ok && strings.TrimSpace(u) != "" {
			extRef = strings.TrimSpace(u)
		} else if u, ok := structured["web_url"].(string); ok && strings.TrimSpace(u) != "" {
			extRef = strings.TrimSpace(u)
		}
		if ts, ok := structured["updated_at"].(string); ok && strings.TrimSpace(ts) != "" {
			updatedAt = strings.TrimSpace(ts)
		}
	}

	return &ExternalContextResult{
		SourceKind:  sourceKind,
		ExternalID:  externalID,
		TrustTier:   TrustTierUntrustedExternal,
		Title:       title,
		Body:        body,
		ExternalRef: &extRef,
		Metadata: map[string]string{
			"provider":     "live_http",
			"fetched_host": parsedURL.Hostname(),
			"status_code":  fmt.Sprintf("%d", resp.StatusCode),
		},
		UpdatedAt: updatedAt,
	}, nil
}

func (p *DefaultExternalContextProvider) buildHTTPClient(timeout time.Duration) *http.Client {
	checkRedirect := func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxExternalFetchRedirects {
			return fmt.Errorf("%w: external fetch exceeded max redirects (%d)", domain.ErrForbidden, maxExternalFetchRedirects)
		}
		if _, err := ValidateExternalFetchURL(req.URL.String(), p.fetchCfg.Allowlist); err != nil {
			return err
		}
		return nil
	}

	if p.fetchCfg.HTTPClient != nil {
		cloned := *p.fetchCfg.HTTPClient
		cloned.Timeout = timeout
		cloned.CheckRedirect = checkRedirect
		return &cloned
	}

	dialer := &net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: 15 * time.Second,
	}
	transport := &http.Transport{
		Proxy: nil, // Never honor ambient HTTP_PROXY to avoid proxy-assisted SSRF bypasses.
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid external address %q", domain.ErrForbidden, addr)
			}
			if ip := net.ParseIP(host); ip != nil {
				if isBlockedSSRFIP(ip) {
					return nil, fmt.Errorf("%w: SSRF blocked connection to IP %s", domain.ErrForbidden, ip.String())
				}
				return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			}
			addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil || len(addrs) == 0 {
				return nil, fmt.Errorf("%w: failed to resolve external host %q", domain.ErrForbidden, host)
			}
			for _, a := range addrs {
				if isBlockedSSRFIP(a.IP) {
					return nil, fmt.Errorf("%w: SSRF blocked resolved IP %s for host %q", domain.ErrForbidden, a.IP.String(), host)
				}
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(addrs[0].IP.String(), port))
		},
		TLSHandshakeTimeout: 5 * time.Second,
	}
	return &http.Client{
		Transport:     transport,
		Timeout:       timeout,
		CheckRedirect: checkRedirect,
	}
}

// ValidateExternalFetchURL enforces http/https scheme, ExternalFetchAllowlist host matching,
// and static SSRF blocking of loopback, RFC1918 private, link-local/metadata, and reserved targets.
func ValidateExternalFetchURL(rawURL string, allowlist []string) (*url.URL, error) {
	if len(allowlist) == 0 {
		return nil, fmt.Errorf("%w: external HTTP fetch disabled (empty allowlist)", domain.ErrForbidden)
	}
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || strings.ContainsAny(trimmed, "\x00\r\n") {
		return nil, fmt.Errorf("%w: invalid external URL", domain.ErrInvalidInput)
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("%w: external fetch only permits http/https URLs", domain.ErrForbidden)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: embedded credentials in external URL are forbidden", domain.ErrForbidden)
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return nil, fmt.Errorf("%w: external URL missing hostname", domain.ErrInvalidInput)
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") ||
		host == "metadata.google.internal" || strings.HasSuffix(host, ".internal") {
		return nil, fmt.Errorf("%w: SSRF blocked internal hostname %q", domain.ErrForbidden, host)
	}
	if ip := net.ParseIP(host); ip != nil && isBlockedSSRFIP(ip) {
		return nil, fmt.Errorf("%w: SSRF blocked non-public IP %s", domain.ErrForbidden, ip.String())
	}

	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	if !hostMatchesExternalAllowlist(host, port, allowlist) {
		return nil, fmt.Errorf("%w: external host %q is not in external_fetch_allowlist", domain.ErrForbidden, u.Host)
	}
	return u, nil
}

func hostMatchesExternalAllowlist(host, port string, allowlist []string) bool {
	for _, raw := range allowlist {
		pat := strings.ToLower(strings.TrimSpace(raw))
		if pat == "" || pat == "*" || pat == "*:*" {
			continue // Never permit wildcard-all allowlist entries.
		}
		patHost := pat
		patPort := ""
		if h, p, err := net.SplitHostPort(pat); err == nil {
			patHost = h
			patPort = p
		}
		patHost = strings.TrimSuffix(patHost, ".")
		if patPort != "" && patPort != port {
			continue
		}
		if strings.HasPrefix(patHost, "*.") {
			suffix := patHost[1:] // ".example.com"
			if strings.HasSuffix(host, suffix) && len(host) > len(suffix) {
				return true
			}
			continue
		}
		if host == patHost {
			return true
		}
	}
	return false
}

var extraBlockedSSRFNets = func() []*net.IPNet {
	cidrs := []string{
		"0.0.0.0/8",
		"100.64.0.0/10",   // CGNAT (RFC 6598)
		"169.254.0.0/16",  // Link-local & cloud metadata
		"192.0.0.0/24",    // IETF protocol assignments
		"192.0.2.0/24",    // TEST-NET-1
		"198.18.0.0/15",   // Benchmarking
		"198.51.100.0/24", // TEST-NET-2
		"203.0.113.0/24",  // TEST-NET-3
		"224.0.0.0/4",     // Multicast
		"240.0.0.0/4",     // Reserved
		"::1/128",
		"fc00::/7",
		"fe80::/10",
		"ff00::/8",
	}
	out := make([]*net.IPNet, 0, len(cidrs))
	for _, c := range cidrs {
		_, ipNet, err := net.ParseCIDR(c)
		if err == nil {
			out = append(out, ipNet)
		}
	}
	return out
}()

func isBlockedSSRFIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	for _, n := range extraBlockedSSRFNets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// DefaultCodeOwnersProvider resolves CODEOWNERS directly from a repository's bare Git tree
// (.github/CODEOWNERS, CODEOWNERS, docs/CODEOWNERS in priority order) while honoring read deny globs.
type DefaultCodeOwnersProvider struct {
	cfg   *config.Config
	store domain.Store
}

// NewDefaultCodeOwnersProvider constructs a DefaultCodeOwnersProvider.
func NewDefaultCodeOwnersProvider(cfg *config.Config, store domain.Store) *DefaultCodeOwnersProvider {
	return &DefaultCodeOwnersProvider{cfg: cfg, store: store}
}

// MatchCodeOwners loads CODEOWNERS at ref and evaluates standard GitHub last-match-wins ownership.
func (p *DefaultCodeOwnersProvider) MatchCodeOwners(ctx context.Context, repo *domain.Repository, ref string, paths []string) (*CodeOwnersResult, error) {
	if p == nil || p.cfg == nil || repo == nil {
		return nil, fmt.Errorf("%w: codeowners provider not configured", domain.ErrInvalidInput)
	}
	policy, err := repo.Policy()
	if err != nil {
		return nil, err
	}
	gitDir := filepath.Join(p.cfg.ReposDir(), repo.ID, "repo.git")
	resolvedRef, err := resolveGitRefForRepo(ctx, p.store, repo, ref)
	if err != nil {
		return nil, err
	}

	candidates := []string{".github/CODEOWNERS", "CODEOWNERS", "docs/CODEOWNERS"}
	var sourcePath, rawContent string
	found := false
	for _, cand := range candidates {
		if repomap.IsReadPathDenied(cand, policy.ReadDenyPathGlobs) {
			continue
		}
		res, rErr := repomap.ReadFileContent(ctx, gitDir, resolvedRef, cand, policy.ReadDenyPathGlobs, 256*1024)
		if rErr != nil {
			if errors.Is(rErr, domain.ErrNotFound) {
				continue
			}
			return nil, rErr
		}
		if res.IsBinary {
			continue
		}
		sourcePath = cand
		rawContent = res.Content
		found = true
		break
	}

	pathOwners := make(map[string][]string, len(paths))
	if !found {
		for _, target := range paths {
			pathOwners[target] = []string{}
		}
		return &CodeOwnersResult{
			SourcePath:     "",
			Found:          false,
			PathOwners:     pathOwners,
			RequiredOwners: []string{},
		}, nil
	}

	rules := parseCodeOwnersRules(rawContent)
	reqSet := make(map[string]struct{})
	required := []string{}
	for _, target := range paths {
		var matched []string
		for _, rule := range rules {
			if matchCodeOwnerPattern(rule.pattern, target) {
				matched = rule.owners
			}
		}
		if matched == nil {
			matched = []string{}
		}
		pathOwners[target] = slices.Clone(matched)
		for _, owner := range matched {
			if _, seen := reqSet[owner]; !seen {
				reqSet[owner] = struct{}{}
				required = append(required, owner)
			}
		}
	}
	return &CodeOwnersResult{
		SourcePath:     sourcePath,
		Found:          true,
		PathOwners:     pathOwners,
		RequiredOwners: required,
	}, nil
}

type codeOwnerRule struct {
	pattern string
	owners  []string
}

func parseCodeOwnersRules(content string) []codeOwnerRule {
	var rules []codeOwnerRule
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// Strip trailing inline comments.
		if idx := strings.Index(line, " #"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		rules = append(rules, codeOwnerRule{
			pattern: fields[0],
			owners:  fields[1:],
		})
	}
	return rules
}

func matchCodeOwnerPattern(pattern, target string) bool {
	target = strings.TrimPrefix(path.Clean(target), "./")
	pat := strings.TrimSpace(pattern)
	if pat == "" {
		return false
	}
	if pat == "*" || pat == "**" {
		return true
	}
	anchored := strings.HasPrefix(pat, "/")
	dirOnly := strings.HasSuffix(pat, "/")
	pat = strings.TrimPrefix(pat, "/")
	if dirOnly {
		pat = strings.TrimSuffix(pat, "/")
		if anchored {
			return strings.HasPrefix(target, pat+"/")
		}
		if strings.HasPrefix(target, pat+"/") {
			return true
		}
		ok, _ := doublestar.Match("**/"+pat+"/**", target)
		return ok
	}
	if anchored || strings.Contains(pat, "/") {
		if ok, err := doublestar.Match(pat, target); err == nil && ok {
			return true
		}
		if !strings.ContainsAny(pat, "*?[") && strings.HasPrefix(target, pat+"/") {
			return true
		}
		return false
	}
	if ok, err := doublestar.Match(pat, target); err == nil && ok {
		return true
	}
	if ok, err := doublestar.Match(pat, path.Base(target)); err == nil && ok {
		return true
	}
	return false
}

func resolveGitRefForRepo(ctx context.Context, store domain.Store, repo *domain.Repository, rawRef string) (string, error) {
	trimmed := strings.TrimSpace(rawRef)
	if strings.HasPrefix(trimmed, "-") || strings.ContainsAny(trimmed, "\x00\r\n") {
		return "", fmt.Errorf("%w: invalid ref %q", domain.ErrInvalidInput, rawRef)
	}
	if trimmed == "" || trimmed == "trunk" {
		if repo.DefaultBranch != "" {
			return "refs/heads/" + repo.DefaultBranch, nil
		}
		return "refs/heads/main", nil
	}
	if strings.HasPrefix(trimmed, "jj_change_id:") {
		jjID := strings.TrimPrefix(trimmed, "jj_change_id:")
		if !domain.ValidateJJChangeID(jjID) {
			return "", fmt.Errorf("%w: invalid jj_change_id %q", domain.ErrInvalidInput, jjID)
		}
		if store == nil {
			return "", fmt.Errorf("%w: store unavailable to resolve jj_change_id", domain.ErrInvalidInput)
		}
		ch, err := store.GetChangeByJJID(ctx, repo.ID, jjID)
		if err != nil {
			return "", err
		}
		if ch.CurrentCommitSHA == "" {
			return "", fmt.Errorf("%w: change %s has no commit", domain.ErrNotFound, jjID)
		}
		return ch.CurrentCommitSHA, nil
	}
	return trimmed, nil
}

// DefaultVerificationTriggerer enforces taint/quota/debounce rules and records pending
// VerificationBundle records in SQLite (ready for M4 sandbox runners to execute).
type DefaultVerificationTriggerer struct {
	store         domain.Store
	tokens        *auth.TokenService
	defaultRunner domain.RunnerKind
	clock         func() time.Time
}

// NewDefaultVerificationTriggerer constructs a DefaultVerificationTriggerer defaulting to rootless_container.
func NewDefaultVerificationTriggerer(store domain.Store, tokens *auth.TokenService) *DefaultVerificationTriggerer {
	return NewDefaultVerificationTriggererWithRunner(store, tokens, domain.RunnerRootlessContainer)
}

// NewDefaultVerificationTriggererWithRunner constructs a DefaultVerificationTriggerer with a configurable default runner.
func NewDefaultVerificationTriggererWithRunner(store domain.Store, tokens *auth.TokenService, defaultRunner domain.RunnerKind) *DefaultVerificationTriggerer {
	if defaultRunner == "" || !defaultRunner.Valid() {
		defaultRunner = domain.RunnerRootlessContainer
	}
	return &DefaultVerificationTriggerer{
		store:         store,
		tokens:        tokens,
		defaultRunner: defaultRunner,
		clock:         func() time.Time { return time.Now().UTC() },
	}
}

type suiteMetadata struct {
	TargetSuite       string `json:"target_suite,omitempty"`
	AffectedPathsOnly bool   `json:"affected_paths_only"`
}

// TriggerVerification enforces zero-trust taint rules, debounces repeated triggers for the same
// (stack_id, jj_change_id, tree_sha, target_suite), checks quota, and persists a pending bundle.
func (t *DefaultVerificationTriggerer) TriggerVerification(ctx context.Context, claims *domain.TokenClaims, req VerificationTriggerRequest) (*VerificationTriggerResult, error) {
	if claims == nil {
		return nil, newMCPError(CodeForbiddenCrossRepo, "UNAUTHORIZED", "missing token claims", nil)
	}
	if !domain.ValidateUUIDv7(req.StackID) || strings.TrimSpace(req.JJChangeID) == "" {
		return nil, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "valid stack_id and jj_change_id are required", nil)
	}
	runnerKind := req.RunnerKind
	if runnerKind == "" {
		runnerKind = t.defaultRunner
		if runnerKind == "" {
			runnerKind = domain.RunnerRootlessContainer
		}
	}
	if !runnerKind.Valid() {
		return nil, newMCPError(CodeInvalidParams, "INVALID_PARAMS", fmt.Sprintf("invalid runner_kind %q", runnerKind), nil)
	}
	targetSuite := strings.TrimSpace(req.TargetSuite)
	if targetSuite == "" {
		targetSuite = "default"
	}
	if len(targetSuite) > 128 {
		return nil, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "target_suite exceeds 128 characters", nil)
	}

	stack, err := t.store.GetStackByID(ctx, req.StackID)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	if stack.RepoID != claims.RepoID {
		return nil, newMCPError(CodeForbiddenCrossRepo, "FORBIDDEN_CROSS_REPO",
			fmt.Sprintf("stack %s belongs to another repository", stack.ID), map[string]any{"stack_id": stack.ID})
	}
	repo, err := t.store.GetRepositoryByID(ctx, stack.RepoID)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	policy, err := repo.Policy()
	if err != nil {
		return nil, mapDomainErr(err)
	}

	change, err := t.store.GetChangeByJJID(ctx, stack.RepoID, req.JJChangeID)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	if change.StackID != stack.ID {
		return nil, newMCPError(CodeInvalidParams, "INVALID_PARAMS",
			fmt.Sprintf("jj_change_id %q does not belong to stack %s", req.JJChangeID, stack.ID), nil)
	}

	revID := strings.TrimSpace(req.RevisionID)
	if revID == "" {
		if change.CurrentRevisionID == nil || *change.CurrentRevisionID == "" {
			return nil, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "change has no active revision", nil)
		}
		revID = *change.CurrentRevisionID
	}
	rev, err := t.store.GetChangeRevisionByID(ctx, revID)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	if rev.ChangeID != change.ID {
		return nil, newMCPError(CodeInvalidParams, "INVALID_PARAMS", "revision_id does not belong to target change", nil)
	}

	// Enforce scope, quarantine, and external_webhook taint block BEFORE checking debounce so
	// forbidden outbound actions can never coalesce cleanly.
	networkMode := domain.NetworkPolicyNone
	if err := t.tokens.AuthorizeToolOrAction(ctx, claims, auth.ActionAuthRequest{
		Action:       auth.ActionTriggerVerification,
		TargetRepoID: stack.RepoID,
		RunnerKind:   runnerKind,
		NetworkMode:  networkMode,
		ClientIP:     req.ClientIP,
		RequestID:    req.RequestID,
	}); err != nil {
		// Note: AuthorizeToolOrAction checks quota AFTER taint checks; allow debounced coalescing
		// when no new run/sandbox is spawned.
		if !errors.Is(err, domain.ErrBudgetExceeded) && !errors.Is(err, domain.ErrQuotaSandboxExceeded) {
			return nil, mapDomainErr(err)
		}
		if coalesced, ok := t.tryCoalesce(ctx, claims, change, rev, stack, targetSuite, req.ForceBypassDebounce, policy.DebounceWindowSec); ok {
			return coalesced, nil
		}
		return nil, mapDomainErr(err)
	}

	if coalesced, ok := t.tryCoalesce(ctx, claims, change, rev, stack, targetSuite, req.ForceBypassDebounce, policy.DebounceWindowSec); ok {
		return coalesced, nil
	}

	// Enforce max_cost_usd and max_concurrent_sandboxes quotas before spawning a new verification bundle.
	triggeredByTokenID := strings.TrimSpace(req.TriggeredByTokenID)
	if triggeredByTokenID == "" {
		triggeredByTokenID = claims.TokenID
	}
	if qStore, ok := t.store.(domain.QuotaStore); ok && triggeredByTokenID != "" {
		if tok, tokErr := t.store.GetTokenByID(ctx, triggeredByTokenID); tokErr == nil && tok != nil {
			if tok.MaxCostUSD != nil && *tok.MaxCostUSD > 0 {
				spent, costErr := qStore.SumAgentRunCostForToken(ctx, tok.ID)
				if costErr != nil {
					return nil, mapDomainErr(costErr)
				}
				if spent >= *tok.MaxCostUSD {
					return nil, newMCPError(CodeQuotaExceeded, "QUOTA_COST_EXCEEDED",
						fmt.Sprintf("token USD cost quota exceeded (spent %.4f >= limit %.4f)", spent, *tok.MaxCostUSD),
						map[string]any{"spent_usd": spent, "max_cost_usd": *tok.MaxCostUSD})
				}
			}
			if tok.MaxConcurrentSandboxes > 0 {
				active, activeErr := qStore.CountActiveVerificationsForToken(ctx, tok.ID)
				if activeErr != nil {
					return nil, mapDomainErr(activeErr)
				}
				if active >= tok.MaxConcurrentSandboxes {
					return nil, newMCPError(CodeQuotaExceeded, "QUOTA_SANDBOX_EXCEEDED",
						fmt.Sprintf("concurrent sandbox quota exceeded (%d active >= limit %d)", active, tok.MaxConcurrentSandboxes),
						map[string]any{"active_sandboxes": active, "max_concurrent_sandboxes": tok.MaxConcurrentSandboxes})
				}
			}
		}
	}

	metaBytes, _ := json.Marshal(suiteMetadata{
		TargetSuite:       targetSuite,
		AffectedPathsOnly: req.AffectedPathsOnly,
	})
	now := domain.FormatUTC(t.clock())
	bundleID := domain.MustNewID()
	agentID := claims.AgentIdentityID
	var agentIDPtr *string
	if agentID != "" {
		agentIDPtr = &agentID
	}
	opID := claims.OperatorID
	intentID := stack.IntentID
	if intentID == nil {
		intentID = claims.IntentID
	}

	bundle := &domain.VerificationBundle{
		ID:                 bundleID,
		RepoID:             stack.RepoID,
		StackID:            stack.ID,
		ChangeID:           change.ID,
		ChangeRevisionID:   rev.ID,
		IntentID:           intentID,
		CommitSHA:          rev.CommitSHA,
		TreeSHA:            rev.TreeSHA,
		RunnerKind:         runnerKind,
		Status:             domain.VerificationPending,
		TriggeredByUserID:  &opID,
		TriggeredByAgentID: agentIDPtr,
		TriggeredByTokenID: optionalStrPtr(triggeredByTokenID),
		EnvironmentDigest:  "pending",
		NetworkPolicy:      networkMode,
		Command:            []string{"verset-verify", "--suite=" + targetSuite},
		FlakyTests:         []string{},
		SASTSummaryJSON:    string(metaBytes),
		Artifacts:          []domain.VerificationArtifact{},
		AttestationFormat:  domain.AttestationNone,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	if err := t.store.CreateVerificationBundle(ctx, bundle); err != nil {
		return nil, mapDomainErr(err)
	}

	_ = t.store.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:                domain.MustNewID(),
		RepoID:            &stack.RepoID,
		ActorUserID:       &opID,
		ActorAgentID:      agentIDPtr,
		CapabilityTokenID: optionalStrPtr(claims.TokenID),
		EventType:         "verify.triggered",
		Severity:          domain.AuditSeverityInfo,
		ResourceType:      "verification_bundle",
		ResourceID:        &bundle.ID,
		Outcome:           domain.AuditOutcomeSucceeded,
		ClientIP:          optionalStrPtr(req.ClientIP),
		RequestID:         optionalStrPtr(req.RequestID),
		MetadataJSON:      string(metaBytes),
		CreatedAt:         now,
	})

	remaining := t.remainingRuns(ctx, claims)
	return &VerificationTriggerResult{
		BundleID:            bundle.ID,
		Status:              bundle.Status,
		RunnerKind:          bundle.RunnerKind,
		TreeSHA:             bundle.TreeSHA,
		CoalescedByDebounce: false,
		RemainingRuns:       remaining,
	}, nil
}

func (t *DefaultVerificationTriggerer) tryCoalesce(
	ctx context.Context,
	claims *domain.TokenClaims,
	change *domain.Change,
	rev *domain.ChangeRevision,
	stack *domain.ChangeStack,
	targetSuite string,
	forceBypass bool,
	debounceWindowSec int,
) (*VerificationTriggerResult, bool) {
	if forceBypass {
		return nil, false
	}
	bundles, err := t.store.ListVerificationBundlesByChange(ctx, change.ID)
	if err != nil {
		return nil, false
	}
	if debounceWindowSec <= 0 {
		debounceWindowSec = 20
	}
	now := t.clock().UTC()
	for i := range bundles {
		b := &bundles[i]
		if b.StackID != stack.ID || b.TreeSHA != rev.TreeSHA {
			continue
		}
		if extractBundleSuite(b) != targetSuite {
			continue
		}
		if b.Status == domain.VerificationPending {
			return &VerificationTriggerResult{
				BundleID:            b.ID,
				Status:              b.Status,
				RunnerKind:          b.RunnerKind,
				TreeSHA:             b.TreeSHA,
				CoalescedByDebounce: true,
				RemainingRuns:       t.remainingRuns(ctx, claims),
			}, true
		}
		if b.Status == domain.VerificationPassed {
			if createdAt, parseErr := domain.ParseUTC(b.CreatedAt); parseErr == nil {
				if now.Sub(createdAt) <= time.Duration(debounceWindowSec)*time.Second {
					return &VerificationTriggerResult{
						BundleID:            b.ID,
						Status:              b.Status,
						RunnerKind:          b.RunnerKind,
						TreeSHA:             b.TreeSHA,
						CoalescedByDebounce: true,
						RemainingRuns:       t.remainingRuns(ctx, claims),
					}, true
				}
			}
		}
	}
	return nil, false
}

func (t *DefaultVerificationTriggerer) remainingRuns(ctx context.Context, claims *domain.TokenClaims) int {
	if claims == nil || claims.MaxVerificationRuns == nil {
		return 9999
	}
	used, err := t.store.CountVerificationRunsByToken(ctx, claims.TokenID)
	if err != nil {
		return *claims.MaxVerificationRuns
	}
	rem := *claims.MaxVerificationRuns - used
	if rem < 0 {
		return 0
	}
	return rem
}

func extractBundleSuite(b *domain.VerificationBundle) string {
	var meta suiteMetadata
	if b.SASTSummaryJSON != "" && json.Unmarshal([]byte(b.SASTSummaryJSON), &meta) == nil && meta.TargetSuite != "" {
		return meta.TargetSuite
	}
	for _, arg := range b.Command {
		if strings.HasPrefix(arg, "--suite=") {
			return strings.TrimPrefix(arg, "--suite=")
		}
	}
	return "default"
}

// estimateTokens computes deterministic token estimates using ceil(utf8_bytes / 3.5).
func estimateTokens(s string) int {
	n := len(s)
	if n == 0 {
		return 0
	}
	return (n*2 + 6) / 7
}

// truncateToTokens trims s along valid UTF-8 rune boundaries so estimateTokens(out) <= maxTokens.
func truncateToTokens(s string, maxTokens int) (out string, est int, truncated bool) {
	if maxTokens <= 0 {
		return "", 0, len(s) > 0
	}
	if est := estimateTokens(s); est <= maxTokens {
		return s, est, false
	}
	maxBytes := (maxTokens * 7) / 2
	if maxBytes > len(s) {
		maxBytes = len(s)
	}
	for maxBytes > 0 && !utf8.RuneStart(s[maxBytes]) {
		maxBytes--
	}
	out = s[:maxBytes]
	return out, estimateTokens(out), true
}

func newMCPError(code int64, slug, message string, details map[string]any) *jsonrpc.Error {
	payload := map[string]any{
		"code":    slug,
		"message": message,
	}
	if len(details) > 0 {
		payload["details"] = details
	}
	raw, _ := json.Marshal(payload)
	return &jsonrpc.Error{
		Code:    code,
		Message: fmt.Sprintf("%s: %s", slug, message),
		Data:    raw,
	}
}

func mapDomainErr(err error) *jsonrpc.Error {
	if err == nil {
		return nil
	}
	var rpcErr *jsonrpc.Error
	if errors.As(err, &rpcErr) {
		return rpcErr
	}
	switch {
	case errors.Is(err, domain.ErrTaintedForbidden):
		return newMCPError(CodePolicyTaintBlocked, "POLICY_TAINT_BLOCKED", err.Error(), nil)
	case errors.Is(err, domain.ErrPathDenied):
		return newMCPError(CodePathScopeDenied, "PATH_SCOPE_DENIED", err.Error(), nil)
	case errors.Is(err, domain.ErrInvalidTransition):
		return newMCPError(CodePlanApprovalRequired, "PLAN_APPROVAL_REQUIRED", err.Error(), nil)
	case errors.Is(err, domain.ErrQuotaCostExceeded):
		return newMCPError(CodeQuotaExceeded, "QUOTA_COST_EXCEEDED", err.Error(), nil)
	case errors.Is(err, domain.ErrQuotaSandboxExceeded):
		return newMCPError(CodeQuotaExceeded, "QUOTA_SANDBOX_EXCEEDED", err.Error(), nil)
	case errors.Is(err, domain.ErrBudgetExceeded):
		return newMCPError(CodeBudgetExceeded, "BUDGET_EXCEEDED", err.Error(), nil)
	case errors.Is(err, domain.ErrForbidden):
		msg := err.Error()
		if strings.Contains(msg, "cannot access repo") || strings.Contains(msg, "belongs to another repo") || strings.Contains(msg, "does not belong to repo") || strings.Contains(msg, "cross_repo") {
			return newMCPError(CodeForbiddenCrossRepo, "FORBIDDEN_CROSS_REPO", msg, nil)
		}
		if strings.Contains(msg, "plan_approved") || strings.Contains(msg, "plan gate") {
			return newMCPError(CodePlanApprovalRequired, "PLAN_APPROVAL_REQUIRED", msg, nil)
		}
		return newMCPError(CodePolicyTaintBlocked, "FORBIDDEN", msg, nil)
	case errors.Is(err, domain.ErrConflict):
		return newMCPError(CodeConflict, "CONFLICT", err.Error(), nil)
	case errors.Is(err, domain.ErrInvalidInput):
		return newMCPError(CodeInvalidParams, "INVALID_PARAMS", err.Error(), nil)
	case errors.Is(err, domain.ErrNotFound):
		return newMCPError(CodeInvalidParams, "NOT_FOUND", err.Error(), nil)
	default:
		return newMCPError(CodeInvalidParams, "INTERNAL_ERROR", err.Error(), nil)
	}
}
