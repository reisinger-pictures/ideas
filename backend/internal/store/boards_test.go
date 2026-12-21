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
	if err := st.ReplaceBoardContent(ctx, owner.ID, board.ID, nil, nil, smuggled); !errors.Is(err, ErrNotFound) {
		t.Fatalf("board with a foreign asset = %v, want ErrNotFound", err)
	}
	// A gallery is validated picture by picture, not only by its lead.
	smuggledGallery := []Section{{Blocks: []Block{{Kind: "gallery", AssetIDs: []string{asset.ID, foreignAsset.ID}}}}}
	if err := st.ReplaceBoardContent(ctx, owner.ID, board.ID, nil, nil, smuggledGallery); !errors.Is(err, ErrNotFound) {
		t.Fatalf("gallery with a foreign asset = %v, want ErrNotFound", err)
	}

	// The owner's board is untouched by the failed writes.
	if got, err := st.Board(ctx, owner.ID, board.ID); err != nil || len(got.Sections[0].Blocks) != 0 {
		t.Fatalf("board changed by a foreign write: %+v err=%v", got.Sections, err)
	}
}
