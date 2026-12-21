package store

import (
	"context"
	"database/sql"
	"errors"
)

// Shooting is a private production record of one owner. Ideas link to it, but
// the link never grants access: every query starts from owner_id.
type Shooting struct {
	ID        string `json:"id"`
	OwnerID   string `json:"-"`
	Title     string `json:"title"`
	ShotOn    string `json:"shot_on"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

const shootingCols = `id, owner_id, title, shot_on, created_at, updated_at`

func scanShooting(row scanner) (Shooting, error) {
	var sh Shooting
	err := row.Scan(&sh.ID, &sh.OwnerID, &sh.Title, &sh.ShotOn, &sh.CreatedAt, &sh.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Shooting{}, ErrNotFound
	}
	return sh, err
}

func (s *Store) CreateShooting(ctx context.Context, ownerID, title, shotOn string) (Shooting, error) {
	now := Now()
	sh := Shooting{
		ID:        NewID("shoot_"),
		OwnerID:   ownerID,
		Title:     title,
		ShotOn:    shotOn,
		CreatedAt: now,
		UpdatedAt: now,
	}
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO shootings (`+shootingCols+`) VALUES (?, ?, ?, ?, ?, ?)`,
		sh.ID, sh.OwnerID, sh.Title, sh.ShotOn, sh.CreatedAt, sh.UpdatedAt)
	return sh, err
}

