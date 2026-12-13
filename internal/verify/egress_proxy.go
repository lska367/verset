package verify

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lska367/verset/internal/domain"
)

const (
	defaultEgressBindAddr    = "127.0.0.1:0"
	defaultEgressDialTimeout = 15 * time.Second
	maxRecordedDeniedTargets = 64
)

var (
	// ErrEgressDenied indicates a destination host/port is not matched by the egress allowlist.
	ErrEgressDenied = errors.New("verify: egress destination not in allowlist")
	// ErrEgressSSRFBlocked indicates a destination resolved to a loopback, private, link-local, or reserved IP.
	ErrEgressSSRFBlocked = errors.New("verify: egress destination blocked by SSRF policy")
)

var blockedEgressPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),       // RFC 1122 "this network"
	netip.MustParsePrefix("10.0.0.0/8"),      // RFC 1918 private
	netip.MustParsePrefix("100.64.0.0/10"),   // RFC 6598 CGNAT / shared
	netip.MustParsePrefix("127.0.0.0/8"),     // IPv4 loopback
	netip.MustParsePrefix("169.254.0.0/16"),  // IPv4 link-local & cloud metadata (169.254.169.254)
	netip.MustParsePrefix("172.16.0.0/12"),   // RFC 1918 private
	netip.MustParsePrefix("192.0.0.0/24"),    // RFC 6890 IETF protocol assignments
	netip.MustParsePrefix("192.168.0.0/16"),  // RFC 1918 private
	netip.MustParsePrefix("198.18.0.0/15"),   // RFC 2544 benchmarking
	netip.MustParsePrefix("224.0.0.0/4"),     // IPv4 multicast
	netip.MustParsePrefix("240.0.0.0/4"),     // RFC 1112 reserved & broadcast 255.255.255.255
	netip.MustParsePrefix("::/128"),          // IPv6 unspecified
	netip.MustParsePrefix("::1/128"),         // IPv6 loopback
	netip.MustParsePrefix("64:ff9b::/96"),    // RFC 6052 NAT64 well-known prefix
	netip.MustParsePrefix("64:ff9b:1::/48"),  // RFC 8215 NAT64 local-use prefix
	netip.MustParsePrefix("100::/64"),        // RFC 6666 discard-only
	netip.MustParsePrefix("fc00::/7"),        // RFC 4193 IPv6 unique local
	netip.MustParsePrefix("fe80::/10"),       // IPv6 link-local
	netip.MustParsePrefix("fec0::/10"),       // Deprecated IPv6 site-local
	netip.MustParsePrefix("ff00::/8"),        // IPv6 multicast
}

// EgressProxyOption configures EgressAllowlistProxy.
type EgressProxyOption func(*EgressAllowlistProxy)

// WithEgressBindAddr overrides the TCP listen address (defaults to "127.0.0.1:0").
func WithEgressBindAddr(addr string) EgressProxyOption {
	return func(p *EgressAllowlistProxy) {
		if strings.TrimSpace(addr) != "" {
			p.bindAddr = strings.TrimSpace(addr)
		}
	}
}

// WithEgressDialTimeout overrides the outbound connection timeout (defaults to 15s).
func WithEgressDialTimeout(d time.Duration) EgressProxyOption {
	return func(p *EgressAllowlistProxy) {
		if d > 0 {
			p.dialTimeout = d
		}
	}
}

// WithEgressResolver overrides DNS resolution (primarily for deterministic SSRF/allowlist tests).
func WithEgressResolver(fn func(ctx context.Context, host string) ([]net.IPAddr, error)) EgressProxyOption {
	return func(p *EgressAllowlistProxy) {
		if fn != nil {
			p.lookupIPAddr = fn
		}
	}
}

// WithEgressDialContext overrides raw TCP dialing after allowlist & SSRF checks pass.
func WithEgressDialContext(fn func(ctx context.Context, network, addr string) (net.Conn, error)) EgressProxyOption {
	return func(p *EgressAllowlistProxy) {
		if fn != nil {
			p.dialContext = fn
		}
	}
}

