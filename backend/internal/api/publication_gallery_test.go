package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/reisinger-pictures/ideas/backend/internal/publication"
)

// uploadPicture stores one distinct synthetic picture and returns its id.
func uploadPicture(t *testing.T, a *testApp, u *testUser, ideaID string, shift uint8) string {
	t.Helper()
	up := a.upload(u, ideaID, fmt.Sprintf("bild-%d.jpg", shift), testJPEGVariant(t, shift))
	if up.StatusCode != http.StatusCreated {
		t.Fatalf("upload picture %d = %d", shift, up.StatusCode)
	}
	return decode(t, up)["asset"].(map[string]any)["id"].(string)
}

// publicationSnapshot reads the stored stand of one publication.
func publicationSnapshot(t *testing.T, a *testApp, pubID string) (publication.Snapshot, string) {
	t.Helper()
	var raw string
	if err := a.store.DB.QueryRow(`SELECT snapshot FROM publications WHERE id = ?`, pubID).Scan(&raw); err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	var snap publication.Snapshot
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	return snap, raw
}

// galleryBlock is one gallery block for a board PUT.
func galleryBlock(ids []string, caption string) map[string]any {
	return map[string]any{
		"kind":      "gallery",
		"asset_ids": ids,
		"text":      caption,
		"display":   "gallery",
	}
}

