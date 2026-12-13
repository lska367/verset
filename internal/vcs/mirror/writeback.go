package mirror

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/lska367/verset/internal/domain"
)

var (
	// ErrMirrorPushDisabled indicates bidirectional mirror push is disabled either globally
	// (VERSET_MIRROR_PUSH_ENABLED=false, the ADR-001 default) or on the repository.
	ErrMirrorPushDisabled = errors.New("mirror: bidirectional mirror push is disabled")
	// ErrMirrorProviderUnsupported indicates an unrecognized upstream mirror provider name.
	ErrMirrorProviderUnsupported = errors.New("mirror: unsupported upstream mirror provider")
)

// UpstreamSyncSummary carries optional Pull/Merge Request metadata and Commit Status details
// published during SyncStackToUpstream.
type UpstreamSyncSummary struct {
	Title             string `json:"title,omitempty"`
	Body              string `json:"body,omitempty"`
	CommitStatus      string `json:"commit_status,omitempty"`      // "pending" | "success" | "failure" | "error"
	StatusContext     string `json:"status_context,omitempty"`     // defaults to "verset/verify"
	StatusDescription string `json:"status_description,omitempty"` // human-readable summary
	TargetURL         string `json:"target_url,omitempty"`
	Draft             bool   `json:"draft,omitempty"`
}

// UpstreamPRResult summarizes the outcome of pushing a ChangeStack to an upstream mirror
// and optionally creating/updating an upstream Pull/Merge Request and Commit Status.
type UpstreamPRResult struct {
	Provider           string `json:"provider,omitempty"`
	BranchName         string `json:"branch_name"`
	BaseBranch         string `json:"base_branch"`
	HeadCommitSHA      string `json:"head_commit_sha"`
	PRNumber           int    `json:"pr_number,omitempty"`
	PRURL              string `json:"pr_url,omitempty"`
	Action             string `json:"action"` // "pushed_only" | "created" | "updated"
	CommitStatusPosted bool   `json:"commit_status_posted,omitempty"`
}

// PushTrunk pushes the repository's local default_branch to its configured upstream mirror
// using isolated mirror credentials. Strictly gated behind both global cfg.MirrorPushEnabled
// and per-repo repo.MirrorBidirectional (ADR-001 pull-only default).
func (s *Syncer) PushTrunk(ctx context.Context, repo *domain.Repository) error {
	upstreamURL, gitDir, err := s.validateBidirectionalPush(repo)
	if err != nil {
		return err
	}

	localBranch := strings.TrimSpace(repo.DefaultBranch)
	if localBranch == "" {
		localBranch = "main"
	}
	upstreamBranch := strings.TrimSpace(repo.MirrorUpstreamTrunkBranch)
	if upstreamBranch == "" {
		upstreamBranch = localBranch
	}

	authEnv, secretToScrub, cleanupAuth, authErr := s.prepareFetchAuth(repo)
	if cleanupAuth != nil {
		defer cleanupAuth()
	}
	if authErr != nil {
		sanitized := sanitizeMirrorError(authErr.Error(), upstreamURL, secretToScrub)
		s.recordWritebackAudit(ctx, repo.ID, "vcs.mirror_trunk_push_failed", domain.AuditSeverityWarning, domain.AuditOutcomeFailed, map[string]any{
			"branch": upstreamBranch,
			"error":  sanitized,
		})
		return fmt.Errorf("%w: %s", ErrInvalidMirrorAuth, sanitized)
	}

	pushCtx, cancelPush := context.WithTimeout(ctx, s.fetchTimeout)
	defer cancelPush()

	refspec := fmt.Sprintf("refs/heads/%s:refs/heads/%s", localBranch, upstreamBranch)
	if err := s.runIsolatedPush(pushCtx, gitDir, upstreamURL, refspec, authEnv); err != nil {
		sanitized := sanitizeMirrorError(err.Error(), upstreamURL, secretToScrub)
		s.recordWritebackAudit(ctx, repo.ID, "vcs.mirror_trunk_push_failed", domain.AuditSeverityWarning, domain.AuditOutcomeFailed, map[string]any{
			"local_branch":    localBranch,
			"upstream_branch": upstreamBranch,
			"error":           sanitized,
		})
		return fmt.Errorf("mirror: upstream trunk push failed: %s", sanitized)
	}

	s.recordWritebackAudit(ctx, repo.ID, "vcs.mirror_trunk_pushed", domain.AuditSeverityInfo, domain.AuditOutcomeSucceeded, map[string]any{
		"local_branch":    localBranch,
		"upstream_branch": upstreamBranch,
	})
	return nil
}

