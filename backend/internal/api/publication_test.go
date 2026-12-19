package api_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func (a *testApp) newBoard(u *testUser, ideaID string) string {
	a.t.Helper()
	resp := a.jsonRequest(u, http.MethodPost, "/api/boards", map[string]string{"title": "Moodboard", "idea_id": ideaID})
	if resp.StatusCode != http.StatusCreated {
		a.t.Fatalf("create board = %d", resp.StatusCode)
	}
	return decode(a.t, resp)["board"].(map[string]any)["id"].(string)
}

func (a *testApp) putBoard(u *testUser, boardID string, sections []map[string]any) {
	a.t.Helper()
	resp := a.jsonRequest(u, http.MethodPut, "/api/boards/"+boardID, map[string]any{"sections": sections})
	if resp.StatusCode != http.StatusOK {
		a.t.Fatalf("put board = %d", resp.StatusCode)
	}
	resp.Body.Close()
}

func (a *testApp) publishBoardID(u *testUser, boardID, password string) map[string]any {
	a.t.Helper()
	resp := a.jsonRequest(u, http.MethodPost, "/api/boards/"+boardID+"/publications", map[string]any{"password": password})
	if resp.StatusCode != http.StatusCreated {
		a.t.Fatalf("publish = %d", resp.StatusCode)
	}
	return decode(a.t, resp)
}

// TestPreviewMatchesPublishedPage shows the owner the exact guest page before
// anything is persisted, and proves it equals the page after publishing.
func TestPreviewMatchesPublishedPage(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Vorschau")["id"].(string)
	up := a.upload(alice, ideaID, "strand.jpg", testJPEG(t))
	assetID := decode(t, up)["asset"].(map[string]any)["id"].(string)

	boardID := a.newBoard(alice, ideaID)
	a.putBoard(alice, boardID, []map[string]any{
		{
			"title": "Kapitel", "kind": "gallery",
			"blocks": []map[string]any{
				{"kind": "image", "asset_id": assetID, "text": "Strandbild"},
				{"kind": "text", "text": "Eine Notiz"},
				{"kind": "text", "text": "   "},
			},
		},
		{
			"title": "Ideen", "kind": "list",
			"blocks": []map[string]any{{"kind": "text", "text": "Zweiter Abschnitt"}},
		},
	})

	if resp := a.do(a.newClient(), http.MethodGet, "/api/boards/"+boardID+"/publication-preview", nil, nil, ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous preview = %d", resp.StatusCode)
	}
	bob := a.login("bob@example.test")
	if resp := a.do(bob.client, http.MethodGet, "/api/boards/"+boardID+"/publication-preview", nil, nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign preview = %d", resp.StatusCode)
	}

	resp := a.do(alice.client, http.MethodGet, "/api/boards/"+boardID+"/publication-preview", nil, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("preview = %d", resp.StatusCode)
	}
	previewHTML := body(t, resp)
	ownerMedia := "/api/assets/" + url.PathEscape(assetID) + "/preview"
	if !strings.Contains(previewHTML, ownerMedia) {
		t.Fatalf("preview must use the owner media route %q: %s", ownerMedia, previewHTML)
	}
	if !strings.Contains(previewHTML, "Strandbild") || !strings.Contains(previewHTML, "Zweiter Abschnitt") {
		t.Fatalf("preview is missing content: %s", previewHTML)
	}
	// The preview reads only: no publication and no share link may exist yet.
	var pubs, links int
	if err := a.store.DB.QueryRow(`SELECT COUNT(*) FROM publications`).Scan(&pubs); err != nil {
		t.Fatalf("count publications: %v", err)
	}
	if err := a.store.DB.QueryRow(`SELECT COUNT(*) FROM share_links`).Scan(&links); err != nil {
		t.Fatalf("count share links: %v", err)
	}
	if pubs != 0 || links != 0 {
		t.Fatalf("preview persisted data: publications=%d share_links=%d", pubs, links)
	}
	// The owner PDF preview renders the same content without a publication.
	resp = a.do(alice.client, http.MethodGet, "/api/boards/"+boardID+"/publication-preview.pdf", nil, nil, "")
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(body(t, resp), "%PDF-") {
		t.Fatalf("preview pdf = %d", resp.StatusCode)
	}

	published := a.publishBoardID(alice, boardID, "")
	token := published["token"].(string)
	guest := a.newClient()
	resp = a.do(guest, http.MethodGet, "/p/"+token, nil, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("guest page = %d", resp.StatusCode)
	}
	guestHTML := body(t, resp)

	normalize := func(page string) string {
		page = strings.ReplaceAll(page, ownerMedia, "MEDIA")
		page = strings.ReplaceAll(page, "/p/"+url.PathEscape(token)+"/media/"+url.PathEscape(assetID), "MEDIA")
		page = strings.ReplaceAll(page, "/api/boards/"+url.PathEscape(boardID)+"/publication-preview.pdf", "PDF")
		page = strings.ReplaceAll(page, "/p/"+url.PathEscape(token)+"/pdf", "PDF")
		return page
	}
	if got, want := normalize(previewHTML), normalize(guestHTML); got != want {
		t.Fatalf("preview differs from the published page:\n--- preview ---\n%s\n--- guest ---\n%s", got, want)
	}
}

