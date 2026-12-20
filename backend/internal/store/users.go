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

func (s *Store) UserByEmail(ctx context.Context, email string) (UserRecord, error) {
	row := s.DB.QueryRowContext(ctx, `SELECT id, email, display_name FROM users WHERE email = ? ORDER BY created_at LIMIT 1`, email)
	var u UserRecord
	err := row.Scan(&u.ID, &u.Email, &u.DisplayName)
	if errors.Is(err, sql.ErrNoRows) {
		return UserRecord{}, ErrNotFound
	}
	return u, err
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
