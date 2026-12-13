package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/domain"
	"golang.org/x/crypto/ssh"
)

// --- Browser Session Authentication ---

type authLoginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (s *Router) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.sessionSvc == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "session authentication service is not configured")
		return
	}
	var req authLoginRequest
	if err := decodeJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	rawToken, sess, user, err := s.sessionSvc.Login(ctx, req.Username, req.Password, r.UserAgent(), clientIP(r))
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	secure := isSecureRequest(r)
	http.SetCookie(w, s.sessionSvc.SessionCookie(rawToken, secure))
	http.SetCookie(w, s.sessionSvc.CSRFCookie(sess.CSRFToken, secure))
	writeJSON(w, http.StatusOK, map[string]any{
		"user":       user,
		"session_id": sess.SessionID,
		"csrf_token": sess.CSRFToken,
		"expires_at": sess.ExpiresAt,
	})
}

func (s *Router) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	secure := isSecureRequest(r)
	if s.sessionSvc != nil {
		if c, err := r.Cookie(auth.SessionCookieName); err == nil && strings.TrimSpace(c.Value) != "" {
			// Verify CSRF token if the presented session cookie belongs to an active session.
			if _, _, authErr := s.sessionSvc.AuthenticateHumanSession(ctx, r); errors.Is(authErr, auth.ErrCSRFInvalid) {
				writeProblem(w, r, http.StatusForbidden, "CSRF_TOKEN_INVALID", "invalid or missing X-CSRF-Token")
				return
			}
			_ = s.sessionSvc.Logout(ctx, strings.TrimSpace(c.Value))
		}
		http.SetCookie(w, s.sessionSvc.ClearSessionCookie(secure))
		http.SetCookie(w, s.sessionSvc.ClearCSRFCookie(secure))
	} else {
		http.SetCookie(w, &http.Cookie{
			Name:     auth.SessionCookieName,
			Value:    "",
			Path:     "/",
			HttpOnly: true,
			Secure:   secure,
			SameSite: http.SameSiteLaxMode,
			MaxAge:   -1,
			Expires:  time.Unix(0, 0).UTC(),
		})
		http.SetCookie(w, &http.Cookie{
			Name:     auth.CSRFCookieName,
			Value:    "",
			Path:     "/",
			HttpOnly: false,
			Secure:   secure,
			SameSite: http.SameSiteLaxMode,
			MaxAge:   -1,
			Expires:  time.Unix(0, 0).UTC(),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"logged_out": true,
	})
}

func (s *Router) handleAuthSession(w http.ResponseWriter, r *http.Request) {
	act, ok := actorFromContext(r.Context())
	if !ok || act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human session or PAT required")
		return
	}
	resp := map[string]any{
		"authenticated": true,
		"auth_method":   act.AuthSource,
		"user":          act.User,
	}
	if act.Session != nil {
		resp["session_id"] = act.Session.SessionID
		resp["csrf_token"] = act.Session.CSRFToken
		resp["expires_at"] = act.Session.ExpiresAt
	} else if act.Claims != nil {
		resp["token_id"] = act.Claims.TokenID
		resp["expires_at"] = act.Claims.ExpiresAt
	}
	if _, hasCSRF := resp["csrf_token"]; !hasCSRF {
		if c, err := r.Cookie(auth.CSRFCookieName); err == nil && c.Value != "" {
			resp["csrf_token"] = c.Value
		} else {
			resp["csrf_token"] = ""
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// --- Users CRUD & Password Management ---

func (s *Router) handleListUsers(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	act, _ := actorFromContext(ctx)
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human user required")
		return
	}
	cursor, limit, err := parsePagination(r)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if s.platformStore != nil {
		q := r.URL.Query()
		queryText := strings.TrimSpace(q.Get("q"))
		roleFilter := strings.ToLower(strings.TrimSpace(q.Get("role")))
		statusFilter := strings.ToLower(strings.TrimSpace(q.Get("status")))
		users, err := s.platformStore.SearchUsers(ctx, queryText, roleFilter, statusFilter, limit)
		if err != nil {
			mapAndWriteError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, newPageResponse(redactUserSummaries(users, act.User), ""))
		return
	}
	if act.User.Role != domain.UserRoleAdmin {
		writeJSON(w, http.StatusOK, newPageResponse([]domain.User{*act.User}, ""))
		return
	}
	if s.userAdmin == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "user administration store is not available")
		return
	}
	users, nextCursor, err := s.userAdmin.ListUsers(ctx, cursor, limit)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newPageResponse(users, nextCursor))
}

