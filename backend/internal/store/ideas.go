package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

type Idea struct {
	ID        string   `json:"id"`
	OwnerID   string   `json:"-"`
	Title     string   `json:"title"`
	Body      string   `json:"body"`
	Status    string   `json:"status"`
	Favorite  bool     `json:"favorite"`
	Archived  bool     `json:"archived"`
	Tags      []string `json:"tags"`
	CreatedAt string   `json:"created_at"`
	UpdatedAt string   `json:"updated_at"`
	// Revision is the newest stored revision of the idea. AI results carry
	// the revision they were produced from, so the client can tell a stale
	// suggestion from a current one.
	Revision int `json:"revision"`
	// CoverAssetID is filled by the list endpoint for the inbox photo card.
	CoverAssetID string `json:"cover_asset_id,omitempty"`
	// ImageAssetIDs lists every visible image of the idea, oldest first, so
	// the material picker can offer more than the cover.
	ImageAssetIDs []string `json:"image_asset_ids,omitempty"`
}

// ideaCols reads every public idea field plus its newest revision. Queries
// using it must alias the ideas table as i.
const ideaCols = `i.id, i.owner_id, i.title, i.body, i.status, i.favorite, i.archived,
	i.created_at, i.updated_at,
	(SELECT COALESCE(MAX(r.revision), 0) FROM idea_revisions r WHERE r.idea_id = i.id)`

type scanner interface{ Scan(dest ...any) error }

func scanIdea(row scanner) (Idea, error) {
	var i Idea
	err := row.Scan(&i.ID, &i.OwnerID, &i.Title, &i.Body, &i.Status, &i.Favorite, &i.Archived,
		&i.CreatedAt, &i.UpdatedAt, &i.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return Idea{}, ErrNotFound
	}
	return i, err
}

type ListFilter struct {
	OwnerID  string
	Query    string
	Status   string
	Tag      string
	Favorite bool
	Archived bool
	Limit    int
	Offset   int
	// TextOnly restricts Query to title, body and tags instead of the full
	// search index, which also holds comments, transcripts and AI results.
	// The MCP surface sets it so search cannot become an oracle for fields
	// it must not expose.
	TextOnly bool
}

