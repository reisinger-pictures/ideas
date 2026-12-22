package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// visualAsset stores one image with an explicit fingerprint and marks.
func visualAsset(t *testing.T, st *Store, ownerID, ideaID, id, sha, fp string, red, yellow, approved bool) Asset {
	t.Helper()
	a, _, err := st.CreateAsset(context.Background(), Asset{
		ID: id, OwnerID: ownerID, IdeaID: ideaID, Kind: "image",
		OriginalName: id + ".jpg", StoredName: id + ".jpg", Mime: "image/jpeg",
		Width: 32, Height: 24, Sha256: sha, Fingerprint: fp,
		Red: red, Yellow: yellow, YellowApproved: approved,
		CreatedAt: Now(),
	})
	if err != nil {
		t.Fatalf("create asset %s: %v", id, err)
	}
	return a
}

func visualIDs(assets []VisualAsset) []string {
	ids := make([]string, 0, len(assets))
	for _, a := range assets {
		ids = append(ids, a.AssetID)
	}
	slices.Sort(ids)
	return ids
}

// TestVisualIndexHoldsOnlyAllowedMedia pins the index content: red is never
// indexed, yellow only after the owner approved the anonymized preview. A
// stale row for a blocked asset is filtered by every read.
func TestVisualIndexHoldsOnlyAllowedMedia(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	u := testUser(t, st, "index@example.test")
	idea, err := st.CreateIdea(ctx, u.ID, "Hafen", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}

	plain := visualAsset(t, st, u.ID, idea.ID, "asset_plain", "sha-plain", "0123456789abcdef", false, false, false)
	red := visualAsset(t, st, u.ID, idea.ID, "asset_red", "sha-red", "0123456789abcdef", true, false, false)
	yellow := visualAsset(t, st, u.ID, idea.ID, "asset_yellow", "sha-yellow", "fedcba9876543210", false, true, false)
	approved := visualAsset(t, st, u.ID, idea.ID, "asset_approved", "sha-approved", "aaaaaaaaaaaaaaaa", false, true, true)

	got, err := st.VisualIndex(ctx, u.ID)
	if err != nil {
		t.Fatalf("visual index: %v", err)
	}
	want := []string{approved.ID, plain.ID}
	if ids := visualIDs(got); !slices.Equal(ids, want) {
		t.Fatalf("index ids = %v, want %v", ids, want)
	}
	if _, err := st.VisualAsset(ctx, u.ID, red.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("red asset is readable in the index, got %v", err)
	}
	if _, err := st.VisualAsset(ctx, u.ID, yellow.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unapproved yellow asset is readable in the index, got %v", err)
	}

	// Simulate an older index that still names the red asset. The red asset
	// shares the plain fingerprint, so a missing re-check would rank it first.
	if _, err := st.DB.Exec(`INSERT INTO visual_index (asset_id, owner_id, idea_id, fingerprint, indexed_at)
		SELECT id, owner_id, idea_id, fingerprint, ? FROM assets WHERE id = ?`, Now(), red.ID); err != nil {
		t.Fatalf("stale index row: %v", err)
	}
	got, err = st.VisualIndex(ctx, u.ID)
	if err != nil {
		t.Fatalf("visual index after stale row: %v", err)
	}
	if ids := visualIDs(got); !slices.Equal(ids, want) {
		t.Fatalf("a stale index row leaked: %v", ids)
	}
	similar, err := st.SimilarAssets(ctx, u.ID, plain.ID, 64, 10)
	if err != nil {
		t.Fatalf("similar: %v", err)
	}
	if slices.Contains(visualIDs(similar), red.ID) {
		t.Fatalf("red asset appeared in similarity search: %v", visualIDs(similar))
	}

	// The explicit rebuild drops the stale row instead of only hiding it.
	if err := st.ReindexVisualIdea(ctx, u.ID, idea.ID); err != nil {
		t.Fatalf("reindex: %v", err)
	}
	var stale int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM visual_index WHERE asset_id = ?`, red.ID).Scan(&stale); err != nil {
		t.Fatalf("count stale: %v", err)
	}
	if stale != 0 {
		t.Fatalf("stale index row survived the rebuild")
	}
}

// TestDuplicateSuggestionsNeverDelete pins the suggestion contract: exact
// duplicates are reported, blocked copies are not, and nothing is removed.
func TestDuplicateSuggestionsNeverDelete(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	u := testUser(t, st, "dupes@example.test")
	other := testUser(t, st, "dupes-other@example.test")
	first, err := st.CreateIdea(ctx, u.ID, "Erste", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	second, err := st.CreateIdea(ctx, u.ID, "Zweite", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	blockedIdea, err := st.CreateIdea(ctx, u.ID, "Gesperrt", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	foreignIdea, err := st.CreateIdea(ctx, other.ID, "Fremd", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}

	a := visualAsset(t, st, u.ID, first.ID, "asset_a", "sha-same", "0123456789abcdef", false, false, false)
	b := visualAsset(t, st, u.ID, second.ID, "asset_b", "sha-same", "0123456789abcdef", false, false, false)
	visualAsset(t, st, u.ID, blockedIdea.ID, "asset_blocked", "sha-same", "0123456789abcdef", true, false, false)
	visualAsset(t, st, other.ID, foreignIdea.ID, "asset_foreign", "sha-same", "0123456789abcdef", false, false, false)

	groups, err := st.DuplicateSuggestions(ctx, u.ID)
	if err != nil {
		t.Fatalf("duplicates: %v", err)
	}
	if len(groups) != 1 || groups[0].Kind != "identical" {
		t.Fatalf("groups = %+v", groups)
	}
	if ids := visualIDs(groups[0].Assets); !slices.Equal(ids, []string{a.ID, b.ID}) {
		t.Fatalf("duplicate ids = %v, want the two allowed assets", ids)
	}

	// Suggesting is not deleting: all copies, including the blocked one,
	// are still there.
	var count int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM assets`).Scan(&count); err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != 4 {
		t.Fatalf("assets after the suggestion = %d, want 4", count)
	}
}