type createUserRequest struct {
	Username    string          `json:"username"`
	Email       string          `json:"email"`
	DisplayName string          `json:"display_name"`
	Password    string          `json:"password"`
	Role        domain.UserRole `json:"role"`
	IsActive    *bool           `json:"is_active"`
}

func (s *Router) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	act, _ := actorFromContext(ctx)
	var req createUserRequest
	if err := decodeJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	username := strings.TrimSpace(req.Username)
	email := strings.TrimSpace(req.Email)
	if !validSlugRe.MatchString(username) {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid username")
		return
	}
	if email == "" || !strings.Contains(email, "@") {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "valid email is required")
		return
	}
	displayName := strings.TrimSpace(req.DisplayName)
	if displayName == "" {
		displayName = username
	}
	role := req.Role
	if role == "" {
		role = domain.UserRoleMember
	}
	if !role.Valid() {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid user role")
		return
	}
	isActive := true
	if req.IsActive != nil {
		isActive = *req.IsActive
	}

	var pwHash *string
	if req.Password != "" {
		hashed, err := auth.HashPassword(req.Password)
		if err != nil {
			mapAndWriteError(w, r, err)
			return
		}
		pwHash = &hashed
	}

	now := domain.FormatUTC(s.nowFn())
	u := &domain.User{
		ID:                domain.MustNewID(),
		Username:          username,
		Email:             email,
		DisplayName:       displayName,
		PasswordHash:      pwHash,
		Role:              role,
		IsActive:          isActive,
		SSHPublicKeysJSON: "[]",
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := s.store.CreateUser(ctx, u); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	_ = s.store.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:           domain.MustNewID(),
		ActorUserID:  strPtrIfNonEmpty(act.UserID()),
		EventType:    "user.created",
		Severity:     domain.AuditSeverityInfo,
		ResourceType: "user",
		ResourceID:   &u.ID,
		Outcome:      domain.AuditOutcomeSucceeded,
		ClientIP:     strPtrIfNonEmpty(clientIP(r)),
		RequestID:    strPtrIfNonEmpty(auth.RequestIDFromContext(ctx)),
		MetadataJSON: mustMarshalJSONObject(map[string]any{"username": u.Username, "role": u.Role}),
		CreatedAt:    now,
	})
	writeJSON(w, http.StatusCreated, u)
}

func (s *Router) handleGetUser(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	act, _ := actorFromContext(ctx)
	userID := strings.TrimSpace(chi.URLParam(r, "user_id"))
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human user required")
		return
	}
	if act.User.Role != domain.UserRoleAdmin && act.User.ID != userID {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "cannot inspect another user's profile")
		return
	}
	u, err := s.store.GetUserByID(ctx, userID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, u)
}

type patchUserRequest struct {
	DisplayName *string          `json:"display_name"`
	Email       *string          `json:"email"`
	Role        *domain.UserRole `json:"role"`
	IsActive    *bool            `json:"is_active"`
	Status      *string          `json:"status"` // "active" | "disabled"
}

func (s *Router) handlePatchUser(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	act, _ := actorFromContext(ctx)
	userID := strings.TrimSpace(chi.URLParam(r, "user_id"))
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human user required")
		return
	}
	isAdmin := act.User.Role == domain.UserRoleAdmin
	if !isAdmin && act.User.ID != userID {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "cannot modify another user")
		return
	}

	var req patchUserRequest
	if err := decodeJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	if !isAdmin && (req.Role != nil || req.IsActive != nil || req.Status != nil) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "only administrators can modify user role or active status")
		return
	}

	u, err := s.store.GetUserByID(ctx, userID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if req.DisplayName != nil {
		trimmed := strings.TrimSpace(*req.DisplayName)
		if trimmed == "" {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "display_name cannot be empty")
			return
		}
		u.DisplayName = trimmed
	}
	if req.Email != nil {
		email := strings.TrimSpace(*req.Email)
		if email == "" || !strings.Contains(email, "@") {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid email address")
			return
		}
		u.Email = email
	}
	if req.Role != nil {
		if !req.Role.Valid() {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid user role")
			return
		}
		u.Role = *req.Role
	}
	if req.IsActive != nil {
		u.IsActive = *req.IsActive
	}
	if req.Status != nil {
		switch strings.ToLower(strings.TrimSpace(*req.Status)) {
		case "active":
			u.IsActive = true
		case "disabled", "inactive":
			u.IsActive = false
		default:
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "status must be active or disabled")
			return
		}
	}
	u.UpdatedAt = domain.FormatUTC(s.nowFn())
	if err := s.store.UpdateUser(ctx, u); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if !u.IsActive && s.sessionSvc != nil {
		_ = s.sessionSvc.LogoutAll(ctx, u.ID)
	}
	writeJSON(w, http.StatusOK, u)
}

