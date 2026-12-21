package store

import (
	"context"
	"database/sql"
	"errors"
)

type UserRecord struct {
	ID          string
	Email       string
	DisplayName string
}

// UpsertUser finds or creates the account identified by (issuer, subject) and
// refreshes the claims we display.
func (s *Store) UpsertUser(ctx context.Context, issuer, subject, email, name string) (UserRecord, error) {
	row := s.DB.QueryRowContext(ctx, `
		INSERT INTO users (id, issuer, subject, email, display_name, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (issuer, subject) DO UPDATE SET email = excluded.email, display_name = excluded.display_name
		RETURNING id, email, display_name`,
		NewID("user_"), issuer, subject, email, name, Now())
	var u UserRecord
	err := row.Scan(&u.ID, &u.Email, &u.DisplayName)
	return u, err
}

// UserByEmail resolves an account for a grant. Email is not unique (one person
// can end up with several subjects), so an ambiguous address is an error instead
// of silently picking the oldest account.
func (s *Store) UserByEmail(ctx context.Context, email string) (UserRecord, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, email, display_name FROM users WHERE email = ? ORDER BY created_at`, email)
	if err != nil {
		return UserRecord{}, err
	}
	defer rows.Close()
	var found []UserRecord
	for rows.Next() {
		var u UserRecord
		if err := rows.Scan(&u.ID, &u.Email, &u.DisplayName); err != nil {
			return UserRecord{}, err
		}
		found = append(found, u)
	}
	if err := rows.Err(); err != nil {
		return UserRecord{}, err
	}
	switch len(found) {
	case 0:
		return UserRecord{}, ErrNotFound
	case 1:
		return found[0], nil
	default:
		return UserRecord{}, ErrAmbiguousEmail
	}
}

func (s *Store) UserByID(ctx context.Context, id string) (UserRecord, error) {
	row := s.DB.QueryRowContext(ctx, `SELECT id, email, display_name FROM users WHERE id = ?`, id)
	var u UserRecord
	err := row.Scan(&u.ID, &u.Email, &u.DisplayName)
	if errors.Is(err, sql.ErrNoRows) {
		return UserRecord{}, ErrNotFound
	}
	return u, err
}

var ErrNotFound = errors.New("not found")

// ErrAmbiguousEmail means several accounts share one email address.
var ErrAmbiguousEmail = errors.New("ambiguous email")