// SyncStackToUpstream pushes a ChangeStack head commit to `verset/stack/<stack_id>` on the
// upstream mirror remote and, when MirrorProvider is github, gitlab, forgejo, or gitea with
// an API token configured, creates or updates the upstream Pull/Merge Request and optionally
// posts a Commit Status summary.
func (s *Syncer) SyncStackToUpstream(
	ctx context.Context,
	repo *domain.Repository,
	stack *domain.ChangeStack,
	changes []domain.Change,
	summary *UpstreamSyncSummary,
) (*UpstreamPRResult, error) {
	upstreamURL, gitDir, err := s.validateBidirectionalPush(repo)
	if err != nil {
		return nil, err
	}
	if stack == nil || strings.TrimSpace(stack.ID) == "" {
		return nil, fmt.Errorf("%w: stack with non-empty id is required", domain.ErrInvalidInput)
	}

	headSHA, err := s.resolveStackHeadSHA(ctx, gitDir, stack, changes)
	if err != nil {
		return nil, err
	}

	branchName := "verset/stack/" + stack.ID
	baseBranch := strings.TrimSpace(repo.MirrorUpstreamTrunkBranch)
	if baseBranch == "" {
		baseBranch = strings.TrimSpace(stack.TargetBranch)
	}
	if baseBranch == "" {
		baseBranch = strings.TrimSpace(repo.DefaultBranch)
	}
	if baseBranch == "" {
		baseBranch = "main"
	}

	authEnv, secretToScrub, cleanupAuth, authErr := s.prepareFetchAuth(repo)
	if cleanupAuth != nil {
		defer cleanupAuth()
	}
	if authErr != nil {
		sanitized := sanitizeMirrorError(authErr.Error(), upstreamURL, secretToScrub)
		return nil, fmt.Errorf("%w: %s", ErrInvalidMirrorAuth, sanitized)
	}

	pushCtx, cancelPush := context.WithTimeout(ctx, s.fetchTimeout)
	defer cancelPush()

	refspec := fmt.Sprintf("+%s:refs/heads/%s", headSHA, branchName)
	if err := s.runIsolatedPush(pushCtx, gitDir, upstreamURL, refspec, authEnv); err != nil {
		sanitized := sanitizeMirrorError(err.Error(), upstreamURL, secretToScrub)
		s.recordWritebackAudit(ctx, repo.ID, "vcs.mirror_stack_sync_failed", domain.AuditSeverityWarning, domain.AuditOutcomeFailed, map[string]any{
			"stack_id": stack.ID,
			"branch":   branchName,
			"error":    sanitized,
		})
		return nil, fmt.Errorf("mirror: upstream stack push failed: %s", sanitized)
	}

	result := &UpstreamPRResult{
		Provider:      strings.ToLower(strings.TrimSpace(repo.MirrorProvider)),
		BranchName:    branchName,
		BaseBranch:    baseBranch,
		HeadCommitSHA: headSHA,
		Action:        "pushed_only",
	}

	provider := result.Provider
	if provider == "" {
		s.recordWritebackAudit(ctx, repo.ID, "vcs.mirror_stack_synced", domain.AuditSeverityInfo, domain.AuditOutcomeSucceeded, map[string]any{
			"stack_id": stack.ID,
			"branch":   branchName,
			"action":   result.Action,
		})
		return result, nil
	}

	switch provider {
	case "github", "gitlab", "forgejo", "gitea":
	default:
		return nil, fmt.Errorf("%w: %q", ErrMirrorProviderUnsupported, repo.MirrorProvider)
	}

	apiToken := s.resolveProviderAPIToken(repo)
	if apiToken == "" {
		// No HTTP API token configured (e.g. SSH-only push); ref push already succeeded.
		s.recordWritebackAudit(ctx, repo.ID, "vcs.mirror_stack_synced", domain.AuditSeverityInfo, domain.AuditOutcomeSucceeded, map[string]any{
			"stack_id": stack.ID,
			"provider": provider,
			"branch":   branchName,
			"action":   result.Action,
		})
		return result, nil
	}

	coords, err := parseUpstreamRepoCoords(upstreamURL)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrInvalidInput, err)
	}

	title, body := s.buildUpstreamPRContent(repo, stack, changes, summary)
	draft := summary != nil && summary.Draft

	switch provider {
	case "github":
		err = s.syncGitHubPR(ctx, repo, coords, apiToken, branchName, baseBranch, headSHA, title, body, draft, summary, result)
	case "gitea", "forgejo":
		err = s.syncGiteaPR(ctx, repo, coords, apiToken, branchName, baseBranch, headSHA, title, body, summary, result)
	case "gitlab":
		err = s.syncGitLabMR(ctx, repo, coords, apiToken, branchName, baseBranch, headSHA, title, body, summary, result)
	}
	if err != nil {
		sanitized := sanitizeMirrorError(err.Error(), upstreamURL, apiToken)
		s.recordWritebackAudit(ctx, repo.ID, "vcs.mirror_stack_sync_failed", domain.AuditSeverityWarning, domain.AuditOutcomeFailed, map[string]any{
			"stack_id": stack.ID,
			"provider": provider,
			"branch":   branchName,
			"error":    sanitized,
		})
		return nil, fmt.Errorf("mirror: %s writeback failed: %s", provider, sanitized)
	}

	s.recordWritebackAudit(ctx, repo.ID, "vcs.mirror_stack_synced", domain.AuditSeverityInfo, domain.AuditOutcomeSucceeded, map[string]any{
		"stack_id":             stack.ID,
		"provider":             provider,
		"branch":               branchName,
		"action":               result.Action,
		"pr_number":            result.PRNumber,
		"pr_url":               result.PRURL,
		"commit_status_posted": result.CommitStatusPosted,
	})
	return result, nil
}

