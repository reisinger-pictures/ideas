package api_test

// An in-process OIDC identity provider for the real login flow: discovery,
// authorization redirect with state and nonce, PKCE verification at the token
// endpoint and an RS256-signed ID token checked against a served JWKS.

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reisinger-pictures/ideas/backend/internal/api"
	"github.com/reisinger-pictures/ideas/backend/internal/auth"
	"github.com/reisinger-pictures/ideas/backend/internal/config"
	"github.com/reisinger-pictures/ideas/backend/internal/media"
	"github.com/reisinger-pictures/ideas/backend/internal/portal"
	"github.com/reisinger-pictures/ideas/backend/internal/publication"
	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

const oidcSessionCookie = "ideas_session"

type idpIdentity struct {
	Email    string
	Name     string
	Verified bool
}

type idpCode struct {
	nonce       string
	challenge   string
	redirectURI string
	identity    idpIdentity
}

type testIDP struct {
	t            *testing.T
	server       *httptest.Server
	key          *rsa.PrivateKey
	kid          string
	clientID     string
	clientSecret string

	mu       sync.Mutex
	identity idpIdentity
	codes    map[string]idpCode
}

func newTestIDP(t *testing.T) *testIDP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate RSA key: %v", err)
	}
	idp := &testIDP{
		t: t, key: key, kid: "ideas-test-key",
		clientID: "ideas-test", clientSecret: "test-secret",
		codes: map[string]idpCode{},
	}
	idp.server = httptest.NewServer(http.HandlerFunc(idp.serve))
	t.Cleanup(idp.server.Close)
	return idp
}

func (i *testIDP) setIdentity(email, name string, verified bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.identity = idpIdentity{Email: email, Name: name, Verified: verified}
}

func (i *testIDP) serve(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		i.discovery(w, r)
	case "/authorize":
		i.authorize(w, r)
	case "/token":
		i.token(w, r)
	case "/keys":
		i.keys(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (i *testIDP) discovery(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"issuer":                                i.server.URL,
		"authorization_endpoint":                i.server.URL + "/authorize",
		"token_endpoint":                        i.server.URL + "/token",
		"jwks_uri":                              i.server.URL + "/keys",
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post"},
	})
}

func (i *testIDP) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("client_id") != i.clientID || q.Get("response_type") != "code" {
		http.Error(w, "bad authorization request", http.StatusBadRequest)
		return
	}
	if q.Get("nonce") == "" || q.Get("state") == "" {
		http.Error(w, "nonce and state are required", http.StatusBadRequest)
		return
	}
	if q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256" {
		http.Error(w, "PKCE S256 is required", http.StatusBadRequest)
		return
	}
	redirect, err := url.Parse(q.Get("redirect_uri"))
	if err != nil || redirect.Host == "" {
		http.Error(w, "bad redirect_uri", http.StatusBadRequest)
		return
	}
	code := "code-" + randomHex()
	i.mu.Lock()
	i.codes[code] = idpCode{
		nonce:       q.Get("nonce"),
		challenge:   q.Get("code_challenge"),
		redirectURI: q.Get("redirect_uri"),
		identity:    i.identity,
	}
	i.mu.Unlock()

	v := redirect.Query()
	v.Set("code", code)
	v.Set("state", q.Get("state"))
	redirect.RawQuery = v.Encode()
	http.Redirect(w, r, redirect.String(), http.StatusSeeOther)
}

func (i *testIDP) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	clientID, secret, ok := r.BasicAuth()
	if !ok {
		clientID, secret = r.FormValue("client_id"), r.FormValue("client_secret")
	}
	if clientID != i.clientID || secret != i.clientSecret {
		http.Error(w, "invalid client", http.StatusUnauthorized)
		return
	}
	if r.FormValue("grant_type") != "authorization_code" {
		http.Error(w, "unsupported grant", http.StatusBadRequest)
		return
	}
	code := r.FormValue("code")
	i.mu.Lock()
	entry, ok := i.codes[code]
	delete(i.codes, code)
	i.mu.Unlock()
	if !ok {
		http.Error(w, "unknown code", http.StatusBadRequest)
		return
	}
	if r.FormValue("redirect_uri") != entry.redirectURI {
		http.Error(w, "redirect_uri mismatch", http.StatusBadRequest)
		return
	}
	sum := sha256.Sum256([]byte(r.FormValue("code_verifier")))
	if base64.RawURLEncoding.EncodeToString(sum[:]) != entry.challenge {
		http.Error(w, "PKCE verifier mismatch", http.StatusBadRequest)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token": "access-" + code,
		"token_type":   "Bearer",
		"expires_in":   3600,
		"id_token":     i.signIDToken(entry),
	})
}

func (i *testIDP) signIDToken(entry idpCode) string {
	now := time.Now()
	identity := entry.identity
	return i.sign(map[string]any{
		"alg": "RS256",
		"typ": "JWT",
		"kid": i.kid,
	}, map[string]any{
		"iss":                i.server.URL,
		"sub":                "subject-" + identity.Email,
		"aud":                i.clientID,
		"exp":                now.Add(5 * time.Minute).Unix(),
		"iat":                now.Unix(),
		"nonce":              entry.nonce,
		"email":              identity.Email,
		"email_verified":     identity.Verified,
		"name":               identity.Name,
		"preferred_username": identity.Email,
	})
}

