package api_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/reisinger-pictures/ideas/backend/internal/portal"
)

func (a *testApp) uploadImage(u *testUser, ideaID, name string) string {
	a.t.Helper()
	resp := a.upload(u, ideaID, name, testJPEG(a.t))
	if resp.StatusCode != http.StatusCreated {
		a.t.Fatalf("upload = %d", resp.StatusCode)
	}
	return decode(a.t, resp)["asset"].(map[string]any)["id"].(string)
}

func (a *testApp) createShooting(u *testUser, title string) string {
	a.t.Helper()
	resp := a.jsonRequest(u, http.MethodPost, "/api/shootings", map[string]string{"title": title, "shot_on": "2026-06-01"})
	if resp.StatusCode != http.StatusCreated {
		a.t.Fatalf("create shooting = %d", resp.StatusCode)
	}
	return decode(a.t, resp)["shooting"].(map[string]any)["id"].(string)
}

func TestPortalLinksAreOwnerOnly(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	bob := a.login("bob@example.test")
	ideaID := a.createIdea(alice, "Portal")["id"].(string)
	assetID := a.uploadImage(alice, ideaID, "strand.jpg")
	shootingID := a.createShooting(alice, "Sommer")

	if resp := a.jsonRequest(alice, http.MethodPost, "/api/ideas/"+ideaID+"/shootings", map[string]string{"shooting_id": shootingID}); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("link shooting = %d", resp.StatusCode)
	}
	if resp := a.jsonRequest(alice, http.MethodPost, "/api/ideas/"+ideaID+"/finished-assets", map[string]string{"asset_id": assetID}); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("link finished asset = %d", resp.StatusCode)
	}

	detail := decode(t, a.jsonRequest(alice, http.MethodGet, "/api/ideas/"+ideaID, nil))
	if shootings, ok := detail["shootings"].([]any); !ok || len(shootings) != 1 {
		t.Fatalf("owner shootings = %+v", detail["shootings"])
	}
	if finished, ok := detail["finished_asset_ids"].([]any); !ok || len(finished) != 1 || finished[0] != assetID {
		t.Fatalf("owner finished ids = %+v", detail["finished_asset_ids"])
	}

	// A granted reader sees the idea but none of the portal context.
	if resp := a.jsonRequest(alice, http.MethodPost, "/api/ideas/"+ideaID+"/grants", map[string]string{"email": bob.email}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("grant = %d", resp.StatusCode)
	}
	reader := decode(t, a.jsonRequest(bob, http.MethodGet, "/api/ideas/"+ideaID, nil))
	if reader["role"] != "reader" {
		t.Fatalf("role = %v", reader["role"])
	}
	for _, key := range []string{"shootings", "finished_asset_ids", "handoffs"} {
		if _, exists := reader[key]; exists {
			t.Fatalf("reader received owner field %q: %+v", key, reader[key])
		}
	}

	// Shootings are owner-private: no list, no link, no delete across owners.
	list := decode(t, a.jsonRequest(bob, http.MethodGet, "/api/shootings", nil))
	if shootings := list["shootings"].([]any); len(shootings) != 0 {
		t.Fatalf("foreign shootings = %+v", shootings)
	}
	bobIdea := a.createIdea(bob, "Bobs Idee")["id"].(string)
	if resp := a.jsonRequest(bob, http.MethodPost, "/api/ideas/"+bobIdea+"/shootings", map[string]string{"shooting_id": shootingID}); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign link = %d, want 404", resp.StatusCode)
	}
	if resp := a.jsonRequest(bob, http.MethodDelete, "/api/shootings/"+shootingID, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign delete = %d, want 404", resp.StatusCode)
	}
	// Unlink checks both the idea and the shooting owner; a failed attempt
	// keeps the link.
	bobShootingID := a.createShooting(bob, "Winter")
	if resp := a.jsonRequest(bob, http.MethodDelete, "/api/ideas/"+ideaID+"/shootings/"+shootingID, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign unlink = %d, want 404", resp.StatusCode)
	}
	if resp := a.jsonRequest(alice, http.MethodDelete, "/api/ideas/"+ideaID+"/shootings/"+bobShootingID, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unlink foreign shooting = %d, want 404", resp.StatusCode)
	}
	if shootings := decode(t, a.jsonRequest(alice, http.MethodGet, "/api/ideas/"+ideaID, nil))["shootings"].([]any); len(shootings) != 1 {
		t.Fatalf("failed unlink changed shootings = %+v", shootings)
	}
	if resp := a.jsonRequest(alice, http.MethodDelete, "/api/ideas/"+ideaID+"/shootings/"+shootingID, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("owner unlink = %d, want 204", resp.StatusCode)
	}
	if shootings, ok := decode(t, a.jsonRequest(alice, http.MethodGet, "/api/ideas/"+ideaID, nil))["shootings"].([]any); ok && len(shootings) != 0 {
		t.Fatalf("shootings after unlink = %+v", shootings)
	}
	if resp := a.do(a.newClient(), http.MethodGet, "/api/shootings", nil, nil, ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous shootings = %d, want 401", resp.StatusCode)
	}
}

