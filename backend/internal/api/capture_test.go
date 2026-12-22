package api_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// TestCaptureFormSavesThroughTheSession covers the quick capture page the
// browser extension and the native share helper open: prefilled from the
// query, saved only with the session and the form CSRF token.
func TestCaptureFormSavesThroughTheSession(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")

	resp := a.do(a.newClient(), http.MethodGet, "/capture", nil, nil, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous capture = %d", resp.StatusCode)
	}
	if page := body(t, resp); !strings.Contains(page, "Sitzung ist abgelaufen") || !strings.Contains(page, "/auth/login") {
		t.Fatalf("anonymous capture page = %s", page)
	}

	resp = a.do(alice.client, http.MethodGet, "/capture?title=Foto&text=Am%20Strand&url=https%3A%2F%2Fexample.test%2Fbild", nil, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("capture form = %d", resp.StatusCode)
	}
	page := body(t, resp)
	for _, want := range []string{"Schnellerfassung", `value="Foto"`, "Am Strand", `value="https://example.test/bild"`} {
		if !strings.Contains(page, want) {
			t.Fatalf("capture page misses %q: %s", want, page)
		}
	}

	form := url.Values{"csrf": {alice.csrf}, "title": {"Foto"}, "text": {"Am Strand"}, "url": {"https://example.test/bild"}}
	resp = a.do(alice.client, http.MethodPost, "/capture", strings.NewReader(form.Encode()), nil, "application/x-www-form-urlencoded")
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("capture save = %d", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "/?captured=1" {
		t.Fatalf("capture redirect = %q", loc)
	}

	list := decode(t, a.jsonRequest(alice, http.MethodGet, "/api/ideas", nil))["ideas"].([]any)
	if len(list) != 1 {
		t.Fatalf("ideas after capture = %d", len(list))
	}
	idea := list[0].(map[string]any)
	if idea["title"] != "Foto" || idea["body"] != "Am Strand\n\nhttps://example.test/bild" {
		t.Fatalf("captured idea = %+v", idea)
	}

	// The capture belongs to the session account only.
	bob := a.login("bob@example.test")
	bobList := decode(t, a.jsonRequest(bob, http.MethodGet, "/api/ideas", nil))["ideas"].([]any)
	if len(bobList) != 0 {
		t.Fatalf("capture leaked into another account: %+v", bobList)
	}
}

func TestCaptureFormRejectsMissingCSRFAndEmptyInput(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")

	form := url.Values{"text": {"ohne token"}}
	resp := a.do(alice.client, http.MethodPost, "/capture", strings.NewReader(form.Encode()), nil, "application/x-www-form-urlencoded")
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("capture without csrf = %d", resp.StatusCode)
	}
	resp.Body.Close()

	form = url.Values{"csrf": {alice.csrf}, "text": {"   "}}
	resp = a.do(alice.client, http.MethodPost, "/capture", strings.NewReader(form.Encode()), nil, "application/x-www-form-urlencoded")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body(t, resp), "Bitte Text oder Link eingeben.") {
		t.Fatalf("empty capture must show a German error")
	}
	list := decode(t, a.jsonRequest(alice, http.MethodGet, "/api/ideas", nil))["ideas"].([]any)
	if len(list) != 0 {
		t.Fatalf("empty capture created an idea: %+v", list)
	}
}

func TestCaptureFormCapsTheBody(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")

	huge := url.Values{"csrf": {alice.csrf}, "text": {strings.Repeat("x", 5<<20)}}
	resp := a.do(alice.client, http.MethodPost, "/capture", strings.NewReader(huge.Encode()), nil, "application/x-www-form-urlencoded")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("oversized capture = %d", resp.StatusCode)
	}
	resp.Body.Close()
	list := decode(t, a.jsonRequest(alice, http.MethodGet, "/api/ideas", nil))["ideas"].([]any)
	if len(list) != 0 {
		t.Fatalf("oversized capture created an idea: %+v", list)
	}
}

func TestCaptureFormDerivesTitle(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	form := url.Values{"csrf": {alice.csrf}, "text": {"Erste Zeile\nZweite Zeile"}}
	resp := a.do(alice.client, http.MethodPost, "/capture", strings.NewReader(form.Encode()), nil, "application/x-www-form-urlencoded")
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("capture save = %d", resp.StatusCode)
	}
	list := decode(t, a.jsonRequest(alice, http.MethodGet, "/api/ideas", nil))["ideas"].([]any)
	idea := list[0].(map[string]any)
	if idea["title"] != "Erste Zeile" || idea["body"] != "Erste Zeile\nZweite Zeile" {
		t.Fatalf("derived title = %+v", idea)
	}
}
