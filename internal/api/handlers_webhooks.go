package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/verset-dev/verset/internal/auth"
	"github.com/verset-dev/verset/internal/domain"
	"github.com/verset-dev/verset/internal/hitl"
)

const maxWebhookBodyBytes int64 = 5 << 20 // 5 MiB cap for upstream forge payloads

func (s *Router) handleUpstreamWebhook(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	provider := strings.ToLower(strings.TrimSpace(chi.URLParam(r, "provider")))
	switch provider {
	case "github", "gitlab", "forgejo", "gitea":
	default:
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", fmt.Sprintf("unsupported webhook provider %q", provider))
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxWebhookBodyBytes)
	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "failed to read webhook body")
		return
	}

	var payload struct {
		Ref        string `json:"ref"`
		ObjectKind string `json:"object_kind"`
		Action     string `json:"action"`
		Repository struct {
			FullName string `json:"full_name"`
			Name     string `json:"name"`
			CloneURL string `json:"clone_url"`
			HTMLURL  string `json:"html_url"`
			Owner    struct {
				Login    string `json:"login"`
				Username string `json:"username"`
			} `json:"owner"`
		} `json:"repository"`
		Project struct {
			PathWithNamespace string `json:"path_with_namespace"`
		} `json:"project"`
		Issue struct {
			Number  int    `json:"number"`
			IID     int    `json:"iid"`
			Title   string `json:"title"`
			Body    string `json:"body"`
			HTMLURL string `json:"html_url"`
			URL     string `json:"url"`
		} `json:"issue"`
		PullRequest struct {
			Number  int    `json:"number"`
			Title   string `json:"title"`
			Body    string `json:"body"`
			HTMLURL string `json:"html_url"`
		} `json:"pull_request"`
		ObjectAttributes struct {
			IID         int    `json:"iid"`
			Title       string `json:"title"`
			Description string `json:"description"`
			Note        string `json:"note"`
			URL         string `json:"url"`
		} `json:"object_attributes"`
		Comment struct {
			ID      int64  `json:"id"`
			Body    string `json:"body"`
			HTMLURL string `json:"html_url"`
		} `json:"comment"`
	}
	if err := json.Unmarshal(rawBody, &payload); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "malformed webhook JSON payload")
		return
	}

	repoSlug := strings.TrimSpace(r.URL.Query().Get("repo"))
	if repoSlug == "" {
		repoSlug = strings.TrimSpace(payload.Repository.FullName)
	}
	if repoSlug == "" {
		repoSlug = strings.TrimSpace(payload.Project.PathWithNamespace)
	}
	if repoSlug == "" && payload.Repository.Name != "" {
		ownerSlug := strings.TrimSpace(payload.Repository.Owner.Login)
		if ownerSlug == "" {
			ownerSlug = strings.TrimSpace(payload.Repository.Owner.Username)
		}
		if ownerSlug != "" {
			repoSlug = ownerSlug + "/" + strings.TrimSpace(payload.Repository.Name)
		}
	}

	secret, err := s.resolveWebhookSecret(ctx, provider, repoSlug)
	if err != nil || secret == "" {
		writeProblem(w, r, http.StatusUnauthorized, "WEBHOOK_SECRET_MISSING", "webhook secret is not configured")
		return
	}
	if !verifyWebhookSignature(provider, r.Header, rawBody, secret) {
		s.recordSecurityAudit(ctx, "", nil, nil, nil,
			"webhook.signature_failed", repoSlug, r, map[string]any{"provider": provider, "repo_slug": repoSlug})
		writeProblem(w, r, http.StatusUnauthorized, "INVALID_SIGNATURE", "webhook signature verification failed")
		return
	}

	eventName := extractWebhookEvent(provider, r.Header, payload.ObjectKind)
	if eventName == "ping" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "provider": provider, "event": "ping"})
		return
	}

	repo, err := s.resolveWebhookTargetRepo(ctx, repoSlug)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	switch eventName {
	case "push":
		if s.mirror == nil {
			writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "mirror syncer unavailable")
			return
		}
		res, syncErr := s.mirror.SyncRepo(ctx, repo.ID)
		if syncErr != nil {
			mapAndWriteError(w, r, syncErr)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"provider":    provider,
			"event":       eventName,
			"sync_result": res,
		})
	case "issues", "issue", "pull_request", "merge_request", "issue_comment", "note":
		title, body, extRef := extractUntrustedExternalIntent(provider, eventName, payload)
		if title == "" {
			title = fmt.Sprintf("[%s:%s] external event", provider, eventName)
		}
		intent, createErr := s.hitl.CreateIntent(ctx, hitl.CreateIntentRequest{
			RepoID:          repo.ID,
			Title:           title,
			SpecMarkdown:    body,
			OriginKind:      domain.IntentOriginExternalIssue,
			ExternalRef:     strPtrIfNonEmpty(extRef),
			CreatedByUserID: repo.OwnerID,
			TrustTier:       domain.TrustTierUntrustedExternal,
			UntrustedSource: fmt.Sprintf("webhook:%s:%s:%s", provider, eventName, extRef),
			IsTainted:       true,
			Meta: hitl.ActorMeta{
				ClientIP:  clientIP(r),
				RequestID: auth.RequestIDFromContext(ctx),
			},
		})
		if createErr != nil {
			mapAndWriteError(w, r, createErr)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"ok":       true,
			"provider": provider,
			"event":    eventName,
			"intent":   intent,
		})
	default:
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"provider": provider,
			"event":    eventName,
			"ignored":  true,
		})
	}
}

