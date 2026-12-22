package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/mattn/go-sqlite3"
	"github.com/reisinger-pictures/ideas/backend/internal/redact"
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

// jobIdeaID is the idea a payload belongs to. Jobs without an idea (a
// transcription keyed by asset, or an internal kind) leave the column NULL.
func jobIdeaID(raw []byte) string {
	var p struct {
		IdeaID string `json:"idea_id"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return ""
	}
	return p.IdeaID
}

// checkJobIdea keeps a job from being bound to an idea the owner cannot see.
// The foreign key alone only proves that the idea exists, not that it belongs
// to the job's owner.
func (s *Store) checkJobIdea(ctx context.Context, ownerID, ideaID string) error {
	if ideaID == "" {
		return nil
	}
	var n int
	if err := s.DB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM ideas WHERE id = ? AND owner_id = ?`, ideaID, ownerID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("job idea %s: %w", ideaID, ErrNotFound)
	}
	return nil
}

// jobIdeaError turns a foreign key failure of the idea binding into a clean
// not-found: the idea was deleted between the ownership check and the insert.
func jobIdeaError(err error, ideaID string) error {
	if ideaID == "" {
		return err
	}
	var se sqlite3.Error
	if errors.As(err, &se) && se.ExtendedCode == sqlite3.ErrConstraintForeignKey {
		return fmt.Errorf("job idea %s: %w: %w", ideaID, ErrNotFound, err)
	}
	return err
}

// The two quota predicates are the single definition of what a quota counts.
// The atomic insert below and the count helpers use them, so enforcement and
// the retry hint can never drift apart.
const (
	openJobsWhere   = `owner_id = ? AND kind = ? AND status IN ('pending', 'running')`
	windowJobsWhere = `owner_id = ? AND kind = ? AND created_at >= ?`
)

// EnqueueJob is idempotent per owner when dedupeKey is set: a retried request
// returns the existing job of that owner instead of creating a second one.
// A payload with an idea_id binds the job to that idea: the row is deleted
// with the idea and can never point at one that does not exist.
func (s *Store) EnqueueJob(ctx context.Context, ownerID, kind, dedupeKey string, payload any) (Job, error) {
	return s.EnqueueJobWithinQuota(ctx, ownerID, kind, dedupeKey, payload, Quota{})
}

// Quota bounds the jobs of one kind an owner may start: MaxOpen limits how
// many may be pending or running at the same time, MaxPerHour how many may be
// created within Window. A value <= 0 disables that bound.
type Quota struct {
	MaxOpen    int
	MaxPerHour int
	Window     time.Duration
}

// ErrQuotaExceeded is the class of a refused enqueue.
var ErrQuotaExceeded = errors.New("job quota exceeded")

// QuotaError reports a refused enqueue. RetryAfter is the hint for the client.
type QuotaError struct {
	RetryAfter time.Duration
}

func (e *QuotaError) Error() string { return ErrQuotaExceeded.Error() }

func (e *QuotaError) Unwrap() error { return ErrQuotaExceeded }