// TestSimilarAssetsRanksAndStaysScoped pins the ranking and the account
// boundary: only the owner's own allowed images are ranked.
func TestSimilarAssetsRanksAndStaysScoped(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	alice := testUser(t, st, "sim-alice@example.test")
	bob := testUser(t, st, "sim-bob@example.test")
	ideaA, err := st.CreateIdea(ctx, alice.ID, "Allee", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	ideaB, err := st.CreateIdea(ctx, bob.ID, "Allee", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}

	target := visualAsset(t, st, alice.ID, ideaA.ID, "asset_target", "sha-target", "0000000000000000", false, false, false)
	near := visualAsset(t, st, alice.ID, ideaA.ID, "asset_near", "sha-near", "0000000000000001", false, false, false)
	far := visualAsset(t, st, alice.ID, ideaA.ID, "asset_far", "sha-far", "00000000000000ff", false, false, false)
	foreign := visualAsset(t, st, bob.ID, ideaB.ID, "asset_foreign", "sha-foreign", "0000000000000000", false, false, false)

	got, err := st.SimilarAssets(ctx, alice.ID, target.ID, 2, 10)
	if err != nil {
		t.Fatalf("similar: %v", err)
	}
	if ids := visualIDs(got); !slices.Equal(ids, []string{near.ID}) {
		t.Fatalf("similar ids = %v, want only the near image", ids)
	}
	if got[0].Distance != 1 {
		t.Fatalf("distance = %d, want 1", got[0].Distance)
	}

	// The far image is outside the radius, the foreign one is not ours.
	if _, err := st.SimilarAssets(ctx, alice.ID, foreign.ID, 10, 10); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign target = %v, want ErrNotFound", err)
	}
	if ids := visualIDs(mustSimilar(t, st, alice.ID, target.ID, 64)); slices.Contains(ids, foreign.ID) {
		t.Fatalf("foreign asset leaked into the ranking: %v", ids)
	}
	if ids := visualIDs(mustSimilar(t, st, alice.ID, target.ID, 64)); !slices.Contains(ids, far.ID) {
		t.Fatalf("far asset missing from the wide ranking: %v", ids)
	}
}

