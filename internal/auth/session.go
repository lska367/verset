package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/lska367/verset/internal/domain"
)

const (
	// SessionCookieName is the canonical HttpOnly cookie carrying the raw web session token.
	SessionCookieName = "verset_session"

	// CSRFCookieName is the optional JS-readable cookie mirroring the session CSRF token.
	CSRFCookieName = "verset_csrf"

	// CSRFHeaderName is the HTTP request header required on unsafe session-authenticated methods.
	CSRFHeaderName = "X-CSRF-Token"

	// DefaultSessionTTL is the default lifetime of a browser login session (24 hours).
	DefaultSessionTTL = 24 * time.Hour

	// DefaultBcryptCost is the bcrypt work factor used by HashPassword (within the 10-12 range).
	DefaultBcryptCost = 10

	sessionTokenEntropyBytes = 32
	csrfTokenEntropyBytes    = 32
	maxBcryptPasswordBytes   = 72
)

// ErrCSRFInvalid is returned when an unsafe HTTP request authenticated via session cookie
// fails constant-time X-CSRF-Token verification. It wraps domain.ErrForbidden.
var ErrCSRFInvalid = fmt.Errorf("%w: invalid or missing CSRF token", domain.ErrForbidden)

// dummyBcryptHash is lazily initialized on first failed login so failed logins for unknown
// users still execute a constant-cost bcrypt verification pass without adding startup latency
// to processes that import internal/auth (such as git hooks or CLI subcommands).
var (
	dummyBcryptOnce sync.Once
	dummyBcryptHash []byte
)

// HashPassword hashes a plaintext password with bcrypt (cost 10).
// Empty passwords and passwords exceeding bcrypt's 72-byte limit are rejected with domain.ErrInvalidInput.
func HashPassword(plain string) (string, error) {
	if plain == "" {
		return "", fmt.Errorf("%w: password cannot be empty", domain.ErrInvalidInput)
	}
	if len([]byte(plain)) > maxBcryptPasswordBytes {
		return "", fmt.Errorf("%w: password exceeds maximum length of %d bytes", domain.ErrInvalidInput, maxBcryptPasswordBytes)
	}
	hashed, err := bcrypt.GenerateFromPassword([]byte(plain), DefaultBcryptCost)
	if err != nil {
		return "", fmt.Errorf("auth: hash password: %w", err)
	}
	return string(hashed), nil
}

// VerifyPassword verifies a plaintext password against a stored bcrypt hash.
func VerifyPassword(hash, plain string) bool {
	if hash == "" || plain == "" {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(plain)) == nil
}

// SessionServiceConfig configures optional parameters for SessionService.
type SessionServiceConfig struct {
	TTL   time.Duration
	Clock func() time.Time
}

// SessionService manages password authentication and HttpOnly cookie web sessions
// with SHA-256 token hashing and constant-time CSRF verification on unsafe HTTP methods.
type SessionService struct {
	sessions domain.SessionStore
	users    domain.UserStore
	audits   domain.AuditStore
	ttl      time.Duration
	clock    func() time.Time
}

var _ HumanSessionAuthenticator = (*SessionService)(nil)

// NewSessionService constructs a SessionService backed by SessionStore, UserStore, and optional AuditStore.
func NewSessionService(sessions domain.SessionStore, users domain.UserStore, audits domain.AuditStore, cfg SessionServiceConfig) *SessionService {
	ttl := cfg.TTL
	if ttl <= 0 {
		ttl = DefaultSessionTTL
	}
	clk := cfg.Clock
	if clk == nil {
		clk = func() time.Time { return time.Now().UTC() }
	}
	return &SessionService{
		sessions: sessions,
		users:    users,
		audits:   audits,
		ttl:      ttl,
		clock:    clk,
	}
}

func (s *SessionService) now() time.Time {
	return s.clock().UTC()
}

func (s *SessionService) nowUTC() string {
	return domain.FormatUTC(s.now())
}