// TestPublishedGallerySharesEveryPictureInOrder proves a gallery is published
// with all of its pictures, in display order, and nothing else.
func TestPublishedGallerySharesEveryPictureInOrder(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Galerie")["id"].(string)
	first := uploadPicture(t, a, alice, ideaID, 1)
	second := uploadPicture(t, a, alice, ideaID, 2)
	third := uploadPicture(t, a, alice, ideaID, 3)

	boardID := a.newBoard(alice, ideaID)
	want := []string{second, third, first}
	a.putBoard(alice, boardID, []map[string]any{{
		"title": "Kapitel", "kind": "gallery",
		"blocks": []map[string]any{
			galleryBlock(want, "Galerie"),
			{"kind": "text", "text": "Danach"},
		},
	}})

	published := a.publishBoardID(alice, boardID, "")
	token := published["token"].(string)
	pubID := published["publication"].(map[string]any)["id"].(string)

	snap, raw := publicationSnapshot(t, a, pubID)
	var got []string
	for _, b := range snap.Sections[0].Blocks {
		if b.Kind == "image" {
			got = append(got, b.AssetID)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("snapshot pictures = %v, want %v", got, want)
	}
	if snap.Sections[0].Blocks[0].Text != "Galerie" || snap.Sections[0].Blocks[1].Text != "" {
		t.Fatalf("caption must sit on the first picture only: %+v", snap.Sections[0].Blocks)
	}
	// The caption is a figcaption once, and every other gallery picture still
	// carries it as alt text instead of being nameless.
	for _, id := range want {
		if !strings.Contains(raw, id) {
			t.Fatalf("snapshot misses %s: %s", id, raw)
		}
	}

	// The guest sees every picture once, in the same order, and each media
	// route serves it.
	guest := a.newClient()
	page := body(t, a.do(guest, http.MethodGet, "/p/"+token, nil, nil, ""))
	if n := strings.Count(page, "<figcaption>Galerie</figcaption>"); n != 1 {
		t.Fatalf("gallery figcaptions = %d, want 1: %s", n, page)
	}
	if n := strings.Count(page, `alt="Galeriebild `); n != len(want)-1 {
		t.Fatalf("gallery alt texts = %d, want %d: %s", n, len(want)-1, page)
	}
	if n := strings.Count(page, "<img "); n != len(want) {
		t.Fatalf("guest page has %d pictures, want %d: %s", n, len(want), page)
	}
	last := -1
	for _, id := range want {
		at := strings.Index(page, "/p/"+url.PathEscape(token)+"/media/"+url.PathEscape(id))
		if at <= last {
			t.Fatalf("picture %s is missing or out of order: %s", id, page)
		}
		last = at
		if resp := a.do(guest, http.MethodGet, "/p/"+token+"/media/"+id, nil, nil, ""); resp.StatusCode != http.StatusOK {
			t.Fatalf("media %s = %d", id, resp.StatusCode)
		}
	}
	var stored int
	if err := a.store.DB.QueryRow(`SELECT COUNT(*) FROM publication_assets WHERE publication_id = ?`, pubID).Scan(&stored); err != nil {
		t.Fatalf("count publication assets: %v", err)
	}
	if stored != len(want) {
		t.Fatalf("publication_assets = %d, want %d", stored, len(want))
	}
}

// TestAdjacentGalleriesKeepTheirOwnCaptions proves two galleries in one
// section are not merged into a single run: the second caption still reaches
// the page as its own figcaption and alt text.
func TestAdjacentGalleriesKeepTheirOwnCaptions(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Zwei Galerien")["id"].(string)
	strandOne := uploadPicture(t, a, alice, ideaID, 1)
	strandTwo := uploadPicture(t, a, alice, ideaID, 2)
	bergOne := uploadPicture(t, a, alice, ideaID, 3)
	bergTwo := uploadPicture(t, a, alice, ideaID, 4)

	boardID := a.newBoard(alice, ideaID)
	a.putBoard(alice, boardID, []map[string]any{{
		"title": "Kapitel", "kind": "gallery",
		"blocks": []map[string]any{
			galleryBlock([]string{strandOne, strandTwo}, "Strand"),
			galleryBlock([]string{bergOne, bergTwo}, "Berge"),
		},
	}})
	published := a.publishBoardID(alice, boardID, "")
	token := published["token"].(string)
	pubID := published["publication"].(map[string]any)["id"].(string)

	snap, _ := publicationSnapshot(t, a, pubID)
	wantText := []string{"Strand", "", "Berge", ""}
	for i, want := range wantText {
		if got := snap.Sections[0].Blocks[i].Text; got != want {
			t.Fatalf("snapshot block %d caption = %q, want %q", i, got, want)
		}
	}

	page := body(t, a.do(a.newClient(), http.MethodGet, "/p/"+token, nil, nil, ""))
	for _, caption := range []string{"Strand", "Berge"} {
		if n := strings.Count(page, "<figcaption>"+caption+"</figcaption>"); n != 1 {
			t.Fatalf("%s figcaptions = %d, want 1: %s", caption, n, page)
		}
		if n := strings.Count(page, `alt="Galeriebild 2 von 2: `+caption+`"`); n != 1 {
			t.Fatalf("%s alt texts = %d, want 1: %s", caption, n, page)
		}
	}
}

// TestGalleryMarkBlocksAndKillsThePublication proves red and unapproved yellow
// pictures are checked in every gallery position, and that a later mark kills
// the frozen stand like the single-image case.
func TestGalleryMarkBlocksAndKillsThePublication(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Marken")["id"].(string)
	normal := uploadPicture(t, a, alice, ideaID, 1)
	second := uploadPicture(t, a, alice, ideaID, 2)
	red := uploadPicture(t, a, alice, ideaID, 3)
	up := a.upload(alice, ideaID, "gelb.jpg", testJPEGWithXMPLabel(t, "Gelb"))
	if up.StatusCode != http.StatusCreated {
		t.Fatalf("upload yellow = %d", up.StatusCode)
	}
	yellow := decode(t, up)["asset"].(map[string]any)["id"].(string)

	boardID := a.newBoard(alice, ideaID)
	publish := func() *http.Response {
		return a.jsonRequest(alice, http.MethodPost, "/api/boards/"+boardID+"/publications", map[string]any{"password": ""})
	}
	positions := func(marked string) [][]string {
		return [][]string{
			{marked, normal, second},
			{normal, marked, second},
			{normal, second, marked},
		}
	}

	if _, err := a.store.DB.Exec(`UPDATE assets SET red = 1 WHERE id = ?`, red); err != nil {
		t.Fatalf("mark red: %v", err)
	}
	for _, ids := range positions(red) {
		a.putBoard(alice, boardID, []map[string]any{{
			"title": "Kapitel", "kind": "gallery", "blocks": []map[string]any{galleryBlock(ids, "Galerie")},
		}})
		resp := publish()
		if resp.StatusCode != http.StatusConflict {
			t.Fatalf("publish with a red gallery picture = %d, want 409", resp.StatusCode)
		}
		if code := decode(t, resp)["error"]; code != "red_asset" {
			t.Fatalf("red gallery error = %v", code)
		}
	}
	if _, err := a.store.DB.Exec(`UPDATE assets SET red = 0 WHERE id = ?`, red); err != nil {
		t.Fatalf("clear red: %v", err)
	}

	for _, ids := range positions(yellow) {
		a.putBoard(alice, boardID, []map[string]any{{
			"title": "Kapitel", "kind": "gallery", "blocks": []map[string]any{galleryBlock(ids, "Galerie")},
		}})
		resp := publish()
		if resp.StatusCode != http.StatusConflict {
			t.Fatalf("publish with an unapproved yellow gallery picture = %d, want 409", resp.StatusCode)
		}
		if code := decode(t, resp)["error"]; code != "yellow_unapproved" {
			t.Fatalf("yellow gallery error = %v", code)
		}
	}

	approve := func(id string) {
		t.Helper()
		resp := a.jsonRequest(alice, http.MethodPost, "/api/assets/"+id+"/yellow-approval", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("approve %s = %d", id, resp.StatusCode)
		}
		resp.Body.Close()
	}
	approve(yellow)
	a.putBoard(alice, boardID, []map[string]any{{
		"title": "Kapitel", "kind": "gallery", "blocks": []map[string]any{galleryBlock([]string{normal, yellow, second}, "Galerie")},
	}})
	published := a.publishBoardID(alice, boardID, "")
	token := published["token"].(string)

	guest := a.newClient()
	page := func() int {
		resp := a.do(guest, http.MethodGet, "/p/"+token, nil, nil, "")
		resp.Body.Close()
		return resp.StatusCode
	}
	if got := page(); got != http.StatusOK {
		t.Fatalf("guest page = %d", got)
	}

	// Losing the approval kills the gallery stand everywhere.
	if _, err := a.store.DB.Exec(`UPDATE assets SET yellow_approved = 0 WHERE id = ?`, yellow); err != nil {
		t.Fatalf("drop approval: %v", err)
	}
	for _, path := range []string{"/p/" + token, "/p/" + token + "/media/" + yellow, "/p/" + token + "/pdf"} {
		if resp := a.do(guest, http.MethodGet, path, nil, nil, ""); resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s after lost approval = %d, want 404", path, resp.StatusCode)
		}
	}

	// Approving again restores it, then a red mark on another member kills it.
	approve(yellow)
	if got := page(); got != http.StatusOK {
		t.Fatalf("guest page after re-approval = %d", got)
	}
	if _, err := a.store.DB.Exec(`UPDATE assets SET red = 1 WHERE id = ?`, second); err != nil {
		t.Fatalf("mark red: %v", err)
	}
	if got := page(); got != http.StatusNotFound {
		t.Fatalf("guest page after a red gallery picture = %d, want 404", got)
	}
}