func (s *Router) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	act, _ := actorFromContext(ctx)
	if s.userAdmin == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "user administration store is not available")
		return
	}
	userID := strings.TrimSpace(chi.URLParam(r, "user_id"))
	if act.User != nil && act.User.ID == userID {
		writeProblem(w, r, http.StatusConflict, "CONFLICT", "administrators cannot delete their own active account")
		return
	}
	if s.sessionSvc != nil {
		_ = s.sessionSvc.LogoutAll(ctx, userID)
	}
	if err := s.userAdmin.DeleteUser(ctx, userID); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	_ = s.store.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:           domain.MustNewID(),
		ActorUserID:  strPtrIfNonEmpty(act.UserID()),
		EventType:    "user.deleted",
		Severity:     domain.AuditSeverityWarning,
		ResourceType: "user",
		ResourceID:   &userID,
		Outcome:      domain.AuditOutcomeSucceeded,
		ClientIP:     strPtrIfNonEmpty(clientIP(r)),
		RequestID:    strPtrIfNonEmpty(auth.RequestIDFromContext(ctx)),
		MetadataJSON: "{}",
		CreatedAt:    domain.FormatUTC(s.nowFn()),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"deleted": true,
		"user_id": userID,
	})
}

type updatePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

func (s *Router) handleUpdateUserPassword(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	act, _ := actorFromContext(ctx)
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human user required")
		return
	}
	if s.userAdmin == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "user administration store is not available")
		return
	}
	userID := strings.TrimSpace(chi.URLParam(r, "user_id"))
	isAdmin := act.User.Role == domain.UserRoleAdmin
	if !isAdmin && act.User.ID != userID {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "cannot update password for another user")
		return
	}

	var req updatePasswordRequest
	if err := decodeJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if req.NewPassword == "" {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "new_password is required")
		return
	}

	u, err := s.store.GetUserByID(ctx, userID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	// Non-admin self updates must verify current_password.
	if !isAdmin {
		if u.PasswordHash == nil || *u.PasswordHash == "" || !auth.VerifyPassword(*u.PasswordHash, req.CurrentPassword) {
			writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "current_password verification failed")
			return
		}
	}

	hashed, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	now := domain.FormatUTC(s.nowFn())
	if err := s.userAdmin.UpdateUserPasswordHash(ctx, userID, &hashed, now); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	_ = s.store.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:           domain.MustNewID(),
		ActorUserID:  strPtrIfNonEmpty(act.UserID()),
		EventType:    "user.password_updated",
		Severity:     domain.AuditSeverityInfo,
		ResourceType: "user",
		ResourceID:   &userID,
		Outcome:      domain.AuditOutcomeSucceeded,
		ClientIP:     strPtrIfNonEmpty(clientIP(r)),
		RequestID:    strPtrIfNonEmpty(auth.RequestIDFromContext(ctx)),
		MetadataJSON: "{}",
		CreatedAt:    now,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"updated": true,
		"user_id": userID,
	})
}

// --- SSH Public Keys (/me/ssh-keys & /users/{user_id}/ssh-keys) ---

func (s *Router) handleListMySSHKeys(w http.ResponseWriter, r *http.Request) {
	act, _ := actorFromContext(r.Context())
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human user required")
		return
	}
	s.listSSHKeysForUser(w, r, act.User.ID)
}

