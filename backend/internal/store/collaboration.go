package store

import (
	"context"
	"database/sql"
	"errors"
)

// Capability is what an explicit idea grant allows, in ascending order:
// read < comment < edit. The owner always has edit.
type Capability string

const (
	CapabilityRead    Capability = "read"
	CapabilityComment Capability = "comment"
	CapabilityEdit    Capability = "edit"
)

// ErrInvalidCapability reports a grant capability outside the known set.
var ErrInvalidCapability = errors.New("invalid capability")

// ParseCapability validates one capability value.
func ParseCapability(value string) (Capability, bool) {
	capability := Capability(value)
	switch capability {
	case CapabilityRead, CapabilityComment, CapabilityEdit:
		return capability, true
	}
	return "", false
}

func (c Capability) rank() int {
	switch c {
	case CapabilityRead:
		return 1
	case CapabilityComment:
		return 2
	case CapabilityEdit:
		return 3
	}
	return 0
}

// Allows reports whether this capability covers a needed one. An unknown
// value covers nothing, so a corrupted grant row fails closed.
func (c Capability) Allows(need Capability) bool {
	return c.rank() > 0 && need.rank() > 0 && c.rank() >= need.rank()
}

// IdeaAccess reports what userID may do with one idea and whether it is the
// owner. Only an active idea_grants row grants access; person_links are never
// consulted.
func (s *Store) IdeaAccess(ctx context.Context, userID, ideaID string) (Capability, bool, error) {
	var ownerID string
	err := s.DB.QueryRowContext(ctx, `SELECT owner_id FROM ideas WHERE id = ?`, ideaID).Scan(&ownerID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, ErrNotFound
	}
	if err != nil {
		return "", false, err
	}
	if ownerID == userID {
		return CapabilityEdit, true, nil
	}
	var stored string
	err = s.DB.QueryRowContext(ctx, `
		SELECT capability FROM idea_grants
		WHERE idea_id = ? AND grantee_user_id = ? AND revoked_at IS NULL`,
		ideaID, userID).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, ErrNotFound
	}
	if err != nil {
		return "", false, err
	}
	capability, ok := ParseCapability(stored)
	if !ok {
		return "", false, ErrNotFound
	}
	return capability, false, nil
}

// RequireIdeaCapability enforces one capability server-side. Every denied
// caller gets ErrNotFound, so the API never reveals that an idea exists.
func (s *Store) RequireIdeaCapability(ctx context.Context, userID, ideaID string, need Capability) (Capability, bool, error) {
	capability, owner, err := s.IdeaAccess(ctx, userID, ideaID)
	if err != nil {
		return "", false, err
	}
	if !capability.Allows(need) {
		return "", false, ErrNotFound
	}
	return capability, owner, nil
}

// IdeaComment is one discussion comment on an idea. The author address is
// shown; the internal author id is not part of the JSON answer.
type IdeaComment struct {
	ID          string `json:"id"`
	AuthorID    string `json:"-"`
	AuthorEmail string `json:"author_email"`
	Body        string `json:"body"`
	CreatedAt   string `json:"created_at"`
}

// IdeaComments lists the comments of an idea for anyone with read access.
// Accounts without a grant get ErrNotFound, the same answer as for the idea.
func (s *Store) IdeaComments(ctx context.Context, userID, ideaID string) ([]IdeaComment, error) {
	if _, _, err := s.RequireIdeaCapability(ctx, userID, ideaID, CapabilityRead); err != nil {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx, `
		SELECT c.id, c.author_id, u.email, c.body, c.created_at
		FROM idea_comments c JOIN users u ON u.id = c.author_id
		WHERE c.idea_id = ? ORDER BY c.created_at, c.id`, ideaID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []IdeaComment{}
	for rows.Next() {
		var c IdeaComment
		if err := rows.Scan(&c.ID, &c.AuthorID, &c.AuthorEmail, &c.Body, &c.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// AddIdeaComment stores one comment for a caller with at least comment access.
// The comment and the refreshed search row are written in one transaction, so
// a fresh comment body is searchable immediately.
func (s *Store) AddIdeaComment(ctx context.Context, userID, ideaID, body string) (IdeaComment, error) {
	if _, _, err := s.RequireIdeaCapability(ctx, userID, ideaID, CapabilityComment); err != nil {
		return IdeaComment{}, err
	}
	comment := IdeaComment{
		ID:        NewID("icomment_"),
		AuthorID:  userID,
		Body:      body,
		CreatedAt: Now(),
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return IdeaComment{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO idea_comments (id, idea_id, author_id, body, created_at)
		VALUES (?, ?, ?, ?, ?)`,
		comment.ID, ideaID, userID, body, comment.CreatedAt); err != nil {
		return IdeaComment{}, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT email FROM users WHERE id = ?`, userID).
		Scan(&comment.AuthorEmail); err != nil {
		return IdeaComment{}, err
	}
	if err := reindexIdeaTx(ctx, tx, ideaID); err != nil {
		return IdeaComment{}, err
	}
	if err := tx.Commit(); err != nil {
		return IdeaComment{}, err
	}
	return comment, nil
}