func TestPublicPDFAfterRevoke(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Widerruf")["id"].(string)
	up := a.upload(alice, ideaID, "bild.jpg", testJPEG(t))
	assetID := decode(t, up)["asset"].(map[string]any)["id"].(string)
	published := a.publishBoard(alice, ideaID, assetID, "")
	token := published["token"].(string)
	pubID := published["publication"].(map[string]any)["id"].(string)

	guest := a.newClient()
	resp := a.do(guest, http.MethodGet, "/p/"+token+"/pdf", nil, nil, "")
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(body(t, resp), "%PDF-") {
		t.Fatalf("public pdf before revoke = %d", resp.StatusCode)
	}
	resp = a.jsonRequest(alice, http.MethodPost, "/api/publications/"+pubID+"/revoke", nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("revoke = %d", resp.StatusCode)
	}
	resp.Body.Close()

	if resp := a.do(guest, http.MethodGet, "/p/"+token+"/pdf", nil, nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("public pdf after revoke = %d", resp.StatusCode)
	}
	if resp := a.do(guest, http.MethodGet, "/p/"+token, nil, nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("public page after revoke = %d", resp.StatusCode)
	}
	if resp := a.do(guest, http.MethodGet, "/p/"+token+"/media/"+assetID, nil, nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("public media after revoke = %d", resp.StatusCode)
	}
}

func TestPublicPageAndMediaStopAfterAssetDeletion(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Löschen")["id"].(string)
	up := a.upload(alice, ideaID, "bild.jpg", testJPEG(t))
	assetID := decode(t, up)["asset"].(map[string]any)["id"].(string)
	token := a.publishBoard(alice, ideaID, assetID, "")["token"].(string)

	guest := a.newClient()
	if resp := a.do(guest, http.MethodGet, "/p/"+token, nil, nil, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("public page before deletion = %d", resp.StatusCode)
	}
	if resp := a.do(guest, http.MethodGet, "/p/"+token+"/media/"+assetID, nil, nil, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("public media before deletion = %d", resp.StatusCode)
	}
	if resp := a.do(guest, http.MethodGet, "/p/"+token+"/pdf", nil, nil, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("public pdf before deletion = %d", resp.StatusCode)
	}

	resp := a.do(alice.client, http.MethodDelete, "/api/assets/"+assetID, nil, alice, "")
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete asset = %d", resp.StatusCode)
	}
	resp.Body.Close()

	if resp := a.do(guest, http.MethodGet, "/p/"+token, nil, nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("deleted asset must kill the public page, got %d", resp.StatusCode)
	}
	if resp := a.do(guest, http.MethodGet, "/p/"+token+"/media/"+assetID, nil, nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("deleted asset must kill public media, got %d", resp.StatusCode)
	}
	if resp := a.do(guest, http.MethodGet, "/p/"+token+"/pdf", nil, nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("deleted asset must kill the public pdf, got %d", resp.StatusCode)
	}
}

func TestOlderSnapshotStaysStable(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Stände")["id"].(string)
	up := a.upload(alice, ideaID, "bild.jpg", testJPEG(t))
	assetID := decode(t, up)["asset"].(map[string]any)["id"].(string)
	boardID := a.newBoard(alice, ideaID)

	a.putBoard(alice, boardID, []map[string]any{{
		"title": "Kapitel", "kind": "gallery",
		"blocks": []map[string]any{
			{"kind": "text", "text": "Erste Fassung"},
			{"kind": "image", "asset_id": assetID, "text": "Altes Bild"},
		},
	}})
	first := a.publishBoardID(alice, boardID, "")
	token1 := first["token"].(string)

	a.putBoard(alice, boardID, []map[string]any{{
		"title": "Kapitel", "kind": "gallery",
		"blocks": []map[string]any{{"kind": "text", "text": "Zweite Fassung"}},
	}})
	second := a.publishBoardID(alice, boardID, "")
	token2 := second["token"].(string)

	guest := a.newClient()
	page1 := body(t, a.do(guest, http.MethodGet, "/p/"+token1, nil, nil, ""))
	if !strings.Contains(page1, "Erste Fassung") || strings.Contains(page1, "Zweite Fassung") {
		t.Fatalf("older snapshot changed: %s", page1)
	}
	if resp := a.do(guest, http.MethodGet, "/p/"+token1+"/media/"+assetID, nil, nil, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("older snapshot media = %d", resp.StatusCode)
	}
	page2 := body(t, a.do(guest, http.MethodGet, "/p/"+token2, nil, nil, ""))
	if !strings.Contains(page2, "Zweite Fassung") || strings.Contains(page2, "Erste Fassung") {
		t.Fatalf("new snapshot is not independent: %s", page2)
	}
}
