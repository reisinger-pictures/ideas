package api_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// inviteGuest creates a personal invitation for a publication and returns the
// token from its link plus the full URL.
func (a *testApp) inviteGuest(u *testUser, publicationID, email string) (string, string) {
	a.t.Helper()
	resp := a.jsonRequest(u, http.MethodPost, "/api/publications/"+publicationID+"/invitations",
		map[string]string{"email": email})
	if resp.StatusCode != http.StatusCreated {
		a.t.Fatalf("create invitation = %d", resp.StatusCode)
	}
	out := decode(a.t, resp)
	link := out["url"].(string)
	at := strings.LastIndex(link, "/i/")
	if at < 0 {
		a.t.Fatalf("invitation url has no /i/ path: %s", link)
	}
	return link[at+len("/i/"):], link
}

// selectGuest posts one guest decision and returns the redirect response.
func (a *testApp) selectGuest(c *http.Client, invite, assetID, note string, favorite bool) *http.Response {
	a.t.Helper()
	form := url.Values{"note-" + assetID: {note}}
	if favorite {
		form.Set("favorite-"+assetID, "1")
	}
	return a.do(c, http.MethodPost, "/i/"+invite+"/selections",
		strings.NewReader(form.Encode()), nil, "application/x-www-form-urlencoded")
}

// TestInvitationSelectionsArePerRecipient proves the two-account boundary: two
// invited guests of one stand never see each other's decisions, and the owner
// sees both separately.
func TestInvitationSelectionsArePerRecipient(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	bob := a.login("bob@example.test")
	ideaID := a.createIdea(alice, "Einladungen")["id"].(string)
	up := a.upload(alice, ideaID, "strand.jpg", testJPEG(t))
	assetID := decode(t, up)["asset"].(map[string]any)["id"].(string)
	published := a.publishBoard(alice, ideaID, assetID, "")
	pubID := published["publication"].(map[string]any)["id"].(string)
	shareToken := published["token"].(string)

	annaToken, _ := a.inviteGuest(alice, pubID, "anna@example.test")
	benToken, _ := a.inviteGuest(alice, pubID, "ben@example.test")

	anna := a.newClient()
	ben := a.newClient()
	annaPage := body(t, a.do(anna, http.MethodGet, "/i/"+annaToken, nil, nil, ""))
	if !strings.Contains(annaPage, assetID) || !strings.Contains(annaPage, `data-favorite="false"`) {
		t.Fatalf("invitation page misses the stand or the empty selection: %s", annaPage)
	}
	if !strings.Contains(annaPage, "Persönliche Auswahl für anna@example.test") {
		t.Fatalf("invitation page misses its recipient: %s", annaPage)
	}
	// The plain share link carries no recipient identity: it has no selection UI.
	sharePage := body(t, a.do(a.newClient(), http.MethodGet, "/p/"+shareToken, nil, nil, ""))
	if strings.Contains(sharePage, "Alle Änderungen speichern") {
		t.Fatalf("share link must not offer personal selections: %s", sharePage)
	}

	resp := a.selectGuest(anna, annaToken, assetID, "Warmes Licht", true)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("save selection = %d", resp.StatusCode)
	}
	resp.Body.Close()

	annaPage = body(t, a.do(anna, http.MethodGet, "/i/"+annaToken, nil, nil, ""))
	wantSelected := `data-asset="` + assetID + `" data-favorite="true"`
	if !strings.Contains(annaPage, wantSelected) || !strings.Contains(annaPage, "Warmes Licht") {
		t.Fatalf("anna does not see her own selection: %s", annaPage)
	}
	// The bare share link of the same stand never shows a guest's decision.
	sharePage = body(t, a.do(a.newClient(), http.MethodGet, "/p/"+shareToken, nil, nil, ""))
	if strings.Contains(sharePage, "Warmes Licht") {
		t.Fatalf("share link shows a guest's decision: %s", sharePage)
	}
	// Negative case: ben's invitation is valid, but he sees nothing of anna.
	benPage := body(t, a.do(ben, http.MethodGet, "/i/"+benToken, nil, nil, ""))
	if strings.Contains(benPage, "Warmes Licht") || strings.Contains(benPage, `data-favorite="true"`) {
		t.Fatalf("ben sees anna's decision: %s", benPage)
	}

	// The owner sees both guests, each with only their own selections.
	resp = a.jsonRequest(alice, http.MethodGet, "/api/publications/"+pubID+"/feedback", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("feedback = %d", resp.StatusCode)
	}
	invitations := decode(t, resp)["invitations"].([]any)
	if len(invitations) != 2 {
		t.Fatalf("feedback entries = %d, want 2", len(invitations))
	}
	for _, raw := range invitations {
		entry := raw.(map[string]any)
		invitation := entry["invitation"].(map[string]any)
		selections := entry["selections"].([]any)
		switch invitation["email"] {
		case "anna@example.test":
			if len(selections) != 1 {
				t.Fatalf("owner sees anna's selections = %+v", selections)
			}
			saved := selections[0].(map[string]any)
			if saved["asset_id"] != assetID || saved["note"] != "Warmes Licht" || saved["favorite"] != true {
				t.Fatalf("owner sees a wrong anna selection: %+v", saved)
			}
		case "ben@example.test":
			if len(selections) != 0 {
				t.Fatalf("owner sees anna's decision under ben: %+v", selections)
			}
		default:
			t.Fatalf("unexpected invitation: %+v", invitation)
		}
	}

	// Owner scoping: another account cannot read or add invitations.
	if resp := a.jsonRequest(bob, http.MethodGet, "/api/publications/"+pubID+"/feedback", nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign feedback = %d", resp.StatusCode)
	}
	if resp := a.jsonRequest(bob, http.MethodPost, "/api/publications/"+pubID+"/invitations", map[string]string{"email": "x@example.test"}); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign invitation = %d", resp.StatusCode)
	}
	if resp := a.do(a.newClient(), http.MethodPost, "/api/publications/"+pubID+"/invitations",
		strings.NewReader(`{"email":"x@example.test"}`), nil, "application/json"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous invitation = %d", resp.StatusCode)
	}
	if resp := a.do(a.newClient(), http.MethodGet, "/api/publications/"+pubID+"/feedback", nil, nil, ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous feedback = %d", resp.StatusCode)
	}
}

