package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

type Job struct {
	ID          string `json:"id"`
	OwnerID     string `json:"-"`
	Kind        string `json:"kind"`
	Payload     string `json:"-"`
	Status      string `json:"status"`
	Attempts    int    `json:"attempts"`
	MaxAttempts int    `json:"max_attempts"`
	RunAfter    string `json:"run_after"`
	LeaseUntil  string `json:"lease_until,omitempty"`
	LastError   string `json:"last_error,omitempty"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

// EnqueueJob is idempotent when dedupeKey is set: a retried request returns
// the existing job instead of creating a second one.
func (s *Store) EnqueueJob(ctx context.Context, ownerID, kind, dedupeKey string, payload any) (Job, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return Job{}, err
	}
	now := Now()
	id := NewID("job_")
	_, err = s.DB.ExecContext(ctx, `
		INSERT INTO jobs (id, owner_id, kind, dedupe_key, payload, status, attempts, max_attempts, run_after, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, 'pending', 0, 3, ?, ?, ?)
		ON CONFLICT (dedupe_key) WHERE dedupe_key <> '' DO NOTHING`,
		id, ownerID, kind, dedupeKey, string(raw), now, now, now)
	if err != nil {
		return Job{}, err
	}
	if dedupeKey != "" {
		return s.jobByDedupe(ctx, ownerID, dedupeKey)
	}
	return s.Job(ctx, ownerID, id)
}

// RequeueJob restarts a finished job with the same dedupe key (for example a
// failed link import) and returns the running one otherwise, so a retry never
// stacks two jobs for the same work.
func (s *Store) RequeueJob(ctx context.Context, ownerID, kind, dedupeKey string, payload any) (Job, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return Job{}, err
	}
	now := Now()
	_, err = s.DB.ExecContext(ctx, `
		INSERT INTO jobs (id, owner_id, kind, dedupe_key, payload, status, attempts, max_attempts, run_after, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, 'pending', 0, 3, ?, ?, ?)
		ON CONFLICT (dedupe_key) WHERE dedupe_key <> '' DO UPDATE SET
			status = 'pending', attempts = 0, run_after = excluded.run_after,
			lease_until = NULL, last_error = '', payload = excluded.payload,
			updated_at = excluded.updated_at
		WHERE jobs.status IN ('done', 'failed')`,
		NewID("job_"), ownerID, kind, dedupeKey, string(raw), now, now, now)
	if err != nil {
		return Job{}, err
	}
	return s.jobByDedupe(ctx, ownerID, dedupeKey)
}

func (s *Store) jobByDedupe(ctx context.Context, ownerID, key string) (Job, error) {
	return scanJob(s.DB.QueryRowContext(ctx, `
		SELECT id, owner_id, kind, payload, status, attempts, max_attempts, run_after,
		       COALESCE(lease_until, ''), last_error, created_at, updated_at
		FROM jobs WHERE dedupe_key = ? AND owner_id = ?`, key, ownerID))
}

// OpenJobByDedupe returns the pending or running job for a dedupe key. A
// caller uses it to answer a repeated request without starting new work.
func (s *Store) OpenJobByDedupe(ctx context.Context, ownerID, key string) (Job, error) {
	return scanJob(s.DB.QueryRowContext(ctx, `
		SELECT id, owner_id, kind, payload, status, attempts, max_attempts, run_after,
		       COALESCE(lease_until, ''), last_error, created_at, updated_at
		FROM jobs WHERE dedupe_key = ? AND owner_id = ? AND status IN ('pending', 'running')`, key, ownerID))
}

// CountOpenJobs counts the pending or running jobs of one kind for an owner.
func (s *Store) CountOpenJobs(ctx context.Context, ownerID, kind string) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM jobs
		WHERE owner_id = ? AND kind = ? AND status IN ('pending', 'running')`, ownerID, kind).Scan(&n)
	return n, err
}

// CountJobsSince counts the jobs of one kind an owner created since a point
// in time and returns the oldest creation time among them (zero if none), so
// the caller can answer with a useful retry hint.
func (s *Store) CountJobsSince(ctx context.Context, ownerID, kind string, since time.Time) (int, time.Time, error) {
	var n int
	var oldest sql.NullString
	if err := s.DB.QueryRowContext(ctx, `
		SELECT COUNT(*), MIN(created_at) FROM jobs
		WHERE owner_id = ? AND kind = ? AND created_at >= ?`,
		ownerID, kind, FormatTime(since)).Scan(&n, &oldest); err != nil {
		return 0, time.Time{}, err
	}
	if !oldest.Valid {
		return n, time.Time{}, nil
	}
	created, err := time.Parse(TimeFormat, oldest.String)
	if err != nil {
		return 0, time.Time{}, err
	}
	return n, created, nil
}

func (s *Store) Job(ctx context.Context, ownerID, id string) (Job, error) {
	return scanJob(s.DB.QueryRowContext(ctx, `
		SELECT id, owner_id, kind, payload, status, attempts, max_attempts, run_after,
		       COALESCE(lease_until, ''), last_error, created_at, updated_at
		FROM jobs WHERE id = ? AND owner_id = ?`, id, ownerID))
}

