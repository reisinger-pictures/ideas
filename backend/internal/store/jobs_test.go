package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mattn/go-sqlite3"
)

// dedupeMigration is the migration that scopes the job dedupe key to its
// owner. The upgrade tests build a database as it looked before it.
const dedupeMigration = "0009_jobs_dedupe_owner.sql"

// resultMigration is the migration that makes a job result unique per idea,
// revision and kind. The upgrade test builds a database as it looked before it.
const resultMigration = "0010_ai_results_unique.sql"

// ideaBindingMigration adds the idea foreign key to jobs by rebuilding the
// table.
const ideaBindingMigration = "0011_jobs_idea_binding.sql"

// legacyStore creates a data directory with a database that has every
// migration before `before` applied and recorded, then runs seed on it. A
// version row for the UI branch's 0008 is recorded too when that migration is
// not part of this tree, so the upgrade also covers a database that already
// carries that history.
func legacyStore(t *testing.T, before string, seed func(*sql.DB)) string {
	t.Helper()
	dir := t.TempDir()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(dir, "ideas.db"))
	if err != nil {
		t.Fatalf("open legacy database: %v", err)
	}
	defer db.Close()
	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		t.Fatalf("read migrations: %v", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || entry.Name() >= before {
			continue
		}
		body, err := migrationsFS.ReadFile("migrations/" + entry.Name())
		if err != nil {
			t.Fatalf("read migration %s: %v", entry.Name(), err)
		}
		if _, err := db.Exec(string(body)); err != nil {
			t.Fatalf("apply legacy migration %s: %v", entry.Name(), err)
		}
		if _, err := db.Exec(`INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`,
			entry.Name(), Now()); err != nil {
			t.Fatalf("record migration %s: %v", entry.Name(), err)
		}
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO schema_migrations (version, applied_at)
		VALUES ('0008_layouts.sql', ?)`, Now()); err != nil {
		t.Fatalf("record 0008 history: %v", err)
	}
	seed(db)
	return dir
}

func seedUser(t *testing.T, db *sql.DB, id string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO users (id, issuer, subject, email, display_name, created_at)
		VALUES (?, 'test', ?, ?, ?, ?)`, id, id, id+"@example.test", id, Now()); err != nil {
		t.Fatalf("seed user %s: %v", id, err)
	}
}

func seedJob(t *testing.T, db *sql.DB, id, owner, key, status, payload, created string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO jobs
		(id, owner_id, kind, dedupe_key, payload, status, attempts, max_attempts, run_after, created_at, updated_at)
		VALUES (?, ?, 'link-import', ?, ?, ?, 0, 3, ?, ?, ?)`,
		id, owner, key, payload, status, created, created, created); err != nil {
		t.Fatalf("seed job %s: %v", id, err)
	}
}

func seedIdea(t *testing.T, db *sql.DB, id, owner string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO ideas
		(id, owner_id, title, body, status, favorite, archived, client_id, created_at, updated_at)
		VALUES (?, ?, '', '', 'inbox', 0, 0, '', ?, ?)`, id, owner, Now(), Now()); err != nil {
		t.Fatalf("seed idea %s: %v", id, err)
	}
}

// jobIndexes lists the index names of the jobs table.
func jobIndexes(t *testing.T, st *Store) map[string]bool {
	t.Helper()
	rows, err := st.DB.Query(`SELECT name FROM pragma_index_list('jobs')`)
	if err != nil {
		t.Fatalf("index list: %v", err)
	}
	defer rows.Close()
	indexes := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan index: %v", err)
		}
		indexes[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("index list: %v", err)
	}
	return indexes
}

