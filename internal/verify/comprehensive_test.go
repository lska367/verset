package verify_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/verify"
)

func TestEgressAllowlistProxy_RuleMatchingAndValidation(t *testing.T) {
	// Reject empty and wildcard-all / malformed rules fail-closed.
	for _, bad := range [][]string{
		nil,
		{},
		{"   "},
		{"*"},
		{"*."},
		{"foo*bar.com"},
		{"https://proxy.golang.org"},
		{"proxy.golang.org:99999"},
		{"proxy.golang.org:0"},
		{"proxy.golang.org:notaport"},
	} {
		if _, err := verify.NewEgressAllowlistProxy(bad); err == nil {
			t.Fatalf("expected error for invalid allowlist %v", bad)
		}
	}

	proxy, err := verify.NewEgressAllowlistProxy([]string{
		"proxy.golang.org",
		"*.example.com",
		"registry.internal.test:8443",
		"*.cdn.test:8080",
	})
	if err != nil {
		t.Fatalf("NewEgressAllowlistProxy: %v", err)
	}

	cases := []struct {
		host string
		port string
		want bool
	}{
		{"proxy.golang.org", "443", true},
		{"proxy.golang.org", "80", true},
		{"PROXY.GOLANG.ORG.", "443", true},
		{"proxy.golang.org", "8080", false}, // non-HTTP/HTTPS port rejected unless explicitly listed
		{"proxy.golang.org", "22", false},
		{"sub.proxy.golang.org", "443", false},
		{"api.example.com", "443", true},
		{"a.b.example.com", "80", true},
		{"example.com", "443", false},     // wildcard *.example.com does not match apex
		{"notexample.com", "443", false},  // suffix spoof rejected
		{"api.example.com", "8443", false},
		{"registry.internal.test", "8443", true},
		{"registry.internal.test", "443", false}, // explicit port rule only matches 8443
		{"us.cdn.test", "8080", true},
		{"us.cdn.test", "443", false},
		{"evil.com", "443", false},
	}
	for _, tc := range cases {
		if got := proxy.IsAllowed(tc.host, tc.port); got != tc.want {
			t.Errorf("IsAllowed(%q, %q) = %v, want %v", tc.host, tc.port, got, tc.want)
		}
	}
}

