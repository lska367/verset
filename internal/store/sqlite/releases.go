package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/lska367/verset/internal/domain"
)

const releaseColumns = `
	release_id, repo_id, tag_name, target_commitish, name, body_markdown,
	is_draft, is_prerelease, is_immutable, attestation_blob_sha256,
	created_by_user_id, published_at, created_at, updated_at`

func scanRelease(sc rowScanner) (*domain.Release, error) {
	var (
		rel          domain.Release
		isDraft      int
		isPrerelease int
		isImmutable  int
		publishedAt  sql.NullString
	)
	err := sc.Scan(
		&rel.ReleaseID,
		&rel.RepoID,
		&rel.TagName,
		&rel.TargetCommitish,
		&rel.Name,
		&rel.BodyMarkdown,
		&isDraft,
		&isPrerelease,
		&isImmutable,
		&rel.AttestationBlobSHA256,
		&rel.CreatedByUserID,
		&publishedAt,
		&rel.CreatedAt,
		&rel.UpdatedAt,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	rel.IsDraft = isDraft == 1
	rel.IsPrerelease = isPrerelease == 1
	rel.IsImmutable = isImmutable == 1
	rel.PublishedAt = strPtr(publishedAt)
	return &rel, nil
}

// CreateRelease inserts a new repository release record.
func (s *Store) CreateRelease(ctx context.Context, rel *domain.Release) error {
	if rel == nil ||
		strings.TrimSpace(rel.ReleaseID) == "" ||
		strings.TrimSpace(rel.RepoID) == "" ||
		strings.TrimSpace(rel.TagName) == "" ||
		strings.TrimSpace(rel.Name) == "" ||
		strings.TrimSpace(rel.CreatedByUserID) == "" {
		return fmt.Errorf("%w: release_id, repo_id, tag_name, name, and created_by_user_id are required", domain.ErrInvalidInput)
	}
	_, err := s.w().ExecContext(ctx, `
		INSERT INTO releases (
			release_id, repo_id, tag_name, target_commitish, name, body_markdown,
			is_draft, is_prerelease, is_immutable, attestation_blob_sha256,
			created_by_user_id, published_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rel.ReleaseID,
		rel.RepoID,
		rel.TagName,
		rel.TargetCommitish,
		rel.Name,
		rel.BodyMarkdown,
		boolToInt(rel.IsDraft),
		boolToInt(rel.IsPrerelease),
		boolToInt(rel.IsImmutable),
		rel.AttestationBlobSHA256,
		rel.CreatedByUserID,
		nullStr(rel.PublishedAt),
		rel.CreatedAt,
		rel.UpdatedAt,
	)
	return mapErr(err)
}

// GetReleaseByID fetches a release by release_id.
func (s *Store) GetReleaseByID(ctx context.Context, releaseID string) (*domain.Release, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+releaseColumns+` FROM releases WHERE release_id = ?`, releaseID)
	return scanRelease(row)
}

// GetReleaseByTag fetches a release by (repo_id, tag_name).
func (s *Store) GetReleaseByTag(ctx context.Context, repoID, tagName string) (*domain.Release, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+releaseColumns+` FROM releases WHERE repo_id = ? AND tag_name = ?`, repoID, tagName)
	return scanRelease(row)
}

// ListReleasesByRepo lists repository releases newest-first with UUIDv7 keyset pagination.
func (s *Store) ListReleasesByRepo(ctx context.Context, repoID string, cursor string, limit int) ([]domain.Release, string, error) {
	lim := clampLimit(limit)
	clauses := []string{"repo_id = ?"}
	args := []any{repoID}
	if cursor != "" {
		clauses = append(clauses, "release_id < ?")
		args = append(args, cursor)
	}
	args = append(args, lim+1)

	query := `SELECT ` + releaseColumns + ` FROM releases WHERE ` + strings.Join(clauses, " AND ") + ` ORDER BY release_id DESC LIMIT ?`
	rows, err := s.r().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, "", mapErr(err)
	}
	defer rows.Close()

	var items []domain.Release
	for rows.Next() {
		item, err := scanRelease(rows)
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
		nextCursor = items[lim-1].ReleaseID
	}
	return items, nextCursor, nil
}

// UpdateRelease updates a mutable release. Returns domain.ErrReleaseImmutable if already locked immutable.
func (s *Store) UpdateRelease(ctx context.Context, rel *domain.Release) error {
	if rel == nil || strings.TrimSpace(rel.ReleaseID) == "" || strings.TrimSpace(rel.TagName) == "" || strings.TrimSpace(rel.Name) == "" {
		return fmt.Errorf("%w: release_id, tag_name, and name are required", domain.ErrInvalidInput)
	}
	updatedAt := rel.UpdatedAt
	if strings.TrimSpace(updatedAt) == "" {
		updatedAt = domain.NowUTC()
	}

	return s.WithTx(ctx, func(tx domain.Store) error {
		st := tx.(*Store)
		var isImmutable int
		if err := st.w().QueryRowContext(ctx,
			`SELECT is_immutable FROM releases WHERE release_id = ?`, rel.ReleaseID,
		).Scan(&isImmutable); err != nil {
			return mapErr(err)
		}
		if isImmutable == 1 {
			return domain.ErrReleaseImmutable
		}

		res, err := st.w().ExecContext(ctx, `
			UPDATE releases SET
				tag_name = ?,
				target_commitish = ?,
				name = ?,
				body_markdown = ?,
				is_draft = ?,
				is_prerelease = ?,
				attestation_blob_sha256 = ?,
				published_at = ?,
				updated_at = ?
			WHERE release_id = ?`,
			rel.TagName,
			rel.TargetCommitish,
			rel.Name,
			rel.BodyMarkdown,
			boolToInt(rel.IsDraft),
			boolToInt(rel.IsPrerelease),
			rel.AttestationBlobSHA256,
			nullStr(rel.PublishedAt),
			updatedAt,
			rel.ReleaseID,
		)
		if err != nil {
			return mapErr(err)
		}
		return requireAffected(res)
	})
}

// DeleteRelease deletes a mutable release. Returns domain.ErrReleaseImmutable if locked immutable.
func (s *Store) DeleteRelease(ctx context.Context, releaseID string) error {
	if strings.TrimSpace(releaseID) == "" {
		return fmt.Errorf("%w: release_id is required", domain.ErrInvalidInput)
	}
	return s.WithTx(ctx, func(tx domain.Store) error {
		st := tx.(*Store)
		var isImmutable int
		if err := st.w().QueryRowContext(ctx,
			`SELECT is_immutable FROM releases WHERE release_id = ?`, releaseID,
		).Scan(&isImmutable); err != nil {
			return mapErr(err)
		}
		if isImmutable == 1 {
			return domain.ErrReleaseImmutable
		}
		res, err := st.w().ExecContext(ctx, `DELETE FROM releases WHERE release_id = ?`, releaseID)
		if err != nil {
			return mapErr(err)
		}
		return requireAffected(res)
	})
}

// LockReleaseImmutable permanently locks a release as immutable, publishing it if still draft,
// and attaches the optional attestation blob SHA-256 digest.
func (s *Store) LockReleaseImmutable(ctx context.Context, releaseID, attestationBlobSHA256 string) error {
	if strings.TrimSpace(releaseID) == "" {
		return fmt.Errorf("%w: release_id is required", domain.ErrInvalidInput)
	}
	now := domain.NowUTC()
	return s.WithTx(ctx, func(tx domain.Store) error {
		st := tx.(*Store)
		var (
			isImmutable int
			existingAtt string
		)
		if err := st.w().QueryRowContext(ctx,
			`SELECT is_immutable, attestation_blob_sha256 FROM releases WHERE release_id = ?`, releaseID,
		).Scan(&isImmutable, &existingAtt); err != nil {
			return mapErr(err)
		}
		if isImmutable == 1 {
			if existingAtt == attestationBlobSHA256 {
				return nil
			}
			return domain.ErrReleaseImmutable
		}
		res, err := st.w().ExecContext(ctx, `
			UPDATE releases SET
				is_immutable = 1,
				is_draft = 0,
				published_at = COALESCE(published_at, ?),
				attestation_blob_sha256 = ?,
				updated_at = ?
			WHERE release_id = ?`,
			now, attestationBlobSHA256, now, releaseID,
		)
		if err != nil {
			return mapErr(err)
		}
		return requireAffected(res)
	})
}

// IsTagLockedImmutable reports whether (repoID, tagName) is protected by an immutable release.
func (s *Store) IsTagLockedImmutable(ctx context.Context, repoID, tagName string) (bool, error) {
	if strings.TrimSpace(repoID) == "" || strings.TrimSpace(tagName) == "" {
		return false, nil
	}
	var locked int
	err := s.r().QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM releases
			WHERE repo_id = ? AND tag_name = ? AND is_immutable = 1
		)`, repoID, tagName,
	).Scan(&locked)
	if err != nil {
		return false, mapErr(err)
	}
	return locked == 1, nil
}

const releaseAssetColumns = `
	asset_id, release_id, repo_id, name, content_type, size_bytes,
	blob_sha256, download_count, created_at`

func scanReleaseAsset(sc rowScanner) (*domain.ReleaseAsset, error) {
	var a domain.ReleaseAsset
	err := sc.Scan(
		&a.AssetID,
		&a.ReleaseID,
		&a.RepoID,
		&a.Name,
		&a.ContentType,
		&a.SizeBytes,
		&a.BlobSHA256,
		&a.DownloadCount,
		&a.CreatedAt,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	return &a, nil
}

// CreateReleaseAsset attaches a content-addressed binary/artifact to a mutable release.
// Returns domain.ErrReleaseImmutable if the parent release is locked immutable.
func (s *Store) CreateReleaseAsset(ctx context.Context, asset *domain.ReleaseAsset) error {
	if asset == nil ||
		strings.TrimSpace(asset.AssetID) == "" ||
		strings.TrimSpace(asset.ReleaseID) == "" ||
		strings.TrimSpace(asset.RepoID) == "" ||
		strings.TrimSpace(asset.Name) == "" ||
		strings.TrimSpace(asset.BlobSHA256) == "" {
		return fmt.Errorf("%w: asset_id, release_id, repo_id, name, and blob_sha256 are required", domain.ErrInvalidInput)
	}
	contentType := asset.ContentType
	if strings.TrimSpace(contentType) == "" {
		contentType = "application/octet-stream"
	}

	return s.WithTx(ctx, func(tx domain.Store) error {
		st := tx.(*Store)
		var isImmutable int
		if err := st.w().QueryRowContext(ctx,
			`SELECT is_immutable FROM releases WHERE release_id = ?`, asset.ReleaseID,
		).Scan(&isImmutable); err != nil {
			return mapErr(err)
		}
		if isImmutable == 1 {
			return domain.ErrReleaseImmutable
		}
		_, err := st.w().ExecContext(ctx, `
			INSERT INTO release_assets (
				asset_id, release_id, repo_id, name, content_type, size_bytes,
				blob_sha256, download_count, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			asset.AssetID,
			asset.ReleaseID,
			asset.RepoID,
			asset.Name,
			contentType,
			asset.SizeBytes,
			asset.BlobSHA256,
			asset.DownloadCount,
			asset.CreatedAt,
		)
		return mapErr(err)
	})
}

// GetReleaseAssetByID fetches a release asset by asset_id.
func (s *Store) GetReleaseAssetByID(ctx context.Context, assetID string) (*domain.ReleaseAsset, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+releaseAssetColumns+` FROM release_assets WHERE asset_id = ?`, assetID)
	return scanReleaseAsset(row)
}

// ListReleaseAssets lists all assets belonging to releaseID ordered by name.
func (s *Store) ListReleaseAssets(ctx context.Context, releaseID string) ([]domain.ReleaseAsset, error) {
	rows, err := s.r().QueryContext(ctx, `
		SELECT `+releaseAssetColumns+`
		FROM release_assets
		WHERE release_id = ?
		ORDER BY name ASC`, releaseID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []domain.ReleaseAsset
	for rows.Next() {
		item, err := scanReleaseAsset(rows)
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

// DeleteReleaseAsset removes a release asset unless its parent release is locked immutable.
func (s *Store) DeleteReleaseAsset(ctx context.Context, assetID string) error {
	if strings.TrimSpace(assetID) == "" {
		return fmt.Errorf("%w: asset_id is required", domain.ErrInvalidInput)
	}
	return s.WithTx(ctx, func(tx domain.Store) error {
		st := tx.(*Store)
		var isImmutable int
		if err := st.w().QueryRowContext(ctx, `
			SELECT r.is_immutable
			FROM release_assets a
			JOIN releases r ON r.release_id = a.release_id
			WHERE a.asset_id = ?`, assetID,
		).Scan(&isImmutable); err != nil {
			return mapErr(err)
		}
		if isImmutable == 1 {
			return domain.ErrReleaseImmutable
		}
		res, err := st.w().ExecContext(ctx, `DELETE FROM release_assets WHERE asset_id = ?`, assetID)
		if err != nil {
			return mapErr(err)
		}
		return requireAffected(res)
	})
}

// IncrementReleaseAssetDownloads atomically increments download_count on a release asset.
func (s *Store) IncrementReleaseAssetDownloads(ctx context.Context, assetID string) error {
	if strings.TrimSpace(assetID) == "" {
		return fmt.Errorf("%w: asset_id is required", domain.ErrInvalidInput)
	}
	res, err := s.w().ExecContext(ctx, `
		UPDATE release_assets
		SET download_count = download_count + 1
		WHERE asset_id = ?`, assetID,
	)
	if err != nil {
		return mapErr(err)
	}
	return requireAffected(res)
}
