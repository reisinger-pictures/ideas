package store

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"
)

// dedupeMigration is the migration that scopes the job dedupe key to its
// owner. The upgrade tests build a database as it looked before it.
const dedupeMigration = "0009_jobs_dedupe_owner.sql"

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
