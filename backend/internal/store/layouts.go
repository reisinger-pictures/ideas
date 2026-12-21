package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// LayoutSettings is the saved collection layout of one screen class: the
// photo grid or the dense list and the tile size (0 auto, 1 small, 2 medium,
// 3 large).
type LayoutSettings struct {
	View string `json:"view"`
	Tile int    `json:"tile"`
}

// DefaultLayout is what a screen shows before the account saved anything:
// the balanced auto grid, which needs no user work to look right.
func DefaultLayout() LayoutSettings {
	return LayoutSettings{View: "grid", Tile: 0}
}

// GetLayout returns the saved layout of one screen class of an account.
// Another account's row is invisible: the owner column is part of the lookup.
func (s *Store) GetLayout(ctx context.Context, ownerID, screen string) (LayoutSettings, error) {
	var raw string
	err := s.DB.QueryRowContext(ctx, `
		SELECT settings FROM layouts WHERE owner_id = ? AND screen = ?`, ownerID, screen).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return LayoutSettings{}, ErrNotFound
	}
	if err != nil {
		return LayoutSettings{}, err
	}
	var settings LayoutSettings
	if err := json.Unmarshal([]byte(raw), &settings); err != nil {
		return LayoutSettings{}, err
	}
	return settings, nil
}

// SaveLayout stores the layout of one screen class, replacing an older one.
func (s *Store) SaveLayout(ctx context.Context, ownerID, screen string, settings LayoutSettings) error {
	raw, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx, `
		INSERT INTO layouts (owner_id, screen, settings, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT (owner_id, screen) DO UPDATE SET
			settings = excluded.settings, updated_at = excluded.updated_at`,
		ownerID, screen, string(raw), Now())
	return err
}
