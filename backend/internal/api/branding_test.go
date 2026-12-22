package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

// organisation puts a test account into a fresh organisation.
func (a *testApp) organisation(u *testUser, name string) string {
	a.t.Helper()
	org, err := a.store.CreateOrganisation(context.Background(), name)
	if err != nil {
		a.t.Fatalf("create organisation: %v", err)
	}
	if err := a.store.AssignOrganisation(context.Background(), u.id, org.ID); err != nil {
		a.t.Fatalf("assign organisation: %v", err)
	}
	return org.ID
}

func TestBrandingWithoutOrganisationFallsBackToDefaults(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")

	resp := a.jsonRequest(alice, http.MethodGet, "/api/branding", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get branding = %d", resp.StatusCode)
	}
	answer := decode(t, resp)
	if answer["organisation"] != "" {
		t.Fatalf("organisation = %v, want empty", answer["organisation"])
	}
	branding := answer["branding"].(map[string]any)
	if len(branding) != 0 {
		t.Fatalf("default branding = %+v", branding)
	}

	// Saving never invents an organisation.
	resp = a.jsonRequest(alice, http.MethodPut, "/api/branding", map[string]string{"name": "Ohne"})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("put without organisation = %d", resp.StatusCode)
	}
	if err := decode(t, resp)["error"]; err != "no_organisation" {
		t.Fatalf("error = %v", err)
	}

	// The endpoint is account-bound.
	if resp := a.do(a.newClient(), http.MethodGet, "/api/branding", nil, nil, ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous branding = %d", resp.StatusCode)
	}
}

func TestBrandingIsConfigurablePerOrganisation(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	bob := a.login("bob@example.test")
	carol := a.login("carol@example.test")
	ctx := context.Background()
	north, err := a.store.CreateOrganisation(ctx, "Studio Nord")
	if err != nil {
		t.Fatalf("create north: %v", err)
	}
	for _, u := range []*testUser{alice, bob} {
		if err := a.store.AssignOrganisation(ctx, u.id, north.ID); err != nil {
			t.Fatalf("assign north: %v", err)
		}
	}
	south, err := a.store.CreateOrganisation(ctx, "Studio Süd")
	if err != nil {
		t.Fatalf("create south: %v", err)
	}
	if err := a.store.AssignOrganisation(ctx, carol.id, south.ID); err != nil {
		t.Fatalf("assign south: %v", err)
	}

	resp := a.jsonRequest(alice, http.MethodPut, "/api/branding", map[string]string{
		"name": "Studio Nord", "tagline": "Fotografie mit Weitblick", "accent": "#AABBCC",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("put branding = %d", resp.StatusCode)
	}
	resp.Body.Close()

	// bob is a member of the same organisation and sees the same branding.
	answer := decode(t, a.jsonRequest(bob, http.MethodGet, "/api/branding", nil))
	if answer["organisation"] != "Studio Nord" {
		t.Fatalf("bob organisation = %v", answer["organisation"])
	}
	branding := answer["branding"].(map[string]any)
	if branding["name"] != "Studio Nord" || branding["tagline"] != "Fotografie mit Weitblick" || branding["accent"] != "#AABBCC" {
		t.Fatalf("bob branding = %+v", branding)
	}

	// Another organisation stays independent.
	answer = decode(t, a.jsonRequest(carol, http.MethodGet, "/api/branding", nil))
	if answer["organisation"] != "Studio Süd" {
		t.Fatalf("carol organisation = %v", answer["organisation"])
	}
	if branding := answer["branding"].(map[string]any); len(branding) != 0 {
		t.Fatalf("carol branding leaked: %+v", branding)
	}

	// A member of the same organisation can change it for everyone.
	resp = a.jsonRequest(bob, http.MethodPut, "/api/branding", map[string]string{"name": "Nord neu", "accent": "#112233"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bob put branding = %d", resp.StatusCode)
	}
	resp.Body.Close()
	answer = decode(t, a.jsonRequest(alice, http.MethodGet, "/api/branding", nil))
	if got := answer["branding"].(map[string]any); got["name"] != "Nord neu" || got["accent"] != "#112233" || len(got) != 2 {
		t.Fatalf("alice branding after bob = %+v", got)
	}
}

func TestBrandingRejectsInvalidInput(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	a.organisation(alice, "Studio")
	cases := []struct {
		name string
		body map[string]string
		code string
	}{
		{"accent without six digits", map[string]string{"accent": "#12345"}, "invalid_accent"},
		{"accent without hash", map[string]string{"accent": "AABBCC"}, "invalid_accent"},
		{"accent not hex", map[string]string{"accent": "#GGGGGG"}, "invalid_accent"},
		{"name too long", map[string]string{"name": strings.Repeat("N", 121)}, "invalid_input"},
		{"tagline too long", map[string]string{"tagline": strings.Repeat("T", 201)}, "invalid_input"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			resp := a.jsonRequest(alice, http.MethodPut, "/api/branding", c.body)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", resp.StatusCode)
			}
			if err := decode(t, resp)["error"]; err != c.code {
				t.Fatalf("error = %v, want %s", err, c.code)
			}
		})
	}
	// Nothing of a rejected request was stored.
	answer := decode(t, a.jsonRequest(alice, http.MethodGet, "/api/branding", nil))
	if got := answer["branding"].(map[string]any); len(got) != 0 {
		t.Fatalf("rejected branding was stored: %+v", got)
	}
}

func TestPublishedBrandingIsFrozen(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	a.organisation(alice, "Studio Alt")
	ctx := context.Background()
	if _, err := a.store.SaveOrganisationBranding(ctx, alice.id, store.Branding{Name: "Studio Alt", Accent: "#112233"}); err != nil {
		t.Fatalf("save branding: %v", err)
	}
	ideaID := a.createIdea(alice, "Branding")["id"].(string)
	up := a.upload(alice, ideaID, "bild.jpg", testJPEG(t))
	assetID := decode(t, up)["asset"].(map[string]any)["id"].(string)
	boardID := a.newBoard(alice, ideaID)
	a.putBoard(alice, boardID, []map[string]any{{
		"title": "Kapitel", "kind": "gallery",
		"blocks": []map[string]any{{"kind": "image", "asset_id": assetID, "text": "Bild"}},
	}})
	first := a.publishBoardID(alice, boardID, "")
	token := first["token"].(string)

	guest := a.newClient()
	page := body(t, a.do(guest, http.MethodGet, "/p/"+token, nil, nil, ""))
	if !strings.Contains(page, "Studio Alt") || !strings.Contains(page, "--accent: #112233") {
		t.Fatalf("guest page misses the branding: %s", page)
	}

	// A later branding change must not reach the old link.
	if _, err := a.store.SaveOrganisationBranding(ctx, alice.id, store.Branding{Name: "Studio Neu", Accent: "#445566"}); err != nil {
		t.Fatalf("save new branding: %v", err)
	}
	page = body(t, a.do(guest, http.MethodGet, "/p/"+token, nil, nil, ""))
	if !strings.Contains(page, "Studio Alt") || strings.Contains(page, "Studio Neu") {
		t.Fatalf("old link followed the new branding: %s", page)
	}

	// A new publication carries the new branding.
	second := a.publishBoardID(alice, boardID, "")
	page = body(t, a.do(guest, http.MethodGet, "/p/"+second["token"].(string), nil, nil, ""))
	if !strings.Contains(page, "Studio Neu") || strings.Contains(page, "Studio Alt") {
		t.Fatalf("new publication misses the new branding: %s", page)
	}
}
