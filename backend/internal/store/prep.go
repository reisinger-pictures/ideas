package store

import (
	"context"
	"database/sql"
	"errors"
)

// The preparation lists of one idea. The values are stable API and database
// values; the German labels live in the client.
var prepKinds = map[string]bool{
	"prop":     true,
	"shopping": true,
	"outfit":   true,
	"color":    true,
	"location": true,
	"light":    true,
	"camera":   true,
}

// ValidPrepKind reports whether kind is one of the preparation lists.
func ValidPrepKind(kind string) bool { return prepKinds[kind] }

// PrepItem is one entry of a preparation list. Props, outfits, colours,
// locations, light sketches and camera data use title and note; a shopping
// entry also carries quantity and price.
type PrepItem struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Title    string `json:"title"`
	Note     string `json:"note"`
	Quantity int    `json:"quantity"`
	// PriceCents is nil for everybody but the owner: shared answers never
	// carry a cost. The pointer keeps a free item (0) distinct from a hidden
	// price.
	PriceCents *int64 `json:"price_cents,omitempty"`
	Position   int    `json:"position"`
	CreatedAt  string `json:"created_at"`
	UpdatedAt  string `json:"updated_at"`
}

// prepCols is the shared column list. It deliberately has no price column:
// only the owner queries below add price_cents.
const prepCols = `p.id, p.kind, p.title, p.note, p.quantity, p.position, p.created_at, p.updated_at`

// PrepItems lists the preparation of an idea without any cost. Callers must
// have checked read access first (GetIdeaReadable); this is the shape every
// shared stand uses.
func (s *Store) PrepItems(ctx context.Context, ideaID string) ([]PrepItem, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT `+prepCols+` FROM prep_items p
		WHERE p.idea_id = ? ORDER BY p.kind, p.position, p.created_at`, ideaID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PrepItem{}
	for rows.Next() {
		var item PrepItem
		if err := rows.Scan(&item.ID, &item.Kind, &item.Title, &item.Note, &item.Quantity,
			&item.Position, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// OwnerPrepItems lists the preparation of one idea with its costs. The owner
// filter is part of the query, so a foreign idea yields no rows at all.
func (s *Store) OwnerPrepItems(ctx context.Context, ownerID, ideaID string) ([]PrepItem, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT p.id, p.kind, p.title, p.note, p.quantity, p.price_cents, p.position,
		       p.created_at, p.updated_at
		FROM prep_items p JOIN ideas i ON i.id = p.idea_id
		WHERE p.idea_id = ? AND i.owner_id = ?
		ORDER BY p.kind, p.position, p.created_at`, ideaID, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PrepItem{}
	for rows.Next() {
		var item PrepItem
		var price int64
		if err := rows.Scan(&item.ID, &item.Kind, &item.Title, &item.Note, &item.Quantity,
			&price, &item.Position, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		item.PriceCents = &price
		out = append(out, item)
	}
	return out, rows.Err()
}

// CreatePrepItem appends one entry to a list of an idea the owner holds. The
// insert checks the ownership itself, so a reader can never write.
func (s *Store) CreatePrepItem(ctx context.Context, ownerID, ideaID, kind, title, note string,
	quantity int, priceCents int64) (PrepItem, error) {
	id := NewID("prep_")
	now := Now()
	res, err := s.DB.ExecContext(ctx, `
		INSERT INTO prep_items (id, idea_id, kind, title, note, quantity, price_cents, position, created_at, updated_at)
		SELECT ?, i.id, ?, ?, ?, ?, ?,
		       COALESCE((SELECT MAX(p.position) + 1 FROM prep_items p WHERE p.idea_id = i.id AND p.kind = ?), 0),
		       ?, ?
		FROM ideas i WHERE i.id = ? AND i.owner_id = ?`,
		id, kind, title, note, quantity, priceCents, kind, now, now, ideaID, ownerID)
	if err != nil {
		return PrepItem{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return PrepItem{}, ErrNotFound
	}
	return s.prepItem(ctx, ownerID, ideaID, id)
}

// UpdatePrepItem replaces the editable fields of one entry. The owner check is
// part of the update.
func (s *Store) UpdatePrepItem(ctx context.Context, ownerID, ideaID, itemID, kind, title, note string,
	quantity int, priceCents int64) (PrepItem, error) {
	res, err := s.DB.ExecContext(ctx, `
		UPDATE prep_items SET kind = ?, title = ?, note = ?, quantity = ?, price_cents = ?, updated_at = ?
		WHERE id = ? AND idea_id = ?
		  AND EXISTS (SELECT 1 FROM ideas WHERE id = ? AND owner_id = ?)`,
		kind, title, note, quantity, priceCents, Now(), itemID, ideaID, ideaID, ownerID)
	if err != nil {
		return PrepItem{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return PrepItem{}, ErrNotFound
	}
	return s.prepItem(ctx, ownerID, ideaID, itemID)
}

// DeletePrepItem removes one entry of an idea the owner holds.
func (s *Store) DeletePrepItem(ctx context.Context, ownerID, ideaID, itemID string) error {
	res, err := s.DB.ExecContext(ctx, `
		DELETE FROM prep_items
		WHERE id = ? AND idea_id = ?
		  AND EXISTS (SELECT 1 FROM ideas WHERE id = ? AND owner_id = ?)`,
		itemID, ideaID, ideaID, ownerID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// prepItem loads one entry with its cost, scoped to the owner.
func (s *Store) prepItem(ctx context.Context, ownerID, ideaID, itemID string) (PrepItem, error) {
	var item PrepItem
	var price int64
	err := s.DB.QueryRowContext(ctx, `
		SELECT p.id, p.kind, p.title, p.note, p.quantity, p.price_cents, p.position,
		       p.created_at, p.updated_at
		FROM prep_items p JOIN ideas i ON i.id = p.idea_id
		WHERE p.id = ? AND p.idea_id = ? AND i.owner_id = ?`, itemID, ideaID, ownerID).
		Scan(&item.ID, &item.Kind, &item.Title, &item.Note, &item.Quantity, &price,
			&item.Position, &item.CreatedAt, &item.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return PrepItem{}, ErrNotFound
	}
	if err != nil {
		return PrepItem{}, err
	}
	item.PriceCents = &price
	return item, nil
}
