package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/domain"
)

// RunStdio validates a Verset agent capability token (vsc_) using the exact same zero-trust
// authentication and taint semantics as the Streamable HTTP gateway, then serves the MCP server
// over standard input/output using mcp.StdioTransport for local CLI agent integrations.
func (s *Service) RunStdio(ctx context.Context, rawToken string) error {
	return s.RunTransport(ctx, rawToken, &sdkmcp.StdioTransport{})
}

// RunTransport validates rawToken (strictly requiring a vsc_ capability token) and serves the
// MCP server over transport while re-validating token freshness, revocation, and taint state
// on every incoming JSON-RPC request.
func (s *Service) RunTransport(ctx context.Context, rawToken string, transport sdkmcp.Transport) error {
	if s == nil || s.tokens == nil {
		return fmt.Errorf("%w: mcp service not initialized", domain.ErrInvalidInput)
	}
	if transport == nil {
		return fmt.Errorf("%w: nil mcp transport", domain.ErrInvalidInput)
	}

	token := strings.TrimSpace(rawToken)
	if len(token) > 7 && strings.EqualFold(token[:7], "Bearer ") {
		token = strings.TrimSpace(token[7:])
	}
	if token == "" {
		s.auditStdioDenied(ctx, "missing_token")
		return fmt.Errorf("%w: agent capability token (vsc_) is required", domain.ErrTokenInvalid)
	}
	if strings.HasPrefix(token, string(domain.TokenPrefixHumanCLIPAT)) {
		s.auditStdioDenied(ctx, "human_pat_forbidden_on_mcp_stdio")
		return fmt.Errorf("%w: human PATs (vsp_) cannot access MCP stdio; agent capability token (vsc_) required", domain.ErrForbidden)
	}

	// Validate token upfront before accepting any stdio frames.
	initReqID := domain.MustNewID()
	if _, err := s.tokens.AuthenticateAgentToken(ctx, token, auth.AuthOptions{
		ClientIP:  "stdio",
		RequestID: initReqID,
	}); err != nil {
		return err
	}

	srv := s.NewMCPServer()
	// Register outermost receiving middleware so every stdio RPC call (including initialize,
	// tools/call, resources/read, and prompts/get) reloads fresh claims/revocation/taint state.
	srv.AddReceivingMiddleware(func(next sdkmcp.MethodHandler) sdkmcp.MethodHandler {
		return func(reqCtx context.Context, method string, req sdkmcp.Request) (sdkmcp.Result, error) {
			reqID := domain.MustNewID()
			reqCtx = auth.ContextWithRequestID(reqCtx, reqID)
			reqCtx = contextWithClientIP(reqCtx, "stdio")

			freshClaims, authErr := s.tokens.AuthenticateAgentToken(reqCtx, token, auth.AuthOptions{
				ClientIP:  "stdio",
				RequestID: reqID,
			})
			if authErr != nil {
				return nil, newMCPError(CodeForbiddenCrossRepo, "UNAUTHORIZED", authErr.Error(), nil)
			}
			reqCtx = auth.ContextWithClaims(reqCtx, freshClaims)
			return next(reqCtx, method, req)
		}
	})

	return srv.Run(ctx, transport)
}

func (s *Service) auditStdioDenied(ctx context.Context, reason string) {
	if s == nil || s.store == nil {
		return
	}
	metaBytes, _ := json.Marshal(map[string]any{
		"transport": "stdio",
		"reason":    reason,
	})
	ip := "stdio"
	_ = s.store.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:           domain.MustNewID(),
		EventType:    "auth.denied",
		Severity:     domain.AuditSeveritySecurityBlock,
		ResourceType: "mcp_stdio",
		Outcome:      domain.AuditOutcomeDenied,
		ClientIP:     &ip,
		MetadataJSON: string(metaBytes),
		CreatedAt:    domain.FormatUTC(s.clock()),
	})
}
