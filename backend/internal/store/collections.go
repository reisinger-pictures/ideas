package store

import (
	"context"
	"database/sql"
	"errors"
)

// Collection is an explicit offline import bundle of one idea. Its members are
// assets; deleting the collection is the only way to drop the whole bundle.
type Collection struct {
	ID         string `json:"id"`
	IdeaID     string `json:"idea_id"`
	Name       string `json:"name"`
	AssetCount int    `json:"asset_count"`
	Bytes      int64  `json:"bytes"`
	CreatedAt  string `json:"created_at"`
}

const collectionSelect = `
	SELECT c.id, c.idea_id, c.name, c.created_at,
	       COUNT(ca.asset_id), COALESCE(SUM(a.bytes), 0)
	FROM collections c
	LEFT JOIN collection_assets ca ON ca.collection_id = c.id
	LEFT JOIN assets a ON a.id = ca.asset_id`

func scanCollection(row scanner) (Collection, error) {
	var c Collection
	err := row.Scan(&c.ID, &c.IdeaID, &c.Name, &c.CreatedAt, &c.AssetCount, &c.Bytes)
	if errors.Is(err, sql.ErrNoRows) {
		return Collection{}, ErrNotFound
	}
	return c, err
}

// CreateCollection records one explicit import bundle. A foreign or unknown
// idea is ErrNotFound, like every other owner-scoped write.
func (s *Store) CreateCollection(ctx context.Context, ownerID, ideaID, name string) (Collection, error) {
	id, created := NewID("col_"), Now()
	res, err := s.DB.ExecContext(ctx, `
		INSERT INTO collections (id, owner_id, idea_id, name, created_at)
		SELECT ?, ?, ?, ?, ?
		WHERE EXISTS (SELECT 1 FROM ideas WHERE id = ? AND owner_id = ?)`,
		id, ownerID, ideaID, name, created, ideaID, ownerID)
	if err != nil {
		return Collection{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Collection{}, ErrNotFound
	}
	return Collection{ID: id, IdeaID: ideaID, Name: name, CreatedAt: created}, nil
}

func (s *Store) Collection(ctx context.Context, ownerID, id string) (Collection, error) {
	return scanCollection(s.DB.QueryRowContext(ctx,
		collectionSelect+` WHERE c.id = ? AND c.owner_id = ? GROUP BY c.id`, id, ownerID))
}

func (s *Store) Collections(ctx context.Context, ownerID, ideaID string) ([]Collection, error) {
	rows, err := s.DB.QueryContext(ctx,
		collectionSelect+` WHERE c.owner_id = ? AND c.idea_id = ? GROUP BY c.id ORDER BY c.created_at, c.id`,
		ownerID, ideaID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Collection{}
	for rows.Next() {
		c, err := scanCollection(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// AddCollectionAsset links an owned asset to an owned collection. Repeating
// the call is harmless; a foreign collection or asset is ErrNotFound.
func (s *Store) AddCollectionAsset(ctx context.Context, ownerID, collectionID, assetID string) error {
	if _, err := s.Collection(ctx, ownerID, collectionID); err != nil {
		return err
	}
	res, err := s.DB.ExecContext(ctx, `
		INSERT INTO collection_assets (collection_id, asset_id, created_at)
		SELECT ?, ?, ?
		WHERE EXISTS (SELECT 1 FROM assets WHERE id = ? AND owner_id = ?)
		ON CONFLICT (collection_id, asset_id) DO NOTHING`,
		collectionID, assetID, Now(), assetID, ownerID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var exists int
		if err := s.DB.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM collection_assets WHERE collection_id = ? AND asset_id = ?`,
			collectionID, assetID).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return ErrNotFound
		}
	}
	return nil
}

// CollectionAssets lists the member assets of one owned collection.
func (s *Store) CollectionAssets(ctx context.Context, ownerID, collectionID string) ([]Asset, error) {
	if _, err := s.Collection(ctx, ownerID, collectionID); err != nil {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx, `
		SELECT `+assetCols+` FROM assets
		WHERE owner_id = ? AND id IN (SELECT asset_id FROM collection_assets WHERE collection_id = ?)
		ORDER BY created_at`, ownerID, collectionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return collectAssets(rows)
}

// DeleteCollection removes one owned collection and its memberships. The
// member assets are handled by the caller: it deletes the unreferenced ones
// first so their files can be cleaned up.
func (s *Store) DeleteCollection(ctx context.Context, ownerID, id string) (Collection, error) {
	c, err := s.Collection(ctx, ownerID, id)
	if err != nil {
		return Collection{}, err
	}
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM collections WHERE id = ? AND owner_id = ?`, id, ownerID); err != nil {
		return Collection{}, err
	}
	return c, nil
}

// AssetProtectedRefs counts references that must keep an asset and its file:
// frozen publications, board blocks and share selections. The plain idea link
// is not counted: deleting an asset removes it.
func (s *Store) AssetProtectedRefs(ctx context.Context, assetID string) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `
		SELECT (SELECT COUNT(*) FROM publication_assets WHERE asset_id = ?)
		     + (SELECT COUNT(*) FROM blocks WHERE asset_id = ?)
		     + (SELECT COUNT(*) FROM selections WHERE asset_id = ?)`,
		assetID, assetID, assetID).Scan(&n)
	return n, err
}