// An existing database keeps its jobs when 0009 replaces the global dedupe
// index, and the same key then serves two owners.
func TestDedupeMigrationKeepsJobsAndAllowsPerOwnerKeys(t *testing.T) {
	ctx := context.Background()
	dir := legacyStore(t, dedupeMigration, func(db *sql.DB) {
		seedUser(t, db, "user_a")
		seedUser(t, db, "user_b")
		seedJob(t, db, "job_a_done", "user_a", "legacy-a", "done", `{"n":"a"}`, Now())
		seedJob(t, db, "job_b_pending", "user_b", "legacy-b", "pending", `{"n":"b"}`, Now())
	})

	st, err := Open(dir)
	if err != nil {
		t.Fatalf("upgrade store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	var applied int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, dedupeMigration).Scan(&applied); err != nil {
		t.Fatalf("migration history: %v", err)
	}
	if applied != 1 {
		t.Fatalf("%s applied %d times, want 1", dedupeMigration, applied)
	}
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = '0008_layouts.sql'`).Scan(&applied); err != nil {
		t.Fatalf("0008 history: %v", err)
	}
	if applied != 1 {
		t.Fatalf("0008 history was lost")
	}

	// The global index is replaced by the owner-scoped one.
	indexes := jobIndexes(t, st)
	if indexes["jobs_dedupe"] {
		t.Fatalf("global dedupe index survived: %v", indexes)
	}
	if !indexes["jobs_owner_dedupe"] {
		t.Fatalf("owner dedupe index missing: %v", indexes)
	}

	// Legacy jobs survived untouched.
	legacy, err := st.Job(ctx, "user_a", "job_a_done")
	if err != nil || legacy.Status != "done" || legacy.Payload != `{"n":"a"}` {
		t.Fatalf("legacy job = %+v err=%v", legacy, err)
	}

	// The same dedupe key now creates one job per owner.
	first, err := st.EnqueueJob(ctx, "user_a", "link-import", "shared-key", map[string]string{"owner": "a"})
	if err != nil {
		t.Fatalf("enqueue a: %v", err)
	}
	second, err := st.EnqueueJob(ctx, "user_b", "link-import", "shared-key", map[string]string{"owner": "b"})
	if err != nil {
		t.Fatalf("enqueue b after the upgrade: %v", err)
	}
	if first.ID == second.ID || second.OwnerID != "user_b" {
		t.Fatalf("shared key produced %+v and %+v, want two owner-scoped jobs", first, second)
	}
}

// A database that lost the old index could carry two jobs of one owner with
// the same key. The migration must not fail on them and must not drop a job.
func TestDedupeMigrationDetachesOwnerDuplicates(t *testing.T) {
	dir := legacyStore(t, dedupeMigration, func(db *sql.DB) {
		seedUser(t, db, "user_a")
		seedUser(t, db, "user_b")
		if _, err := db.Exec(`DROP INDEX jobs_dedupe`); err != nil {
			t.Fatalf("drop legacy index: %v", err)
		}
		seedJob(t, db, "job_old_done", "user_a", "dup", "done", `{}`, "2026-01-01T00:00:00.000000000Z")
		seedJob(t, db, "job_new_pending", "user_a", "dup", "pending", `{}`, "2026-02-01T00:00:00.000000000Z")
		seedJob(t, db, "job_b_pending", "user_b", "dup", "pending", `{}`, "2026-01-15T00:00:00.000000000Z")
	})

	st, err := Open(dir)
	if err != nil {
		t.Fatalf("upgrade with duplicates: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	var total int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM jobs`).Scan(&total); err != nil {
		t.Fatalf("count jobs: %v", err)
	}
	if total != 3 {
		t.Fatalf("jobs after the migration = %d, want 3 (none dropped)", total)
	}
	// One job per owner keeps the key: the open, newer one for A and B's only
	// job. The old finished duplicate is detached instead of deleted.
	var keyed int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM jobs WHERE dedupe_key = 'dup'`).Scan(&keyed); err != nil {
		t.Fatalf("count keyed jobs: %v", err)
	}
	if keyed != 2 {
		t.Fatalf("jobs with the key after the migration = %d, want 2", keyed)
	}
	var kept string
	if err := st.DB.QueryRow(`SELECT id FROM jobs WHERE owner_id = 'user_a' AND dedupe_key = 'dup'`).Scan(&kept); err != nil {
		t.Fatalf("kept job: %v", err)
	}
	if kept != "job_new_pending" {
		t.Fatalf("kept %s, want the open job job_new_pending", kept)
	}
	var detached string
	if err := st.DB.QueryRow(`SELECT dedupe_key FROM jobs WHERE id = 'job_old_done'`).Scan(&detached); err != nil {
		t.Fatalf("detached job: %v", err)
	}
	if detached != "" {
		t.Fatalf("old duplicate kept the key %q", detached)
	}
}

// The dedupe key is scoped to one account: the same key at two owners creates
// two jobs with their own payloads.
func TestJobDedupeIsScopedPerOwner(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	a := testUser(t, st, "dedupe-a@example.test")
	b := testUser(t, st, "dedupe-b@example.test")

	first, err := st.EnqueueJob(ctx, a.ID, "link-import", "shared-key", map[string]string{"owner": "a"})
	if err != nil {
		t.Fatalf("enqueue a: %v", err)
	}
	second, err := st.EnqueueJob(ctx, b.ID, "link-import", "shared-key", map[string]string{"owner": "b"})
	if err != nil {
		t.Fatalf("second owner collided: %v", err)
	}
	if first.ID == second.ID {
		t.Fatalf("shared key returned one job for both owners")
	}
	if first.OwnerID != a.ID || second.OwnerID != b.ID {
		t.Fatalf("owners = %q and %q, want %q and %q", first.OwnerID, second.OwnerID, a.ID, b.ID)
	}
	if first.Payload != `{"owner":"a"}` || second.Payload != `{"owner":"b"}` {
		t.Fatalf("payloads = %q and %q, want one per owner", first.Payload, second.Payload)
	}

	// A repeat for the same owner stays idempotent.
	again, err := st.EnqueueJob(ctx, a.ID, "link-import", "shared-key", map[string]string{"owner": "ignored"})
	if err != nil || again.ID != first.ID {
		t.Fatalf("repeat = %+v err=%v, want job %s", again, err, first.ID)
	}
}

// The quota check and the insert are one SQLite statement: parallel requests
// with a single free slot produce exactly one job, never two.
func TestEnqueueJobWithinQuotaIsAtomic(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	u := testUser(t, st, "quota@example.test")
	quota := Quota{MaxOpen: 1, Window: time.Hour}

	const requests = 8
	var wg sync.WaitGroup
	var accepted, refused int32
	for i := 0; i < requests; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := st.EnqueueJobWithinQuota(ctx, u.ID, "ai-variant",
				fmt.Sprintf("quota-%d", i), map[string]string{}, quota)
			var full *QuotaError
			switch {
			case err == nil:
				atomic.AddInt32(&accepted, 1)
			case errors.As(err, &full):
				atomic.AddInt32(&refused, 1)
			default:
				t.Errorf("enqueue %d: %v", i, err)
			}
		}(i)
	}
	wg.Wait()
	if accepted != 1 || refused != requests-1 {
		t.Fatalf("accepted/refused = %d/%d, want 1/%d", accepted, refused, requests-1)
	}
}

func TestEnqueueJobWithinQuotaCountsTheWindow(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	u := testUser(t, st, "window@example.test")
	quota := Quota{MaxPerHour: 2, Window: time.Hour}

	first, err := st.EnqueueJobWithinQuota(ctx, u.ID, "ai-variant", "window-1", map[string]string{}, quota)
	if err != nil {
		t.Fatalf("first: %v", err)
	}
	if _, err := st.EnqueueJobWithinQuota(ctx, u.ID, "ai-variant", "window-2", map[string]string{}, quota); err != nil {
		t.Fatalf("second: %v", err)
	}
	_, err = st.EnqueueJobWithinQuota(ctx, u.ID, "ai-variant", "window-3", map[string]string{}, quota)
	var full *QuotaError
	if !errors.As(err, &full) {
		t.Fatalf("third = %v, want a QuotaError", err)
	}
	if full.RetryAfter <= 0 || full.RetryAfter > time.Hour {
		t.Fatalf("RetryAfter = %v, want a hint within the window", full.RetryAfter)
	}

	// A dedupe hit returns the existing job even at the quota; it starts no work.
	again, err := st.EnqueueJobWithinQuota(ctx, u.ID, "ai-variant", "window-1", map[string]string{}, quota)
	if err != nil || again.ID != first.ID {
		t.Fatalf("dedupe at the quota = %+v err=%v, want job %s", again, err, first.ID)
	}

	// Aging the oldest job past the window frees one slot.
	if _, err := st.DB.Exec(`UPDATE jobs SET created_at = ? WHERE id = ?`,
		FormatTime(time.Now().Add(-2*time.Hour)), first.ID); err != nil {
		t.Fatalf("age job: %v", err)
	}
	if _, err := st.EnqueueJobWithinQuota(ctx, u.ID, "ai-variant", "window-3", map[string]string{}, quota); err != nil {
		t.Fatalf("after the window: %v", err)
	}
}

// FailJob is the boundary to jobs.last_error, which the owner can read. Even a
// caller that passes a raw URL cannot store its userinfo or query token.
func TestPermanentFailJobEndsTheRetries(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	u := testUser(t, st, "permanent@example.test")
	job, err := st.EnqueueJob(ctx, u.ID, "link-import", "", map[string]string{})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	claimed, err := st.ClaimJob(ctx, time.Minute)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	// A permanent error fails the job on its first attempt, without backoff.
	if err := st.FailJob(ctx, claimed.ID, claimed.Attempts, "target address is not allowed", true); err != nil {
		t.Fatalf("fail job: %v", err)
	}
	got, err := st.Job(ctx, u.ID, job.ID)
	if err != nil {
		t.Fatalf("job: %v", err)
	}
	if got.Status != "failed" {
		t.Fatalf("status = %q, want failed", got.Status)
	}
	if got.LastError != "target address is not allowed" {
		t.Fatalf("last_error = %q", got.LastError)
	}
}

func TestFailJobRedactsCredentials(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	u := testUser(t, st, "failjob@example.test")
	job, err := st.EnqueueJob(ctx, u.ID, "ai-variant", "", map[string]string{})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	claimed, err := st.ClaimJob(ctx, time.Minute)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if err := st.FailJob(ctx, claimed.ID, claimed.Attempts,
		`request https://alice:hunter2@host/x?token=secret failed`, false); err != nil {
		t.Fatalf("fail job: %v", err)
	}
	got, err := st.Job(ctx, u.ID, job.ID)
	if err != nil {
		t.Fatalf("job: %v", err)
	}
	for _, leaked := range []string{"alice", "hunter2", "secret"} {
		if strings.Contains(got.LastError, leaked) {
			t.Fatalf("last_error leaks %q: %q", leaked, got.LastError)
		}
	}
	if !strings.Contains(got.LastError, "https://host") || !strings.Contains(got.LastError, "failed") {
		t.Fatalf("last_error = %q, want the host and the cause kept", got.LastError)
	}
}