// TestInvitationKeepsStandsApart uses the same asset on two published stands:
// a decision on one stand never shows on the other.
func TestInvitationKeepsStandsApart(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Zwei Stände")["id"].(string)
	up := a.upload(alice, ideaID, "strand.jpg", testJPEG(t))
	assetID := decode(t, up)["asset"].(map[string]any)["id"].(string)

	first := a.publishBoard(alice, ideaID, assetID, "")
	firstID := first["publication"].(map[string]any)["id"].(string)

	secondBoard := a.newBoard(alice, ideaID)
	a.putBoard(alice, secondBoard, []map[string]any{{
		"title": "Kapitel", "kind": "gallery",
		"blocks": []map[string]any{{"kind": "image", "asset_id": assetID}},
	}})
	second := a.publishBoardID(alice, secondBoard, "")
	secondID := second["publication"].(map[string]any)["id"].(string)

	annaToken, _ := a.inviteGuest(alice, firstID, "anna@example.test")
	claraToken, _ := a.inviteGuest(alice, secondID, "clara@example.test")
	anna := a.newClient()
	clara := a.newClient()
	if resp := a.selectGuest(anna, annaToken, assetID, "Erster Stand", true); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anna save = %d", resp.StatusCode)
	}
	claraPage := body(t, a.do(clara, http.MethodGet, "/i/"+claraToken, nil, nil, ""))
	if strings.Contains(claraPage, "Erster Stand") || strings.Contains(claraPage, `data-favorite="true"`) {
		t.Fatalf("clara sees a selection of the other stand: %s", claraPage)
	}
	// The same asset is part of both stands, so clara may save her own row;
	// it must stay separate from anna's.
	resp := a.selectGuest(clara, claraToken, assetID, "Zweiter Stand", true)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("clara save = %d", resp.StatusCode)
	}
	resp.Body.Close()
	annaPage := body(t, a.do(anna, http.MethodGet, "/i/"+annaToken, nil, nil, ""))
	if !strings.Contains(annaPage, "Erster Stand") || strings.Contains(annaPage, "Zweiter Stand") {
		t.Fatalf("anna's selection changed by clara: %s", annaPage)
	}
}