func (s *Router) resolveWebhookSecret(ctx context.Context, provider, repoSlug string) (string, error) {
	if s.webhook.RepoSecretResolver != nil && repoSlug != "" {
		raw, err := s.webhook.RepoSecretResolver(ctx, provider, repoSlug)
		if err != nil {
			return "", err
		}
		if resolved := s.expandSecretRef(raw); resolved != "" {
			return resolved, nil
		}
	}
	if s.webhook.ProviderSecretRefs != nil {
		if ref, ok := s.webhook.ProviderSecretRefs[provider]; ok {
			if resolved := s.expandSecretRef(ref); resolved != "" {
				return resolved, nil
			}
		}
	}
	if s.webhook.GlobalSecretRef != "" {
		if resolved := s.expandSecretRef(s.webhook.GlobalSecretRef); resolved != "" {
			return resolved, nil
		}
	}
	// Fallback environment convention matching env:VERSET_WEBHOOK_SECRET[_PROVIDER].
	getenv := s.webhook.GetenvFunc
	if getenv != nil {
		if v := strings.TrimSpace(getenv("VERSET_WEBHOOK_SECRET_" + strings.ToUpper(provider))); v != "" {
			return v, nil
		}
		if v := strings.TrimSpace(getenv("VERSET_WEBHOOK_SECRET")); v != "" {
			return v, nil
		}
	}
	return "", nil
}

func (s *Router) expandSecretRef(ref string) string {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "env:") {
		envName := strings.TrimSpace(strings.TrimPrefix(trimmed, "env:"))
		if envName == "" || s.webhook.GetenvFunc == nil {
			return ""
		}
		return strings.TrimSpace(s.webhook.GetenvFunc(envName))
	}
	return trimmed
}

func verifyWebhookSignature(provider string, hdr http.Header, body []byte, secret string) bool {
	switch provider {
	case "github":
		sig := strings.TrimSpace(hdr.Get("X-Hub-Signature-256"))
		return verifyHMACSHA256Hex(strings.TrimPrefix(sig, "sha256="), body, secret, strings.HasPrefix(sig, "sha256="))
	case "forgejo", "gitea":
		sig := strings.TrimSpace(hdr.Get("X-Forgejo-Signature"))
		if sig == "" {
			sig = strings.TrimSpace(hdr.Get("X-Gitea-Signature"))
		}
		sig = strings.TrimPrefix(sig, "sha256=")
		return verifyHMACSHA256Hex(sig, body, secret, true)
	case "gitlab":
		tok := strings.TrimSpace(hdr.Get("X-Gitlab-Token"))
		if tok == "" {
			return false
		}
		return subtle.ConstantTimeCompare([]byte(tok), []byte(secret)) == 1
	default:
		return false
	}
}

func verifyHMACSHA256Hex(gotHex string, body []byte, secret string, condition bool) bool {
	if !condition || gotHex == "" {
		return false
	}
	gotBytes, err := hex.DecodeString(strings.ToLower(strings.TrimSpace(gotHex)))
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	expected := mac.Sum(nil)
	return hmac.Equal(gotBytes, expected)
}