func TestHandoffAPIRechecksAtDelivery(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	bob := a.login("bob@example.test")
	ideaID := a.createIdea(alice, "Übergabe")["id"].(string)
	assetID := a.uploadImage(alice, ideaID, "strand.jpg")

	if resp := a.jsonRequest(alice, http.MethodPost, "/api/ideas/"+ideaID+"/handoffs", map[string]string{"target": "unbekannt"}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid target = %d, want 400", resp.StatusCode)
	}
	// An unapproved yellow image is blocked until the owner approves it.
	if _, err := a.store.DB.Exec(`UPDATE assets SET yellow = 1 WHERE id = ?`, assetID); err != nil {
		t.Fatalf("mark yellow: %v", err)
	}
	if resp := a.jsonRequest(alice, http.MethodPost, "/api/ideas/"+ideaID+"/handoffs", map[string]string{"target": "website"}); resp.StatusCode != http.StatusConflict {
		t.Fatalf("yellow handoff = %d, want 409", resp.StatusCode)
	}
	if resp := a.jsonRequest(alice, http.MethodPost, "/api/assets/"+assetID+"/yellow-approval", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("yellow approval = %d", resp.StatusCode)
	}
	resp := a.jsonRequest(alice, http.MethodPost, "/api/ideas/"+ideaID+"/handoffs", map[string]string{"target": "website"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("prepare = %d", resp.StatusCode)
	}
	handoffID := decode(t, resp)["handoff"].(map[string]any)["id"].(string)

	// The handoff list is owner-only, like the handoff itself.
	if resp := a.jsonRequest(bob, http.MethodGet, "/api/ideas/"+ideaID+"/handoffs", nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign handoff list = %d, want 404", resp.StatusCode)
	} else {
		resp.Body.Close()
	}

	// A mark that lands after the preparation is checked again.
	if _, err := a.store.DB.Exec(`UPDATE assets SET red = 1 WHERE id = ?`, assetID); err != nil {
		t.Fatalf("mark red: %v", err)
	}
	if resp := a.jsonRequest(bob, http.MethodPost, "/api/handoffs/"+handoffID+"/deliver", nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign deliver = %d, want 404", resp.StatusCode)
	}
	resp = a.jsonRequest(alice, http.MethodPost, "/api/handoffs/"+handoffID+"/deliver", nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("deliver after red = %d, want 409", resp.StatusCode)
	}
	if code := decode(t, resp)["error"]; code != "asset_blocked" {
		t.Fatalf("deliver error = %v", code)
	}
	handoffs := decode(t, a.jsonRequest(alice, http.MethodGet, "/api/ideas/"+ideaID+"/handoffs", nil))["handoffs"].([]any)
	if len(handoffs) != 1 {
		t.Fatalf("handoffs = %+v", handoffs)
	}
	if status := handoffs[0].(map[string]any)["status"]; status != "rejected" {
		t.Fatalf("handoff status = %v, want rejected", status)
	}
	if resp := a.jsonRequest(alice, http.MethodPost, "/api/handoffs/"+handoffID+"/deliver", nil); resp.StatusCode != http.StatusConflict {
		t.Fatalf("second deliver = %d, want 409", resp.StatusCode)
	}
}

func TestHandoffAPIPreparesOnlyOwnMaterial(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	bob := a.login("bob@example.test")
	ideaID := a.createIdea(alice, "Eigene Bilder")["id"].(string)
	assetID := a.uploadImage(alice, ideaID, "eigen.jpg")
	bobIdea := a.createIdea(bob, "Fremde Bilder")["id"].(string)
	bobAsset := a.uploadImage(bob, bobIdea, "fremd.jpg")

	if resp := a.jsonRequest(alice, http.MethodPost, "/api/ideas/"+ideaID+"/handoffs",
		map[string]any{"target": "selection", "asset_ids": []string{bobAsset}}); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign material = %d, want 404", resp.StatusCode)
	}
	resp := a.jsonRequest(alice, http.MethodPost, "/api/ideas/"+ideaID+"/handoffs",
		map[string]any{"target": "selection", "asset_ids": []string{assetID}})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("prepare = %d", resp.StatusCode)
	}
	handoffID := decode(t, resp)["handoff"].(map[string]any)["id"].(string)
	if resp := a.jsonRequest(alice, http.MethodPost, "/api/handoffs/"+handoffID+"/deliver", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("deliver = %d", resp.StatusCode)
	}
	if resp := a.jsonRequest(alice, http.MethodPost, "/api/handoffs/"+handoffID+"/deliver", nil); resp.StatusCode != http.StatusConflict {
		t.Fatalf("second deliver = %d, want 409", resp.StatusCode)
	}
	if resp := a.jsonRequest(alice, http.MethodPost, "/api/handoffs/handoff_missing/deliver", nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown handoff = %d, want 404", resp.StatusCode)
	}
}

