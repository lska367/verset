package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"

	"github.com/lska367/verset/internal/domain"
)

type contextKey int

const (
	claimsContextKey contextKey = iota + 1
	humanUserContextKey
	requestIDContextKey
	sessionContextKey
)

// RepoIDExtractor extracts an optional expected repository UUIDv7 from an HTTP request.
type RepoIDExtractor func(r *http.Request) string

// HumanSessionAuthenticator resolves an authenticated human user from an HTTP request
// (for example via HttpOnly session cookie), returning (nil, nil) if no session is present.
type HumanSessionAuthenticator interface {
	AuthenticateSession(r *http.Request) (*domain.User, error)
}

// ContextWithClaims attaches verified TokenClaims to ctx.
func ContextWithClaims(ctx context.Context, claims *domain.TokenClaims) context.Context {
	return context.WithValue(ctx, claimsContextKey, claims)
}

// ClaimsFromContext retrieves TokenClaims stored in ctx by auth middleware.
func ClaimsFromContext(ctx context.Context) (*domain.TokenClaims, bool) {
	claims, ok := ctx.Value(claimsContextKey).(*domain.TokenClaims)
	return claims, ok && claims != nil
}

// ContextWithHumanUser attaches an authenticated human User to ctx.
func ContextWithHumanUser(ctx context.Context, user *domain.User) context.Context {
	return context.WithValue(ctx, humanUserContextKey, user)
}

// HumanUserFromContext retrieves the authenticated human User stored in ctx.
func HumanUserFromContext(ctx context.Context) (*domain.User, bool) {
	user, ok := ctx.Value(humanUserContextKey).(*domain.User)
	return user, ok && user != nil
}

// ContextWithRequestID attaches a request correlation ID to ctx.
func ContextWithRequestID(ctx context.Context, reqID string) context.Context {
	return context.WithValue(ctx, requestIDContextKey, reqID)
}

// RequestIDFromContext returns the request correlation ID from ctx if present.
func RequestIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(requestIDContextKey).(string)
	return id
}

// ContextWithSession attaches an authenticated human UserSession to ctx.
func ContextWithSession(ctx context.Context, session *domain.UserSession) context.Context {
	return context.WithValue(ctx, sessionContextKey, session)
}

// SessionFromContext retrieves the authenticated human UserSession stored in ctx.
func SessionFromContext(ctx context.Context) (*domain.UserSession, bool) {
	sess, ok := ctx.Value(sessionContextKey).(*domain.UserSession)
	return sess, ok && sess != nil
}

// RequireAgentToken returns net/http middleware enforcing `Authorization: Bearer vsc_<token>`.
func RequireAgentToken(svc *TokenService, repoIDFn RepoIDExtractor) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token, err := ExtractBearerToken(r.Header.Get("Authorization"))
			if err != nil {
				writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
				return
			}
			var expectedRepoID string
			if repoIDFn != nil {
				expectedRepoID = repoIDFn(r)
			}
			claims, err := svc.AuthenticateAgentToken(r.Context(), token, AuthOptions{
				ExpectedRepoID: expectedRepoID,
				ClientIP:       clientIPFromRequest(r),
				RequestID:      RequestIDFromContext(r.Context()),
			})
			if err != nil {
				writeAuthError(w, r, err)
				return
			}
			ctx := ContextWithClaims(r.Context(), claims)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// RequireHumanPAT returns net/http middleware enforcing `Authorization: Bearer vsp_<token>`.
// Agent capability tokens (`vsc_`) are strictly rejected with 403 FORBIDDEN_HUMAN_ONLY.
func RequireHumanPAT(svc *TokenService, repoIDFn RepoIDExtractor) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token, err := ExtractBearerToken(r.Header.Get("Authorization"))
			if err != nil {
				writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
				return
			}
			if strings.HasPrefix(token, string(domain.TokenPrefixAgentCapability)) {
				writeProblem(w, r, http.StatusForbidden, "FORBIDDEN_HUMAN_ONLY",
					"agent capability tokens (vsc_) cannot access human-only endpoints")
				return
			}
			var expectedRepoID string
			if repoIDFn != nil {
				expectedRepoID = repoIDFn(r)
			}
			user, claims, err := svc.AuthenticateHumanPAT(r.Context(), token, AuthOptions{
				ExpectedRepoID: expectedRepoID,
				ClientIP:       clientIPFromRequest(r),
				RequestID:      RequestIDFromContext(r.Context()),
			})
			if err != nil {
				writeAuthError(w, r, err)
				return
			}
			ctx := ContextWithHumanUser(r.Context(), user)
			ctx = ContextWithClaims(ctx, claims)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// RequireHumanAuth authenticates via either a HumanSessionAuthenticator (e.g. Web cookie)