// A requeue only ever revives the caller's own job: a foreign job keeps its
// payload and status, and the caller gets a job instead of an error.
func TestRequeueJobOnlyTouchesOwnJob(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	a := testUser(t, st, "requeue-a@example.test")
	b := testUser(t, st, "requeue-b@example.test")

	foreign, err := st.EnqueueJob(ctx, a.ID, "link-import", "shared-key", map[string]string{"owner": "a"})
	if err != nil {
		t.Fatalf("enqueue a: %v", err)
	}
	if _, err := st.DB.Exec(`UPDATE jobs SET status = 'done' WHERE id = ?`, foreign.ID); err != nil {
		t.Fatalf("finish a: %v", err)
	}

	// B never queued this key: the requeue must create B's job instead of
	// reviving A's finished one.
	own, err := st.RequeueJob(ctx, b.ID, "link-import", "shared-key", map[string]string{"owner": "b"})
	if err != nil {
		t.Fatalf("requeue collided with another owner's job: %v", err)
	}
	if own.ID == foreign.ID || own.OwnerID != b.ID || own.Status != "pending" {
		t.Fatalf("requeue = %+v, want a new pending job of %s", own, b.ID)
	}
	untouched, err := st.Job(ctx, a.ID, foreign.ID)
	if err != nil {
		t.Fatalf("read a: %v", err)
	}
	if untouched.Status != "done" || untouched.Payload != `{"owner":"a"}` {
		t.Fatalf("requeue of b changed a: %+v", untouched)
	}

	// A requeue of B's own finished job updates B's row only.
	if _, err := st.DB.Exec(`UPDATE jobs SET status = 'failed' WHERE id = ?`, own.ID); err != nil {
		t.Fatalf("fail b: %v", err)
	}
	requeued, err := st.RequeueJob(ctx, b.ID, "link-import", "shared-key", map[string]string{"owner": "b2"})
	if err != nil {
		t.Fatalf("requeue b: %v", err)
	}
	if requeued.ID != own.ID || requeued.Status != "pending" || requeued.Payload != `{"owner":"b2"}` {
		t.Fatalf("requeue b = %+v, want its own revived job", requeued)
	}
	untouched, err = st.Job(ctx, a.ID, foreign.ID)
	if err != nil {
		t.Fatalf("read a again: %v", err)
	}
	if untouched.Status != "done" || untouched.Payload != `{"owner":"a"}` {
		t.Fatalf("requeue of b changed a: %+v", untouched)
	}
}