func (s *Store) Shootings(ctx context.Context, ownerID string) ([]Shooting, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT `+shootingCols+` FROM shootings
		WHERE owner_id = ? ORDER BY created_at DESC`, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Shooting{}
	for rows.Next() {
		sh, err := scanShooting(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sh)
	}
	return out, rows.Err()
}

func (s *Store) Shooting(ctx context.Context, ownerID, id string) (Shooting, error) {
	return scanShooting(s.DB.QueryRowContext(ctx,
		`SELECT `+shootingCols+` FROM shootings WHERE id = ? AND owner_id = ?`, id, ownerID))
}

// DeleteShooting removes a shooting and every idea link with it.
func (s *Store) DeleteShooting(ctx context.Context, ownerID, id string) error {
	res, err := s.DB.ExecContext(ctx,
		`DELETE FROM shootings WHERE id = ? AND owner_id = ?`, id, ownerID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// LinkShooting connects an idea to a shooting. Both must belong to the same
// owner; a foreign id is indistinguishable from a missing one.
func (s *Store) LinkShooting(ctx context.Context, ownerID, ideaID, shootingID string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM ideas WHERE id = ? AND owner_id = ?`, ideaID, ownerID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM shootings WHERE id = ? AND owner_id = ?`, shootingID, ownerID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO idea_shootings (idea_id, shooting_id, created_at) VALUES (?, ?, ?)
		ON CONFLICT (idea_id, shooting_id) DO NOTHING`, ideaID, shootingID, Now()); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) UnlinkShooting(ctx context.Context, ownerID, ideaID, shootingID string) error {
	res, err := s.DB.ExecContext(ctx, `
		DELETE FROM idea_shootings
		WHERE idea_id = ? AND shooting_id = ?
		  AND EXISTS (SELECT 1 FROM ideas WHERE id = ? AND owner_id = ?)
		  AND EXISTS (SELECT 1 FROM shootings WHERE id = ? AND owner_id = ?)`,
		ideaID, shootingID, ideaID, ownerID, shootingID, ownerID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// IdeaShootings lists the shootings linked to one idea of the owner.
func (s *Store) IdeaShootings(ctx context.Context, ownerID, ideaID string) ([]Shooting, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT s.id, s.owner_id, s.title, s.shot_on, s.created_at, s.updated_at
		FROM idea_shootings ish
		JOIN shootings s ON s.id = ish.shooting_id
		JOIN ideas i ON i.id = ish.idea_id
		WHERE ish.idea_id = ? AND i.owner_id = ? AND s.owner_id = ?
		ORDER BY s.created_at`, ideaID, ownerID, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Shooting{}
	for rows.Next() {
		sh, err := scanShooting(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sh)
	}
	return out, rows.Err()
}

// LinkFinishedAsset marks an image of the idea as finished material. The asset
// must belong to the same owner and idea.
func (s *Store) LinkFinishedAsset(ctx context.Context, ownerID, ideaID, assetID string) error {
	var n int
	if err := s.DB.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM assets
		WHERE id = ? AND owner_id = ? AND idea_id = ?`, assetID, ownerID, ideaID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO idea_finished_assets (idea_id, asset_id, created_at) VALUES (?, ?, ?)
		ON CONFLICT (idea_id, asset_id) DO NOTHING`, ideaID, assetID, Now())
	return err
}

func (s *Store) UnlinkFinishedAsset(ctx context.Context, ownerID, ideaID, assetID string) error {
	res, err := s.DB.ExecContext(ctx, `
		DELETE FROM idea_finished_assets
		WHERE idea_id = ? AND asset_id = ?
		  AND EXISTS (SELECT 1 FROM ideas WHERE id = ? AND owner_id = ?)
		  AND EXISTS (SELECT 1 FROM assets WHERE id = ? AND owner_id = ?)`,
		ideaID, assetID, ideaID, ownerID, assetID, ownerID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// FinishedAssetIDs lists the finished images of one idea in link order.
func (s *Store) FinishedAssetIDs(ctx context.Context, ownerID, ideaID string) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT fa.asset_id
		FROM idea_finished_assets fa
		JOIN assets a ON a.id = fa.asset_id
		JOIN ideas i ON i.id = fa.idea_id
		WHERE fa.idea_id = ? AND i.owner_id = ? AND a.owner_id = ? AND a.idea_id = fa.idea_id
		ORDER BY fa.created_at`, ideaID, ownerID, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// HandoffAsset is one frozen image of a handoff with its cleaned derivative.
type HandoffAsset struct {
	AssetID        string `json:"asset_id"`
	DerivativeName string `json:"derivative_name"`
}

// Handoff is one handing over of an idea's material to a follow-up target.
type Handoff struct {
	ID        string         `json:"id"`
	OwnerID   string         `json:"-"`
	IdeaID    string         `json:"idea_id"`
	Target    string         `json:"target"`
	Status    string         `json:"status"`
	Reason    string         `json:"reason"`
	CreatedAt string         `json:"created_at"`
	UpdatedAt string         `json:"updated_at"`
	Assets    []HandoffAsset `json:"assets,omitempty"`
}

const handoffCols = `id, owner_id, idea_id, target, status, reason, created_at, updated_at`

func scanHandoff(row scanner) (Handoff, error) {
	var h Handoff
	err := row.Scan(&h.ID, &h.OwnerID, &h.IdeaID, &h.Target, &h.Status, &h.Reason, &h.CreatedAt, &h.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Handoff{}, ErrNotFound
	}
	return h, err
}

// CreateHandoff freezes material for a handoff and re-checks ownership and the
// red/yellow marks in the same transaction. A mark that landed after the
// caller's first look therefore still blocks the handoff.
func (s *Store) CreateHandoff(ctx context.Context, h Handoff, assets []HandoffAsset) (Handoff, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Handoff{}, err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM ideas WHERE id = ? AND owner_id = ?`, h.IdeaID, h.OwnerID).Scan(&n); err != nil {
		return Handoff{}, err
	}
	if n == 0 {
		return Handoff{}, ErrNotFound
	}
	for _, a := range assets {
		var red, yellow, approved int
		err := tx.QueryRowContext(ctx, `
			SELECT red, yellow, yellow_approved FROM assets
			WHERE id = ? AND owner_id = ? AND idea_id = ?`, a.AssetID, h.OwnerID, h.IdeaID).
			Scan(&red, &yellow, &approved)
		if errors.Is(err, sql.ErrNoRows) {
			return Handoff{}, ErrNotFound
		}
		if err != nil {
			return Handoff{}, err
		}
		if red == 1 || (yellow == 1 && approved == 0) {
			return Handoff{}, ErrAssetBlocked
		}
	}
	now := Now()
	h.Status = "prepared"
	h.Reason = ""
	h.CreatedAt = now
	h.UpdatedAt = now
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO handoffs (id, owner_id, idea_id, target, status, reason, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		h.ID, h.OwnerID, h.IdeaID, h.Target, h.Status, h.Reason, h.CreatedAt, h.UpdatedAt); err != nil {
		return Handoff{}, err
	}
	for _, a := range assets {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO handoff_assets (handoff_id, asset_id, derivative_name) VALUES (?, ?, ?)`,
			h.ID, a.AssetID, a.DerivativeName); err != nil {
			return Handoff{}, err
		}
	}
	h.Assets = assets
	return h, tx.Commit()
}

func (s *Store) Handoff(ctx context.Context, ownerID, id string) (Handoff, error) {
	return scanHandoff(s.DB.QueryRowContext(ctx,
		`SELECT `+handoffCols+` FROM handoffs WHERE id = ? AND owner_id = ?`, id, ownerID))
}

// HandoffAssets reads the frozen material of one handoff of the owner.
func (s *Store) HandoffAssets(ctx context.Context, ownerID, handoffID string) ([]HandoffAsset, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT ha.asset_id, ha.derivative_name
		FROM handoff_assets ha JOIN handoffs h ON h.id = ha.handoff_id
		WHERE ha.handoff_id = ? AND h.owner_id = ?
		ORDER BY ha.asset_id`, handoffID, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HandoffAsset{}
	for rows.Next() {
		var a HandoffAsset
		if err := rows.Scan(&a.AssetID, &a.DerivativeName); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// IdeaHandoffs lists the handoffs of one idea with their material.
func (s *Store) IdeaHandoffs(ctx context.Context, ownerID, ideaID string) ([]Handoff, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT `+handoffCols+` FROM handoffs
		WHERE owner_id = ? AND idea_id = ? ORDER BY created_at DESC`, ownerID, ideaID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Handoff{}
	for rows.Next() {
		h, err := scanHandoff(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].Assets, err = s.HandoffAssets(ctx, ownerID, out[i].ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Store) SetHandoffStatus(ctx context.Context, ownerID, id, status, reason string) (Handoff, error) {
	res, err := s.DB.ExecContext(ctx, `
		UPDATE handoffs SET status = ?, reason = ?, updated_at = ?
		WHERE id = ? AND owner_id = ?`, status, reason, Now(), id, ownerID)
	if err != nil {
		return Handoff{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Handoff{}, ErrNotFound
	}
	h, err := s.Handoff(ctx, ownerID, id)
	if err != nil {
		return Handoff{}, err
	}
	h.Assets, err = s.HandoffAssets(ctx, ownerID, id)
	return h, err
}

// ClaimHandoff atomically takes one prepared handoff for delivery: the
// conditional update moves it to delivered before the target runs, so only one
// of two concurrent delivery requests can win. It reports false when the row
// was no longer prepared.
func (s *Store) ClaimHandoff(ctx context.Context, ownerID, id string) (bool, error) {
	res, err := s.DB.ExecContext(ctx, `
		UPDATE handoffs SET status = 'delivered', updated_at = ?
		WHERE id = ? AND owner_id = ? AND status = 'prepared'`, Now(), id, ownerID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// ReleaseHandoff returns a claimed handoff to prepared after the target
// refused the package, so the owner can retry the delivery.
func (s *Store) ReleaseHandoff(ctx context.Context, ownerID, id string) error {
	_, err := s.DB.ExecContext(ctx, `
		UPDATE handoffs SET status = 'prepared', updated_at = ?
		WHERE id = ? AND owner_id = ? AND status = 'delivered'`, Now(), id, ownerID)
	return err
}

// HandoffBlocked reports whether the frozen material may no longer be handed
// over: an asset was deleted, moved, or is now red or unapproved yellow. It is
// repeated right before delivery, so a later block is caught again.
func (s *Store) HandoffBlocked(ctx context.Context, ownerID, handoffID string) (bool, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM handoff_assets ha
		JOIN handoffs h ON h.id = ha.handoff_id
		LEFT JOIN assets a ON a.id = ha.asset_id
		WHERE ha.handoff_id = ? AND h.owner_id = ?
		  AND (a.id IS NULL OR a.owner_id <> h.owner_id OR a.idea_id <> h.idea_id
		       OR a.red = 1 OR (a.yellow = 1 AND a.yellow_approved = 0))`,
		handoffID, ownerID).Scan(&n)
	return n > 0, err
}