// Login authenticates a human user by username (or email if username lookup misses and input contains '@')
// and password, then creates and persists a new browser session.
func (s *SessionService) Login(ctx context.Context, username, password, userAgent, ipAddr string) (rawToken string, session *domain.UserSession, user *domain.User, err error) {
	if s.sessions == nil || s.users == nil {
		return "", nil, nil, fmt.Errorf("%w: session service stores not configured", domain.ErrInvalidInput)
	}
	username = strings.TrimSpace(username)
	if username == "" || password == "" {
		burnDummyBcrypt(password)
		return "", nil, nil, fmt.Errorf("%w: invalid username or password", domain.ErrTokenInvalid)
	}

	u, lookupErr := s.users.GetUserByUsername(ctx, username)
	if errors.Is(lookupErr, domain.ErrNotFound) && strings.Contains(username, "@") {
		u, lookupErr = s.users.GetUserByEmail(ctx, username)
	}
	if lookupErr != nil {
		if errors.Is(lookupErr, domain.ErrNotFound) {
			burnDummyBcrypt(password)
			s.appendSessionAudit(ctx, nil, "auth.login_failed", domain.AuditSeverityWarning, domain.AuditOutcomeDenied, ipAddr, map[string]any{
				"reason": "invalid_credentials",
			})
			return "", nil, nil, fmt.Errorf("%w: invalid username or password", domain.ErrTokenInvalid)
		}
		return "", nil, nil, lookupErr
	}

	if u.PasswordHash == nil || *u.PasswordHash == "" {
		burnDummyBcrypt(password)
		s.appendSessionAudit(ctx, &u.ID, "auth.login_failed", domain.AuditSeverityWarning, domain.AuditOutcomeDenied, ipAddr, map[string]any{
			"reason": "password_not_set",
		})
		return "", nil, nil, fmt.Errorf("%w: invalid username or password", domain.ErrTokenInvalid)
	}

	if !VerifyPassword(*u.PasswordHash, password) {
		s.appendSessionAudit(ctx, &u.ID, "auth.login_failed", domain.AuditSeverityWarning, domain.AuditOutcomeDenied, ipAddr, map[string]any{
			"reason": "invalid_password",
		})
		return "", nil, nil, fmt.Errorf("%w: invalid username or password", domain.ErrTokenInvalid)
	}

	if !u.IsActive {
		s.appendSessionAudit(ctx, &u.ID, "auth.login_denied", domain.AuditSeveritySecurityBlock, domain.AuditOutcomeDenied, ipAddr, map[string]any{
			"reason": "user_inactive",
		})
		return "", nil, nil, fmt.Errorf("%w: user account is inactive", domain.ErrForbidden)
	}

	rawToken, sess, err := s.createSessionForVerifiedUser(ctx, u, userAgent, ipAddr)
	if err != nil {
		return "", nil, nil, err
	}
	return rawToken, sess, u, nil
}

// CreateSessionForUser mints and persists a new browser session for an active user.
func (s *SessionService) CreateSessionForUser(ctx context.Context, userID, userAgent, ipAddr string) (rawToken string, session *domain.UserSession, err error) {
	if s.sessions == nil || s.users == nil {
		return "", nil, fmt.Errorf("%w: session service stores not configured", domain.ErrInvalidInput)
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return "", nil, fmt.Errorf("%w: user_id is required", domain.ErrInvalidInput)
	}

	u, err := s.users.GetUserByID(ctx, userID)
	if err != nil {
		return "", nil, err
	}
	if !u.IsActive {
		return "", nil, fmt.Errorf("%w: user account is inactive", domain.ErrForbidden)
	}

	return s.createSessionForVerifiedUser(ctx, u, userAgent, ipAddr)
}

func (s *SessionService) createSessionForVerifiedUser(ctx context.Context, u *domain.User, userAgent, ipAddr string) (string, *domain.UserSession, error) {
	rawToken, err := generateRandomBase64URL(sessionTokenEntropyBytes)
	if err != nil {
		return "", nil, fmt.Errorf("auth: generate session token: %w", err)
	}
	csrfToken, err := generateRandomBase64URL(csrfTokenEntropyBytes)
	if err != nil {
		return "", nil, fmt.Errorf("auth: generate csrf token: %w", err)
	}

	now := s.now()
	sess := &domain.UserSession{
		SessionID: domain.MustNewID(),
		UserID:    u.ID,
		TokenHash: HashToken(rawToken),
		CSRFToken: csrfToken,
		UserAgent: strings.TrimSpace(userAgent),
		IPAddr:    strings.TrimSpace(ipAddr),
		ExpiresAt: domain.FormatUTC(now.Add(s.ttl)),
		CreatedAt: domain.FormatUTC(now),
	}

	if err := s.sessions.CreateSession(ctx, sess); err != nil {
		return "", nil, err
	}

	s.appendSessionAudit(ctx, &u.ID, "auth.session_created", domain.AuditSeverityInfo, domain.AuditOutcomeSucceeded, ipAddr, map[string]any{
		"session_id": sess.SessionID,
		"expires_at": sess.ExpiresAt,
	})
	return rawToken, sess, nil
}