func (s *Router) handleAddMySSHKey(w http.ResponseWriter, r *http.Request) {
	act, _ := actorFromContext(r.Context())
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human user required")
		return
	}
	s.addSSHKeyForUser(w, r, act.User.ID)
}

func (s *Router) handleDeleteMySSHKey(w http.ResponseWriter, r *http.Request) {
	act, _ := actorFromContext(r.Context())
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human user required")
		return
	}
	s.deleteSSHKeyForUser(w, r, act.User.ID)
}

func (s *Router) handleListUserSSHKeys(w http.ResponseWriter, r *http.Request) {
	act, _ := actorFromContext(r.Context())
	userID := strings.TrimSpace(chi.URLParam(r, "user_id"))
	if act.User == nil || (act.User.Role != domain.UserRoleAdmin && act.User.ID != userID) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "cannot inspect another user's SSH keys")
		return
	}
	s.listSSHKeysForUser(w, r, userID)
}

func (s *Router) handleAddUserSSHKey(w http.ResponseWriter, r *http.Request) {
	act, _ := actorFromContext(r.Context())
	userID := strings.TrimSpace(chi.URLParam(r, "user_id"))
	if act.User == nil || (act.User.Role != domain.UserRoleAdmin && act.User.ID != userID) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "cannot modify another user's SSH keys")
		return
	}
	s.addSSHKeyForUser(w, r, userID)
}

func (s *Router) handleDeleteUserSSHKey(w http.ResponseWriter, r *http.Request) {
	act, _ := actorFromContext(r.Context())
	userID := strings.TrimSpace(chi.URLParam(r, "user_id"))
	if act.User == nil || (act.User.Role != domain.UserRoleAdmin && act.User.ID != userID) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "cannot delete another user's SSH keys")
		return
	}
	s.deleteSSHKeyForUser(w, r, userID)
}

func parseUserSSHKeys(raw string) []domain.SSHPublicKey {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "[]" {
		return []domain.SSHPublicKey{}
	}
	var keys []domain.SSHPublicKey
	if err := json.Unmarshal([]byte(trimmed), &keys); err != nil {
		return []domain.SSHPublicKey{}
	}
	if keys == nil {
		return []domain.SSHPublicKey{}
	}
	return keys
}

func (s *Router) listSSHKeysForUser(w http.ResponseWriter, r *http.Request, userID string) {
	u, err := s.store.GetUserByID(r.Context(), userID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	keys := parseUserSSHKeys(u.SSHPublicKeysJSON)
	writeJSON(w, http.StatusOK, newPageResponse(keys, ""))
}

type addSSHKeyRequest struct {
	Title     string `json:"title"`
	PublicKey string `json:"public_key"`
}

func (s *Router) addSSHKeyForUser(w http.ResponseWriter, r *http.Request, userID string) {
	ctx := r.Context()
	if s.userAdmin == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "user administration store is not available")
		return
	}
	var req addSSHKeyRequest
	if err := decodeJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	rawKey := strings.TrimSpace(req.PublicKey)
	if rawKey == "" {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "public_key is required")
		return
	}
	pub, comment, _, _, err := ssh.ParseAuthorizedKey([]byte(rawKey))
	if err != nil {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", fmt.Sprintf("invalid SSH public key: %v", err))
		return
	}
	if pub.Type() == ssh.KeyAlgoDSA || strings.EqualFold(pub.Type(), "ssh-dss") {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "insecure ssh-dss (DSA) keys are not allowed")
		return
	}

	fingerprint := ssh.FingerprintSHA256(pub)
	if existing, fErr := s.store.GetUserBySSHKeyFingerprint(ctx, fingerprint); fErr == nil && existing != nil {
		writeProblem(w, r, http.StatusConflict, "CONFLICT", "SSH key fingerprint is already registered")
		return
	}

	u, err := s.store.GetUserByID(ctx, userID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	keys := parseUserSSHKeys(u.SSHPublicKeysJSON)
	for _, k := range keys {
		if k.FingerprintSHA256 == fingerprint {
			writeProblem(w, r, http.StatusConflict, "CONFLICT", "SSH key already exists on user")
			return
		}
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = strings.TrimSpace(comment)
	}
	if title == "" {
		title = pub.Type()
	}
	now := domain.FormatUTC(s.nowFn())
	newKey := domain.SSHPublicKey{
		ID:                domain.MustNewID(),
		Title:             title,
		FingerprintSHA256: fingerprint,
		PublicKey:         strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub))),
		CreatedAt:         now,
	}
	keys = append(keys, newKey)
	encoded, err := json.Marshal(keys)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if err := s.userAdmin.UpdateUserSSHKeys(ctx, userID, string(encoded), now); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, newKey)
}

