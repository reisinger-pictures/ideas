package api_test

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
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
// TestDeletingABoardRemovesPublicationDerivatives pins the retention side of a
// board delete: the database rows cascade, the rendered images must not stay.
func TestDeletingABoardRemovesPublicationDerivatives(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Aufräumen")["id"].(string)
	up := a.upload(alice, ideaID, "strand.jpg", testJPEG(t))
	assetID := decode(t, up)["asset"].(map[string]any)["id"].(string)
	boardID := a.newBoard(alice, ideaID)
	a.putBoard(alice, boardID, []map[string]any{{
		"title": "Kapitel", "kind": "gallery",
		"blocks": []map[string]any{{"kind": "image", "asset_id": assetID}},
	}})
	pub := a.publishBoardID(alice, boardID, "")
	pubID := pub["publication"].(map[string]any)["id"].(string)
	dir := filepath.Join(a.store.DataDir, "media", "pub", pubID)
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("publication derivatives missing before delete: %v", err)
	}
	resp := a.jsonRequest(alice, http.MethodDelete, "/api/boards/"+boardID, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete board = %d", resp.StatusCode)
	}
	resp.Body.Close()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("publication derivatives left behind: %v", err)
	}
}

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

func TestGuestPageFollowsTemplateAndKeepsAltDistinct(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Vorlagen")["id"].(string)
	up := a.upload(alice, ideaID, "strand.jpg", testJPEG(t))
	assetID := decode(t, up)["asset"].(map[string]any)["id"].(string)
	boardID := a.newBoard(alice, ideaID)

	resp := a.jsonRequest(alice, http.MethodPut, "/api/boards/"+boardID, map[string]any{
		"template": "pairs",
		"sections": []map[string]any{{
			"title": "Kapitel", "kind": "gallery",
			"blocks": []map[string]any{
				{"kind": "image", "asset_id": assetID, "text": "Strandbild"},
				{"kind": "image", "asset_id": assetID},
			},
		}},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("put board = %d", resp.StatusCode)
	}
	resp.Body.Close()

	token := a.publishBoardID(alice, boardID, "")["token"].(string)
	page := body(t, a.do(a.newClient(), http.MethodGet, "/p/"+token, nil, nil, ""))
	if !strings.Contains(page, `class="template-pairs"`) {
		t.Fatalf("guest page ignores the board template: %s", page)
	}
	// A caption is already read by the figcaption, so the image must not
	// repeat it as alt text. An uncaptioned image gets a numbered alt instead:
	// a bare repeated "Bild" would describe every picture the same way.
	if !strings.Contains(page, `alt=""`) {
		t.Fatalf("captioned image repeats its caption as alt text: %s", page)
	}
	if !strings.Contains(page, `alt="Bild 2 im Moodboard"`) {
		t.Fatalf("uncaptioned image has no distinct alt text: %s", page)
	}
}

func TestUnlockPageIsAccessibleAndThemeAware(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Geschützt")["id"].(string)
	up := a.upload(alice, ideaID, "bild.jpg", testJPEG(t))
	assetID := decode(t, up)["asset"].(map[string]any)["id"].(string)
	token := a.publishBoard(alice, ideaID, assetID, "geheim")["token"].(string)

	guest := a.newClient()
	page := body(t, a.do(guest, http.MethodGet, "/p/"+token, nil, nil, ""))
	for _, want := range []string{
		`<label for="unlock-password">Passwort</label>`,
		`id="unlock-password"`,
		`autocomplete="current-password"`,
		// The error color is a theme variable, not a fixed dark red.
		`--danger: #8c1d18`,
		`--danger: #ffb4ab`,
		`color: var(--danger)`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("unlock page misses %q: %s", want, page)
		}
	}

	resp := a.do(guest, http.MethodPost, "/p/"+token+"/unlock",
		strings.NewReader(url.Values{"password": {"falsch"}}.Encode()), nil, "application/x-www-form-urlencoded")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong password = %d", resp.StatusCode)
	}
	failed := body(t, resp)
	for _, want := range []string{
		`aria-invalid="true"`,
		`aria-describedby="unlock-error"`,
		`id="unlock-error"`,
		`role="alert"`,
		"Das Passwort ist nicht korrekt.",
	} {
		if !strings.Contains(failed, want) {
			t.Fatalf("error page misses %q: %s", want, failed)
		}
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

func TestPDFPrintVariants(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Druck")["id"].(string)
	up := a.upload(alice, ideaID, "bild.jpg", testJPEG(t))
	assetID := decode(t, up)["asset"].(map[string]any)["id"].(string)
	published := a.publishBoard(alice, ideaID, assetID, "")
	token := published["token"].(string)
	pubID := published["publication"].(map[string]any)["id"].(string)

	guest := a.newClient()
	cases := []struct {
		name  string
		query string
		box   string
	}{
		{"default a4 portrait", "", "/MediaBox [0 0 595.28 841.89]"},
		{"a5 portrait", "?format=a5", "/MediaBox [0 0 420.94 595.28]"},
		{"a5 landscape", "?format=a5&orientation=landscape", "/MediaBox [0 0 595.28 420.94]"},
		{"letter landscape", "?format=letter&orientation=landscape", "/MediaBox [0 0 792.00 612.00]"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			resp := a.do(guest, http.MethodGet, "/p/"+token+"/pdf"+c.query, nil, nil, "")
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("public pdf = %d", resp.StatusCode)
			}
			if ct := resp.Header.Get("Content-Type"); ct != "application/pdf" {
				t.Fatalf("content type = %q", ct)
			}
			data := body(t, resp)
			if !strings.HasPrefix(data, "%PDF-") || !strings.Contains(data, c.box) {
				t.Fatalf("pdf misses %q", c.box)
			}
		})
	}

	// The owner routes offer the same variants, including the preview.
	resp := a.do(alice.client, http.MethodGet, "/api/publications/"+pubID+"/pdf?format=a5&orientation=landscape", nil, nil, "")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body(t, resp), "/MediaBox [0 0 595.28 420.94]") {
		t.Fatalf("owner publication pdf = %d", resp.StatusCode)
	}
	resp = a.do(alice.client, http.MethodGet, "/api/boards/"+published["publication"].(map[string]any)["board_id"].(string)+"/publication-preview.pdf?format=a5", nil, nil, "")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body(t, resp), "/MediaBox [0 0 420.94 595.28]") {
		t.Fatalf("owner preview pdf = %d", resp.StatusCode)
	}

	// Unknown variants are a client error, not a silently different document.
	for _, query := range []string{"?format=b7", "?orientation=diagonal"} {
		resp := a.do(guest, http.MethodGet, "/p/"+token+"/pdf"+query, nil, nil, "")
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s = %d, want 400", query, resp.StatusCode)
		}
		resp.Body.Close()
	}
}

