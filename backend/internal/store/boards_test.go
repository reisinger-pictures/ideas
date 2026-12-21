package store

import (
	"context"
	"errors"
	"testing"
)

// boardAsset stores one synthetic picture of an idea.
func boardAsset(t *testing.T, st *Store, ownerID, ideaID, id string) Asset {
	t.Helper()
	asset := Asset{
		ID: id, OwnerID: ownerID, IdeaID: ideaID, Kind: "image",
		OriginalName: id + ".jpg", StoredName: id + ".jpg", Mime: "image/jpeg",
		Sha256: id, CreatedAt: Now(),
	}
	if _, _, err := st.CreateAsset(context.Background(), asset); err != nil {
		t.Fatalf("create asset %s: %v", id, err)
	}
	return asset
}

// TestBoardBlockOrderAndKindsRoundTrip proves the ordered block list keeps
// mixed kinds, a gallery's pictures and the per-block display over a reload.
func TestBoardBlockOrderAndKindsRoundTrip(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	owner := testUser(t, st, "board@example.test")
	idea, err := st.CreateIdea(ctx, owner.ID, "Strand", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	first := boardAsset(t, st, owner.ID, idea.ID, "asset_board_1")
	second := boardAsset(t, st, owner.ID, idea.ID, "asset_board_2")
	board, err := st.CreateBoard(ctx, owner.ID, idea.ID, "Sommer", "hero")
	if err != nil {
		t.Fatalf("board: %v", err)
	}

	content := []Section{{
		Title: "Kapitel", Kind: "gallery",
		Blocks: []Block{
			{Kind: "text", Text: "Vorher", Display: "text"},
			{Kind: "image", AssetID: first.ID, Text: "Ein Bild", Display: "single"},
			{Kind: "gallery", AssetIDs: []string{first.ID, second.ID}, Text: "Galerie", Display: "gallery"},
			{Kind: "link", Text: "https://example.test/seite"},
		},
	}}
	if err := st.ReplaceBoardContent(ctx, owner.ID, board.ID, nil, nil, content); err != nil {
		t.Fatalf("replace content: %v", err)
	}
	got, err := st.Board(ctx, owner.ID, board.ID)
	if err != nil {
		t.Fatalf("read board: %v", err)
	}
	blocks := got.Sections[0].Blocks
	if len(blocks) != 4 {
		t.Fatalf("blocks = %d, want 4", len(blocks))
	}
	wantKinds := []string{"text", "image", "gallery", "link"}
	for i, want := range wantKinds {
		if blocks[i].Kind != want {
			t.Fatalf("block %d kind = %q, want %q", i, blocks[i].Kind, want)
		}
	}
	if blocks[1].Display != "single" || blocks[2].Display != "gallery" {
		t.Fatalf("display not kept: %+v", blocks)
	}
	if len(blocks[2].AssetIDs) != 2 || blocks[2].AssetIDs[0] != first.ID || blocks[2].AssetIDs[1] != second.ID {
		t.Fatalf("gallery pictures not kept: %+v", blocks[2].AssetIDs)
	}

	// The list is an order, not a set: sending the same blocks reversed
	// changes the stored order on the next read.
	reversed := []Section{{
		Title: "Kapitel", Kind: "gallery",
		Blocks: []Block{blocks[3], blocks[2], blocks[1], blocks[0]},
	}}
	if err := st.ReplaceBoardContent(ctx, owner.ID, board.ID, nil, nil, reversed); err != nil {
		t.Fatalf("replace reversed: %v", err)
	}
	got, err = st.Board(ctx, owner.ID, board.ID)
	if err != nil {
		t.Fatalf("read reversed board: %v", err)
	}
	for i, want := range []string{"link", "gallery", "image", "text"} {
		if got.Sections[0].Blocks[i].Kind != want {
			t.Fatalf("reversed block %d = %q, want %q", i, got.Sections[0].Blocks[i].Kind, want)
		}
	}
}

// TestBoardWriteIsOwnerScoped proves a foreign account can neither read nor
// change a board, and cannot smuggle in a foreign asset through a block.
func TestBoardWriteIsOwnerScoped(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	owner := testUser(t, st, "owner@example.test")
	other := testUser(t, st, "other@example.test")
	idea, err := st.CreateIdea(ctx, owner.ID, "Strand", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	asset := boardAsset(t, st, owner.ID, idea.ID, "asset_owner")
	board, err := st.CreateBoard(ctx, owner.ID, "", "Board", "")
	if err != nil {
		t.Fatalf("board: %v", err)
	}

	foreign := []Section{{Title: "Fremd", Blocks: []Block{{Kind: "text", Text: "Fremd"}}}}
	if err := st.ReplaceBoardContent(ctx, other.ID, board.ID, nil, nil, foreign); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign replace = %v, want ErrNotFound", err)
	}
	if _, err := st.Board(ctx, other.ID, board.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign read = %v, want ErrNotFound", err)
	}

	// A block may only reference the owner's own picture.
	foreignIdea, err := st.CreateIdea(ctx, other.ID, "Fremd", "", "")
	if err != nil {
		t.Fatalf("foreign idea: %v", err)
	}
	foreignAsset := boardAsset(t, st, other.ID, foreignIdea.ID, "asset_foreign")
	smuggled := []Section{{Blocks: []Block{{Kind: "image", AssetID: foreignAsset.ID}}}}
	if err := st.ReplaceBoardContent(ctx, owner.ID, board.ID, nil, nil, smuggled); !errors.Is(err, ErrBlockAsset) {
		t.Fatalf("board with a foreign asset = %v, want ErrBlockAsset", err)
	}
	// A gallery is validated picture by picture, not only by its lead.
	smuggledGallery := []Section{{Blocks: []Block{{Kind: "gallery", AssetIDs: []string{asset.ID, foreignAsset.ID}}}}}
	if err := st.ReplaceBoardContent(ctx, owner.ID, board.ID, nil, nil, smuggledGallery); !errors.Is(err, ErrBlockAsset) {
		t.Fatalf("gallery with a foreign asset = %v, want ErrBlockAsset", err)
	}

	// The owner's board is untouched by the failed writes.
	if got, err := st.Board(ctx, owner.ID, board.ID); err != nil || len(got.Sections[0].Blocks) != 0 {
		t.Fatalf("board changed by a foreign write: %+v err=%v", got.Sections, err)
	}
}

// TestBoardAssetIDsFallbacks pins the documented read behaviour: an
// unreadable gallery column is no pictures, and a dangling picture id (left by
// an older database, before deletes cleaned the list) still reaches the owner.
func TestBoardAssetIDsFallbacks(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	owner := testUser(t, st, "fallback@example.test")
	idea, err := st.CreateIdea(ctx, owner.ID, "Strand", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	first := boardAsset(t, st, owner.ID, idea.ID, "asset_kept")
	second := boardAsset(t, st, owner.ID, idea.ID, "asset_gone")
	board, err := st.CreateBoard(ctx, owner.ID, idea.ID, "Board", "")
	if err != nil {
		t.Fatalf("board: %v", err)
	}

	// A malformed column must not fail the whole board load.
	if _, err := st.DB.Exec(`INSERT INTO blocks
		(id, section_id, position, kind, text, pinned, display, asset_ids)
		VALUES ('blk_malformed', ?, 0, 'gallery', 'Kaputt', 0, 'gallery', 'not json')`,
		board.Sections[0].ID); err != nil {
		t.Fatalf("insert malformed block: %v", err)
	}
	got, err := st.Board(ctx, owner.ID, board.ID)
	if err != nil {
		t.Fatalf("read board with malformed gallery: %v", err)
	}
	block := got.Sections[0].Blocks[0]
	if block.Display != "gallery" || len(block.AssetIDs) != 0 {
		t.Fatalf("malformed gallery = display %q ids %+v, want gallery and no pictures",
			block.Display, block.AssetIDs)
	}

	// A dangling id stays stored data: the owner reads it, the publication
	// resolves it and skips it (see the publication test).
	if err := st.ReplaceBoardContent(ctx, owner.ID, board.ID, nil, nil, []Section{{
		Blocks: []Block{{Kind: "gallery", AssetIDs: []string{first.ID, second.ID}}},
	}}); err != nil {
		t.Fatalf("replace content: %v", err)
	}
	if _, err := st.DB.Exec(`DELETE FROM assets WHERE id = ?`, second.ID); err != nil {
		t.Fatalf("delete asset behind the store: %v", err)
	}
	got, err = st.Board(ctx, owner.ID, board.ID)
	if err != nil {
		t.Fatalf("read board with a dangling id: %v", err)
	}
	ids := got.Sections[0].Blocks[0].AssetIDs
	if len(ids) != 2 || ids[0] != first.ID || ids[1] != second.ID {
		t.Fatalf("dangling gallery = %+v, want both stored ids", ids)
	}
}

// TestDeleteAssetCleansGalleryIDs proves a normal delete no longer leaves its
// id in the owner's gallery lists.
func TestDeleteAssetCleansGalleryIDs(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	owner := testUser(t, st, "cleanup@example.test")
	idea, err := st.CreateIdea(ctx, owner.ID, "Strand", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	first := boardAsset(t, st, owner.ID, idea.ID, "asset_one")
	second := boardAsset(t, st, owner.ID, idea.ID, "asset_two")
	board, err := st.CreateBoard(ctx, owner.ID, idea.ID, "Board", "")
	if err != nil {
		t.Fatalf("board: %v", err)
	}
	if err := st.ReplaceBoardContent(ctx, owner.ID, board.ID, nil, nil, []Section{{
		Blocks: []Block{{Kind: "gallery", AssetIDs: []string{first.ID, second.ID}}},
	}}); err != nil {
		t.Fatalf("replace content: %v", err)
	}
	if _, err := st.DeleteAsset(ctx, owner.ID, second.ID); err != nil {
		t.Fatalf("delete asset: %v", err)
	}
	got, err := st.Board(ctx, owner.ID, board.ID)
	if err != nil {
		t.Fatalf("read board: %v", err)
	}
	ids := got.Sections[0].Blocks[0].AssetIDs
	if len(ids) != 1 || ids[0] != first.ID {
		t.Fatalf("gallery after the delete = %+v, want only %s", ids, first.ID)
	}
}

// TestDeleteAssetLeavesOtherOwnersGalleryIDs proves the cleanup stays inside
// the deleting owner's boards: a foreign board that names the id in its JSON
// column is not rewritten.
func TestDeleteAssetLeavesOtherOwnersGalleryIDs(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	owner := testUser(t, st, "mine@example.test")
	other := testUser(t, st, "other@example.test")
	idea, err := st.CreateIdea(ctx, owner.ID, "Strand", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	kept := boardAsset(t, st, owner.ID, idea.ID, "asset_kept")
	gone := boardAsset(t, st, owner.ID, idea.ID, "asset_gone")
	mine, err := st.CreateBoard(ctx, owner.ID, idea.ID, "Meins", "")
	if err != nil {
		t.Fatalf("board: %v", err)
	}
	if err := st.ReplaceBoardContent(ctx, owner.ID, mine.ID, nil, nil, []Section{{
		Blocks: []Block{{Kind: "gallery", AssetIDs: []string{kept.ID, gone.ID}}},
	}}); err != nil {
		t.Fatalf("replace content: %v", err)
	}
	foreign, err := st.CreateBoard(ctx, other.ID, "", "Fremd", "")
	if err != nil {
		t.Fatalf("foreign board: %v", err)
	}
	var sectionID string
	if err := st.DB.QueryRow(`SELECT id FROM sections WHERE board_id = ?`, foreign.ID).Scan(&sectionID); err != nil {
		t.Fatalf("foreign section: %v", err)
	}
	if _, err := st.DB.Exec(`
		INSERT INTO blocks (id, section_id, position, kind, asset_ids)
		VALUES ('blk_foreign', ?, 0, 'gallery', ?)`, sectionID, `["`+gone.ID+`"]`); err != nil {
		t.Fatalf("foreign block: %v", err)
	}

	if _, err := st.DeleteAsset(ctx, owner.ID, gone.ID); err != nil {
		t.Fatalf("delete asset: %v", err)
	}
	mineAfter, err := st.Board(ctx, owner.ID, mine.ID)
	if err != nil {
		t.Fatalf("read board: %v", err)
	}
	ids := mineAfter.Sections[0].Blocks[0].AssetIDs
	if len(ids) != 1 || ids[0] != kept.ID {
		t.Fatalf("owner gallery after the delete = %+v, want only %s", ids, kept.ID)
	}
	var raw string
	if err := st.DB.QueryRow(`SELECT asset_ids FROM blocks WHERE id = 'blk_foreign'`).Scan(&raw); err != nil {
		t.Fatalf("read foreign block: %v", err)
	}
	if raw != `["`+gone.ID+`"]` {
		t.Fatalf("foreign gallery was rewritten to %q", raw)
	}
}

// TestReplaceBoardContentValidatesDisplayAndGallery is the store-side guard
// behind the API: a display outside the editor's set and a gallery over four
// pictures never reach the database.
func TestReplaceBoardContentValidatesDisplayAndGallery(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	owner := testUser(t, st, "validate@example.test")
	idea, err := st.CreateIdea(ctx, owner.ID, "Strand", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	asset := boardAsset(t, st, owner.ID, idea.ID, "asset_validate")
	board, err := st.CreateBoard(ctx, owner.ID, "", "Board", "")
	if err != nil {
		t.Fatalf("board: %v", err)
	}
	five := []string{asset.ID, asset.ID, asset.ID, asset.ID, asset.ID}
	for name, sections := range map[string][]Section{
		"display":  {{Blocks: []Block{{Kind: "image", AssetID: asset.ID, Display: "fullscreen"}}}},
		"gallery":  {{Blocks: []Block{{Kind: "gallery", AssetIDs: five}}}},
		"empty id": {{Blocks: []Block{{Kind: "gallery", AssetIDs: []string{""}}}}},
	} {
		if err := st.ReplaceBoardContent(ctx, owner.ID, board.ID, nil, nil, sections); err == nil {
			t.Fatalf("%s: invalid block list was stored", name)
		}
	}
	if err := st.ReplaceBoardContent(ctx, owner.ID, board.ID, nil, nil, []Section{{
		Blocks: []Block{{Kind: "image", AssetID: asset.ID, Display: "text"}},
	}}); err != nil {
		t.Fatalf("valid display rejected: %v", err)
	}
}