// AuthenticateHumanSession validates the HttpOnly `verset_session` cookie on r:
//   - Returns (nil, nil, nil) when no session cookie is present.
//   - Hashes the cookie with SHA-256 and looks up the session via SessionStore.GetSessionByTokenHash.
//   - Verifies constant-time hash match, non-revoked status, and non-expired timestamp.
//   - Loads the owning User and verifies IsActive.
//   - On unsafe HTTP methods (POST, PUT, PATCH, DELETE, etc.), verifies X-CSRF-Token in constant time.
func (s *SessionService) AuthenticateHumanSession(ctx context.Context, r *http.Request) (*domain.User, *domain.UserSession, error) {
	if r == nil {
		return nil, nil, nil
	}
	if s.sessions == nil || s.users == nil {
		return nil, nil, fmt.Errorf("%w: session service stores not configured", domain.ErrInvalidInput)
	}

	cookie, err := r.Cookie(SessionCookieName)
	if err != nil {
		if errors.Is(err, http.ErrNoCookie) {
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("%w: unreadable session cookie", domain.ErrTokenInvalid)
	}
	rawToken := strings.TrimSpace(cookie.Value)
	if rawToken == "" {
		return nil, nil, nil
	}

	tokenHash := HashToken(rawToken)
	sess, err := s.sessions.GetSessionByTokenHash(ctx, tokenHash)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, nil, domain.ErrTokenInvalid
		}
		return nil, nil, err
	}

	if !VerifyTokenHash(rawToken, sess.TokenHash) {
		return nil, nil, domain.ErrTokenInvalid
	}
	if sess.RevokedAt != nil {
		return nil, nil, domain.ErrTokenRevoked
	}
	expiresAt, parseErr := domain.ParseUTC(sess.ExpiresAt)
	if parseErr != nil || !s.now().Before(expiresAt) {
		return nil, nil, domain.ErrTokenExpired
	}

	user, err := s.users.GetUserByID(ctx, sess.UserID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, nil, domain.ErrTokenInvalid
		}
		return nil, nil, err
	}
	if !user.IsActive {
		return nil, nil, fmt.Errorf("%w: user account is inactive", domain.ErrForbidden)
	}

	if isUnsafeHTTPMethod(r.Method) {
		providedCSRF := strings.TrimSpace(r.Header.Get(CSRFHeaderName))
		if sess.CSRFToken == "" || providedCSRF == "" ||
			subtle.ConstantTimeCompare([]byte(providedCSRF), []byte(sess.CSRFToken)) != 1 {
			s.appendSessionAudit(ctx, &user.ID, "auth.csrf_denied", domain.AuditSeveritySecurityBlock, domain.AuditOutcomeDenied, clientIPFromRequest(r), map[string]any{
				"session_id": sess.SessionID,
				"method":     r.Method,
				"path":       r.URL.Path,
			})
			return nil, nil, ErrCSRFInvalid
		}
	}

	return user, sess, nil
}

// AuthenticateSession implements HumanSessionAuthenticator by delegating to AuthenticateHumanSession.
func (s *SessionService) AuthenticateSession(r *http.Request) (*domain.User, error) {
	if r == nil {
		return nil, nil
	}
	user, _, err := s.AuthenticateHumanSession(r.Context(), r)
	return user, err
}

// Logout revokes the session associated with rawToken. Logging out an unknown or already-revoked
// token is treated as a safe idempotent no-op.
func (s *SessionService) Logout(ctx context.Context, rawToken string) error {
	if s.sessions == nil {
		return fmt.Errorf("%w: session store not configured", domain.ErrInvalidInput)
	}
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return nil
	}
	tokenHash := HashToken(rawToken)
	sess, err := s.sessions.GetSessionByTokenHash(ctx, tokenHash)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		return err
	}
	if err := s.sessions.RevokeSession(ctx, sess.SessionID, s.nowUTC()); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		return err
	}
	s.appendSessionAudit(ctx, &sess.UserID, "auth.session_revoked", domain.AuditSeverityInfo, domain.AuditOutcomeSucceeded, "", map[string]any{
		"session_id": sess.SessionID,
	})
	return nil
}

