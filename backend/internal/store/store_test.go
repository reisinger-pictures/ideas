package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func testUser(t *testing.T, st *Store, email string) UserRecord {
	t.Helper()
	u, err := st.UpsertUser(context.Background(), "test", email, email, "Test "+email)
	if err != nil {
		t.Fatalf("upsert user: %v", err)
	}
	return u
}

func TestMigrationsCreateSchema(t *testing.T) {
	st := openTest(t)

	// Every embedded migration is applied exactly once.
	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		t.Fatalf("read migrations: %v", err)
	}
	var applied int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&applied); err != nil {
		t.Fatalf("migration table: %v", err)
	}
	if applied != len(entries) {
		t.Fatalf("applied migrations = %d, want %d", applied, len(entries))
	}

	// WAL is a connection property, not a table of the schema.
	var journal string
	if err := st.DB.QueryRow(`PRAGMA journal_mode`).Scan(&journal); err != nil {
		t.Fatalf("journal mode: %v", err)
	}
	if journal != "wal" {
		t.Fatalf("journal_mode = %q, want wal", journal)
	}

	// The logical table set is exact; FTS5 keeps its own shadow tables,
	// which the prefix filter drops.
	want := []string{
		"ai_results", "assets", "blocks", "boards", "collection_assets", "collections",
		"handoff_assets", "handoffs", "idea_assets", "idea_comments", "idea_finished_assets",
		"idea_grants", "idea_revisions", "idea_search", "idea_shootings", "idea_tags", "ideas",
		"jobs", "layouts", "link_candidates", "organisations", "person_links", "prep_items",
		"publication_assets", "publications", "schema_migrations", "sections", "selections",
		"sessions", "share_links", "share_recipients", "shootings", "sources", "tags", "users",
		"visual_index",
	}
	rows, err := st.DB.Query(`SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		t.Fatalf("list tables: %v", err)
	}
	defer rows.Close()
	got := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan table: %v", err)
		}
		if strings.HasPrefix(name, "idea_search_") {
			continue // FTS5 shadow tables of the virtual index
		}
		got = append(got, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("list tables: %v", err)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("tables = %v, want %v", got, want)
	}

	// Foreign keys are enforced: an idea without its owner is rejected.
	if _, err := st.DB.Exec(`
		INSERT INTO ideas (id, owner_id, title, body, status, favorite, archived, client_id, created_at, updated_at)
		VALUES ('idea_orphan', 'user_missing', '', '', 'inbox', 0, 0, '', ?, ?)`, Now(), Now()); err == nil {
		t.Fatal("a foreign key violation was accepted")
	}
	var orphans int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM ideas WHERE id = 'idea_orphan'`).Scan(&orphans); err != nil {
		t.Fatalf("count orphans: %v", err)
	}
	if orphans != 0 {
		t.Fatalf("rejected row was stored anyway")
	}

	// The FTS5 index actually matches.
	ctx := context.Background()
	u := testUser(t, st, "fts@example.test")
	idea, err := st.CreateIdea(ctx, u.ID, "Foto am Strand", "Wellen und Licht", "")
	if err != nil {
		t.Fatalf("create idea: %v", err)
	}
	if err := st.ReindexIdea(ctx, idea.ID); err != nil {
		t.Fatalf("reindex: %v", err)
	}
	var found string
	if err := st.DB.QueryRow(`SELECT idea_id FROM idea_search WHERE idea_search MATCH 'foto'`).Scan(&found); err != nil {
		t.Fatalf("fts match: %v", err)
	}
	if found != idea.ID {
		t.Fatalf("fts match = %q, want %q", found, idea.ID)
	}
}

func TestCreateIdeaIdempotent(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	u := testUser(t, st, "a@example.test")

	first, err := st.CreateIdea(ctx, u.ID, "Titel", "Notiz", "client-1")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	second, err := st.CreateIdea(ctx, u.ID, "Titel", "Notiz", "client-1")
	if err != nil {
		t.Fatalf("create again: %v", err)
	}
	if first.ID != second.ID {
		t.Fatalf("retried capture created a second idea: %s != %s", first.ID, second.ID)
	}
	list, err := st.ListIdeas(ctx, ListFilter{OwnerID: u.ID})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("expected one idea, got %d", len(list))
	}

	if err := st.SetTags(ctx, u.ID, first.ID, []string{"foto", "rot"}); err != nil {
		t.Fatalf("set tags: %v", err)
	}
	if err := st.ReindexIdea(ctx, first.ID); err != nil {
		t.Fatalf("reindex: %v", err)
	}
	found, err := st.ListIdeas(ctx, ListFilter{OwnerID: u.ID, Query: "foto"})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(found) != 1 || found[0].ID != first.ID {
		t.Fatalf("tag search did not find the idea: %+v", found)
	}
	if _, err := st.GetIdea(ctx, "user_other", first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign owner must not read the idea, got %v", err)
	}
}

func TestListIdeasPaginatesAndKeepsImageOrder(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	u := testUser(t, st, "pages@example.test")

	ids := make([]string, 0, 3)
	for index := range 3 {
		created, err := st.CreateIdea(ctx, u.ID, fmt.Sprintf("Idee %d", index), "", "")
		if err != nil {
			t.Fatalf("create idea %d: %v", index, err)
		}
		// Distinct timestamps make the newest-first order deterministic.
		stamp := fmt.Sprintf("2026-01-0%dT00:00:00Z", index+1)
		if _, err := st.DB.Exec(`UPDATE ideas SET updated_at = ? WHERE id = ?`, stamp, created.ID); err != nil {
			t.Fatalf("stamp idea %d: %v", index, err)
		}
		ids = append(ids, created.ID)
	}

	first, err := st.ListIdeas(ctx, ListFilter{OwnerID: u.ID, Limit: 2})
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	if len(first) != 2 || first[0].ID != ids[2] || first[1].ID != ids[1] {
		t.Fatalf("first page = %+v", first)
	}
	second, err := st.ListIdeas(ctx, ListFilter{OwnerID: u.ID, Limit: 2, Offset: 2})
	if err != nil {
		t.Fatalf("second page: %v", err)
	}
	if len(second) != 1 || second[0].ID != ids[0] {
		t.Fatalf("second page = %+v", second)
	}

	// Every visible image is listed in upload order; a red one is hidden.
	for index, assetID := range []string{"asset_a", "asset_b", "asset_red"} {
		asset := Asset{
			ID: assetID, OwnerID: u.ID, IdeaID: ids[2], Kind: "image",
			OriginalName: assetID + ".jpg", StoredName: assetID + ".jpg",
			Mime: "image/jpeg", Sha256: "sha-" + assetID,
			CreatedAt: fmt.Sprintf("2026-02-0%dT00:00:00Z", index+1),
		}
		if assetID == "asset_red" {
			asset.Red = true
		}
		if _, _, err := st.CreateAsset(ctx, asset); err != nil {
			t.Fatalf("create asset %s: %v", assetID, err)
		}
	}
	images, err := st.IdeaImages(ctx, u.ID)
	if err != nil {
		t.Fatalf("idea images: %v", err)
	}
	if got := images[ids[2]]; !slices.Equal(got, []string{"asset_a", "asset_b"}) {
		t.Fatalf("image order = %v", got)
	}
}