type egressRule struct {
	wildcard bool   // true when pattern started with "*."
	host     string // exact host when !wildcard; dot-prefixed suffix (e.g. ".example.com") when wildcard
	port     string // optional explicit port; empty restricts to HTTP(80)/HTTPS(443) only
}

func (r egressRule) matches(host, port string) bool {
	if r.port != "" {
		if port != r.port {
			return false
		}
	} else if port != "80" && port != "443" {
		return false
	}

	if r.wildcard {
		return len(host) > len(r.host) && strings.HasSuffix(host, r.host)
	}
	return host == r.host
}

// EgressAllowlistProxy is an embedded pure-Go HTTP & HTTPS CONNECT forward proxy that
// enforces strict host/port allowlisting and SSRF destination IP blocking.
type EgressAllowlistProxy struct {
	bindAddr     string
	dialTimeout  time.Duration
	rules        []egressRule
	lookupIPAddr func(ctx context.Context, host string) ([]net.IPAddr, error)
	dialContext  func(ctx context.Context, network, addr string) (net.Conn, error)

	transport *http.Transport

	mu            sync.Mutex
	listener      net.Listener
	server        *http.Server
	addr          string
	closed        bool
	activeConns   map[net.Conn]struct{}
	deniedTargets []string

	allowedCount atomic.Int64
	deniedCount  atomic.Int64
}

// NewEgressAllowlistProxy validates allowlist entries and constructs an embedded forward proxy.
// At least one valid allowlist rule is required; empty allowlists are rejected fail-closed.
func NewEgressAllowlistProxy(allowlist []string, opts ...EgressProxyOption) (*EgressAllowlistProxy, error) {
	rules, err := parseEgressAllowlist(allowlist)
	if err != nil {
		return nil, err
	}
	if len(rules) == 0 {
		return nil, fmt.Errorf("%w: egress allowlist must contain at least one valid host rule", domain.ErrInvalidInput)
	}

	p := &EgressAllowlistProxy{
		bindAddr:    defaultEgressBindAddr,
		dialTimeout: defaultEgressDialTimeout,
		rules:       rules,
		activeConns: make(map[net.Conn]struct{}),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	if p.lookupIPAddr == nil {
		p.lookupIPAddr = func(ctx context.Context, host string) ([]net.IPAddr, error) {
			return net.DefaultResolver.LookupIPAddr(ctx, host)
		}
	}
	if p.dialContext == nil {
		dialer := &net.Dialer{
			Timeout:   p.dialTimeout,
			KeepAlive: 30 * time.Second,
		}
		p.dialContext = dialer.DialContext
	}

	p.transport = &http.Transport{
		Proxy:                 nil, // Never chain into ambient environment proxy variables.
		DialContext:           p.transportDialContext,
		ForceAttemptHTTP2:     false,
		MaxIdleConns:          32,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
	return p, nil
}

// Start binds the listener and starts serving proxy requests in the background.
func (p *EgressAllowlistProxy) Start() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return errors.New("verify: egress proxy already closed")
	}
	if p.listener != nil {
		p.mu.Unlock()
		return nil
	}
	ln, err := net.Listen("tcp", p.bindAddr)
	if err != nil {
		p.mu.Unlock()
		return fmt.Errorf("verify: listen egress allowlist proxy on %q: %w", p.bindAddr, err)
	}
	srv := &http.Server{
		Handler:           p,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	p.listener = ln
	p.server = srv
	p.addr = ln.Addr().String()
	p.mu.Unlock()

	go func() {
		_ = srv.Serve(ln)
	}()
	return nil
}

// Addr returns the bound "host:port" address after Start, or empty if not started.
func (p *EgressAllowlistProxy) Addr() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.addr
}

// ProxyURL returns the "http://host:port" URL after Start, or empty if not started.
func (p *EgressAllowlistProxy) ProxyURL() string {
	addr := p.Addr()
	if addr == "" {
		return ""
	}
	return "http://" + addr
}

