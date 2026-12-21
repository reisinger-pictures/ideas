package api_test

import (
	"net/http"
	"slices"
	"testing"
)

func assetIDs(t *testing.T, entries []any) []string {
	t.Helper()
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		ids = append(ids, entry.(map[string]any)["asset_id"].(string))
	}
	slices.Sort(ids)
	return ids
}

// TestVisualIndexAndSearchAPI covers the owner-facing surface: the index only
// names allowed media, a red mark blocks the image and the similarity target,
// and another account sees nothing.
func TestVisualIndexAndSearchAPI(t *testing.T) {
	app := newTestApp(t)
	alice := app.login("alice@example.test")
	bob := app.login("bob@example.test")
	ideaID := app.createIdea(alice, "Wellen")["id"].(string)

	plain := app.upload(alice, ideaID, "strand.jpg", testJPEG(t))
	if plain.StatusCode != http.StatusCreated {
		t.Fatalf("plain upload = %d", plain.StatusCode)
	}
	plainID := decode(t, plain)["asset"].(map[string]any)["id"].(string)

	red := app.upload(alice, ideaID, "strand-Rot.jpg", testJPEGVariant(t, 10))
	if red.StatusCode != http.StatusCreated {
		t.Fatalf("red upload = %d", red.StatusCode)
	}
	redID := decode(t, red)["asset"].(map[string]any)["id"].(string)

	yellow := app.upload(alice, ideaID, "gelb.jpg", testJPEGWithXMPLabel(t, "Gelb"))
	if yellow.StatusCode != http.StatusCreated {
		t.Fatalf("yellow upload = %d", yellow.StatusCode)
	}
	yellowID := decode(t, yellow)["asset"].(map[string]any)["id"].(string)
	if resp := app.jsonRequest(alice, http.MethodPost, "/api/assets/"+yellowID+"/yellow-approval", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("yellow approval = %d", resp.StatusCode)
	}

	resp := app.do(alice.client, http.MethodGet, "/api/visual-index", nil, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("visual index = %d", resp.StatusCode)
	}
	got := assetIDs(t, decode(t, resp)["entries"].([]any))
	want := []string{plainID, yellowID}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("index ids = %v, want %v", got, want)
	}

	// The title search attaches only allowed images.
	resp = app.do(alice.client, http.MethodGet, "/api/visual-search?q=Wellen", nil, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("visual search = %d", resp.StatusCode)
	}
	matches := decode(t, resp)["matches"].([]any)
	if len(matches) != 1 {
		t.Fatalf("matches = %+v", matches)
	}
	var searched []string
	for _, asset := range matches[0].(map[string]any)["assets"].([]any) {
		searched = append(searched, asset.(map[string]any)["asset_id"].(string))
	}
	slices.Sort(searched)
	if !slices.Equal(searched, want) {
		t.Fatalf("search ids = %v, want %v", searched, want)
	}

	// A red asset is not a similarity target, not even for its owner.
	resp = app.do(alice.client, http.MethodGet, "/api/visual-search?asset="+redID, nil, nil, "")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("red similarity target = %d, want 404", resp.StatusCode)
	}
	resp.Body.Close()
	resp = app.do(alice.client, http.MethodGet, "/api/visual-search", nil, nil, "")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty search = %d, want 400", resp.StatusCode)
	}
	resp.Body.Close()

	// Another account has an empty index and never sees the assets.
	resp = app.do(bob.client, http.MethodGet, "/api/visual-index", nil, nil, "")
	if entries := decode(t, resp)["entries"].([]any); len(entries) != 0 {
		t.Fatalf("foreign index = %+v", entries)
	}
	resp = app.do(bob.client, http.MethodGet, "/api/visual-search?asset="+plainID, nil, nil, "")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign similarity target = %d, want 404", resp.StatusCode)
	}
	resp.Body.Close()

	// The API is authenticated.
	if resp := app.do(app.newClient(), http.MethodGet, "/api/visual-index", nil, nil, ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous index = %d, want 401", resp.StatusCode)
	}
}

// TestDuplicateSuggestionsAPI pins that duplicates are answered as a
// suggestion: both assets and both ideas are still there afterwards.
func TestDuplicateSuggestionsAPI(t *testing.T) {
	app := newTestApp(t)
	alice := app.login("alice@example.test")
	bob := app.login("bob@example.test")
	first := app.createIdea(alice, "Erste")["id"].(string)
	second := app.createIdea(alice, "Zweite")["id"].(string)
	blocked := app.createIdea(alice, "Gesperrt")["id"].(string)

	data := testJPEG(t)
	for _, ideaID := range []string{first, second} {
		if resp := app.upload(alice, ideaID, "gleich.jpg", data); resp.StatusCode != http.StatusCreated {
			t.Fatalf("upload = %d", resp.StatusCode)
		}
	}
	if resp := app.upload(alice, blocked, "gleich-Rot.jpg", data); resp.StatusCode != http.StatusCreated {
		t.Fatalf("red upload = %d", resp.StatusCode)
	}

	resp := app.do(alice.client, http.MethodGet, "/api/duplicates", nil, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("duplicates = %d", resp.StatusCode)
	}
	groups := decode(t, resp)["groups"].([]any)
	if len(groups) != 1 {
		t.Fatalf("groups = %+v, want one", groups)
	}
	group := groups[0].(map[string]any)
	if group["kind"] != "identical" || len(group["assets"].([]any)) != 2 {
		t.Fatalf("group = %+v", group)
	}

	// Nothing was deleted: each idea still owns its image.
	for _, ideaID := range []string{first, second} {
		resp := app.do(alice.client, http.MethodGet, "/api/ideas/"+ideaID, nil, nil, "")
		assets := decode(t, resp)["assets"].([]any)
		if len(assets) != 1 {
			t.Fatalf("idea %s has %d assets after the suggestion", ideaID, len(assets))
		}
	}

	// A foreign account never sees the group.
	resp = app.do(bob.client, http.MethodGet, "/api/duplicates", nil, nil, "")
	if groups := decode(t, resp)["groups"].([]any); len(groups) != 0 {
		t.Fatalf("foreign duplicates = %+v", groups)
	}
}
