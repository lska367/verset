package sqlite

import (
	"context"
	"fmt"
	"strings"

	"github.com/lska367/verset/internal/domain"
)

const idempotencyColumns = `
	cache_key, method, path, request_hash, status_code,
	content_type, response_body, expires_at, created_at`

func scanIdempotencyRecord(sc rowScanner) (*domain.IdempotencyRecord, error) {
	var rec domain.IdempotencyRecord
	err := sc.Scan(
		&rec.CacheKey,
		&rec.Method,
		&rec.Path,
		&rec.RequestHash,
		&rec.StatusCode,
		&rec.ContentType,
		&rec.ResponseBody,
		&rec.ExpiresAt,
		&rec.CreatedAt,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	if rec.ResponseBody == nil {
		rec.ResponseBody = []byte{}
	}
	return &rec, nil
}

// CreateIdempotencyRecord inserts a new cached idempotency response (failing with ErrConflict if cache_key exists).
func (s *Store) CreateIdempotencyRecord(ctx context.Context, rec *domain.IdempotencyRecord) error {
	if rec == nil ||
		strings.TrimSpace(rec.CacheKey) == "" ||
		strings.TrimSpace(rec.Method) == "" ||
		strings.TrimSpace(rec.Path) == "" ||
		strings.TrimSpace(rec.RequestHash) == "" ||
		strings.TrimSpace(rec.ExpiresAt) == "" {
		return fmt.Errorf("%w: cache_key, method, path, request_hash, and expires_at are required", domain.ErrInvalidInput)
	}
	contentType := rec.ContentType
	if strings.TrimSpace(contentType) == "" {
		contentType = "application/json"
	}
	body := rec.ResponseBody
	if body == nil {
		body = []byte{}
	}
	createdAt := rec.CreatedAt
	if strings.TrimSpace(createdAt) == "" {
		createdAt = domain.NowUTC()
	}

	_, err := s.w().ExecContext(ctx, `
		INSERT INTO idempotency_records (
			cache_key, method, path, request_hash, status_code,
			content_type, response_body, expires_at, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.CacheKey,
		rec.Method,
		rec.Path,
		rec.RequestHash,
		rec.StatusCode,
		contentType,
		body,
		rec.ExpiresAt,
		createdAt,
	)
	return mapErr(err)
}

// GetIdempotencyRecord retrieves an idempotency record by cache_key.
func (s *Store) GetIdempotencyRecord(ctx context.Context, cacheKey string) (*domain.IdempotencyRecord, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+idempotencyColumns+` FROM idempotency_records WHERE cache_key = ?`, cacheKey)
	return scanIdempotencyRecord(row)
}

// UpsertIdempotencyRecord inserts or replaces an idempotency cache record by cache_key.
func (s *Store) UpsertIdempotencyRecord(ctx context.Context, rec *domain.IdempotencyRecord) error {
	if rec == nil ||
		strings.TrimSpace(rec.CacheKey) == "" ||
		strings.TrimSpace(rec.Method) == "" ||
		strings.TrimSpace(rec.Path) == "" ||
		strings.TrimSpace(rec.RequestHash) == "" ||
		strings.TrimSpace(rec.ExpiresAt) == "" {
		return fmt.Errorf("%w: cache_key, method, path, request_hash, and expires_at are required", domain.ErrInvalidInput)
	}
	contentType := rec.ContentType
	if strings.TrimSpace(contentType) == "" {
		contentType = "application/json"
	}
	body := rec.ResponseBody
	if body == nil {
		body = []byte{}
	}
	createdAt := rec.CreatedAt
	if strings.TrimSpace(createdAt) == "" {
		createdAt = domain.NowUTC()
	}

	_, err := s.w().ExecContext(ctx, `
		INSERT INTO idempotency_records (
			cache_key, method, path, request_hash, status_code,
			content_type, response_body, expires_at, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (cache_key) DO UPDATE SET
			method = excluded.method,
			path = excluded.path,
			request_hash = excluded.request_hash,
			status_code = excluded.status_code,
			content_type = excluded.content_type,
			response_body = excluded.response_body,
			expires_at = excluded.expires_at,
			created_at = excluded.created_at`,
		rec.CacheKey,
		rec.Method,
		rec.Path,
		rec.RequestHash,
		rec.StatusCode,
		contentType,
		body,
		rec.ExpiresAt,
		createdAt,
	)
	return mapErr(err)
}

// DeleteExpiredIdempotencyRecords removes all records with expires_at <= nowUTC and returns the deleted count.
func (s *Store) DeleteExpiredIdempotencyRecords(ctx context.Context, nowUTC string) (int64, error) {
	if strings.TrimSpace(nowUTC) == "" {
		nowUTC = domain.NowUTC()
	}
	res, err := s.w().ExecContext(ctx, `DELETE FROM idempotency_records WHERE expires_at <= ?`, nowUTC)
	if err != nil {
		return 0, mapErr(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("sqlite: rows affected: %w", err)
	}
	return n, nil
}
