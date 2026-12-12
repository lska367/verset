package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/verset-dev/verset/internal/domain"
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
