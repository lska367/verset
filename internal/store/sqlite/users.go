package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/lska367/verset/internal/domain"
)

const userColumns = `
	id, username, email, display_name, password_hash,
	role, is_active, ssh_public_keys_json, created_at, updated_at`

func scanUser(sc rowScanner) (*domain.User, error) {
	var (
		u            domain.User
		passwordHash sql.NullString
		role         string
		isActive     int
	)
	err := sc.Scan(
		&u.ID,
		&u.Username,
		&u.Email,
		&u.DisplayName,
		&passwordHash,
		&role,
		&isActive,
		&u.SSHPublicKeysJSON,
		&u.CreatedAt,
		&u.UpdatedAt,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	u.PasswordHash = strPtr(passwordHash)
	u.Role = domain.UserRole(role)
	u.IsActive = isActive == 1
	return &u, nil
}

// CreateUser inserts a new human user record.
func (s *Store) CreateUser(ctx context.Context, user *domain.User) error {
	if user == nil || strings.TrimSpace(user.ID) == "" || strings.TrimSpace(user.Username) == "" || strings.TrimSpace(user.Email) == "" {
		return fmt.Errorf("%w: user id, username, and email are required", domain.ErrInvalidInput)
	}
	if !user.Role.Valid() {
		return fmt.Errorf("%w: invalid user role %q", domain.ErrInvalidInput, user.Role)
	}
	_, err := s.w().ExecContext(ctx, `
		INSERT INTO users (
			id, username, email, display_name, password_hash,
			role, is_active, ssh_public_keys_json, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		user.ID,
		user.Username,
		user.Email,
		user.DisplayName,
		nullStr(user.PasswordHash),
		string(user.Role),
		boolToInt(user.IsActive),
		defaultJSONArray(user.SSHPublicKeysJSON),
		user.CreatedAt,
		user.UpdatedAt,
	)
	return mapErr(err)
}

// GetUserByID fetches a user by UUIDv7 primary key.
func (s *Store) GetUserByID(ctx context.Context, id string) (*domain.User, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE id = ?`, id)
	return scanUser(row)
}

// GetUserByUsername fetches a user by unique username slug.
func (s *Store) GetUserByUsername(ctx context.Context, username string) (*domain.User, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE username = ?`, username)
	return scanUser(row)
}

// GetUserByEmail fetches a user by unique email address.
func (s *Store) GetUserByEmail(ctx context.Context, email string) (*domain.User, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE email = ?`, email)
	return scanUser(row)
}

// GetUserBySSHKeyFingerprint resolves an active user matching the given SSH key fingerprint
// inside ssh_public_keys_json, supporting object entries ($.fingerprint / $.fingerprint_sha256)
// as well as plain string entries.
func (s *Store) GetUserBySSHKeyFingerprint(ctx context.Context, fingerprint string) (*domain.User, error) {
	fp := strings.TrimSpace(fingerprint)
	if fp == "" {
		return nil, domain.ErrNotFound
	}
	row := s.r().QueryRowContext(ctx, `
		SELECT DISTINCT
			u.id, u.username, u.email, u.display_name, u.password_hash,
			u.role, u.is_active, u.ssh_public_keys_json, u.created_at, u.updated_at
		FROM users u, json_each(u.ssh_public_keys_json) k
		WHERE u.is_active = 1
		  AND (
		      (k.type = 'object' AND (
		          json_extract(k.value, '$.fingerprint') = ?
		          OR json_extract(k.value, '$.fingerprint_sha256') = ?
		      ))
		      OR (k.type = 'text' AND k.value = ?)
		  )
		ORDER BY u.id ASC
		LIMIT 1`,
		fp, fp, fp,
	)
	return scanUser(row)
}

// UpdateUser updates mutable user attributes by ID.
func (s *Store) UpdateUser(ctx context.Context, user *domain.User) error {
	if user == nil || strings.TrimSpace(user.ID) == "" {
		return fmt.Errorf("%w: user id is required", domain.ErrInvalidInput)
	}
	if !user.Role.Valid() {
		return fmt.Errorf("%w: invalid user role %q", domain.ErrInvalidInput, user.Role)
	}
	res, err := s.w().ExecContext(ctx, `
		UPDATE users SET
			username = ?,
			email = ?,
			display_name = ?,
			password_hash = ?,
			role = ?,
			is_active = ?,
			ssh_public_keys_json = ?,
			updated_at = ?
		WHERE id = ?`,
		user.Username,
		user.Email,
		user.DisplayName,
		nullStr(user.PasswordHash),
		string(user.Role),
		boolToInt(user.IsActive),
		defaultJSONArray(user.SSHPublicKeysJSON),
		user.UpdatedAt,
		user.ID,
	)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}

// ListUsers returns cursor-paginated users ordered newest-first by UUIDv7 ID.
func (s *Store) ListUsers(ctx context.Context, cursor string, limit int) ([]domain.User, string, error) {
	lim := clampLimit(limit)
	var (
		rows *sql.Rows
		err  error
	)
	if cursor != "" {
		rows, err = s.r().QueryContext(ctx, `
			SELECT `+userColumns+`
			FROM users
			WHERE id < ?
			ORDER BY id DESC
			LIMIT ?`, cursor, lim+1)
	} else {
		rows, err = s.r().QueryContext(ctx, `
			SELECT `+userColumns+`
			FROM users
			ORDER BY id DESC
			LIMIT ?`, lim+1)
	}
	if err != nil {
		return nil, "", mapErr(err)
	}
	defer rows.Close()

	var items []domain.User
	for rows.Next() {
		item, err := scanUser(rows)
		if err != nil {
			return nil, "", err
		}
		items = append(items, *item)
	}
	if err := rows.Err(); err != nil {
		return nil, "", mapErr(err)
	}

	nextCursor := ""
	if len(items) > lim {
		items = items[:lim]
		nextCursor = items[lim-1].ID
	}
	return items, nextCursor, nil
}

// DeleteUser removes a user record by ID.
func (s *Store) DeleteUser(ctx context.Context, userID string) error {
	if strings.TrimSpace(userID) == "" {
		return fmt.Errorf("%w: user id is required", domain.ErrInvalidInput)
	}
	res, err := s.w().ExecContext(ctx, `DELETE FROM users WHERE id = ?`, userID)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}

// UpdateUserPasswordHash replaces a user's stored password hash.
func (s *Store) UpdateUserPasswordHash(ctx context.Context, userID string, passwordHash *string, updatedAt string) error {
	if strings.TrimSpace(userID) == "" {
		return fmt.Errorf("%w: user id is required", domain.ErrInvalidInput)
	}
	if strings.TrimSpace(updatedAt) == "" {
		updatedAt = domain.NowUTC()
	}
	res, err := s.w().ExecContext(ctx, `
		UPDATE users
		SET password_hash = ?, updated_at = ?
		WHERE id = ?`,
		nullStr(passwordHash), updatedAt, userID,
	)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}

// UpdateUserSSHKeys replaces a user's serialized SSH public keys JSON array.
func (s *Store) UpdateUserSSHKeys(ctx context.Context, userID string, sshPublicKeysJSON string, updatedAt string) error {
	if strings.TrimSpace(userID) == "" {
		return fmt.Errorf("%w: user id is required", domain.ErrInvalidInput)
	}
	if strings.TrimSpace(updatedAt) == "" {
		updatedAt = domain.NowUTC()
	}
	res, err := s.w().ExecContext(ctx, `
		UPDATE users
		SET ssh_public_keys_json = ?, updated_at = ?
		WHERE id = ?`,
		defaultJSONArray(sshPublicKeysJSON), updatedAt, userID,
	)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}