func TestEgressAllowlistProxy_SSRFBlocking(t *testing.T) {
	blockedIPs := []string{
		"127.0.0.1",
		"127.255.255.254",
		"::1",
		"::ffff:127.0.0.1",
		"10.0.0.1",
		"172.16.0.1",
		"172.31.255.254",
		"192.168.1.10",
		"169.254.169.254",
		"::ffff:169.254.169.254",
		"fe80::1",
		"fc00::1",
		"fd12:3456:789a::1",
		"0.0.0.0",
		"0.1.2.3",
		"::",
		"100.64.0.1",
		"224.0.0.1",
		"255.255.255.255",
		"64:ff9b::10.0.0.1",
	}
	for _, raw := range blockedIPs {
		ip := net.ParseIP(raw)
		if ip == nil {
			t.Fatalf("failed to parse test IP %q", raw)
		}
		if !verify.IsBlockedEgressIP(ip) {
			t.Errorf("expected IsBlockedEgressIP(%q) = true, got false", raw)
		}
	}

	allowedIPs := []string{
		"93.184.216.34",
		"1.1.1.1",
		"8.8.8.8",
		"2606:2800:220:1:248:1893:25c8:1946",
	}
	for _, raw := range allowedIPs {
		ip := net.ParseIP(raw)
		if verify.IsBlockedEgressIP(ip) {
			t.Errorf("expected IsBlockedEgressIP(%q) = false, got true", raw)
		}
	}

	// Dual-record DNS response containing both a public IP and cloud metadata IP MUST be blocked.
	proxy, err := verify.NewEgressAllowlistProxy(
		[]string{"rebind.example.com"},
		verify.WithEgressResolver(func(_ context.Context, _ string) ([]net.IPAddr, error) {
			return []net.IPAddr{
				{IP: net.ParseIP("93.184.216.34")},
				{IP: net.ParseIP("169.254.169.254")},
			}, nil
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := proxy.ResolveAndVerifyDestination(context.Background(), "rebind.example.com"); !errors.Is(err, verify.ErrEgressSSRFBlocked) {
		t.Fatalf("expected ErrEgressSSRFBlocked for dual-record DNS response, got %v", err)
	}
}

func TestEgressAllowlistProxy_HTTPForwardAndHTTPSConnect(t *testing.T) {
	httpUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Upstream", "http-ok")
		_, _ = io.WriteString(w, "hello-http:"+r.URL.Path)
	}))
	defer httpUpstream.Close()

	tlsUpstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Upstream", "https-ok")
		_, _ = io.WriteString(w, "hello-https:"+r.URL.Path)
	}))
	defer tlsUpstream.Close()

	httpUpstreamAddr := httpUpstream.Listener.Addr().String()
	tlsUpstreamAddr := tlsUpstream.Listener.Addr().String()

	proxy, err := verify.NewEgressAllowlistProxy(
		[]string{"allowed.example.com", "*.trusted.example.com", "metadata.example.com"},
		verify.WithEgressResolver(func(_ context.Context, host string) ([]net.IPAddr, error) {
			switch host {
			case "allowed.example.com", "pkg.trusted.example.com":
				return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
			case "metadata.example.com":
				return []net.IPAddr{{IP: net.ParseIP("169.254.169.254")}}, nil
			default:
				return nil, fmt.Errorf("unexpected lookup %q", host)
			}
		}),
		verify.WithEgressDialContext(func(ctx context.Context, network, addr string) (net.Conn, error) {
			// Verify proxy dials the resolved verified IP directly, never the raw hostname.
			host, port, sErr := net.SplitHostPort(addr)
			if sErr != nil || host != "93.184.216.34" {
				return nil, fmt.Errorf("expected verified public IP dial, got %q", addr)
			}
			var d net.Dialer
			if port == "443" {
				return d.DialContext(ctx, network, tlsUpstreamAddr)
			}
			return d.DialContext(ctx, network, httpUpstreamAddr)
		}),
	)
	if err != nil {
		t.Fatalf("NewEgressAllowlistProxy: %v", err)
	}
	if err := proxy.Start(); err != nil {
		t.Fatalf("proxy.Start: %v", err)
	}
	defer func() { _ = proxy.Close() }()

	proxyURL, err := url.Parse(proxy.ProxyURL())
	if err != nil {
		t.Fatal(err)
	}

	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			Proxy: http.ProxyURL(proxyURL),
			TLSClientConfig: &tls.Config{
				InsecureSkipVerify: true, // local httptest self-signed cert
			},
		},
	}

	// 1. Allowed plain HTTP GET passes through proxy.
	resp, err := client.Get("http://allowed.example.com/v1/mod")
	if err != nil {
		t.Fatalf("allowed HTTP GET failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "hello-http:/v1/mod" {
		t.Fatalf("unexpected HTTP response: status=%d body=%q", resp.StatusCode, string(body))
	}

	// 2. Allowed wildcard HTTPS CONNECT tunnel succeeds end-to-end.
	respTLS, err := client.Get("https://pkg.trusted.example.com/secure")
	if err != nil {
		t.Fatalf("allowed HTTPS CONNECT failed: %v", err)
	}
	tlsBody, _ := io.ReadAll(respTLS.Body)
	_ = respTLS.Body.Close()
	if respTLS.StatusCode != http.StatusOK || string(tlsBody) != "hello-https:/secure" {
		t.Fatalf("unexpected HTTPS response: status=%d body=%q", respTLS.StatusCode, string(tlsBody))
	}

	// 3. Disallowed host via plain HTTP -> 403 Forbidden.
	respDenied, err := client.Get("http://evil.example.org/exfil")
	if err != nil {
		t.Fatalf("denied HTTP request error: %v", err)
	}
	_ = respDenied.Body.Close()
	if respDenied.StatusCode != http.StatusForbidden || respDenied.Header.Get("X-Verset-Egress") != "denied" {
		t.Fatalf("expected 403 denied, got status=%d header=%q", respDenied.StatusCode, respDenied.Header.Get("X-Verset-Egress"))
	}

	// 4. Disallowed port on allowed host -> 403 Forbidden.
	respBadPort, err := client.Get("http://allowed.example.com:8080/internal")
	if err != nil {
		t.Fatalf("disallowed port HTTP error: %v", err)
	}
	_ = respBadPort.Body.Close()
	if respBadPort.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for disallowed port, got %d", respBadPort.StatusCode)
	}

	// 5. Allowlisted hostname resolving to cloud metadata 169.254.169.254 -> 403 SSRF blocked!
	respSSRF, err := client.Get("http://metadata.example.com/latest/meta-data/")
	if err != nil {
		t.Fatalf("SSRF HTTP request error: %v", err)
	}
	_ = respSSRF.Body.Close()
	if respSSRF.StatusCode != http.StatusForbidden || respSSRF.Header.Get("X-Verset-Egress") != "ssrf-blocked" {
		t.Fatalf("expected 403 ssrf-blocked, got status=%d header=%q", respSSRF.StatusCode, respSSRF.Header.Get("X-Verset-Egress"))
	}

	// 6. Disallowed host via HTTPS CONNECT -> fails cleanly.
	if _, err := client.Get("https://evil.example.org/secret"); err == nil {
		t.Fatalf("expected HTTPS CONNECT to disallowed host to fail")
	}
	// 7. SSRF host via HTTPS CONNECT -> fails cleanly.
	if _, err := client.Get("https://metadata.example.com/secret"); err == nil {
		t.Fatalf("expected HTTPS CONNECT to SSRF host to fail")
	}

	if proxy.AllowedCount() != 2 {
		t.Fatalf("expected AllowedCount=2, got %d", proxy.AllowedCount())
	}
	if proxy.DeniedCount() < 5 {
		t.Fatalf("expected DeniedCount>=5, got %d (%v)", proxy.DeniedCount(), proxy.DeniedTargets())
	}
}

