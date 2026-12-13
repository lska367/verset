package verify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lska367/verset/internal/domain"
)

const (
	defaultCallbackTTL    = 30 * time.Minute
	defaultWebhookTimeout = 15 * time.Second
)

// WebhookOption configures ExternalWebhookProvider.
type WebhookOption func(*ExternalWebhookProvider)

// WithWebhookURL sets a default target CI webhook endpoint if SandboxSpec.ImageOrModuleRef is not a URL.
func WithWebhookURL(endpoint string) WebhookOption {
	return func(p *ExternalWebhookProvider) {
		p.defaultWebhookURL = strings.TrimSpace(endpoint)
	}
}

// WithCallbackBaseURL configures the base control-plane URL advertised in verification.requested payloads.
func WithCallbackBaseURL(baseURL string) WebhookOption {
	return func(p *ExternalWebhookProvider) {
		p.callbackBaseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	}
}

// WithWebhookSecrets configures signing secret (outbound X-Verset-Signature-256) and callback HMAC secret.
func WithWebhookSecrets(webhookSecret, callbackSecret []byte) WebhookOption {
	return func(p *ExternalWebhookProvider) {
		if len(webhookSecret) > 0 {
			p.webhookSecret = append([]byte(nil), webhookSecret...)
			p.webhookSecretConfigured = true
		}
		if len(callbackSecret) > 0 {
			p.callbackSecret = append([]byte(nil), callbackSecret...)
			p.callbackSecretConfigured = true
		}
	}
}

// WithWebhookSecret configures a persistent webhook signing secret string; the callback token
// signing key is deterministically derived from it when no separate callback secret is given.
func WithWebhookSecret(secret string) WebhookOption {
	return func(p *ExternalWebhookProvider) {
		if trimmed := strings.TrimSpace(secret); trimmed != "" {
			p.webhookSecret = []byte(trimmed)
			p.webhookSecretConfigured = true
		}
	}
}

// WithWebhookHTTPClient overrides the HTTP client used to deliver webhook payloads.
func WithWebhookHTTPClient(c *http.Client) WebhookOption {
	return func(p *ExternalWebhookProvider) {
		if c != nil {
			p.httpClient = c
		}
	}
}

// WithAllowInsecureHTTP enables plain HTTP webhook endpoints (for local httptest suites).
func WithAllowInsecureHTTP(allow bool) WebhookOption {
	return func(p *ExternalWebhookProvider) {
		p.allowInsecureHTTP = allow
	}
}

// WithCallbackTTL overrides the default 30-minute single-use callback token validity window.
func WithCallbackTTL(d time.Duration) WebhookOption {
	return func(p *ExternalWebhookProvider) {
		if d > 0 {
			p.callbackTTL = d
		}
	}
}

type webhookLeaseState struct {
	lease     *SandboxLease
	targetURL string
	artifacts []ArtifactBlob
}

type callbackTokenClaims struct {
	BundleID string `json:"b"`
	RepoID   string `json:"r"`
	ExpUnix  int64  `json:"e"`
	Nonce    string `json:"n"`
}

// ExternalWebhookProvider dispatches signed asynchronous verification.requested webhooks to
// external CI runners and issues/validates single-use 30-minute bundle-scoped callback tokens.
type ExternalWebhookProvider struct {
	blobs                    domain.BlobStore
	defaultWebhookURL        string
	callbackBaseURL          string
	webhookSecret            []byte
	callbackSecret           []byte
	webhookSecretConfigured  bool
	callbackSecretConfigured bool
	httpClient               *http.Client
	allowInsecureHTTP        bool
	callbackTTL              time.Duration
	nowFn                    func() time.Time

	mu       sync.Mutex
	leases   map[string]*webhookLeaseState
	consumed map[string]int64 // nonce -> expUnix
}

var _ SandboxProvider = (*ExternalWebhookProvider)(nil)

