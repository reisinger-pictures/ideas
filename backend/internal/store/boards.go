package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

type Board struct {
	ID        string    `json:"id"`
	OwnerID   string    `json:"-"`
	IdeaID    string    `json:"idea_id"`
	Title     string    `json:"title"`
	Template  string    `json:"template"`
	CreatedAt string    `json:"created_at"`
	UpdatedAt string    `json:"updated_at"`
	Sections  []Section `json:"sections"`
}

type Section struct {
	ID       string  `json:"id"`
	Title    string  `json:"title"`
	Kind     string  `json:"kind"`
	Position int     `json:"position"`
	Blocks   []Block `json:"blocks"`
}

type Block struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	AssetID string `json:"asset_id,omitempty"`
	// AssetIDs holds the pictures of a gallery block, in display order.
	AssetIDs []string `json:"asset_ids,omitempty"`
	IdeaID   string   `json:"idea_id,omitempty"`
	Text     string   `json:"text,omitempty"`
	Position int      `json:"position"`
	Pinned   bool     `json:"pinned"`
	// Display is how the block is shown: "" (auto), "single", "gallery" or "text".
	Display string `json:"display,omitempty"`
}

// encodeAssetIDs stores a gallery's asset ids as one JSON column value.
func encodeAssetIDs(ids []string) string {
	if len(ids) == 0 {
		return ""
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return ""
	}
	return string(raw)
}

// decodeAssetIDs reads the gallery column; an unreadable value means no
// pictures, never a stored row that fails the whole board load.
func decodeAssetIDs(raw string) []string {
	if raw == "" {
		return nil
	}
	var ids []string
	if err := json.Unmarshal([]byte(raw), &ids); err != nil {
		return nil
	}
	return ids
}

type Publication struct {
	ID           string `json:"id"`
	BoardID      string `json:"board_id"`
	OwnerID      string `json:"-"`
	Snapshot     string `json:"-"`
	PasswordHash string `json:"-"`
	ExpiresAt    string `json:"expires_at,omitempty"`
	RevokedAt    string `json:"revoked_at,omitempty"`
	CreatedAt    string `json:"created_at"`
}

// ErrRedAsset rejects a publication whose stand contains a red marked asset.
var ErrRedAsset = errors.New("red asset cannot be published")

// ErrBlockAsset rejects a board write whose block references an asset that is
// missing or not the owner's. The API answers it with a 400, never with the
// asset's existence.
var ErrBlockAsset = errors.New("block asset is not the owner's")

