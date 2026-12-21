package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Invitation is one invited guest of a publication. The token exists only in
// the invitation link; the row keeps its hash and the owner's label.
type Invitation struct {
	ID            string `json:"id"`
	PublicationID string `json:"-"`
	Email         string `json:"email"`
	Name          string `json:"name"`
	CreatedAt     string `json:"created_at"`
	RevokedAt     string `json:"revoked_at,omitempty"`
}

// GuestSelection is one guest's decision on one picture of the stand.
type GuestSelection struct {
	AssetID   string `json:"asset_id"`
	Favorite  bool   `json:"favorite"`
	Note      string `json:"note"`
	UpdatedAt string `json:"updated_at"`
}

// InvitationFeedback is an invitation together with everything that guest
// decided. Only the publication owner receives it.
type InvitationFeedback struct {
	Invitation Invitation       `json:"invitation"`
	Selections []GuestSelection `json:"selections"`
}

// CreateInvitation records a personal invitation for a publication. The
// owner check is part of the insert, so a foreign publication is ErrNotFound.
func (s *Store) CreateInvitation(ctx context.Context, ownerID, publicationID, tokenHash, email, name string) (Invitation, error) {
	inv := Invitation{
		ID:            NewID("inv_"),
		PublicationID: publicationID,
		Email:         email,
		Name:          name,
		CreatedAt:     Now(),
	}
	res, err := s.DB.ExecContext(ctx, `
		INSERT INTO share_recipients (id, publication_id, email, name, token_hash, created_at)
		SELECT ?, p.id, ?, ?, ?, ?
		FROM publications p
		WHERE p.id = ? AND p.owner_id = ? AND p.revoked_at IS NULL`,
		inv.ID, email, name, tokenHash, inv.CreatedAt, publicationID, ownerID)
	if err != nil {
		return Invitation{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Invitation{}, ErrNotFound
	}
	return inv, nil
}

// InvitationByToken verifies an invitation token against the stored recipient
// and the still active stand. It returns ErrNotFound for an unknown, revoked
// or expired invitation, and for a stand whose publication or any of its
// images is blocked now. The recipient row is the identity: nothing is taken
// from a cookie or a request field.
func (s *Store) InvitationByToken(ctx context.Context, tokenHash string) (Invitation, Publication, error) {
	var inv Invitation
	var p Publication
	var expires, revoked, invitationRevoked sql.NullString
	err := s.DB.QueryRowContext(ctx, `
		SELECT sr.id, sr.publication_id, sr.email, sr.name, sr.created_at, sr.revoked_at,
		       p.id, p.board_id, p.owner_id, p.snapshot, p.password_hash,
		       p.expires_at, p.revoked_at, p.created_at
		FROM share_recipients sr
		JOIN publications p ON p.id = sr.publication_id
		WHERE sr.token_hash = ?`, tokenHash).
		Scan(&inv.ID, &inv.PublicationID, &inv.Email, &inv.Name, &inv.CreatedAt, &invitationRevoked,
			&p.ID, &p.BoardID, &p.OwnerID, &p.Snapshot, &p.PasswordHash,
			&expires, &revoked, &p.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Invitation{}, Publication{}, ErrNotFound
	}
	if err != nil {
		return Invitation{}, Publication{}, err
	}
	inv.RevokedAt = invitationRevoked.String
	p.ExpiresAt, p.RevokedAt = expires.String, revoked.String
	if inv.RevokedAt != "" || p.RevokedAt != "" || PublicationExpired(p.ExpiresAt, time.Now()) {
		return Invitation{}, Publication{}, ErrNotFound
	}
	blocked, err := s.PublicationBlocked(ctx, p.ID)
	if err != nil {
		return Invitation{}, Publication{}, err
	}
	if blocked {
		return Invitation{}, Publication{}, ErrNotFound
	}
	return inv, p, nil
}

// Invitations lists every invitation of a publication with the guest's
// selections. It is owner-scoped: a foreign publication is ErrNotFound.
func (s *Store) Invitations(ctx context.Context, ownerID, publicationID string) ([]InvitationFeedback, error) {
	var n int
	if err := s.DB.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM publications WHERE id = ? AND owner_id = ?`,
		publicationID, ownerID).Scan(&n); err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, ErrNotFound
	}
	rows, err := s.DB.QueryContext(ctx, `
		SELECT id, publication_id, email, name, created_at, COALESCE(revoked_at, '')
		FROM share_recipients
		WHERE publication_id = ?
		ORDER BY created_at, id`, publicationID)
	if err != nil {
		return nil, err
	}
	out := []InvitationFeedback{}
	index := map[string]int{}
	for rows.Next() {
		var f InvitationFeedback
		if err := rows.Scan(&f.Invitation.ID, &f.Invitation.PublicationID,
			&f.Invitation.Email, &f.Invitation.Name, &f.Invitation.CreatedAt,
			&f.Invitation.RevokedAt); err != nil {
			rows.Close()
			return nil, err
		}
		f.Selections = []GuestSelection{}
		index[f.Invitation.ID] = len(out)
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	selRows, err := s.DB.QueryContext(ctx, `
		SELECT se.recipient_id, se.asset_id, se.favorite, se.note, se.updated_at
		FROM selections se
		JOIN share_recipients sr ON sr.id = se.recipient_id
		WHERE sr.publication_id = ?
		ORDER BY se.updated_at, se.asset_id`, publicationID)
	if err != nil {
		return nil, err
	}
	defer selRows.Close()
	for selRows.Next() {
		var recipientID string
		var sel GuestSelection
		if err := selRows.Scan(&recipientID, &sel.AssetID, &sel.Favorite, &sel.Note, &sel.UpdatedAt); err != nil {
			return nil, err
		}
		if i, ok := index[recipientID]; ok {
			out[i].Selections = append(out[i].Selections, sel)
		}
	}
	return out, selRows.Err()
}

// InvitationSelections is everything one guest decided, and only that guest's
// rows. The recipient id comes from a verified invitation token.
func (s *Store) InvitationSelections(ctx context.Context, recipientID string) ([]GuestSelection, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT asset_id, favorite, note, updated_at
		FROM selections
		WHERE recipient_id = ?
		ORDER BY asset_id`, recipientID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GuestSelection{}
	for rows.Next() {
		var sel GuestSelection
		if err := rows.Scan(&sel.AssetID, &sel.Favorite, &sel.Note, &sel.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, sel)
	}
	return out, rows.Err()
}

// UpsertInvitationSelection stores one guest's decision. The recipient must
// belong to the publication and the asset must be part of its frozen stand;
// both checks run in the same transaction as the write. An empty decision
// (no favourite, no note) removes the row.
func (s *Store) UpsertInvitationSelection(ctx context.Context, recipientID, publicationID, assetID string, favorite bool, note string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM share_recipients sr
		JOIN publication_assets pa ON pa.publication_id = sr.publication_id
		WHERE sr.id = ? AND sr.publication_id = ? AND sr.revoked_at IS NULL AND pa.asset_id = ?`,
		recipientID, publicationID, assetID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	if !favorite && note == "" {
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM selections WHERE recipient_id = ? AND asset_id = ?`,
			recipientID, assetID); err != nil {
			return err
		}
		return tx.Commit()
	}
	now := Now()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO selections (id, recipient_id, asset_id, favorite, note, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (recipient_id, asset_id) DO UPDATE SET
			favorite = excluded.favorite,
			note = excluded.note,
			updated_at = excluded.updated_at`,
		NewID("sel_"), recipientID, assetID, favorite, note, now, now); err != nil {
		return err
	}
	return tx.Commit()
}