func TestRootlessContainerProvider_AllowlistProxyAndFailClosed(t *testing.T) {
	h := newVerifyHarness(t)
	_, _, patch := h.seedChange("src/net.go", "package src\n")

	argsLog := filepath.Join(t.TempDir(), "podman_args.log")
	probeLog := filepath.Join(t.TempDir(), "proxy_probe.log")

	// Fake podman stub that records args and, if HTTP_PROXY is injected, confirms proxy is reachable during execution.
	fakePodman := filepath.Join(t.TempDir(), "fake-podman")
	script := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" > %q
for arg in "$@"; do
  case "$arg" in
    HTTP_PROXY=http://*)
      proxy_addr="${arg#HTTP_PROXY=http://}"
      echo "PROXY_SEEN=$proxy_addr" > %q
      ;;
  esac
done
exit 0
`, argsLog, probeLog)
	if err := os.WriteFile(fakePodman, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	prov := verify.NewRootlessContainerProvider(
		h.blobs,
		verify.WithContainerBinary(fakePodman),
		verify.WithContainerEngine(h.engine),
		verify.WithContainerConfig(h.cfg),
	)

	// Case 1: NetworkAllowlistProxy with EMPTY allowlist MUST fail closed with --network=none and record denied egress.
	emptySpec := verify.SandboxSpec{
		RunID:           domain.MustNewID(),
		RepoID:          h.repo.ID,
		TreeSHA:         patch.TreeSHA,
		Command:         []string{"go", "test", "./..."},
		NetworkMode:     verify.NetworkAllowlistProxy,
		EgressAllowlist: nil,
		EnvVars:         map[string]string{"HTTP_PROXY": "http://attacker:9999"},
	}
	lease1, err := prov.Prepare(h.ctx, emptySpec)
	if err != nil {
		t.Fatalf("Prepare empty allowlist: %v", err)
	}
	defer func() { _ = prov.Destroy(h.ctx, lease1) }()
	res1, err := prov.Execute(h.ctx, lease1, emptySpec)
	if err != nil {
		t.Fatalf("Execute empty allowlist: %v", err)
	}
	raw1, _ := os.ReadFile(argsLog)
	if !strings.Contains(string(raw1), "--network=none") {
		t.Fatalf("empty allowlist MUST fail closed with --network=none, got:\n%s", string(raw1))
	}
	if strings.Contains(string(raw1), "attacker:9999") {
		t.Fatalf("attacker-supplied HTTP_PROXY must be stripped, got:\n%s", string(raw1))
	}
	rcErr1, _, err := h.blobs.OpenBlob(h.ctx, res1.StderrBlobSHA256)
	if err != nil {
		t.Fatal(err)
	}
	stderr1, _ := io.ReadAll(rcErr1)
	_ = rcErr1.Close()
	if !strings.Contains(string(stderr1), "empty egress allowlist") {
		t.Fatalf("expected denied egress notice in stderr, got %q", string(stderr1))
	}

	// Case 2: Invalid allowlist / unavailable proxy MUST fail closed with an error without invoking container.
	_ = os.Remove(argsLog)
	badProxyProv := verify.NewRootlessContainerProvider(
		h.blobs,
		verify.WithContainerBinary(fakePodman),
		verify.WithContainerEngine(h.engine),
		verify.WithContainerConfig(h.cfg),
		verify.WithContainerProxyBindAddr("256.256.256.256:0"),
	)
	badSpec := verify.SandboxSpec{
		RunID:           domain.MustNewID(),
		RepoID:          h.repo.ID,
		TreeSHA:         patch.TreeSHA,
		Command:         []string{"go", "test"},
		NetworkMode:     verify.NetworkAllowlistProxy,
		EgressAllowlist: []string{"proxy.golang.org"},
	}
	lease2, err := badProxyProv.Prepare(h.ctx, badSpec)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = badProxyProv.Destroy(h.ctx, lease2) }()
	if _, err := badProxyProv.Execute(h.ctx, lease2, badSpec); err == nil {
		t.Fatalf("expected error when proxy bind fails (unavailable)")
	}
	if _, stErr := os.Stat(argsLog); stErr == nil {
		t.Fatalf("container must NOT execute when allowlist proxy fails to start")
	}

	// Case 3: Valid allowlist starts ephemeral proxy, injects HTTP_PROXY/HTTPS_PROXY/NO_PROXY, restricts network, and shuts proxy down after exit.
	validSpec := verify.SandboxSpec{
		RunID:           domain.MustNewID(),
		RepoID:          h.repo.ID,
		TreeSHA:         patch.TreeSHA,
		Command:         []string{"go", "test"},
		NetworkMode:     verify.NetworkAllowlistProxy,
		EgressAllowlist: []string{"proxy.golang.org", "*.pkg.go.dev"},
		EnvVars:         map[string]string{"HTTP_PROXY": "http://spoof:1234", "GOOD_VAR": "1"},
	}
	lease3, err := prov.Prepare(h.ctx, validSpec)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = prov.Destroy(h.ctx, lease3) }()
	if _, err := prov.Execute(h.ctx, lease3, validSpec); err != nil {
		t.Fatalf("Execute with valid allowlist failed: %v", err)
	}
	raw3, _ := os.ReadFile(argsLog)
	args3 := string(raw3)
	if strings.Contains(args3, "--network=none") {
		t.Fatalf("expected active proxy run not to pass --network=none, got:\n%s", args3)
	}
	for _, want := range []string{
		"--network=slirp4netns:allow_host_loopback=true",
		"HTTP_PROXY=http://127.0.0.1:",
		"HTTPS_PROXY=http://127.0.0.1:",
		"NO_PROXY=localhost,127.0.0.1,::1",
		"GOOD_VAR=1",
	} {
		if !strings.Contains(args3, want) {
			t.Fatalf("expected %q in container args:\n%s", want, args3)
		}
	}
	if strings.Contains(args3, "spoof:1234") {
		t.Fatalf("caller spoofed HTTP_PROXY leaked into container args:\n%s", args3)
	}
	probeBytes, err := os.ReadFile(probeLog)
	if err != nil {
		t.Fatalf("expected probe log with bound proxy address: %v", err)
	}
	proxyAddr := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(probeBytes)), "PROXY_SEEN="))
	if proxyAddr == "" {
		t.Fatalf("missing proxy addr in probe log %q", string(probeBytes))
	}
	// Proxy MUST be shut down after Execute returns.
	if conn, dErr := net.DialTimeout("tcp", proxyAddr, 200*time.Millisecond); dErr == nil {
		_ = conn.Close()
		t.Fatalf("ephemeral egress proxy at %s still listening after container exit", proxyAddr)
	}
}

func TestExternalWebhookProvider_ConfigValidationAndPersistentSecret(t *testing.T) {
	h := newVerifyHarness(t)
	_, _, patch := h.seedChange("src/wh2.go", "package src\n")

	var (
		mu      sync.Mutex
		headers http.Header
		body    []byte
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		headers = r.Header.Clone()
		body = b
		mu.Unlock()
		_, _ = io.WriteString(w, `{"external_run_url":"https://ci.example.com/builds/99"}`)
	}))
	defer srv.Close()

	// 1. Missing callbackBaseURL MUST return explicit config error (never emit callback_url: "").
	wpNoBase := verify.NewExternalWebhookProvider(
		h.blobs,
		verify.WithWebhookURL(srv.URL),
		verify.WithAllowInsecureHTTP(true),
	)
	if _, err := wpNoBase.Prepare(h.ctx, verify.SandboxSpec{
		RunID:   domain.MustNewID(),
		RepoID:  h.repo.ID,
		TreeSHA: patch.TreeSHA,
	}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput when callbackBaseURL is empty, got %v", err)
	}

	// 2. Missing webhook target URL MUST return explicit config error.
	wpNoURL := verify.NewExternalWebhookProvider(
		h.blobs,
		verify.WithCallbackBaseURL("https://verset.example.com"),
	)
	if _, err := wpNoURL.Prepare(h.ctx, verify.SandboxSpec{
		RunID:   domain.MustNewID(),
		RepoID:  h.repo.ID,
		TreeSHA: patch.TreeSHA,
	}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput when webhook URL is empty, got %v", err)
	}

	// 3. Persistent secret: verifies all headers, exact callback_url, AND token survives restart!
	const persistentSec = "persistent-webhook-secret-v1"
	wp1 := verify.NewExternalWebhookProvider(
		h.blobs,
		verify.WithWebhookURL(srv.URL),
		verify.WithCallbackBaseURL("https://verset.example.com/"),
		verify.WithWebhookSecret(persistentSec),
		verify.WithAllowInsecureHTTP(true),
	)
	if !wp1.HasPersistentSecret() {
		t.Fatalf("expected HasPersistentSecret()=true")
	}

	bundleID := domain.MustNewID()
	spec := verify.SandboxSpec{
		RunID:      bundleID,
		RepoID:     h.repo.ID,
		StackID:    patch.StackID,
		JJChangeID: patch.JJChangeID,
		RevisionID: patch.RevisionID,
		TreeSHA:    patch.TreeSHA,
		Command:    []string{"go", "test", "./..."},
	}
	lease, err := wp1.Prepare(h.ctx, spec)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	defer func() { _ = wp1.Destroy(h.ctx, lease) }()
	if _, err := wp1.Execute(h.ctx, lease, spec); err != nil {
		t.Fatalf("Execute: %v", err)
	}

	mu.Lock()
	gotEvent := headers.Get("X-Verset-Event")
	gotDelivery := headers.Get("X-Verset-Delivery")
	gotTS := headers.Get("X-Verset-Timestamp")
	gotSig := headers.Get("X-Verset-Signature-256")
	rawBody := append([]byte(nil), body...)
	mu.Unlock()

	if gotEvent != "verification.requested" || !domain.ValidateUUIDv7(gotDelivery) || gotTS == "" {
		t.Fatalf("unexpected headers: event=%q delivery=%q ts=%q", gotEvent, gotDelivery, gotTS)
	}
	wantSig := "sha256=" + verify.SignWebhookPayload([]byte(persistentSec), gotTS, rawBody)
	if gotSig != wantSig {
		t.Fatalf("signature mismatch: got %q, want %q", gotSig, wantSig)
	}

	var payload map[string]any
	if err := json.Unmarshal(rawBody, &payload); err != nil {
		t.Fatal(err)
	}
	wantCB := "https://verset.example.com/api/v1/verification-bundles/" + bundleID + "/ingest"
	if payload["callback_url"] != wantCB {
		t.Fatalf("callback_url = %v, want %q", payload["callback_url"], wantCB)
	}
	cbToken, _ := payload["callback_token"].(string)

	// Simulate process restart with a fresh ExternalWebhookProvider using the same persistent secret.
	wpRestarted := verify.NewExternalWebhookProvider(
		h.blobs,
		verify.WithWebhookURL(srv.URL),
		verify.WithCallbackBaseURL("https://verset.example.com"),
		verify.WithWebhookSecret(persistentSec),
		verify.WithAllowInsecureHTTP(true),
	)
	if !wpRestarted.VerifyCallbackToken(bundleID, cbToken) {
		t.Fatalf("expected callback token to verify across restart with persistent secret")
	}
	if err := wpRestarted.ConsumeCallbackToken(bundleID, h.repo.ID, cbToken); err != nil {
		t.Fatalf("ConsumeCallbackToken after restart: %v", err)
	}
}

func TestAttestationSigner_KeyLifecycleBundleReleaseAndTamperChecks(t *testing.T) {
	keyPath := filepath.Join(t.TempDir(), "keys", "attestation_ed25519.pem")

	signer, err := verify.LoadOrCreateAttestationSigner(keyPath)
	if err != nil {
		t.Fatalf("LoadOrCreateAttestationSigner(create): %v", err)
	}
	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatalf("stat keyPath: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected key permissions 0600, got %04o", perm)
	}
	if len(signer.KeyID()) != 32 {
		t.Fatalf("expected 32-hex-char KeyID, got %q", signer.KeyID())
	}

	// Reloading from disk MUST return the identical keypair & KeyID.
	reloaded, err := verify.LoadOrCreateAttestationSigner(keyPath)
	if err != nil {
		t.Fatalf("LoadOrCreateAttestationSigner(reload): %v", err)
	}
	if reloaded.KeyID() != signer.KeyID() || !bytes.Equal(reloaded.PublicKey(), signer.PublicKey()) {
		t.Fatalf("reloaded key mismatch: %q vs %q", reloaded.KeyID(), signer.KeyID())
	}
	pubPEM, err := reloaded.PublicKeyPEM()
	if err != nil || !strings.Contains(string(pubPEM), "BEGIN PUBLIC KEY") {
		t.Fatalf("unexpected PublicKeyPEM: err=%v pem=%q", err, string(pubPEM))
	}

	// Canonical DSSE PAE format check.
	pae := verify.DSSEPAE("application/vnd.in-toto+json", []byte("abc"))
	if string(pae) != "DSSEv1 28 application/vnd.in-toto+json 3 abc" {
		t.Fatalf("unexpected DSSEPAE: %q", string(pae))
	}

	// 1. Sign & verify VerificationBundle attestation.
	repo := &domain.Repository{
		ID:        domain.MustNewID(),
		OwnerSlug: "alice",
		Name:      "core",
	}
	exitZero := 0
	dur := int64(450)
	nowStr := domain.NowUTC()
	covDelta := 1.25
	bundle := &domain.VerificationBundle{
		ID:                domain.MustNewID(),
		RepoID:            repo.ID,
		StackID:           domain.MustNewID(),
		ChangeID:          domain.MustNewID(),
		ChangeRevisionID:  domain.MustNewID(),
		CommitSHA:         strings.Repeat("b", 40),
		TreeSHA:           strings.Repeat("a", 40),
		RunnerKind:        domain.RunnerRootlessContainer,
		Status:            domain.VerificationPassed,
		EnvironmentDigest: "docker.io/library/golang:1.26-alpine",
		NetworkPolicy:     domain.NetworkPolicyNone,
		Command:           []string{"go", "test", "./..."},
		ExitCode:          &exitZero,
		DurationMS:        &dur,
		TestsTotal:        15,
		TestsPassed:       15,
		CoverageDeltaPct:  &covDelta,
		Artifacts: []domain.VerificationArtifact{
			{Kind: "stdout_log", BlobSHA256: strings.Repeat("c", 64), SizeBytes: 128, MimeType: "text/plain"},
		},
		StartedAt:  &nowStr,
		FinishedAt: &nowStr,
		CreatedAt:  nowStr,
		UpdatedAt:  nowStr,
	}

	envJSON, err := signer.SignVerificationBundle(repo, bundle, "kmnoqrstuvwxzykmnoqrstuvwxzykmno", bundle.TreeSHA)
	if err != nil {
		t.Fatalf("SignVerificationBundle: %v", err)
	}
	stmt, err := reloaded.VerifyDSSE(envJSON)
	if err != nil {
		t.Fatalf("VerifyDSSE(bundle): %v", err)
	}
	if stmt.Type != verify.InTotoStatementTypeV1 || stmt.PredicateType != verify.SLSAProvenancePredicateV1 {
		t.Fatalf("unexpected statement types: _type=%q predicateType=%q", stmt.Type, stmt.PredicateType)
	}
	if len(stmt.Subject) != 1 || stmt.Subject[0].Digest["gitTree"] != bundle.TreeSHA || stmt.Subject[0].Digest["gitCommit"] != bundle.CommitSHA {
		t.Fatalf("unexpected statement subject: %+v", stmt.Subject)
	}

	// 2. Sign & verify immutable Release attestation with sorted assets.
	rel := &domain.Release{
		ReleaseID:       domain.MustNewID(),
		RepoID:          repo.ID,
		TagName:         "v1.2.3",
		TargetCommitish: strings.Repeat("d", 40),
		Name:            "Release v1.2.3",
		IsImmutable:     true,
		CreatedByUserID: domain.MustNewID(),
		PublishedAt:     &nowStr,
		CreatedAt:       nowStr,
		UpdatedAt:       nowStr,
	}
	assets := []domain.ReleaseAsset{
		{AssetID: "2", ReleaseID: rel.ReleaseID, RepoID: repo.ID, Name: "verset-linux-arm64.tar.gz", ContentType: "application/gzip", SizeBytes: 2048, BlobSHA256: strings.Repeat("2", 64)},
		{AssetID: "1", ReleaseID: rel.ReleaseID, RepoID: repo.ID, Name: "verset-linux-amd64.tar.gz", ContentType: "application/gzip", SizeBytes: 4096, BlobSHA256: strings.Repeat("1", 64)},
	}
	relEnvJSON, err := signer.SignRelease(repo, rel, assets)
	if err != nil {
		t.Fatalf("SignRelease: %v", err)
	}
	relStmt, err := signer.VerifyDSSE(relEnvJSON)
	if err != nil {
		t.Fatalf("VerifyDSSE(release): %v", err)
	}
	if relStmt.PredicateType != verify.VersetReleasePredicateV1 || len(relStmt.Subject) != 3 {
		t.Fatalf("unexpected release statement: predicateType=%q subjects=%+v", relStmt.PredicateType, relStmt.Subject)
	}
	if relStmt.Subject[1].Name != "verset-linux-amd64.tar.gz" || relStmt.Subject[1].Digest["sha256"] != strings.Repeat("1", 64) {
		t.Fatalf("expected sorted asset digest subjects, got %+v", relStmt.Subject)
	}

	// 3. Tamper checks MUST fail with domain.ErrAttestationInvalid.
	var env verify.DSSEEnvelope
	if err := json.Unmarshal(envJSON, &env); err != nil {
		t.Fatal(err)
	}
	// Mutated payload
	tamperedPayloadEnv := env
	rawPayload, _ := base64.StdEncoding.DecodeString(env.Payload)
	rawPayload[len(rawPayload)-2] = 'X'
	tamperedPayloadEnv.Payload = base64.StdEncoding.EncodeToString(rawPayload)
	b1, _ := json.Marshal(tamperedPayloadEnv)
	if _, err := signer.VerifyDSSE(b1); !errors.Is(err, domain.ErrAttestationInvalid) {
		t.Fatalf("expected ErrAttestationInvalid for tampered payload, got %v", err)
	}
	// Mutated signature
	tamperedSigEnv := env
	sigBytes, _ := base64.StdEncoding.DecodeString(env.Signatures[0].Sig)
	sigBytes[0] ^= 0xff
	tamperedSigEnv.Signatures = []verify.DSSESignature{{KeyID: env.Signatures[0].KeyID, Sig: base64.StdEncoding.EncodeToString(sigBytes)}}
	b2, _ := json.Marshal(tamperedSigEnv)
	if _, err := signer.VerifyDSSE(b2); !errors.Is(err, domain.ErrAttestationInvalid) {
		t.Fatalf("expected ErrAttestationInvalid for tampered signature, got %v", err)
	}
	// Wrong verification key
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := verify.VerifyDSSEWithPublicKey(otherPub, envJSON); !errors.Is(err, domain.ErrAttestationInvalid) {
		t.Fatalf("expected ErrAttestationInvalid for wrong public key, got %v", err)
	}
}

func TestParseSARIF_And_ParseCobertura(t *testing.T) {
	sarifInput := `{
		"version": "2.1.0",
		"runs": [
			{
				"tool": {
					"driver": {
						"name": "golangci-lint",
						"rules": [
							{
								"id": "SA1019",
								"shortDescription": {"text": "Using deprecated API"},
								"defaultConfiguration": {"level": "warning"}
							}
						]
					}
				},
				"results": [
					{
						"ruleId": "G101",
						"level": "error",
						"message": {"text": "Potential hardcoded credentials"},
						"locations": [{
							"physicalLocation": {
								"artifactLocation": {"uri": "file:///workspace/src/auth.go"},
								"region": {"startLine": 12, "endLine": 15, "startColumn": 4}
							}
						}]
					},
					{
						"ruleIndex": 0,
						"message": {"text": ""},
						"locations": [{
							"physicalLocation": {
								"artifactLocation": {"uri": "./src/legacy.go"},
								"region": {"startLine": 42}
							}
						}]
					},
					{
						"ruleId": "NOTE01",
						"level": "note",
						"message": {"markdown": "Consider simplifying loop"},
						"locations": [{
							"physicalLocation": {
								"artifactLocation": {"uri": "src/util.go"},
								"region": {"startLine": 7}
							}
						}]
					}
				]
			}
		]
	}`

	diags, err := verify.ParseSARIF([]byte(sarifInput))
	if err != nil {
		t.Fatalf("ParseSARIF: %v", err)
	}
	if len(diags) != 3 {
		t.Fatalf("expected 3 diagnostics, got %d: %+v", len(diags), diags)
	}
	if diags[0].Path != "src/auth.go" || diags[0].StartLine != 12 || diags[0].EndLine != 15 || diags[0].Column != 4 ||
		diags[0].Severity != domain.DiagnosticSeverityError || diags[0].Code != "G101" || diags[0].Source != "golangci-lint" {
		t.Fatalf("unexpected diag[0]: %+v", diags[0])
	}
	if diags[1].Path != "src/legacy.go" || diags[1].StartLine != 42 || diags[1].EndLine != 42 ||
		diags[1].Severity != domain.DiagnosticSeverityWarning || diags[1].Code != "SA1019" || diags[1].Message != "Using deprecated API" {
		t.Fatalf("unexpected diag[1]: %+v", diags[1])
	}
	if diags[2].Severity != domain.DiagnosticSeverityNotice || diags[2].Message != "Consider simplifying loop" {
		t.Fatalf("unexpected diag[2]: %+v", diags[2])
	}

	checks := verify.SummarizeDiagnosticsAsStaticChecks(diags)
	if len(checks) != 1 || checks[0].Tool != "golangci-lint" || checks[0].Status != "failed" || checks[0].FindingsCount != 3 {
		t.Fatalf("unexpected static checks summary: %+v", checks)
	}

	for _, badSARIF := range []string{"", "not-json", `{}`, `{"version":"1.0.0","runs":[]}`} {
		if _, err := verify.ParseSARIF([]byte(badSARIF)); !errors.Is(err, domain.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for bad SARIF %q, got %v", badSARIF, err)
		}
	}

	coberturaInput := `<?xml version="1.0" encoding="UTF-8"?>
<coverage line-rate="0.75" branch-rate="0.50" lines-covered="6" lines-valid="8">
  <packages>
    <package name="src" line-rate="0.75" branch-rate="0.50">
      <classes>
        <class name="CalcA" filename="/workspace/src/calc.go" line-rate="0.75">
          <lines>
            <line number="10" hits="2"/>
            <line number="11" hits="0"/>
            <line number="12" hits="1"/>
          </lines>
        </class>
        <class name="CalcB" filename="src/calc.go" line-rate="1.0">
          <lines>
            <line number="11" hits="3"/>
            <line number="15" hits="0"/>
          </lines>
        </class>
        <class name="Main" filename="src/main.go" line-rate="0.75">
          <methods>
            <method name="Run">
              <lines>
                <line number="1" hits="1"/>
                <line number="2" hits="1"/>
                <line number="3" hits="1"/>
                <line number="4" hits="0"/>
              </lines>
            </method>
          </methods>
        </class>
      </classes>
    </package>
  </packages>
</coverage>`

	cov, err := verify.ParseCobertura([]byte(coberturaInput))
	if err != nil {
		t.Fatalf("ParseCobertura: %v", err)
	}
	if cov.Format != "cobertura" || cov.TotalLines != 8 || cov.CoveredLines != 6 || cov.LineRatePct != 75.0 {
		t.Fatalf("unexpected aggregate coverage: %+v", cov)
	}
	if len(cov.Files) != 2 {
		t.Fatalf("expected 2 merged files, got %d: %+v", len(cov.Files), cov.Files)
	}
	// src/calc.go merged lines 10(2), 11(max(0,3)=3), 12(1), 15(0) -> 3/4 = 75%, uncovered=[15]
	if cov.Files[0].Path != "src/calc.go" || cov.Files[0].LinesTotal != 4 || cov.Files[0].LinesCovered != 3 ||
		cov.Files[0].LineRatePct != 75.0 || !slices.Equal(cov.Files[0].UncoveredLines, []int{15}) {
		t.Fatalf("unexpected calc.go coverage: %+v", cov.Files[0])
	}
	if cov.Files[1].Path != "src/main.go" || cov.Files[1].LinesTotal != 4 || cov.Files[1].LinesCovered != 3 ||
		!slices.Equal(cov.Files[1].UncoveredLines, []int{4}) {
		t.Fatalf("unexpected main.go coverage: %+v", cov.Files[1])
	}

	for _, badXML := range []string{"", "<notcoverage/>", `<coverage line-rate="2.5"/>`} {
		if _, err := verify.ParseCobertura([]byte(badXML)); !errors.Is(err, domain.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for bad Cobertura %q, got %v", badXML, err)
		}
	}
}

func TestOrchestrator_ConfigDefaultsQuotaAttestationAndReportIngestion(t *testing.T) {
	h := newVerifyHarness(t)
	intent, _, patch := h.seedChange("src/report.go", "package src\nfunc Report() int { return 42 }\n")

	// Fake podman writes valid SARIF + Cobertura XML into /workspace AND an evil symlink that MUST be ignored.
	fakePodman := filepath.Join(t.TempDir(), "report-podman")
	script := `#!/bin/sh
ws=""
for arg in "$@"; do
  case "$arg" in
    *:/workspace:*)
      ws="${arg%%:/workspace:*}"
      ;;
  esac