func TestShootingCanBeCreatedAndLinkedInOneRequest(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Schnellanlage")["id"].(string)

	if resp := a.jsonRequest(alice, http.MethodPost, "/api/ideas/"+ideaID+"/shootings", map[string]string{"shot_on": "2026-10-02"}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty title = %d, want 400", resp.StatusCode)
	}
	if resp := a.jsonRequest(alice, http.MethodPost, "/api/ideas/"+ideaID+"/shootings", map[string]string{"title": "Herbst", "shot_on": "kein Datum"}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid date = %d, want 400", resp.StatusCode)
	}
	resp := a.jsonRequest(alice, http.MethodPost, "/api/ideas/"+ideaID+"/shootings", map[string]string{"title": "Herbst", "shot_on": "2026-10-02"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create and link = %d, want 201", resp.StatusCode)
	}
	shooting := decode(t, resp)["shooting"].(map[string]any)
	if shooting["title"] != "Herbst" || shooting["shot_on"] != "2026-10-02" {
		t.Fatalf("shooting = %+v", shooting)
	}
	detail := decode(t, a.jsonRequest(alice, http.MethodGet, "/api/ideas/"+ideaID, nil))
	if shootings := detail["shootings"].([]any); len(shootings) != 1 {
		t.Fatalf("linked shootings = %+v", shootings)
	}
}

// recordingTarget is the test double of a follow-up target: it counts what
// actually reached it.
type recordingTarget struct {
	calls int
}

func (r *recordingTarget) Deliver(context.Context, portal.Package) error {
	r.calls++
	return nil
}

func TestBlockedHandoffNeverReachesTheTarget(t *testing.T) {
	rec := &recordingTarget{}
	a := newTestAppTargets(t, map[string]portal.Target{"website": rec})
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Ziel")["id"].(string)
	assetID := a.uploadImage(alice, ideaID, "ziel.jpg")

	prepare := func() string {
		t.Helper()
		resp := a.jsonRequest(alice, http.MethodPost, "/api/ideas/"+ideaID+"/handoffs", map[string]string{"target": "website"})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("prepare = %d", resp.StatusCode)
		}
		return decode(t, resp)["handoff"].(map[string]any)["id"].(string)
	}
	handoffID := prepare()
	if _, err := a.store.DB.Exec(`UPDATE assets SET red = 1 WHERE id = ?`, assetID); err != nil {
		t.Fatalf("mark red: %v", err)
	}
	if resp := a.jsonRequest(alice, http.MethodPost, "/api/handoffs/"+handoffID+"/deliver", nil); resp.StatusCode != http.StatusConflict {
		t.Fatalf("blocked deliver = %d, want 409", resp.StatusCode)
	}
	if rec.calls != 0 {
		t.Fatalf("blocked package reached the target %d times", rec.calls)
	}
	// A fresh handoff after the block is cleared goes through exactly once.
	if _, err := a.store.DB.Exec(`UPDATE assets SET red = 0 WHERE id = ?`, assetID); err != nil {
		t.Fatalf("clear red: %v", err)
	}
	retryID := prepare()
	if resp := a.jsonRequest(alice, http.MethodPost, "/api/handoffs/"+retryID+"/deliver", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("deliver = %d", resp.StatusCode)
	}
	if rec.calls != 1 {
		t.Fatalf("target calls = %d, want 1", rec.calls)
	}
}
