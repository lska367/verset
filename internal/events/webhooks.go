package events

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lska367/verset/internal/domain"
)

const (
	defaultWebhookMaxAttempts  = 3
	defaultWebhookTimeout      = 10 * time.Second
	defaultWebhookRetryBackoff = 100 * time.Millisecond
	defaultMaxResponseBodySize = 64 * 1024
)

var (
	// ErrSSRFBlocked indicates an outbound webhook target resolved to or referenced
	// a blocked loopback, private, link-local, or non-public network address.
	ErrSSRFBlocked = errors.New("events: outbound webhook target blocked by SSRF policy")

	cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")
)

// DispatcherOption configures a webhook Dispatcher.
type DispatcherOption func(*Dispatcher)

// WithHTTPClient overrides the HTTP client used for webhook deliveries.
// Note that URL-level SSRF checks still apply unless AllowPrivateTargetsForTest is enabled.
func WithHTTPClient(c *http.Client) DispatcherOption {
	return func(d *Dispatcher) {
		if c != nil {
			d.customHTTPClient = c
		}
	}
}

// WithMaxAttempts overrides the maximum number of delivery attempts (default 3).
func WithMaxAttempts(n int) DispatcherOption {
	return func(d *Dispatcher) {
		if n > 0 {
			d.maxAttempts = n
		}
	}
}

// WithRetryBackoff overrides the base backoff duration between retries (default 100ms).
func WithRetryBackoff(backoff time.Duration) DispatcherOption {
	return func(d *Dispatcher) {
		if backoff >= 0 {
			d.retryBackoff = backoff
		}
	}
}

// WithClock overrides the clock used for webhook timestamps and delivery records.
func WithClock(fn func() time.Time) DispatcherOption {
	return func(d *Dispatcher) {
		if fn != nil {
			d.clock = fn
		}
	}
}

// WithAllowPrivateTargetsForTest toggles SSRF private/loopback target blocking for unit tests.
func WithAllowPrivateTargetsForTest(allow bool) DispatcherOption {
	return func(d *Dispatcher) {
		d.AllowPrivateTargetsForTest = allow
	}
}

// Dispatcher delivers HMAC-SHA256 signed outbound webhooks with SSRF protection,
// bounded retries on 5xx/network errors, and persistent delivery logging.
type Dispatcher struct {
	// AllowPrivateTargetsForTest allows deliveries to loopback, RFC1918 private,
	// and link-local destinations strictly for unit/integration tests.
	AllowPrivateTargetsForTest bool

	store            domain.WebhookStore
	httpClient       *http.Client
	customHTTPClient *http.Client
	maxAttempts      int
	retryBackoff     time.Duration
	maxResponseBytes int64
	clock            func() time.Time
}

// NewDispatcher creates a Dispatcher backed by store and an SSRF-hardened http.Client.
func NewDispatcher(store domain.WebhookStore, opts ...DispatcherOption) *Dispatcher {
	d := &Dispatcher{
		store:            store,
		maxAttempts:      defaultWebhookMaxAttempts,
		retryBackoff:     defaultWebhookRetryBackoff,
		maxResponseBytes: defaultMaxResponseBodySize,
		clock:            func() time.Time { return time.Now().UTC() },
	}
	dialer := &net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           d.ssrfSafeDialContext(dialer),
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	d.httpClient = &http.Client{
		Timeout:   defaultWebhookTimeout,
		Transport: transport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(d)
		}
	}
	return d
}