func (i *testIDP) sign(header, claims map[string]any) string {
	h, err := json.Marshal(header)
	if err != nil {
		i.t.Errorf("marshal header: %v", err)
		return ""
	}
	c, err := json.Marshal(claims)
	if err != nil {
		i.t.Errorf("marshal claims: %v", err)
		return ""
	}
	signing := base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(c)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, i.key, crypto.SHA256, sum[:])
	if err != nil {
		i.t.Errorf("sign token: %v", err)
		return ""
	}
	return signing + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func (i *testIDP) keys(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"keys": []map[string]any{{
			"kty": "RSA",
			"kid": i.kid,
			"use": "sig",
			"alg": "RS256",
			"n":   base64.RawURLEncoding.EncodeToString(i.key.PublicKey.N.Bytes()),
			"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(i.key.PublicKey.E)).Bytes()),
		}},
	})
}

func randomHex() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	return hex.EncodeToString(b)
}

// newOIDCApp builds the real router against the test IdP. The TLS test server
// gives an https public origin, so the session cookie is Secure exactly like
// in production. Non-test mode is required: test mode intentionally skips OIDC.
func newOIDCApp(t *testing.T, idp *testIDP, allow config.Allowlist) *testApp {
	t.Helper()
	dataDir := t.TempDir()
	webDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(webDir, "index.html"), []byte("<html>SPA-INDEX</html>"), 0o600); err != nil {
		t.Fatalf("write index: %v", err)
	}
	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	var routes http.Handler
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if routes == nil {
			http.Error(w, "server not ready", http.StatusInternalServerError)
			return
		}
		routes.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	cfg := config.Config{
		Addr:           ":0",
		DataDir:        dataDir,
		WebDir:         webDir,
		PublicURL:      srv.URL,
		SessionTTL:     time.Hour,
		MaxUploadBytes: 5 << 20,
		MaxPixels:      1_000_000,
		OIDC: config.OIDC{
			Issuer:       idp.server.URL,
			ClientID:     idp.clientID,
			ClientSecret: idp.clientSecret,
			Scopes:       []string{"openid", "profile", "email"},
		},
		Allowlist: allow,
	}
	am, err := auth.New(context.Background(), cfg, st)
	if err != nil {
		t.Fatalf("auth: %v", err)
	}
	im := &media.Importer{DataDir: dataDir, MaxBytes: cfg.MaxUploadBytes, MaxPixels: cfg.MaxPixels}
	pub := &publication.Service{Store: st, DataDir: dataDir, PublicURL: cfg.PublicURL}
	pt := portal.New(st)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	routes = api.New(cfg, st, am, im, pub, pt, logger).Routes()
	return &testApp{t: t, server: srv, store: st}
}

// newSessionClient follows redirects and keeps cookies (the test app client
// in api_test.go stops at the first response by design).
func (a *testApp) newSessionClient(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookie jar: %v", err)
	}
	c := a.server.Client()
	c.Jar = jar
	return c
}

func TestOIDCLoginCallbackMeLogout(t *testing.T) {
	idp := newTestIDP(t)
	a := newOIDCApp(t, idp, config.Allowlist{Emails: []string{"ada@example.test"}})
	client := a.newSessionClient(t)

	idp.setIdentity("ada@example.test", "Ada", true)
	resp := a.do(client, http.MethodGet, "/auth/login", nil, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login flow = %d, want the app shell after the redirects", resp.StatusCode)
	}
	resp.Body.Close()

	me := decode(t, a.do(client, http.MethodGet, "/api/me", nil, nil, ""))
	user, ok := me["user"].(map[string]any)
	if !ok || user["email"] != "ada@example.test" {
		t.Fatalf("/api/me after OIDC login = %+v", me)
	}

	resp = a.do(client, http.MethodGet, "/auth/logout", nil, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("logout = %d, want the app shell after the redirect", resp.StatusCode)
	}
	resp.Body.Close()
	if resp := a.do(client, http.MethodGet, "/api/me", nil, nil, ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("/api/me after logout = %d, want 401", resp.StatusCode)
	}
}

func TestOIDCNonAllowlistedIdentityGetsNoSession(t *testing.T) {
	idp := newTestIDP(t)
	a := newOIDCApp(t, idp, config.Allowlist{Emails: []string{"ada@example.test"}})
	client := a.newSessionClient(t)

	idp.setIdentity("bob@example.test", "Bob", true)
	resp := a.do(client, http.MethodGet, "/auth/login", nil, nil, "")
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-allowlisted login = %d, want 403", resp.StatusCode)
	}
	if page := body(t, resp); !strings.Contains(page, "account not allowed") {
		t.Fatalf("denial page = %q", page)
	}

	appURL, err := url.Parse(a.server.URL)
	if err != nil {
		t.Fatalf("parse app url: %v", err)
	}
	for _, c := range client.Jar.Cookies(appURL) {
		if c.Name == oidcSessionCookie {
			t.Fatalf("a denied identity must not get a session cookie")
		}
	}
	if resp := a.do(client, http.MethodGet, "/api/me", nil, nil, ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("/api/me after denial = %d, want 401", resp.StatusCode)
	}
}
