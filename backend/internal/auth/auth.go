// Package auth implements OIDC login (authorization code + PKCE), server-side
// sessions, CSRF protection and the explicit loopback-only test identities.
package auth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/reisinger-pictures/ideas/backend/internal/config"
	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

const (
	sessionCookie = "ideas_session"
	flowCookie    = "ideas_oidc_flow"
	SessionTTL    = 7 * 24 * time.Hour
)

type User struct {
	ID          string
	Email       string
	DisplayName string
}

type Manager struct {
	cfg      config.Config
	store    *store.Store
	provider *oidc.Provider
	verifier *oidc.IDTokenVerifier
	oauth    *oauth2.Config
	sealer   cipher.AEAD
}

type flow struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
}

func New(ctx context.Context, cfg config.Config, st *store.Store) (*Manager, error) {
	key, err := loadOrCreateKey(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	sealer, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	m := &Manager{cfg: cfg, store: st, sealer: sealer}
	if cfg.TestMode {
		return m, nil
	}
	provider, err := oidc.NewProvider(ctx, cfg.OIDC.Issuer)
	if err != nil {
		return nil, fmt.Errorf("discover OIDC issuer: %w", err)
	}
	m.provider = provider
	m.verifier = provider.Verifier(&oidc.Config{ClientID: cfg.OIDC.ClientID})
	m.oauth = &oauth2.Config{
		ClientID:     cfg.OIDC.ClientID,
		ClientSecret: cfg.OIDC.ClientSecret,
		Endpoint:     provider.Endpoint(),
		RedirectURL:  cfg.RedirectURL(),
		Scopes:       cfg.OIDC.Scopes,
	}
	return m, nil
}

func loadOrCreateKey(dataDir string) ([]byte, error) {
	path := filepath.Join(dataDir, "secret.key")
	key := make([]byte, 32)
	f, err := os.OpenFile(path, os.O_RDONLY, 0o600)
	if err == nil {
		defer f.Close()
		if _, err := io.ReadFull(f, key); err == nil {
			return key, nil
		}
	}
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, key, 0o600); err != nil {
		return nil, err
	}
	return key, nil
}

func (m *Manager) seal(v any) (string, error) {
	plain, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, m.sealer.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(m.sealer.Seal(nonce, nonce, plain, nil)), nil
}

func (m *Manager) openCookie(r *http.Request, name string, dst any) error {
	c, err := r.Cookie(name)
	if err != nil {
		return err
	}
	raw, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return err
	}
	ns := m.sealer.NonceSize()
	if len(raw) < ns {
		return errors.New("short cookie")
	}
	plain, err := m.sealer.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return err
	}
	return json.Unmarshal(plain, dst)
}

// Login starts the OIDC authorization code flow with PKCE, state and nonce.
func (m *Manager) Login(w http.ResponseWriter, r *http.Request) {
	if m.oauth == nil {
		http.Redirect(w, r, "/?error=oidc_disabled", http.StatusSeeOther)
		return
	}
	f := flow{State: randomToken(), Nonce: randomToken(), Verifier: randomToken()}
	sealed, err := m.seal(f)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: flowCookie, Value: sealed, Path: "/", HttpOnly: true,
		Secure: m.cfg.CookiesSecure(), SameSite: http.SameSiteLaxMode, MaxAge: 600,
	})
	challenge := sha256.Sum256([]byte(f.Verifier))
	u := m.oauth.AuthCodeURL(f.State,
		oauth2.SetAuthURLParam("nonce", f.Nonce),
		oauth2.SetAuthURLParam("code_challenge", base64.RawURLEncoding.EncodeToString(challenge[:])),
		oauth2.SetAuthURLParam("code_challenge_method", "S256"),
	)
	http.Redirect(w, r, u, http.StatusSeeOther)
}

