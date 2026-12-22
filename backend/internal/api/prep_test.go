package api_test

import (
	"net/http"
	"strings"
	"testing"
)

// createPrep appends one preparation entry and returns the stored item.
func (a *testApp) createPrep(u *testUser, ideaID string, payload map[string]any) map[string]any {
	a.t.Helper()
	resp := a.jsonRequest(u, http.MethodPost, "/api/ideas/"+ideaID+"/prep", payload)
	if resp.StatusCode != http.StatusCreated {
		a.t.Fatalf("create prep = %d", resp.StatusCode)
	}
	return decode(a.t, resp)["item"].(map[string]any)
}

// TestSharedStandHasNoPrepCosts pins the negative case: a granted reader sees
// the preparation lists but not one cost line, and the owner-only shopping PDF
// does not exist for them.
func TestSharedStandHasNoPrepCosts(t *testing.T) {
	a := newTestApp(t)
	owner := a.login("owner@example.test")
	reader := a.login("reader@example.test")
	ideaID := a.createIdea(owner, "Shooting am Strand")["id"].(string)

	shopping := a.createPrep(owner, ideaID, map[string]any{
		"kind": "shopping", "title": "Sonnenblumen", "note": "Zwei Sträuße",
		"quantity": 2, "price_cents": 1250,
	})
	itemID := shopping["id"].(string)
	if price, ok := shopping["price_cents"].(float64); !ok || price != 1250 {
		t.Fatalf("owner price = %v", shopping["price_cents"])
	}
	a.createPrep(owner, ideaID, map[string]any{"kind": "location", "title": "Hafen"})

	resp := a.jsonRequest(owner, http.MethodPost, "/api/ideas/"+ideaID+"/grants",
		map[string]string{"email": reader.email})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("grant = %d", resp.StatusCode)
	}
	resp.Body.Close()

	// The owner sees the costs in the detail answer and in the PDF.
	ownerDetail := decode(t, a.jsonRequest(owner, http.MethodGet, "/api/ideas/"+ideaID, nil))
	ownerPrep, ok := ownerDetail["prep"].([]any)
	if !ok || len(ownerPrep) != 2 {
		t.Fatalf("owner prep = %v", ownerDetail["prep"])
	}
	foundPrice := false
	for _, raw := range ownerPrep {
		if item := raw.(map[string]any); item["id"] == itemID {
			foundPrice = item["price_cents"] == float64(1250)
		}
	}
	if !foundPrice {
		t.Fatalf("owner detail lost the price: %+v", ownerPrep)
	}

	// The shared stand keeps the lists but has no price field at all: the
	// store query does not even select the column.
	sharedRaw := body(t, a.jsonRequest(reader, http.MethodGet, "/api/ideas/"+ideaID, nil))
	if strings.Contains(sharedRaw, "price_cents") {
		t.Fatalf("shared stand leaks a cost line: %s", sharedRaw)
	}
	if !strings.Contains(sharedRaw, "Sonnenblumen") || !strings.Contains(sharedRaw, "Hafen") {
		t.Fatalf("shared stand lost the lists: %s", sharedRaw)
	}

	// The dedicated list endpoint filters the same way.
	prepRaw := body(t, a.jsonRequest(reader, http.MethodGet, "/api/ideas/"+ideaID+"/prep", nil))
	if strings.Contains(prepRaw, "price_cents") || !strings.Contains(prepRaw, `"can_edit":false`) {
		t.Fatalf("shared prep endpoint = %s", prepRaw)
	}

	// A reader can neither edit nor print.
	resp = a.jsonRequest(reader, http.MethodPatch, "/api/ideas/"+ideaID+"/prep/"+itemID,
		map[string]any{"kind": "shopping", "title": "x"})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("reader edit = %d", resp.StatusCode)
	}
	resp.Body.Close()
	if resp := a.do(reader.client, http.MethodGet, "/api/ideas/"+ideaID+"/prep/shopping.pdf", nil, nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("reader shopping PDF = %d", resp.StatusCode)
	}

	// The owner gets a real PDF with the list.
	resp = a.do(owner.client, http.MethodGet, "/api/ideas/"+ideaID+"/prep/shopping.pdf", nil, owner, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("owner shopping PDF = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/pdf" {
		t.Fatalf("shopping PDF content type = %q", ct)
	}
	if data := body(t, resp); !strings.HasPrefix(data, "%PDF-") {
		t.Fatalf("shopping PDF is not a PDF: %.20q", data)
	}
}

// TestPrepListsAreEditableAndOwnerScoped proves the edit cycle and that a
// foreign account cannot read or change an idea's preparation.
func TestPrepListsAreEditableAndOwnerScoped(t *testing.T) {
	a := newTestApp(t)
	owner := a.login("owner@example.test")
	other := a.login("other@example.test")
	ideaID := a.createIdea(owner, "Shooting")["id"].(string)

	item := a.createPrep(owner, ideaID, map[string]any{
		"kind": "camera", "title": "Kamera", "note": "50 mm, f/2.8, 1/200 s",
	})
	itemID := item["id"].(string)

	resp := a.jsonRequest(owner, http.MethodPatch, "/api/ideas/"+ideaID+"/prep/"+itemID,
		map[string]any{"kind": "camera", "title": "Kamera B", "note": "85 mm, f/4"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update prep = %d", resp.StatusCode)
	}
	updated := decode(t, resp)["item"].(map[string]any)
	if updated["title"] != "Kamera B" || updated["note"] != "85 mm, f/4" {
		t.Fatalf("updated item = %+v", updated)
	}

	// An unknown list kind is refused.
	resp = a.jsonRequest(owner, http.MethodPost, "/api/ideas/"+ideaID+"/prep",
		map[string]any{"kind": "wish", "title": "x"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown kind = %d", resp.StatusCode)
	}
	resp.Body.Close()

	// A foreign account gets the same 404 as for an unknown idea.
	if resp := a.jsonRequest(other, http.MethodGet, "/api/ideas/"+ideaID+"/prep", nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign prep read = %d", resp.StatusCode)
	}
	resp = a.jsonRequest(other, http.MethodDelete, "/api/ideas/"+ideaID+"/prep/"+itemID, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign prep delete = %d", resp.StatusCode)
	}
	resp.Body.Close()

	resp = a.jsonRequest(owner, http.MethodDelete, "/api/ideas/"+ideaID+"/prep/"+itemID, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete prep = %d", resp.StatusCode)
	}
	resp.Body.Close()
	detail := decode(t, a.jsonRequest(owner, http.MethodGet, "/api/ideas/"+ideaID+"/prep", nil))
	if items, _ := detail["items"].([]any); len(items) != 0 {
		t.Fatalf("deleted item still listed: %+v", items)
	}
}
