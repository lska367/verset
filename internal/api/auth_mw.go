package api

import (
	"context"
	"crypto/subtle"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/domain"
)

const (
	defaultPageLimit = 20
	maxPageLimit     = 100
)

type ctxKey string

const (
	ctxKeyActor ctxKey = "api_actor"
	ctxKeyRepo  ctxKey = "api_repo"
)

// Actor holds the verified caller identity on an authenticated (or public-read anonymous) API request.
type Actor struct {
	User       *domain.User
	Claims     *domain.TokenClaims
	Session    *domain.UserSession
	IsAgent    bool
	AuthSource string // "pat" | "capability_token" | "session" | "anonymous"
}

// UserID returns the human operator or user UUIDv7 associated with the actor.
func (a Actor) UserID() string {
	if a.User != nil {
		return a.User.ID
	}
	if a.Claims != nil {
		return a.Claims.OperatorID
	}
	return ""
}

// Principal converts the Actor into an auth.Principal for repository RBAC checks.
func (a Actor) Principal() *auth.Principal {
	if a.IsAgent {
		return auth.PrincipalFromAgent(a.Claims)
	}
	if a.User != nil || a.Claims != nil {
		return auth.PrincipalFromHuman(a.User, a.Claims)
	}
	return nil
}

func actorFromContext(ctx context.Context) (Actor, bool) {
	act, ok := ctx.Value(ctxKeyActor).(Actor)
	return act, ok
}

func repoFromContext(ctx context.Context) (*domain.Repository, bool) {
	repo, ok := ctx.Value(ctxKeyRepo).(*domain.Repository)
	return repo, ok && repo != nil
}

func requestIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if existing := auth.RequestIDFromContext(r.Context()); existing != "" {
			w.Header().Set("X-Request-ID", existing)
			next.ServeHTTP(w, r)
			return
		}
		reqID := strings.TrimSpace(r.Header.Get("X-Request-ID"))
		if reqID == "" || len(reqID) > 128 {
			reqID = domain.MustNewID()
		}
		w.Header().Set("X-Request-ID", reqID)
		ctx := auth.ContextWithRequestID(r.Context(), reqID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Router) resolveRepoIfParam(r *http.Request) (*domain.Repository, error) {
	if existing, ok := repoFromContext(r.Context()); ok {
		return existing, nil
	}
	owner := strings.TrimSpace(chi.URLParam(r, "owner"))
	repoName := strings.TrimSpace(chi.URLParam(r, "repo"))
	if owner == "" || repoName == "" {
		return nil, nil
	}
	repoName = strings.TrimSuffix(repoName, ".git")
	return s.store.GetRepositoryBySlug(r.Context(), owner, repoName)
}

func hasAuthCredentials(r *http.Request) bool {
	if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
		return true
	}
	if c, err := r.Cookie(auth.SessionCookieName); err == nil && strings.TrimSpace(c.Value) != "" {
		return true
	}
	return false
}

// resolveRepoAndAuth resolves {owner}/{repo} without revealing repository existence to
// unauthenticated or cross-repo agent callers, then enforces airtight repository RBAC
// via auth.AuthorizeRepoAccess across VisibilityPrivate, VisibilityInternal, and VisibilityPublic.
func (s *Router) resolveRepoAndAuth(humanOnly bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			owner := strings.TrimSpace(chi.URLParam(r, "owner"))
			repoName := strings.TrimSpace(chi.URLParam(r, "repo"))
			if owner == "" || repoName == "" {
				writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "missing repository owner or name")
				return
			}
			repoName = strings.TrimSuffix(repoName, ".git")

			repo, repoErr := s.store.GetRepositoryBySlug(r.Context(), owner, repoName)
			expectedRepoID := ""
			if repoErr == nil && repo != nil {
				expectedRepoID = repo.ID
			}

			var act Actor
			if repoErr == nil && repo != nil &&
				repo.Visibility == domain.VisibilityPublic &&
				!humanOnly &&
				isSafeReadMethod(r.Method) &&
				!hasAuthCredentials(r) {
				act = Actor{AuthSource: "anonymous"}
			} else {
				var status int
				var code, detail string
				var err error
				act, status, code, detail, err = s.authenticateRequest(r, expectedRepoID, repo == nil && repoErr != nil, humanOnly)
				if err != nil {
					writeProblem(w, r, status, code, detail)
					return
				}
			}

			if repoErr != nil {
				mapAndWriteError(w, r, repoErr)
				return
			}

			requiredPerm := domain.RepoPermissionRead
			if !isSafeReadMethod(r.Method) {
				requiredPerm = domain.RepoPermissionWrite
			}
			if err := auth.AuthorizeRepoAccess(r.Context(), s.repoAccess, act.Principal(), repo, requiredPerm); err != nil {
				s.recordRepoAccessDenied(r.Context(), repo.ID, act, requiredPerm, r, err)
				if errors.Is(err, domain.ErrForbidden) {
					if act.IsAgent && strings.Contains(strings.ToLower(err.Error()), "bound to repo") {
						writeProblem(w, r, http.StatusForbidden, "FORBIDDEN_CROSS_REPO", err.Error())
						return
					}
					writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", err.Error())
					return
				}
				mapAndWriteError(w, r, err)
				return
			}

			ctx := attachActorContext(r.Context(), act)
			ctx = context.WithValue(ctx, ctxKeyRepo, repo)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// requireRepoPermission enforces an elevated repository permission (e.g. Maintain or Admin)