// A database with duplicate results keeps exactly the newest row per idea,
// revision and kind when 0010 adds the unique index; every other row stays.
func TestAIResultMigrationKeepsNewestResult(t *testing.T) {
	dir := legacyStore(t, resultMigration, func(db *sql.DB) {
		seedUser(t, db, "user_a")
		if _, err := db.Exec(`INSERT INTO ideas (id, owner_id, created_at, updated_at)
			VALUES ('idea_a', 'user_a', ?, ?)`, Now(), Now()); err != nil {
			t.Fatalf("seed idea: %v", err)
		}
		seedAIResult := func(id string, revision int, kind, content, created string) {
			if _, err := db.Exec(`INSERT INTO ai_results (id, idea_id, revision, kind, content, created_at)
				VALUES (?, 'idea_a', ?, ?, ?, ?)`, id, revision, kind, content, created); err != nil {
				t.Fatalf("seed ai result %s: %v", id, err)
			}
		}
		// Two summaries for revision 1: the newer one wins.
		seedAIResult("ai_old", 1, "summary", "old", "2026-01-01T00:00:00.000000000Z")
		seedAIResult("ai_new", 1, "summary", "new", "2026-02-01T00:00:00.000000000Z")
		// A single transcript is untouched.
		seedAIResult("ai_transcript", 1, "transcript", "one", "2026-01-15T00:00:00.000000000Z")
		// The same kind on another revision is a different result.
		seedAIResult("ai_next_revision", 2, "summary", "next", "2026-01-20T00:00:00.000000000Z")
		// Equal timestamps fall back to the row inserted last.
		seedAIResult("ai_tie_first", 1, "variant", "first", "2026-03-01T00:00:00.000000000Z")
		seedAIResult("ai_tie_last", 1, "variant", "last", "2026-03-01T00:00:00.000000000Z")
	})

	st, err := Open(dir)
	if err != nil {
		t.Fatalf("upgrade store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	var total int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM ai_results`).Scan(&total); err != nil {
		t.Fatalf("count results: %v", err)
	}
	if total != 4 {
		t.Fatalf("ai_results after the migration = %d, want 4 (only duplicates dropped)", total)
	}
	for _, want := range []struct {
		revision      int
		kind, content string
	}{
		{1, "summary", "new"},
		{1, "transcript", "one"},
		{2, "summary", "next"},
		{1, "variant", "last"},
	} {
		var content string
		if err := st.DB.QueryRow(`SELECT content FROM ai_results WHERE idea_id = 'idea_a' AND revision = ? AND kind = ?`,
			want.revision, want.kind).Scan(&content); err != nil {
			t.Fatalf("read %s on revision %d: %v", want.kind, want.revision, err)
		}
		if content != want.content {
			t.Fatalf("%s on revision %d = %q, want %q", want.kind, want.revision, content, want.content)
		}
	}

	// The index rejects a second row for the same key.
	if _, err := st.DB.Exec(`INSERT INTO ai_results (id, idea_id, revision, kind, content, created_at)
		VALUES ('ai_dup', 'idea_a', 1, 'summary', 'dup', ?)`, Now()); err == nil {
		t.Fatal("a duplicate result was accepted, want a unique constraint")
	}
}

// Parallel retries of a job write one result row: the unique index and the
// upsert make SaveAIResultOnce idempotent even when two attempts overlap.
func TestSaveAIResultOnceIsUniqueUnderParallelWrites(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	u := testUser(t, st, "ai-once@example.test")
	idea, err := st.CreateIdea(ctx, u.ID, "Parallel results", "", "")
	if err != nil {
		t.Fatalf("create idea: %v", err)
	}

	const writers = 8
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs <- st.SaveAIResultOnce(ctx, u.ID, idea.ID, 1, "summary", fmt.Sprintf("content-%d", i))
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("parallel save: %v", err)
		}
	}

	count := func() int {
		var n int
		if err := st.DB.QueryRow(`SELECT COUNT(*) FROM ai_results
			WHERE idea_id = ? AND revision = 1 AND kind = 'summary'`, idea.ID).Scan(&n); err != nil {
			t.Fatalf("count results: %v", err)
		}
		return n
	}
	if n := count(); n != 1 {
		t.Fatalf("ai_results rows after parallel writes = %d, want 1", n)
	}

	// A later retry updates the row instead of adding one.
	if err := st.SaveAIResultOnce(ctx, u.ID, idea.ID, 1, "summary", "final"); err != nil {
		t.Fatalf("retry save: %v", err)
	}
	var content string
	if err := st.DB.QueryRow(`SELECT content FROM ai_results
		WHERE idea_id = ? AND revision = 1 AND kind = 'summary'`, idea.ID).Scan(&content); err != nil {
		t.Fatalf("read result: %v", err)
	}
	if n := count(); n != 1 || content != "final" {
		t.Fatalf("after the retry rows = %d content = %q, want 1/final", n, content)
	}
}