// LogoutAll revokes every active session belonging to userID.
func (s *SessionService) LogoutAll(ctx context.Context, userID string) error {
	if s.sessions == nil {
		return fmt.Errorf("%w: session store not configured", domain.ErrInvalidInput)
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return fmt.Errorf("%w: user_id is required", domain.ErrInvalidInput)
	}
	if err := s.sessions.RevokeAllUserSessions(ctx, userID, s.nowUTC()); err != nil {
		return err
	}
	s.appendSessionAudit(ctx, &userID, "auth.all_sessions_revoked", domain.AuditSeverityInfo, domain.AuditOutcomeSucceeded, "", nil)
	return nil
}

// SessionCookie constructs the HttpOnly, SameSite=Lax `verset_session` cookie for rawToken.
func (s *SessionService) SessionCookie(rawToken string, secure bool) *http.Cookie {
	maxAge := int(s.ttl.Seconds())
	if maxAge <= 0 {
		maxAge = int(DefaultSessionTTL.Seconds())
	}
	return &http.Cookie{
		Name:     SessionCookieName,
		Value:    rawToken,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAge,
		Expires:  s.now().Add(time.Duration(maxAge) * time.Second),
	}
}

// ClearSessionCookie constructs an expired `verset_session` cookie that instructs browsers to remove it.
func (s *SessionService) ClearSessionCookie(secure bool) *http.Cookie {
	return &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0).UTC(),
	}
}

// CSRFCookie constructs the non-HttpOnly `verset_csrf` cookie so browser SPAs can read and echo X-CSRF-Token.
func (s *SessionService) CSRFCookie(csrfToken string, secure bool) *http.Cookie {
	maxAge := int(s.ttl.Seconds())
	if maxAge <= 0 {
		maxAge = int(DefaultSessionTTL.Seconds())
	}
	return &http.Cookie{
		Name:     CSRFCookieName,
		Value:    csrfToken,
		Path:     "/",
		HttpOnly: false,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAge,
		Expires:  s.now().Add(time.Duration(maxAge) * time.Second),
	}
}

// ClearCSRFCookie constructs an expired `verset_csrf` cookie.
func (s *SessionService) ClearCSRFCookie(secure bool) *http.Cookie {
	return &http.Cookie{
		Name:     CSRFCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: false,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0).UTC(),
	}
}

func (s *SessionService) appendSessionAudit(
	ctx context.Context,
	userID *string,
	eventType string,
	severity domain.AuditSeverity,
	outcome domain.AuditOutcome,
	ipAddr string,
	details map[string]any,
) {
	if s.audits == nil {
		return
	}
	metaJSON := "{}"
	if len(details) > 0 {
		if raw, err := json.Marshal(details); err == nil {
			metaJSON = string(raw)
		}
	}
	_ = s.audits.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:           domain.MustNewID(),
		ActorUserID:  userID,
		EventType:    eventType,
		Severity:     severity,
		ResourceType: "user_session",
		ResourceID:   userID,
		Outcome:      outcome,
		ClientIP:     nonEmptyPtr(strings.TrimSpace(ipAddr)),
		RequestID:    nonEmptyPtr(RequestIDFromContext(ctx)),
		MetadataJSON: metaJSON,
		CreatedAt:    s.nowUTC(),
	})
}

func generateRandomBase64URL(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func burnDummyBcrypt(plain string) {
	dummyBcryptOnce.Do(func() {
		if h, err := bcrypt.GenerateFromPassword([]byte("verset-dummy-timing-guard-password"), DefaultBcryptCost); err == nil {
			dummyBcryptHash = h
		}
	})
	if len(dummyBcryptHash) == 0 {
		return
	}
	_ = bcrypt.CompareHashAndPassword(dummyBcryptHash, []byte(plain))
}

func isUnsafeHTTPMethod(method string) bool {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case "", http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace:
		return false
	default:
		return true
	}
}
