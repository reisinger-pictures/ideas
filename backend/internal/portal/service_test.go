package portal

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

func portalStore(t *testing.T) (*store.Store, store.UserRecord, store.Idea) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	owner, err := st.UpsertUser(context.Background(), "test", "owner@example.test", "owner@example.test", "Owner")
	if err != nil {
		t.Fatalf("owner: %v", err)
	}
	idea, err := st.CreateIdea(context.Background(), owner.ID, "Portal", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	return st, owner, idea
}

func portalAsset(t *testing.T, st *store.Store, ownerID, ideaID, id string) store.Asset {
	t.Helper()
	a, _, err := st.CreateAsset(context.Background(), store.Asset{
		ID: id, OwnerID: ownerID, IdeaID: ideaID, Kind: "image",
		OriginalName: id + ".jpg", StoredName: id, Mime: "image/jpeg",
		Sha256: "sha-" + id, CreatedAt: store.Now(),
	})
	if err != nil {
		t.Fatalf("asset %s: %v", id, err)
	}
	return a
}

type recordingTarget struct {
	calls []Package
	err   error
}

func (r *recordingTarget) Deliver(_ context.Context, pkg Package) error {
	r.calls = append(r.calls, pkg)
	return r.err
}

// blockingTarget stops inside Deliver until the test releases it, so a second
// delivery request definitely overlaps the first one.
type blockingTarget struct {
	entered chan struct{}
	release chan struct{}
	calls   int32
}

func (b *blockingTarget) Deliver(_ context.Context, _ Package) error {
	atomic.AddInt32(&b.calls, 1)
	b.entered <- struct{}{}
	<-b.release
	return nil
}

func TestPrepareAndDeliverEachTarget(t *testing.T) {
	for _, target := range TargetNames {
		t.Run(target, func(t *testing.T) {
			ctx := context.Background()
			st, owner, idea := portalStore(t)
			portalAsset(t, st, owner.ID, idea.ID, "asset_one")
			portalAsset(t, st, owner.ID, idea.ID, "asset_two")
			rec := &recordingTarget{}
			svc := &Service{Store: st, Targets: map[string]Target{target: rec}}

			pkg, err := svc.Prepare(ctx, owner.ID, idea.ID, target, nil)
			if err != nil {
				t.Fatalf("prepare: %v", err)
			}
			if pkg.Handoff.Status != "prepared" || len(pkg.Assets) != 2 {
				t.Fatalf("prepared = %+v", pkg)
			}
			if len(rec.calls) != 0 {
				t.Fatal("prepare reached the target")
			}
			delivered, err := svc.Deliver(ctx, owner.ID, pkg.Handoff.ID)
			if err != nil {
				t.Fatalf("deliver: %v", err)
			}
			if delivered.Handoff.Status != "delivered" {
				t.Fatalf("status = %q", delivered.Handoff.Status)
			}
			if len(rec.calls) != 1 || rec.calls[0].Handoff.ID != pkg.Handoff.ID {
				t.Fatalf("target calls = %+v", rec.calls)
			}
			if rec.calls[0].Idea.ID != idea.ID || len(rec.calls[0].Assets) != 2 {
				t.Fatalf("target package = %+v", rec.calls[0])
			}
			if _, err := svc.Deliver(ctx, owner.ID, pkg.Handoff.ID); !errors.Is(err, ErrNotPrepared) {
				t.Fatalf("second deliver = %v, want ErrNotPrepared", err)
			}
			if len(rec.calls) != 1 {
				t.Fatalf("a second delivery reached the target: %+v", rec.calls)
			}
		})
	}
}

// TestConcurrentDeliverReachesTargetOnce: the prepared row is claimed before
// the target runs, so a second request cannot hand the same package over twice.
func TestConcurrentDeliverReachesTargetOnce(t *testing.T) {
	ctx := context.Background()
	st, owner, idea := portalStore(t)
	portalAsset(t, st, owner.ID, idea.ID, "asset_once")
	target := &blockingTarget{entered: make(chan struct{}, 2), release: make(chan struct{})}
	svc := &Service{Store: st, Targets: map[string]Target{TargetWebsite: target}}
	pkg, err := svc.Prepare(ctx, owner.ID, idea.ID, TargetWebsite, nil)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}

	first := make(chan error, 1)
	go func() {
		_, err := svc.Deliver(ctx, owner.ID, pkg.Handoff.ID)
		first <- err
	}()
	<-target.entered // the first delivery owns the handoff and is inside the target

	second := make(chan error, 1)
	go func() {
		_, err := svc.Deliver(ctx, owner.ID, pkg.Handoff.ID)
		second <- err
	}()
	select {
	case err := <-second:
		if !errors.Is(err, ErrNotPrepared) {
			t.Fatalf("second deliver = %v, want ErrNotPrepared", err)
		}
	case <-time.After(5 * time.Second):
		close(target.release)
		t.Fatal("second delivery reached the target")
	}
	close(target.release)
	if err := <-first; err != nil {
		t.Fatalf("first deliver: %v", err)
	}
	if calls := atomic.LoadInt32(&target.calls); calls != 1 {
		t.Fatalf("target calls = %d, want 1", calls)
	}
}