func (s *Store) CreateBoard(ctx context.Context, ownerID, ideaID, title, template string) (Board, error) {
	id := NewID("board_")
	now := Now()
	if title == "" {
		title = "Moodboard"
	}
	if template == "" {
		template = "hero"
	}
	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO boards (id, owner_id, idea_id, title, template, created_at, updated_at)
		VALUES (?, ?, NULLIF(?, ''), ?, ?, ?, ?)`, id, ownerID, ideaID, title, template, now, now)
	if err != nil {
		return Board{}, err
	}
	if _, err := s.DB.ExecContext(ctx, `
		INSERT INTO sections (id, board_id, position, title, kind) VALUES (?, ?, 0, ?, 'gallery')`,
		NewID("sec_"), id, title); err != nil {
		return Board{}, err
	}
	return s.Board(ctx, ownerID, id)
}

func (s *Store) Board(ctx context.Context, ownerID, id string) (Board, error) {
	var b Board
	var idea sql.NullString
	err := s.DB.QueryRowContext(ctx, `
		SELECT id, owner_id, COALESCE(idea_id, ''), title, template, created_at, updated_at
		FROM boards WHERE id = ? AND owner_id = ?`, id, ownerID).
		Scan(&b.ID, &b.OwnerID, &idea, &b.Title, &b.Template, &b.CreatedAt, &b.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Board{}, ErrNotFound
	}
	if err != nil {
		return Board{}, err
	}
	b.IdeaID = idea.String
	rows, err := s.DB.QueryContext(ctx, `SELECT id, title, kind, position FROM sections WHERE board_id = ? ORDER BY position`, id)
	if err != nil {
		return Board{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var sec Section
		if err := rows.Scan(&sec.ID, &sec.Title, &sec.Kind, &sec.Position); err != nil {
			return Board{}, err
		}
		sec.Blocks, err = s.blocks(ctx, sec.ID)
		if err != nil {
			return Board{}, err
		}
		b.Sections = append(b.Sections, sec)
	}
	return b, rows.Err()
}

func (s *Store) blocks(ctx context.Context, sectionID string) ([]Block, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT id, kind, COALESCE(asset_id, ''), COALESCE(idea_id, ''), text, position, pinned, display, asset_ids
		FROM blocks WHERE section_id = ? ORDER BY position`, sectionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Block{}
	for rows.Next() {
		var b Block
		var assetIDs string
		if err := rows.Scan(&b.ID, &b.Kind, &b.AssetID, &b.IdeaID, &b.Text, &b.Position, &b.Pinned, &b.Display, &assetIDs); err != nil {
			return nil, err
		}
		b.AssetIDs = decodeAssetIDs(assetIDs)
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) Boards(ctx context.Context, ownerID string) ([]Board, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT id FROM boards WHERE owner_id = ? ORDER BY updated_at DESC`, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	out := make([]Board, 0, len(ids))
	for _, id := range ids {
		b, err := s.Board(ctx, ownerID, id)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}

// ReplaceBoardContent writes sections and blocks in one transaction; optional
// title and template update the board itself. Every referenced asset and idea
// must belong to the owner.
func (s *Store) ReplaceBoardContent(ctx context.Context, ownerID, boardID string, title, template *string, sections []Section) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM boards WHERE id = ? AND owner_id = ?`, boardID, ownerID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sections WHERE board_id = ?`, boardID); err != nil {
		return err
	}
	for si, sec := range sections {
		sectionID := NewID("sec_")
		title := sec.Title
		if title == "" {
			title = "Kapitel"
		}
		kind := sec.Kind
		if kind == "" {
			kind = "gallery"
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO sections (id, board_id, position, title, kind) VALUES (?, ?, ?, ?, ?)`,
			sectionID, boardID, si, title, kind); err != nil {
			return err
		}
		for bi, b := range sec.Blocks {
			// Defense in depth behind the API: the display has no database
			// constraint, and a gallery over the limit would break the guest
			// layout. Direct SQL callers still bypass this.
			switch b.Display {
			case "", "single", "gallery", "text":
			default:
				return fmt.Errorf("block display %q is not supported", b.Display)
			}
			if len(b.AssetIDs) > 4 {
				return fmt.Errorf("a gallery holds at most 4 images, got %d", len(b.AssetIDs))
			}
			// Every referenced asset must be the owner's: a foreign or
			// unknown id is a bad block write (400), never a hint that the
			// asset exists under someone else.
			assetIDs := append([]string{}, b.AssetIDs...)
			if b.AssetID != "" {
				assetIDs = append(assetIDs, b.AssetID)
			}
			for _, assetID := range assetIDs {
				var owner string
				if err := tx.QueryRowContext(ctx, `SELECT owner_id FROM assets WHERE id = ?`, assetID).Scan(&owner); err != nil || owner != ownerID {
					return ErrBlockAsset
				}
			}
			var assetID any
			if b.AssetID != "" {
				assetID = b.AssetID
			}
			var ideaID any
			if b.IdeaID != "" {
				var owner string
				if err := tx.QueryRowContext(ctx, `SELECT owner_id FROM ideas WHERE id = ?`, b.IdeaID).Scan(&owner); err != nil || owner != ownerID {
					return ErrNotFound
				}
				ideaID = b.IdeaID
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO blocks (id, section_id, position, kind, asset_id, idea_id, text, pinned, display, asset_ids)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				NewID("blk_"), sectionID, bi, b.Kind, assetID, ideaID, b.Text, b.Pinned, b.Display, encodeAssetIDs(b.AssetIDs)); err != nil {
				return err
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE boards SET updated_at = ? WHERE id = ?`, Now(), boardID); err != nil {
		return err
	}
	if title != nil {
		if _, err := tx.ExecContext(ctx, `UPDATE boards SET title = ? WHERE id = ?`, *title, boardID); err != nil {
			return err
		}
	}
	if template != nil && *template != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE boards SET template = ? WHERE id = ?`, *template, boardID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) DeleteBoard(ctx context.Context, ownerID, id string) error {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM boards WHERE id = ? AND owner_id = ?`, id, ownerID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// PublicationIDsByBoard lists the publications a board will take with it when
// it is deleted (publications cascade on the board's foreign key), so the
// caller can also remove their image derivatives from disk.
func (s *Store) PublicationIDsByBoard(ctx context.Context, ownerID, boardID string) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id FROM publications WHERE board_id = ? AND owner_id = ?`, boardID, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// CreatePublication freezes the rendered stand and records which assets it
// shows, with their clean derivative names.
func (s *Store) CreatePublication(ctx context.Context, id, ownerID, boardID, snapshot, passwordHash, expiresAt string, assets map[string]string) (Publication, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Publication{}, err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM boards WHERE id = ? AND owner_id = ?`, boardID, ownerID).Scan(&n); err != nil {
		return Publication{}, err
	}
	if n == 0 {
		return Publication{}, ErrNotFound
	}
	p := Publication{ID: id, BoardID: boardID, OwnerID: ownerID, Snapshot: snapshot,
		PasswordHash: passwordHash, ExpiresAt: expiresAt, CreatedAt: Now()}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO publications (id, board_id, owner_id, snapshot, password_hash, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?, NULLIF(?, ''), ?)`,
		p.ID, boardID, ownerID, snapshot, passwordHash, expiresAt, p.CreatedAt); err != nil {
		return Publication{}, err
	}
	for assetID, derivative := range assets {
		var red, yellow, approved int
		if err := tx.QueryRowContext(ctx,
			`SELECT red, yellow, yellow_approved FROM assets WHERE id = ? AND owner_id = ?`,
			assetID, ownerID).Scan(&red, &yellow, &approved); err != nil {
			return Publication{}, ErrNotFound
		}
		if red == 1 {
			return Publication{}, ErrRedAsset
		}
		if yellow == 1 && approved == 0 {
			return Publication{}, ErrAssetBlocked
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO publication_assets (publication_id, asset_id, derivative_name) VALUES (?, ?, ?)`,
			p.ID, assetID, derivative); err != nil {
			return Publication{}, err
		}
	}
	return p, tx.Commit()
}

func (s *Store) Publication(ctx context.Context, ownerID, id string) (Publication, error) {
	var p Publication
	var expires, revoked sql.NullString
	err := s.DB.QueryRowContext(ctx, `
		SELECT id, board_id, owner_id, snapshot, password_hash, expires_at, revoked_at, created_at
		FROM publications WHERE id = ? AND owner_id = ?`, id, ownerID).
		Scan(&p.ID, &p.BoardID, &p.OwnerID, &p.Snapshot, &p.PasswordHash, &expires, &revoked, &p.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Publication{}, ErrNotFound
	}
	p.ExpiresAt, p.RevokedAt = expires.String, revoked.String
	return p, err
}

func (s *Store) CreateShareLink(ctx context.Context, ownerID, publicationID, tokenHash string) (string, error) {
	id := NewID("share_")
	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO share_links (id, publication_id, token_hash, created_at)
		SELECT ?, id, ?, ? FROM publications WHERE id = ? AND owner_id = ?`,
		id, tokenHash, Now(), publicationID, ownerID)
	return id, err
}

func (s *Store) RevokePublication(ctx context.Context, ownerID, id string) error {
	_, err := s.DB.ExecContext(ctx, `
		UPDATE publications SET revoked_at = ?
		WHERE id = ? AND owner_id = ? AND revoked_at IS NULL`, Now(), id, ownerID)
	return err
}

// Publications lists the still active publications of a board, newest first.
// The share link itself is not recoverable here: only its token hash is stored.
func (s *Store) Publications(ctx context.Context, ownerID, boardID string) ([]Publication, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT id, board_id, owner_id, password_hash, expires_at, revoked_at, created_at
		FROM publications
		WHERE board_id = ? AND owner_id = ? AND revoked_at IS NULL
		ORDER BY created_at DESC`, boardID, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Publication
	for rows.Next() {
		var p Publication
		var expires, revoked sql.NullString
		if err := rows.Scan(&p.ID, &p.BoardID, &p.OwnerID, &p.PasswordHash, &expires, &revoked, &p.CreatedAt); err != nil {
			return nil, err
		}
		p.ExpiresAt, p.RevokedAt = expires.String, revoked.String
		out = append(out, p)
	}
	return out, rows.Err()
}

// PublicationByToken resolves a public share token. It returns ErrNotFound
// when the link is unknown, revoked or expired, or when any asset of the
// stand is now blocked (red, or yellow without approval) - a later block must
// kill old stands too.
func (s *Store) PublicationByToken(ctx context.Context, tokenHash string) (Publication, error) {
	var p Publication
	var expires, revoked sql.NullString
	err := s.DB.QueryRowContext(ctx, `
		SELECT p.id, p.board_id, p.owner_id, p.snapshot, p.password_hash,
		       p.expires_at, p.revoked_at, p.created_at
		FROM share_links sl JOIN publications p ON p.id = sl.publication_id
		WHERE sl.token_hash = ? AND sl.revoked_at IS NULL`, tokenHash).
		Scan(&p.ID, &p.BoardID, &p.OwnerID, &p.Snapshot, &p.PasswordHash,
			&expires, &revoked, &p.CreatedAt)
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
	blocked, err := s.PublicationBlocked(ctx, p.ID)
	if err != nil {
		return Publication{}, err
	}
	if blocked {
		return Publication{}, ErrNotFound
	}
	return p, nil
}