func (s *Router) deleteSSHKeyForUser(w http.ResponseWriter, r *http.Request, userID string) {
	ctx := r.Context()
	if s.userAdmin == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "user administration store is not available")
		return
	}
	keyID := strings.TrimSpace(chi.URLParam(r, "key_id"))
	if keyID == "" {
		keyID = strings.TrimSpace(r.URL.Query().Get("id"))
	}
	if keyID == "" {
		keyID = strings.TrimSpace(r.URL.Query().Get("fingerprint"))
	}
	if keyID == "" {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "ssh key id or fingerprint is required")
		return
	}

	u, err := s.store.GetUserByID(ctx, userID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	keys := parseUserSSHKeys(u.SSHPublicKeysJSON)
	remaining := make([]domain.SSHPublicKey, 0, len(keys))
	found := false
	for _, k := range keys {
		if k.ID == keyID || k.FingerprintSHA256 == keyID {
			found = true
			continue
		}
		remaining = append(remaining, k)
	}
	if !found {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "SSH key not found")
		return
	}
	encoded, err := json.Marshal(remaining)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	now := domain.FormatUTC(s.nowFn())
	if err := s.userAdmin.UpdateUserSSHKeys(ctx, userID, string(encoded), now); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"deleted": true,
		"key_id":  keyID,
	})
}

// --- Human Personal Access Tokens (/api/v1/tokens/pat) ---

type mintPATRequest struct {
	RepoID     *string        `json:"repo_id"`
	Scopes     []domain.Scope `json:"scopes"`
	TTLSeconds int64          `json:"ttl_seconds"`
	TTL        string         `json:"ttl"`
}

func (s *Router) handleListUserPATs(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	act, _ := actorFromContext(ctx)
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human user required")
		return
	}
	if s.quotaStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "PAT store is not available")
		return
	}
	pats, err := s.quotaStore.ListUserPATs(ctx, act.User.ID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newPageResponse(pats, ""))
}

func (s *Router) handleMintUserPAT(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	act, _ := actorFromContext(ctx)
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human user required")
		return
	}
	var req mintPATRequest
	if err := decodeOptionalJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	var ttl time.Duration
	if req.TTLSeconds > 0 {
		ttl = time.Duration(req.TTLSeconds) * time.Second
	} else if strings.TrimSpace(req.TTL) != "" {
		parsed, err := time.ParseDuration(strings.TrimSpace(req.TTL))
		if err != nil || parsed <= 0 {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid ttl duration")
			return
		}
		ttl = parsed
	} else {
		ttl = 30 * 24 * time.Hour
	}

	res, err := s.tokens.MintCapabilityToken(ctx, auth.MintTokenRequest{
		TokenKind:  domain.TokenKindHumanCLIPAT,
		OperatorID: act.User.ID,
		RepoID:     strPtrOpt(req.RepoID),
		Scopes:     req.Scopes,
		TTL:        ttl,
		Audit: auth.AuditMeta{
			ClientIP:  clientIP(r),
			RequestID: auth.RequestIDFromContext(ctx),
		},
	})
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"token_id":        res.Token.ID,
		"plaintext_token": res.PlaintextToken,
		"token_hint":      res.Token.TokenHint,
		"operator_id":     res.Token.OperatorID,
		"repo_id":         res.Token.RepoID,
		"expires_at":      res.Token.ExpiresAt,
		"created_at":      res.Token.CreatedAt,
		"token":           res.Token,
	})
}

func (s *Router) handleRevokeUserPAT(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	act, _ := actorFromContext(ctx)
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human user required")
		return
	}
	tokenID := strings.TrimSpace(chi.URLParam(r, "token_id"))
	tok, err := s.store.GetTokenByID(ctx, tokenID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if tok.TokenKind != domain.TokenKindHumanCLIPAT {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "personal access token not found")
		return
	}
	if tok.OperatorID != act.User.ID && act.User.Role != domain.UserRoleAdmin {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "cannot revoke another user's personal access token")
		return
	}
	if err := s.tokens.RevokeToken(ctx, act.User.ID, tokenID, auth.AuditMeta{
		ClientIP:  clientIP(r),
		RequestID: auth.RequestIDFromContext(ctx),
	}); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"revoked":  true,
		"token_id": tokenID,
	})
}