// EnqueueJobWithinQuota is EnqueueJob with an atomic quota check: the counts
// and the insert are one SQLite statement, so two parallel requests of the
// same account cannot both pass the last free slot. A dedupe hit still
// returns the existing job instead of a quota error.
func (s *Store) EnqueueJobWithinQuota(ctx context.Context, ownerID, kind, dedupeKey string, payload any, q Quota) (Job, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return Job{}, err
	}
	ideaID := jobIdeaID(raw)
	if err := s.checkJobIdea(ctx, ownerID, ideaID); err != nil {
		return Job{}, err
	}
	now := Now()
	id := NewID("job_")
	since := FormatTime(time.Now().Add(-q.Window))
	res, err := s.DB.ExecContext(ctx, `
		INSERT INTO jobs (id, owner_id, idea_id, kind, dedupe_key, payload, status, attempts, max_attempts, run_after, created_at, updated_at)
		SELECT ?, ?, NULLIF(?, ''), ?, ?, ?, 'pending', 0, 3, ?, ?, ?
		WHERE (? <= 0 OR (SELECT COUNT(*) FROM jobs WHERE `+openJobsWhere+`) < ?)
		  AND (? <= 0 OR (SELECT COUNT(*) FROM jobs WHERE `+windowJobsWhere+`) < ?)
		ON CONFLICT (owner_id, dedupe_key) WHERE dedupe_key <> '' DO NOTHING`,
		id, ownerID, ideaID, kind, dedupeKey, string(raw), now, now, now,
		q.MaxOpen, ownerID, kind, q.MaxOpen,
		q.MaxPerHour, ownerID, kind, since, q.MaxPerHour)
	if err != nil {
		return Job{}, jobIdeaError(err, ideaID)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Job{}, err
	}
	if n == 0 {
		// No row was written: either the dedupe key already exists (a
		// finished job) or a quota is full. The existing job wins, exactly
		// like the plain EnqueueJob.
		if dedupeKey != "" {
			if job, err := s.jobByDedupe(ctx, ownerID, dedupeKey); err == nil {
				return job, nil
			} else if !errors.Is(err, ErrNotFound) {
				return Job{}, err
			}
		}
		return Job{}, s.quotaError(ctx, ownerID, kind, q)
	}
	if dedupeKey != "" {
		return s.jobByDedupe(ctx, ownerID, dedupeKey)
	}
	return s.Job(ctx, ownerID, id)
}

// quotaError builds the retry hint for a refused enqueue from the current
// counts. They may already have moved back below the limit (a job finished in
// between); then a short retry is an honest answer.
func (s *Store) quotaError(ctx context.Context, ownerID, kind string, q Quota) error {
	if q.MaxOpen > 0 {
		open, err := s.CountOpenJobs(ctx, ownerID, kind)
		if err != nil {
			return err
		}
		if open >= q.MaxOpen {
			return &QuotaError{RetryAfter: time.Minute}
		}
	}
	if q.MaxPerHour > 0 {
		count, oldest, err := s.CountJobsSince(ctx, ownerID, kind, time.Now().Add(-q.Window))
		if err != nil {
			return err
		}
		if count >= q.MaxPerHour {
			retry := q.Window - time.Since(oldest)
			if retry < time.Second {
				retry = time.Second
			}
			return &QuotaError{RetryAfter: retry}
		}
	}
	return &QuotaError{RetryAfter: time.Second}
}