// on top of resolveRepoAndAuth.
func (s *Router) requireRepoPermission(required domain.RepoPermission) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			repo, ok := repoFromContext(ctx)
			if !ok {
				writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
				return
			}
			act, _ := actorFromContext(ctx)
			if err := auth.AuthorizeRepoAccess(ctx, s.repoAccess, act.Principal(), repo, required); err != nil {
				s.recordRepoAccessDenied(ctx, repo.ID, act, required, r, err)
				if errors.Is(err, domain.ErrForbidden) {
					writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", err.Error())
					return
				}
				mapAndWriteError(w, r, err)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func (s *Router) requireAuth(humanOnly bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if existing, ok := actorFromContext(r.Context()); ok {
				if existing.AuthSource == "anonymous" {
					writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "authentication required")
					return
				}
				if humanOnly && existing.IsAgent {
					var repoID string
					if repo, hasRepo := repoFromContext(r.Context()); hasRepo {
						repoID = repo.ID
					} else if existing.Claims != nil {
						repoID = existing.Claims.RepoID
					}
					var opID, agID, tokID *string
					if existing.Claims != nil {
						opID = strPtrIfNonEmpty(existing.Claims.OperatorID)
						agID = strPtrIfNonEmpty(existing.Claims.AgentIdentityID)
						tokID = strPtrIfNonEmpty(existing.Claims.TokenID)
					}
					s.recordSecurityAudit(r.Context(), repoID, opID, agID, tokID,
						"api.human_only_denied", r.URL.Path, r, map[string]any{
							"method": r.Method,
							"path":   r.URL.Path,
						})
					writeProblem(w, r, http.StatusForbidden, "FORBIDDEN_HUMAN_ONLY",
						"agent capability tokens (vsc_) cannot access human-only endpoints")
					return
				}
				next.ServeHTTP(w, r)
				return
			}
			var expectedRepoID string
			if repo, ok := repoFromContext(r.Context()); ok {
				expectedRepoID = repo.ID
			}
			act, status, code, detail, err := s.authenticateRequest(r, expectedRepoID, false, humanOnly)
			if err != nil {
				writeProblem(w, r, status, code, detail)
				return
			}
			if !act.IsAgent && act.User != nil && act.User.Role == domain.UserRoleViewer && !isSafeReadMethod(r.Method) {
				writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "viewer role is read-only")
				return
			}
			ctx := attachActorContext(r.Context(), act)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func (s *Router) requireGlobalAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		act, ok := actorFromContext(r.Context())
		if !ok || act.IsAgent || act.User == nil {
			writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human administrator authentication required")
			return
		}
		if act.User.Role != domain.UserRoleAdmin {
			writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "global administrator privileges required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func attachActorContext(ctx context.Context, act Actor) context.Context {
	ctx = context.WithValue(ctx, ctxKeyActor, act)
	if act.Claims != nil {
		ctx = auth.ContextWithClaims(ctx, act.Claims)
	}
	if act.User != nil {
		ctx = auth.ContextWithHumanUser(ctx, act.User)
	}
	if act.Session != nil {
		ctx = auth.ContextWithSession(ctx, act.Session)
	}
	return ctx
}

