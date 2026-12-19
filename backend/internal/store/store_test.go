package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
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
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&n); err != nil {
		t.Fatalf("migration table: %v", err)
	}
	if n < 2 {
		t.Fatalf("expected at least two applied migrations, got %d", n)
	}
	if _, err := filepath.Abs(st.DataDir); err != nil {
		t.Fatalf("data dir: %v", err)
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
	if err := st.CompleteJob(ctx, first.ID); err != nil {
		t.Fatalf("complete: %v", err)
	}
	if _, err := st.ClaimJob(ctx, time.Minute); !errors.Is(err, ErrNotFound) {
		t.Fatalf("completed job must not be claimed, got %v", err)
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
	if err := st.CreateAsset(ctx, asset); err != nil {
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
