package store

import (
	"context"
	"errors"
	"testing"
)

func portalAsset(t *testing.T, st *Store, ownerID, ideaID, id string) Asset {
	t.Helper()
	a := Asset{
		ID: id, OwnerID: ownerID, IdeaID: ideaID, Kind: "image",
		OriginalName: id + ".jpg", StoredName: id + ".jpg",
		Mime: "image/jpeg", Sha256: "sha-" + id, CreatedAt: Now(),
	}
	stored, _, err := st.CreateAsset(context.Background(), a)
	if err != nil {
		t.Fatalf("create asset %s: %v", id, err)
	}
	return stored
}

func TestShootingLinksAreOwnerPrivate(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	alice := testUser(t, st, "alice@example.test")
	bob := testUser(t, st, "bob@example.test")
	aliceIdea, err := st.CreateIdea(ctx, alice.ID, "A", "", "")
	if err != nil {
		t.Fatalf("alice idea: %v", err)
	}
	bobIdea, err := st.CreateIdea(ctx, bob.ID, "B", "", "")
	if err != nil {
		t.Fatalf("bob idea: %v", err)
	}
	aliceShooting, err := st.CreateShooting(ctx, alice.ID, "Sommer", "2026-06-01")
	if err != nil {
		t.Fatalf("alice shooting: %v", err)
	}
	bobShooting, err := st.CreateShooting(ctx, bob.ID, "Winter", "")
	if err != nil {
		t.Fatalf("bob shooting: %v", err)
	}
	if err := st.LinkShooting(ctx, alice.ID, aliceIdea.ID, aliceShooting.ID); err != nil {
		t.Fatalf("link own shooting: %v", err)
	}
	linked, err := st.IdeaShootings(ctx, alice.ID, aliceIdea.ID)
	if err != nil || len(linked) != 1 || linked[0].ID != aliceShooting.ID {
		t.Fatalf("linked shootings = %+v err=%v", linked, err)
	}
	// A foreign idea is invisible: no error, no row.
	if got, err := st.IdeaShootings(ctx, bob.ID, aliceIdea.ID); err != nil || len(got) != 0 {
		t.Fatalf("foreign idea shootings = %+v err=%v", got, err)
	}
	if _, err := st.Shooting(ctx, bob.ID, aliceShooting.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign shooting read = %v, want ErrNotFound", err)
	}
	// Neither side may cross the owner boundary.
	if err := st.LinkShooting(ctx, bob.ID, bobIdea.ID, aliceShooting.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("link foreign shooting = %v, want ErrNotFound", err)
	}
	if err := st.LinkShooting(ctx, alice.ID, aliceIdea.ID, bobShooting.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("link foreign owner shooting = %v, want ErrNotFound", err)
	}
	// Unlink checks both sides too and keeps the link on a failed attempt.
	if err := st.UnlinkShooting(ctx, bob.ID, aliceIdea.ID, aliceShooting.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign unlink = %v, want ErrNotFound", err)
	}
	if err := st.UnlinkShooting(ctx, alice.ID, aliceIdea.ID, bobShooting.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unlink foreign shooting = %v, want ErrNotFound", err)
	}
	if got, err := st.IdeaShootings(ctx, alice.ID, aliceIdea.ID); err != nil || len(got) != 1 {
		t.Fatalf("failed unlink changed links = %+v err=%v", got, err)
	}
	// Deleting the shooting removes the private link.
	if err := st.DeleteShooting(ctx, alice.ID, aliceShooting.ID); err != nil {
		t.Fatalf("delete shooting: %v", err)
	}
	if got, err := st.IdeaShootings(ctx, alice.ID, aliceIdea.ID); err != nil || len(got) != 0 {
		t.Fatalf("links after delete = %+v err=%v", got, err)
	}
}