// CreateIdea stores a capture idempotently: the same client id from the same
// owner returns the existing idea instead of a duplicate.
func (s *Store) CreateIdea(ctx context.Context, ownerID, title, body, clientID string) (Idea, error) {
	if clientID != "" {
		if existing, err := s.ideaByClientID(ctx, ownerID, clientID); err == nil {
			return existing, nil
		}
	}
	id := NewID("idea_")
	now := Now()
	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO ideas (id, owner_id, title, body, status, favorite, archived, client_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, 'inbox', 0, 0, ?, ?, ?)`,
		id, ownerID, title, body, clientID, now, now)
	if err != nil && clientID != "" {
		if existing, lookupErr := s.ideaByClientID(ctx, ownerID, clientID); lookupErr == nil {
			return existing, nil
		}
	}
	if err != nil {
		return Idea{}, err
	}
	if _, err := s.DB.ExecContext(ctx, `
		INSERT INTO idea_revisions (id, idea_id, revision, title, body, created_by, created_at)
		VALUES (?, ?, 1, ?, ?, ?, ?)`, NewID("rev_"), id, title, body, ownerID, now); err != nil {
		return Idea{}, err
	}
	if err := s.ReindexIdea(ctx, id); err != nil {
		return Idea{}, err
	}
	return s.GetIdea(ctx, ownerID, id)
}

func (s *Store) ideaByClientID(ctx context.Context, ownerID, clientID string) (Idea, error) {
	return scanIdea(s.DB.QueryRowContext(ctx,
		`SELECT `+ideaCols+` FROM ideas i WHERE i.owner_id = ? AND i.client_id = ?`, ownerID, clientID))
}

func (s *Store) GetIdea(ctx context.Context, ownerID, id string) (Idea, error) {
	i, err := scanIdea(s.DB.QueryRowContext(ctx,
		`SELECT `+ideaCols+` FROM ideas i WHERE i.id = ? AND i.owner_id = ?`, id, ownerID))
	if err != nil {
		return Idea{}, err
	}
	i.Tags, err = s.ideaTags(ctx, id)
	return i, err
}

// GetIdeaReadable returns an idea the user owns or has an active read grant
// for. The returned bool reports whether the caller is the owner.
func (s *Store) GetIdeaReadable(ctx context.Context, userID, id string) (Idea, bool, error) {
	_, owner, err := s.RequireIdeaCapability(ctx, userID, id, CapabilityRead)
	if err != nil {
		return Idea{}, false, err
	}
	i, err := scanIdea(s.DB.QueryRowContext(ctx, `SELECT `+ideaCols+` FROM ideas i WHERE i.id = ?`, id))
	if err != nil {
		return Idea{}, false, err
	}
	i.Tags, err = s.ideaTags(ctx, id)
	return i, owner, err
}

// UpdateIdea stores one revision. The owner and an editor grant may edit; any
// other caller gets ErrNotFound. userID is the author of the revision. An edit
// grant never changes the owner's favorite or archived flags.
func (s *Store) UpdateIdea(ctx context.Context, userID, id, title, body, status string, favorite, archived bool) (Idea, error) {
	now := Now()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Idea{}, err
	}
	defer tx.Rollback()
	var ownerID string
	if err := tx.QueryRowContext(ctx, `SELECT owner_id FROM ideas WHERE id = ?`, id).Scan(&ownerID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Idea{}, ErrNotFound
		}
		return Idea{}, err
	}
	if ownerID != userID {
		var stored string
		err := tx.QueryRowContext(ctx, `
			SELECT capability FROM idea_grants
			WHERE idea_id = ? AND grantee_user_id = ? AND revoked_at IS NULL`,
			id, userID).Scan(&stored)
		if errors.Is(err, sql.ErrNoRows) {
			return Idea{}, ErrNotFound
		}
		if err != nil {
			return Idea{}, err
		}
		capability, ok := ParseCapability(stored)
		if !ok || !capability.Allows(CapabilityEdit) {
			return Idea{}, ErrNotFound
		}
		// Lifecycle flags belong to the owner: an edit grant may change
		// content and status, never favorite or archived.
		if err := tx.QueryRowContext(ctx,
			`SELECT favorite, archived FROM ideas WHERE id = ?`, id).Scan(&favorite, &archived); err != nil {
			return Idea{}, err
		}
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE ideas SET title = ?, body = ?, status = ?, favorite = ?, archived = ?, updated_at = ?
		WHERE id = ?`,
		title, body, status, favorite, archived, now, id)
	if err != nil {
		return Idea{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return Idea{}, ErrNotFound
	}
	var rev int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision), 0) + 1 FROM idea_revisions WHERE idea_id = ?`, id).Scan(&rev); err != nil {
		return Idea{}, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO idea_revisions (id, idea_id, revision, title, body, created_by, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, NewID("rev_"), id, rev, title, body, userID, now); err != nil {
		return Idea{}, err
	}
	if err := tx.Commit(); err != nil {
		return Idea{}, err
	}
	if err := s.ReindexIdea(ctx, id); err != nil {
		return Idea{}, err
	}
	updated, _, err := s.GetIdeaReadable(ctx, userID, id)
	return updated, err
}

func (s *Store) DeleteIdea(ctx context.Context, ownerID, id string) error {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM ideas WHERE id = ? AND owner_id = ?`, id, ownerID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	_, err = s.DB.ExecContext(ctx, `DELETE FROM idea_search WHERE idea_id = ?`, id)
	return err
}