// --- Agent Identity Mutation (PATCH /api/v1/agents/{agent_id}) ---

type patchAgentRequest struct {
	Status        *string           `json:"status"` // "active" | "disabled"
	IsActive      *bool             `json:"is_active"`
	DisplayName   *string           `json:"display_name"`
	DefaultModel  *string           `json:"default_model"`
	RuntimeFamily *string           `json:"runtime_family"`
	AgentKind     *domain.AgentKind `json:"agent_kind"`
	AgentCardJSON *string           `json:"agent_card_json"`
	AgentCard     any               `json:"agent_card"`
	PublicKeyPEM  *string           `json:"public_key_pem"`
}

func (s *Router) handlePatchAgent(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	act, _ := actorFromContext(ctx)
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human user required")
		return
	}
	if s.agentAdmin == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "agent administration store is not available")
		return
	}
	agentID := strings.TrimSpace(chi.URLParam(r, "agent_id"))
	agent, err := s.store.GetAgentIdentityByID(ctx, agentID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if act.User.Role != domain.UserRoleAdmin && (agent.OwnerUserID == nil || *agent.OwnerUserID != act.User.ID) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "only agent owner or admin can update agent identity")
		return
	}

	var req patchAgentRequest
	if err := decodeJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	if req.Status != nil {
		switch strings.ToLower(strings.TrimSpace(*req.Status)) {
		case "active":
			agent.IsActive = true
		case "disabled", "inactive":
			agent.IsActive = false
		default:
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "status must be active or disabled")
			return
		}
	}
	if req.IsActive != nil {
		agent.IsActive = *req.IsActive
	}
	if req.DisplayName != nil {
		dn := strings.TrimSpace(*req.DisplayName)
		if dn == "" {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "display_name cannot be empty")
			return
		}
		agent.DisplayName = dn
	}
	if req.DefaultModel != nil {
		agent.DefaultModel = strPtrOpt(req.DefaultModel)
	}
	if req.RuntimeFamily != nil {
		if rf := strings.TrimSpace(*req.RuntimeFamily); rf != "" {
			agent.RuntimeFamily = rf
		}
	}
	if req.AgentKind != nil {
		if !req.AgentKind.Valid() {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid agent_kind")
			return
		}
		agent.AgentKind = *req.AgentKind
	}
	if req.AgentCardJSON != nil {
		rawCard := strings.TrimSpace(*req.AgentCardJSON)
		if rawCard == "" {
			rawCard = "{}"
		}
		if !json.Valid([]byte(rawCard)) {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "agent_card_json must be valid JSON")
			return
		}
		agent.AgentCardJSON = rawCard
	} else if req.AgentCard != nil {
		agent.AgentCardJSON = mustMarshalJSONObject(req.AgentCard)
	}
	if req.PublicKeyPEM != nil {
		agent.PublicKeyPEM = strPtrOpt(req.PublicKeyPEM)
	}

	agent.UpdatedAt = domain.FormatUTC(s.nowFn())
	if err := s.agentAdmin.UpdateAgentIdentity(ctx, agent); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	_ = s.store.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:           domain.MustNewID(),
		ActorUserID:  &act.User.ID,
		ActorAgentID: &agent.ID,
		EventType:    "agent.updated",
		Severity:     domain.AuditSeverityInfo,
		ResourceType: "agent_identity",
		ResourceID:   &agent.ID,
		Outcome:      domain.AuditOutcomeSucceeded,
		ClientIP:     strPtrIfNonEmpty(clientIP(r)),
		RequestID:    strPtrIfNonEmpty(auth.RequestIDFromContext(ctx)),
		MetadataJSON: mustMarshalJSONObject(map[string]any{"is_active": agent.IsActive, "display_name": agent.DisplayName}),
		CreatedAt:    agent.UpdatedAt,
	})
	writeJSON(w, http.StatusOK, agent)
}
