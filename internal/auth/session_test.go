package auth_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/config"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/store/sqlite"
)

func openAuthTestSQLite(t *testing.T) *sqlite.Store {
	t.Helper()
	ctx := context.Background()
	cfg := config.DefaultConfig()
	cfg.DataDir = filepath.Join(t.TempDir(), "verset-auth-test")
	if err := cfg.EnsureDataDirs(); err != nil {
		t.Fatalf("EnsureDataDirs: %v", err)
	}
	st, err := sqlite.Open(ctx, cfg)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("sqlite.Migrate: %v", err)
	}
	return st
}

func TestPasswordHashAndVerify(t *testing.T) {
	if _, err := auth.HashPassword(""); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("HashPassword(\"\") error = %v, want ErrInvalidInput", err)
	}
	if _, err := auth.HashPassword(strings.Repeat("a", 73)); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("HashPassword(73 bytes) error = %v, want ErrInvalidInput", err)
	}

	h1, err := auth.HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatalf("HashPassword failed: %v", err)
	}
	h2, err := auth.HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatalf("HashPassword second call failed: %v", err)
	}
	if h1 == h2 {
		t.Fatal("expected distinct bcrypt salts for identical passwords")
	}

	cost, err := bcrypt.Cost([]byte(h1))
	if err != nil {
		t.Fatalf("bcrypt.Cost failed: %v", err)
	}
	if cost < 10 || cost > 12 {
		t.Fatalf("bcrypt cost = %d, want in [10, 12]", cost)
	}

	if !auth.VerifyPassword(h1, "correct horse battery staple") {
		t.Fatal("VerifyPassword should succeed for matching password")
	}
	if !auth.VerifyPassword(h2, "correct horse battery staple") {
		t.Fatal("VerifyPassword should succeed for second hash")
	}
	if auth.VerifyPassword(h1, "wrong password") {
		t.Fatal("VerifyPassword should reject wrong password")
	}
	if auth.VerifyPassword(h1, "") {
		t.Fatal("VerifyPassword should reject empty password")
	}
	if auth.VerifyPassword("", "anything") {
		t.Fatal("VerifyPassword should reject empty hash")
	}
	if auth.VerifyPassword("not-a-bcrypt-hash", "anything") {
		t.Fatal("VerifyPassword should reject malformed hash")
	}
}

