package publication

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reisinger-pictures/ideas/backend/internal/media"
	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

func TestTokenAndHash(t *testing.T) {
	token, err := NewToken()
	if err != nil {
		t.Fatalf("new token: %v", err)
	}
	// 32 random bytes in unpadded base64url.
	if len(token) != 43 {
		t.Fatalf("token length = %d", len(token))
	}
	if strings.ContainsAny(token, "+/=") {
		t.Fatalf("token is not base64url: %q", token)
	}
	h := HashToken(token)
	if len(h) != 64 {
		t.Fatalf("hash length = %d", len(h))
	}
	if h != HashToken(token) {
		t.Fatalf("hash is not deterministic")
	}
	if h == HashToken(token+"x") {
		t.Fatalf("different tokens must hash differently")
	}
	other, err := NewToken()
	if err != nil {
		t.Fatalf("new token: %v", err)
	}
	if other == token {
		t.Fatalf("two tokens are equal")
	}
}

func TestMediaPathRejectsTraversal(t *testing.T) {
	s := &Service{DataDir: "/data"}
	for _, name := range []string{"", ".", "..", "../ideas.db", "a/b.jpg"} {
		if _, err := s.MediaPath("pub_x", name); err == nil {
			t.Errorf("derivative %q must be rejected", name)
		}
	}
	got, err := s.MediaPath("pub_x", "abc.jpg.jpg")
	if err != nil {
		t.Fatalf("valid derivative rejected: %v", err)
	}
	if got != "/data/media/pub/pub_x/abc.jpg.jpg" {
		t.Fatalf("path = %q", got)
	}
}

// raceFixture builds a board with one publishable image. The returned service
// is ready for Publish; a test can install a trigger that flips the asset to
// red at a precise point of the publication transaction.
func raceFixture(t *testing.T) (*Service, *store.Store, string, string, string) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	u, err := st.UpsertUser(ctx, "test", "race@example.test", "race@example.test", "Race")
	if err != nil {
		t.Fatalf("user: %v", err)
	}
	idea, err := st.CreateIdea(ctx, u.ID, "Bild", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	asset := store.Asset{
		ID: "asset_race", OwnerID: u.ID, IdeaID: idea.ID, Kind: "image",
		OriginalName: "bild.jpg", StoredName: "race.jpg", Mime: "image/jpeg",
		Sha256: "race", CreatedAt: store.Now(),
	}
	if _, _, err := st.CreateAsset(ctx, asset); err != nil {
		t.Fatalf("asset: %v", err)
	}
	preview := media.PreviewPath(st.DataDir, asset.StoredName)
	if err := os.MkdirAll(filepath.Dir(preview), 0o750); err != nil {
		t.Fatalf("preview dir: %v", err)
	}
	if err := os.WriteFile(preview, []byte("preview"), 0o600); err != nil {
		t.Fatalf("preview: %v", err)
	}
	board, err := st.CreateBoard(ctx, u.ID, "", "Board", "")
	if err != nil {
		t.Fatalf("board: %v", err)
	}
	if err := st.ReplaceBoardContent(ctx, u.ID, board.ID, nil, nil, []store.Section{{
		Title: "Kapitel", Kind: "gallery",
		Blocks: []store.Block{{Kind: "image", AssetID: asset.ID, Text: "Strandbild"}},
	}}); err != nil {
		t.Fatalf("board content: %v", err)
	}
	return &Service{Store: st, DataDir: st.DataDir, PublicURL: "http://example.test"}, st, u.ID, board.ID, asset.ID
}

// TestPublishRaceRedMark forces the red mark inside the publication
// transaction, once before the asset check and once after it. Both outcomes
// are safe: no live stand and no share link may survive.
func TestPublishRaceRedMark(t *testing.T) {
	ctx := context.Background()

	t.Run("rejects before commit", func(t *testing.T) {
		svc, st, ownerID, boardID, _ := raceFixture(t)
		// Fires after the publication row is written but before its assets are
		// checked, so CreatePublication itself sees the red mark.
		if _, err := st.DB.Exec(`
			CREATE TRIGGER race_red AFTER INSERT ON publications
			BEGIN
				UPDATE assets SET red = 1;
			END;`); err != nil {
			t.Fatalf("trigger: %v", err)
		}
		if _, err := svc.Publish(ctx, ownerID, boardID, "", time.Time{}, "", ""); !errors.Is(err, ErrRedAsset) {
			t.Fatalf("publish with a racing red mark = %v, want ErrRedAsset", err)
		}
		var pubs, links int
		if err := st.DB.QueryRow(`SELECT COUNT(*) FROM publications`).Scan(&pubs); err != nil {
			t.Fatalf("count publications: %v", err)
		}
		if err := st.DB.QueryRow(`SELECT COUNT(*) FROM share_links`).Scan(&links); err != nil {
			t.Fatalf("count share links: %v", err)
		}
		if pubs != 0 || links != 0 {
			t.Fatalf("raced publish left data behind: publications=%d share_links=%d", pubs, links)
		}
	})

	t.Run("revokes after commit", func(t *testing.T) {
		svc, st, ownerID, boardID, assetID := raceFixture(t)
		// Fires when the asset row of the stand is written: the red mark lands
		// after every check but before the commit.
		if _, err := st.DB.Exec(`
			CREATE TRIGGER race_red AFTER INSERT ON publication_assets
			BEGIN
				UPDATE assets SET red = 1 WHERE id = NEW.asset_id;
			END;`); err != nil {
			t.Fatalf("trigger: %v", err)
		}
		// The post-commit race check is generic: red and unapproved yellow
		// both block, so it reports the generic blocked error.
		if _, err := svc.Publish(ctx, ownerID, boardID, "", time.Time{}, "", ""); !errors.Is(err, ErrBlockedAsset) {
			t.Fatalf("publish with a racing red mark = %v, want ErrBlockedAsset", err)
		}
		var revoked, links int
		if err := st.DB.QueryRow(`SELECT COUNT(*) FROM publications WHERE revoked_at IS NOT NULL`).Scan(&revoked); err != nil {
			t.Fatalf("count revoked: %v", err)
		}
		if err := st.DB.QueryRow(`SELECT COUNT(*) FROM share_links`).Scan(&links); err != nil {
			t.Fatalf("count share links: %v", err)
		}
		if revoked != 1 || links != 0 {
			t.Fatalf("raced publish was not revoked: revoked=%d share_links=%d", revoked, links)
		}
		var red int
		if err := st.DB.QueryRow(`SELECT red FROM assets WHERE id = ?`, assetID).Scan(&red); err != nil || red != 1 {
			t.Fatalf("fixture asset red = %d, err=%v", red, err)
		}
		entries, err := os.ReadDir(filepath.Join(st.DataDir, "media", "pub"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("read pub dir: %v", err)
		}
		if len(entries) != 0 {
			t.Fatalf("raced publish kept %d media directories", len(entries))
		}
	})
}