func (s *Router) authenticateRequest(r *http.Request, expectedRepoID string, repoMissing bool, humanOnly bool) (Actor, int, string, string, error) {
	ctx := r.Context()
	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
	opts := auth.AuthOptions{
		ExpectedRepoID: expectedRepoID,
		ClientIP:       clientIP(r),
		RequestID:      auth.RequestIDFromContext(ctx),
	}

	if authHeader != "" {
		rawToken, err := auth.ExtractBearerToken(authHeader)
		if err != nil {
			return Actor{}, http.StatusUnauthorized, "UNAUTHORIZED", err.Error(), err
		}
		prefix, kind, err := auth.ClassifyTokenPrefix(rawToken)
		if err != nil {
			return Actor{}, http.StatusUnauthorized, "UNAUTHORIZED", err.Error(), err
		}

		if prefix == domain.TokenPrefixAgentCapability || kind == domain.TokenKindAgentCapability {
			// Authenticate without failing early on repoMissing so we capture claims for audit,
			// then enforce cross-repo and Human-Only guards cleanly.
			authOpts := opts
			if repoMissing {
				authOpts.ExpectedRepoID = ""
			}
			claims, err := s.tokens.AuthenticateAgentToken(ctx, rawToken, authOpts)
			if err != nil {
				if errors.Is(err, domain.ErrForbidden) {
					return Actor{}, http.StatusForbidden, "FORBIDDEN_CROSS_REPO", err.Error(), err
				}
				if errors.Is(err, domain.ErrTaintedForbidden) {
					return Actor{}, http.StatusForbidden, "POLICY_TAINT_BLOCKED", err.Error(), err
				}
				return Actor{}, http.StatusUnauthorized, "UNAUTHORIZED", err.Error(), err
			}
			if repoMissing {
				s.recordSecurityAudit(ctx, claims.RepoID, &claims.OperatorID, &claims.AgentIdentityID, &claims.TokenID,
					"api.cross_repo_denied", r.URL.Path, r, map[string]any{"requested_path": r.URL.Path})
				return Actor{}, http.StatusForbidden, "FORBIDDEN_CROSS_REPO", "agent capability token cannot access another repository", domain.ErrForbidden
			}
			if humanOnly {
				repoPtr := claims.RepoID
				if expectedRepoID != "" {
					repoPtr = expectedRepoID
				}
				s.recordSecurityAudit(ctx, repoPtr, &claims.OperatorID, &claims.AgentIdentityID, &claims.TokenID,
					"api.human_only_denied", r.URL.Path, r, map[string]any{
						"method": r.Method,
						"path":   r.URL.Path,
					})
				return Actor{}, http.StatusForbidden, "FORBIDDEN_HUMAN_ONLY", "agent capability tokens (vsc_) cannot access human-only endpoints", domain.ErrForbidden
			}
			return Actor{
				Claims:     claims,
				IsAgent:    true,
				AuthSource: "capability_token",
			}, 0, "", "", nil
		}

		if prefix == domain.TokenPrefixHumanCLIPAT || kind == domain.TokenKindHumanCLIPAT {
			patOpts := opts
			if repoMissing {
				patOpts.ExpectedRepoID = ""
			}
			user, claims, err := s.tokens.AuthenticateHumanPAT(ctx, rawToken, patOpts)
			if err != nil {
				if errors.Is(err, domain.ErrForbidden) {
					return Actor{}, http.StatusForbidden, "FORBIDDEN", err.Error(), err
				}
				return Actor{}, http.StatusUnauthorized, "UNAUTHORIZED", err.Error(), err
			}
			return Actor{
				User:       user,
				Claims:     claims,
				IsAgent:    false,
				AuthSource: "pat",
			}, 0, "", "", nil
		}

		return Actor{}, http.StatusUnauthorized, "UNAUTHORIZED", "unsupported token prefix", domain.ErrTokenInvalid
	}

	// Cookie-based human web sessions: support both *auth.SessionService and custom HumanSessionAuthenticator.
	if s.sessions != nil {
		if ss, ok := s.sessions.(*auth.SessionService); ok {
			return s.authenticateWithSessionService(ctx, ss, r)
		}
		user, err := s.sessions.AuthenticateSession(r)
		if err == nil && user != nil {
			if !user.IsActive {
				return Actor{}, http.StatusForbidden, "FORBIDDEN", "user account is inactive", domain.ErrForbidden
			}
			if !isSafeReadMethod(r.Method) {
				if csrfCookie, cErr := r.Cookie(auth.CSRFCookieName); cErr == nil && csrfCookie.Value != "" {
					provided := strings.TrimSpace(r.Header.Get(auth.CSRFHeaderName))
					if subtle.ConstantTimeCompare([]byte(provided), []byte(csrfCookie.Value)) != 1 {
						return Actor{}, http.StatusForbidden, "CSRF_TOKEN_INVALID", "invalid or missing X-CSRF-Token", auth.ErrCSRFInvalid
					}
				}
			}
			return Actor{
				User:       user,
				IsAgent:    false,
				AuthSource: "session",
			}, 0, "", "", nil
		}
		if err != nil {
			// If a custom HumanSessionAuthenticator did not recognize the cookie, allow
			// fallback to the SQLite-backed SessionService when configured.
			if s.sessionSvc != nil && errors.Is(err, domain.ErrTokenInvalid) {
				if act, st, code, det, sErr := s.authenticateWithSessionService(ctx, s.sessionSvc, r); sErr == nil || !errors.Is(sErr, domain.ErrTokenInvalid) {
					return act, st, code, det, sErr
				}
			}
			return mapSessionAuthError(err)
		}
	}

	if s.sessionSvc != nil {
		act, st, code, det, err := s.authenticateWithSessionService(ctx, s.sessionSvc, r)
		if err != nil {
			return act, st, code, det, err
		}
		if act.User != nil {
			return act, 0, "", "", nil
		}
	}

	return Actor{}, http.StatusUnauthorized, "UNAUTHORIZED", "authentication required", domain.ErrTokenInvalid
}