// The revision read and the result write are owner-scoped: a foreign owner
// gets ErrNotFound for both and no result row is written for the idea.
func TestAIResultAndRevisionAreOwnerScoped(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	owner := testUser(t, st, "owner@example.test")
	other := testUser(t, st, "other@example.test")
	idea, err := st.CreateIdea(ctx, owner.ID, "Owner idea", "", "")
	if err != nil {
		t.Fatalf("create idea: %v", err)
	}

	rev, err := st.IdeaRevision(ctx, owner.ID, idea.ID)
	if err != nil {
		t.Fatalf("own revision: %v", err)
	}
	if rev != 1 {
		t.Fatalf("own revision = %d, want 1", rev)
	}
	if _, err := st.IdeaRevision(ctx, other.ID, idea.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign revision = %v, want ErrNotFound", err)
	}

	if err := st.SaveAIResultOnce(ctx, other.ID, idea.ID, rev, "summary", "foreign"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign save = %v, want ErrNotFound", err)
	}
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM ai_results WHERE idea_id = ?`, idea.ID).Scan(&n); err != nil {
		t.Fatalf("count results: %v", err)
	}
	if n != 0 {
		t.Fatalf("foreign save wrote %d rows, want 0", n)
	}

	// The owner still writes and updates its own result.
	if err := st.SaveAIResultOnce(ctx, owner.ID, idea.ID, rev, "summary", "own"); err != nil {
		t.Fatalf("own save: %v", err)
	}
	if err := st.SaveAIResultOnce(ctx, owner.ID, idea.ID, rev, "summary", "own again"); err != nil {
		t.Fatalf("own retry: %v", err)
	}
	// The conflict-update path must be owner-scoped too: a foreign write on
	// the existing row is refused and leaves its content untouched.
	if err := st.SaveAIResultOnce(ctx, other.ID, idea.ID, rev, "summary", "overwrite"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign overwrite = %v, want ErrNotFound", err)
	}
	var content string
	if err := st.DB.QueryRow(
		`SELECT content FROM ai_results WHERE idea_id = ?`, idea.ID,
	).Scan(&content); err != nil {
		t.Fatalf("read result: %v", err)
	}
	if content != "own again" {
		t.Fatalf("foreign overwrite changed content to %q", content)
	}
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM ai_results WHERE idea_id = ?`, idea.ID).Scan(&n); err != nil {
		t.Fatalf("count own results: %v", err)
	}
	if n != 1 {
		t.Fatalf("own results = %d, want 1", n)
	}
}