func (s *Syncer) validateBidirectionalPush(repo *domain.Repository) (upstreamURL, gitDir string, err error) {
	if s.cfg == nil {
		return "", "", fmt.Errorf("%w: nil config", domain.ErrInvalidInput)
	}
	if !s.cfg.MirrorPushEnabled {
		return "", "", ErrMirrorPushDisabled
	}
	if repo == nil {
		return "", "", fmt.Errorf("%w: nil repository", domain.ErrInvalidInput)
	}
	if !repo.MirrorBidirectional {
		return "", "", ErrMirrorPushDisabled
	}
	if repo.MirrorUpstreamURL == nil || strings.TrimSpace(*repo.MirrorUpstreamURL) == "" {
		return "", "", ErrMirrorDisabled
	}

	upstreamURL, err = validateUpstreamURL(*repo.MirrorUpstreamURL)
	if err != nil {
		return "", "", fmt.Errorf("%w: %v", domain.ErrInvalidInput, err)
	}

	gitDir = filepath.Join(s.cfg.ReposDir(), repo.ID, "repo.git")
	info, statErr := os.Stat(gitDir)
	if statErr != nil || !info.IsDir() {
		return "", "", fmt.Errorf("%w: bare repository directory missing for repo %s", domain.ErrNotFound, repo.ID)
	}
	return upstreamURL, gitDir, nil
}