done
cat > "$ws/results.sarif" <<'EOF'
{"version":"2.1.0","runs":[{"tool":{"driver":{"name":"vet"}},"results":[{"ruleId":"printf","level":"warning","message":{"text":"format mismatch"},"locations":[{"physicalLocation":{"artifactLocation":{"uri":"src/report.go"},"region":{"startLine":2}}}]}]}]}
EOF
cat > "$ws/coverage.xml" <<'EOF'
<coverage line-rate="0.80" branch-rate="0.50" lines-covered="8" lines-valid="10">
  <packages><package name="src"><classes><class name="Report" filename="src/report.go"><lines><line number="1" hits="1"/><line number="2" hits="0"/></lines></class></classes></package></packages>
</coverage>
EOF
ln -s /etc/hosts "$ws/evil.sarif" 2>/dev/null || true
echo "container ok"
exit 0
`
	if err := os.WriteFile(fakePodman, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	whSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"external_run_url":"https://ci.example.com/run/777"}`)
	}))
	defer whSrv.Close()

	signer, err := verify.LoadOrCreateAttestationSigner(h.cfg.EffectiveAttestationKeyPath())
	if err != nil {
		t.Fatalf("LoadOrCreateAttestationSigner: %v", err)
	}

	containerProv := verify.NewRootlessContainerProvider(
		h.blobs,
		verify.WithContainerBinary(fakePodman),
		verify.WithContainerEngine(h.engine),
		verify.WithContainerConfig(h.cfg),
	)
	whProv := verify.NewExternalWebhookProvider(
		h.blobs,
		verify.WithWebhookURL(whSrv.URL),
		verify.WithCallbackBaseURL("https://verset.local"),
		verify.WithWebhookSecret("orch-webhook-secret"),
		verify.WithAllowInsecureHTTP(true),
	)

	orch := verify.NewOrchestrator(
		h.cfg,
		h.store,
		h.blobs,
		h.engine,
		map[verify.RunnerKind]verify.SandboxProvider{
			verify.RunnerRootlessContainer: containerProv,
			verify.RunnerExternalWebhook:   whProv,
		},
		verify.WithTokenService(h.tokens),
		verify.WithOrchestratorConfig(verify.OrchestratorConfig{
			DefaultRunner:          string(verify.RunnerRootlessContainer),
			DefaultEgressPolicy:    domain.NetworkPolicyAllowlistProxy,
			DefaultEgressAllowlist: []string{"proxy.golang.org"},
			BaseURL:                "https://verset.local",
			AttestationSigner:      signer,
			QuotaStore:             h.store,
		}),
	)

	// 1. Trigger with empty RunnerKind & NetworkMode -> inherits DefaultRunner, DefaultEgressPolicy,
	// auto-parses workspace SARIF + Cobertura, and auto-signs in-toto DSSE v1 attestation!
	tr1, err := orch.Trigger(h.ctx, verify.TriggerRequest{
		RepoID:      h.repo.ID,
		StackID:     patch.StackID,
		JJChangeID:  patch.JJChangeID,
		RevisionID:  patch.RevisionID,
		TargetSuite: "full",
	})
	if err != nil {
		t.Fatalf("Trigger(default runner + reports + attestation): %v", err)
	}
	if tr1.RunnerKind != verify.RunnerRootlessContainer || tr1.Bundle.NetworkPolicy != domain.NetworkPolicyAllowlistProxy {
		t.Fatalf("expected inherited runner & allowlist_proxy, got runner=%s net=%s", tr1.RunnerKind, tr1.Bundle.NetworkPolicy)
	}
	if tr1.Bundle.AttestationFormat != domain.AttestationInTotoDSSEV1 || tr1.Bundle.AttestationBlobSHA256 == nil {
		t.Fatalf("expected automatic DSSE attestation on completed run, got fmt=%s sha=%v", tr1.Bundle.AttestationFormat, tr1.Bundle.AttestationBlobSHA256)
	}
	// Verify stored DSSE attestation blob cryptographically!
	rcAtt, _, err := h.blobs.OpenBlob(h.ctx, *tr1.Bundle.AttestationBlobSHA256)
	if err != nil {
		t.Fatalf("OpenBlob(attestation): %v", err)
	}
	attBytes, _ := io.ReadAll(rcAtt)
	_ = rcAtt.Close()
	stmt, err := signer.VerifyDSSE(attBytes)
	if err != nil {
		t.Fatalf("VerifyDSSE(auto-signed bundle): %v", err)
	}
	if stmt.Subject[0].Digest["gitTree"] != patch.TreeSHA {
		t.Fatalf("attestation subject gitTree mismatch: %+v", stmt.Subject)
	}

	// Verify auto-discovered SARIF diagnostics & Cobertura coverage persisted into SQLite!
	persisted, err := h.store.GetLatestPassedVerificationWithAttestation(h.ctx, patch.ChangeID, patch.TreeSHA)
	if err != nil {
		t.Fatalf("GetLatestPassedVerificationWithAttestation: %v", err)
	}
	if len(persisted.Diagnostics) != 1 || persisted.Diagnostics[0].Code != "printf" || persisted.Diagnostics[0].Source != "vet" {
		t.Fatalf("expected 1 auto-parsed SARIF diagnostic, got %+v", persisted.Diagnostics)
	}
	if persisted.CoverageReport == nil || persisted.CoverageReport.LineRatePct != 80.0 || persisted.CoverageReport.TotalLines != 10 {
		t.Fatalf("expected auto-parsed Cobertura report (80%%), got %+v", persisted.CoverageReport)
	}

	// 2. External webhook run + IngestResult with inline SARIF + Cobertura -> computes CoverageDelta (+5.0%) & signs DSSE attestation!
	maxRuns := 10
	mintedLimited, err := h.tokens.MintCapabilityToken(h.ctx, auth.MintTokenRequest{
		TokenKind:              domain.TokenKindAgentCapability,
		OperatorID:             h.user.ID,
		AgentIdentityID:        &h.agent.ID,
		RepoID:                 &h.repo.ID,
		IntentID:               &intent.ID,
		Scopes:                 []domain.Scope{domain.ScopeReadRepo, domain.ScopeExecVerify},
		MaxVerificationRuns:    &maxRuns,
		MaxConcurrentSandboxes: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	limClaims, err := h.tokens.AuthenticateAgentToken(h.ctx, mintedLimited.PlaintextToken, auth.AuthOptions{ExpectedRepoID: h.repo.ID})
	if err != nil {
		t.Fatal(err)
	}

	trWH, err := orch.Trigger(h.ctx, verify.TriggerRequest{
		RepoID:              h.repo.ID,
		StackID:             patch.StackID,
		JJChangeID:          patch.JJChangeID,
		RevisionID:          patch.RevisionID,
		RunnerKind:          verify.RunnerExternalWebhook,
		TargetSuite:         "ci-reports",
		Claims:              limClaims,
		ForceBypassDebounce: true,
	})
	if err != nil || trWH.Status != domain.VerificationPending {
		t.Fatalf("expected pending external webhook run, got %+v err=%v", trWH, err)
	}
	if trWH.Bundle.TriggeredByTokenID == nil || *trWH.Bundle.TriggeredByTokenID != limClaims.TokenID {
		t.Fatalf("expected TriggeredByTokenID=%s persisted, got %v", limClaims.TokenID, trWH.Bundle.TriggeredByTokenID)
	}

	// 3. Second concurrent trigger for same token MUST fail with domain.ErrQuotaSandboxExceeded!
	if _, err := orch.Trigger(h.ctx, verify.TriggerRequest{
		RepoID:                 h.repo.ID,
		StackID:                patch.StackID,
		JJChangeID:             patch.JJChangeID,
		RevisionID:             patch.RevisionID,
		RunnerKind:             verify.RunnerExternalWebhook,
		TargetSuite:            "ci-second-concurrent",
		TriggeredByTokenID:     limClaims.TokenID,
		MaxConcurrentSandboxes: 1,
		ForceBypassDebounce:    true,
	}); !errors.Is(err, domain.ErrQuotaSandboxExceeded) {
		t.Fatalf("expected ErrQuotaSandboxExceeded when active sandboxes >= 1, got %v", err)
	}

	// 4. Complete pending webhook run via IngestResult with SARIF + Cobertura (85% vs baseline 80% -> delta +5.0).
	cbTok, err := whProv.IssueCallbackToken(trWH.BundleID, h.repo.ID, 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	exitZero := 0
	ingested, err := orch.IngestResult(h.ctx, verify.IngestPayload{
		BundleID:      trWH.BundleID,
		CallbackToken: cbTok,
		Status:        domain.VerificationPassed,
		ExitCode:      &exitZero,
		TestsTotal:    20,
		TestsPassed:   20,
		SARIFJSON:     json.RawMessage(`{"version":"2.1.0","runs":[{"tool":{"driver":{"name":"semgrep"}},"results":[{"ruleId":"sql-inj","level":"error","message":{"text":"unsanitized query"},"locations":[{"physicalLocation":{"artifactLocation":{"uri":"src/db.go"},"region":{"startLine":99,"endLine":101}}}]}]}]}`),
		CoberturaXML:  `<coverage line-rate="0.85" branch-rate="0.70" lines-covered="17" lines-valid="20"><packages><package name="src"><classes><class name="DB" filename="src/db.go"><lines><line number="1" hits="1"/></lines></class></classes></package></packages></coverage>`,
	})
	if err != nil {
		t.Fatalf("IngestResult: %v", err)
	}
	if len(ingested.Diagnostics) != 1 || ingested.Diagnostics[0].Code != "sql-inj" || ingested.Diagnostics[0].Severity != domain.DiagnosticSeverityError {
		t.Fatalf("expected ingested SARIF diagnostic, got %+v", ingested.Diagnostics)
	}
	if ingested.CoverageReport == nil || ingested.CoverageReport.LineRatePct != 85.0 {
		t.Fatalf("expected ingested Cobertura 85%%, got %+v", ingested.CoverageReport)
	}
	if ingested.CoverageDeltaPct == nil || *ingested.CoverageDeltaPct != 5.0 {
		t.Fatalf("expected computed CoverageDeltaPct=+5.0, got %v", ingested.CoverageDeltaPct)
	}
	if ingested.AttestationFormat != domain.AttestationInTotoDSSEV1 || ingested.AttestationBlobSHA256 == nil {
		t.Fatalf("expected DSSE attestation on ingested bundle, got fmt=%s sha=%v", ingested.AttestationFormat, ingested.AttestationBlobSHA256)
	}
	rcIngAtt, _, err := h.blobs.OpenBlob(h.ctx, *ingested.AttestationBlobSHA256)
	if err != nil {
		t.Fatal(err)
	}
	ingAttBytes, _ := io.ReadAll(rcIngAtt)
	_ = rcIngAtt.Close()
	if _, err := signer.VerifyDSSE(ingAttBytes); err != nil {
		t.Fatalf("VerifyDSSE(ingested bundle): %v", err)
	}

	// 5. Tainted run with empty NetworkMode MUST override DefaultEgressPolicy back to NetworkNone!
	trTainted, err := orch.Trigger(h.ctx, verify.TriggerRequest{
		RepoID:              h.repo.ID,
		StackID:             patch.StackID,
		JJChangeID:          patch.JJChangeID,
		RevisionID:          patch.RevisionID,
		TargetSuite:         "tainted-default",
		TaintedOrigin:       true,
		ForceBypassDebounce: true,
	})
	if err != nil {
		t.Fatalf("tainted default trigger failed: %v", err)
	}
	if trTainted.Bundle.NetworkPolicy != domain.NetworkPolicyNone {
		t.Fatalf("expected tainted run to override default egress policy to none, got %s", trTainted.Bundle.NetworkPolicy)
	}
}
