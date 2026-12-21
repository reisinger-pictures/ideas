package store

import (
	"context"
	"errors"
	"testing"
)

func TestLayoutsAreIsolatedPerAccountAndScreen(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	alice := testUser(t, st, "layout-alice@example.test")
	bob := testUser(t, st, "layout-bob@example.test")

	// Nothing saved yet: every account and screen starts empty.
	for _, owner := range []string{alice.ID, bob.ID} {
		for _, screen := range []string{"desktop", "mobile"} {
			if _, err := st.GetLayout(ctx, owner, screen); !errors.Is(err, ErrNotFound) {
				t.Fatalf("GetLayout(%s, %s) = %v, want ErrNotFound", owner, screen, err)
			}
		}
	}

	saved := LayoutSettings{View: "list", Tile: 2}
	if err := st.SaveLayout(ctx, alice.ID, "desktop", saved); err != nil {
		t.Fatalf("save layout: %v", err)
	}
	got, err := st.GetLayout(ctx, alice.ID, "desktop")
	if err != nil {
		t.Fatalf("get layout: %v", err)
	}
	if got != saved {
		t.Fatalf("layout = %+v, want %+v", got, saved)
	}

	// The other screen class and the other account stay untouched.
	if _, err := st.GetLayout(ctx, alice.ID, "mobile"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("mobile layout = %v, want ErrNotFound", err)
	}
	if _, err := st.GetLayout(ctx, bob.ID, "desktop"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign layout = %v, want ErrNotFound", err)
	}

	// Saving again replaces the row instead of stacking a second one.
	if err := st.SaveLayout(ctx, alice.ID, "desktop", LayoutSettings{View: "grid", Tile: 3}); err != nil {
		t.Fatalf("overwrite layout: %v", err)
	}
	got, err = st.GetLayout(ctx, alice.ID, "desktop")
	if err != nil || got != (LayoutSettings{View: "grid", Tile: 3}) {
		t.Fatalf("overwritten layout = %+v, %v", got, err)
	}
	var rows int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM layouts WHERE owner_id = ?`, alice.ID).Scan(&rows); err != nil {
		t.Fatalf("count layouts: %v", err)
	}
	if rows != 1 {
		t.Fatalf("layout rows = %d, want 1", rows)
	}
}