// A job whose payload names an idea is bound to it: the idea id lands in the
// column and deleting the idea removes the job, while unbound jobs survive.
func TestJobIdeaBindingFollowsIdeaDeletion(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	u := testUser(t, st, "binding@example.test")
	idea, err := st.CreateIdea(ctx, u.ID, "Idea", "", "")
	if err != nil {
		t.Fatalf("create idea: %v", err)
	}
	bound, err := st.EnqueueJob(ctx, u.ID, "ai-variant", "ai:"+idea.ID,
		map[string]any{"idea_id": idea.ID, "revision": 1})
	if err != nil {
		t.Fatalf("enqueue bound: %v", err)
	}
	free, err := st.EnqueueJob(ctx, u.ID, "internal", "free", map[string]string{"n": "1"})
	if err != nil {
		t.Fatalf("enqueue free: %v", err)
	}

	var stored sql.NullString
	if err := st.DB.QueryRow(`SELECT idea_id FROM jobs WHERE id = ?`, bound.ID).Scan(&stored); err != nil {
		t.Fatalf("read bound idea: %v", err)
	}
	if !stored.Valid || stored.String != idea.ID {
		t.Fatalf("bound job idea = %+v, want %q", stored, idea.ID)
	}
	if err := st.DB.QueryRow(`SELECT idea_id FROM jobs WHERE id = ?`, free.ID).Scan(&stored); err != nil {
		t.Fatalf("read free idea: %v", err)
	}
	if stored.Valid {
		t.Fatalf("unbound job got idea %q, want NULL", stored.String)
	}

	if err := st.DeleteIdea(ctx, u.ID, idea.ID); err != nil {
		t.Fatalf("delete idea: %v", err)
	}
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM jobs WHERE idea_id = ?`, idea.ID).Scan(&n); err != nil {
		t.Fatalf("count jobs: %v", err)
	}
	if n != 0 {
		t.Fatalf("jobs of the deleted idea = %d, want 0", n)
	}
	if _, err := st.Job(ctx, u.ID, bound.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bound job after idea deletion = %v, want ErrNotFound", err)
	}
	if _, err := st.Job(ctx, u.ID, free.ID); err != nil {
		t.Fatalf("unbound job was deleted with the idea: %v", err)
	}
}

// A job can never be bound to an idea that does not exist or belongs to
// another account: the guard answers not-found and the foreign key is the
// last line of defense.
func TestJobIdeaBindingRejectsMissingOrForeignIdea(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	u := testUser(t, st, "binding-a@example.test")
	other := testUser(t, st, "binding-b@example.test")
	otherIdea, err := st.CreateIdea(ctx, other.ID, "Other", "", "")
	if err != nil {
		t.Fatalf("create other idea: %v", err)
	}

	if _, err := st.EnqueueJob(ctx, u.ID, "k", "missing", map[string]string{"idea_id": "idea_missing"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("enqueue for a missing idea = %v, want ErrNotFound", err)
	}
	if _, err := st.EnqueueJob(ctx, u.ID, "k", "foreign", map[string]string{"idea_id": otherIdea.ID}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("enqueue for a foreign idea = %v, want ErrNotFound", err)
	}
	if _, err := st.RequeueJob(ctx, u.ID, "k", "missing-requeue", map[string]string{"idea_id": "idea_missing"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("requeue for a missing idea = %v, want ErrNotFound", err)
	}

	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM jobs WHERE owner_id = ?`, u.ID).Scan(&n); err != nil {
		t.Fatalf("count jobs: %v", err)
	}
	if n != 0 {
		t.Fatalf("rejected jobs were stored: %d", n)
	}

	// The database itself rejects a dangling reference even when a caller
	// bypasses the guard.
	_, err = st.DB.Exec(`INSERT INTO jobs (id, owner_id, idea_id, kind, payload, run_after, created_at, updated_at)
		VALUES ('job_bad', ?, 'idea_missing', 'k', '{}', ?, ?, ?)`, u.ID, Now(), Now(), Now())
	if err == nil {
		t.Fatal("a job with a dangling idea id was accepted")
	}
}

