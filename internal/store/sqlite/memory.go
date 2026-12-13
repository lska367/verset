package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/lska367/verset/internal/domain"
)

const repoMemoryColumns = `
	memory_id, repo_id, key, category, content,
	source_run_id, updated_by, created_at, updated_at`

func scanRepoMemoryEntry(sc rowScanner) (*domain.RepoMemoryEntry, error) {
	var e domain.RepoMemoryEntry
	err := sc.Scan(
		&e.MemoryID,
		&e.RepoID,
		&e.Key,
		&e.Category,
		&e.Content,
		&e.SourceRunID,
		&e.UpdatedBy,
		&e.CreatedAt,
		&e.UpdatedAt,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	return &e, nil
}

// UpsertRepoMemoryEntry inserts or updates a persistent memory entry keyed by (repo_id, key),
// updating entry.MemoryID to the persisted memory_id via RETURNING.
func (s *Store) UpsertRepoMemoryEntry(ctx context.Context, entry *domain.RepoMemoryEntry) error {
	if entry == nil ||
		strings.TrimSpace(entry.MemoryID) == "" ||
		strings.TrimSpace(entry.RepoID) == "" ||
		strings.TrimSpace(entry.Key) == "" {
		return fmt.Errorf("%w: memory_id, repo_id, and key are required", domain.ErrInvalidInput)
	}
	category := entry.Category
	if strings.TrimSpace(category) == "" {
		category = "general"
	}
	now := domain.NowUTC()
	createdAt := entry.CreatedAt
	if strings.TrimSpace(createdAt) == "" {
		createdAt = now
	}
	updatedAt := entry.UpdatedAt
	if strings.TrimSpace(updatedAt) == "" {
		updatedAt = now
	}

	err := s.w().QueryRowContext(ctx, `
		INSERT INTO repo_memory_entries (
			memory_id, repo_id, key, category, content,
			source_run_id, updated_by, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (repo_id, key) DO UPDATE SET
			category = excluded.category,
			content = excluded.content,
			source_run_id = excluded.source_run_id,
			updated_by = excluded.updated_by,
			updated_at = excluded.updated_at
		RETURNING memory_id`,
		entry.MemoryID,
		entry.RepoID,
		entry.Key,
		category,
		entry.Content,
		entry.SourceRunID,
		entry.UpdatedBy,
		createdAt,
		updatedAt,
	).Scan(&entry.MemoryID)
	return mapErr(err)
}

// GetRepoMemoryEntry retrieves a single repo memory entry by (repo_id, key).
func (s *Store) GetRepoMemoryEntry(ctx context.Context, repoID, key string) (*domain.RepoMemoryEntry, error) {
	row := s.r().QueryRowContext(ctx, `
		SELECT `+repoMemoryColumns+`
		FROM repo_memory_entries
		WHERE repo_id = ? AND key = ?`, repoID, key)
	return scanRepoMemoryEntry(row)
}

// ListRepoMemoryEntries lists memory entries for repoID, optionally filtered by category,
// ordered most-recently-updated first.
func (s *Store) ListRepoMemoryEntries(ctx context.Context, repoID string, category string) ([]domain.RepoMemoryEntry, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if strings.TrimSpace(category) != "" {
		rows, err = s.r().QueryContext(ctx, `
			SELECT `+repoMemoryColumns+`
			FROM repo_memory_entries
			WHERE repo_id = ? AND category = ?
			ORDER BY updated_at DESC, memory_id DESC`, repoID, category)
	} else {
		rows, err = s.r().QueryContext(ctx, `
			SELECT `+repoMemoryColumns+`
			FROM repo_memory_entries
			WHERE repo_id = ?
			ORDER BY updated_at DESC, memory_id DESC`, repoID)
	}
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []domain.RepoMemoryEntry
	for rows.Next() {
		item, err := scanRepoMemoryEntry(rows)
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

// DeleteRepoMemoryEntry removes a repo memory entry by (repo_id, key).
func (s *Store) DeleteRepoMemoryEntry(ctx context.Context, repoID, key string) error {
	if strings.TrimSpace(repoID) == "" || strings.TrimSpace(key) == "" {
		return fmt.Errorf("%w: repo_id and key are required", domain.ErrInvalidInput)
	}
	res, err := s.w().ExecContext(ctx, `
		DELETE FROM repo_memory_entries WHERE repo_id = ? AND key = ?`,
		repoID, key,
	)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}
