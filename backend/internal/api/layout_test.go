package api_test

import (
	"net/http"
	"strings"
	"testing"
)

func layoutOf(t *testing.T, resp *http.Response) map[string]any {
	t.Helper()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("layout request = %d", resp.StatusCode)
	}
	layout, ok := decode(t, resp)["layout"].(map[string]any)
	if !ok {
		t.Fatal("answer has no layout object")
	}
	return layout
}

func TestLayoutRoundTripIsPerAccount(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	bob := a.login("bob@example.test")

	// Without a saved layout the defaults come back.
	layout := layoutOf(t, a.jsonRequest(alice, http.MethodGet, "/api/layout?screen=desktop", nil))
	if layout["screen"] != "desktop" || layout["view"] != "grid" || layout["tile"] != float64(0) {
		t.Fatalf("default layout = %+v", layout)
	}

	// Saving one screen class and reading it back.
	resp := a.jsonRequest(alice, http.MethodPut, "/api/layout", map[string]any{"screen": "desktop", "view": "list", "tile": 2})
	layout = layoutOf(t, resp)
	if layout["screen"] != "desktop" || layout["view"] != "list" || layout["tile"] != float64(2) {
		t.Fatalf("saved layout = %+v", layout)
	}
	layout = layoutOf(t, a.jsonRequest(alice, http.MethodGet, "/api/layout?screen=desktop", nil))
	if layout["view"] != "list" || layout["tile"] != float64(2) {
		t.Fatalf("reloaded layout = %+v", layout)
	}

	// The phone layout is a separate row with its own defaults.
	layout = layoutOf(t, a.jsonRequest(alice, http.MethodGet, "/api/layout?screen=mobile", nil))
	if layout["view"] != "grid" || layout["tile"] != float64(0) {
		t.Fatalf("mobile layout = %+v", layout)
	}

	// Another account sees none of it.
	layout = layoutOf(t, a.jsonRequest(bob, http.MethodGet, "/api/layout?screen=desktop", nil))
	if layout["view"] != "grid" || layout["tile"] != float64(0) {
		t.Fatalf("foreign layout = %+v", layout)
	}
}

func TestLayoutNeedsASession(t *testing.T) {
	a := newTestApp(t)
	guest := a.newClient()

	resp := a.do(guest, http.MethodGet, "/api/layout?screen=desktop", nil, nil, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous layout = %d, want 401", resp.StatusCode)
	}
	resp.Body.Close()

	resp = a.do(guest, http.MethodPut, "/api/layout",
		strings.NewReader(`{"screen":"desktop","view":"grid","tile":0}`), nil, "application/json")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous save = %d, want 401", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestLayoutValidation(t *testing.T) {
	a := newTestApp(t)
	u := a.login("layout@example.test")

	cases := []struct {
		name    string
		method  string
		path    string
		payload any
		code    string
	}{
		{"get without screen", http.MethodGet, "/api/layout", nil, "invalid_screen"},
		{"get unknown screen", http.MethodGet, "/api/layout?screen=tablet", nil, "invalid_screen"},
		{"put unknown screen", http.MethodPut, "/api/layout", map[string]any{"screen": "tablet", "view": "grid", "tile": 0}, "invalid_screen"},
		{"put unknown view", http.MethodPut, "/api/layout", map[string]any{"screen": "desktop", "view": "columns", "tile": 0}, "invalid_view"},
		{"put negative tile", http.MethodPut, "/api/layout", map[string]any{"screen": "desktop", "view": "grid", "tile": -1}, "invalid_tile"},
		{"put large tile", http.MethodPut, "/api/layout", map[string]any{"screen": "mobile", "view": "list", "tile": 4}, "invalid_tile"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := a.jsonRequest(u, tc.method, tc.path, tc.payload)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", resp.StatusCode)
			}
			if code := decode(t, resp)["error"]; code != tc.code {
				t.Fatalf("error = %v, want %s", code, tc.code)
			}
		})
	}

	// A rejected request stored nothing.
	layout := layoutOf(t, a.jsonRequest(u, http.MethodGet, "/api/layout?screen=desktop", nil))
	if layout["view"] != "grid" || layout["tile"] != float64(0) {
		t.Fatalf("layout after rejected writes = %+v", layout)
	}
}