func (s *Syncer) runIsolatedPush(ctx context.Context, gitDir, upstreamURL, refspec string, authEnv []string) error {
	args := []string{
		"-C", gitDir,
		"-c", "protocol.ext.allow=never",
		"push",
		"--",
		upstreamURL,
		refspec,
	}
	cmd := exec.CommandContext(ctx, s.gitBin, args...)
	cmd.Env = buildCleanGitEnv(authEnv)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return errors.New(msg)
	}
	return nil
}

func (s *Syncer) resolveStackHeadSHA(ctx context.Context, gitDir string, stack *domain.ChangeStack, changes []domain.Change) (string, error) {
	stackRef := "refs/verset/stacks/" + stack.ID
	cmd := exec.CommandContext(ctx, s.gitBin, "-C", gitDir, "rev-parse", "--verify", "--quiet", stackRef+"^{commit}")
	cmd.Env = buildCleanGitEnv(nil)
	if out, err := cmd.Output(); err == nil {
		if sha := strings.TrimSpace(string(out)); sha != "" {
			return sha, nil
		}
	}

	if len(changes) > 0 {
		candidate := strings.TrimSpace(changes[len(changes)-1].CurrentCommitSHA)
		if candidate != "" {
			verifyCmd := exec.CommandContext(ctx, s.gitBin, "-C", gitDir, "rev-parse", "--verify", "--quiet", candidate+"^{commit}")
			verifyCmd.Env = buildCleanGitEnv(nil)
			if out, err := verifyCmd.Output(); err == nil {
				if sha := strings.TrimSpace(string(out)); sha != "" {
					return sha, nil
				}
			}
		}
	}

	return "", fmt.Errorf("%w: stack %s has no resolvable head commit in repository", domain.ErrNotFound, stack.ID)
}

func (s *Syncer) resolveProviderAPIToken(repo *domain.Repository) string {
	if repo == nil || repo.MirrorAuthKind != domain.MirrorAuthHTTPSTokenEnv {
		return ""
	}
	if repo.MirrorAuthRef == nil {
		return ""
	}
	envName := strings.TrimSpace(*repo.MirrorAuthRef)
	if envName == "" || !validEnvVarName.MatchString(envName) {
		return ""
	}
	return strings.TrimSpace(s.getenv(envName))
}

type upstreamRepoCoords struct {
	Scheme   string
	Host     string
	Owner    string
	Repo     string
	FullPath string
}

func parseUpstreamRepoCoords(rawURL string) (upstreamRepoCoords, error) {
	trimmed := strings.TrimSpace(rawURL)
	var scheme, host, rawPath string

	if scpRemoteRegex.MatchString(trimmed) && !strings.Contains(trimmed, "://") {
		_, afterAt, _ := strings.Cut(trimmed, "@")
		h, p, ok := strings.Cut(afterAt, ":")
		if !ok {
			return upstreamRepoCoords{}, fmt.Errorf("cannot parse SCP mirror URL %q", rawURL)
		}
		scheme = "https"
		host = h
		rawPath = p
	} else {
		u, err := url.Parse(trimmed)
		if err != nil {
			return upstreamRepoCoords{}, fmt.Errorf("parse mirror URL %q: %w", rawURL, err)
		}
		scheme = u.Scheme
		if scheme != "http" && scheme != "https" {
			scheme = "https"
		}
		host = u.Host
		rawPath = u.Path
	}

	cleanPath := strings.Trim(rawPath, "/")
	cleanPath = strings.TrimSuffix(cleanPath, ".git")
	parts := strings.Split(cleanPath, "/")
	if len(parts) < 2 || parts[len(parts)-1] == "" || parts[0] == "" {
		return upstreamRepoCoords{}, fmt.Errorf("cannot derive owner/repo from mirror URL %q", rawURL)
	}
	repoName := parts[len(parts)-1]
	owner := strings.Join(parts[:len(parts)-1], "/")
	return upstreamRepoCoords{
		Scheme:   scheme,
		Host:     host,
		Owner:    owner,
		Repo:     repoName,
		FullPath: owner + "/" + repoName,
	}, nil
}