func TestSessionLifecycleCSRFAndMiddleware(t *testing.T) {
	ctx := context.Background()
	st := openAuthTestSQLite(t)

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advanceClock := func(d time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		now = now.Add(d)
	}

	pwHash, err := auth.HashPassword("s3cure-passphrase!")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	nowStr := domain.FormatUTC(now)
	alice := &domain.User{
		ID:           domain.MustNewID(),
		Username:     "alice",
		Email:        "alice@verset.dev",
		DisplayName:  "Alice",
		PasswordHash: &pwHash,
		Role:         domain.UserRoleMember,
		IsActive:     true,
		CreatedAt:    nowStr,
		UpdatedAt:    nowStr,
	}
	bob := &domain.User{
		ID:          domain.MustNewID(),
		Username:    "bob-nopass",
		Email:       "bob@verset.dev",
		DisplayName: "Bob",
		Role:        domain.UserRoleMember,
		IsActive:    true,
		CreatedAt:   nowStr,
		UpdatedAt:   nowStr,
	}
	inactive := &domain.User{
		ID:           domain.MustNewID(),
		Username:     "disabled",
		Email:        "disabled@verset.dev",
		DisplayName:  "Disabled",
		PasswordHash: &pwHash,
		Role:         domain.UserRoleMember,
		IsActive:     false,
		CreatedAt:    nowStr,
		UpdatedAt:    nowStr,
	}
	for _, u := range []*domain.User{alice, bob, inactive} {
		if err := st.CreateUser(ctx, u); err != nil {
			t.Fatalf("CreateUser(%s): %v", u.Username, err)
		}
	}

	svc := auth.NewSessionService(st, st, st, auth.SessionServiceConfig{
		TTL:   2 * time.Hour,
		Clock: clock,
	})

	// 1. Login rejection cases.
	if _, _, _, err := svc.Login(ctx, "alice", "wrong", "Mozilla/5.0", "127.0.0.1"); !errors.Is(err, domain.ErrTokenInvalid) {
		t.Fatalf("wrong password err = %v, want ErrTokenInvalid", err)
	}
	if _, _, _, err := svc.Login(ctx, "nobody", "s3cure-passphrase!", "Mozilla/5.0", "127.0.0.1"); !errors.Is(err, domain.ErrTokenInvalid) {
		t.Fatalf("unknown user err = %v, want ErrTokenInvalid", err)
	}
	if _, _, _, err := svc.Login(ctx, "bob-nopass", "s3cure-passphrase!", "Mozilla/5.0", "127.0.0.1"); !errors.Is(err, domain.ErrTokenInvalid) {
		t.Fatalf("nil password hash err = %v, want ErrTokenInvalid", err)
	}
	if _, _, _, err := svc.Login(ctx, "disabled", "s3cure-passphrase!", "Mozilla/5.0", "127.0.0.1"); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("inactive user err = %v, want ErrForbidden", err)
	}
	if _, _, err := svc.CreateSessionForUser(ctx, inactive.ID, "UA", "127.0.0.1"); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("CreateSessionForUser inactive err = %v, want ErrForbidden", err)
	}

	// 2. Successful login via username & SHA-256 storage check.
	rawToken, sess, user, err := svc.Login(ctx, "alice", "s3cure-passphrase!", "VersetBrowser/1.0", "10.0.0.5")
	if err != nil {
		t.Fatalf("Login(alice): %v", err)
	}
	if rawToken == "" || sess == nil || user == nil || user.ID != alice.ID {
		t.Fatalf("unexpected login result: tok=%q sess=%+v user=%+v", rawToken, sess, user)
	}
	if sess.TokenHash == rawToken || sess.TokenHash != auth.HashToken(rawToken) {
		t.Fatalf("session must store SHA-256 hash only, got %q", sess.TokenHash)
	}
	if sess.CSRFToken == "" || sess.CSRFToken == rawToken {
		t.Fatalf("expected distinct non-empty CSRF token, got %q", sess.CSRFToken)
	}

	// Login via email fallback also succeeds.
	emailTok, emailSess, emailUser, err := svc.Login(ctx, "alice@verset.dev", "s3cure-passphrase!", "VersetBrowser/1.0", "10.0.0.5")
	if err != nil || emailUser.ID != alice.ID || emailTok == rawToken || emailSess.SessionID == sess.SessionID {
		t.Fatalf("email login failed or collided: err=%v tok=%q", err, emailTok)
	}

	// 3. Cookie builders.
	secureCookie := svc.SessionCookie(rawToken, true)
	if secureCookie.Name != auth.SessionCookieName || secureCookie.Value != rawToken ||
		!secureCookie.HttpOnly || !secureCookie.Secure || secureCookie.SameSite != http.SameSiteLaxMode ||
		secureCookie.Path != "/" || secureCookie.MaxAge != 7200 {
		t.Fatalf("unexpected SessionCookie(secure=true): %+v", secureCookie)
	}
	clearCookie := svc.ClearSessionCookie(false)
	if clearCookie.Name != auth.SessionCookieName || clearCookie.Value != "" ||
		!clearCookie.HttpOnly || clearCookie.Secure || clearCookie.MaxAge != -1 {
		t.Fatalf("unexpected ClearSessionCookie: %+v", clearCookie)
	}
	csrfCookie := svc.CSRFCookie(sess.CSRFToken, true)
	if csrfCookie.Name != auth.CSRFCookieName || csrfCookie.Value != sess.CSRFToken || csrfCookie.HttpOnly || !csrfCookie.Secure {
		t.Fatalf("unexpected CSRFCookie: %+v", csrfCookie)
	}
	clearCSRF := svc.ClearCSRFCookie(true)
	if clearCSRF.Name != auth.CSRFCookieName || clearCSRF.MaxAge != -1 || clearCSRF.HttpOnly {
		t.Fatalf("unexpected ClearCSRFCookie: %+v", clearCSRF)
	}

	// 4. AuthenticateHumanSession: no cookie -> (nil, nil, nil).
	noCookieReq := httptest.NewRequest(http.MethodGet, "/api/v1/repositories", nil)
	if gotU, gotS, err := svc.AuthenticateHumanSession(ctx, noCookieReq); err != nil || gotU != nil || gotS != nil {
		t.Fatalf("no cookie expected (nil, nil, nil), got (%v, %v, %v)", gotU, gotS, err)
	}

	// Unknown cookie -> ErrTokenInvalid.
	badCookieReq := httptest.NewRequest(http.MethodGet, "/api/v1/repositories", nil)
	badCookieReq.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "unknown-session-value"})
	if _, _, err := svc.AuthenticateHumanSession(ctx, badCookieReq); !errors.Is(err, domain.ErrTokenInvalid) {
		t.Fatalf("unknown cookie err = %v, want ErrTokenInvalid", err)
	}

	// Safe methods succeed without X-CSRF-Token.
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodOptions} {
		req := httptest.NewRequest(method, "/api/v1/repositories", nil)
		req.AddCookie(svc.SessionCookie(rawToken, false))
		gotU, gotS, err := svc.AuthenticateHumanSession(ctx, req)
		if err != nil || gotU == nil || gotU.ID != alice.ID || gotS == nil || gotS.SessionID != sess.SessionID {
			t.Fatalf("%s with valid session failed: u=%v s=%v err=%v", method, gotU, gotS, err)
		}
	}

	// Unsafe methods MUST verify X-CSRF-Token in constant time.
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		reqMissing := httptest.NewRequest(method, "/api/v1/repositories", nil)
		reqMissing.AddCookie(svc.SessionCookie(rawToken, false))
		if _, _, err := svc.AuthenticateHumanSession(ctx, reqMissing); !errors.Is(err, auth.ErrCSRFInvalid) || !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("%s missing CSRF err = %v, want ErrCSRFInvalid/ErrForbidden", method, err)
		}

		reqWrong := httptest.NewRequest(method, "/api/v1/repositories", nil)
		reqWrong.AddCookie(svc.SessionCookie(rawToken, false))
		reqWrong.Header.Set(auth.CSRFHeaderName, "wrong-csrf-token")
		if _, _, err := svc.AuthenticateHumanSession(ctx, reqWrong); !errors.Is(err, auth.ErrCSRFInvalid) {
			t.Fatalf("%s wrong CSRF err = %v, want ErrCSRFInvalid", method, err)
		}

		reqValid := httptest.NewRequest(method, "/api/v1/repositories", nil)
		reqValid.AddCookie(svc.SessionCookie(rawToken, false))
		reqValid.Header.Set(auth.CSRFHeaderName, sess.CSRFToken)
		gotU, gotS, err := svc.AuthenticateHumanSession(ctx, reqValid)
		if err != nil || gotU == nil || gotU.ID != alice.ID || gotS.SessionID != sess.SessionID {
			t.Fatalf("%s valid CSRF failed: u=%v s=%v err=%v", method, gotU, gotS, err)
		}
	}

	// 5. Integration with RequireHumanAuth middleware (verifies HumanSessionAuthenticator compatibility + SessionFromContext).
	tokSvc := auth.NewTokenServiceFromStore(st)
	mw := auth.RequireHumanAuth(tokSvc, svc, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, okU := auth.HumanUserFromContext(r.Context())
		s, okS := auth.SessionFromContext(r.Context())
		if !okU || !okS {
			t.Fatalf("expected user and session in context: okU=%v okS=%v", okU, okS)
		}
		_, _ = w.Write([]byte(u.Username + ":" + s.SessionID))
	}))

	recGet := httptest.NewRecorder()
	reqGet := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	reqGet.AddCookie(svc.SessionCookie(rawToken, false))
	mw.ServeHTTP(recGet, reqGet)
	if recGet.Code != http.StatusOK || recGet.Body.String() != "alice:"+sess.SessionID {
		t.Fatalf("RequireHumanAuth GET got (%d, %q)", recGet.Code, recGet.Body.String())
	}

	recBadCSRF := httptest.NewRecorder()
	reqBadCSRF := httptest.NewRequest(http.MethodPost, "/api/v1/repositories", nil)
	reqBadCSRF.AddCookie(svc.SessionCookie(rawToken, false))
	mw.ServeHTTP(recBadCSRF, reqBadCSRF)
	if recBadCSRF.Code != http.StatusForbidden {
		t.Fatalf("RequireHumanAuth POST missing CSRF got %d, want 403", recBadCSRF.Code)
	}
	var prob map[string]any
	if err := json.Unmarshal(recBadCSRF.Body.Bytes(), &prob); err != nil || prob["code"] != "CSRF_TOKEN_INVALID" {
		t.Fatalf("expected CSRF_TOKEN_INVALID problem body, got %s", recBadCSRF.Body.String())
	}

	recGoodCSRF := httptest.NewRecorder()
	reqGoodCSRF := httptest.NewRequest(http.MethodPost, "/api/v1/repositories", nil)
	reqGoodCSRF.AddCookie(svc.SessionCookie(rawToken, false))
	reqGoodCSRF.Header.Set(auth.CSRFHeaderName, sess.CSRFToken)
	mw.ServeHTTP(recGoodCSRF, reqGoodCSRF)
	if recGoodCSRF.Code != http.StatusOK {
		t.Fatalf("RequireHumanAuth POST valid CSRF got %d, want 200", recGoodCSRF.Code)
	}

	// 6. Logout revokes session & is idempotent.
	if err := svc.Logout(ctx, rawToken); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if err := svc.Logout(ctx, rawToken); err != nil {
		t.Fatalf("second Logout should be idempotent: %v", err)
	}
	if err := svc.Logout(ctx, "nonexistent-token"); err != nil {
		t.Fatalf("Logout unknown token should be idempotent: %v", err)
	}
	reqRevoked := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	reqRevoked.AddCookie(svc.SessionCookie(rawToken, false))
	if _, err := svc.AuthenticateSession(reqRevoked); !errors.Is(err, domain.ErrTokenRevoked) {
		t.Fatalf("revoked session err = %v, want ErrTokenRevoked", err)
	}

	// 7. CreateSessionForUser + LogoutAll + deactivation + expiry.
	bobTok, _, err := svc.CreateSessionForUser(ctx, bob.ID, "CLI", "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateSessionForUser(bob): %v", err)
	}
	if err := svc.LogoutAll(ctx, alice.ID); err != nil {
		t.Fatalf("LogoutAll(alice): %v", err)
	}
	reqEmailRevoked := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	reqEmailRevoked.AddCookie(svc.SessionCookie(emailTok, false))
	if _, _, err := svc.AuthenticateHumanSession(ctx, reqEmailRevoked); !errors.Is(err, domain.ErrTokenRevoked) {
		t.Fatalf("alice email session after LogoutAll err = %v, want ErrTokenRevoked", err)
	}
	// Bob's session remains active.
	reqBob := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	reqBob.AddCookie(svc.SessionCookie(bobTok, false))
	if gotU, _, err := svc.AuthenticateHumanSession(ctx, reqBob); err != nil || gotU.ID != bob.ID {
		t.Fatalf("bob session should still be valid: u=%v err=%v", gotU, err)
	}

	// Deactivating Bob blocks his active session.
	bob.IsActive = false
	bob.UpdatedAt = domain.FormatUTC(clock())
	if err := st.UpdateUser(ctx, bob); err != nil {
		t.Fatalf("UpdateUser(bob inactive): %v", err)
	}
	if _, _, err := svc.AuthenticateHumanSession(ctx, reqBob); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("deactivated user session err = %v, want ErrForbidden", err)
	}

	// Expiration check after advancing clock past TTL.
	freshTok, freshSess, err := svc.CreateSessionForUser(ctx, alice.ID, "Browser", "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateSessionForUser(alice): %v", err)
	}

	// Concurrent session authentication under -race.
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			method := http.MethodGet
			if idx%2 == 1 {
				method = http.MethodPost
			}
			req := httptest.NewRequest(method, "/api/v1/repositories", nil)
			req.AddCookie(svc.SessionCookie(freshTok, false))
			if method == http.MethodPost {
				req.Header.Set(auth.CSRFHeaderName, freshSess.CSRFToken)
			}
			gotU, gotS, authErr := svc.AuthenticateHumanSession(ctx, req)
			if authErr != nil || gotU == nil || gotU.ID != alice.ID || gotS == nil || gotS.SessionID != freshSess.SessionID {
				t.Errorf("concurrent auth %d failed: u=%v s=%v err=%v", idx, gotU, gotS, authErr)
			}
		}(i)
	}
	wg.Wait()

	advanceClock(2*time.Hour + time.Minute)
	reqExp := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	reqExp.AddCookie(svc.SessionCookie(freshTok, false))
	if _, _, err := svc.AuthenticateHumanSession(ctx, reqExp); !errors.Is(err, domain.ErrTokenExpired) {
		t.Fatalf("expired session err = %v, want ErrTokenExpired", err)
	}
}