func TestNewTemplateDoesNotChangeAnOldShareLink(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Vorlagenstand")["id"].(string)
	up := a.upload(alice, ideaID, "bild.jpg", testJPEG(t))
	assetID := decode(t, up)["asset"].(map[string]any)["id"].(string)
	boardID := a.newBoard(alice, ideaID)
	sections := []map[string]any{{
		"title": "Kapitel", "kind": "gallery",
		"blocks": []map[string]any{{"kind": "image", "asset_id": assetID, "text": "Strandbild"}},
	}}
	a.putBoard(alice, boardID, sections)
	token := a.publishBoardID(alice, boardID, "")["token"].(string)

	guest := a.newClient()
	before := body(t, a.do(guest, http.MethodGet, "/p/"+token, nil, nil, ""))
	if !strings.Contains(before, `class="template-hero"`) {
		t.Fatalf("old stand is not hero: %s", before)
	}

	// The board switches to the new template after the stand was frozen.
	resp := a.jsonRequest(alice, http.MethodPut, "/api/boards/"+boardID, map[string]any{
		"template": "mosaic", "sections": sections,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("put board = %d", resp.StatusCode)
	}
	resp.Body.Close()
	second := a.publishBoardID(alice, boardID, "")

	after := body(t, a.do(guest, http.MethodGet, "/p/"+token, nil, nil, ""))
	if after != before {
		t.Fatalf("new template changed the old share link:\n--- before ---\n%s\n--- after ---\n%s", before, after)
	}
	page := body(t, a.do(guest, http.MethodGet, "/p/"+second["token"].(string), nil, nil, ""))
	if !strings.Contains(page, `class="template-mosaic"`) {
		t.Fatalf("new stand does not use mosaic: %s", page)
	}
}
