package store

import (
	"context"
	"database/sql"
	"errors"
)

type Asset struct {
	ID           string `json:"id"`
	OwnerID      string `json:"-"`
	IdeaID       string `json:"idea_id"`
	Kind         string `json:"kind"`
	OriginalName string `json:"original_name"`
	StoredName   string `json:"-"`
	Mime         string `json:"mime"`
	Bytes        int64  `json:"bytes"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
	Sha256       string `json:"sha256"`
	// Fingerprint is the perceptual hash of an image; it is internal to the
	// visual index and never part of an API answer.
	Fingerprint string `json:"-"`
	Red         bool   `json:"red"`
	Yellow      bool   `json:"yellow"`
	// YellowApproved records the owner's explicit confirmation of the
	// anonymized preview. It is only meaningful when Yellow is set; red is
	// never shareable regardless of it.
	YellowApproved bool   `json:"yellow_approved"`
	CreatedAt      string `json:"created_at"`
}

// ErrAssetBlocked reports an asset that must not reach a third party: red
// marked, or yellow without the owner's approval.
var ErrAssetBlocked = errors.New("asset is blocked")

// blockedAsset matches assets that may not be shared. It is parameterized by
// the table alias so every query uses the same definition.
func blockedAsset(alias string) string {
	return `(` + alias + `.red = 1 OR (` + alias + `.yellow = 1 AND ` + alias + `.yellow_approved = 0))`
}

const assetCols = `id, owner_id, idea_id, kind, original_name, stored_name, mime, bytes, width, height, sha256, red, yellow, yellow_approved, created_at, fingerprint`

func scanAsset(row scanner) (Asset, error) {
	var a Asset
	err := row.Scan(&a.ID, &a.OwnerID, &a.IdeaID, &a.Kind, &a.OriginalName, &a.StoredName, &a.Mime,
		&a.Bytes, &a.Width, &a.Height, &a.Sha256, &a.Red, &a.Yellow, &a.YellowApproved, &a.CreatedAt, &a.Fingerprint)
	if errors.Is(err, sql.ErrNoRows) {
		return Asset{}, ErrNotFound
	}
	return a, err
}

// CreateAsset stores an asset and its idea link in one transaction. The
// unique (owner_id, idea_id, sha256) index makes a retried upload idempotent:
// an identical upload returns the existing row with created=false. Red and
// yellow marks are only ever raised, so a later marked copy of the same image
// cannot lose its block.
func (s *Store) CreateAsset(ctx context.Context, a Asset) (Asset, bool, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Asset{}, false, err
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `
		INSERT INTO assets (`+assetCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (owner_id, idea_id, sha256) DO NOTHING`,
		a.ID, a.OwnerID, a.IdeaID, a.Kind, a.OriginalName, a.StoredName, a.Mime, a.Bytes,
		a.Width, a.Height, a.Sha256, a.Red, a.Yellow, a.YellowApproved, a.CreatedAt, a.Fingerprint)
	if err != nil {
		return Asset{}, false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return Asset{}, false, err
	}
	created := affected > 0
	stored := a
	if !created {
		if _, err := tx.ExecContext(ctx, `
			UPDATE assets SET red = MAX(red, ?), yellow = MAX(yellow, ?),
				fingerprint = CASE WHEN fingerprint = '' THEN ? ELSE fingerprint END
			WHERE owner_id = ? AND idea_id = ? AND sha256 = ?`,
			a.Red, a.Yellow, a.Fingerprint, a.OwnerID, a.IdeaID, a.Sha256); err != nil {
			return Asset{}, false, err
		}
		stored, err = scanAsset(tx.QueryRowContext(ctx, `
			SELECT `+assetCols+` FROM assets
			WHERE owner_id = ? AND idea_id = ? AND sha256 = ?`,
			a.OwnerID, a.IdeaID, a.Sha256))
		if err != nil {
			return Asset{}, false, err
		}
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO idea_assets (idea_id, asset_id, created_at) VALUES (?, ?, ?)
		ON CONFLICT (idea_id, asset_id) DO NOTHING`, stored.IdeaID, stored.ID, Now()); err != nil {
		return Asset{}, false, err
	}
	// A raised mark must leave both indexes in the same transaction: the
	// visual index drops the asset, the text index drops its comments.
	if err := syncVisualIndexTx(ctx, tx, stored.OwnerID, stored.IdeaID); err != nil {
		return Asset{}, false, err
	}
	if err := reindexIdeaTx(ctx, tx, stored.IdeaID); err != nil {
		return Asset{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return Asset{}, false, err
	}
	return stored, created, nil
}

func (s *Store) Assets(ctx context.Context, ownerID, ideaID string) ([]Asset, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT `+assetCols+` FROM assets
		WHERE idea_id = ? AND owner_id = ? ORDER BY created_at`, ideaID, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return collectAssets(rows)
}

func collectAssets(rows *sql.Rows) ([]Asset, error) {
	out := []Asset{}
	for rows.Next() {
		a, err := scanAsset(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) Asset(ctx context.Context, ownerID, id string) (Asset, error) {
	return scanAsset(s.DB.QueryRowContext(ctx,
		`SELECT `+assetCols+` FROM assets WHERE id = ? AND owner_id = ?`, id, ownerID))
}

// AssetAnyUser loads an asset without an owner restriction; callers must check
// access themselves (shared read grant).
func (s *Store) AssetAnyUser(ctx context.Context, id string) (Asset, error) {
	return scanAsset(s.DB.QueryRowContext(ctx, `SELECT `+assetCols+` FROM assets WHERE id = ?`, id))
}

// SetYellowApproved records the owner's confirmation that the cleaned preview
// of a yellow marked asset may be shared. It is owner-only and returns the
// updated asset; a foreign or unknown id is ErrNotFound. The visual and text
// indexes are updated in the same transaction: a newly approved preview enters
// both, a withdrawn approval leaves both.
func (s *Store) SetYellowApproved(ctx context.Context, ownerID, id string, approved bool) (Asset, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Asset{}, err
	}
	defer tx.Rollback()
	var ideaID string
	err = tx.QueryRowContext(ctx,
		`SELECT idea_id FROM assets WHERE id = ? AND owner_id = ?`, id, ownerID).Scan(&ideaID)
	if errors.Is(err, sql.ErrNoRows) {
		return Asset{}, ErrNotFound
	}
	if err != nil {
		return Asset{}, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE assets SET yellow_approved = ? WHERE id = ? AND owner_id = ?`, approved, id, ownerID); err != nil {
		return Asset{}, err
	}
	if err := syncVisualIndexTx(ctx, tx, ownerID, ideaID); err != nil {
		return Asset{}, err
	}
	if err := reindexIdeaTx(ctx, tx, ideaID); err != nil {
		return Asset{}, err
	}
	if err := tx.Commit(); err != nil {
		return Asset{}, err
	}
	return s.Asset(ctx, ownerID, id)
}

func (s *Store) AssetComment(ctx context.Context, ideaID, assetID string) (map[string]string, error) {
	var raw, take, change, avoid string
	err := s.DB.QueryRowContext(ctx, `
		SELECT raw_comment, comment_take, comment_change, comment_avoid
		FROM idea_assets WHERE idea_id = ? AND asset_id = ?`, ideaID, assetID).Scan(&raw, &take, &change, &avoid)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return map[string]string{"raw": raw, "take": take, "change": change, "avoid": avoid}, nil
}

// UpdateAssetComment stores the owner's private notes on one asset. Shared
// accounts never reach them, whatever their grant allows.
func (s *Store) UpdateAssetComment(ctx context.Context, ownerID, ideaID, assetID, raw, take, change, avoid string) error {
	res, err := s.DB.ExecContext(ctx, `
		UPDATE idea_assets SET raw_comment = ?, comment_take = ?, comment_change = ?, comment_avoid = ?
		WHERE idea_id = ? AND asset_id = ?
		  AND idea_id IN (SELECT id FROM ideas WHERE owner_id = ?)`,
		raw, take, change, avoid, ideaID, assetID, ownerID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return s.ReindexIdea(ctx, ideaID)
}

func (s *Store) DeleteAsset(ctx context.Context, ownerID, id string) (Asset, error) {
	a, err := s.Asset(ctx, ownerID, id)
	if err != nil {
		return Asset{}, err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Asset{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM assets WHERE id = ? AND owner_id = ?`, id, ownerID); err != nil {
		return Asset{}, err
	}
	if err := syncVisualIndexTx(ctx, tx, ownerID, a.IdeaID); err != nil {
		return Asset{}, err
	}
	if err := reindexIdeaTx(ctx, tx, a.IdeaID); err != nil {
		return Asset{}, err
	}
	// A gallery keeps its pictures as JSON, where no foreign key can clear
	// them: drop the deleted id from every stored list so the owner's board
	// does not keep a picture that no longer exists.
	if err := removeGalleryAssetID(ctx, tx, ownerID, id); err != nil {
		return Asset{}, err
	}
	if err := tx.Commit(); err != nil {
		return Asset{}, err
	}
	return a, nil
}

// removeGalleryAssetID rewrites the deleting owner's gallery lists that still
// name assetID. Rows whose JSON cannot be read are left alone; the board load
// already treats them as empty.
func removeGalleryAssetID(ctx context.Context, tx *sql.Tx, ownerID, assetID string) error {
	rows, err := tx.QueryContext(ctx, `
		SELECT b.id, b.asset_ids FROM blocks b
		JOIN sections s ON s.id = b.section_id
		JOIN boards bo ON bo.id = s.board_id
		WHERE bo.owner_id = ? AND b.asset_ids LIKE ?`, ownerID, "%"+assetID+"%")
	if err != nil {
		return err
	}
	type change struct{ id, raw string }
	var changes []change
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			rows.Close()
			return err
		}
		ids := decodeAssetIDs(raw)
		if ids == nil {
			continue
		}
		kept := ids[:0]
		for _, candidate := range ids {
			if candidate != assetID {
				kept = append(kept, candidate)
			}
		}
		if len(kept) != len(ids) {
			changes = append(changes, change{id: id, raw: encodeAssetIDs(kept)})
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, c := range changes {
		if _, err := tx.ExecContext(ctx, `
			UPDATE blocks SET asset_ids = ? WHERE id = ? AND section_id IN (
				SELECT s.id FROM sections s JOIN boards bo ON bo.id = s.board_id
				WHERE bo.owner_id = ?
			)`, c.raw, c.id, ownerID); err != nil {
			return err
		}
	}
	return nil
}

// PublicationAsset checks that assetID belongs to the immutable published
// stand of the publication. It is the only path the public media handler uses.
func (s *Store) PublicationAsset(ctx context.Context, publicationID, assetID string) (string, error) {
	var derivative string
	err := s.DB.QueryRowContext(ctx, `
		SELECT derivative_name FROM publication_assets
		WHERE publication_id = ? AND asset_id = ?`, publicationID, assetID).Scan(&derivative)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return derivative, err
}