// Dispatch finds all active webhooks for repoID subscribed to eventType (or "*"),
// delivers signed JSON payloads with retries, and persists each domain.WebhookDelivery.
func (d *Dispatcher) Dispatch(ctx context.Context, repoID, eventType string, payload any) ([]domain.WebhookDelivery, error) {
	if d == nil || d.store == nil {
		return nil, fmt.Errorf("%w: webhook store is required", domain.ErrInvalidInput)
	}
	repoID = strings.TrimSpace(repoID)
	eventType = strings.TrimSpace(eventType)
	if repoID == "" || eventType == "" {
		return nil, fmt.Errorf("%w: repo_id and event_type are required", domain.ErrInvalidInput)
	}

	rawBody, err := marshalWebhookPayload(payload)
	if err != nil {
		return nil, err
	}

	webhooks, err := d.store.ListOutboundWebhooksByRepo(ctx, repoID, true)
	if err != nil {
		return nil, err
	}

	var (
		deliveries []domain.WebhookDelivery
		errs       []error
	)
	for _, wh := range webhooks {
		if !wh.IsActive || !webhookMatchesEvent(wh.Events, eventType) {
			continue
		}
		del, delErr := d.deliverToWebhook(ctx, wh, eventType, rawBody)
		if del != nil {
			deliveries = append(deliveries, *del)
		}
		if delErr != nil {
			errs = append(errs, delErr)
		}
	}
	return deliveries, errors.Join(errs...)
}

// Redeliver replays a previously recorded webhook delivery as a new delivery attempt
// with a fresh UUIDv7 delivery ID, timestamp, and HMAC signature.
func (d *Dispatcher) Redeliver(ctx context.Context, deliveryID string) (*domain.WebhookDelivery, error) {
	if d == nil || d.store == nil {
		return nil, fmt.Errorf("%w: webhook store is required", domain.ErrInvalidInput)
	}
	deliveryID = strings.TrimSpace(deliveryID)
	if deliveryID == "" {
		return nil, fmt.Errorf("%w: delivery_id is required", domain.ErrInvalidInput)
	}

	orig, err := d.store.GetWebhookDeliveryByID(ctx, deliveryID)
	if err != nil {
		return nil, err
	}
	wh, err := d.store.GetOutboundWebhookByID(ctx, orig.WebhookID)
	if err != nil {
		return nil, err
	}
	rawBody := []byte(orig.PayloadJSON)
	if len(bytes.TrimSpace(rawBody)) == 0 {
		rawBody = []byte("{}")
	}
	return d.deliverToWebhook(ctx, *wh, orig.EventType, rawBody)
}