// TestTextOnlyBlockKeepsTheCaptionAndHidesThePicture proves the "Nur Text"
// display: the picture never reaches the stand, the caption does.
func TestTextOnlyBlockKeepsTheCaptionAndHidesThePicture(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Nur Text")["id"].(string)
	picture := uploadPicture(t, a, alice, ideaID, 1)
	boardID := a.newBoard(alice, ideaID)
	a.putBoard(alice, boardID, []map[string]any{{
		"title": "Kapitel", "kind": "gallery",
		"blocks": []map[string]any{
			{"kind": "image", "asset_id": picture, "text": "Nur die Worte", "display": "text"},
		},
	}})
	published := a.publishBoardID(alice, boardID, "")
	pubID := published["publication"].(map[string]any)["id"].(string)
	snap, raw := publicationSnapshot(t, a, pubID)
	blocks := snap.Sections[0].Blocks
	if len(blocks) != 1 || blocks[0].Kind != "text" || blocks[0].Text != "Nur die Worte" {
		t.Fatalf("text-only block = %+v, want one text block", blocks)
	}
	if strings.Contains(raw, picture) {
		t.Fatalf("text-only snapshot leaks the picture %s: %s", picture, raw)
	}
}

// TestGallerySnapshotSkipsForeignAndDeletedPictures proves the publication
// re-resolves every stored id against the owner: a foreign id or one whose
// picture is gone never reaches the snapshot, even when the JSON column was
// written behind the API's back.
func TestGallerySnapshotSkipsForeignAndDeletedPictures(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	bob := a.login("bob@example.test")
	aliceIdea := a.createIdea(alice, "Meine")["id"].(string)
	bobIdea := a.createIdea(bob, "Fremde")["id"].(string)
	kept := uploadPicture(t, a, alice, aliceIdea, 1)
	gone := uploadPicture(t, a, alice, aliceIdea, 2)
	foreign := uploadPicture(t, a, bob, bobIdea, 3)

	boardID := a.newBoard(alice, aliceIdea)
	a.putBoard(alice, boardID, []map[string]any{{
		"title": "Kapitel", "kind": "gallery", "blocks": []map[string]any{galleryBlock([]string{kept, gone}, "Galerie")},
	}})
	forged, err := json.Marshal([]string{kept, foreign, gone})
	if err != nil {
		t.Fatalf("marshal ids: %v", err)
	}
	if _, err := a.store.DB.Exec(`UPDATE blocks SET asset_ids = ? WHERE kind = 'gallery'`, string(forged)); err != nil {
		t.Fatalf("forge gallery ids: %v", err)
	}
	// Delete one picture directly: the JSON column has no foreign key and keeps
	// the id, as an old database could.
	if _, err := a.store.DB.Exec(`DELETE FROM assets WHERE id = ?`, gone); err != nil {
		t.Fatalf("delete picture: %v", err)
	}

	// The owner still reads the stored ids...
	resp := a.jsonRequest(alice, http.MethodGet, "/api/boards/"+boardID, nil)
	board := decode(t, resp)["board"].(map[string]any)
	ids := board["sections"].([]any)[0].(map[string]any)["blocks"].([]any)[0].(map[string]any)["asset_ids"].([]any)
	if len(ids) != 3 {
		t.Fatalf("owner gallery = %v, want the three stored ids", ids)
	}

	// ...but only the picture that resolves to the owner reaches the stand.
	published := a.publishBoardID(alice, boardID, "")
	token := published["token"].(string)
	pubID := published["publication"].(map[string]any)["id"].(string)
	snap, raw := publicationSnapshot(t, a, pubID)
	if len(snap.Sections[0].Blocks) != 1 || snap.Sections[0].Blocks[0].AssetID != kept {
		t.Fatalf("snapshot = %+v, want only %s", snap.Sections[0].Blocks, kept)
	}
	for _, id := range []string{foreign, gone} {
		if strings.Contains(raw, id) {
			t.Fatalf("snapshot leaks %s: %s", id, raw)
		}
	}
	page := body(t, a.do(a.newClient(), http.MethodGet, "/p/"+token, nil, nil, ""))
	for _, id := range []string{foreign, gone} {
		if strings.Contains(page, id) {
			t.Fatalf("guest page leaks %s: %s", id, page)
		}
	}
	var stored int
	if err := a.store.DB.QueryRow(`SELECT COUNT(*) FROM publication_assets WHERE publication_id = ?`, pubID).Scan(&stored); err != nil {
		t.Fatalf("count publication assets: %v", err)
	}
	if stored != 1 {
		t.Fatalf("publication_assets = %d, want 1", stored)
	}
}
