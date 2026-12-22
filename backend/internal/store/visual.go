package store

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"

	"github.com/reisinger-pictures/ideas/backend/internal/fingerprint"
)

// visualAllowedSQL is the single definition of media that may enter the
// visual index or leave it in an answer: an image with a fingerprint, not red
// and not an unapproved yellow. The table alias must be a.
var visualAllowedSQL = `a.kind = 'image' AND a.fingerprint <> '' AND NOT ` + blockedAsset("a")

// VisualAsset is one image of the visual index. It carries no stored path and
// no original file name.
type VisualAsset struct {
	AssetID     string `json:"asset_id"`
	IdeaID      string `json:"idea_id"`
	Title       string `json:"title"`
	Fingerprint string `json:"fingerprint"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	Distance    int    `json:"distance,omitempty"`
	// Sha256 groups exact duplicates; it is internal to a suggestion.
	Sha256 string `json:"-"`
}

const visualCols = `a.id, a.idea_id, i.title, a.fingerprint, a.width, a.height, a.sha256`

func scanVisual(row scanner) (VisualAsset, error) {
	var v VisualAsset
	err := row.Scan(&v.AssetID, &v.IdeaID, &v.Title, &v.Fingerprint, &v.Width, &v.Height, &v.Sha256)
	if errors.Is(err, sql.ErrNoRows) {
		return VisualAsset{}, ErrNotFound
	}
	return v, err
}

// syncVisualIndexTx rebuilds the index rows of one idea from its assets. It
// runs in the caller's transaction, so a mark change and the index can never
// disagree.
func syncVisualIndexTx(ctx context.Context, tx *sql.Tx, ownerID, ideaID string) error {
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM visual_index WHERE owner_id = ? AND idea_id = ?`, ownerID, ideaID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO visual_index (asset_id, owner_id, idea_id, fingerprint, indexed_at)
		SELECT a.id, a.owner_id, a.idea_id, a.fingerprint, ?
		FROM assets a
		WHERE a.owner_id = ? AND a.idea_id = ? AND `+visualAllowedSQL, Now(), ownerID, ideaID)
	return err
}

// ReindexVisualIdea rebuilds the media index of one idea. The marks are
// re-checked here, so a blocked asset disappears even from an older index.
func (s *Store) ReindexVisualIdea(ctx context.Context, ownerID, ideaID string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := syncVisualIndexTx(ctx, tx, ownerID, ideaID); err != nil {
		return err
	}
	return tx.Commit()
}

// VisualIndex lists the owner's indexed images, newest idea first. It joins
// the assets row and re-checks the marks, so a stale index row is never shown.
func (s *Store) VisualIndex(ctx context.Context, ownerID string) ([]VisualAsset, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT `+visualCols+`
		FROM visual_index v
		JOIN assets a ON a.id = v.asset_id
		JOIN ideas i ON i.id = v.idea_id
		WHERE v.owner_id = ? AND a.owner_id = ? AND i.owner_id = ? AND `+visualAllowedSQL+`
		ORDER BY i.updated_at DESC, a.created_at, a.id`, ownerID, ownerID, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []VisualAsset{}
	for rows.Next() {
		v, err := scanVisual(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// VisualAsset loads one allowed image of the owner. A blocked, foreign or
// unknown id is ErrNotFound.
func (s *Store) VisualAsset(ctx context.Context, ownerID, assetID string) (VisualAsset, error) {
	return scanVisual(s.DB.QueryRowContext(ctx, `
		SELECT `+visualCols+`
		FROM assets a JOIN ideas i ON i.id = a.idea_id
		WHERE a.id = ? AND a.owner_id = ? AND `+visualAllowedSQL, assetID, ownerID))
}

// SimilarAssets ranks the owner's other indexed images by fingerprint
// distance. maxDistance <= 0 uses 10 of 64 bits, limit <= 0 uses 20.
func (s *Store) SimilarAssets(ctx context.Context, ownerID, assetID string, maxDistance, limit int) ([]VisualAsset, error) {
	target, err := s.VisualAsset(ctx, ownerID, assetID)
	if err != nil {
		return nil, err
	}
	if maxDistance <= 0 || maxDistance > fingerprint.Size {
		maxDistance = 10
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	all, err := s.VisualIndex(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	out := []VisualAsset{}
	for _, v := range all {
		if v.AssetID == target.AssetID {
			continue
		}
		d := fingerprint.Distance(target.Fingerprint, v.Fingerprint)
		if d > maxDistance {
			continue
		}
		v.Distance = d
		out = append(out, v)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Distance != out[j].Distance {
			return out[i].Distance < out[j].Distance
		}
		return out[i].AssetID < out[j].AssetID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// VisualMatch is one idea of a visual search with its allowed images.
type VisualMatch struct {
	IdeaID string        `json:"idea_id"`
	Title  string        `json:"title"`
	Assets []VisualAsset `json:"assets"`
}

// VisualSearch runs the text index of the owner and attaches only allowed
// images. An idea whose media is entirely blocked can still match by its own
// text, but no blocked asset is ever named.
func (s *Store) VisualSearch(ctx context.Context, ownerID, query string, limit int) ([]VisualMatch, error) {
	if strings.TrimSpace(query) == "" {
		return []VisualMatch{}, nil
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	rows, err := s.DB.QueryContext(ctx, `
		WITH matched AS (
			SELECT i.id, i.title, i.updated_at
			FROM idea_search JOIN ideas i ON i.id = idea_search.idea_id
			WHERE idea_search MATCH ? AND i.owner_id = ?
			ORDER BY i.updated_at DESC
			LIMIT ?
		)
		SELECT m.id, m.title, a.id, a.fingerprint, a.width, a.height, a.sha256
		FROM matched m
		JOIN visual_index v ON v.idea_id = m.id
		JOIN assets a ON a.id = v.asset_id
		WHERE v.owner_id = ? AND a.owner_id = ? AND `+visualAllowedSQL+`
		ORDER BY m.updated_at DESC, a.created_at, a.id`,
		ftsQuery(query), ownerID, limit, ownerID, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []VisualMatch{}
	for rows.Next() {
		var ideaID, title string
		var v VisualAsset
		if err := rows.Scan(&ideaID, &title, &v.AssetID, &v.Fingerprint, &v.Width, &v.Height, &v.Sha256); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].IdeaID != ideaID {
			out = append(out, VisualMatch{IdeaID: ideaID, Title: title, Assets: []VisualAsset{}})
		}
		v.IdeaID = ideaID
		v.Title = title
		last := len(out) - 1
		out[last].Assets = append(out[last].Assets, v)
	}
	return out, rows.Err()
}

// DuplicateGroup is one suggested set of identical images.
type DuplicateGroup struct {
	Kind   string        `json:"kind"`
	Assets []VisualAsset `json:"assets"`
}

// DuplicateSuggestions reports exact duplicates among the owner's allowed
// images. It is read-only by design: nothing is ever deleted or merged, the
// owner decides.
func (s *Store) DuplicateSuggestions(ctx context.Context, ownerID string) ([]DuplicateGroup, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT `+visualCols+`
		FROM assets a JOIN ideas i ON i.id = a.idea_id
		WHERE a.owner_id = ? AND a.kind = 'image'
		  AND NOT `+blockedAsset("a")+`
		  AND a.sha256 IN (
			SELECT a2.sha256 FROM assets a2
			WHERE a2.owner_id = ? AND a2.kind = 'image' AND NOT `+blockedAsset("a2")+`
			GROUP BY a2.sha256 HAVING COUNT(*) > 1)
		ORDER BY a.sha256, a.created_at, a.id`, ownerID, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	groups := []DuplicateGroup{}
	for rows.Next() {
		v, err := scanVisual(rows)
		if err != nil {
			return nil, err
		}
		if len(groups) == 0 || groups[len(groups)-1].Assets[0].Sha256 != v.Sha256 {
			groups = append(groups, DuplicateGroup{Kind: "identical", Assets: []VisualAsset{}})
		}
		last := len(groups) - 1
		groups[last].Assets = append(groups[last].Assets, v)
	}
	return groups, rows.Err()
}