func (s *Syncer) buildUpstreamPRContent(
	repo *domain.Repository,
	stack *domain.ChangeStack,
	changes []domain.Change,
	summary *UpstreamSyncSummary,
) (title, body string) {
	if summary != nil && strings.TrimSpace(summary.Title) != "" {
		title = strings.TrimSpace(summary.Title)
	} else if strings.TrimSpace(stack.Title) != "" {
		title = strings.TrimSpace(stack.Title)
	} else {
		title = "Verset Stack " + stack.ID
	}

	var b strings.Builder
	if summary != nil && strings.TrimSpace(summary.Body) != "" {
		b.WriteString(strings.TrimSpace(summary.Body))
		b.WriteString("\n\n")
	} else if strings.TrimSpace(stack.Description) != "" {
		b.WriteString(strings.TrimSpace(stack.Description))
		b.WriteString("\n\n")
	}

	if len(changes) > 0 {
		b.WriteString("### Verset Change Stack\n\n")
		for _, ch := range changes {
			shortSHA := ch.CurrentCommitSHA
			if len(shortSHA) > 10 {
				shortSHA = shortSHA[:10]
			}
			fmt.Fprintf(&b, "- `#%d` **%s** (`%s`, `%s`) — review: `%s`, verify: `%s`\n",
				ch.Position, ch.Title, ch.JJChangeID, shortSHA, ch.ReviewState, ch.LatestVerificationStatus)
		}
		b.WriteByte('\n')
	}

	if s.cfg != nil && strings.TrimSpace(s.cfg.BaseURL) != "" {
		baseURL := strings.TrimRight(strings.TrimSpace(s.cfg.BaseURL), "/")
		fmt.Fprintf(&b, "Synced from Verset stack [`%s`](%s/%s/%s/stacks/%s).\n",
			stack.ID, baseURL, repo.OwnerSlug, repo.Name, stack.ID)
	}
	return title, strings.TrimSpace(b.String())
}

func (s *Syncer) providerAPIBase(repo *domain.Repository, coords upstreamRepoCoords, provider string) string {
	if custom := strings.TrimRight(strings.TrimSpace(repo.MirrorRemoteAPIBase), "/"); custom != "" {
		return custom
	}
	switch provider {
	case "github":
		if coords.Host != "" && !strings.EqualFold(coords.Host, "github.com") {
			return fmt.Sprintf("%s://%s/api/v3", coords.Scheme, coords.Host)
		}
		return "https://api.github.com"
	case "gitlab":
		if coords.Host != "" && !strings.EqualFold(coords.Host, "gitlab.com") {
			return fmt.Sprintf("%s://%s/api/v4", coords.Scheme, coords.Host)
		}
		return "https://gitlab.com/api/v4"
	case "gitea", "forgejo":
		if coords.Host != "" {
			return fmt.Sprintf("%s://%s/api/v1", coords.Scheme, coords.Host)
		}
		return ""
	default:
		return ""
	}
}

