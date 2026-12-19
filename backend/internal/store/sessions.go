package store

import (
	"context"
	"errors"
	"time"
)

type SessionRecord struct {
	UserID      string
	Email       string
	DisplayName string
	CSRF        string
	ExpiresAt   time.Time
}

func (s *Store) CreateSession(ctx context.Context, id, userID, csrf string, expires time.Time) error {
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO sessions (id, user_id, csrf, expires_at, created_at) VALUES (?, ?, ?, ?, ?)`,
		id, userID, csrf, FormatTime(expires), Now())
	return err
}

func (s *Store) Session(ctx context.Context, id string) (SessionRecord, error) {
	row := s.DB.QueryRowContext(ctx, `
		SELECT u.id, u.email, u.display_name, s.csrf, s.expires_at
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.id = ?`, id)
	var rec SessionRecord
	var expires string
	if err := row.Scan(&rec.UserID, &rec.Email, &rec.DisplayName, &rec.CSRF, &expires); err != nil {
		return SessionRecord{}, err
	}
	t, err := time.Parse(time.RFC3339Nano, expires)
	if err != nil {
		return SessionRecord{}, err
	}
	rec.ExpiresAt = t
	if time.Now().After(t) {
		_ = s.DeleteSession(ctx, id)
		return SessionRecord{}, errors.New("session expired")
	}
	return rec, nil
}

// ExtendSession moves the expiry of a live session forward. The WHERE clause
// keeps an expired row untouched, so a session that lapsed between lookup and
// renewal can never be revived. It reports whether a row was updated.
func (s *Store) ExtendSession(ctx context.Context, id string, expires time.Time) (bool, error) {
	res, err := s.DB.ExecContext(ctx,
		`UPDATE sessions SET expires_at = ? WHERE id = ? AND expires_at > ?`,
		FormatTime(expires), id, Now())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func (s *Store) DeleteSession(ctx context.Context, id string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, id)
	return err
}

// DeleteExpiredSessions is called at startup and periodically.
func (s *Store) DeleteExpiredSessions(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ?`, Now())
	return err
}
