package api_test

import (
	"net/http"
	"strings"
	"testing"
)

// boardBlocks is one mixed, ordered editor stand: text, image, gallery, link.
func boardBlocks(assetID, secondAssetID string) map[string]any {
	return map[string]any{
		"title":    "Sommer",
		"template": "hero",
		"sections": []map[string]any{{
			"title": "Kapitel",
			"kind":  "gallery",
			"blocks": []map[string]any{
				{"kind": "text", "text": "Vorher"},
				{"kind": "image", "asset_id": assetID, "text": "Ein Bild", "display": "single"},
				{"kind": "gallery", "asset_ids": []string{assetID, secondAssetID}, "text": "Galerie", "display": "gallery"},
				{"kind": "link", "text": "https://example.test/seite"},
				{"kind": "text", "text": "Nachher"},
			},
		}},
	}
}

// TestBoardBlockEditorKeepsOrder proves the mixed block list comes back in the
// sent order with its display choices, and that a foreign account cannot
// read or change it.
func TestBoardBlockEditorKeepsOrder(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	bob := a.login("bob@example.test")
	ideaID := a.createIdea(alice, "Strand")["id"].(string)

	upload := func(shift uint8) string {
		resp := a.upload(alice, ideaID, "bild.jpg", testJPEGVariant(t, shift))
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("upload = %d", resp.StatusCode)
		}
		return decode(t, resp)["asset"].(map[string]any)["id"].(string)
	}
	first, second := upload(1), upload(2)

	resp := a.jsonRequest(alice, http.MethodPost, "/api/boards", map[string]string{"title": "Sommer", "idea_id": ideaID})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create board = %d", resp.StatusCode)
	}
	boardID := decode(t, resp)["board"].(map[string]any)["id"].(string)
	content := boardBlocks(first, second)
	if resp := a.jsonRequest(alice, http.MethodPut, "/api/boards/"+boardID, content); resp.StatusCode != http.StatusOK {
		t.Fatalf("put board = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}

	read := func(u *testUser) []map[string]any {
		resp := a.jsonRequest(u, http.MethodGet, "/api/boards/"+boardID, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("get board = %d", resp.StatusCode)
		}
		board := decode(t, resp)["board"].(map[string]any)
		raw := board["sections"].([]any)[0].(map[string]any)["blocks"].([]any)
		blocks := make([]map[string]any, 0, len(raw))
		for _, b := range raw {
			blocks = append(blocks, b.(map[string]any))
		}
		return blocks
	}

	blocks := read(alice)
	want := []string{"text", "image", "gallery", "link", "text"}
	for i, kind := range want {
		if blocks[i]["kind"] != kind {
			t.Fatalf("block %d = %v, want %s", i, blocks[i]["kind"], kind)
		}
	}
	if blocks[1]["display"] != "single" || blocks[2]["display"] != "gallery" {
		t.Fatalf("display not kept: %+v", blocks)
	}
	ids := blocks[2]["asset_ids"].([]any)
	if len(ids) != 2 || ids[0] != first || ids[1] != second {
		t.Fatalf("gallery pictures = %v", ids)
	}

	// Another account can neither read nor write the board, even with a
	// well-formed block list.
	if resp := a.jsonRequest(bob, http.MethodGet, "/api/boards/"+boardID, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign read = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	if resp := a.jsonRequest(bob, http.MethodPut, "/api/boards/"+boardID, content); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign write = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	if got := read(alice); got[0]["kind"] != "text" || got[4]["kind"] != "text" {
		t.Fatalf("foreign write changed the board: %+v", got)
	}
}

// TestBoardRejectsUnknownBlockShape keeps a bad client from storing a kind or
// display the editor cannot show.
func TestBoardRejectsUnknownBlockShape(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	resp := a.jsonRequest(alice, http.MethodPost, "/api/boards", map[string]string{"title": "Board"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create board = %d", resp.StatusCode)
	}
	boardID := decode(t, resp)["board"].(map[string]any)["id"].(string)
	for _, blocks := range [][]map[string]any{
		{{"kind": "video", "text": "x"}},
		{{"kind": "image", "display": "fullscreen"}},
		{{"kind": "gallery", "asset_ids": []string{"a", "b", "c", "d", "e"}}},
		{{"kind": "gallery", "asset_ids": []string{""}}},
		{{"kind": "gallery", "asset_ids": []string{"asset_does_not_exist"}}},
	} {
		body := map[string]any{"sections": []map[string]any{{"title": "Kapitel", "blocks": blocks}}}
		if resp := a.jsonRequest(alice, http.MethodPut, "/api/boards/"+boardID, body); resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("invalid block %v = %d, want 400", blocks, resp.StatusCode)
		} else {
			resp.Body.Close()
		}
	}
}

// TestPublicationRevisionsKeepTheirBoardOrder proves an old share stays the
// stand it was published from: a later reorder and a later edit never reach
// the guest of the earlier publication.
func TestPublicationRevisionsKeepTheirBoardOrder(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	resp := a.jsonRequest(alice, http.MethodPost, "/api/boards", map[string]string{"title": "Revisionen"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create board = %d", resp.StatusCode)
	}
	boardID := decode(t, resp)["board"].(map[string]any)["id"].(string)

	put := func(texts ...string) {
		blocks := make([]map[string]any, 0, len(texts))
		for _, text := range texts {
			blocks = append(blocks, map[string]any{"kind": "text", "text": text})
		}
		body := map[string]any{"sections": []map[string]any{{"title": "Kapitel", "blocks": blocks}}}
		if resp := a.jsonRequest(alice, http.MethodPut, "/api/boards/"+boardID, body); resp.StatusCode != http.StatusOK {
			t.Fatalf("put board = %d", resp.StatusCode)
		} else {
			resp.Body.Close()
		}
	}
	publish := func() string {
		resp := a.jsonRequest(alice, http.MethodPost, "/api/boards/"+boardID+"/publications", map[string]any{"password": ""})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("publish = %d", resp.StatusCode)
		}
		return decode(t, resp)["token"].(string)
	}

	put("Erster", "Zweiter")
	firstToken := publish()
	put("Zweiter", "Erster")
	secondToken := publish()

	guest := a.newClient()
	page := func(token string) string {
		resp := a.do(guest, http.MethodGet, "/p/"+token, nil, nil, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("guest page = %d", resp.StatusCode)
		}
		return body(t, resp)
	}
	first := page(firstToken)
	second := page(secondToken)
	if strings.Index(first, "Erster") > strings.Index(first, "Zweiter") {
		t.Fatalf("first publication lost its order: %s", first)
	}
	if strings.Index(second, "Zweiter") > strings.Index(second, "Erster") {
		t.Fatalf("second publication lost its order: %s", second)
	}

	// A later edit without a new publication is invisible to the guest.
	put("Dritter")
	if again := page(firstToken); strings.Contains(again, "Dritter") {
		t.Fatalf("guest saw an unpublished edit: %s", again)
	}
}