// Callback validates the flow and creates a session for an allowed account.
func (m *Manager) Callback(w http.ResponseWriter, r *http.Request) {
	if m.oauth == nil || m.verifier == nil {
		http.Error(w, "not configured", http.StatusServiceUnavailable)
		return
	}
	var f flow
	if err := m.openCookie(r, flowCookie, &f); err != nil {
		http.Error(w, "invalid login flow", http.StatusBadRequest)
		return
	}
	if got := r.URL.Query().Get("state"); got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(f.State)) != 1 {
		http.Error(w, "state mismatch", http.StatusBadRequest)
		return
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		http.Error(w, "missing code", http.StatusBadRequest)
		return
	}
	token, err := m.oauth.Exchange(r.Context(), code, oauth2.SetAuthURLParam("code_verifier", f.Verifier))
	if err != nil {
		http.Error(w, "code exchange failed", http.StatusUnauthorized)
		return
	}
	rawID, _ := token.Extra("id_token").(string)
	if rawID == "" {
		http.Error(w, "missing id token", http.StatusUnauthorized)
		return
	}
	idToken, err := m.verifier.Verify(r.Context(), rawID)
	if err != nil {
		http.Error(w, "invalid id token", http.StatusUnauthorized)
		return
	}
	if idToken.Nonce != f.Nonce {
		http.Error(w, "nonce mismatch", http.StatusUnauthorized)
		return
	}
	var claims struct {
		Email             string   `json:"email"`
		EmailVerified     *bool    `json:"email_verified"`
		PreferredUsername string   `json:"preferred_username"`
		Name              string   `json:"name"`
		Groups            []string `json:"groups"`
	}
	if err := idToken.Claims(&claims); err != nil {
		http.Error(w, "invalid claims", http.StatusUnauthorized)
		return
	}
	// The allowlist matches an address; it must be one the IdP verified. A
	// missing claim is accepted (many providers omit it), an explicit false is not.
	if claims.EmailVerified != nil && !*claims.EmailVerified {
		http.Error(w, "email not verified", http.StatusForbidden)
		return
	}
	name := claims.Name
	if name == "" {
		name = claims.PreferredUsername
	}
	if !m.cfg.TestMode && !m.allowed(claims.Email, claims.Groups) {
		http.Error(w, "account not allowed", http.StatusForbidden)
		return
	}
	u, err := m.store.UpsertUser(r.Context(), idToken.Issuer, idToken.Subject, claims.Email, name)
	if err != nil {
		http.Error(w, "user storage failed", http.StatusInternalServerError)
		return
	}
	if err := m.startSession(w, r, User{ID: u.ID, Email: u.Email, DisplayName: u.DisplayName}); err != nil {
		http.Error(w, "session failed", http.StatusInternalServerError)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: flowCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		Secure: m.cfg.CookiesSecure(), SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// allowed matches the verified identity against the configured allowlist: an
// exact email address, an email domain, or a group from the ID token. The
// group check keeps membership management in the identity provider.
func (m *Manager) allowed(email string, groups []string) bool {
	email = strings.ToLower(strings.TrimSpace(email))
	for _, e := range m.cfg.Allowlist.Emails {
		if e == email {
			return true
		}
	}
	for _, g := range groups {
		g = strings.ToLower(strings.TrimSpace(g))
		for _, want := range m.cfg.Allowlist.Groups {
			if g == want {
				return true
			}
		}
	}
	at := strings.LastIndex(email, "@")
	if at < 0 {
		return false
	}
	for _, d := range m.cfg.Allowlist.Domains {
		if strings.TrimPrefix(email[at:], "@") == d {
			return true
		}
	}
	return false
}

// TestLogin creates an identity in explicit test mode. It refuses to run
// outside test mode and for non-local callers.
func (m *Manager) TestLogin(w http.ResponseWriter, r *http.Request) {
	if !m.cfg.TestMode || !m.localRequest(r) {
		http.Error(w, "test login is not available", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	email := strings.TrimSpace(strings.ToLower(r.FormValue("email")))
	if email == "" {
		http.Error(w, "email required", http.StatusBadRequest)
		return
	}
	if name == "" {
		name = email
	}
	u, err := m.store.UpsertUser(r.Context(), "test", email, email, name)
	if err != nil {
		http.Error(w, "user storage failed", http.StatusInternalServerError)
		return
	}
	if err := m.startSession(w, r, User{ID: u.ID, Email: u.Email, DisplayName: u.DisplayName}); err != nil {
		http.Error(w, "session failed", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// localRequest reports loopback, and in the compose test profile also a
// private container address. The test profile is published on 127.0.0.1 only;
// a production start never widens it.
func (m *Manager) localRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || (m.cfg.TestAllowPrivate && ip.IsPrivate())
}

func (m *Manager) startSession(w http.ResponseWriter, r *http.Request, u User) error {
	id := randomToken()
	csrf := randomToken()
	expires := time.Now().Add(m.cfg.SessionTTL)
	if err := m.store.CreateSession(r.Context(), id, u.ID, csrf, expires); err != nil {
		return err
	}
	m.setSessionCookie(w, id, expires)
	return nil
}

// setSessionCookie writes the session cookie with the attributes the security
// model depends on: HttpOnly, SameSite=Lax and Secure whenever the public
// origin is https (always the case in production, see config.Validate).
func (m *Manager) setSessionCookie(w http.ResponseWriter, value string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: value, Path: "/", HttpOnly: true,
		Secure: m.cfg.CookiesSecure(), SameSite: http.SameSiteLaxMode,
		Expires: expires,
	})
}

func (m *Manager) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		Secure: m.cfg.CookiesSecure(), SameSite: http.SameSiteLaxMode,
	})
}

