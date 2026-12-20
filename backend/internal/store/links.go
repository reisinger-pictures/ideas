package store

import (
	"context"
	"database/sql"
	"errors"
)

// LinkCandidate is one fetched image of a captured link that waits for the
// owner's selection. The bytes never leave the store except as the cleaned
// preview.
type LinkCandidate struct {
	ID        string `json:"id"`
	IdeaID    string `json:"idea_id"`
	SourceID  string `json:"source_id"`
	URL       string `json:"url"`
	Bytes     int64  `json:"bytes"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	CreatedAt string `json:"created_at"`
}

// NewLinkCandidate carries the image bytes of one fetched candidate. The
// original is kept for the later asset import; only the preview is served.
type NewLinkCandidate struct {
	LinkCandidate
	OwnerID string
	Data    []byte
	Preview []byte
}

const linkCandidateCols = `id, idea_id, source_id, url, bytes, width, height, created_at`

func scanLinkCandidate(row scanner) (LinkCandidate, error) {
	var c LinkCandidate
	err := row.Scan(&c.ID, &c.IdeaID, &c.SourceID, &c.URL, &c.Bytes, &c.Width, &c.Height, &c.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return LinkCandidate{}, ErrNotFound
	}
	return c, err
}

// ReplaceLinkCandidates swaps the candidates of one source in a single
// transaction: a retried import never stacks duplicates, and the old set stays
// visible until the new fetch succeeded.
func (s *Store) ReplaceLinkCandidates(ctx context.Context, sourceID string, candidates []NewLinkCandidate) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM link_candidates WHERE source_id = ?`, sourceID); err != nil {
		return err
	}
	for _, c := range candidates {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO link_candidates
				(id, owner_id, idea_id, source_id, url, bytes, width, height, data, preview, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			c.ID, c.OwnerID, c.IdeaID, c.SourceID, c.URL, c.Bytes, c.Width, c.Height,
			c.Data, c.Preview, c.CreatedAt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// LinkCandidates lists the pending candidates of one idea for its owner.
func (s *Store) LinkCandidates(ctx context.Context, ownerID, ideaID string) ([]LinkCandidate, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT `+linkCandidateCols+` FROM link_candidates
		WHERE idea_id = ? AND owner_id = ? ORDER BY rowid`, ideaID, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LinkCandidate{}
	for rows.Next() {
		c, err := scanLinkCandidate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// LinkCandidate loads one candidate with its original image bytes.
func (s *Store) LinkCandidate(ctx context.Context, ownerID, ideaID, id string) (LinkCandidate, []byte, error) {
	var c LinkCandidate
	var data []byte
	err := s.DB.QueryRowContext(ctx, `
		SELECT `+linkCandidateCols+`, data FROM link_candidates
		WHERE id = ? AND owner_id = ? AND idea_id = ?`, id, ownerID, ideaID).
		Scan(&c.ID, &c.IdeaID, &c.SourceID, &c.URL, &c.Bytes, &c.Width, &c.Height, &c.CreatedAt, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return LinkCandidate{}, nil, ErrNotFound
	}
	return c, data, err
}

// LinkCandidatePreview returns the cleaned preview of one candidate.
func (s *Store) LinkCandidatePreview(ctx context.Context, ownerID, id string) ([]byte, error) {
	var preview []byte
	err := s.DB.QueryRowContext(ctx,
		`SELECT preview FROM link_candidates WHERE id = ? AND owner_id = ?`, id, ownerID).Scan(&preview)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return preview, err
}

// DeleteLinkCandidates drops every candidate of one idea, after an import or
// when the owner discards them.
func (s *Store) DeleteLinkCandidates(ctx context.Context, ownerID, ideaID string) error {
	_, err := s.DB.ExecContext(ctx,
		`DELETE FROM link_candidates WHERE idea_id = ? AND owner_id = ?`, ideaID, ownerID)
	return err
}

// SetSourceStatus records the visible state of one link fetch ("running",
// "ready" or "error") and a short German hint for the error case.
func (s *Store) SetSourceStatus(ctx context.Context, sourceID, status, message string) error {
	_, err := s.DB.ExecContext(ctx,
		`UPDATE sources SET status = ?, error = ? WHERE id = ?`, status, message, sourceID)
	return err
}
