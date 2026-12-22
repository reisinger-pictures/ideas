package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// Branding is the per-organisation look of guest pages and PDFs. Every field
// is optional: an empty branding keeps the neutral defaults, and Accent is a
// "#RRGGBB" colour that the API validates before it is stored.
type Branding struct {
	Name    string `json:"name,omitempty"`
	Tagline string `json:"tagline,omitempty"`
	Accent  string `json:"accent,omitempty"`
}

// IsZero reports whether the branding would change nothing.
func (b Branding) IsZero() bool {
	return b.Name == "" && b.Tagline == "" && b.Accent == ""
}

// Organisation is a group of accounts that share one branding.
type Organisation struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Branding  Branding `json:"branding"`
	CreatedAt string   `json:"created_at"`
	UpdatedAt string   `json:"updated_at"`
}

// CreateOrganisation adds an organisation without members. The caller decides
// who joins it (see AssignOrganisation).
func (s *Store) CreateOrganisation(ctx context.Context, name string) (Organisation, error) {
	id := NewID("org_")
	now := Now()
	if _, err := s.DB.ExecContext(ctx, `
		INSERT INTO organisations (id, name, branding, created_at, updated_at)
		VALUES (?, ?, '{}', ?, ?)`, id, name, now, now); err != nil {
		return Organisation{}, err
	}
	return s.Organisation(ctx, id)
}

// Organisation reads one organisation by id.
func (s *Store) Organisation(ctx context.Context, id string) (Organisation, error) {
	var o Organisation
	var raw string
	err := s.DB.QueryRowContext(ctx, `
		SELECT id, name, branding, created_at, updated_at FROM organisations WHERE id = ?`, id).
		Scan(&o.ID, &o.Name, &raw, &o.CreatedAt, &o.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Organisation{}, ErrNotFound
	}
	if err != nil {
		return Organisation{}, err
	}
	if err := json.Unmarshal([]byte(raw), &o.Branding); err != nil {
		return Organisation{}, err
	}
	return o, nil
}

// AssignOrganisation moves one account into an organisation (or out of it
// with an empty id).
func (s *Store) AssignOrganisation(ctx context.Context, userID, organisationID string) error {
	var id any
	if organisationID != "" {
		id = organisationID
	}
	res, err := s.DB.ExecContext(ctx, `UPDATE users SET organisation_id = ? WHERE id = ?`, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// OrganisationForUser resolves the organisation of an account. An account
// without one gets ErrNotFound; callers then use empty branding.
func (s *Store) OrganisationForUser(ctx context.Context, userID string) (Organisation, error) {
	var id string
	err := s.DB.QueryRowContext(ctx, `
		SELECT organisation_id FROM users WHERE id = ? AND organisation_id IS NOT NULL`, userID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return Organisation{}, ErrNotFound
	}
	if err != nil {
		return Organisation{}, err
	}
	return s.Organisation(ctx, id)
}

// BrandingForUser returns the organisation branding of an account, or an empty
// branding when the account has no organisation.
func (s *Store) BrandingForUser(ctx context.Context, userID string) (Branding, error) {
	o, err := s.OrganisationForUser(ctx, userID)
	if errors.Is(err, ErrNotFound) {
		return Branding{}, nil
	}
	if err != nil {
		return Branding{}, err
	}
	return o.Branding, nil
}

// SaveOrganisationBranding replaces the branding of the caller's organisation.
// Without an organisation nothing is saved: the caller must not silently
// invent one.
func (s *Store) SaveOrganisationBranding(ctx context.Context, userID string, b Branding) (Organisation, error) {
	raw, err := json.Marshal(b)
	if err != nil {
		return Organisation{}, err
	}
	res, err := s.DB.ExecContext(ctx, `
		UPDATE organisations SET branding = ?, updated_at = ?
		WHERE id = (SELECT organisation_id FROM users WHERE id = ?)`,
		string(raw), Now(), userID)
	if err != nil {
		return Organisation{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Organisation{}, ErrNotFound
	}
	return s.OrganisationForUser(ctx, userID)
}