// TestInvitationSaveErrorsStayOnThePage checks the guest-facing feedback of a
// save: a rejected note returns the invitation page (never a JSON body) with
// the note kept and the field tied to a German alert, and a saved selection
// comes back with a status line instead of a silent jump to the top.
func TestInvitationSaveErrorsStayOnThePage(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Barrierefrei")["id"].(string)
	up := a.upload(alice, ideaID, "strand.jpg", testJPEG(t))
	assetID := decode(t, up)["asset"].(map[string]any)["id"].(string)
	published := a.publishBoard(alice, ideaID, assetID, "")
	pubID := published["publication"].(map[string]any)["id"].(string)
	invite, _ := a.inviteGuest(alice, pubID, "anna@example.test")
	guest := a.newClient()

	// 1001 astral characters are 1001 runes but 2002 UTF-16 code units: the
	// server counts the same unit as the browser's maxlength, not runes.
	tooLong := strings.Repeat("🌊", 1001)
	resp := a.selectGuest(guest, invite, assetID, tooLong, false)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("too long note = %d", resp.StatusCode)
	}
	page := body(t, resp)
	if strings.HasPrefix(strings.TrimSpace(page), "{") {
		t.Fatalf("rejected save answered with JSON: %s", page)
	}
	for _, want := range []string{
		`id="invite-error" role="alert"`,
		`aria-invalid="true"`,
		`aria-describedby="invite-error"`,
		"Die Notiz ist zu lang",
		tooLong,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("rejected save misses %q: %s", want, page)
		}
	}
	// Structure: one form wraps all pictures, the caption stays the figure's
	// last child, and the privacy footer is outside main.
	form := strings.Index(page, `<form class="pick"`)
	figure := strings.Index(page, `<figure id="bild-`+assetID)
	caption := strings.Index(page, `<figcaption id="bild-text-`+assetID+`">Strandbild</figcaption>`)
	figureEnd := strings.Index(page, "</figure>")
	mainEnd := strings.Index(page, "</main>")
	footer := strings.Index(page, `<footer class="invite-footer">`)
	if form < 0 || figure < form || caption < figure || figureEnd < caption {
		t.Fatalf("form, figure and caption are out of order: %s", page)
	}
	if !strings.Contains(page, "<legend>Strandbild</legend>") {
		t.Fatalf("the form group misses the picture caption: %s", page)
	}
	if mainEnd < 0 || footer < mainEnd {
		t.Fatalf("privacy footer is still inside main: %s", page)
	}

	// A note of exactly 2000 UTF-16 units is accepted and confirmed.
	resp = a.selectGuest(guest, invite, assetID, strings.Repeat("🌊", 1000), true)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("valid note = %d", resp.StatusCode)
	}
	saved := resp.Header.Get("Location")
	resp.Body.Close()
	if !strings.Contains(saved, "gespeichert=alle") {
		t.Fatalf("save redirect misses the confirmation target: %s", saved)
	}
	page = body(t, a.do(guest, http.MethodGet, saved, nil, nil, ""))
	for _, want := range []string{
		`id="auswahl-status" role="status" tabindex="-1" autofocus`,
		"Auswahl gespeichert. Deine Favoriten: 1.",
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("saved page misses %q: %s", want, page)
		}
	}
}