func (s *Syncer) doProviderJSON(ctx context.Context, method, endpoint string, headers map[string]string, reqBody any, respOut any) (int, error) {
	var bodyReader io.Reader
	if reqBody != nil {
		encoded, err := json.Marshal(reqBody)
		if err != nil {
			return 0, fmt.Errorf("marshal provider request: %w", err)
		}
		bodyReader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bodyReader)
	if err != nil {
		return 0, fmt.Errorf("build provider request: %w", err)
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("User-Agent", "Verset-Mirror-Bridge/1.0")
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	client := s.httpClient
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return resp.StatusCode, fmt.Errorf("read provider response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("HTTP %d from %s %s: %s", resp.StatusCode, method, endpoint, strings.TrimSpace(string(rawResp)))
	}
	if respOut != nil && len(bytes.TrimSpace(rawResp)) > 0 {
		if err := json.Unmarshal(rawResp, respOut); err != nil {
			return resp.StatusCode, fmt.Errorf("decode provider response from %s: %w", endpoint, err)
		}
	}
	return resp.StatusCode, nil
}

func (s *Syncer) syncGitHubPR(
	ctx context.Context,
	repo *domain.Repository,
	coords upstreamRepoCoords,
	token, branchName, baseBranch, headSHA, title, body string,
	draft bool,
	summary *UpstreamSyncSummary,
	result *UpstreamPRResult,
) error {
	apiBase := s.providerAPIBase(repo, coords, "github")
	headers := map[string]string{
		"Authorization":        "Bearer " + token,
		"Accept":               "application/vnd.github+json",
		"X-GitHub-Api-Version": "2022-11-28",
	}

	type ghPR struct {
		Number  int    `json:"number"`
		HTMLURL string `json:"html_url"`
	}

	listURL := fmt.Sprintf("%s/repos/%s/%s/pulls?state=open&head=%s",
		apiBase, url.PathEscape(coords.Owner), url.PathEscape(coords.Repo),
		url.QueryEscape(coords.Owner+":"+branchName),
	)
	var existing []ghPR
	if _, err := s.doProviderJSON(ctx, http.MethodGet, listURL, headers, nil, &existing); err != nil {
		return err
	}

	var pr ghPR
	if len(existing) > 0 {
		patchURL := fmt.Sprintf("%s/repos/%s/%s/pulls/%d",
			apiBase, url.PathEscape(coords.Owner), url.PathEscape(coords.Repo), existing[0].Number)
		payload := map[string]any{
			"title": title,
			"body":  body,
			"base":  baseBranch,
		}
		if _, err := s.doProviderJSON(ctx, http.MethodPatch, patchURL, headers, payload, &pr); err != nil {
			return err
		}
		if pr.Number == 0 {
			pr = existing[0]
		}
		result.Action = "updated"
	} else {
		createURL := fmt.Sprintf("%s/repos/%s/%s/pulls",
			apiBase, url.PathEscape(coords.Owner), url.PathEscape(coords.Repo))
		payload := map[string]any{
			"title": title,
			"head":  branchName,
			"base":  baseBranch,
			"body":  body,
			"draft": draft,
		}
		if _, err := s.doProviderJSON(ctx, http.MethodPost, createURL, headers, payload, &pr); err != nil {
			return err
		}
		result.Action = "created"
	}
	result.PRNumber = pr.Number
	result.PRURL = pr.HTMLURL

	if summary != nil && strings.TrimSpace(summary.CommitStatus) != "" {
		statusURL := fmt.Sprintf("%s/repos/%s/%s/statuses/%s",
			apiBase, url.PathEscape(coords.Owner), url.PathEscape(coords.Repo), url.PathEscape(headSHA))
		statusPayload := map[string]any{
			"state":       normalizeCommitStatusForGitHub(summary.CommitStatus),
			"context":     defaultStatusContext(summary.StatusContext),
			"description": truncateStatusDescription(summary.StatusDescription, 140),
		}
		if strings.TrimSpace(summary.TargetURL) != "" {
			statusPayload["target_url"] = strings.TrimSpace(summary.TargetURL)
		}
		if _, err := s.doProviderJSON(ctx, http.MethodPost, statusURL, headers, statusPayload, nil); err != nil {
			return err
		}
		result.CommitStatusPosted = true
	}
	return nil
}

func (s *Syncer) syncGiteaPR(
	ctx context.Context,
	repo *domain.Repository,
	coords upstreamRepoCoords,
	token, branchName, baseBranch, headSHA, title, body string,
	summary *UpstreamSyncSummary,
	result *UpstreamPRResult,
) error {
	apiBase := s.providerAPIBase(repo, coords, result.Provider)
	if apiBase == "" {
		return fmt.Errorf("%w: mirror_remote_api_base is required for %s", domain.ErrInvalidInput, result.Provider)
	}
	headers := map[string]string{
		"Authorization": "token " + token,
		"Accept":        "application/json",
	}

	type giteaPR struct {
		Number  int    `json:"number"`
		HTMLURL string `json:"html_url"`
		Head    struct {
			Ref   string `json:"ref"`
			Label string `json:"label"`
		} `json:"head"`
	}

	listURL := fmt.Sprintf("%s/repos/%s/%s/pulls?state=open",
		apiBase, url.PathEscape(coords.Owner), url.PathEscape(coords.Repo))
	var openPRs []giteaPR
	if _, err := s.doProviderJSON(ctx, http.MethodGet, listURL, headers, nil, &openPRs); err != nil {
		return err
	}

	var matched *giteaPR
	for i := range openPRs {
		if openPRs[i].Head.Ref == branchName || openPRs[i].Head.Label == branchName || openPRs[i].Head.Label == coords.Owner+":"+branchName {
			matched = &openPRs[i]
			break
		}
	}

	var pr giteaPR
	if matched != nil {
		patchURL := fmt.Sprintf("%s/repos/%s/%s/pulls/%d",
			apiBase, url.PathEscape(coords.Owner), url.PathEscape(coords.Repo), matched.Number)
		payload := map[string]any{
			"title": title,
			"body":  body,
			"base":  baseBranch,
		}
		if _, err := s.doProviderJSON(ctx, http.MethodPatch, patchURL, headers, payload, &pr); err != nil {
			return err
		}
		if pr.Number == 0 {
			pr = *matched
		}
		result.Action = "updated"
	} else {
		createURL := fmt.Sprintf("%s/repos/%s/%s/pulls",
			apiBase, url.PathEscape(coords.Owner), url.PathEscape(coords.Repo))
		payload := map[string]any{
			"title": title,
			"head":  branchName,
			"base":  baseBranch,
			"body":  body,
		}
		if _, err := s.doProviderJSON(ctx, http.MethodPost, createURL, headers, payload, &pr); err != nil {
			return err
		}
		result.Action = "created"
	}
	result.PRNumber = pr.Number
	result.PRURL = pr.HTMLURL

	if summary != nil && strings.TrimSpace(summary.CommitStatus) != "" {
		statusURL := fmt.Sprintf("%s/repos/%s/%s/statuses/%s",
			apiBase, url.PathEscape(coords.Owner), url.PathEscape(coords.Repo), url.PathEscape(headSHA))
		statusPayload := map[string]any{
			"state":       normalizeCommitStatusForGitHub(summary.CommitStatus),
			"context":     defaultStatusContext(summary.StatusContext),
			"description": truncateStatusDescription(summary.StatusDescription, 140),
		}
		if strings.TrimSpace(summary.TargetURL) != "" {
			statusPayload["target_url"] = strings.TrimSpace(summary.TargetURL)
		}
		if _, err := s.doProviderJSON(ctx, http.MethodPost, statusURL, headers, statusPayload, nil); err != nil {
			return err
		}
		result.CommitStatusPosted = true
	}
	return nil
}

func (s *Syncer) syncGitLabMR(
	ctx context.Context,
	repo *domain.Repository,
	coords upstreamRepoCoords,
	token, branchName, baseBranch, headSHA, title, body string,
	summary *UpstreamSyncSummary,
	result *UpstreamPRResult,
) error {
	apiBase := s.providerAPIBase(repo, coords, "gitlab")
	headers := map[string]string{
		"PRIVATE-TOKEN": token,
		"Accept":        "application/json",
	}

	projectID := url.PathEscape(coords.FullPath)
	type gitlabMR struct {
		IID    int    `json:"iid"`
		WebURL string `json:"web_url"`
	}

	listURL := fmt.Sprintf("%s/projects/%s/merge_requests?state=opened&source_branch=%s",
		apiBase, projectID, url.QueryEscape(branchName))
	var existing []gitlabMR
	if _, err := s.doProviderJSON(ctx, http.MethodGet, listURL, headers, nil, &existing); err != nil {
		return err
	}

	var mr gitlabMR
	if len(existing) > 0 {
		updateURL := fmt.Sprintf("%s/projects/%s/merge_requests/%d", apiBase, projectID, existing[0].IID)
		payload := map[string]any{
			"title":         title,
			"description":   body,
			"target_branch": baseBranch,
		}
		if _, err := s.doProviderJSON(ctx, http.MethodPut, updateURL, headers, payload, &mr); err != nil {
			return err
		}
		if mr.IID == 0 {
			mr = existing[0]
		}
		result.Action = "updated"
	} else {
		createURL := fmt.Sprintf("%s/projects/%s/merge_requests", apiBase, projectID)
		payload := map[string]any{
			"source_branch": branchName,
			"target_branch": baseBranch,
			"title":         title,
			"description":   body,
		}
		if _, err := s.doProviderJSON(ctx, http.MethodPost, createURL, headers, payload, &mr); err != nil {
			return err
		}
		result.Action = "created"
	}
	result.PRNumber = mr.IID
	result.PRURL = mr.WebURL

	if summary != nil && strings.TrimSpace(summary.CommitStatus) != "" {
		statusURL := fmt.Sprintf("%s/projects/%s/statuses/%s", apiBase, projectID, url.PathEscape(headSHA))
		statusPayload := map[string]any{
			"state":       normalizeCommitStatusForGitLab(summary.CommitStatus),
			"name":        defaultStatusContext(summary.StatusContext),
			"description": truncateStatusDescription(summary.StatusDescription, 140),
		}
		if strings.TrimSpace(summary.TargetURL) != "" {
			statusPayload["target_url"] = strings.TrimSpace(summary.TargetURL)
		}
		if _, err := s.doProviderJSON(ctx, http.MethodPost, statusURL, headers, statusPayload, nil); err != nil {
			return err
		}
		result.CommitStatusPosted = true
	}
	return nil
}

func normalizeCommitStatusForGitHub(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "success", "passed":
		return "success"
	case "failure", "failed":
		return "failure"
	case "error":
		return "error"
	default:
		return "pending"
	}
}