func scanJob(row scanner) (Job, error) {
	var j Job
	err := row.Scan(&j.ID, &j.OwnerID, &j.Kind, &j.Payload, &j.Status, &j.Attempts, &j.MaxAttempts,
		&j.RunAfter, &j.LeaseUntil, &j.LastError, &j.CreatedAt, &j.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	return j, err
}

// ClaimJob leases the next ready job. A job whose lease expired (the process
// died) is claimed again, which is what makes the worker crash-safe.
func (s *Store) ClaimJob(ctx context.Context, lease time.Duration) (Job, error) {
	now := time.Now().UTC()
	leaseUntil := now.Add(lease)
	// A job whose process died repeatedly ends as failed instead of being
	// reclaimed forever.
	if _, err := s.DB.ExecContext(ctx, `
		UPDATE jobs SET status = 'failed', last_error = 'lease expired after max attempts', updated_at = ?
		WHERE status = 'running' AND lease_until < ? AND attempts >= max_attempts`,
		Now(), Now()); err != nil {
		return Job{}, err
	}
	row := s.DB.QueryRowContext(ctx, `
		UPDATE jobs
		SET status = 'running', attempts = attempts + 1, lease_until = ?, updated_at = ?
		WHERE id = (
			SELECT id FROM jobs
			WHERE (status = 'pending' AND run_after <= ?)
			   OR (status = 'running' AND lease_until < ? AND attempts < max_attempts)
			ORDER BY run_after LIMIT 1
		)
		RETURNING id, owner_id, kind, payload, status, attempts, max_attempts, run_after,
		          COALESCE(lease_until, ''), last_error, created_at, updated_at`,
		leaseUntil.Format(TimeFormat), Now(), Now(), Now())
	j, err := scanJob(row)
	if errors.Is(err, ErrNotFound) {
		return Job{}, ErrNotFound
	}
	return j, err
}

func (s *Store) CompleteJob(ctx context.Context, id string) error {
	_, err := s.DB.ExecContext(ctx, `
		UPDATE jobs SET status = 'done', lease_until = NULL, updated_at = ? WHERE id = ?`, Now(), id)
	return err
}

// FailJob retries with exponential backoff until max_attempts, then marks the
// job failed with the last error kept for the user.
func (s *Store) FailJob(ctx context.Context, id, message string) error {
	var attempts, max int
	if err := s.DB.QueryRowContext(ctx, `SELECT attempts, max_attempts FROM jobs WHERE id = ?`, id).Scan(&attempts, &max); err != nil {
		return err
	}
	if len(message) > 2000 {
		message = message[:2000]
	}
	if attempts >= max {
		_, err := s.DB.ExecContext(ctx, `
			UPDATE jobs SET status = 'failed', lease_until = NULL, last_error = ?, updated_at = ? WHERE id = ?`,
			message, Now(), id)
		return err
	}
	backoff := time.Duration(1<<uint(attempts)) * 30 * time.Second
	_, err := s.DB.ExecContext(ctx, `
		UPDATE jobs SET status = 'pending', lease_until = NULL, last_error = ?, run_after = ?, updated_at = ? WHERE id = ?`,
		message, FormatTime(time.Now().Add(backoff)), Now(), id)
	return err
}

func (s *Store) SaveAIResult(ctx context.Context, ideaID string, revision int, kind, content string) error {
	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO ai_results (id, idea_id, revision, kind, content, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`, NewID("ai_"), ideaID, revision, kind, content, Now())
	return err
}

// SaveAIResultOnce keeps job-produced results idempotent: a retried job
// replaces its earlier result for the same revision and kind instead of
// stacking duplicates.
func (s *Store) SaveAIResultOnce(ctx context.Context, ideaID string, revision int, kind, content string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM ai_results WHERE idea_id = ? AND revision = ? AND kind = ?`, ideaID, revision, kind); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO ai_results (id, idea_id, revision, kind, content, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`, NewID("ai_"), ideaID, revision, kind, content, Now()); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) AIResults(ctx context.Context, ownerID, ideaID string) ([]map[string]any, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT r.id, r.revision, r.kind, r.content, r.created_at
		FROM ai_results r JOIN ideas i ON i.id = r.idea_id
		WHERE r.idea_id = ? AND i.owner_id = ? ORDER BY r.created_at DESC`, ideaID, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, kind, content, created string
		var revision int
		if err := rows.Scan(&id, &revision, &kind, &content, &created); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"id": id, "revision": revision, "kind": kind, "content": content, "created_at": created})
	}
	return out, rows.Err()
}

func (s *Store) IdeaRevision(ctx context.Context, ideaID string) (int, error) {
	var rev int
	err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision), 0) FROM idea_revisions WHERE idea_id = ?`, ideaID).Scan(&rev)
	return rev, err
}