func mustSimilar(t *testing.T, st *Store, ownerID, assetID string, max int) []VisualAsset {
	t.Helper()
	out, err := st.SimilarAssets(context.Background(), ownerID, assetID, max, 10)
	if err != nil {
		t.Fatalf("similar: %v", err)
	}
	return out
}

// TestRedAssetIsNotFindable pins the negative case: the note of a red image
// never enters the text index and the image never appears in a search answer.
func TestRedAssetIsNotFindable(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	u := testUser(t, st, "search@example.test")
	idea, err := st.CreateIdea(ctx, u.ID, "Quallen", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	red := visualAsset(t, st, u.ID, idea.ID, "asset_red", "sha-red", "ffffffffffffffff", true, false, false)
	if err := st.UpdateAssetComment(ctx, u.ID, idea.ID, red.ID, "Leuchtquallen", "", "", ""); err != nil {
		t.Fatalf("comment: %v", err)
	}
	var text string
	if err := st.DB.QueryRow(`SELECT text FROM idea_search WHERE idea_id = ?`, idea.ID).Scan(&text); err != nil {
		t.Fatalf("search text: %v", err)
	}
	if strings.Contains(text, "Leuchtquallen") {
		t.Fatalf("red asset comment entered the index: %q", text)
	}
	matches, err := st.VisualSearch(ctx, u.ID, "Leuchtquallen", 10)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(matches) != 0 {
		t.Fatalf("red asset was findable: %+v", matches)
	}

	// An allowed image with a note is findable, the blocked one stays out.
	plain := visualAsset(t, st, u.ID, idea.ID, "asset_plain", "sha-plain", "0123456789abcdef", false, false, false)
	if err := st.UpdateAssetComment(ctx, u.ID, idea.ID, plain.ID, "Seesterne", "", "", ""); err != nil {
		t.Fatalf("comment: %v", err)
	}
	matches, err = st.VisualSearch(ctx, u.ID, "Seesterne", 10)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(matches) != 1 || len(matches[0].Assets) != 1 || matches[0].Assets[0].AssetID != plain.ID {
		t.Fatalf("allowed image not found: %+v", matches)
	}
}

// TestYellowApprovalUpdatesBothIndexes pins the only runtime mark change:
// approving adds the image and its note, withdrawing removes both again.
func TestYellowApprovalUpdatesBothIndexes(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	u := testUser(t, st, "yellow@example.test")
	idea, err := st.CreateIdea(ctx, u.ID, "Hafen", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	yellow := visualAsset(t, st, u.ID, idea.ID, "asset_yellow", "sha-yellow", "0123456789abcdef", false, true, false)
	if err := st.UpdateAssetComment(ctx, u.ID, idea.ID, yellow.ID, "Hafenlichter", "", "", ""); err != nil {
		t.Fatalf("comment: %v", err)
	}
	if matches, err := st.VisualSearch(ctx, u.ID, "Hafenlichter", 10); err != nil || len(matches) != 0 {
		t.Fatalf("unapproved yellow = %+v, err %v", matches, err)
	}

	if _, err := st.SetYellowApproved(ctx, u.ID, yellow.ID, true); err != nil {
		t.Fatalf("approve: %v", err)
	}
	index, err := st.VisualIndex(ctx, u.ID)
	if err != nil || len(index) != 1 || index[0].AssetID != yellow.ID {
		t.Fatalf("index after approval = %+v, err %v", index, err)
	}
	if matches, err := st.VisualSearch(ctx, u.ID, "Hafenlichter", 10); err != nil || len(matches) != 1 {
		t.Fatalf("approved yellow search = %+v, err %v", matches, err)
	}

	if _, err := st.SetYellowApproved(ctx, u.ID, yellow.ID, false); err != nil {
		t.Fatalf("withdraw: %v", err)
	}
	if index, err := st.VisualIndex(ctx, u.ID); err != nil || len(index) != 0 {
		t.Fatalf("index after withdrawal = %+v, err %v", index, err)
	}
	if matches, err := st.VisualSearch(ctx, u.ID, "Hafenlichter", 10); err != nil || len(matches) != 0 {
		t.Fatalf("withdrawn yellow search = %+v, err %v", matches, err)
	}
}