// Deleting an idea while its job runs removes the leased row. The worker's
// lease and result writes then report a lost lease instead of leaving a
// 'running' row without a lease or crashing on a missing row.
func TestRunningJobDeletedWithItsIdea(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	u := testUser(t, st, "running@example.test")
	idea, err := st.CreateIdea(ctx, u.ID, "Idea", "", "")
	if err != nil {
		t.Fatalf("create idea: %v", err)
	}
	if _, err := st.EnqueueJob(ctx, u.ID, "ai-variant", "ai:"+idea.ID, map[string]string{"idea_id": idea.ID}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	claimed, err := st.ClaimJob(ctx, time.Minute)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if err := st.DeleteIdea(ctx, u.ID, idea.ID); err != nil {
		t.Fatalf("delete idea: %v", err)
	}
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM jobs WHERE id = ?`, claimed.ID).Scan(&n); err != nil {
		t.Fatalf("count job: %v", err)
	}
	if n != 0 {
		t.Fatalf("running job survived its idea: %d rows", n)
	}
	if err := st.RenewJobLease(ctx, claimed.ID, claimed.Attempts, time.Hour); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("renew deleted job = %v, want ErrLeaseLost", err)
	}
	if err := st.CompleteJob(ctx, claimed.ID, claimed.Attempts); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("complete deleted job = %v, want ErrLeaseLost", err)
	}
	if err := st.FailJob(ctx, claimed.ID, claimed.Attempts, "boom", false); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("fail deleted job = %v, want ErrLeaseLost", err)
	}
	if err := st.ReleaseJob(ctx, claimed.ID, claimed.Attempts, time.Now()); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("release deleted job = %v, want ErrLeaseLost", err)
	}
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM jobs WHERE status = 'running' AND lease_until IS NULL`).Scan(&n); err != nil {
		t.Fatalf("count hanging jobs: %v", err)
	}
	if n != 0 {
		t.Fatalf("running jobs without a lease = %d, want 0", n)
	}
}

// An existing database keeps its jobs across the table rebuild, gets the idea
// binding backfilled where the idea still exists, and keeps the indexes of
// 0007/0009.
func TestIdeaBindingMigrationRebuildsJobs(t *testing.T) {
	ctx := context.Background()
	dir := legacyStore(t, ideaBindingMigration, func(db *sql.DB) {
		seedUser(t, db, "user_a")
		seedUser(t, db, "user_b")
		seedIdea(t, db, "idea_a", "user_a")
		seedIdea(t, db, "idea_b", "user_b")
		seedJob(t, db, "job_bound", "user_a", "bound", "pending", `{"idea_id":"idea_a"}`, Now())
		// The idea of this job was deleted before the migration: it must not
		// block the rebuild with a foreign key violation.
		seedJob(t, db, "job_orphan", "user_a", "orphan", "pending", `{"idea_id":"idea_gone"}`, Now())
		// A job of A that names B's idea must not bind to it.
		seedJob(t, db, "job_foreign", "user_a", "foreign", "pending", `{"idea_id":"idea_b"}`, Now())
		seedJob(t, db, "job_free", "user_a", "free", "done", `{"asset_id":"asset_a"}`, Now())
	})

	st, err := Open(dir)
	if err != nil {
		t.Fatalf("upgrade store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	var total int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM jobs`).Scan(&total); err != nil {
		t.Fatalf("count jobs: %v", err)
	}
	if total != 4 {
		t.Fatalf("jobs after the migration = %d, want 4 (none dropped)", total)
	}
	var bound sql.NullString
	if err := st.DB.QueryRow(`SELECT idea_id FROM jobs WHERE id = 'job_bound'`).Scan(&bound); err != nil {
		t.Fatalf("read bound idea: %v", err)
	}
	if !bound.Valid || bound.String != "idea_a" {
		t.Fatalf("backfilled idea = %+v, want idea_a", bound)
	}
	// A job of a deleted or foreign idea stays unbound and is failed so it
	// stops retrying; its old updated_at lets the retention remove it.
	for _, id := range []string{"job_orphan", "job_foreign"} {
		var idea sql.NullString
		var status, lastError string
		if err := st.DB.QueryRow(`SELECT idea_id, status, last_error FROM jobs WHERE id = ?`, id).Scan(&idea, &status, &lastError); err != nil {
			t.Fatalf("read %s: %v", id, err)
		}
		if idea.Valid {
			t.Fatalf("%s was bound to %q", id, idea.String)
		}
		if status != "failed" || lastError != "idea deleted" {
			t.Fatalf("%s = %s/%q, want failed/idea deleted", id, status, lastError)
		}
	}

	indexes := jobIndexes(t, st)
	for _, want := range []string{"jobs_ready", "jobs_owner_running", "jobs_owner_dedupe", "jobs_idea", "jobs_owner_kind_status", "jobs_owner_kind_created"} {
		if !indexes[want] {
			t.Fatalf("index %s missing after the rebuild: %v", want, indexes)
		}
	}
	var leftover int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'jobs_new'`).Scan(&leftover); err != nil {
		t.Fatalf("look for jobs_new: %v", err)
	}
	if leftover != 0 {
		t.Fatalf("rebuild table jobs_new survived the migration")
	}

	type fk struct{ table, onDelete string }
	fks := map[string]fk{}
	rows, err := st.DB.Query(`SELECT "table", "from", on_delete FROM pragma_foreign_key_list('jobs')`)
	if err != nil {
		t.Fatalf("foreign key list: %v", err)
	}
	for rows.Next() {
		var table, from, onDelete string
		if err := rows.Scan(&table, &from, &onDelete); err != nil {
			t.Fatalf("scan foreign key: %v", err)
		}
		fks[from] = fk{table: table, onDelete: onDelete}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("foreign key list: %v", err)
	}
	rows.Close()
	if got := fks["idea_id"]; got != (fk{"ideas", "CASCADE"}) {
		t.Fatalf("idea_id foreign key = %+v, want ideas CASCADE", got)
	}
	if got := fks["owner_id"]; got != (fk{"users", "CASCADE"}) {
		t.Fatalf("owner_id foreign key = %+v, want users CASCADE", got)
	}

	// Deleting the idea removes its job through the new foreign key.
	if err := st.DeleteIdea(ctx, "user_a", "idea_a"); err != nil {
		t.Fatalf("delete idea: %v", err)
	}
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM jobs WHERE id = 'job_bound'`).Scan(&total); err != nil {
		t.Fatalf("count bound job: %v", err)
	}
	if total != 0 {
		t.Fatalf("bound job survived its idea: %d", total)
	}

	// No row violates the rebuilt schema.
	check, err := st.DB.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatalf("foreign key check: %v", err)
	}
	defer check.Close()
	if check.Next() {
		t.Fatal("foreign_key_check reported a violation")
	}
	if err := check.Err(); err != nil {
		t.Fatalf("foreign key check: %v", err)
	}
}