func normalizeCommitStatusForGitLab(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "success", "passed":
		return "success"
	case "failure", "failed", "error":
		return "failed"
	case "running":
		return "running"
	default:
		return "pending"
	}
}

func defaultStatusContext(ctxName string) string {
	if trimmed := strings.TrimSpace(ctxName); trimmed != "" {
		return trimmed
	}
	return "verset/verify"
}

func truncateStatusDescription(desc string, maxLen int) string {
	trimmed := strings.TrimSpace(desc)
	if trimmed == "" {
		return "Verset verification status"
	}
	if len(trimmed) > maxLen {
		return trimmed[:maxLen]
	}
	return trimmed
}

func (s *Syncer) recordWritebackAudit(ctx context.Context, repoID, eventType string, severity domain.AuditSeverity, outcome domain.AuditOutcome, meta map[string]any) {
	if s.store == nil {
		return
	}
	metaJSON := "{}"
	if b, err := json.Marshal(meta); err == nil {
		metaJSON = string(b)
	}
	ev := domain.AuditEvent{
		ID:           domain.MustNewID(),
		RepoID:       &repoID,
		EventType:    eventType,
		Severity:     severity,
		ResourceType: "repository",
		ResourceID:   &repoID,
		Outcome:      outcome,
		MetadataJSON: metaJSON,
		CreatedAt:    domain.NowUTC(),
	}
	_ = s.store.AppendAuditEvent(ctx, &ev)
}
