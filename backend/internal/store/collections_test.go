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
