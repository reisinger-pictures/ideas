package store

import (
	"context"
	"errors"
	"testing"
)

// TestCollectionsAreOwnerScoped: an idea, a collection and its members are
// only reachable through their owner; a foreign account gets ErrNotFound.
func TestCollectionsAreOwnerScoped(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	alice := testUser(t, st, "alice@example.test")
	bob := testUser(t, st, "bob@example.test")
	idea, err := st.CreateIdea(ctx, alice.ID, "Sammlung", "", "")
	if err != nil {
		t.Fatalf("create idea: %v", err)
	}

	c, err := st.CreateCollection(ctx, alice.ID, idea.ID, "Import")
	if err != nil {
		t.Fatalf("create collection: %v", err)
	}
	if _, err := st.CreateCollection(ctx, bob.ID, idea.ID, "Fremd"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign idea = %v, want ErrNotFound", err)
	}
	if _, err := st.Collection(ctx, bob.ID, c.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign collection = %v, want ErrNotFound", err)
	}
	if list, err := st.Collections(ctx, alice.ID, idea.ID); err != nil || len(list) != 1 {
		t.Fatalf("owner collections = %v, %v", list, err)
	}

	stored, _, err := st.CreateAsset(ctx, Asset{
		ID: NewID("asset_"), OwnerID: alice.ID, IdeaID: idea.ID, Kind: "image",
		OriginalName: "bild.jpg", StoredName: "abc.jpg", Mime: "image/jpeg",
		Bytes: 10, Sha256: "abc", CreatedAt: Now(),
	})
	if err != nil {
		t.Fatalf("create asset: %v", err)
	}
	if err := st.AddCollectionAsset(ctx, alice.ID, c.ID, stored.ID); err != nil {
		t.Fatalf("add member: %v", err)
	}
	// Repeating the link is harmless, a foreign one is not allowed.
	if err := st.AddCollectionAsset(ctx, alice.ID, c.ID, stored.ID); err != nil {
		t.Fatalf("repeated add: %v", err)
	}
	if err := st.AddCollectionAsset(ctx, bob.ID, c.ID, stored.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign add = %v, want ErrNotFound", err)
	}
	if assets, err := st.CollectionAssets(ctx, alice.ID, c.ID); err != nil || len(assets) != 1 {
		t.Fatalf("members = %v, %v", assets, err)
	}

	if _, err := st.DeleteCollection(ctx, bob.ID, c.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign delete = %v, want ErrNotFound", err)
	}
	if _, err := st.DeleteCollection(ctx, alice.ID, c.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := st.Collection(ctx, alice.ID, c.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted collection = %v", err)
	}
}

// TestCollectionAssetMustBelongToTheCollectionsIdea: the membership invariant
// is the idea itself, not only the owner. An asset of another idea of the same
// owner is refused like a foreign one.
func TestCollectionAssetMustBelongToTheCollectionsIdea(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	alice := testUser(t, st, "alice@example.test")
	first, err := st.CreateIdea(ctx, alice.ID, "Erste", "", "")
	if err != nil {
		t.Fatalf("first idea: %v", err)
	}
	second, err := st.CreateIdea(ctx, alice.ID, "Zweite", "", "")
	if err != nil {
		t.Fatalf("second idea: %v", err)
	}
	c, err := st.CreateCollection(ctx, alice.ID, first.ID, "Import")
	if err != nil {
		t.Fatalf("create collection: %v", err)
	}
	other := portalAsset(t, st, alice.ID, second.ID, "asset_other_idea")
	if err := st.AddCollectionAsset(ctx, alice.ID, c.ID, other.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("asset of another idea = %v, want ErrNotFound", err)
	}
	// The import provenance is stored per membership and read back.
	sameIdea := portalAsset(t, st, alice.ID, first.ID, "asset_same_idea")
	if err := st.AddImportedCollectionAsset(ctx, alice.ID, c.ID, sameIdea.ID); err != nil {
		t.Fatalf("add imported member: %v", err)
	}
	imported, err := st.CollectionImportedAssetIDs(ctx, alice.ID, c.ID)
	if err != nil || !imported[sameIdea.ID] || imported[other.ID] {
		t.Fatalf("imported members = %v err=%v", imported, err)
	}
	if err := st.AddCollectionAsset(ctx, alice.ID, c.ID, other.ID); err == nil {
		t.Fatal("foreign idea asset was linked")
	}
}