func TestBackupRestoreIntoEmptyDirectory(t *testing.T) {
	ctx := context.Background()
	backupDir := t.TempDir()
	st, err := Open(backupDir)
	if err != nil {
		t.Fatalf("open backup store: %v", err)
	}
	u := testUser(t, st, "restore@example.test")
	idea, err := st.CreateIdea(ctx, u.ID, "Restore-Marker", "Notiz", "restore-1")
	if err != nil {
		t.Fatalf("create marker idea: %v", err)
	}
	// Media lives next to the database and belongs to the backup too.
	mediaDir := filepath.Join(backupDir, "media", "orig")
	if err := os.MkdirAll(mediaDir, 0o700); err != nil {
		t.Fatalf("create media dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(mediaDir, "marker.jpg"), []byte("marker"), 0o600); err != nil {
		t.Fatalf("write marker media: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("close backup store: %v", err)
	}

	// Restore the whole data directory into an empty one, as the volume
	// procedure in docs/betrieb.md does.
	restoreDir := t.TempDir()
	if err := os.CopyFS(restoreDir, os.DirFS(backupDir)); err != nil {
		t.Fatalf("restore data dir: %v", err)
	}
	restored, err := Open(restoreDir)
	if err != nil {
		t.Fatalf("open restored store: %v", err)
	}
	t.Cleanup(func() { _ = restored.Close() })

	var integrity string
	if err := restored.DB.QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil {
		t.Fatalf("integrity check: %v", err)
	}
	if integrity != "ok" {
		t.Fatalf("integrity check = %q", integrity)
	}
	got, err := restored.GetIdea(ctx, u.ID, idea.ID)
	if err != nil {
		t.Fatalf("read restored idea: %v", err)
	}
	if got.Title != "Restore-Marker" {
		t.Fatalf("restored title = %q", got.Title)
	}
	if _, err := os.Stat(filepath.Join(restoreDir, "media", "orig", "marker.jpg")); err != nil {
		t.Fatalf("restored media missing: %v", err)
	}
}

func TestCreateAssetIdempotent(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	u := testUser(t, st, "assets@example.test")
	idea, err := st.CreateIdea(ctx, u.ID, "Bild", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	first := Asset{
		ID: "asset_first", OwnerID: u.ID, IdeaID: idea.ID, Kind: "image",
		OriginalName: "strand.jpg", StoredName: "aaaa.jpg", Mime: "image/jpeg",
		Sha256: "sha-1", CreatedAt: Now(),
	}
	stored, created, err := st.CreateAsset(ctx, first)
	if err != nil || !created || stored.ID != first.ID {
		t.Fatalf("first create = %+v created=%v err=%v", stored, created, err)
	}

	// The same content uploaded again resolves to the existing row. A red
	// mark on the retry is raised on the original, never dropped.
	second := first
	second.ID = "asset_second"
	second.Red = true
	stored, created, err = st.CreateAsset(ctx, second)
	if err != nil {
		t.Fatalf("second create: %v", err)
	}
	if created || stored.ID != first.ID || !stored.Red {
		t.Fatalf("retried upload did not resolve to the marked original: created=%v %+v", created, stored)
	}

	var assets, links int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM assets`).Scan(&assets); err != nil {
		t.Fatalf("count assets: %v", err)
	}
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM idea_assets`).Scan(&links); err != nil {
		t.Fatalf("count links: %v", err)
	}
	if assets != 1 || links != 1 {
		t.Fatalf("duplicate upload left assets=%d links=%d", assets, links)
	}
}

func TestCreateAssetAtomic(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	u := testUser(t, st, "atomic@example.test")
	idea, err := st.CreateIdea(ctx, u.ID, "Bild", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	// Force the second statement of the pair to fail.
	if _, err := st.DB.Exec(`CREATE TRIGGER reject_link BEFORE INSERT ON idea_assets
		BEGIN SELECT RAISE(ABORT, 'link rejected'); END`); err != nil {
		t.Fatalf("trigger: %v", err)
	}
	_, _, err = st.CreateAsset(ctx, Asset{
		ID: "asset_half", OwnerID: u.ID, IdeaID: idea.ID, Kind: "image",
		OriginalName: "halb.jpg", StoredName: "bbbb.jpg", Mime: "image/jpeg",
		Sha256: "sha-half", CreatedAt: Now(),
	})
	if err == nil {
		t.Fatal("link failure must abort the asset insert")
	}
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM assets WHERE id = 'asset_half'`).Scan(&n); err != nil {
		t.Fatalf("count assets: %v", err)
	}
	if n != 0 {
		t.Fatalf("half-written asset survived: %d", n)
	}
}

func TestJobAndAssetSurviveCrash(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	u := testUser(t, st, "crash@example.test")
	idea, err := st.CreateIdea(ctx, u.ID, "Absturz", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	job, err := st.EnqueueJob(ctx, u.ID, "transcribe", "crash-1", map[string]string{"asset_id": "asset_crash"})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	claimed, err := st.ClaimJob(ctx, time.Minute)
	if err != nil || claimed.ID != job.ID || claimed.Status != "running" {
		t.Fatalf("claim = %+v err=%v", claimed, err)
	}
	asset := Asset{
		ID: "asset_crash", OwnerID: u.ID, IdeaID: idea.ID, Kind: "audio",
		OriginalName: "notiz.wav", StoredName: "cccc.wav", Mime: "audio/wav",
		Sha256: "sha-crash", CreatedAt: Now(),
	}
	if _, created, err := st.CreateAsset(ctx, asset); err != nil || !created {
		t.Fatalf("asset before the crash: created=%v err=%v", created, err)
	}

	// Kill the process: the store closes while the job still runs and its
	// lease is held.
	if err := st.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	restarted, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(func() { _ = restarted.Close() })

	var assets, links int
	if err := restarted.DB.QueryRow(`SELECT COUNT(*) FROM assets`).Scan(&assets); err != nil {
		t.Fatalf("count assets: %v", err)
	}
	if err := restarted.DB.QueryRow(`SELECT COUNT(*) FROM idea_assets`).Scan(&links); err != nil {
		t.Fatalf("count links: %v", err)
	}
	if assets != 1 || links != 1 {
		t.Fatalf("after the crash assets=%d links=%d, want 1/1", assets, links)
	}

	// A retried upload after the restart resolves to the same row.
	retry := asset
	retry.ID = "asset_crash_retry"
	if _, created, err := restarted.CreateAsset(ctx, retry); err != nil || created {
		t.Fatalf("retry after crash: created=%v err=%v", created, err)
	}

	// The lease belongs to the dead process; once it expires (simulated
	// here) the job is claimable again and can be completed.
	if _, err := restarted.DB.Exec(`UPDATE jobs SET lease_until = ? WHERE id = ?`,
		FormatTime(time.Now().Add(-time.Hour)), job.ID); err != nil {
		t.Fatalf("expire lease: %v", err)
	}
	resumed, err := restarted.ClaimJob(ctx, time.Minute)
	if err != nil || resumed.ID != job.ID || resumed.Attempts != 2 {
		t.Fatalf("resume = %+v err=%v", resumed, err)
	}
	if err := restarted.CompleteJob(ctx, job.ID, resumed.Attempts); err != nil {
		t.Fatalf("complete: %v", err)
	}
	done, err := restarted.Job(ctx, u.ID, job.ID)
	if err != nil || done.Status != "done" {
		t.Fatalf("job after completion = %+v err=%v", done, err)
	}
	if _, err := restarted.ClaimJob(ctx, time.Minute); !errors.Is(err, ErrNotFound) {
		t.Fatalf("completed job must not be claimed, got %v", err)
	}
}

func TestJobDedupeAndLeaseExpiry(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	u := testUser(t, st, "jobs@example.test")

	first, err := st.EnqueueJob(ctx, u.ID, "link-import", "dedupe-1", map[string]string{"url": "https://example.test"})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	again, err := st.EnqueueJob(ctx, u.ID, "link-import", "dedupe-1", map[string]string{"url": "https://example.test"})
	if err != nil {
		t.Fatalf("enqueue again: %v", err)
	}
	if first.ID != again.ID {
		t.Fatalf("dedupe key created a second job")
	}

	claimed, err := st.ClaimJob(ctx, time.Minute)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if claimed.ID != first.ID || claimed.Attempts != 1 {
		t.Fatalf("unexpected claim: %+v", claimed)
	}
	// A job is invisible to any other account.
	if _, err := st.Job(ctx, "user_other", first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign owner must not read the job, got %v", err)
	}
	// Simulate a killed process: the lease expires and the job is claimable.
	if _, err := st.DB.Exec(`UPDATE jobs SET lease_until = ? WHERE id = ?`,
		FormatTime(time.Now().Add(-time.Hour)), first.ID); err != nil {
		t.Fatalf("expire lease: %v", err)
	}
	reclaimed, err := st.ClaimJob(ctx, time.Minute)
	if err != nil {
		t.Fatalf("reclaim: %v", err)
	}
	if reclaimed.ID != first.ID || reclaimed.Attempts != 2 {
		t.Fatalf("expired lease was not reclaimed: %+v", reclaimed)
	}
	if err := st.CompleteJob(ctx, first.ID, reclaimed.Attempts); err != nil {
		t.Fatalf("complete: %v", err)
	}
	if _, err := st.ClaimJob(ctx, time.Minute); !errors.Is(err, ErrNotFound) {
		t.Fatalf("completed job must not be claimed, got %v", err)
	}
}

// The fair claim lets owners take turns: an owner that already runs its
// allowed job does not get a second one while another owner waits.
func TestClaimJobFairSharesQueueBetweenOwners(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	a := testUser(t, st, "fair-a@example.test")
	b := testUser(t, st, "fair-b@example.test")
	for i := 0; i < 3; i++ {
		if _, err := st.EnqueueJob(ctx, a.ID, "k", "", map[string]int{"i": i}); err != nil {
			t.Fatalf("enqueue a: %v", err)
		}
	}
	if _, err := st.EnqueueJob(ctx, b.ID, "k", "", map[string]int{"i": 0}); err != nil {
		t.Fatalf("enqueue b: %v", err)
	}

	first, err := st.ClaimJobFair(ctx, time.Minute, 1)
	if err != nil {
		t.Fatalf("first claim: %v", err)
	}
	second, err := st.ClaimJobFair(ctx, time.Minute, 1)
	if err != nil {
		t.Fatalf("second claim: %v", err)
	}
	if first.OwnerID == second.OwnerID {
		t.Fatalf("owner %s took two jobs while another owner waited", first.OwnerID)
	}
	// Both owners run one job now: the per-owner cap holds the rest back.
	if _, err := st.ClaimJobFair(ctx, time.Minute, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("per-owner cap must hold the queue, got %v", err)
	}
	// Finishing a job frees its owner's slot.
	if err := st.CompleteJob(ctx, first.ID, first.Attempts); err != nil {
		t.Fatalf("complete: %v", err)
	}
	third, err := st.ClaimJobFair(ctx, time.Minute, 1)
	if err != nil {
		t.Fatalf("third claim: %v", err)
	}
	if third.OwnerID != first.OwnerID {
		t.Fatalf("freed slot went to %s, want %s", third.OwnerID, first.OwnerID)
	}
}

// Parallel claimers must never lease the same job twice.
func TestClaimJobFairParallelClaimersNeverShareAJob(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	const n = 8
	for i := 0; i < n; i++ {
		u := testUser(t, st, fmt.Sprintf("parallel-%d@example.test", i))
		if _, err := st.EnqueueJob(ctx, u.ID, "k", "", map[string]int{"i": i}); err != nil {
			t.Fatalf("enqueue: %v", err)
		}
	}
	var wg sync.WaitGroup
	ids := make(chan string, n)
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			j, err := st.ClaimJobFair(ctx, time.Minute, 1)
			if err != nil {
				errs <- err
				return
			}
			ids <- j.ID
		}()
	}
	wg.Wait()
	close(ids)
	close(errs)
	for err := range errs {
		t.Fatalf("parallel claim: %v", err)
	}
	seen := map[string]bool{}
	for id := range ids {
		if seen[id] {
			t.Fatalf("job %s was claimed twice", id)
		}
		seen[id] = true
	}
	if len(seen) != n {
		t.Fatalf("claimed %d distinct jobs, want %d", len(seen), n)
	}
	if _, err := st.ClaimJobFair(ctx, time.Minute, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("all jobs are leased, got %v", err)
	}
}

func TestRenewJobLease(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	u := testUser(t, st, "renew@example.test")
	job, err := st.EnqueueJob(ctx, u.ID, "k", "", map[string]string{})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	claimed, err := st.ClaimJob(ctx, time.Minute)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if err := st.RenewJobLease(ctx, claimed.ID, claimed.Attempts, time.Hour); err != nil {
		t.Fatalf("renew: %v", err)
	}
	got, err := st.Job(ctx, u.ID, job.ID)
	if err != nil {
		t.Fatalf("job: %v", err)
	}
	if got.LeaseUntil <= claimed.LeaseUntil {
		t.Fatalf("lease was not extended: %q -> %q", claimed.LeaseUntil, got.LeaseUntil)
	}
	// A finished job never gets a lease back.
	if err := st.CompleteJob(ctx, job.ID, claimed.Attempts); err != nil {
		t.Fatalf("complete: %v", err)
	}
	if err := st.RenewJobLease(ctx, job.ID, claimed.Attempts, time.Hour); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("renew finished = %v, want ErrLeaseLost", err)
	}
	done, err := st.Job(ctx, u.ID, job.ID)
	if err != nil {
		t.Fatalf("done job: %v", err)
	}
	if done.LeaseUntil != "" {
		t.Fatalf("done job got a lease back: %q", done.LeaseUntil)
	}
}

// A stale attempt is fenced by its attempts token: after the lease expired
// and another slot reclaimed the job, the old attempt can neither renew the
// lease nor complete or fail the new run.
func TestStaleAttemptCannotTouchANewerRun(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	u := testUser(t, st, "fence@example.test")
	job, err := st.EnqueueJob(ctx, u.ID, "k", "", map[string]string{})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	first, err := st.ClaimJob(ctx, time.Minute)
	if err != nil {
		t.Fatalf("first claim: %v", err)
	}
	// Simulate the lease expiring while the first attempt hangs.
	if _, err := st.DB.Exec(`UPDATE jobs SET lease_until = ? WHERE id = ?`,
		FormatTime(time.Now().Add(-time.Hour)), job.ID); err != nil {
		t.Fatalf("expire lease: %v", err)
	}
	second, err := st.ClaimJob(ctx, time.Minute)
	if err != nil {
		t.Fatalf("second claim: %v", err)
	}
	if second.Attempts != first.Attempts+1 {
		t.Fatalf("second attempt = %d, want %d", second.Attempts, first.Attempts+1)
	}

	if err := st.CompleteJob(ctx, job.ID, first.Attempts); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("stale complete = %v, want ErrLeaseLost", err)
	}
	if err := st.FailJob(ctx, job.ID, first.Attempts, "stale failure", false); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("stale fail = %v, want ErrLeaseLost", err)
	}
	if err := st.RenewJobLease(ctx, job.ID, first.Attempts, time.Hour); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("stale renew = %v, want ErrLeaseLost", err)
	}
	if err := st.ReleaseJob(ctx, job.ID, first.Attempts, time.Now()); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("stale release = %v, want ErrLeaseLost", err)
	}
	current, err := st.Job(ctx, u.ID, job.ID)
	if err != nil {
		t.Fatalf("job: %v", err)
	}
	if current.Status != "running" || current.Attempts != second.Attempts || current.LastError != "" {
		t.Fatalf("stale attempt changed the new run: %+v", current)
	}
	// The current attempt still owns the job.
	if err := st.CompleteJob(ctx, job.ID, second.Attempts); err != nil {
		t.Fatalf("complete current: %v", err)
	}
}

func TestGrantRevokeRoundTrip(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	owner := testUser(t, st, "owner@example.test")
	reader := testUser(t, st, "reader@example.test")
	stranger := testUser(t, st, "stranger@example.test")
	idea, err := st.CreateIdea(ctx, owner.ID, "Geteilt", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}

	if _, _, err := st.GetIdeaReadable(ctx, reader.ID, idea.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ungranted read = %v", err)
	}
	// Only the owner can hand out or withdraw a grant.
	if err := st.Grant(ctx, stranger.ID, idea.ID, reader.ID, CapabilityRead); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign grant = %v", err)
	}
	if err := st.Grant(ctx, owner.ID, idea.ID, reader.ID, CapabilityRead); err != nil {
		t.Fatalf("grant: %v", err)
	}
	got, isOwner, err := st.GetIdeaReadable(ctx, reader.ID, idea.ID)
	if err != nil || isOwner || got.ID != idea.ID {
		t.Fatalf("granted read = %+v owner=%v err=%v", got, isOwner, err)
	}
	grants, err := st.Grants(ctx, owner.ID, idea.ID)
	if err != nil || len(grants) != 1 || grants[0]["revoked_at"] != "" {
		t.Fatalf("grants = %+v err=%v", grants, err)
	}
	if grants, err := st.Grants(ctx, stranger.ID, idea.ID); err != nil || len(grants) != 0 {
		t.Fatalf("foreign grant list = %+v err=%v", grants, err)
	}

	if err := st.RevokeGrant(ctx, stranger.ID, idea.ID, reader.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign revoke = %v", err)
	}
	if err := st.RevokeGrant(ctx, owner.ID, idea.ID, reader.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if _, _, err := st.GetIdeaReadable(ctx, reader.ID, idea.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoked read = %v", err)
	}
	if err := st.RevokeGrant(ctx, owner.ID, idea.ID, reader.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second revoke = %v", err)
	}
	if grants, _ := st.Grants(ctx, owner.ID, idea.ID); len(grants) != 1 || grants[0]["revoked_at"] == "" {
		t.Fatalf("revoked grant not kept for the owner: %+v", grants)
	}

	// Granting again reuses the row and clears the revocation.
	if err := st.Grant(ctx, owner.ID, idea.ID, reader.ID, CapabilityRead); err != nil {
		t.Fatalf("regrant: %v", err)
	}
	if _, _, err := st.GetIdeaReadable(ctx, reader.ID, idea.ID); err != nil {
		t.Fatalf("regranted read = %v", err)
	}
}

// TestCollaborationCapabilityMatrix is the proof for F06: each capability
// covers exactly its own level and below, a person link never grants access,
// and comments follow read access while writing them needs comment access.
func TestCollaborationCapabilityMatrix(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	owner := testUser(t, st, "owner@example.test")
	reader := testUser(t, st, "reader@example.test")
	commenter := testUser(t, st, "commenter@example.test")
	editor := testUser(t, st, "editor@example.test")
	stranger := testUser(t, st, "stranger@example.test")

	idea, err := st.CreateIdea(ctx, owner.ID, "Zusammenarbeit", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	for _, grant := range []struct {
		user       UserRecord
		capability Capability
	}{
		{reader, CapabilityRead},
		{commenter, CapabilityComment},
		{editor, CapabilityEdit},
	} {
		if err := st.Grant(ctx, owner.ID, idea.ID, grant.user.ID, grant.capability); err != nil {
			t.Fatalf("grant %s: %v", grant.user.Email, err)
		}
	}

	for _, tc := range []struct {
		name                string
		user                UserRecord
		read, comment, edit bool
	}{
		{"owner", owner, true, true, true},
		{"granted reader", reader, true, false, false},
		{"granted commenter", commenter, true, true, false},
		{"granted editor", editor, true, true, true},
		{"unrelated user", stranger, false, false, false},
	} {
		for _, need := range []struct {
			capability Capability
			want       bool
		}{
			{CapabilityRead, tc.read},
			{CapabilityComment, tc.comment},
			{CapabilityEdit, tc.edit},
		} {
			_, _, err := st.RequireIdeaCapability(ctx, tc.user.ID, idea.ID, need.capability)
			if need.want && err != nil {
				t.Fatalf("%s %s = %v, want allowed", tc.name, need.capability, err)
			}
			if !need.want && !errors.Is(err, ErrNotFound) {
				t.Fatalf("%s %s = %v, want ErrNotFound", tc.name, need.capability, err)
			}
		}
	}

	// A person link is a private note: naming the stranger there opens nothing.
	if err := st.AddPersonLink(ctx, owner.ID, idea.ID, stranger.Email); err != nil {
		t.Fatalf("person link: %v", err)
	}
	if _, _, err := st.IdeaAccess(ctx, stranger.ID, idea.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("person link granted access: %v", err)
	}

	// A reader may see comments but not write them; a commenter may.
	if _, err := st.AddIdeaComment(ctx, reader.ID, idea.ID, "nur lesen"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("reader comment = %v, want ErrNotFound", err)
	}
	if _, err := st.AddIdeaComment(ctx, commenter.ID, idea.ID, "mehr Licht"); err != nil {
		t.Fatalf("commenter comment: %v", err)
	}
	comments, err := st.IdeaComments(ctx, reader.ID, idea.ID)
	if err != nil || len(comments) != 1 || comments[0].Body != "mehr Licht" || comments[0].AuthorEmail != commenter.Email {
		t.Fatalf("reader comments = %+v err=%v", comments, err)
	}
	if _, err := st.IdeaComments(ctx, stranger.ID, idea.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stranger comments = %v, want ErrNotFound", err)
	}

	// Granting the same person again replaces the capability of the row.
	if err := st.Grant(ctx, owner.ID, idea.ID, reader.ID, CapabilityEdit); err != nil {
		t.Fatalf("raise capability: %v", err)
	}
	if _, _, err := st.RequireIdeaCapability(ctx, reader.ID, idea.ID, CapabilityEdit); err != nil {
		t.Fatalf("raised capability = %v", err)
	}
	if err := st.Grant(ctx, owner.ID, idea.ID, reader.ID, CapabilityRead); err != nil {
		t.Fatalf("lower capability: %v", err)
	}
	if _, _, err := st.RequireIdeaCapability(ctx, reader.ID, idea.ID, CapabilityEdit); !errors.Is(err, ErrNotFound) {
		t.Fatalf("lowered capability = %v, want ErrNotFound", err)
	}
	if err := st.Grant(ctx, owner.ID, idea.ID, reader.ID, Capability("admin")); !errors.Is(err, ErrInvalidCapability) {
		t.Fatalf("unknown capability = %v, want ErrInvalidCapability", err)
	}
}

func TestListSharedIdeasFollowsActiveGrants(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	owner := testUser(t, st, "owner@example.test")
	other := testUser(t, st, "other@example.test")
	reader := testUser(t, st, "reader@example.test")
	stranger := testUser(t, st, "stranger@example.test")

	first, err := st.CreateIdea(ctx, owner.ID, "Erste", "", "")
	if err != nil {
		t.Fatalf("first idea: %v", err)
	}
	second, err := st.CreateIdea(ctx, other.ID, "Zweite", "", "")
	if err != nil {
		t.Fatalf("second idea: %v", err)
	}
	if err := st.SetTags(ctx, owner.ID, first.ID, []string{"meer"}); err != nil {
		t.Fatalf("tag: %v", err)
	}

	// Without a grant the list stays empty, also for the owners themselves.
	for _, user := range []UserRecord{reader, owner} {
		ideas, err := st.ListSharedIdeas(ctx, user.ID)
		if err != nil || len(ideas) != 0 {
			t.Fatalf("shared ideas of %s = %+v err=%v", user.Email, ideas, err)
		}
	}

	if err := st.Grant(ctx, owner.ID, first.ID, reader.ID, CapabilityRead); err != nil {
		t.Fatalf("grant first: %v", err)
	}
	if err := st.Grant(ctx, other.ID, second.ID, reader.ID, CapabilityRead); err != nil {
		t.Fatalf("grant second: %v", err)
	}
	ideas, err := st.ListSharedIdeas(ctx, reader.ID)
	if err != nil || len(ideas) != 2 {
		t.Fatalf("shared ideas = %+v err=%v", ideas, err)
	}
	// Newest change first; the tags arrive with the list entry.
	if ideas[0].ID != second.ID || ideas[1].ID != first.ID {
		t.Fatalf("shared order = %v, %v", ideas[0].ID, ideas[1].ID)
	}
	if got := ideas[1].Tags; len(got) != 1 || got[0] != "meer" {
		t.Fatalf("shared tags = %v", got)
	}
	if ideas[1].OwnerID != owner.ID {
		t.Fatalf("shared owner = %q", ideas[1].OwnerID)
	}

	if err := st.RevokeGrant(ctx, owner.ID, first.ID, reader.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	ideas, err = st.ListSharedIdeas(ctx, reader.ID)
	if err != nil || len(ideas) != 1 || ideas[0].ID != second.ID {
		t.Fatalf("after revoke = %+v err=%v", ideas, err)
	}
	if ideas, err := st.ListSharedIdeas(ctx, stranger.ID); err != nil || len(ideas) != 0 {
		t.Fatalf("stranger shared ideas = %+v err=%v", ideas, err)
	}
}

func TestReaderSharedAssetsHideRedAndYellow(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	owner := testUser(t, st, "owner@example.test")
	idea, err := st.CreateIdea(ctx, owner.ID, "Marker", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	for _, asset := range []Asset{
		{ID: "asset_open", OwnerID: owner.ID, IdeaID: idea.ID, Kind: "image", OriginalName: "offen.jpg", StoredName: "open.jpg", Mime: "image/jpeg", Sha256: "sha-open", CreatedAt: Now()},
		{ID: "asset_red", OwnerID: owner.ID, IdeaID: idea.ID, Kind: "image", OriginalName: "rot.jpg", StoredName: "red.jpg", Mime: "image/jpeg", Sha256: "sha-red", Red: true, CreatedAt: Now()},
		{ID: "asset_yellow", OwnerID: owner.ID, IdeaID: idea.ID, Kind: "image", OriginalName: "gelb.jpg", StoredName: "yellow.jpg", Mime: "image/jpeg", Sha256: "sha-yellow", Yellow: true, CreatedAt: Now()},
	} {
		if _, _, err := st.CreateAsset(ctx, asset); err != nil {
			t.Fatalf("asset %s: %v", asset.ID, err)
		}
	}
	shared, err := st.SharedAssets(ctx, idea.ID)
	if err != nil {
		t.Fatalf("shared assets: %v", err)
	}
	if len(shared) != 1 || shared[0].ID != "asset_open" {
		t.Fatalf("shared assets = %+v", shared)
	}
}

func TestSessionCleanup(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	u := testUser(t, st, "session@example.test")
	if err := st.CreateSession(ctx, "sess_expired", u.ID, "csrf", time.Now().Add(-time.Minute)); err != nil {
		t.Fatalf("create session: %v", err)
	}
	if err := st.CreateSession(ctx, "sess_live", u.ID, "csrf", time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("create session: %v", err)
	}
	if err := st.DeleteExpiredSessions(ctx); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 1 {
		t.Fatalf("expected one live session, got %d", n)
	}
}

func TestExtendSessionOnlyLive(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	u := testUser(t, st, "extend@example.test")
	if err := st.CreateSession(ctx, "sess_live", u.ID, "csrf", time.Now().Add(30*time.Minute)); err != nil {
		t.Fatalf("create live session: %v", err)
	}
	if err := st.CreateSession(ctx, "sess_dead", u.ID, "csrf", time.Now().Add(-time.Minute)); err != nil {
		t.Fatalf("create expired session: %v", err)
	}

	expires := time.Now().Add(2 * time.Hour)
	if ok, err := st.ExtendSession(ctx, "sess_live", expires); err != nil || !ok {
		t.Fatalf("live session must be extended: ok=%v err=%v", ok, err)
	}
	var stored string
	if err := st.DB.QueryRow(`SELECT expires_at FROM sessions WHERE id = ?`, "sess_live").Scan(&stored); err != nil {
		t.Fatalf("read expiry: %v", err)
	}
	if stored != FormatTime(expires) {
		t.Fatalf("stored expiry = %q, want %q", stored, FormatTime(expires))
	}

	if ok, err := st.ExtendSession(ctx, "sess_dead", expires); err != nil || ok {
		t.Fatalf("expired session must not be extended: ok=%v err=%v", ok, err)
	}
}

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func TestPublicationTokenRevocationExpiryAndRed(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	u := testUser(t, st, "pub@example.test")
	board, err := st.CreateBoard(ctx, u.ID, "", "Board", "")
	if err != nil {
		t.Fatalf("board: %v", err)
	}

	pub, err := st.CreatePublication(ctx, "pub_test", u.ID, board.ID, `{"title":"x"}`, "", "", map[string]string{})
	if err != nil {
		t.Fatalf("publication: %v", err)
	}
	if _, err := st.CreateShareLink(ctx, u.ID, pub.ID, tokenHash("tok")); err != nil {
		t.Fatalf("share link: %v", err)
	}
	if _, err := st.PublicationByToken(ctx, tokenHash("tok")); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if err := st.RevokePublication(ctx, u.ID, pub.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if _, err := st.PublicationByToken(ctx, tokenHash("tok")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoked token must not resolve, got %v", err)
	}

	expired, err := st.CreatePublication(ctx, "pub_expired", u.ID, board.ID, `{}`, "",
		FormatTime(time.Now().Add(-time.Hour)), map[string]string{})
	if err != nil {
		t.Fatalf("expired publication: %v", err)
	}
	if _, err := st.CreateShareLink(ctx, u.ID, expired.ID, tokenHash("tok-expired")); err != nil {
		t.Fatalf("share link: %v", err)
	}
	if _, err := st.PublicationByToken(ctx, tokenHash("tok-expired")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired token must not resolve, got %v", err)
	}

	idea, err := st.CreateIdea(ctx, u.ID, "Bild", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	asset := Asset{
		ID: "asset_red", OwnerID: u.ID, IdeaID: idea.ID, Kind: "image",
		OriginalName: "bild.jpg", StoredName: "abcd.jpg", Mime: "image/jpeg",
		Sha256: "abcd", Red: true, CreatedAt: Now(),
	}
	if _, _, err := st.CreateAsset(ctx, asset); err != nil {
		t.Fatalf("asset: %v", err)
	}
	red, err := st.CreatePublication(ctx, "pub_red", u.ID, board.ID, `{}`, "", "", map[string]string{})
	if err != nil {
		t.Fatalf("red publication: %v", err)
	}
	if _, err := st.DB.Exec(`INSERT INTO publication_assets (publication_id, asset_id, derivative_name) VALUES (?, ?, ?)`,
		red.ID, asset.ID, "abcd.jpg.jpg"); err != nil {
		t.Fatalf("publication asset: %v", err)
	}
	if _, err := st.CreateShareLink(ctx, u.ID, red.ID, tokenHash("tok-red")); err != nil {
		t.Fatalf("share link: %v", err)
	}
	if _, err := st.PublicationByToken(ctx, tokenHash("tok-red")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a later red mark must kill the stand, got %v", err)
	}
}

func TestPublicationBlockedWhenAssetDeleted(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	u := testUser(t, st, "deleted@example.test")
	board, err := st.CreateBoard(ctx, u.ID, "", "Board", "")
	if err != nil {
		t.Fatalf("board: %v", err)
	}
	idea, err := st.CreateIdea(ctx, u.ID, "Bild", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	asset := Asset{
		ID: "asset_gone", OwnerID: u.ID, IdeaID: idea.ID, Kind: "image",
		OriginalName: "bild.jpg", StoredName: "gone.jpg", Mime: "image/jpeg",
		Sha256: "gone", CreatedAt: Now(),
	}
	if _, _, err := st.CreateAsset(ctx, asset); err != nil {
		t.Fatalf("asset: %v", err)
	}
	pub, err := st.CreatePublication(ctx, "pub_gone", u.ID, board.ID, `{}`, "", "",
		map[string]string{asset.ID: "gone.jpg.jpg"})
	if err != nil {
		t.Fatalf("publication: %v", err)
	}
	if _, err := st.CreateShareLink(ctx, u.ID, pub.ID, tokenHash("tok-gone")); err != nil {
		t.Fatalf("share link: %v", err)
	}
	if _, err := st.PublicationByToken(ctx, tokenHash("tok-gone")); err != nil {
		t.Fatalf("resolve before deletion: %v", err)
	}

	if _, err := st.DeleteAsset(ctx, u.ID, asset.ID); err != nil {
		t.Fatalf("delete asset: %v", err)
	}
	if blocked, err := st.PublicationBlocked(ctx, pub.ID); err != nil || !blocked {
		t.Fatalf("a deleted asset must block its old stand: blocked=%v err=%v", blocked, err)
	}
	if _, err := st.PublicationByToken(ctx, tokenHash("tok-gone")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted asset must kill the token, got %v", err)
	}
	// The frozen dependency stays for the audit even after the asset row is gone.
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM publication_assets WHERE publication_id = ?`, pub.ID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("publication dependency = %d, err=%v", n, err)
	}
}

func TestInvitationSelectionsStayPerRecipientAndStand(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	alice := testUser(t, st, "alice-invite@example.test")
	bob := testUser(t, st, "bob-invite@example.test")
	idea, err := st.CreateIdea(ctx, alice.ID, "Strand", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	asset := Asset{
		ID: "asset_invite", OwnerID: alice.ID, IdeaID: idea.ID, Kind: "image",
		OriginalName: "strand.jpg", StoredName: "strand.jpg", Mime: "image/jpeg",
		Sha256: "invite-sha", CreatedAt: Now(),
	}
	if _, _, err := st.CreateAsset(ctx, asset); err != nil {
		t.Fatalf("asset: %v", err)
	}
	board1, err := st.CreateBoard(ctx, alice.ID, "", "Stand eins", "")
	if err != nil {
		t.Fatalf("board 1: %v", err)
	}
	board2, err := st.CreateBoard(ctx, alice.ID, "", "Stand zwei", "")
	if err != nil {
		t.Fatalf("board 2: %v", err)
	}
	pub1, err := st.CreatePublication(ctx, "pub_invite_1", alice.ID, board1.ID, `{"title":"eins"}`, "", "",
		map[string]string{asset.ID: "strand.jpg.jpg"})
	if err != nil {
		t.Fatalf("publication 1: %v", err)
	}
	pub2, err := st.CreatePublication(ctx, "pub_invite_2", alice.ID, board2.ID, `{"title":"zwei"}`, "", "",
		map[string]string{asset.ID: "strand.jpg.jpg"})
	if err != nil {
		t.Fatalf("publication 2: %v", err)
	}

	invA, err := st.CreateInvitation(ctx, alice.ID, pub1.ID, tokenHash("invite-a"), "anna@example.test", "Anna")
	if err != nil {
		t.Fatalf("invitation A: %v", err)
	}
	invB, err := st.CreateInvitation(ctx, alice.ID, pub1.ID, tokenHash("invite-b"), "ben@example.test", "Ben")
	if err != nil {
		t.Fatalf("invitation B: %v", err)
	}
	invC, err := st.CreateInvitation(ctx, alice.ID, pub2.ID, tokenHash("invite-c"), "clara@example.test", "Clara")
	if err != nil {
		t.Fatalf("invitation C: %v", err)
	}
	// A publication of another account cannot be invited to.
	if _, err := st.CreateInvitation(ctx, bob.ID, pub1.ID, tokenHash("invite-foreign"), "", "Fremd"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign invitation = %v, want not found", err)
	}

	gotA, gotPubA, err := st.InvitationByToken(ctx, tokenHash("invite-a"))
	if err != nil || gotA.ID != invA.ID || gotPubA.ID != pub1.ID {
		t.Fatalf("invitation A resolves to %q/%q, err=%v", gotA.ID, gotPubA.ID, err)
	}

	if err := st.UpsertInvitationSelection(ctx, invA.ID, pub1.ID, asset.ID, true, "Warmes Licht"); err != nil {
		t.Fatalf("save A: %v", err)
	}
	// The same asset on another stand is not part of A's stand.
	if err := st.UpsertInvitationSelection(ctx, invA.ID, pub2.ID, asset.ID, true, "fremd"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-stand save = %v, want not found", err)
	}

	selA, err := st.InvitationSelections(ctx, invA.ID)
	if err != nil || len(selA) != 1 || !selA[0].Favorite || selA[0].Note != "Warmes Licht" {
		t.Fatalf("selections A = %+v, err=%v", selA, err)
	}
	// Two guests of one stand never see each other's decisions.
	if selB, err := st.InvitationSelections(ctx, invB.ID); err != nil || len(selB) != 0 {
		t.Fatalf("selections B = %+v, err=%v", selB, err)
	}
	// Nor does a guest of another stand with the same asset.
	if selC, err := st.InvitationSelections(ctx, invC.ID); err != nil || len(selC) != 0 {
		t.Fatalf("selections C = %+v, err=%v", selC, err)
	}

	feedback, err := st.Invitations(ctx, alice.ID, pub1.ID)
	if err != nil || len(feedback) != 2 {
		t.Fatalf("feedback = %+v, err=%v", feedback, err)
	}
	for _, entry := range feedback {
		switch entry.Invitation.ID {
		case invA.ID:
			if len(entry.Selections) != 1 || entry.Selections[0].Note != "Warmes Licht" {
				t.Fatalf("owner feedback A = %+v", entry)
			}
		case invB.ID:
			if len(entry.Selections) != 0 {
				t.Fatalf("owner feedback B leaked A's decision: %+v", entry)
			}
		default:
			t.Fatalf("unexpected invitation in feedback: %+v", entry)
		}
	}
	if _, err := st.Invitations(ctx, bob.ID, pub1.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign feedback = %v, want not found", err)
	}

	// Revoking the stand also ends its invitations; the other stand stays.
	if err := st.RevokePublication(ctx, alice.ID, pub1.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if _, _, err := st.InvitationByToken(ctx, tokenHash("invite-a")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoked invitation = %v, want not found", err)
	}
	if _, _, err := st.InvitationByToken(ctx, tokenHash("invite-c")); err != nil {
		t.Fatalf("other stand's invitation = %v", err)
	}
}

func TestJobCountsArePerOwnerAndKind(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	alice := testUser(t, st, "counts-alice@example.test")
	bob := testUser(t, st, "counts-bob@example.test")

	first, err := st.EnqueueJob(ctx, alice.ID, "ai-variant", "count-a1", map[string]string{})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	second, err := st.EnqueueJob(ctx, alice.ID, "ai-variant", "count-a2", map[string]string{})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if _, err := st.EnqueueJob(ctx, bob.ID, "ai-variant", "count-b1", map[string]string{}); err != nil {
		t.Fatalf("enqueue bob: %v", err)
	}
	if _, err := st.EnqueueJob(ctx, alice.ID, "link-import", "count-a3", map[string]string{}); err != nil {
		t.Fatalf("enqueue other kind: %v", err)
	}

	if n, err := st.CountOpenJobs(ctx, alice.ID, "ai-variant"); err != nil || n != 2 {
		t.Fatalf("alice open = %d err=%v, want 2", n, err)
	}
	if n, err := st.CountOpenJobs(ctx, bob.ID, "ai-variant"); err != nil || n != 1 {
		t.Fatalf("bob open = %d err=%v, want 1", n, err)
	}

	// Running jobs stay open, finished ones leave.
	if _, err := st.DB.Exec(`UPDATE jobs SET status = 'running' WHERE id = ?`, first.ID); err != nil {
		t.Fatalf("run job: %v", err)
	}
	if n, _ := st.CountOpenJobs(ctx, alice.ID, "ai-variant"); n != 2 {
		t.Fatalf("a running job must count as open, got %d", n)
	}
	claimed, err := st.ClaimJob(ctx, time.Minute)
	if err != nil || claimed.ID != second.ID {
		t.Fatalf("claim second = %+v err=%v", claimed, err)
	}
	if err := st.CompleteJob(ctx, claimed.ID, claimed.Attempts); err != nil {
		t.Fatalf("complete: %v", err)
	}
	if n, _ := st.CountOpenJobs(ctx, alice.ID, "ai-variant"); n != 1 {
		t.Fatalf("after completion open = %d, want 1", n)
	}

	// The window counts every status by creation time and names the oldest.
	since := time.Now().Add(-time.Hour)
	n, oldest, err := st.CountJobsSince(ctx, alice.ID, "ai-variant", since)
	if err != nil || n != 2 {
		t.Fatalf("alice in window = %d err=%v, want 2", n, err)
	}
	if oldest.IsZero() || !oldest.After(since) {
		t.Fatalf("oldest = %v, want inside the window", oldest)
	}
	if _, err := st.DB.Exec(`UPDATE jobs SET created_at = ? WHERE id = ?`,
		FormatTime(time.Now().Add(-2*time.Hour)), first.ID); err != nil {
		t.Fatalf("age job: %v", err)
	}
	n, _, err = st.CountJobsSince(ctx, alice.ID, "ai-variant", since)
	if err != nil || n != 1 {
		t.Fatalf("after ageing = %d err=%v, want 1", n, err)
	}
	// Bob's job never counts into Alice's window and vice versa.
	if n, _, err := st.CountJobsSince(ctx, bob.ID, "ai-variant", since); err != nil || n != 1 {
		t.Fatalf("bob in window = %d err=%v, want 1", n, err)
	}
}

func TestOpenJobByDedupe(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	owner := testUser(t, st, "open-owner@example.test")
	other := testUser(t, st, "open-other@example.test")

	job, err := st.EnqueueJob(ctx, owner.ID, "ai-variant", "open-key", map[string]string{})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	open, err := st.OpenJobByDedupe(ctx, owner.ID, "open-key")
	if err != nil || open.ID != job.ID {
		t.Fatalf("open by dedupe = %+v err=%v", open, err)
	}
	// A dedupe key is owner-scoped.
	if _, err := st.OpenJobByDedupe(ctx, other.ID, "open-key"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign dedupe key = %v, want ErrNotFound", err)
	}
	// Only pending or running jobs are open.
	claimed, err := st.ClaimJob(ctx, time.Minute)
	if err != nil || claimed.ID != job.ID {
		t.Fatalf("claim = %+v err=%v", claimed, err)
	}
	if err := st.CompleteJob(ctx, claimed.ID, claimed.Attempts); err != nil {
		t.Fatalf("complete: %v", err)
	}
	if _, err := st.OpenJobByDedupe(ctx, owner.ID, "open-key"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("finished job = %v, want ErrNotFound", err)
	}
}

// An idea owns its AI results: deleting it cascades to ai_results, so no
// orphan row survives and nothing stays reachable by the old idea ID.
func TestDeleteIdeaRemovesAIResults(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	owner := testUser(t, st, "delete-ai-owner@example.test")
	other := testUser(t, st, "delete-ai-other@example.test")
	idea, err := st.CreateIdea(ctx, owner.ID, "Mit Ergebnis", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	rev, err := st.IdeaRevision(ctx, owner.ID, idea.ID)
	if err != nil {
		t.Fatalf("revision: %v", err)
	}
	if err := st.SaveAIResultOnce(ctx, owner.ID, idea.ID, rev, "summary", `{"summary":"kurz"}`); err != nil {
		t.Fatalf("save result: %v", err)
	}
	countResults := func() int {
		t.Helper()
		var n int
		if err := st.DB.QueryRow(`SELECT COUNT(*) FROM ai_results WHERE idea_id = ?`, idea.ID).Scan(&n); err != nil {
			t.Fatalf("count results: %v", err)
		}
		return n
	}
	if n := countResults(); n != 1 {
		t.Fatalf("ai_results before deletion = %d, want 1", n)
	}

	// A foreign delete is refused and leaves the result in place.
	if err := st.DeleteIdea(ctx, other.ID, idea.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign delete = %v, want ErrNotFound", err)
	}
	if n := countResults(); n != 1 {
		t.Fatalf("foreign delete removed %d results", 1-n)
	}

	if err := st.DeleteIdea(ctx, owner.ID, idea.ID); err != nil {
		t.Fatalf("delete idea: %v", err)
	}
	if n := countResults(); n != 0 {
		t.Fatalf("ai_results after idea deletion = %d, want 0", n)
	}
	if results, err := st.AIResults(ctx, owner.ID, idea.ID); err != nil || len(results) != 0 {
		t.Fatalf("results after deletion = %+v err=%v", results, err)
	}
}