func (s *Store) ListIdeas(ctx context.Context, f ListFilter) ([]Idea, error) {
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	var where []string
	var args []any
	where = append(where, "i.owner_id = ?")
	args = append(args, f.OwnerID)
	if f.Archived {
		where = append(where, "i.archived = 1")
	} else {
		where = append(where, "i.archived = 0")
	}
	if f.Status != "" {
		where = append(where, "i.status = ?")
		args = append(args, f.Status)
	}
	if f.Favorite {
		where = append(where, "i.favorite = 1")
	}
	if f.Tag != "" {
		where = append(where, `EXISTS (SELECT 1 FROM idea_tags it JOIN tags t ON t.id = it.tag_id
			WHERE it.idea_id = i.id AND t.name = ?)`)
		args = append(args, f.Tag)
	}
	if f.Query != "" {
		if f.TextOnly {
			like := "%" + f.Query + "%"
			where = append(where, `(i.title LIKE ? OR i.body LIKE ? OR EXISTS (
				SELECT 1 FROM idea_tags it JOIN tags t ON t.id = it.tag_id
				WHERE it.idea_id = i.id AND t.name LIKE ?))`)
			args = append(args, like, like, like)
		} else {
			where = append(where, `i.id IN (SELECT idea_id FROM idea_search WHERE idea_search MATCH ?)`)
			args = append(args, ftsQuery(f.Query))
		}
	}
	q := `SELECT ` + ideaCols + ` FROM ideas i WHERE ` + strings.Join(where, " AND ") +
		` ORDER BY i.updated_at DESC LIMIT ? OFFSET ?`
	args = append(args, f.Limit, f.Offset)
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Idea{}
	for rows.Next() {
		i, err := scanIdea(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for idx := range out {
		out[idx].Tags, err = s.ideaTags(ctx, out[idx].ID)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// IdeaImages maps every idea with a visible image to its image ids, oldest
// first. Red images never appear: they are blocked from previews and sharing.
func (s *Store) IdeaImages(ctx context.Context, ownerID string) (map[string][]string, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT idea_id, id FROM assets
		WHERE owner_id = ? AND kind = 'image' AND red = 0
		ORDER BY idea_id, created_at, id`, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var ideaID, assetID string
		if err := rows.Scan(&ideaID, &assetID); err != nil {
			return nil, err
		}
		out[ideaID] = append(out[ideaID], assetID)
	}
	return out, rows.Err()
}

// ListSharedIdeas returns the ideas another account granted the user read
// access to, newest change first. Revoked grants drop out immediately.
func (s *Store) ListSharedIdeas(ctx context.Context, userID string) ([]Idea, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT `+ideaCols+` FROM ideas i
		WHERE i.id IN (
			SELECT idea_id FROM idea_grants
			WHERE grantee_user_id = ? AND revoked_at IS NULL
		)
		ORDER BY i.updated_at DESC, i.id
		LIMIT 200`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Idea{}
	for rows.Next() {
		i, err := scanIdea(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for idx := range out {
		out[idx].Tags, err = s.ideaTags(ctx, out[idx].ID)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ftsQuery quotes every term so user input cannot inject FTS5 syntax.
func ftsQuery(q string) string {
	terms := strings.Fields(q)
	for i, t := range terms {
		terms[i] = `"` + strings.ReplaceAll(t, `"`, `""`) + `"`
	}
	return strings.Join(terms, " ")
}

func (s *Store) ReindexIdea(ctx context.Context, id string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := reindexIdeaTx(ctx, tx, id); err != nil {
		return err
	}
	return tx.Commit()
}

// reindexIdeaTx rebuilds the search row of one idea inside an existing
// transaction. Comments of blocked assets are left out: a red image (or an
// unapproved yellow one) must not become findable through its note, and the
// same rule keeps it out of the visual index.
func reindexIdeaTx(ctx context.Context, tx *sql.Tx, id string) error {
	var text string
	err := tx.QueryRowContext(ctx, `
		SELECT COALESCE(i.title, '') || ' ' || COALESCE(i.body, '') || ' ' ||
		       COALESCE((SELECT group_concat(t.name, ' ') FROM idea_tags it JOIN tags t ON t.id = it.tag_id WHERE it.idea_id = i.id), '') || ' ' ||
		       COALESCE((SELECT group_concat(ia.raw_comment || ' ' || ia.comment_take || ' ' || ia.comment_change || ' ' || ia.comment_avoid, ' ')
		                 FROM idea_assets ia JOIN assets a ON a.id = ia.asset_id
		                 WHERE ia.idea_id = i.id AND NOT `+blockedAsset("a")+`), '') || ' ' ||
		       COALESCE((SELECT group_concat(c.body, ' ') FROM idea_comments c WHERE c.idea_id = i.id), '') || ' ' ||
		       COALESCE((SELECT group_concat(r.content, ' ') FROM ai_results r WHERE r.idea_id = i.id AND r.kind = 'transcript'), '')
		FROM ideas i WHERE i.id = ?`, id).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM idea_search WHERE idea_id = ?`, id); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO idea_search (idea_id, text) VALUES (?, ?)`, id, text)
	return err
}

func (s *Store) ideaTags(ctx context.Context, ideaID string) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT t.name FROM idea_tags it JOIN tags t ON t.id = it.tag_id
		WHERE it.idea_id = ? ORDER BY t.name`, ideaID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

func (s *Store) SetTags(ctx context.Context, ownerID, ideaID string, names []string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var owner string
	if err := tx.QueryRowContext(ctx, `SELECT owner_id FROM ideas WHERE id = ?`, ideaID).Scan(&owner); err != nil {
		return ErrNotFound
	}
	if owner != ownerID {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM idea_tags WHERE idea_id = ?`, ideaID); err != nil {
		return err
	}
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		tagID := NewID("tag_")
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO tags (id, owner_id, name) VALUES (?, ?, ?)
			ON CONFLICT (owner_id, name) DO NOTHING`, tagID, ownerID, name); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT OR IGNORE INTO idea_tags (idea_id, tag_id) SELECT ?, id FROM tags WHERE owner_id = ? AND name = ?`,
			ideaID, ownerID, name); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) Tags(ctx context.Context, ownerID string) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT name FROM tags WHERE owner_id = ? ORDER BY name`, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

func (s *Store) AddSource(ctx context.Context, ideaID, url, title string) error {
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO sources (id, idea_id, url, title) VALUES (?, ?, ?, ?)`,
		NewID("src_"), ideaID, url, title)
	return err
}

func (s *Store) Sources(ctx context.Context, ideaID string) ([]map[string]string, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT url, title, COALESCE(fetched_at, ''), status, error
		FROM sources WHERE idea_id = ? ORDER BY rowid`, ideaID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]string{}
	for rows.Next() {
		var url, title, fetched, status, message string
		if err := rows.Scan(&url, &title, &fetched, &status, &message); err != nil {
			return nil, err
		}
		out = append(out, map[string]string{
			"url": url, "title": title, "fetched_at": fetched,
			"status": status, "error": message,
		})
	}
	return out, rows.Err()
}

// PersonLink is a private note about a person. It never grants access.
func (s *Store) AddPersonLink(ctx context.Context, ownerID, ideaID, note string) error {
	res, err := s.DB.ExecContext(ctx, `
		INSERT INTO person_links (id, idea_id, owner_id, note, created_at)
		SELECT ?, id, owner_id, ?, ? FROM ideas WHERE id = ? AND owner_id = ?`,
		NewID("person_"), note, Now(), ideaID, ownerID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Grant gives a named SSO account the requested capability on one idea. An
// existing row is revived and its capability replaced, so the owner can change
// one person's rights without revoking first. Only the owner may grant.
func (s *Store) Grant(ctx context.Context, ownerID, ideaID, granteeID string, capability Capability) error {
	if _, ok := ParseCapability(string(capability)); !ok {
		return ErrInvalidCapability
	}
	res, err := s.DB.ExecContext(ctx, `
		INSERT INTO idea_grants (id, idea_id, grantee_user_id, capability, created_at)
		SELECT ?, id, ?, ?, ? FROM ideas WHERE id = ? AND owner_id = ?
		ON CONFLICT (idea_id, grantee_user_id)
		DO UPDATE SET revoked_at = NULL, capability = excluded.capability`,
		NewID("grant_"), granteeID, capability, Now(), ideaID, ownerID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// RevokeGrant withdraws an active read grant. A missing or already revoked
// grant is reported as ErrNotFound so the API does not claim a revocation that
// never happened.
func (s *Store) RevokeGrant(ctx context.Context, ownerID, ideaID, granteeID string) error {
	res, err := s.DB.ExecContext(ctx, `
		UPDATE idea_grants SET revoked_at = ?
		WHERE idea_id = ? AND grantee_user_id = ? AND revoked_at IS NULL
		  AND idea_id IN (SELECT id FROM ideas WHERE owner_id = ?)`,
		Now(), ideaID, granteeID, ownerID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) Grants(ctx context.Context, ownerID, ideaID string) ([]map[string]string, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT g.grantee_user_id, u.email, g.capability, COALESCE(g.revoked_at, '')
		FROM idea_grants g
		JOIN users u ON u.id = g.grantee_user_id
		JOIN ideas i ON i.id = g.idea_id
		WHERE g.idea_id = ? AND i.owner_id = ? ORDER BY u.email`, ideaID, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]string{}
	for rows.Next() {
		var id, email, capability, revoked string
		if err := rows.Scan(&id, &email, &capability, &revoked); err != nil {
			return nil, err
		}
		out = append(out, map[string]string{
			"user_id": id, "email": email, "capability": capability, "revoked_at": revoked,
		})
	}
	return out, rows.Err()
}

// SharedAsset is the minimal asset view of a granted reader: no original file
// name, no content hash and no stored path. Preview bytes come from the
// separate, access-checked preview endpoint.
type SharedAsset struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Mime      string `json:"mime"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Yellow    bool   `json:"yellow"`
	CreatedAt string `json:"created_at"`
}

// SharedAssets lists assets visible to a reader: only images of the granted
// idea that are not red and whose yellow mark was approved by the owner.
func (s *Store) SharedAssets(ctx context.Context, ideaID string) ([]SharedAsset, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT id, kind, mime, width, height, yellow, created_at
		FROM assets
		WHERE idea_id = ? AND kind = 'image' AND red = 0
		  AND (yellow = 0 OR yellow_approved = 1)
		ORDER BY created_at`, ideaID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SharedAsset{}
	for rows.Next() {
		var a SharedAsset
		if err := rows.Scan(&a.ID, &a.Kind, &a.Mime, &a.Width, &a.Height, &a.Yellow, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