func TestPrepareRejectsBlockedMaterial(t *testing.T) {
	ctx := context.Background()
	st, owner, idea := portalStore(t)
	red := portalAsset(t, st, owner.ID, idea.ID, "asset_red")
	yellow := portalAsset(t, st, owner.ID, idea.ID, "asset_yellow")
	if _, err := st.DB.Exec(`UPDATE assets SET red = 1 WHERE id = ?`, red.ID); err != nil {
		t.Fatalf("mark red: %v", err)
	}
	if _, err := st.DB.Exec(`UPDATE assets SET yellow = 1 WHERE id = ?`, yellow.ID); err != nil {
		t.Fatalf("mark yellow: %v", err)
	}
	rec := &recordingTarget{}
	svc := &Service{Store: st, Targets: map[string]Target{TargetWebsite: rec}}
	for _, id := range []string{red.ID, yellow.ID} {
		if _, err := svc.Prepare(ctx, owner.ID, idea.ID, TargetWebsite, []string{id}); !errors.Is(err, ErrBlockedAsset) {
			t.Fatalf("prepare %s = %v, want ErrBlockedAsset", id, err)
		}
	}
	var handoffs int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM handoffs`).Scan(&handoffs); err != nil {
		t.Fatalf("count: %v", err)
	}
	if handoffs != 0 {
		t.Fatalf("blocked handoffs were stored: %d", handoffs)
	}
	if _, err := st.SetYellowApproved(ctx, owner.ID, yellow.ID, true); err != nil {
		t.Fatalf("approve yellow: %v", err)
	}
	if _, err := svc.Prepare(ctx, owner.ID, idea.ID, TargetWebsite, []string{yellow.ID}); err != nil {
		t.Fatalf("approved yellow prepare: %v", err)
	}
}

func TestDeliverRejectsLaterBlockedAsset(t *testing.T) {
	ctx := context.Background()
	st, owner, idea := portalStore(t)
	asset := portalAsset(t, st, owner.ID, idea.ID, "asset_later")
	rec := &recordingTarget{}
	svc := &Service{Store: st, Targets: map[string]Target{TargetInstagram: rec}}
	pkg, err := svc.Prepare(ctx, owner.ID, idea.ID, TargetInstagram, nil)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if _, err := st.DB.Exec(`UPDATE assets SET red = 1 WHERE id = ?`, asset.ID); err != nil {
		t.Fatalf("mark red: %v", err)
	}
	if _, err := svc.Deliver(ctx, owner.ID, pkg.Handoff.ID); !errors.Is(err, ErrBlockedAsset) {
		t.Fatalf("deliver after red = %v, want ErrBlockedAsset", err)
	}
	if len(rec.calls) != 0 {
		t.Fatalf("blocked package reached the target: %+v", rec.calls)
	}
	h, err := st.Handoff(ctx, owner.ID, pkg.Handoff.ID)
	if err != nil || h.Status != "rejected" || h.Reason != "blocked_asset" {
		t.Fatalf("rejected handoff = %+v err=%v", h, err)
	}
}

func TestPrepareUsesFinishedAssetsAndExplicitSelection(t *testing.T) {
	ctx := context.Background()
	st, owner, idea := portalStore(t)
	first := portalAsset(t, st, owner.ID, idea.ID, "asset_first")
	second := portalAsset(t, st, owner.ID, idea.ID, "asset_second")
	if err := st.LinkFinishedAsset(ctx, owner.ID, idea.ID, second.ID); err != nil {
		t.Fatalf("mark finished: %v", err)
	}
	svc := &Service{Store: st, Targets: map[string]Target{TargetSelection: &recordingTarget{}}}

	pkg, err := svc.Prepare(ctx, owner.ID, idea.ID, TargetSelection, nil)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if len(pkg.Assets) != 1 || pkg.Assets[0].AssetID != second.ID {
		t.Fatalf("default material = %+v, want only the finished image", pkg.Assets)
	}
	pkg, err = svc.Prepare(ctx, owner.ID, idea.ID, TargetSelection, []string{first.ID, first.ID})
	if err != nil {
		t.Fatalf("explicit prepare: %v", err)
	}
	if len(pkg.Assets) != 1 || pkg.Assets[0].AssetID != first.ID {
		t.Fatalf("explicit material = %+v", pkg.Assets)
	}
	if _, err := svc.Prepare(ctx, owner.ID, idea.ID, TargetSelection, []string{"asset_missing"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown asset = %v, want ErrNotFound", err)
	}
}

func TestForeignOwnerCannotPrepareOrDeliver(t *testing.T) {
	ctx := context.Background()
	st, owner, idea := portalStore(t)
	portalAsset(t, st, owner.ID, idea.ID, "asset_owner")
	other, err := st.UpsertUser(ctx, "test", "other@example.test", "other@example.test", "Other")
	if err != nil {
		t.Fatalf("other: %v", err)
	}
	svc := &Service{Store: st, Targets: map[string]Target{TargetSelection: &recordingTarget{}}}
	if _, err := svc.Prepare(ctx, other.ID, idea.ID, TargetSelection, nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("foreign prepare = %v, want ErrNotFound", err)
	}
	pkg, err := svc.Prepare(ctx, owner.ID, idea.ID, TargetSelection, nil)
	if err != nil {
		t.Fatalf("owner prepare: %v", err)
	}
	if _, err := svc.Deliver(ctx, other.ID, pkg.Handoff.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("foreign deliver = %v, want ErrNotFound", err)
	}
}

func TestTargetErrorKeepsHandoffPrepared(t *testing.T) {
	ctx := context.Background()
	st, owner, idea := portalStore(t)
	portalAsset(t, st, owner.ID, idea.ID, "asset_retry")
	rec := &recordingTarget{err: errors.New("target offline")}
	svc := &Service{Store: st, Targets: map[string]Target{TargetWebsite: rec}}
	pkg, err := svc.Prepare(ctx, owner.ID, idea.ID, TargetWebsite, nil)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if _, err := svc.Deliver(ctx, owner.ID, pkg.Handoff.ID); err == nil {
		t.Fatal("target error was swallowed")
	}
	h, err := st.Handoff(ctx, owner.ID, pkg.Handoff.ID)
	if err != nil || h.Status != "prepared" {
		t.Fatalf("handoff after target error = %+v err=%v", h, err)
	}
	rec.err = nil
	if _, err := svc.Deliver(ctx, owner.ID, pkg.Handoff.ID); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if len(rec.calls) != 2 {
		t.Fatalf("target calls = %d, want 2", len(rec.calls))
	}
}

func TestDeliverRejectsRevokedYellowApproval(t *testing.T) {
	ctx := context.Background()
	st, owner, idea := portalStore(t)
	yellow := portalAsset(t, st, owner.ID, idea.ID, "asset_yellow")
	if _, err := st.DB.Exec(`UPDATE assets SET yellow = 1, yellow_approved = 1 WHERE id = ?`, yellow.ID); err != nil {
		t.Fatalf("mark yellow: %v", err)
	}
	rec := &recordingTarget{}
	svc := &Service{Store: st, Targets: map[string]Target{TargetWebsite: rec}}
	pkg, err := svc.Prepare(ctx, owner.ID, idea.ID, TargetWebsite, nil)
	if err != nil {
		t.Fatalf("prepare approved yellow: %v", err)
	}
	// The owner's approval is the only reason it could be handed over;
	// withdrawing it blocks the delivery again.
	if _, err := st.DB.Exec(`UPDATE assets SET yellow_approved = 0 WHERE id = ?`, yellow.ID); err != nil {
		t.Fatalf("withdraw approval: %v", err)
	}
	if _, err := svc.Deliver(ctx, owner.ID, pkg.Handoff.ID); !errors.Is(err, ErrBlockedAsset) {
		t.Fatalf("deliver after withdrawn approval = %v, want ErrBlockedAsset", err)
	}
	if len(rec.calls) != 0 {
		t.Fatalf("blocked package reached the target: %+v", rec.calls)
	}
}