func TestFinishedAssetsStayOwnerScoped(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	alice := testUser(t, st, "alice@example.test")
	bob := testUser(t, st, "bob@example.test")
	idea, err := st.CreateIdea(ctx, alice.ID, "A", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	asset := portalAsset(t, st, alice.ID, idea.ID, "asset_finished")

	if err := st.LinkFinishedAsset(ctx, bob.ID, idea.ID, asset.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign link = %v, want ErrNotFound", err)
	}
	if err := st.LinkFinishedAsset(ctx, alice.ID, idea.ID, asset.ID); err != nil {
		t.Fatalf("link finished: %v", err)
	}
	ids, err := st.FinishedAssetIDs(ctx, alice.ID, idea.ID)
	if err != nil || len(ids) != 1 || ids[0] != asset.ID {
		t.Fatalf("finished ids = %v err=%v", ids, err)
	}
	if ids, err := st.FinishedAssetIDs(ctx, bob.ID, idea.ID); err != nil || len(ids) != 0 {
		t.Fatalf("foreign finished ids = %v err=%v", ids, err)
	}
	if err := st.UnlinkFinishedAsset(ctx, bob.ID, idea.ID, asset.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign unlink = %v, want ErrNotFound", err)
	}
	if err := st.UnlinkFinishedAsset(ctx, alice.ID, idea.ID, asset.ID); err != nil {
		t.Fatalf("unlink finished: %v", err)
	}
}

func TestCreateHandoffRechecksMarks(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	owner := testUser(t, st, "owner@example.test")
	idea, err := st.CreateIdea(ctx, owner.ID, "Handoff", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	open := portalAsset(t, st, owner.ID, idea.ID, "asset_open")
	red := portalAsset(t, st, owner.ID, idea.ID, "asset_red")
	yellow := portalAsset(t, st, owner.ID, idea.ID, "asset_yellow")
	if _, err := st.DB.Exec(`UPDATE assets SET red = 1 WHERE id = ?`, red.ID); err != nil {
		t.Fatalf("mark red: %v", err)
	}
	if _, err := st.DB.Exec(`UPDATE assets SET yellow = 1 WHERE id = ?`, yellow.ID); err != nil {
		t.Fatalf("mark yellow: %v", err)
	}
	handoff := Handoff{ID: NewID("handoff_"), OwnerID: owner.ID, IdeaID: idea.ID, Target: "website"}
	for _, blocked := range []Asset{red, yellow} {
		_, err := st.CreateHandoff(ctx, handoff, []HandoffAsset{{AssetID: blocked.ID, DerivativeName: blocked.StoredName + ".jpg"}})
		if !errors.Is(err, ErrAssetBlocked) {
			t.Fatalf("handoff of %s = %v, want ErrAssetBlocked", blocked.ID, err)
		}
	}
	// The explicit yellow approval opens exactly that asset.
	if _, err := st.SetYellowApproved(ctx, owner.ID, yellow.ID, true); err != nil {
		t.Fatalf("approve yellow: %v", err)
	}
	created, err := st.CreateHandoff(ctx, handoff, []HandoffAsset{
		{AssetID: open.ID, DerivativeName: "open.jpg"},
		{AssetID: yellow.ID, DerivativeName: "yellow.jpg"},
	})
	if err != nil {
		t.Fatalf("create handoff: %v", err)
	}
	if created.Status != "prepared" || len(created.Assets) != 2 {
		t.Fatalf("handoff = %+v", created)
	}
	if blocked, err := st.HandoffBlocked(ctx, owner.ID, created.ID); err != nil || blocked {
		t.Fatalf("fresh handoff blocked = %v err=%v", blocked, err)
	}
	// A foreign owner never sees it.
	if _, err := st.Handoff(ctx, "user_other", created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign handoff = %v, want ErrNotFound", err)
	}
	if _, err := st.SetHandoffStatus(ctx, "user_other", created.ID, "delivered", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign status = %v, want ErrNotFound", err)
	}
}

func TestHandoffBlockedAfterLaterMarkOrDelete(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	owner := testUser(t, st, "owner@example.test")
	idea, err := st.CreateIdea(ctx, owner.ID, "Später gesperrt", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	asset := portalAsset(t, st, owner.ID, idea.ID, "asset_later")
	h, err := st.CreateHandoff(ctx, Handoff{ID: NewID("handoff_"), OwnerID: owner.ID, IdeaID: idea.ID, Target: "selection"},
		[]HandoffAsset{{AssetID: asset.ID, DerivativeName: "later.jpg"}})
	if err != nil {
		t.Fatalf("create handoff: %v", err)
	}
	if blocked, err := st.HandoffBlocked(ctx, owner.ID, h.ID); err != nil || blocked {
		t.Fatalf("blocked before mark = %v err=%v", blocked, err)
	}
	if _, err := st.DB.Exec(`UPDATE assets SET red = 1 WHERE id = ?`, asset.ID); err != nil {
		t.Fatalf("mark red: %v", err)
	}
	if blocked, err := st.HandoffBlocked(ctx, owner.ID, h.ID); err != nil || !blocked {
		t.Fatalf("blocked after red = %v err=%v", blocked, err)
	}
	if _, err := st.DB.Exec(`UPDATE assets SET red = 0 WHERE id = ?`, asset.ID); err != nil {
		t.Fatalf("clear red: %v", err)
	}
	// A deleted asset is gone material and stays blocked.
	if _, err := st.DB.Exec(`DELETE FROM assets WHERE id = ? AND owner_id = ?`, asset.ID, owner.ID); err != nil {
		t.Fatalf("delete asset: %v", err)
	}
	if blocked, err := st.HandoffBlocked(ctx, owner.ID, h.ID); err != nil || !blocked {
		t.Fatalf("blocked after delete = %v err=%v", blocked, err)
	}
}