// renewSession slides a session forward once it is past half of its lifetime.
// The store only extends a row that has not expired yet; an expired session is
// never revived and gets no new cookie.
func (m *Manager) renewSession(w http.ResponseWriter, r *http.Request, id string, rec store.SessionRecord) {
	if m.cfg.SessionTTL <= 0 {
		return
	}
	if time.Until(rec.ExpiresAt) > m.cfg.SessionTTL/2 {
		return
	}
	expires := time.Now().Add(m.cfg.SessionTTL)
	ok, err := m.store.ExtendSession(r.Context(), id, expires)
	if err != nil || !ok {
		return
	}
	m.setSessionCookie(w, id, expires)
}

func (m *Manager) Logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		m.store.DeleteSession(r.Context(), c.Value)
	}
	m.clearSessionCookie(w)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

type sessionKey struct{}

type Session struct {
	User User
	CSRF string
}

// Middleware resolves the session cookie and puts the Session into the
// request context. It does not reject anonymous requests; Require does.
func (m *Manager) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(sessionCookie)
		if err == nil {
			if rec, err := m.store.Session(r.Context(), c.Value); err == nil {
				// Sliding expiry: a session past half its TTL is extended and
				// the cookie is refreshed in the same response.
				m.renewSession(w, r, c.Value, rec)
				s := Session{
					User: User{ID: rec.UserID, Email: rec.Email, DisplayName: rec.DisplayName},
					CSRF: rec.CSRF,
				}
				ctx := context.WithValue(r.Context(), sessionKey{}, s)
				r = r.WithContext(ctx)
			}
		}
		next.ServeHTTP(w, r)
	})
}

func From(ctx context.Context) (Session, bool) {
	s, ok := ctx.Value(sessionKey{}).(Session)
	return s, ok
}

// Require rejects anonymous requests and enforces the CSRF header on
// state-changing API requests.
func Require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s, ok := From(r.Context())
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-CSRF-Token")), []byte(s.CSRF)) != 1 {
				http.Error(w, "csrf token missing or invalid", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// Seal encrypts a small value for a signed cookie (for example the short
// password-unlock cookie of a public publication).
func (m *Manager) Seal(v any) (string, error) { return m.seal(v) }

// Unseal decrypts a cookie written by Seal.
func (m *Manager) Unseal(r *http.Request, name string, dst any) error {
	return m.openCookie(r, name, dst)
}

func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// OriginAllowed guards browser mutations against cross-site requests in
// addition to the CSRF token.
func (m *Manager) OriginAllowed(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true // non-browser client or same-origin form
	}
	if origin == "null" {
		// Documents with `Referrer-Policy: no-referrer` (our guest pages and
		// the app shell) serialize a form POST's Origin as null. Fetch
		// metadata still tells same-origin/none from cross-site reliably.
		switch r.Header.Get("Sec-Fetch-Site") {
		case "same-origin", "none":
			return true
		default:
			return false
		}
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	pub, err := url.Parse(m.cfg.PublicURL)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Host, pub.Host)
}
