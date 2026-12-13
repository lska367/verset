package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/lska367/verset/internal/domain"
)

const sessionColumns = `
	session_id, user_id, token_hash, csrf_token, user_agent, ip_addr,
	expires_at, revoked_at, created_at`

func scanSession(sc rowScanner) (*domain.UserSession, error) {
	var (
		us        domain.UserSession
		revokedAt sql.NullString
	)
	err := sc.Scan(
		&us.SessionID,
		&us.UserID,
		&us.TokenHash,
		&us.CSRFToken,
		&us.UserAgent,
		&us.IPAddr,
		&us.ExpiresAt,
		&revokedAt,
		&us.CreatedAt,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	us.RevokedAt = strPtr(revokedAt)
	return &us, nil
}

// CreateSession persists a new user login session.
func (s *Store) CreateSession(ctx context.Context, session *domain.UserSession) error {
	if session == nil ||
		strings.TrimSpace(session.SessionID) == "" ||
		strings.TrimSpace(session.UserID) == "" ||
		strings.TrimSpace(session.TokenHash) == "" ||
		strings.TrimSpace(session.CSRFToken) == "" ||
		strings.TrimSpace(session.ExpiresAt) == "" {
		return fmt.Errorf("%w: session_id, user_id, token_hash, csrf_token, and expires_at are required", domain.ErrInvalidInput)
	}
	createdAt := session.CreatedAt
	if strings.TrimSpace(createdAt) == "" {
		createdAt = domain.NowUTC()
	}
	_, err := s.w().ExecContext(ctx, `
		INSERT INTO user_sessions (
			session_id, user_id, token_hash, csrf_token, user_agent, ip_addr,
			expires_at, revoked_at, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		session.SessionID,
		session.UserID,
		session.TokenHash,
		session.CSRFToken,
		session.UserAgent,
		session.IPAddr,
		session.ExpiresAt,
		nullStr(session.RevokedAt),
		createdAt,
	)
	return mapErr(err)
}

// GetSessionByID fetches a user session by session_id.
func (s *Store) GetSessionByID(ctx context.Context, sessionID string) (*domain.UserSession, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+sessionColumns+` FROM user_sessions WHERE session_id = ?`, sessionID)
	return scanSession(row)
}

// GetSessionByTokenHash fetches a user session by unique SHA-256 token hash.
func (s *Store) GetSessionByTokenHash(ctx context.Context, tokenHash string) (*domain.UserSession, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+sessionColumns+` FROM user_sessions WHERE token_hash = ?`, tokenHash)
	return scanSession(row)
}

// ListSessionsByUser lists all sessions belonging to userID ordered newest-first.
func (s *Store) ListSessionsByUser(ctx context.Context, userID string) ([]domain.UserSession, error) {
	rows, err := s.r().QueryContext(ctx, `
		SELECT `+sessionColumns+`
		FROM user_sessions
		WHERE user_id = ?
		ORDER BY created_at DESC, session_id DESC`, userID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []domain.UserSession
	for rows.Next() {
		item, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *item)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

// RevokeSession marks a single user session revoked idempotently.
func (s *Store) RevokeSession(ctx context.Context, sessionID string, revokedAt string) error {
	if strings.TrimSpace(sessionID) == "" {
		return fmt.Errorf("%w: session_id is required", domain.ErrInvalidInput)
	}
	if strings.TrimSpace(revokedAt) == "" {
		revokedAt = domain.NowUTC()
	}
	res, err := s.w().ExecContext(ctx, `
		UPDATE user_sessions
		SET revoked_at = COALESCE(revoked_at, ?)
		WHERE session_id = ?`, revokedAt, sessionID,
	)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}

// RevokeAllUserSessions revokes all unrevoked sessions belonging to userID.
func (s *Store) RevokeAllUserSessions(ctx context.Context, userID string, revokedAt string) error {
	if strings.TrimSpace(userID) == "" {
		return fmt.Errorf("%w: user_id is required", domain.ErrInvalidInput)
	}
	if strings.TrimSpace(revokedAt) == "" {
		revokedAt = domain.NowUTC()
	}
	_, err := s.w().ExecContext(ctx, `
		UPDATE user_sessions
		SET revoked_at = COALESCE(revoked_at, ?)
		WHERE user_id = ? AND revoked_at IS NULL`, revokedAt, userID,
	)
	return mapErr(err)
}

// DeleteExpiredSessions deletes all sessions with expires_at <= nowUTC and returns the deleted row count.
func (s *Store) DeleteExpiredSessions(ctx context.Context, nowUTC string) (int64, error) {
	if strings.TrimSpace(nowUTC) == "" {
		nowUTC = domain.NowUTC()
	}
	res, err := s.w().ExecContext(ctx, `DELETE FROM user_sessions WHERE expires_at <= ?`, nowUTC)
	if err != nil {
		return 0, mapErr(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("sqlite: rows affected: %w", err)
	}
	return n, nil
}