// RequeueJob restarts a finished job with the same dedupe key (for example a
// failed link import) and returns the running one otherwise, so a retry never
// stacks two jobs for the same work. The key is owner-scoped: the upsert only
// ever updates the caller's own job, never one of another account.
func (s *Store) RequeueJob(ctx context.Context, ownerID, kind, dedupeKey string, payload any) (Job, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return Job{}, err
	}
	ideaID := jobIdeaID(raw)
	if err := s.checkJobIdea(ctx, ownerID, ideaID); err != nil {
		return Job{}, err
	}
	now := Now()
	_, err = s.DB.ExecContext(ctx, `
		INSERT INTO jobs (id, owner_id, idea_id, kind, dedupe_key, payload, status, attempts, max_attempts, run_after, created_at, updated_at)
		VALUES (?, ?, NULLIF(?, ''), ?, ?, ?, 'pending', 0, 3, ?, ?, ?)
		ON CONFLICT (owner_id, dedupe_key) WHERE dedupe_key <> '' DO UPDATE SET
			status = 'pending', attempts = 0, run_after = excluded.run_after,
			lease_until = NULL, last_error = '', payload = excluded.payload,
			idea_id = excluded.idea_id, updated_at = excluded.updated_at
		WHERE jobs.status IN ('done', 'failed')`,
		NewID("job_"), ownerID, ideaID, kind, dedupeKey, string(raw), now, now, now)
	if err != nil {
		return Job{}, jobIdeaError(err, ideaID)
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
	err := s.DB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM jobs WHERE `+openJobsWhere, ownerID, kind).Scan(&n)
	return n, err
}

// CountJobsSince counts the jobs of one kind an owner created since a point
// in time and returns the oldest creation time among them (zero if none), so
// the caller can answer with a useful retry hint.
func (s *Store) CountJobsSince(ctx context.Context, ownerID, kind string, since time.Time) (int, time.Time, error) {
	var n int
	var oldest sql.NullString
	if err := s.DB.QueryRowContext(ctx,
		`SELECT COUNT(*), MIN(created_at) FROM jobs WHERE `+windowJobsWhere,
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

// DeleteFinishedJobs removes done and failed jobs that were last updated
// before the cutoff. Pending and running jobs are never touched: an open
// attempt keeps its row and its lease.
func (s *Store) DeleteFinishedJobs(ctx context.Context, before time.Time) (int64, error) {
	res, err := s.DB.ExecContext(ctx, `
		DELETE FROM jobs WHERE status IN ('done', 'failed') AND updated_at < ?`, FormatTime(before))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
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

// ClaimJob leases the next ready job without a per-owner limit.
func (s *Store) ClaimJob(ctx context.Context, lease time.Duration) (Job, error) {
	return s.ClaimJobFair(ctx, lease, 0)
}

// ClaimJobFair leases the next ready job, running at most perOwner jobs per
// owner at the same time. perOwner 0 means no limit at the store level; the
// worker and the configuration always pass a limit of at least 1. Among the
// eligible jobs the oldest wins, but an owner that already runs perOwner jobs
// is skipped: one account cannot monopolize the queue and a long job of one
// owner does not starve the others.
//
// A job whose lease expired (the process died) is claimed again, which is
// what makes the worker crash-safe.
func (s *Store) ClaimJobFair(ctx context.Context, lease time.Duration, perOwner int) (Job, error) {
	now := Now()
	leaseUntil := FormatTime(time.Now().Add(lease))
	// A job whose process died repeatedly ends as failed instead of being
	// reclaimed forever.
	if _, err := s.DB.ExecContext(ctx, `
		UPDATE jobs SET status = 'failed', last_error = 'lease expired after max attempts', updated_at = ?
		WHERE status = 'running' AND lease_until < ? AND attempts >= max_attempts`,
		now, now); err != nil {
		return Job{}, err
	}
	row := s.DB.QueryRowContext(ctx, `
		UPDATE jobs
		SET status = 'running', attempts = attempts + 1, lease_until = ?, updated_at = ?
		WHERE id = (
			SELECT j.id FROM jobs j
			WHERE ((j.status = 'pending' AND j.run_after <= ?)
			    OR (j.status = 'running' AND j.lease_until < ? AND j.attempts < j.max_attempts))
			  AND (? <= 0 OR (
			      SELECT COUNT(*) FROM jobs r
			      WHERE r.owner_id = j.owner_id AND r.status = 'running' AND r.lease_until >= ?
			  ) < ?)
			ORDER BY j.run_after, j.created_at, j.id
			LIMIT 1
		)
		RETURNING id, owner_id, kind, payload, status, attempts, max_attempts, run_after,
		          COALESCE(lease_until, ''), last_error, created_at, updated_at`,
		leaseUntil, now, now, now, perOwner, now, perOwner)
	j, err := scanJob(row)
	if errors.Is(err, ErrNotFound) {
		return Job{}, ErrNotFound
	}
	return j, err
}

// ErrLeaseLost means the attempt no longer holds its lease: another slot
// reclaimed the job. Its renewal and its result must be dropped.
var ErrLeaseLost = errors.New("job lease lost")

// RenewJobLease extends the lease of the attempt identified by the fencing
// token attempts. A long job (a ten minute transcription) stays owned by its
// slot instead of being reclaimed when the lease expires.
func (s *Store) RenewJobLease(ctx context.Context, id string, attempts int, lease time.Duration) error {
	return s.fencedJob(ctx, `
		UPDATE jobs SET lease_until = ?, updated_at = ?
		WHERE id = ? AND attempts = ? AND status = 'running'`,
		FormatTime(time.Now().Add(lease)), Now(), id, attempts)
}

// CompleteJob marks the fenced attempt done.
func (s *Store) CompleteJob(ctx context.Context, id string, attempts int) error {
	return s.fencedJob(ctx, `
		UPDATE jobs SET status = 'done', lease_until = NULL, updated_at = ?
		WHERE id = ? AND attempts = ? AND status = 'running'`, Now(), id, attempts)
}

// ReleaseJob puts a claimed job back without consuming an attempt and without
// touching last_error: it is used when a circuit is open and the provider was
// never asked. runAfter delays the next claim until the circuit may probe
// again.
func (s *Store) ReleaseJob(ctx context.Context, id string, attempts int, runAfter time.Time) error {
	return s.fencedJob(ctx, `
		UPDATE jobs SET status = 'pending', attempts = attempts - 1, lease_until = NULL,
			run_after = ?, updated_at = ?
		WHERE id = ? AND attempts = ? AND status = 'running'`,
		FormatTime(runAfter), Now(), id, attempts)
}

// fencedJob runs an update that is only valid for the current attempt and
// reports a lost lease when it no longer matched.
func (s *Store) fencedJob(ctx context.Context, query string, args ...any) error {
	res, err := s.DB.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrLeaseLost
	}
	return nil
}

// FailJob retries with exponential backoff until max_attempts, then marks the
// job failed with the last error kept for the user. A permanent error skips
// the remaining attempts. The message is redacted
// here as well as in the worker: last_error is owner-visible, so no caller may
// store a URL with credentials. The update is fenced: a stale attempt cannot
// overwrite the state of a newer one.
func (s *Store) FailJob(ctx context.Context, id string, attempts int, message string, permanent bool) error {
	var max int
	err := s.DB.QueryRowContext(ctx, `SELECT max_attempts FROM jobs WHERE id = ?`, id).Scan(&max)
	if errors.Is(err, sql.ErrNoRows) {
		// The job was deleted with its idea while the attempt ran: the
		// attempt is stale, not an infrastructure error.
		return ErrLeaseLost
	}
	if err != nil {
		return err
	}
	message = redact.String(message)
	if len(message) > 2000 {
		message = message[:2000]
	}
	if permanent || attempts >= max {
		return s.fencedJob(ctx, `
			UPDATE jobs SET status = 'failed', lease_until = NULL, last_error = ?, updated_at = ?
			WHERE id = ? AND attempts = ? AND status = 'running'`,
			message, Now(), id, attempts)
	}
	backoff := time.Duration(1<<uint(attempts)) * 30 * time.Second
	return s.fencedJob(ctx, `
		UPDATE jobs SET status = 'pending', lease_until = NULL, last_error = ?, run_after = ?, updated_at = ?
		WHERE id = ? AND attempts = ? AND status = 'running'`,
		message, FormatTime(time.Now().Add(backoff)), Now(), id, attempts)
}

// SaveAIResultOnce keeps job-produced results idempotent: a retried job
// updates its earlier result for the same revision and kind instead of
// stacking duplicates. The unique index on (idea_id, revision, kind) makes
// parallel writes end in exactly one row; the row id stays stable and only
// the content and its timestamp move to the latest write.
//
// The write is owner-scoped: the idea row must belong to ownerID. A foreign
// idea selects no row, so the call answers ErrNotFound instead of writing.
func (s *Store) SaveAIResultOnce(ctx context.Context, ownerID, ideaID string, revision int, kind, content string) error {
	res, err := s.DB.ExecContext(ctx, `
		INSERT INTO ai_results (id, idea_id, revision, kind, content, created_at)
		SELECT ?, i.id, ?, ?, ?, ? FROM ideas i WHERE i.id = ? AND i.owner_id = ?
		ON CONFLICT (idea_id, revision, kind) DO UPDATE SET
			content = excluded.content,
			created_at = excluded.created_at`,
		NewID("ai_"), revision, kind, content, Now(), ideaID, ownerID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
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

// IdeaRevision returns the current revision of an idea of ownerID. The owner
// filter keeps a foreign idea out of reach: it answers ErrNotFound, exactly
// like reading the idea itself.
func (s *Store) IdeaRevision(ctx context.Context, ownerID, ideaID string) (int, error) {
	var rev int
	err := s.DB.QueryRowContext(ctx, `
		SELECT COALESCE((SELECT MAX(r.revision) FROM idea_revisions r WHERE r.idea_id = i.id), 0)
		FROM ideas i WHERE i.id = ? AND i.owner_id = ?`, ideaID, ownerID).Scan(&rev)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return rev, err
}