func (s *Router) authenticateWithSessionService(ctx context.Context, ss *auth.SessionService, r *http.Request) (Actor, int, string, string, error) {
	user, sess, err := ss.AuthenticateHumanSession(ctx, r)
	if err != nil {
		return mapSessionAuthError(err)
	}
	if user == nil {
		return Actor{}, http.StatusUnauthorized, "UNAUTHORIZED", "authentication required", domain.ErrTokenInvalid
	}
	return Actor{
		User:       user,
		Session:    sess,
		IsAgent:    false,
		AuthSource: "session",
	}, 0, "", "", nil
}

func mapSessionAuthError(err error) (Actor, int, string, string, error) {
	switch {
	case errors.Is(err, auth.ErrCSRFInvalid):
		return Actor{}, http.StatusForbidden, "CSRF_TOKEN_INVALID", "invalid or missing X-CSRF-Token", err
	case errors.Is(err, domain.ErrForbidden):
		return Actor{}, http.StatusForbidden, "FORBIDDEN", err.Error(), err
	default:
		return Actor{}, http.StatusUnauthorized, "UNAUTHORIZED", err.Error(), err
	}
}

func (s *Router) canAdministerRepo(ctx context.Context, act Actor, repo *domain.Repository) bool {
	if repo == nil || act.IsAgent || act.User == nil {
		return false
	}
	return auth.CanAdministerRepo(ctx, s.repoAccess, act.Principal(), repo)
}

func (s *Router) recordRepoAccessDenied(
	ctx context.Context,
	repoID string,
	act Actor,
	required domain.RepoPermission,
	r *http.Request,
	err error,
) {
	var userID, agentID, tokenID *string
	if act.User != nil {
		userID = strPtrIfNonEmpty(act.User.ID)
	} else if act.Claims != nil {
		userID = strPtrIfNonEmpty(act.Claims.OperatorID)
	}
	if act.Claims != nil {
		agentID = strPtrIfNonEmpty(act.Claims.AgentIdentityID)
		tokenID = strPtrIfNonEmpty(act.Claims.TokenID)
	}
	s.recordSecurityAudit(ctx, repoID, userID, agentID, tokenID,
		"api.repo_access_denied", r.URL.Path, r, map[string]any{
			"method":              r.Method,
			"path":                r.URL.Path,
			"required_permission": string(required),
			"reason":              err.Error(),
		})
}

func (s *Router) recordSecurityAudit(
	ctx context.Context,
	repoID string,
	actorUserID *string,
	actorAgentID *string,
	tokenID *string,
	eventType string,
	resourceID string,
	r *http.Request,
	details map[string]any,
) {
	if s.store == nil {
		return
	}
	var repoPtr *string
	if strings.TrimSpace(repoID) != "" {
		rid := strings.TrimSpace(repoID)
		repoPtr = &rid
	}
	var resPtr *string
	if strings.TrimSpace(resourceID) != "" {
		id := strings.TrimSpace(resourceID)
		resPtr = &id
	}
	ip := clientIP(r)
	reqID := auth.RequestIDFromContext(ctx)
	evt := &domain.AuditEvent{
		ID:                domain.MustNewID(),
		RepoID:            repoPtr,
		ActorUserID:       actorUserID,
		ActorAgentID:      actorAgentID,
		CapabilityTokenID: tokenID,
		EventType:         eventType,
		Severity:          domain.AuditSeveritySecurityBlock,
		ResourceType:      "api_endpoint",
		ResourceID:        resPtr,
		Outcome:           domain.AuditOutcomeDenied,
		ClientIP:          strPtrIfNonEmpty(ip),
		RequestID:         strPtrIfNonEmpty(reqID),
		MetadataJSON:      mustMarshalJSONObject(details),
		CreatedAt:         domain.FormatUTC(s.nowFn()),
	}
	_ = s.store.AppendAuditEvent(ctx, evt)
}

func isSafeReadMethod(method string) bool {
	return method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
}

func parsePagination(r *http.Request) (cursor string, limit int, err error) {
	cursor = strings.TrimSpace(r.URL.Query().Get("cursor"))
	limit = defaultPageLimit
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		n, parseErr := strconv.Atoi(raw)
		if parseErr != nil || n < 1 {
			return "", 0, domain.ErrInvalidInput
		}
		if n > maxPageLimit {
			n = maxPageLimit
		}
		limit = n
	}
	return cursor, limit, nil
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

func isSecureRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}