// A foreign key race on the idea binding is reported as not-found, while a
// real database error and an unbound job keep their original error.
func TestJobIdeaError(t *testing.T) {
	fk := sqlite3.Error{Code: sqlite3.ErrConstraint, ExtendedCode: sqlite3.ErrConstraintForeignKey}
	err := jobIdeaError(fk, "idea_x")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign key error = %v, want ErrNotFound", err)
	}
	var se sqlite3.Error
	if !errors.As(err, &se) || se.ExtendedCode != sqlite3.ErrConstraintForeignKey {
		t.Fatalf("foreign key error lost its cause: %v", err)
	}
	if got := jobIdeaError(fk, ""); got != fk {
		t.Fatalf("unbound job error = %v, want the original %v", got, fk)
	}
	boom := errors.New("boom")
	if got := jobIdeaError(boom, "idea_x"); !errors.Is(got, boom) {
		t.Fatalf("other error = %v, want %v", got, boom)
	}
}

// The retention only removes finished jobs past the cutoff: open work keeps
// its row and its lease.
func TestDeleteFinishedJobsKeepsOpenJobs(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	u := testUser(t, st, "retention@example.test")
	old := FormatTime(time.Now().Add(-2 * time.Hour))
	seed := func(status, updated string) string {
		t.Helper()
		j, err := st.EnqueueJob(ctx, u.ID, "k", "", map[string]string{})
		if err != nil {
			t.Fatalf("enqueue: %v", err)
		}
		if _, err := st.DB.Exec(`UPDATE jobs SET status = ?, updated_at = ? WHERE id = ?`, status, updated, j.ID); err != nil {
			t.Fatalf("seed %s job: %v", status, err)
		}
		return j.ID
	}
	oldDone := seed("done", old)
	oldFailed := seed("failed", old)
	pending := seed("pending", old)
	running := seed("running", old)
	recentDone := seed("done", Now())

	n, err := st.DeleteFinishedJobs(ctx, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatalf("delete finished jobs: %v", err)
	}
	if n != 2 {
		t.Fatalf("deleted %d jobs, want 2 (the old done and failed ones)", n)
	}
	for _, id := range []string{pending, running, recentDone} {
		if _, err := st.Job(ctx, u.ID, id); err != nil {
			t.Fatalf("job %s was deleted: %v", id, err)
		}
	}
	for _, id := range []string{oldDone, oldFailed} {
		if _, err := st.Job(ctx, u.ID, id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("old finished job %s survived: %v", id, err)
		}
	}
}
