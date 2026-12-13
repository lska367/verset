package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/domain"
)

const maxMCPBodyBytes = 10 * 1024 * 1024 // 10 MiB hard cap before SDK handler

type mcpNameCtxKey struct{}

func contextWithMCPName(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, mcpNameCtxKey{}, name)
}

func mcpNameFromCtx(ctx context.Context) string {
	v, _ := ctx.Value(mcpNameCtxKey{}).(string)
	return v
}

// HTTPHandler serves the dual-mode zero-trust Streamable HTTP `/mcp` endpoint supporting
// both 2025-03-26/2025-06-18/2025-11-25 stateful sessions and 2026-07-28 stateless requests.
type HTTPHandler struct {
	svc              *Service
	statefulHandler  *sdkmcp.StreamableHTTPHandler
	statelessHandler *sdkmcp.StreamableHTTPHandler

	sessMu        sync.RWMutex
	sessionOwners map[string]string // mcp-session-id -> token_id
}

// NewHTTPHandler constructs an HTTPHandler bound to Service.
func NewHTTPHandler(svc *Service) (*HTTPHandler, error) {
	if svc == nil {
		return nil, fmt.Errorf("%w: nil mcp Service", domain.ErrInvalidInput)
	}
	h := &HTTPHandler{
		svc:           svc,
		sessionOwners: make(map[string]string),
	}

	serverFactory := func(_ *http.Request) *sdkmcp.Server {
		return svc.NewMCPServer()
	}

	h.statefulHandler = sdkmcp.NewStreamableHTTPHandler(serverFactory, &sdkmcp.StreamableHTTPOptions{
		Stateless:                    false,
		JSONResponse:                 false,
		SessionTimeout:               30 * time.Minute,
		StreamKeepAlive:              25 * time.Second,
		MaxRequestBodyBytes:          maxMCPBodyBytes,
		PropagateRequestCancellation: true,
	})

	h.statelessHandler = sdkmcp.NewStreamableHTTPHandler(serverFactory, &sdkmcp.StreamableHTTPOptions{
		Stateless:                    true,
		JSONResponse:                 false,
		StreamKeepAlive:              25 * time.Second,
		MaxRequestBodyBytes:          maxMCPBodyBytes,
		PropagateRequestCancellation: true,
	})

	return h, nil
}

