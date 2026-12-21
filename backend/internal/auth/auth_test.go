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

func sessionCookieOf(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie {
			return c
		}
	}
	return nil
}

func TestSessionSlidingExpiry(t *testing.T) {
	st := testStore(t)
	cfg := testConfig()
	cfg.DataDir = t.TempDir()
	cfg.SessionTTL = 2 * time.Hour
	m, err := New(context.Background(), cfg, st)
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	ctx := context.Background()
	u, err := st.UpsertUser(ctx, "test", "ada@example.test", "ada@example.test", "Ada")
	if err != nil {
		t.Fatalf("upsert user: %v", err)
	}

	resolve := func(id string) (*httptest.ResponseRecorder, bool) {
		req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: id})
		rec := httptest.NewRecorder()
		seen := false
		m.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, seen = From(r.Context())
			w.WriteHeader(http.StatusOK)
		})).ServeHTTP(rec, req)
		return rec, seen
	}

	t.Run("past half of the TTL is extended", func(t *testing.T) {
		id := "sess_half"
		if err := st.CreateSession(ctx, id, u.ID, "csrf", time.Now().Add(30*time.Minute)); err != nil {
			t.Fatalf("create session: %v", err)
		}
		rec, seen := resolve(id)
		if !seen {
			t.Fatalf("session was not resolved")
		}
		c := sessionCookieOf(t, rec)
		if c == nil {
			t.Fatalf("renewed session must refresh the cookie")
		}
		want := time.Now().Add(cfg.SessionTTL)
		if c.Expires.Before(want.Add(-time.Minute)) {
			t.Fatalf("cookie expiry %v was not extended to about %v", c.Expires, want)
		}
		row, err := st.Session(ctx, id)
		if err != nil {
			t.Fatalf("read renewed session: %v", err)
		}
		if row.ExpiresAt.Before(want.Add(-time.Minute)) {
			t.Fatalf("store expiry %v was not extended", row.ExpiresAt)
		}
	})

	t.Run("before half of the TTL is untouched", func(t *testing.T) {
		id := "sess_fresh"
		if err := st.CreateSession(ctx, id, u.ID, "csrf", time.Now().Add(90*time.Minute)); err != nil {
			t.Fatalf("create session: %v", err)
		}
		rec, seen := resolve(id)
		if !seen {
			t.Fatalf("session was not resolved")
		}
		if c := sessionCookieOf(t, rec); c != nil {
			t.Fatalf("a fresh session must not be extended, got cookie %v", c)
		}
	})

	t.Run("an expired session is never revived", func(t *testing.T) {
		id := "sess_dead"
		if err := st.CreateSession(ctx, id, u.ID, "csrf", time.Now().Add(-time.Minute)); err != nil {
			t.Fatalf("create session: %v", err)
		}
		rec, seen := resolve(id)
		if seen {
			t.Fatalf("an expired session must not resolve")
		}
		if c := sessionCookieOf(t, rec); c != nil {
			t.Fatalf("an expired session must not get a renewed cookie, got %v", c)
		}
		if _, err := st.Session(ctx, id); err == nil {
			t.Fatalf("the expired session row must stay dead")
		}
	})
}

func TestSessionCookieAttributesInProduction(t *testing.T) {
	st := testStore(t)
	cfg := testConfig()
	cfg.DataDir = t.TempDir()
	cfg.TestMode = false
	cfg.PublicURL = "https://ideas.example.test"
	cfg.SecureCookies = false // https alone must force Secure
	m := &Manager{cfg: cfg, store: st}
	u, err := st.UpsertUser(context.Background(), "test", "ada@example.test", "ada@example.test", "Ada")
	if err != nil {
		t.Fatalf("upsert user: %v", err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if err := m.startSession(rec, req, User{ID: u.ID, Email: u.Email, DisplayName: u.DisplayName}); err != nil {
		t.Fatalf("start session: %v", err)
	}
	c := sessionCookieOf(t, rec)
	if c == nil {
		t.Fatalf("no session cookie")
	}
	if !c.HttpOnly {
		t.Errorf("session cookie must be HttpOnly")
	}
	if c.SameSite != http.SameSiteLaxMode {
		t.Errorf("session cookie SameSite = %v, want Lax", c.SameSite)
	}
	if !c.Secure {
		t.Errorf("session cookie must be Secure in production")
	}
	if c.Path != "/" {
		t.Errorf("session cookie path = %q", c.Path)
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

func TestAllowlistMatchesEmailDomainOrGroup(t *testing.T) {
	cfg := testConfig()
	cfg.Allowlist = config.Allowlist{
		Emails:  []string{"chefin@example.test"},
		Domains: []string{"reisinger.pictures"},
		Groups:  []string{"ideas-users"},
	}
	m := &Manager{cfg: cfg}
	cases := []struct {
		name   string
		email  string
		groups []string
		want   bool
	}{
		{"exact email", "chefin@example.test", nil, true},
		{"email case-insensitive", "Chefin@Example.Test", nil, true},
		{"email domain", "wer@reisinger.pictures", nil, true},
		{"group from the token", "wer@ganz-anders.example", []string{"Other", "ideas-users"}, true},
		{"group case-insensitive", "wer@ganz-anders.example", []string{"IDEAS-USERS"}, true},
		{"no matching group", "wer@ganz-anders.example", []string{"other"}, false},
		{"empty identity", "", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := m.allowed(tc.email, tc.groups); got != tc.want {
				t.Fatalf("allowed(%q, %v) = %v, want %v", tc.email, tc.groups, got, tc.want)
			}
		})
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