// Close shuts down the proxy server, closes the listener, and terminates active tunnels.
func (p *EgressAllowlistProxy) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return p.Shutdown(ctx)
}

// Shutdown gracefully stops the proxy server and terminates any active CONNECT tunnels.
func (p *EgressAllowlistProxy) Shutdown(ctx context.Context) error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	srv := p.server
	ln := p.listener
	conns := make([]net.Conn, 0, len(p.activeConns))
	for c := range p.activeConns {
		conns = append(conns, c)
	}
	p.activeConns = make(map[net.Conn]struct{})
	p.mu.Unlock()

	for _, c := range conns {
		_ = c.Close()
	}
	if p.transport != nil {
		p.transport.CloseIdleConnections()
	}
	var err error
	if srv != nil {
		err = srv.Shutdown(ctx)
		_ = srv.Close()
	} else if ln != nil {
		err = ln.Close()
	}
	return err
}

// AllowedCount returns the number of proxy requests/tunnels permitted by allowlist and SSRF checks.
func (p *EgressAllowlistProxy) AllowedCount() int64 {
	return p.allowedCount.Load()
}

// DeniedCount returns the number of proxy requests/tunnels rejected by allowlist or SSRF checks.
func (p *EgressAllowlistProxy) DeniedCount() int64 {
	return p.deniedCount.Load()
}

// DeniedTargets returns a bounded snapshot of recently denied targets with reasons.
func (p *EgressAllowlistProxy) DeniedTargets() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.deniedTargets...)
}

// IsAllowed reports whether (host, port) matches at least one configured allowlist rule.
// Rules without an explicit ":port" only match standard HTTP(80) and HTTPS(443) ports.
func (p *EgressAllowlistProxy) IsAllowed(host, port string) bool {
	normHost := normalizeHost(host)
	normPort := strings.TrimSpace(port)
	if normHost == "" || !isValidPortString(normPort) {
		return false
	}
	for _, r := range p.rules {
		if r.matches(normHost, normPort) {
			return true
		}
	}
	return false
}

// IsBlockedEgressIP reports whether ip falls into loopback, RFC1918 private, link-local /
// cloud metadata, multicast, unspecified, CGNAT, NAT64, or reserved address ranges.
func IsBlockedEgressIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	return isBlockedEgressAddr(addr)
}

func isBlockedEgressAddr(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	// Always unmap IPv4-mapped IPv6 (e.g. ::ffff:127.0.0.1 or ::ffff:169.254.169.254).
	addr = addr.Unmap()
	if addr.IsUnspecified() ||
		addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsInterfaceLocalMulticast() {
		return true
	}
	for _, pfx := range blockedEgressPrefixes {
		if pfx.Contains(addr) {
			return true
		}
	}
	return false
}

// ServeHTTP handles both HTTPS CONNECT tunneling and plain HTTP forward proxy requests.
func (p *EgressAllowlistProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		p.handleConnect(w, r)
		return
	}
	p.handleHTTPForward(w, r)
}