// or a `vsp_` Human CLI PAT, strictly rejecting `vsc_` agent tokens with 403 FORBIDDEN_HUMAN_ONLY.
func RequireHumanAuth(svc *TokenService, sessions HumanSessionAuthenticator, repoIDFn RepoIDExtractor) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if authHeader := strings.TrimSpace(r.Header.Get("Authorization")); authHeader != "" {
				RequireHumanPAT(svc, repoIDFn)(next).ServeHTTP(w, r)
				return
			}
			if sessions != nil {
				var (
					user *domain.User
					sess *domain.UserSession
					err  error
				)
				if rich, ok := sessions.(interface {
					AuthenticateHumanSession(context.Context, *http.Request) (*domain.User, *domain.UserSession, error)
				}); ok {
					user, sess, err = rich.AuthenticateHumanSession(r.Context(), r)
				} else {
					user, err = sessions.AuthenticateSession(r)
				}
				if err != nil {
					if errors.Is(err, ErrCSRFInvalid) {
						writeProblem(w, r, http.StatusForbidden, "CSRF_TOKEN_INVALID", err.Error())
						return
					}
					if errors.Is(err, domain.ErrForbidden) {
						writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", err.Error())
						return
					}
					writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
					return
				}
				if user != nil {
					if !user.IsActive {
						writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "user account is inactive")
						return
					}
					ctx := ContextWithHumanUser(r.Context(), user)
					if sess != nil {
						ctx = ContextWithSession(ctx, sess)
					}
					next.ServeHTTP(w, r.WithContext(ctx))
					return
				}
			}
			writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human authentication required")
		})
	}
}

func writeAuthError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, domain.ErrTokenInvalid),
		errors.Is(err, domain.ErrTokenExpired),
		errors.Is(err, domain.ErrTokenRevoked):
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
	case errors.Is(err, domain.ErrTaintedForbidden):
		writeProblem(w, r, http.StatusForbidden, "POLICY_TAINT_BLOCKED", err.Error())
	case errors.Is(err, domain.ErrPathDenied):
		writeProblem(w, r, http.StatusForbidden, "PATH_SCOPE_DENIED", err.Error())
	case errors.Is(err, domain.ErrSelfApprovalForbidden):
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN_SELF_APPROVAL", err.Error())
	case errors.Is(err, ErrCSRFInvalid):
		writeProblem(w, r, http.StatusForbidden, "CSRF_TOKEN_INVALID", err.Error())
	case errors.Is(err, domain.ErrQuotaCostExceeded):
		writeProblem(w, r, http.StatusTooManyRequests, "QUOTA_COST_EXCEEDED", err.Error())
	case errors.Is(err, domain.ErrQuotaSandboxExceeded):
		writeProblem(w, r, http.StatusTooManyRequests, "QUOTA_SANDBOX_EXCEEDED", err.Error())
	case errors.Is(err, domain.ErrBudgetExceeded):
		writeProblem(w, r, http.StatusTooManyRequests, "BUDGET_EXCEEDED", err.Error())
	case errors.Is(err, domain.ErrForbidden):
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", err.Error())
	default:
		writeProblem(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "authentication error")
	}
}

func writeProblem(w http.ResponseWriter, r *http.Request, status int, code, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type":       "https://verset.dev/problems/" + strings.ToLower(strings.ReplaceAll(code, "_", "-")),
		"title":      http.StatusText(status),
		"status":     status,
		"code":       code,
		"detail":     detail,
		"request_id": RequestIDFromContext(r.Context()),
		"timestamp":  domain.NowUTC(),
	})
}

func clientIPFromRequest(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}