// TestInvitationRejectedNoteKeepsTheOtherPictures proves that a rejected save
// re-renders the whole submitted form: the valid note and favourite of one
// picture survive while only the offending note is marked invalid.
func TestInvitationRejectedNoteKeepsTheOtherPictures(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Zwei Bilder")["id"].(string)
	firstID := decode(t, a.upload(alice, ideaID, "erstes.jpg", testJPEG(t)))["asset"].(map[string]any)["id"].(string)
	secondID := decode(t, a.upload(alice, ideaID, "zweites.jpg", testJPEGVariant(t, 40)))["asset"].(map[string]any)["id"].(string)

	resp := a.jsonRequest(alice, http.MethodPost, "/api/boards", map[string]string{"title": "Moodboard", "idea_id": ideaID})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create board = %d", resp.StatusCode)
	}
	boardID := decode(t, resp)["board"].(map[string]any)["id"].(string)
	content := map[string]any{"sections": []map[string]any{{
		"title": "Kapitel",
		"kind":  "gallery",
		"blocks": []map[string]any{
			{"kind": "image", "asset_id": firstID, "text": "Erstes"},
			{"kind": "image", "asset_id": secondID, "text": "Zweites"},
		},
	}}}
	resp = a.jsonRequest(alice, http.MethodPut, "/api/boards/"+boardID, content)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("put board = %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = a.jsonRequest(alice, http.MethodPost, "/api/boards/"+boardID+"/publications",
		map[string]any{"password": "", "expires_in_days": 1})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("publish = %d", resp.StatusCode)
	}
	pubID := decode(t, resp)["publication"].(map[string]any)["id"].(string)
	invite, _ := a.inviteGuest(alice, pubID, "anna@example.test")
	guest := a.newClient()

	tooLong := strings.Repeat("🌊", 1001)
	form := url.Values{
		"note-" + firstID:     {"Warmes Licht"},
		"favorite-" + firstID: {"1"},
		"note-" + secondID:    {tooLong},
	}
	resp = a.do(guest, http.MethodPost, "/i/"+invite+"/selections",
		strings.NewReader(form.Encode()), nil, "application/x-www-form-urlencoded")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("too long note = %d", resp.StatusCode)
	}
	page := body(t, resp)
	if !strings.Contains(page, `data-asset="`+firstID+`" data-favorite="true"`) {
		t.Fatalf("the valid favourite of the other picture was lost: %s", page)
	}
	if !strings.Contains(page, `value="Warmes Licht"`) {
		t.Fatalf("the valid note of the other picture was lost: %s", page)
	}
	if !strings.Contains(page, `value="`+tooLong+`"`) || !strings.Contains(page, `aria-invalid="true"`) {
		t.Fatalf("the rejected note is not kept and marked: %s", page)
	}
	// The summary counts the rendered favourites, not only the stored ones.
	if !strings.Contains(page, "Deine Favoriten: 1") {
		t.Fatalf("the submitted favourite is not counted: %s", page)
	}

	// A body beyond the per-stand limit still answers with the page, never a
	// raw error or a crash.
	oversized := url.Values{"note-" + secondID: {strings.Repeat("x", 200<<10)}}
	resp = a.do(guest, http.MethodPost, "/i/"+invite+"/selections",
		strings.NewReader(oversized.Encode()), nil, "application/x-www-form-urlencoded")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("oversized body = %d", resp.StatusCode)
	}
	if page := body(t, resp); !strings.Contains(page, "Die Eingabe war zu groß oder ungültig") {
		t.Fatalf("oversized body misses its German error: %s", page)
	}
}

// TestInvitationPasswordUnlock keeps the owner's password on the personal page
// too, with an unlock cookie scoped to the invitation.
func TestInvitationPasswordUnlock(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Geschützt")["id"].(string)
	up := a.upload(alice, ideaID, "bild.jpg", testJPEG(t))
	assetID := decode(t, up)["asset"].(map[string]any)["id"].(string)
	published := a.publishBoard(alice, ideaID, assetID, "geheim")
	pubID := published["publication"].(map[string]any)["id"].(string)
	invite, _ := a.inviteGuest(alice, pubID, "anna@example.test")
	guest := a.newClient()

	page := body(t, a.do(guest, http.MethodGet, "/i/"+invite, nil, nil, ""))
	if !strings.Contains(page, `action="/i/`+invite+`/unlock"`) {
		t.Fatalf("invitation unlock form misses its action: %s", page)
	}
	if resp := a.do(guest, http.MethodGet, "/i/"+invite+"/media/"+assetID, nil, nil, ""); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("locked media = %d", resp.StatusCode)
	}
	form := url.Values{"password": {"falsch"}}
	resp := a.do(guest, http.MethodPost, "/i/"+invite+"/unlock", strings.NewReader(form.Encode()), nil, "application/x-www-form-urlencoded")
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(body(t, resp), "Das Passwort ist nicht korrekt.") {
		t.Fatalf("wrong invitation password = %d", resp.StatusCode)
	}
	form = url.Values{"password": {"geheim"}}
	resp = a.do(guest, http.MethodPost, "/i/"+invite+"/unlock", strings.NewReader(form.Encode()), nil, "application/x-www-form-urlencoded")
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("invitation unlock = %d", resp.StatusCode)
	}
	resp.Body.Close()
	page = body(t, a.do(guest, http.MethodGet, "/i/"+invite, nil, nil, ""))
	if !strings.Contains(page, "Alle Änderungen speichern") {
		t.Fatalf("unlocked invitation still hides the selection: %s", page)
	}
	if resp := a.do(guest, http.MethodGet, "/i/"+invite+"/media/"+assetID, nil, nil, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("unlocked media = %d", resp.StatusCode)
	}
}