func (p *EgressAllowlistProxy) handleConnect(w http.ResponseWriter, r *http.Request) {
	target := strings.TrimSpace(r.Host)
	if target == "" {
		target = strings.TrimSpace(r.URL.Host)
	}
	host, port, err := net.SplitHostPort(target)
	if err != nil || strings.TrimSpace(host) == "" || !isValidPortString(port) {
		http.Error(w, "invalid CONNECT target host:port", http.StatusBadRequest)
		return
	}
	if !p.IsAllowed(host, port) {
		p.recordDenied(net.JoinHostPort(normalizeHost(host), port), "not_in_allowlist")
		w.Header().Set("X-Verset-Egress", "denied")
		http.Error(w, ErrEgressDenied.Error(), http.StatusForbidden)
		return
	}

	dialCtx, cancel := context.WithTimeout(r.Context(), p.dialTimeout)
	defer cancel()
	upstream, err := p.dialVerified(dialCtx, "tcp", host, port)
	if err != nil {
		if errors.Is(err, ErrEgressSSRFBlocked) {
			p.recordDenied(net.JoinHostPort(normalizeHost(host), port), "ssrf_blocked")
			w.Header().Set("X-Verset-Egress", "ssrf-blocked")
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		http.Error(w, fmt.Sprintf("proxy connect failed: %v", err), http.StatusBadGateway)
		return
	}

	hj, ok := w.(http.Hijacker)
	if !ok {
		_ = upstream.Close()
		http.Error(w, "proxy hijacking unsupported", http.StatusInternalServerError)
		return
	}
	clientConn, clientBuf, err := hj.Hijack()
	if err != nil {
		_ = upstream.Close()
		return
	}

	p.allowedCount.Add(1)
	p.trackConn(clientConn)
	p.trackConn(upstream)
	defer func() {
		p.untrackConn(clientConn)
		p.untrackConn(upstream)
		_ = clientConn.Close()
		_ = upstream.Close()
	}()

	if _, err := io.WriteString(clientConn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}

	// Copy any buffered bytes already read by net/http before piping the raw stream.
	var clientReader io.Reader = clientConn
	if clientBuf != nil {
		if n := clientBuf.Reader.Buffered(); n > 0 {
			clientReader = io.MultiReader(io.LimitReader(clientBuf.Reader, int64(n)), clientConn)
		}
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(upstream, clientReader)
		closeWrite(upstream)
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(clientConn, upstream)
		closeWrite(clientConn)
	}()
	wg.Wait()
}

func (p *EgressAllowlistProxy) handleHTTPForward(w http.ResponseWriter, r *http.Request) {
	if r.URL == nil || r.URL.Host == "" {
		http.Error(w, "absolute proxy URL required", http.StatusBadRequest)
		return
	}
	scheme := strings.ToLower(strings.TrimSpace(r.URL.Scheme))
	if scheme != "http" && scheme != "https" {
		p.recordDenied(r.URL.String(), "unsupported_scheme")
		w.Header().Set("X-Verset-Egress", "denied")
		http.Error(w, ErrEgressDenied.Error(), http.StatusForbidden)
		return
	}

	host, port := splitHostAndDefaultPort(r.URL.Host, scheme)
	if host == "" || !isValidPortString(port) {
		http.Error(w, "invalid target host or port", http.StatusBadRequest)
		return
	}
	if !p.IsAllowed(host, port) {
		p.recordDenied(net.JoinHostPort(normalizeHost(host), port), "not_in_allowlist")
		w.Header().Set("X-Verset-Egress", "denied")
		http.Error(w, ErrEgressDenied.Error(), http.StatusForbidden)
		return
	}

	outReq := r.Clone(r.Context())
	outReq.RequestURI = ""
	outReq.URL.Scheme = scheme
	outReq.URL.Host = r.URL.Host
	outReq.Host = r.URL.Host
	stripHopByHopHeaders(outReq.Header)

	// Use Transport.RoundTrip directly (NOT http.Client.Do) so 3xx redirects are returned
	// to the sandboxed client rather than silently followed across allowlist boundaries.
	resp, err := p.transport.RoundTrip(outReq)
	if err != nil {
		if errors.Is(err, ErrEgressSSRFBlocked) {
			p.recordDenied(net.JoinHostPort(normalizeHost(host), port), "ssrf_blocked")
			w.Header().Set("X-Verset-Egress", "ssrf-blocked")
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		if errors.Is(err, ErrEgressDenied) {
			p.recordDenied(net.JoinHostPort(normalizeHost(host), port), "not_in_allowlist")
			w.Header().Set("X-Verset-Egress", "denied")
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		http.Error(w, fmt.Sprintf("proxy upstream failed: %v", err), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	p.allowedCount.Add(1)
	stripHopByHopHeaders(resp.Header)
	copyHeaders(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func (p *EgressAllowlistProxy) transportDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid address %q", ErrEgressDenied, addr)
	}
	if !p.IsAllowed(host, port) {
		return nil, fmt.Errorf("%w: %s:%s", ErrEgressDenied, host, port)
	}
	return p.dialVerified(ctx, network, host, port)
}

// ResolveAndVerifyDestination resolves host once and verifies EVERY resolved IP passes
// SSRF validation, returning the verified IP slice to dial directly (preventing DNS rebinding).
func (p *EgressAllowlistProxy) ResolveAndVerifyDestination(ctx context.Context, host string) ([]net.IP, error) {
	normHost := normalizeHost(host)
	if normHost == "" {
		return nil, fmt.Errorf("%w: empty destination host", ErrEgressSSRFBlocked)
	}

	// Direct IP literal check.
	if addr, err := netip.ParseAddr(normHost); err == nil {
		if isBlockedEgressAddr(addr) {
			return nil, fmt.Errorf("%w: destination IP %s is not permitted", ErrEgressSSRFBlocked, addr.Unmap().String())
		}
		unmapped := addr.Unmap()
		return []net.IP{net.IP(unmapped.AsSlice())}, nil
	}

	resolved, err := p.lookupIPAddr(ctx, normHost)
	if err != nil {
		return nil, fmt.Errorf("verify: resolve egress host %q: %w", normHost, err)
	}
	if len(resolved) == 0 {
		return nil, fmt.Errorf("%w: destination host %q resolved to zero addresses", ErrEgressSSRFBlocked, normHost)
	}

	verified := make([]net.IP, 0, len(resolved))
	for _, r := range resolved {
		if IsBlockedEgressIP(r.IP) {
			return nil, fmt.Errorf("%w: host %q resolved to blocked address %s", ErrEgressSSRFBlocked, normHost, r.IP.String())
		}
		verified = append(verified, r.IP)
	}
	return verified, nil
}

func (p *EgressAllowlistProxy) dialVerified(ctx context.Context, network, host, port string) (net.Conn, error) {
	ips, err := p.ResolveAndVerifyDestination(ctx, host)
	if err != nil {
		return nil, err
	}
	var lastErr error
	for _, ip := range ips {
		conn, dErr := p.dialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if dErr == nil {
			return conn, nil
		}
		lastErr = dErr
	}
	return nil, lastErr
}

func (p *EgressAllowlistProxy) recordDenied(target, reason string) {
	p.deniedCount.Add(1)
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.deniedTargets) < maxRecordedDeniedTargets {
		p.deniedTargets = append(p.deniedTargets, target+" ("+reason+")")
	}
}

func (p *EgressAllowlistProxy) trackConn(c net.Conn) {
	p.mu.Lock()
	if !p.closed {
		p.activeConns[c] = struct{}{}
	}
	p.mu.Unlock()
}

func (p *EgressAllowlistProxy) untrackConn(c net.Conn) {
	p.mu.Lock()
	delete(p.activeConns, c)
	p.mu.Unlock()
}

func sanitizeAllowlist(raw []string) []string {
	var out []string
	for _, entry := range raw {
		trimmed := strings.TrimSpace(entry)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func parseEgressAllowlist(entries []string) ([]egressRule, error) {
	var rules []egressRule
	for _, raw := range entries {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}
		rule, err := parseEgressRule(entry)
		if err != nil {
			return nil, err
		}
		rules = append(rules, rule)
	}
	return rules, nil
}

func parseEgressRule(raw string) (egressRule, error) {
	entry := strings.ToLower(strings.TrimSpace(raw))
	if entry == "" {
		return egressRule{}, fmt.Errorf("%w: empty egress allowlist rule", domain.ErrInvalidInput)
	}
	if strings.ContainsAny(entry, " \t\r\n/?#@\\") {
		return egressRule{}, fmt.Errorf("%w: invalid characters in egress allowlist rule %q", domain.ErrInvalidInput, raw)
	}

	var hostPart, portPart string
	if h, p, err := net.SplitHostPort(entry); err == nil {
		hostPart = h
		portPart = p
		if !isValidPortString(portPart) {
			return egressRule{}, fmt.Errorf("%w: invalid port in egress allowlist rule %q", domain.ErrInvalidInput, raw)
		}
	} else {
		// Reject unbracketed colons (malformed host:port) unless it is a valid bare IPv6 literal.
		if strings.Contains(entry, ":") {
			unbracketed := strings.TrimSuffix(strings.TrimPrefix(entry, "["), "]")
			if _, parseErr := netip.ParseAddr(unbracketed); parseErr != nil {
				return egressRule{}, fmt.Errorf("%w: invalid host:port in egress allowlist rule %q", domain.ErrInvalidInput, raw)
			}
			hostPart = unbracketed
		} else {
			hostPart = entry
		}
	}

	hostPart = normalizeHost(hostPart)
	if hostPart == "" || hostPart == "*" || hostPart == "*." {
		return egressRule{}, fmt.Errorf("%w: wildcard-all egress rule %q is forbidden", domain.ErrInvalidInput, raw)
	}

	if strings.HasPrefix(hostPart, "*.") {
		rest := hostPart[2:]
		if rest == "" || strings.Contains(rest, "*") || !isValidHostnamePattern(rest) {
			return egressRule{}, fmt.Errorf("%w: invalid wildcard egress rule %q", domain.ErrInvalidInput, raw)
		}
		return egressRule{
			wildcard: true,
			host:     "." + rest,
			port:     portPart,
		}, nil
	}

	if strings.Contains(hostPart, "*") {
		return egressRule{}, fmt.Errorf("%w: partial wildcard egress rule %q is unsupported; use exact host or *.domain", domain.ErrInvalidInput, raw)
	}
	if _, ipErr := netip.ParseAddr(hostPart); ipErr != nil && !isValidHostnamePattern(hostPart) {
		return egressRule{}, fmt.Errorf("%w: invalid egress hostname %q", domain.ErrInvalidInput, raw)
	}
	return egressRule{
		wildcard: false,
		host:     hostPart,
		port:     portPart,
	}, nil
}

func normalizeHost(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		h = h[1 : len(h)-1]
	}
	h = strings.TrimSuffix(h, ".")
	return h
}

func isValidHostnamePattern(host string) bool {
	if len(host) == 0 || len(host) > 253 {
		return false
	}
	labels := strings.Split(host, ".")
	for _, lbl := range labels {
		if len(lbl) == 0 || len(lbl) > 63 {
			return false
		}
		if lbl[0] == '-' || lbl[len(lbl)-1] == '-' {
			return false
		}
		for i := 0; i < len(lbl); i++ {
			c := lbl[i]
			if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
				return false
			}
		}
	}
	return true
}

func isValidPortString(port string) bool {
	n, err := strconv.Atoi(strings.TrimSpace(port))
	return err == nil && n >= 1 && n <= 65535
}

func splitHostAndDefaultPort(hostport, scheme string) (string, string) {
	if h, p, err := net.SplitHostPort(hostport); err == nil {
		return h, p
	}
	defPort := "80"
	if scheme == "https" {
		defPort = "443"
	}
	return normalizeHost(hostport), defPort
}

var hopByHopHeaders = []string{
	"Connection",
	"Keep-Alive",
	"Proxy-Authenticate",
	"Proxy-Authorization",
	"Proxy-Connection",
	"Te",
	"Trailers",
	"Transfer-Encoding",
	"Upgrade",
}

func stripHopByHopHeaders(h http.Header) {
	for _, connVal := range h.Values("Connection") {
		for _, field := range strings.Split(connVal, ",") {
			if f := strings.TrimSpace(field); f != "" {
				h.Del(f)
			}
		}
	}
	for _, hdr := range hopByHopHeaders {
		h.Del(hdr)
	}
}

func copyHeaders(dst, src http.Header) {
	for k, vals := range src {
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
}

func closeWrite(c net.Conn) {
	type halfCloser interface {
		CloseWrite() error
	}
	if hc, ok := c.(halfCloser); ok {
		_ = hc.CloseWrite()
	}
}
