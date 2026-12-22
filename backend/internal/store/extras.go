package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// PersonLink is a private note about a person. It is visible to the owner
// only; it never grants access to anybody.
type PersonLink struct {
	ID        string `json:"id"`
	Note      string `json:"note"`
	CreatedAt string `json:"created_at"`
}

// PersonLinks lists the owner's private notes for one idea.
func (s *Store) PersonLinks(ctx context.Context, ownerID, ideaID string) ([]PersonLink, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT p.id, p.note, p.created_at
		FROM person_links p JOIN ideas i ON i.id = p.idea_id
		WHERE p.idea_id = ? AND i.owner_id = ? AND p.owner_id = ?
		ORDER BY p.created_at`, ideaID, ownerID, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PersonLink{}
	for rows.Next() {
		var p PersonLink
		if err := rows.Scan(&p.ID, &p.Note, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// EnsureSource records a link source idempotently and returns its id. The
// source exists even when the later fetch fails, so the user never loses the
// URL they captured.
func (s *Store) EnsureSource(ctx context.Context, ideaID, url string) (string, error) {
	if _, err := s.DB.ExecContext(ctx, `
		INSERT INTO sources (id, idea_id, url) VALUES (?, ?, ?)
		ON CONFLICT (idea_id, url) DO NOTHING`, NewID("src_"), ideaID, url); err != nil {
		return "", err
	}
	var id string
	err := s.DB.QueryRowContext(ctx, `SELECT id FROM sources WHERE idea_id = ? AND url = ?`, ideaID, url).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return id, err
}

// UpdateSource stores the fetched title and marks the source as fetched.
func (s *Store) UpdateSource(ctx context.Context, sourceID, title string) error {
	_, err := s.DB.ExecContext(ctx,
		`UPDATE sources SET title = ?, fetched_at = ? WHERE id = ?`, title, Now(), sourceID)
	return err
}

// AssetBySHA finds an already imported asset so a retried job does not
// duplicate images.
func (s *Store) AssetBySHA(ctx context.Context, ownerID, ideaID, sha string) (Asset, error) {
	return scanAsset(s.DB.QueryRowContext(ctx,
		`SELECT `+assetCols+` FROM assets WHERE owner_id = ? AND idea_id = ? AND sha256 = ?`,
		ownerID, ideaID, sha))
}

// AssetRefs counts asset rows that share one stored file. Identical uploads
// share the content-addressed file, so it may only be deleted with the last row.
func (s *Store) AssetRefs(ctx context.Context, storedName string) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM assets WHERE stored_name = ?`, storedName).Scan(&n)
	return n, err
}

// PublicationAssetRow is one frozen media entry of a publication.
type PublicationAssetRow struct {
	AssetID        string
	DerivativeName string
}

func (s *Store) PublicationAssets(ctx context.Context, publicationID string) ([]PublicationAssetRow, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT asset_id, derivative_name FROM publication_assets
		WHERE publication_id = ? ORDER BY asset_id`, publicationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PublicationAssetRow{}
	for rows.Next() {
		var row PublicationAssetRow
		if err := rows.Scan(&row.AssetID, &row.DerivativeName); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// PublicationBlocked reports whether any asset of the stand is blocked now.
// Red, unapproved yellow and a missing asset all block it: deleting an asset
// must never resurrect an old stand that still references it, and the frozen
// publication_assets row keeps that dependency after the asset row is gone.
// It is the race check after a snapshot was written and is repeated on every
// public request.
func (s *Store) PublicationBlocked(ctx context.Context, publicationID string) (bool, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM publication_assets pa
		LEFT JOIN assets a ON a.id = pa.asset_id
		WHERE pa.publication_id = ? AND (a.id IS NULL OR `+blockedAsset("a")+`)`, publicationID).Scan(&n)
	return n > 0, err
}

// PublicationExpired reports whether a publication's expiry has passed.
func PublicationExpired(expiresAt string, now time.Time) bool {
	if expiresAt == "" {
		return false
	}
	t, err := time.Parse(time.RFC3339Nano, expiresAt)
	if err != nil {
		// An unreadable expiry is treated as expired: fail closed.
		return true
	}
	return !now.Before(t)
}

// PublicationByID loads a publication without an owner filter for the public
// media and PDF handlers; callers must have resolved the token first.
func (s *Store) PublicationByID(ctx context.Context, id string) (Publication, error) {
	var p Publication
	var expires, revoked sql.NullString
	err := s.DB.QueryRowContext(ctx, `
		SELECT id, board_id, owner_id, snapshot, password_hash, expires_at, revoked_at, created_at
		FROM publications WHERE id = ?`, id).
		Scan(&p.ID, &p.BoardID, &p.OwnerID, &p.Snapshot, &p.PasswordHash, &expires, &revoked, &p.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Publication{}, ErrNotFound
	}
	if err != nil {
		return Publication{}, err
	}
	p.ExpiresAt, p.RevokedAt = expires.String, revoked.String
	if p.RevokedAt != "" || PublicationExpired(p.ExpiresAt, time.Now()) {
		return Publication{}, ErrNotFound
	}
	return p, nil
}