// NewExternalWebhookProvider creates an external CI webhook adapter.
func NewExternalWebhookProvider(blobs domain.BlobStore, opts ...WebhookOption) *ExternalWebhookProvider {
	p := &ExternalWebhookProvider{
		blobs:       blobs,
		callbackTTL: defaultCallbackTTL,
		nowFn:       func() time.Time { return time.Now().UTC() },
		httpClient: &http.Client{
			Timeout: defaultWebhookTimeout,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		leases:   make(map[string]*webhookLeaseState),
		consumed: make(map[string]int64),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	if len(p.webhookSecret) == 0 {
		slog.Warn("verify: external_webhook signing secret is not configured; generating ephemeral fallback secret")
		p.webhookSecret = randomSecretBytes(32)
	}
	if len(p.callbackSecret) == 0 {
		if p.webhookSecretConfigured {
			p.callbackSecret = deriveCallbackSecret(p.webhookSecret)
		} else {
			p.callbackSecret = randomSecretBytes(32)
		}
	}
	return p
}

// setDefaultsIfEmpty wires orchestrator-level defaults when the provider was constructed without them.
func (p *ExternalWebhookProvider) setDefaultsIfEmpty(baseURL, defaultWebhookURL string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.callbackBaseURL == "" && strings.TrimSpace(baseURL) != "" {
		p.callbackBaseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	}
	if p.defaultWebhookURL == "" && strings.TrimSpace(defaultWebhookURL) != "" {
		p.defaultWebhookURL = strings.TrimSpace(defaultWebhookURL)
	}
}

// HasPersistentSecret reports whether a non-ephemeral webhook secret was explicitly configured.
func (p *ExternalWebhookProvider) HasPersistentSecret() bool {
	return p.webhookSecretConfigured
}

func (p *ExternalWebhookProvider) Kind() RunnerKind { return RunnerExternalWebhook }

func (p *ExternalWebhookProvider) Capabilities() ProviderCapabilities {
	return ProviderCapabilities{IsAsyncWebhook: true}
}

// Prepare enforces hard taint rejection before opening an external webhook dispatch lease.
func (p *ExternalWebhookProvider) Prepare(ctx context.Context, spec SandboxSpec) (*SandboxLease, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if spec.TaintedOrigin {
		return nil, fmt.Errorf("%w: external_webhook is forbidden on tainted sessions", domain.ErrTaintedForbidden)
	}

	p.mu.Lock()
	defURL := p.defaultWebhookURL
	cbBase := p.callbackBaseURL
	p.mu.Unlock()

	target := strings.TrimSpace(spec.ImageOrModuleRef)
	if !strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://") {
		target = defURL
	}
	if err := p.validateWebhookURL(target); err != nil {
		return nil, err
	}
	if err := validateCallbackBaseURL(cbBase); err != nil {
		return nil, err
	}

	lease := &SandboxLease{
		LeaseID:     domain.MustNewID(),
		Kind:        RunnerExternalWebhook,
		Environment: "webhook:" + target,
		CreatedAt:   p.nowFn(),
	}
	p.mu.Lock()
	p.leases[lease.LeaseID] = &webhookLeaseState{
		lease:     lease,
		targetURL: target,
	}
	p.mu.Unlock()
	return lease, nil
}

// Execute sends an HMAC-SHA256 signed `verification.requested` webhook containing a 30-minute
// single-bundle, single-use callback token. Hard-fails with domain.ErrTaintedForbidden if tainted.
func (p *ExternalWebhookProvider) Execute(ctx context.Context, lease *SandboxLease, spec SandboxSpec) (*ExecResult, error) {
	if spec.TaintedOrigin {
		return nil, fmt.Errorf("%w: external_webhook is forbidden on tainted sessions", domain.ErrTaintedForbidden)
	}
	if lease == nil {
		return nil, fmt.Errorf("%w: nil webhook lease", domain.ErrInvalidInput)
	}
	p.mu.Lock()
	state, ok := p.leases[lease.LeaseID]
	cbBase := p.callbackBaseURL
	p.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%w: unknown webhook lease %s", domain.ErrNotFound, lease.LeaseID)
	}
	if err := validateCallbackBaseURL(cbBase); err != nil {
		return nil, err
	}
	if strings.TrimSpace(spec.RunID) == "" {
		return nil, fmt.Errorf("%w: bundle_id (run_id) is required for webhook callback_url", domain.ErrInvalidInput)
	}

	callbackToken, err := p.IssueCallbackToken(spec.RunID, spec.RepoID, p.callbackTTL)
	if err != nil {
		return nil, err
	}
	now := p.nowFn()
	deliveryID := domain.MustNewID()
	callbackURL := strings.TrimRight(cbBase, "/") + "/api/v1/verification-bundles/" + spec.RunID + "/ingest"

	bodyObj := map[string]any{
		"event":          "verification.requested",
		"delivery_id":    deliveryID,
		"bundle_id":      spec.RunID,
		"repo_id":        spec.RepoID,
		"stack_id":       spec.StackID,
		"jj_change_id":   spec.JJChangeID,
		"revision_id":    spec.RevisionID,
		"tree_sha":       spec.TreeSHA,
		"command":        spec.Command,
		"callback_url":   callbackURL,
		"callback_token": callbackToken,
		"expires_at":     now.Add(p.callbackTTL).Format(time.RFC3339Nano),
	}
	bodyBytes, err := json.Marshal(bodyObj)
	if err != nil {
		return nil, err
	}

	ts := strconv.FormatInt(now.Unix(), 10)
	sig := SignWebhookPayload(p.webhookSecret, ts, bodyBytes)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, state.targetURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("verify: create webhook request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Verset-Event", "verification.requested")
	req.Header.Set("X-Verset-Delivery", deliveryID)
	req.Header.Set("X-Verset-Timestamp", ts)
	req.Header.Set("X-Verset-Signature-256", "sha256="+sig)

	start := time.Now()
	resp, err := p.httpClient.Do(req)
	duration := time.Since(start)
	if err != nil {
		return nil, fmt.Errorf("verify: webhook delivery failed: %w", err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("verify: webhook endpoint returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}

	var runURL *string
	var ack struct {
		ExternalRunURL string `json:"external_run_url"`
	}
	if json.Unmarshal(respBody, &ack) == nil && strings.TrimSpace(ack.ExternalRunURL) != "" {
		u := strings.TrimSpace(ack.ExternalRunURL)
		runURL = &u
	}

	stdoutSHA, stderrSHA, stdoutSize, stderrSize, artifacts, blobErr := PersistLogBlobs(ctx, p.blobs, respBody, nil)
	if blobErr != nil {
		return nil, blobErr
	}

	p.mu.Lock()
	if cur, exists := p.leases[lease.LeaseID]; exists {
		cur.artifacts = artifacts
	}
	p.mu.Unlock()

	return &ExecResult{
		ExitCode:          0,
		Duration:          duration,
		EnvironmentDigest: state.lease.Environment,
		StdoutBlobSHA256:  stdoutSHA,
		StdoutSizeBytes:   stdoutSize,
		StderrBlobSHA256:  stderrSHA,
		StderrSizeBytes:   stderrSize,
		ExternalRunURL:    runURL,
	}, nil
}

// IssueCallbackToken creates an HMAC-SHA256 signed single-repo, single-bundle callback token.
func (p *ExternalWebhookProvider) IssueCallbackToken(bundleID, repoID string, ttl time.Duration) (string, error) {
	if strings.TrimSpace(bundleID) == "" || strings.TrimSpace(repoID) == "" {
		return "", fmt.Errorf("%w: bundle_id and repo_id required for callback token", domain.ErrInvalidInput)
	}
	if ttl <= 0 {
		ttl = p.callbackTTL
	}
	nonce := hex.EncodeToString(randomSecretBytes(16))
	claims := callbackTokenClaims{
		BundleID: bundleID,
		RepoID:   repoID,
		ExpUnix:  p.nowFn().Add(ttl).Unix(),
		Nonce:    nonce,
	}
	raw, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	payloadEnc := base64.RawURLEncoding.EncodeToString(raw)
	sig := computeHMACSHA256Hex(p.callbackSecret, payloadEnc)
	return payloadEnc + "." + sig, nil
}

// VerifyCallbackToken checks HMAC signature, expiry, single-use status, and bundleID binding
// without consuming the token.
func (p *ExternalWebhookProvider) VerifyCallbackToken(bundleID, token string) bool {
	claims, err := p.parseAndValidateToken(bundleID, "", token)
	return err == nil && claims != nil
}

// ConsumeCallbackToken validates signature, expiry, bundle/repo binding, and atomically marks the
// token nonce as spent so replays are rejected.
func (p *ExternalWebhookProvider) ConsumeCallbackToken(bundleID, repoID, token string) error {
	claims, err := p.parseAndValidateToken(bundleID, repoID, token)
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	nowUnix := p.nowFn().Unix()
	for k, exp := range p.consumed {
		if exp < nowUnix {
			delete(p.consumed, k)
		}
	}
	if _, used := p.consumed[claims.Nonce]; used {
		return fmt.Errorf("%w: callback token already consumed", domain.ErrTokenRevoked)
	}
	p.consumed[claims.Nonce] = claims.ExpUnix
	return nil
}

func (p *ExternalWebhookProvider) parseAndValidateToken(bundleID, repoID, token string) (*callbackTokenClaims, error) {
	payloadEnc, sigHex, ok := strings.Cut(strings.TrimSpace(token), ".")
	if !ok || payloadEnc == "" || sigHex == "" {
		return nil, fmt.Errorf("%w: malformed callback token", domain.ErrTokenInvalid)
	}
	expectedSig := computeHMACSHA256Hex(p.callbackSecret, payloadEnc)
	gotBytes, gErr := hex.DecodeString(sigHex)
	expBytes, eErr := hex.DecodeString(expectedSig)
	if gErr != nil || eErr != nil || !hmac.Equal(gotBytes, expBytes) {
		return nil, fmt.Errorf("%w: callback token signature invalid", domain.ErrTokenInvalid)
	}

	raw, err := base64.RawURLEncoding.DecodeString(payloadEnc)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid callback token payload", domain.ErrTokenInvalid)
	}
	var claims callbackTokenClaims
	if err := json.Unmarshal(raw, &claims); err != nil {
		return nil, fmt.Errorf("%w: unmarshal callback token", domain.ErrTokenInvalid)
	}
	if p.nowFn().Unix() > claims.ExpUnix {
		return nil, fmt.Errorf("%w: callback token expired", domain.ErrTokenExpired)
	}
	if claims.BundleID == "" || claims.BundleID != bundleID {
		return nil, fmt.Errorf("%w: callback token bundle mismatch", domain.ErrForbidden)
	}
	if repoID != "" && claims.RepoID != repoID {
		return nil, fmt.Errorf("%w: callback token repository mismatch", domain.ErrForbidden)
	}

	p.mu.Lock()
	_, used := p.consumed[claims.Nonce]
	p.mu.Unlock()
	if used {
		return nil, fmt.Errorf("%w: callback token already used", domain.ErrTokenRevoked)
	}
	return &claims, nil
}

func (p *ExternalWebhookProvider) validateWebhookURL(raw string) error {
	if raw == "" {
		return fmt.Errorf("%w: webhook endpoint URL is required", domain.ErrInvalidInput)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%w: invalid webhook URL %q", domain.ErrInvalidInput, raw)
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "https":
		return nil
	case "http":
		host := u.Hostname()
		if p.allowInsecureHTTP || host == "127.0.0.1" || host == "localhost" || host == "::1" {
			return nil
		}
		return fmt.Errorf("%w: non-loopback webhook URL must use https", domain.ErrInvalidInput)
	default:
		return fmt.Errorf("%w: unsupported webhook scheme %q", domain.ErrInvalidInput, u.Scheme)
	}
}

func (p *ExternalWebhookProvider) CollectArtifacts(ctx context.Context, lease *SandboxLease) ([]ArtifactBlob, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if lease == nil {
		return nil, fmt.Errorf("%w: nil webhook lease", domain.ErrInvalidInput)
	}
	p.mu.Lock()
	state, ok := p.leases[lease.LeaseID]
	var out []ArtifactBlob
	if ok {
		out = append([]ArtifactBlob(nil), state.artifacts...)
	}
	p.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%w: unknown webhook lease %s", domain.ErrNotFound, lease.LeaseID)
	}
	return out, nil
}

func (p *ExternalWebhookProvider) Destroy(ctx context.Context, lease *SandboxLease) error {
	_ = ctx
	if lease == nil {
		return nil
	}
	p.mu.Lock()
	delete(p.leases, lease.LeaseID)
	p.mu.Unlock()
	return nil
}

// SignWebhookPayload computes hex HMAC-SHA256 over `<timestamp>.<body>`.
func SignWebhookPayload(secret []byte, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(timestamp))
	mac.Write([]byte{'.'})
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func computeHMACSHA256Hex(secret []byte, msg string) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(msg))
	return hex.EncodeToString(mac.Sum(nil))
}

func validateCallbackBaseURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fmt.Errorf("%w: webhook callback base URL (VERSET_BASE_URL) is required", domain.ErrInvalidInput)
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%w: invalid webhook callback base URL %q", domain.ErrInvalidInput, raw)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("%w: unsupported webhook callback base URL scheme %q", domain.ErrInvalidInput, u.Scheme)
	}
	return nil
}

func deriveCallbackSecret(webhookSecret []byte) []byte {
	mac := hmac.New(sha256.New, webhookSecret)
	mac.Write([]byte("verset-webhook-callback-v1"))
	return mac.Sum(nil)
}

func randomSecretBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

var _ = errors.Is