// ServeHTTP enforces Origin anti-DNS-rebinding, Bearer vsc_ authentication, protocol version checks,
// JSON-RPC batch prohibition, session ownership checks, and dual-mode routing.
func (h *HTTPHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	reqID := strings.TrimSpace(r.Header.Get("X-Request-Id"))
	if reqID == "" {
		reqID = domain.MustNewID()
	}
	clientIP := clientIPFromRemote(r.RemoteAddr)
	ctx := auth.ContextWithRequestID(r.Context(), reqID)
	ctx = contextWithClientIP(ctx, clientIP)
	r = r.WithContext(ctx)

	// 1. Origin DNS-Rebinding Guard.
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		if !isAllowedOrigin(origin, h.svc.cfg.BaseURL) {
			h.auditTransportDenied(r, nil, "policy.origin_denied", map[string]any{"origin": origin})
			http.Error(w, "Forbidden: untrusted Origin header", http.StatusForbidden)
			return
		}
	}

	// 2. Strict `Authorization: Bearer vsc_<token>` authentication (rejecting vsp_ PATs).
	token, err := auth.ExtractBearerToken(r.Header.Get("Authorization"))
	if err != nil {
		h.auditTransportDenied(r, nil, "auth.denied", map[string]any{"reason": err.Error()})
		w.Header().Set("WWW-Authenticate", `Bearer realm="Verset MCP"`)
		writeJSONError(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
		return
	}
	if strings.HasPrefix(token, string(domain.TokenPrefixHumanCLIPAT)) {
		h.auditTransportDenied(r, nil, "auth.denied", map[string]any{"reason": "human_pat_forbidden_on_mcp"})
		writeJSONError(w, http.StatusForbidden, "FORBIDDEN_AGENT_ONLY",
			"human PATs (vsp_) cannot access /mcp; agent capability token (vsc_) required")
		return
	}

	claims, authErr := h.svc.tokens.AuthenticateAgentToken(r.Context(), token, auth.AuthOptions{
		ClientIP:  clientIP,
		RequestID: reqID,
	})
	if authErr != nil {
		h.writeAuthHTTPFailure(w, authErr)
		return
	}
	ctx = auth.ContextWithClaims(r.Context(), claims)
	r = r.WithContext(ctx)

	// 3. Validate MCP-Protocol-Version header cleanly with -32022 before SDK fallback.
	protoVer := strings.TrimSpace(r.Header.Get("MCP-Protocol-Version"))
	if protoVer != "" && !slices.Contains(h.svc.versions, protoVer) {
		reqJSONID := json.RawMessage("null")
		if r.Method == http.MethodPost && r.Body != nil {
			if body, ok := readAndRestoreBody(w, r, maxMCPBodyBytes); ok {
				reqJSONID = extractSingleRequestID(body)
			} else {
				return
			}
		}
		writeJSONRPCErrorResp(w, http.StatusBadRequest, reqJSONID, CodeUnsupportedProtocolVersion,
			fmt.Sprintf("UnsupportedProtocolVersionError: unsupported MCP-Protocol-Version %q", protoVer),
			map[string]any{"supported_versions": h.svc.versions})
		return
	}

	// 4. Reject JSON-RPC Batch requests (`[...]`) explicitly with -32600 per 2025-06-18+ & 2026-07-28.
	var (
		peekMethod string
		peekReqID  json.RawMessage
	)
	if r.Method == http.MethodPost && r.Body != nil {
		body, ok := readAndRestoreBody(w, r, maxMCPBodyBytes)
		if !ok {
			return
		}
		trimmed := bytes.TrimSpace(body)
		if len(trimmed) > 0 && trimmed[0] == '[' {
			writeJSONRPCErrorResp(w, http.StatusBadRequest, json.RawMessage("null"), CodeInvalidRequest,
				"Invalid Request: JSON-RPC batch requests are prohibited", nil)
			return
		}
		var envPeek struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.Unmarshal(trimmed, &envPeek)
		peekMethod = envPeek.Method
		peekReqID = envPeek.ID
	}

	// 4b. In 2026-07-28 stateless mode, enforce presence of the Mcp-Name routing header on
	// tools/call, resources/read, and prompts/get (SDK verifies exact Base64/body match too).
	if r.Method == http.MethodPost && protoVer == ProtocolVersion20260728 &&
		(peekMethod == "tools/call" || peekMethod == "resources/read" || peekMethod == "prompts/get") {
		if len(r.Header.Values("Mcp-Name")) == 0 {
			writeJSONRPCErrorResp(w, http.StatusBadRequest, peekReqID, CodeHeaderMismatch,
				fmt.Sprintf("HeaderMismatchError: missing required Mcp-Name header for method %q", peekMethod),
				map[string]any{"method": peekMethod})
			return
		}
		r = r.WithContext(contextWithMCPName(r.Context(), strings.TrimSpace(r.Header.Get("Mcp-Name"))))
	}

	// 5. Dual-Mode Dispatch & Mcp-Session-Id token binding check.
	sessionID := strings.TrimSpace(r.Header.Get("Mcp-Session-Id"))
	if sessionID != "" {
		if !h.checkSessionOwner(sessionID, claims.TokenID) {
			h.auditTransportDenied(r, claims, "policy.session_hijack_blocked", map[string]any{
				"session_id": sessionID,
			})
			writeJSONError(w, http.StatusForbidden, "FORBIDDEN", "Mcp-Session-Id does not belong to bearer capability token")
			return
		}
		if r.Method == http.MethodDelete {
			h.deleteSessionOwner(sessionID)
		}
	}

	if r.Method == http.MethodPost && sessionID == "" && protoVer == ProtocolVersion20260728 && peekMethod != "initialize" {
		h.statelessHandler.ServeHTTP(w, r)
		return
	}

	// Capture any newly minted Mcp-Session-Id on stateful initialize responses.
	sw := &sessionCapturingResponseWriter{
		ResponseWriter: w,
		onSessionID: func(newSID string) {
			h.recordSessionOwner(newSID, claims.TokenID)
		},
	}
	h.statefulHandler.ServeHTTP(sw, r)
}

func (h *HTTPHandler) recordSessionOwner(sessionID, tokenID string) {
	if sessionID == "" || tokenID == "" {
		return
	}
	h.sessMu.Lock()
	h.sessionOwners[sessionID] = tokenID
	h.sessMu.Unlock()
}

func (h *HTTPHandler) checkSessionOwner(sessionID, tokenID string) bool {
	h.sessMu.RLock()
	owner, ok := h.sessionOwners[sessionID]
	h.sessMu.RUnlock()
	if !ok {
		return true // Let SDK return session-not-found (404) naturally if unknown.
	}
	return owner == tokenID
}

func (h *HTTPHandler) deleteSessionOwner(sessionID string) {
	h.sessMu.Lock()
	delete(h.sessionOwners, sessionID)
	h.sessMu.Unlock()
}

