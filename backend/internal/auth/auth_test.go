package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/reisinger-pictures/ideas/backend/internal/config"
	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

func testStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func testConfig() config.Config {
	return config.Config{
		DataDir:        "/tmp",
		PublicURL:      "http://localhost:8080",
		SessionTTL:     time.Hour,
		TestMode:       true,
		MaxPixels:      1_000_000,
		MaxUploadBytes: 1 << 20,
	}
}

func login(t *testing.T, m *Manager) *http.Cookie {
	t.Helper()
	form := url.Values{"name": {"Ada"}, "email": {"ada@example.test"}}
	req := httptest.NewRequest(http.MethodPost, "/auth/test-login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "127.0.0.1:4242"
	rec := httptest.NewRecorder()
	m.TestLogin(rec, req)
	res := rec.Result()
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("test login status = %d", res.StatusCode)
	}
	for _, c := range res.Cookies() {
		if c.Name == sessionCookie {
			return c
		}
	}
	t.Fatalf("no session cookie")
	return nil
}

func TestSessionAndCSRF(t *testing.T) {
	st := testStore(t)
	cfg := testConfig()
	cfg.DataDir = t.TempDir()
	m, err := New(context.Background(), cfg, st)
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	cookie := login(t, m)

	var got Session
	protected := m.Middleware(Require(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ = From(r.Context())
		w.WriteHeader(http.StatusOK)
	})))

	get := httptest.NewRequest(http.MethodGet, "/api/ideas", nil)
	get.AddCookie(cookie)
	rec := httptest.NewRecorder()
	protected.ServeHTTP(rec, get)
	if rec.Code != http.StatusOK || got.User.Email != "ada@example.test" {
		t.Fatalf("session not resolved: status=%d session=%+v", rec.Code, got)
	}
	if got.CSRF == "" {
		t.Fatalf("session has no CSRF token")
	}

	post := httptest.NewRequest(http.MethodPost, "/api/ideas", strings.NewReader("{}"))
	post.AddCookie(cookie)
	rec = httptest.NewRecorder()
	protected.ServeHTTP(rec, post)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("mutation without CSRF header must be rejected, got %d", rec.Code)
	}

	post = httptest.NewRequest(http.MethodPost, "/api/ideas", strings.NewReader("{}"))
	post.AddCookie(cookie)
	post.Header.Set("X-CSRF-Token", got.CSRF)
	rec = httptest.NewRecorder()
	protected.ServeHTTP(rec, post)
	if rec.Code != http.StatusOK {
		t.Fatalf("mutation with CSRF header failed: %d", rec.Code)
	}

	anon := httptest.NewRequest(http.MethodGet, "/api/ideas", nil)
	rec = httptest.NewRecorder()
	protected.ServeHTTP(rec, anon)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous request must be rejected, got %d", rec.Code)
	}

	logout := httptest.NewRequest(http.MethodGet, "/auth/logout", nil)
	logout.AddCookie(cookie)
	m.Logout(httptest.NewRecorder(), logout)
	if _, err := st.Session(context.Background(), cookie.Value); err == nil {
		t.Fatalf("logout must delete the server-side session")
	}
}

func TestTestLoginRefusedOutsideTestMode(t *testing.T) {
	st := testStore(t)
	m := &Manager{cfg: config.Config{TestMode: false}, store: st}
	form := url.Values{"email": {"ada@example.test"}}
	req := httptest.NewRequest(http.MethodPost, "/auth/test-login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "127.0.0.1:4242"
	rec := httptest.NewRecorder()
	m.TestLogin(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("test login outside test mode must be forbidden, got %d", rec.Code)
	}
}

func TestTestLoginRefusedForRemoteCaller(t *testing.T) {
	st := testStore(t)
	cfg := testConfig()
	cfg.DataDir = t.TempDir()
	m, err := New(context.Background(), cfg, st)
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	form := url.Values{"email": {"ada@example.test"}}
	req := httptest.NewRequest(http.MethodPost, "/auth/test-login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "203.0.113.5:4242"
	rec := httptest.NewRecorder()
	m.TestLogin(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("remote test login must be forbidden, got %d", rec.Code)
	}
}

func TestOriginAllowed(t *testing.T) {
	cfg := testConfig()
	cfg.PublicURL = "https://ideas.example.test"
	m := &Manager{cfg: cfg}
	cases := []struct {
		origin   string
		secFetch string
		want     bool
	}{
		{"", "", true},
		{"https://ideas.example.test", "", true},
		{"https://evil.example.test", "", false},
		{"not a url", "", false},
		// no-referrer documents send a null Origin; Fetch metadata decides.
		{"null", "same-origin", true},
		{"null", "none", true},
		{"null", "cross-site", false},
		{"null", "", false},
	}
	for _, c := range cases {
		req := httptest.NewRequest(http.MethodPost, "/api/ideas", nil)
		if c.origin != "" {
			req.Header.Set("Origin", c.origin)
		}
		if c.secFetch != "" {
			req.Header.Set("Sec-Fetch-Site", c.secFetch)
		}
		if got := m.OriginAllowed(req); got != c.want {
			t.Errorf("OriginAllowed(%q, %q) = %v, want %v", c.origin, c.secFetch, got, c.want)
		}
	}
}