func (d *Dispatcher) deliverToWebhook(
	ctx context.Context,
	wh domain.OutboundWebhook,
	eventType string,
	rawBody []byte,
) (*domain.WebhookDelivery, error) {
	createdAt := domain.FormatUTC(d.clock())
	delivery := &domain.WebhookDelivery{
		DeliveryID:   domain.MustNewID(),
		WebhookID:    wh.WebhookID,
		RepoID:       wh.RepoID,
		EventType:    eventType,
		PayloadJSON:  string(rawBody),
		StatusCode:   0,
		ResponseBody: "",
		AttemptCount: 1,
		DeliveredAt:  nil,
		ErrorMessage: "",
		CreatedAt:    createdAt,
	}

	if err := d.store.CreateWebhookDelivery(ctx, delivery); err != nil {
		return nil, err
	}

	// Validate URL & SSRF rules before attempting any HTTP request.
	if err := d.validateTargetURL(ctx, wh.URL); err != nil {
		delivery.AttemptCount = 1
		delivery.ErrorMessage = err.Error()
		_ = d.store.UpdateWebhookDelivery(ctx, delivery)
		return delivery, err
	}

	client := d.httpClient
	if d.customHTTPClient != nil {
		client = d.customHTTPClient
	}
	maxAttempts := d.maxAttempts
	if maxAttempts < 1 {
		maxAttempts = defaultWebhookMaxAttempts
	}

	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		delivery.AttemptCount = attempt

		now := d.clock().UTC()
		rfc3339TS := now.Format(time.RFC3339)
		unixTS := strconv.FormatInt(now.Unix(), 10)

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, wh.URL, bytes.NewReader(rawBody))
		if err != nil {
			lastErr = fmt.Errorf("events: build webhook request: %w", err)
			delivery.StatusCode = 0
			delivery.ResponseBody = ""
			delivery.ErrorMessage = lastErr.Error()
			break
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "Verset-Webhooks/1.0")
		req.Header.Set("X-Verset-Event", eventType)
		req.Header.Set("X-Verset-Delivery", delivery.DeliveryID)
		req.Header.Set("X-Verset-Timestamp", rfc3339TS)
		req.Header.Set("X-Verset-Timestamp-Unix", unixTS)
		if wh.Secret != "" {
			req.Header.Set("X-Verset-Signature-256", SignWebhookPayload(wh.Secret, unixTS, rawBody))
		}

		resp, doErr := client.Do(req)
		if doErr != nil {
			delivery.StatusCode = 0
			delivery.ResponseBody = ""
			delivery.ErrorMessage = doErr.Error()
			lastErr = doErr
			if errors.Is(doErr, ErrSSRFBlocked) || ctx.Err() != nil {
				break
			}
			if attempt < maxAttempts {
				if err := sleepWithContext(ctx, d.backoffForAttempt(attempt)); err != nil {
					lastErr = err
					delivery.ErrorMessage = err.Error()
					break
				}
				continue
			}
			break
		}

		respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, d.maxResponseBytes))
		_ = resp.Body.Close()

		delivery.StatusCode = resp.StatusCode
		delivery.ResponseBody = string(respBytes)

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			deliveredAt := domain.FormatUTC(d.clock())
			delivery.DeliveredAt = &deliveredAt
			delivery.ErrorMessage = ""
			lastErr = nil
			break
		}

		lastErr = fmt.Errorf("events: webhook %s returned HTTP %d", wh.WebhookID, resp.StatusCode)
		delivery.ErrorMessage = lastErr.Error()

		// Retry strictly on 5xx server errors; do not retry 3xx/4xx client errors.
		if resp.StatusCode >= 500 && resp.StatusCode <= 599 && attempt < maxAttempts {
			if err := sleepWithContext(ctx, d.backoffForAttempt(attempt)); err != nil {
				lastErr = err
				delivery.ErrorMessage = err.Error()
				break
			}
			continue
		}
		break
	}

	if updateErr := d.store.UpdateWebhookDelivery(ctx, delivery); updateErr != nil && lastErr == nil {
		return delivery, updateErr
	}
	return delivery, lastErr
}

func (d *Dispatcher) backoffForAttempt(attempt int) time.Duration {
	if d.retryBackoff <= 0 {
		return 0
	}
	shift := attempt - 1
	if shift < 0 {
		shift = 0
	}
	if shift > 4 {
		shift = 4
	}
	return d.retryBackoff * time.Duration(1<<shift)
}

func (d *Dispatcher) ssrfSafeDialContext(dialer *net.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("events: invalid dial address %q: %w", addr, err)
		}
		if d.AllowPrivateTargetsForTest {
			return dialer.DialContext(ctx, network, addr)
		}

		if ip, parseErr := netip.ParseAddr(host); parseErr == nil {
			if isBlockedSSRFAddr(ip) {
				return nil, fmt.Errorf("%w: destination IP %s is not permitted", ErrSSRFBlocked, ip.String())
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		}

		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("events: host %q resolved to no addresses", host)
		}
		for _, ip := range ips {
			if isBlockedSSRFAddr(ip) {
				return nil, fmt.Errorf("%w: host %q resolved to blocked IP %s", ErrSSRFBlocked, host, ip.String())
			}
		}

		var dialErr error
		for _, ip := range ips {
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return conn, nil
			}
			dialErr = err
		}
		return nil, dialErr
	}
}

func (d *Dispatcher) validateTargetURL(ctx context.Context, rawURL string) error {
	return ValidateWebhookURL(ctx, rawURL, d.AllowPrivateTargetsForTest)
}