func extractWebhookEvent(provider string, hdr http.Header, objectKind string) string {
	switch provider {
	case "github":
		return strings.ToLower(strings.TrimSpace(hdr.Get("X-GitHub-Event")))
	case "forgejo", "gitea":
		ev := strings.TrimSpace(hdr.Get("X-Forgejo-Event"))
		if ev == "" {
			ev = strings.TrimSpace(hdr.Get("X-Gitea-Event"))
		}
		return strings.ToLower(ev)
	case "gitlab":
		if strings.TrimSpace(objectKind) != "" {
			return strings.ToLower(strings.TrimSpace(objectKind))
		}
		ev := strings.ToLower(strings.TrimSpace(hdr.Get("X-Gitlab-Event")))
		switch {
		case strings.Contains(ev, "push"):
			return "push"
		case strings.Contains(ev, "issue"):
			return "issue"
		case strings.Contains(ev, "merge request"):
			return "merge_request"
		case strings.Contains(ev, "note"):
			return "note"
		default:
			return ev
		}
	default:
		return ""
	}
}

func (s *Router) resolveWebhookTargetRepo(ctx context.Context, slug string) (*domain.Repository, error) {
	slug = strings.TrimSuffix(strings.TrimSpace(slug), ".git")
	parts := strings.Split(slug, "/")
	if len(parts) < 2 {
		return nil, fmt.Errorf("%w: webhook payload missing repository owner/name", domain.ErrInvalidInput)
	}
	owner := parts[len(parts)-2]
	name := parts[len(parts)-1]
	return s.store.GetRepositoryBySlug(ctx, owner, name)
}

func extractUntrustedExternalIntent(provider, eventName string, p struct {
	Ref        string `json:"ref"`
	ObjectKind string `json:"object_kind"`
	Action     string `json:"action"`
	Repository struct {
		FullName string `json:"full_name"`
		Name     string `json:"name"`
		CloneURL string `json:"clone_url"`
		HTMLURL  string `json:"html_url"`
		Owner    struct {
			Login    string `json:"login"`
			Username string `json:"username"`
		} `json:"owner"`
	} `json:"repository"`
	Project struct {
		PathWithNamespace string `json:"path_with_namespace"`
	} `json:"project"`
	Issue struct {
		Number  int    `json:"number"`
		IID     int    `json:"iid"`
		Title   string `json:"title"`
		Body    string `json:"body"`
		HTMLURL string `json:"html_url"`
		URL     string `json:"url"`
	} `json:"issue"`
	PullRequest struct {
		Number  int    `json:"number"`
		Title   string `json:"title"`
		Body    string `json:"body"`
		HTMLURL string `json:"html_url"`
	} `json:"pull_request"`
	ObjectAttributes struct {
		IID         int    `json:"iid"`
		Title       string `json:"title"`
		Description string `json:"description"`
		Note        string `json:"note"`
		URL         string `json:"url"`
	} `json:"object_attributes"`
	Comment struct {
		ID      int64  `json:"id"`
		Body    string `json:"body"`
		HTMLURL string `json:"html_url"`
	} `json:"comment"`
}) (title, body, extRef string) {
	switch eventName {
	case "issues", "issue":
		num := p.Issue.Number
		if num == 0 {
			num = p.Issue.IID
		}
		if num == 0 {
			num = p.ObjectAttributes.IID
		}
		title = strings.TrimSpace(p.Issue.Title)
		if title == "" {
			title = strings.TrimSpace(p.ObjectAttributes.Title)
		}
		body = p.Issue.Body
		if body == "" {
			body = p.ObjectAttributes.Description
		}
		extRef = firstNonEmpty(p.Issue.HTMLURL, p.Issue.URL, p.ObjectAttributes.URL, fmt.Sprintf("%s:issue#%d", provider, num))
	case "pull_request", "merge_request":
		num := p.PullRequest.Number
		if num == 0 {
			num = p.ObjectAttributes.IID
		}
		title = firstNonEmpty(p.PullRequest.Title, p.ObjectAttributes.Title)
		body = firstNonEmpty(p.PullRequest.Body, p.ObjectAttributes.Description)
		extRef = firstNonEmpty(p.PullRequest.HTMLURL, p.ObjectAttributes.URL, fmt.Sprintf("%s:pr#%d", provider, num))
	case "issue_comment", "note":
		title = firstNonEmpty(p.Issue.Title, fmt.Sprintf("Comment on %s #%d", provider, p.Issue.Number))
		body = firstNonEmpty(p.Comment.Body, p.ObjectAttributes.Note)
		extRef = firstNonEmpty(p.Comment.HTMLURL, p.ObjectAttributes.URL, fmt.Sprintf("%s:comment#%d", provider, p.Comment.ID))
	}
	return strings.TrimSpace(title), body, strings.TrimSpace(extRef)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