func (h *HTTPHandler) writeAuthHTTPFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, domain.ErrTokenInvalid),
		errors.Is(err, domain.ErrTokenExpired),
		errors.Is(err, domain.ErrTokenRevoked):
		w.Header().Set("WWW-Authenticate", `Bearer realm="Verset MCP"`)
		writeJSONError(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
	default:
		writeJSONError(w, http.StatusForbidden, "FORBIDDEN", err.Error())
	}
}

func (h *HTTPHandler) auditTransportDenied(r *http.Request, claims *domain.TokenClaims, eventType string, details map[string]any) {
	if h.svc == nil || h.svc.store == nil {
		return
	}
	metaBytes, _ := json.Marshal(details)
	var repoIDPtr, actorUserPtr, agentPtr, tokPtr, ipPtr, reqIDPtr *string
	if claims != nil {
		if claims.RepoID != "" {
			v := claims.RepoID
			repoIDPtr = &v
		}
		if claims.OperatorID != "" {
			v := claims.OperatorID
			actorUserPtr = &v
		}
		if claims.AgentIdentityID != "" {
			v := claims.AgentIdentityID
			agentPtr = &v
		}
		if claims.TokenID != "" {
			v := claims.TokenID
			tokPtr = &v
		}
	}
	if ip := clientIPFromCtx(r.Context()); ip != "" {
		ipPtr = &ip
	}
	if reqID := auth.RequestIDFromContext(r.Context()); reqID != "" {
		reqIDPtr = &reqID
	}
	_ = h.svc.store.AppendAuditEvent(r.Context(), &domain.AuditEvent{
		ID:                domain.MustNewID(),
		RepoID:            repoIDPtr,
		ActorUserID:       actorUserPtr,
		ActorAgentID:      agentPtr,
		CapabilityTokenID: tokPtr,
		EventType:         eventType,
		Severity:          domain.AuditSeveritySecurityBlock,
		ResourceType:      "mcp_transport",
		Outcome:           domain.AuditOutcomeDenied,
		ClientIP:          ipPtr,
		RequestID:         reqIDPtr,
		MetadataJSON:      string(metaBytes),
		CreatedAt:         domain.FormatUTC(h.svc.clock()),
	})
}

func readAndRestoreBody(w http.ResponseWriter, r *http.Request, maxBytes int64) ([]byte, bool) {
	limited := http.MaxBytesReader(w, r.Body, maxBytes)
	body, err := io.ReadAll(limited)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			http.Error(w, "Request Entity Too Large", http.StatusRequestEntityTooLarge)
			return nil, false
		}
		http.Error(w, "failed to read request body", http.StatusBadRequest)
		return nil, false
	}
	_ = r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(body))
	return body, true
}

func extractSingleRequestID(body []byte) json.RawMessage {
	var raw struct {
		ID json.RawMessage `json:"id"`
	}
	if json.Unmarshal(body, &raw) == nil && len(raw.ID) > 0 {
		return raw.ID
	}
	return json.RawMessage("null")
}

func writeJSONRPCErrorResp(w http.ResponseWriter, httpStatus int, id json.RawMessage, code int64, message string, data map[string]any) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	errObj := map[string]any{
		"code":    code,
		"message": message,
	}
	if len(data) > 0 {
		errObj["data"] = data
	}
	payload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error":   errObj,
	})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(httpStatus)
	_, _ = w.Write(payload)
}

func writeJSONError(w http.ResponseWriter, status int, slug, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"code":    slug,
			"message": message,
		},
	})
}

func isAllowedOrigin(rawOrigin, baseURL string) bool {
	u, err := url.Parse(rawOrigin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || host == "127.0.0.1" || host == "::1" {
		return true
	}
	if baseURL != "" {
		if bu, err := url.Parse(baseURL); err == nil {
			return strings.EqualFold(u.Scheme, bu.Scheme) && strings.EqualFold(u.Host, bu.Host)
		}
	}
	return false
}

func clientIPFromRemote(remoteAddr string) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(remoteAddr))
	if err == nil {
		return host
	}
	return strings.TrimSpace(remoteAddr)
}

type sessionCapturingResponseWriter struct {
	http.ResponseWriter
	captured    bool
	onSessionID func(string)
}

func (w *sessionCapturingResponseWriter) WriteHeader(code int) {
	w.capture()
	w.ResponseWriter.WriteHeader(code)
}

func (w *sessionCapturingResponseWriter) Write(p []byte) (int, error) {
	w.capture()
	return w.ResponseWriter.Write(p)
}

func (w *sessionCapturingResponseWriter) Flush() {
	w.capture()
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *sessionCapturingResponseWriter) capture() {
	if w.captured {
		return
	}
	w.captured = true
	if sid := strings.TrimSpace(w.Header().Get("Mcp-Session-Id")); sid != "" && w.onSessionID != nil {
		w.onSessionID(sid)
	}
}