// ValidateWebhookURL validates that rawURL is an http/https webhook URL and, unless
// allowPrivate is true, rejects loopback, RFC1918 private, link-local, multicast,
// CGNAT, and metadata targets.
func ValidateWebhookURL(ctx context.Context, rawURL string, allowPrivate bool) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return fmt.Errorf("%w: webhook URL is required", domain.ErrInvalidInput)
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%w: invalid webhook URL %q", domain.ErrInvalidInput, rawURL)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("%w: webhook URL scheme %q must be http or https", domain.ErrInvalidInput, u.Scheme)
	}

	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return fmt.Errorf("%w: webhook URL missing host", domain.ErrInvalidInput)
	}
	if allowPrivate {
		return nil
	}

	lowerHost := strings.ToLower(strings.TrimSuffix(host, "."))
	if lowerHost == "localhost" ||
		strings.HasSuffix(lowerHost, ".localhost") ||
		strings.HasSuffix(lowerHost, ".local") ||
		lowerHost == "metadata.google.internal" ||
		lowerHost == "metadata" {
		return fmt.Errorf("%w: host %q is not permitted", ErrSSRFBlocked, host)
	}

	if ip, parseErr := netip.ParseAddr(host); parseErr == nil {
		if isBlockedSSRFAddr(ip) {
			return fmt.Errorf("%w: IP %s is not permitted", ErrSSRFBlocked, ip.String())
		}
		return nil
	}

	if ctx == nil {
		ctx = context.Background()
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		// Allow DialContext to report DNS failure cleanly if lookup failed temporarily,
		// unless context itself was cancelled.
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}
	for _, ip := range ips {
		if isBlockedSSRFAddr(ip) {
			return fmt.Errorf("%w: host %q resolved to blocked IP %s", ErrSSRFBlocked, host, ip.String())
		}
	}
	return nil
}

func isBlockedSSRFAddr(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.Unmap()
	if addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsUnspecified() ||
		addr.IsMulticast() ||
		addr.IsInterfaceLocalMulticast() {
		return true
	}
	if addr.Is4() && cgnatPrefix.Contains(addr) {
		return true
	}
	return false
}

// SignWebhookPayload computes the X-Verset-Signature-256 header value
// ("sha256=<hex>") using HMAC-SHA256 over "<unixTimestamp>.<rawBody>".
func SignWebhookPayload(secret, unixTimestamp string, rawBody []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(unixTimestamp))
	mac.Write([]byte{'.'})
	mac.Write(rawBody)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// VerifyWebhookSignature performs a constant-time comparison of an incoming
// X-Verset-Signature-256 header against the expected HMAC-SHA256 signature.
func VerifyWebhookSignature(secret, unixTimestamp string, rawBody []byte, headerSignature string) bool {
	expected := SignWebhookPayload(secret, unixTimestamp, rawBody)
	return hmac.Equal([]byte(strings.TrimSpace(headerSignature)), []byte(expected))
}

func webhookMatchesEvent(subscribed []string, eventType string) bool {
	return slices.Contains(subscribed, "*") || slices.Contains(subscribed, eventType)
}

func marshalWebhookPayload(payload any) ([]byte, error) {
	if payload == nil {
		return []byte("{}"), nil
	}
	switch v := payload.(type) {
	case json.RawMessage:
		if len(bytes.TrimSpace(v)) == 0 {
			return []byte("{}"), nil
		}
		if !json.Valid(v) {
			return nil, fmt.Errorf("%w: webhook payload is not valid JSON", domain.ErrInvalidInput)
		}
		return append([]byte(nil), v...), nil
	case []byte:
		if len(bytes.TrimSpace(v)) == 0 {
			return []byte("{}"), nil
		}
		if !json.Valid(v) {
			return nil, fmt.Errorf("%w: webhook payload bytes are not valid JSON", domain.ErrInvalidInput)
		}
		return append([]byte(nil), v...), nil
	default:
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("%w: marshal webhook payload: %v", domain.ErrInvalidInput, err)
		}
		return b, nil
	}
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
