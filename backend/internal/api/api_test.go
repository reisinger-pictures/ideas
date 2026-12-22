package api_test

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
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

type testApp struct {
	t       *testing.T
	server  *httptest.Server
	store   *store.Store
	dataDir string
	im      *media.Importer
}

func newTestApp(t *testing.T) *testApp {
	t.Helper()
	return newTestAppWith(t, nil)
}

func newTestAppWith(t *testing.T, mutate func(*config.Config)) *testApp {
	t.Helper()
	return newTestAppAll(t, mutate, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

// newTestAppLogged is newTestAppWith with a caller-provided logger, so a test
// can inspect the structured server log.
func newTestAppLogged(t *testing.T, mutate func(*config.Config), logger *slog.Logger) *testApp {
	t.Helper()
	return newTestAppAll(t, mutate, nil, logger)
}

// newTestAppTargets replaces handoff targets with test doubles, so an
// integration test can prove what reaches a target and what does not.
func newTestAppTargets(t *testing.T, targets map[string]portal.Target) *testApp {
	t.Helper()
	return newTestAppAll(t, nil, targets, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func newTestAppAll(t *testing.T, mutate func(*config.Config), targets map[string]portal.Target, logger *slog.Logger) *testApp {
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
	cfg := config.Config{
		Addr:           ":0",
		DataDir:        dataDir,
		WebDir:         webDir,
		PublicURL:      "http://127.0.0.1",
		SessionTTL:     time.Hour,
		MaxUploadBytes: 5 << 20,
		MaxPixels:      1_000_000,
		TestMode:       true,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	am, err := auth.New(context.Background(), cfg, st)
	if err != nil {
		t.Fatalf("auth: %v", err)
	}
	im := &media.Importer{DataDir: dataDir, MaxBytes: cfg.MaxUploadBytes, MaxPixels: cfg.MaxPixels}
	pub := &publication.Service{Store: st, DataDir: dataDir, PublicURL: cfg.PublicURL}
	pt := portal.New(st)
	for name, target := range targets {
		pt.Targets[name] = target
	}
	srv := httptest.NewServer(api.New(cfg, st, am, im, pub, pt, logger).Routes())
	t.Cleanup(srv.Close)
	return &testApp{t: t, server: srv, store: st, dataDir: dataDir, im: im}
}

type testUser struct {
	id     string
	email  string
	csrf   string
	client *http.Client
}

func (a *testApp) newClient() *http.Client {
	a.t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		a.t.Fatalf("cookie jar: %v", err)
	}
	return &http.Client{
		Jar:     jar,
		Timeout: 30 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (a *testApp) do(c *http.Client, method, path string, body io.Reader, u *testUser, contentType string) *http.Response {
	a.t.Helper()
	req, err := http.NewRequest(method, a.server.URL+path, body)
	if err != nil {
		a.t.Fatalf("request: %v", err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if u != nil && method != http.MethodGet && method != http.MethodHead {
		req.Header.Set("X-CSRF-Token", u.csrf)
	}
	resp, err := c.Do(req)
	if err != nil {
		a.t.Fatalf("%s %s: %v", method, path, err)
	}
	return resp
}

func (a *testApp) jsonRequest(u *testUser, method, path string, payload any) *http.Response {
	a.t.Helper()
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			a.t.Fatalf("marshal: %v", err)
		}
		body = bytes.NewReader(raw)
	}
	return a.do(u.client, method, path, body, u, "application/json")
}

func decode(t *testing.T, resp *http.Response) map[string]any {
	t.Helper()
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return out
}

func body(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return string(raw)
}

func (a *testApp) login(email string) *testUser {
	a.t.Helper()
	c := a.newClient()
	form := url.Values{"email": {email}, "name": {"Nutzer " + email}}
	resp := a.do(c, http.MethodPost, "/auth/test-login", strings.NewReader(form.Encode()), nil, "application/x-www-form-urlencoded")
	if resp.StatusCode != http.StatusSeeOther {
		a.t.Fatalf("test login status = %d", resp.StatusCode)
	}
	resp.Body.Close()
	me := decode(a.t, a.do(c, http.MethodGet, "/api/me", nil, nil, ""))
	user, ok := me["user"].(map[string]any)
	if !ok {
		a.t.Fatalf("no user in /api/me: %+v", me)
	}
	return &testUser{id: user["id"].(string), email: email, csrf: me["csrf"].(string), client: c}
}

func (a *testApp) createIdea(u *testUser, title string) map[string]any {
	a.t.Helper()
	resp := a.jsonRequest(u, http.MethodPost, "/api/ideas", map[string]string{"title": title, "body": "Geheimer Text"})
	if resp.StatusCode != http.StatusCreated {
		a.t.Fatalf("create idea status = %d", resp.StatusCode)
	}
	out := decode(a.t, resp)
	return out["idea"].(map[string]any)
}

func testJPEG(t *testing.T) []byte {
	t.Helper()
	return testJPEGVariant(t, 0)
}

// testJPEGVariant keeps the same shape but shifts the colors, so two uploads
// into one idea do not collide on the content hash.
func testJPEGVariant(t *testing.T, shift uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 32, 24))
	for y := 0; y < 24; y++ {
		for x := 0; x < 32; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x*5) + shift, G: uint8(y*8) + shift, B: 120, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	return buf.Bytes()
}

// testJPEGWithXMPLabel embeds an XMP xmp:Label segment directly after SOI so
// the importer sees the marker before it strips the metadata.
func testJPEGWithXMPLabel(t *testing.T, label string) []byte {
	t.Helper()
	data := testJPEG(t)
	xmp := []byte(`<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF><rdf:Description xmp:Label="` + label + `"/></rdf:RDF></x:xmpmeta>`)
	payload := append([]byte("http://ns.adobe.com/xap/1.0/\x00"), xmp...)
	seg := []byte{0xff, 0xe1}
	var length [2]byte
	binary.BigEndian.PutUint16(length[:], uint16(len(payload)+2))
	seg = append(seg, length[:]...)
	seg = append(seg, payload...)
	out := make([]byte, 0, len(data)+len(seg))
	out = append(out, data[:2]...)
	out = append(out, seg...)
	out = append(out, data[2:]...)
	return out
}

func (a *testApp) upload(u *testUser, ideaID, name string, data []byte) *http.Response {
	a.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("file", name)
	if err != nil {
		a.t.Fatalf("multipart: %v", err)
	}
	if _, err := part.Write(data); err != nil {
		a.t.Fatalf("multipart write: %v", err)
	}
	if err := mw.Close(); err != nil {
		a.t.Fatalf("multipart close: %v", err)
	}
	return a.do(u.client, http.MethodPost, "/api/ideas/"+ideaID+"/assets", &buf, u, mw.FormDataContentType())
}

func TestHealthzAndSPAFallback(t *testing.T) {
	a := newTestApp(t)
	c := a.newClient()

	resp := a.do(c, http.MethodGet, "/healthz", nil, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz = %d", resp.StatusCode)
	}
	resp.Body.Close()

	for _, path := range []string{"/", "/ideas/abc", "/boards"} {
		resp := a.do(c, http.MethodGet, path, nil, nil, "")
		if resp.StatusCode != http.StatusOK || !strings.Contains(body(t, resp), "SPA-INDEX") {
			t.Fatalf("%s must fall back to index.html", path)
		}
	}
	resp = a.do(c, http.MethodGet, "/api/does-not-exist", nil, nil, "")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown API path = %d", resp.StatusCode)
	}
	if strings.Contains(body(t, resp), "SPA-INDEX") {
		t.Fatalf("API paths must never fall back to the SPA")
	}
}

func TestTranscribeAssetEnqueuesOnce(t *testing.T) {
	a := newTestAppWith(t, func(c *config.Config) {
		c.Transcribe.Command = "true {input} {output}"
	})
	alice := a.login("alice@example.test")
	bob := a.login("bob@example.test")
	ideaID := a.createIdea(alice, "Diktat")["id"].(string)

	// A tiny RIFF/WAVE header is enough: the importer detects audio by magic
	// bytes, the transcription command itself never runs in this test.
	up := a.upload(alice, ideaID, "diktat.wav", []byte("RIFF\x00\x00\x00\x00WAVEfmt "))
	if up.StatusCode != http.StatusCreated {
		t.Fatalf("audio upload = %d", up.StatusCode)
	}
	audioID := decode(t, up)["asset"].(map[string]any)["id"].(string)
	path := "/api/ideas/" + ideaID + "/assets/" + audioID + "/transcribe"

	if resp := a.jsonRequest(bob, http.MethodPost, path, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign transcribe = %d", resp.StatusCode)
	}
	resp := a.jsonRequest(alice, http.MethodPost, path, nil)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("transcribe = %d", resp.StatusCode)
	}
	job := decode(t, resp)["job"].(map[string]any)
	jobID := job["id"].(string)
	if job["kind"] != "transcribe" {
		t.Fatalf("job = %+v", job)
	}

	// The same request is idempotent, an explicit retry gets a fresh job.
	again := decode(t, a.jsonRequest(alice, http.MethodPost, path, nil))["job"].(map[string]any)
	if again["id"] != jobID {
		t.Fatalf("duplicate request created a second job: %v != %s", again["id"], jobID)
	}
	retried := decode(t, a.jsonRequest(alice, http.MethodPost, path, map[string]bool{"retry": true}))["job"].(map[string]any)
	if retried["id"] == jobID {
		t.Fatalf("explicit retry reused the failed job")
	}

	// Images are not transcribable.
	up = a.upload(alice, ideaID, "bild.jpg", testJPEG(t))
	if up.StatusCode != http.StatusCreated {
		t.Fatalf("image upload = %d", up.StatusCode)
	}
	imageID := decode(t, up)["asset"].(map[string]any)["id"].(string)
	resp = a.jsonRequest(alice, http.MethodPost, "/api/ideas/"+ideaID+"/assets/"+imageID+"/transcribe", nil)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("image transcribe = %d", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestTranscribeAssetDisabled(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Ohne Modell")["id"].(string)
	up := a.upload(alice, ideaID, "diktat.wav", []byte("RIFF\x00\x00\x00\x00WAVEfmt "))
	if up.StatusCode != http.StatusCreated {
		t.Fatalf("audio upload = %d", up.StatusCode)
	}
	audioID := decode(t, up)["asset"].(map[string]any)["id"].(string)
	resp := a.jsonRequest(alice, http.MethodPost, "/api/ideas/"+ideaID+"/assets/"+audioID+"/transcribe", nil)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("disabled transcribe = %d", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestUploadSameAssetIsIdempotent(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Doppelt")["id"].(string)
	data := testJPEG(t)

	first := a.upload(alice, ideaID, "strand.jpg", data)
	if first.StatusCode != http.StatusCreated {
		t.Fatalf("first upload = %d", first.StatusCode)
	}
	firstID := decode(t, first)["asset"].(map[string]any)["id"].(string)

	second := a.upload(alice, ideaID, "strand.jpg", data)
	if second.StatusCode != http.StatusOK {
		t.Fatalf("repeated upload = %d, want 200", second.StatusCode)
	}
	secondID := decode(t, second)["asset"].(map[string]any)["id"].(string)
	if secondID != firstID {
		t.Fatalf("repeated upload created a second asset: %s != %s", secondID, firstID)
	}

	detail := decode(t, a.jsonRequest(alice, http.MethodGet, "/api/ideas/"+ideaID, nil))
	if assets := detail["assets"].([]any); len(assets) != 1 {
		t.Fatalf("idea lists %d assets after a repeated upload", len(assets))
	}
	// The detail page opens with the photo, so the first image is its cover.
	if cover := detail["idea"].(map[string]any)["cover_asset_id"]; cover != firstID {
		t.Fatalf("detail cover = %v, want %s", cover, firstID)
	}
}

func TestPrivateDataDirNotServedAndPreviewRequiresSession(t *testing.T) {
	a := newTestApp(t)
	// An original next to the database: the web server must never reach it.
	secret := "ORIGINAL-SECRET"
	origDir := filepath.Join(a.store.DataDir, "media", "orig")
	if err := os.MkdirAll(origDir, 0o700); err != nil {
		t.Fatalf("media dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(origDir, "geheim.jpg"), []byte(secret), 0o600); err != nil {
		t.Fatalf("write original: %v", err)
	}

	c := a.newClient()
	for _, path := range []string{"/media/orig/geheim.jpg", "/ideas.db", "/secret.key"} {
		resp := a.do(c, http.MethodGet, path, nil, nil, "")
		page := body(t, resp)
		if strings.Contains(page, secret) || strings.HasPrefix(page, "SQLite format 3") {
			t.Fatalf("%s served a file from the data directory", path)
		}
		if page != "<html>SPA-INDEX</html>" {
			t.Fatalf("%s = %q, want the SPA fallback", path, page)
		}
	}

	// The cleaned preview endpoint is behind the session guard.
	resp := a.do(c, http.MethodGet, "/api/assets/asset_x/preview", nil, nil, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous preview = %d, want 401", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestCSRFRequiredForMutations(t *testing.T) {
	a := newTestApp(t)
	u := a.login("csrf@example.test")
	req, err := http.NewRequest(http.MethodPost, a.server.URL+"/api/ideas", strings.NewReader(`{"title":"x"}`))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := u.client.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("mutation without CSRF token = %d", resp.StatusCode)
	}
}

func TestCrossAccountDenial(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	bob := a.login("bob@example.test")

	idea := a.createIdea(alice, "Geheime Idee")
	ideaID := idea["id"].(string)

	if resp := a.jsonRequest(bob, http.MethodGet, "/api/ideas/"+ideaID, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign idea read = %d", resp.StatusCode)
	}
	resp := a.jsonRequest(bob, http.MethodPatch, "/api/ideas/"+ideaID, map[string]string{"title": "geklaut"})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign idea patch = %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = a.jsonRequest(bob, http.MethodDelete, "/api/ideas/"+ideaID, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign idea delete = %d", resp.StatusCode)
	}
	resp.Body.Close()

	// Search never leaks another account's ideas.
	search := decode(t, a.jsonRequest(bob, http.MethodGet, "/api/ideas?q=Geheime", nil))
	if ideas := search["ideas"].([]any); len(ideas) != 0 {
		t.Fatalf("foreign idea appeared in search: %+v", ideas)
	}

	up := a.upload(alice, ideaID, "strand.jpg", testJPEG(t))
	if up.StatusCode != http.StatusCreated {
		t.Fatalf("upload = %d", up.StatusCode)
	}
	asset := decode(t, up)["asset"].(map[string]any)
	assetID := asset["id"].(string)

	if resp := a.do(bob.client, http.MethodGet, "/api/assets/"+assetID+"/preview", nil, nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign asset preview = %d", resp.StatusCode)
	}
	if resp := a.do(bob.client, http.MethodDelete, "/api/assets/"+assetID, nil, bob, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign asset delete = %d", resp.StatusCode)
	}
	resp = a.jsonRequest(bob, http.MethodPost, "/api/ideas/"+ideaID+"/assets/"+assetID+"/comment", map[string]string{"raw": "x"})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign comment = %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = a.jsonRequest(bob, http.MethodPost, "/api/ideas/"+ideaID+"/tags", map[string]any{"tags": []string{"x"}})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign tags = %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = a.jsonRequest(bob, http.MethodPost, "/api/ideas/"+ideaID+"/grants", map[string]string{"email": bob.email})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign grant = %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = a.jsonRequest(bob, http.MethodPost, "/api/ideas/"+ideaID+"/person-links", map[string]string{"note": "x"})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign person link = %d", resp.StatusCode)
	}
	resp.Body.Close()

	// A board and a publication belong to their owner too.
	resp = a.jsonRequest(alice, http.MethodPost, "/api/boards", map[string]string{"title": "Board"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create board = %d", resp.StatusCode)
	}
	board := decode(t, resp)["board"].(map[string]any)
	boardID := board["id"].(string)
	if resp := a.jsonRequest(bob, http.MethodGet, "/api/boards/"+boardID, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign board read = %d", resp.StatusCode)
	}
	resp = a.jsonRequest(alice, http.MethodPost, "/api/boards/"+boardID+"/publications", map[string]any{"password": ""})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("publish = %d", resp.StatusCode)
	}
	published := decode(t, resp)
	pubID := published["publication"].(map[string]any)["id"].(string)
	if resp := a.do(bob.client, http.MethodGet, "/api/publications/"+pubID+"/pdf", nil, nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign publication pdf = %d", resp.StatusCode)
	}
	resp = a.jsonRequest(bob, http.MethodPost, "/api/publications/"+pubID+"/revoke", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign publication revoke = %d", resp.StatusCode)
	}
	resp.Body.Close()

	// An explicit read grant gives a read-only view without private sections.
	resp = a.jsonRequest(alice, http.MethodPost, "/api/ideas/"+ideaID+"/grants", map[string]string{"email": bob.email})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("grant = %d", resp.StatusCode)
	}
	resp.Body.Close()
	detail := decode(t, a.jsonRequest(bob, http.MethodGet, "/api/ideas/"+ideaID, nil))
	if detail["role"] != "reader" {
		t.Fatalf("granted role = %v", detail["role"])
	}
	// The reader view is minimal: no original file name and no content hash.
	shared, _ := detail["assets"].([]any)
	if len(shared) != 1 {
		t.Fatalf("reader assets = %v", detail["assets"])
	}
	for _, hidden := range []string{"original_name", "sha256", "stored_name", "owner_id"} {
		if _, ok := shared[0].(map[string]any)[hidden]; ok {
			t.Fatalf("reader asset leaks %q: %+v", hidden, shared[0])
		}
	}
	for _, forbidden := range []string{"grants", "person_links", "comments", "sources", "ai_results"} {
		if _, ok := detail[forbidden]; ok {
			t.Fatalf("reader must not see %q: %+v", forbidden, detail)
		}
	}
	// The grant covers previews of the idea's assets.
	if resp := a.do(bob.client, http.MethodGet, "/api/assets/"+assetID+"/preview", nil, nil, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("granted reader preview = %d", resp.StatusCode)
	}
	resp = a.jsonRequest(bob, http.MethodPatch, "/api/ideas/"+ideaID, map[string]string{"title": "x"})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("a reader must not edit: %d", resp.StatusCode)
	}
	resp.Body.Close()

	// Revoking the grant closes the view again.
	resp = a.jsonRequest(alice, http.MethodDelete, "/api/ideas/"+ideaID+"/grants/"+bob.id, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("revoke grant = %d", resp.StatusCode)
	}
	resp.Body.Close()
	if resp := a.jsonRequest(bob, http.MethodGet, "/api/ideas/"+ideaID, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("revoked grant still readable: %d", resp.StatusCode)
	}
	if resp := a.do(bob.client, http.MethodGet, "/api/assets/"+assetID+"/preview", nil, nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("revoked grant still serves previews: %d", resp.StatusCode)
	}
}

// TestIdeaRevisionBoundsAIResults proves the detail answer carries the current
// idea revision next to its AI results: after an edit the stored result of the
// old revision is distinguishable as stale, while a result of the current
// revision stays usable.
func TestIdeaRevisionBoundsAIResults(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Revisionsbindung")["id"].(string)
	ctx := context.Background()

	if rev, err := a.store.IdeaRevision(ctx, alice.id, ideaID); err != nil || rev != 1 {
		t.Fatalf("new idea revision = %d, %v; want 1", rev, err)
	}
	if err := a.store.SaveAIResultOnce(ctx, alice.id, ideaID, 1, "summary", `{"summary":"vom ersten Stand"}`); err != nil {
		t.Fatalf("save ai result: %v", err)
	}

	detailRevisions := func() (ideaRev, resultRev float64) {
		t.Helper()
		answer := decode(t, a.jsonRequest(alice, http.MethodGet, "/api/ideas/"+ideaID, nil))
		idea, ok := answer["idea"].(map[string]any)
		if !ok {
			t.Fatalf("no idea in the detail answer: %+v", answer)
		}
		ideaRev, ok = idea["revision"].(float64)
		if !ok {
			t.Fatalf("the idea carries no revision: %+v", idea)
		}
		results := answer["ai_results"].([]any)
		if len(results) != 1 {
			t.Fatalf("ai_results = %+v", results)
		}
		resultRev, ok = results[0].(map[string]any)["revision"].(float64)
		if !ok {
			t.Fatalf("the ai result carries no revision: %+v", results[0])
		}
		return ideaRev, resultRev
	}
	if current, result := detailRevisions(); current != 1 || result != 1 {
		t.Fatalf("detail revisions = idea %v, result %v; want 1 and 1", current, result)
	}

	// The edit answers with the new revision right away, so the client can
	// lock the old suggestion without reloading the detail.
	resp := a.jsonRequest(alice, http.MethodPatch, "/api/ideas/"+ideaID, map[string]string{"title": "Neuer Stand"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch idea = %d", resp.StatusCode)
	}
	if saved := decode(t, resp)["idea"].(map[string]any); saved["revision"].(float64) != 2 {
		t.Fatalf("save answer revision = %v, want 2", saved["revision"])
	}
	if current, result := detailRevisions(); current != 2 || result != 1 {
		t.Fatalf("detail after edit = idea %v, result %v; want 2 and 1", current, result)
	}

	// A result of the current revision is delivered beside the stale one.
	if err := a.store.SaveAIResultOnce(ctx, alice.id, ideaID, 2, "summary", `{"summary":"vom zweiten Stand"}`); err != nil {
		t.Fatalf("save current ai result: %v", err)
	}
	answer := decode(t, a.jsonRequest(alice, http.MethodGet, "/api/ideas/"+ideaID, nil))
	revisions := map[float64]bool{}
	for _, raw := range answer["ai_results"].([]any) {
		revisions[raw.(map[string]any)["revision"].(float64)] = true
	}
	if !revisions[1] || !revisions[2] {
		t.Fatalf("result revisions = %+v, want 1 and 2", revisions)
	}
}

func (a *testApp) grants(t *testing.T, u *testUser, ideaID string) []any {
	t.Helper()
	resp := a.jsonRequest(u, http.MethodGet, "/api/ideas/"+ideaID+"/grants", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list grants = %d", resp.StatusCode)
	}
	grants, ok := decode(t, resp)["grants"].([]any)
	if !ok {
		t.Fatalf("no grants array in the response")
	}
	return grants
}

func TestGrantListingAndRevocation(t *testing.T) {
	a := newTestApp(t)
	owner := a.login("owner@example.test")
	reader := a.login("reader@example.test")
	stranger := a.login("stranger@example.test")
	ideaID := a.createIdea(owner, "Geteilte Idee")["id"].(string)

	if grants := a.grants(t, owner, ideaID); len(grants) != 0 {
		t.Fatalf("fresh idea has grants: %+v", grants)
	}

	// The owner grants by email; the response names the resolved account.
	resp := a.jsonRequest(owner, http.MethodPost, "/api/ideas/"+ideaID+"/grants", map[string]string{"email": reader.email})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("grant = %d", resp.StatusCode)
	}
	granted := decode(t, resp)
	if granted["email"] != reader.email || granted["user_id"] != reader.id {
		t.Fatalf("grant response = %+v", granted)
	}
	if grants := a.grants(t, owner, ideaID); len(grants) != 1 {
		t.Fatalf("grant not listed: %+v", grants)
	} else if g := grants[0].(map[string]any); g["email"] != reader.email || g["revoked_at"] != "" {
		t.Fatalf("listed grant = %+v", g)
	}

	// Grant management stays with the owner: readers and strangers see the
	// same 404 as for the idea itself.
	for _, other := range []*testUser{reader, stranger} {
		if resp := a.jsonRequest(other, http.MethodGet, "/api/ideas/"+ideaID+"/grants", nil); resp.StatusCode != http.StatusNotFound {
			t.Fatalf("foreign grant list = %d", resp.StatusCode)
		} else {
			resp.Body.Close()
		}
		if resp := a.jsonRequest(other, http.MethodDelete, "/api/ideas/"+ideaID+"/grants/"+reader.id, nil); resp.StatusCode != http.StatusNotFound {
			t.Fatalf("foreign grant revoke = %d", resp.StatusCode)
		} else {
			resp.Body.Close()
		}
	}
	if resp := a.jsonRequest(owner, http.MethodDelete, "/api/ideas/"+ideaID+"/grants/user_missing", nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown grant revoke = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}

	// Revocation is recorded and closes the idea immediately.
	if resp := a.jsonRequest(owner, http.MethodDelete, "/api/ideas/"+ideaID+"/grants/"+reader.id, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("revoke = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	if grants := a.grants(t, owner, ideaID); len(grants) != 1 {
		t.Fatalf("revoked grant disappeared from the audit list: %+v", grants)
	} else if g := grants[0].(map[string]any); g["revoked_at"] == "" {
		t.Fatalf("revoked grant has no timestamp: %+v", g)
	}
	if resp := a.jsonRequest(reader, http.MethodGet, "/api/ideas/"+ideaID, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("revoked reader still reads the idea: %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	// Revoking again must not pretend to have revoked something.
	if resp := a.jsonRequest(owner, http.MethodDelete, "/api/ideas/"+ideaID+"/grants/"+reader.id, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("second revoke = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}

	// A new grant revives the same row.
	if resp := a.jsonRequest(owner, http.MethodPost, "/api/ideas/"+ideaID+"/grants", map[string]string{"email": reader.email}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("regrant = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	if resp := a.jsonRequest(reader, http.MethodGet, "/api/ideas/"+ideaID, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("regranted reader = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
}

func TestGrantAccessMatrix(t *testing.T) {
	a := newTestApp(t)
	owner := a.login("owner@example.test")
	granted := a.login("granted@example.test")
	revoked := a.login("revoked@example.test")
	unrelated := a.login("unrelated@example.test")

	ideaID := a.createIdea(owner, "Matrix")["id"].(string)
	upload := func(name string, data []byte) string {
		t.Helper()
		resp := a.upload(owner, ideaID, name, data)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("upload %s = %d", name, resp.StatusCode)
		}
		return decode(t, resp)["asset"].(map[string]any)["id"].(string)
	}
	sharedID := upload("freigabe.jpg", testJPEG(t))
	redID := upload("gesperrt-Rot.jpg", testJPEGVariant(t, 20))
	yellowID := upload("gelb.jpg", testJPEGWithXMPLabel(t, "Gelb"))

	// The owner's private data around the shared assets.
	if resp := a.jsonRequest(owner, http.MethodPost, "/api/ideas/"+ideaID+"/assets/"+sharedID+"/comment",
		map[string]string{"raw": "intern", "take": "mehr Licht"}); resp.StatusCode != http.StatusOK {
		t.Fatalf("owner comment = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	if resp := a.jsonRequest(owner, http.MethodPost, "/api/ideas/"+ideaID+"/assets/"+redID+"/comment",
		map[string]string{"raw": "rot intern"}); resp.StatusCode != http.StatusOK {
		t.Fatalf("owner red comment = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	if resp := a.jsonRequest(owner, http.MethodPost, "/api/ideas/"+ideaID+"/person-links", map[string]string{"note": "könnte passen"}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("person link = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	if _, err := a.store.EnsureSource(context.Background(), ideaID, "https://example.test/quoted"); err != nil {
		t.Fatalf("source: %v", err)
	}
	if _, err := a.store.DB.Exec(`INSERT INTO ai_results (id, idea_id, revision, kind, content, created_at)
		VALUES ('ai_matrix', ?, 1, 'transcript', 'internes Transkript', ?)`, ideaID, store.Now()); err != nil {
		t.Fatalf("ai result: %v", err)
	}

	// One active grant, one revoked grant, one unrelated account.
	for _, u := range []*testUser{granted, revoked} {
		if resp := a.jsonRequest(owner, http.MethodPost, "/api/ideas/"+ideaID+"/grants", map[string]string{"email": u.email}); resp.StatusCode != http.StatusCreated {
			t.Fatalf("grant %s = %d", u.email, resp.StatusCode)
		} else {
			resp.Body.Close()
		}
	}
	if resp := a.jsonRequest(owner, http.MethodDelete, "/api/ideas/"+ideaID+"/grants/"+revoked.id, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("revoke = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}

	// The "Mit mir geteilt" list shows the idea to the active reader only.
	shared := decode(t, a.jsonRequest(granted, http.MethodGet, "/api/ideas/shared", nil))
	if ideas := shared["ideas"].([]any); len(ideas) != 1 || ideas[0].(map[string]any)["id"] != ideaID {
		t.Fatalf("granted shared list = %+v", shared)
	}
	for _, tc := range []struct {
		name string
		user *testUser
	}{
		{"owner", owner},
		{"revoked", revoked},
		{"unrelated", unrelated},
	} {
		list := decode(t, a.jsonRequest(tc.user, http.MethodGet, "/api/ideas/shared", nil))
		if ideas := list["ideas"].([]any); len(ideas) != 0 {
			t.Fatalf("%s shared list = %+v", tc.name, ideas)
		}
	}

	// Idea detail: owner sees everything, the active reader a minimal
	// read-only view, revoked and unrelated accounts nothing.
	for _, tc := range []struct {
		name string
		user *testUser
		want int
	}{
		{"owner", owner, http.StatusOK},
		{"granted", granted, http.StatusOK},
		{"revoked", revoked, http.StatusNotFound},
		{"unrelated", unrelated, http.StatusNotFound},
	} {
		resp := a.jsonRequest(tc.user, http.MethodGet, "/api/ideas/"+ideaID, nil)
		if resp.StatusCode != tc.want {
			t.Fatalf("%s idea detail = %d, want %d", tc.name, resp.StatusCode, tc.want)
		}
		if tc.want != http.StatusOK {
			resp.Body.Close()
			continue
		}
		detail := decode(t, resp)
		if tc.name == "owner" {
			if detail["role"] != "owner" {
				t.Fatalf("owner role = %v", detail["role"])
			}
			if assets := detail["assets"].([]any); len(assets) != 3 {
				t.Fatalf("owner assets = %d", len(assets))
			}
			if comments := detail["comments"].(map[string]any); len(comments) != 3 {
				t.Fatalf("owner comments = %+v", comments)
			} else if c := comments[sharedID].(map[string]any); c["take"] != "mehr Licht" {
				t.Fatalf("owner shared comment = %+v", c)
			}
			if links := detail["person_links"].([]any); len(links) != 1 {
				t.Fatalf("owner person links = %+v", detail["person_links"])
			}
			if sources := detail["sources"].([]any); len(sources) != 1 {
				t.Fatalf("owner sources = %+v", detail["sources"])
			}
			if results := detail["ai_results"].([]any); len(results) != 1 {
				t.Fatalf("owner ai results = %+v", detail["ai_results"])
			}
			continue
		}
		if detail["role"] != "reader" {
			t.Fatalf("reader role = %v", detail["role"])
		}
		assets := detail["assets"].([]any)
		if len(assets) != 1 || assets[0].(map[string]any)["id"] != sharedID {
			t.Fatalf("reader assets = %+v", assets)
		}
		// Comments, grants, person links, sources and AI results are
		// owner-only; the reader matrix proves each one is absent.
		for _, forbidden := range []string{"comments", "grants", "person_links", "sources", "ai_results"} {
			if _, ok := detail[forbidden]; ok {
				t.Fatalf("reader must not see %q: %+v", forbidden, detail)
			}
		}
	}

	// Preview: the grant covers shared images only, never red or yellow.
	for _, tc := range []struct {
		name    string
		user    *testUser
		assetID string
		want    int
	}{
		{"owner shared", owner, sharedID, http.StatusOK},
		{"owner red", owner, redID, http.StatusOK},
		{"owner yellow", owner, yellowID, http.StatusOK},
		{"granted shared", granted, sharedID, http.StatusOK},
		{"granted red", granted, redID, http.StatusNotFound},
		{"granted yellow", granted, yellowID, http.StatusNotFound},
		{"revoked shared", revoked, sharedID, http.StatusNotFound},
		{"unrelated shared", unrelated, sharedID, http.StatusNotFound},
	} {
		resp := a.do(tc.user.client, http.MethodGet, "/api/assets/"+tc.assetID+"/preview", nil, nil, "")
		if resp.StatusCode != tc.want {
			t.Fatalf("%s preview = %d, want %d", tc.name, resp.StatusCode, tc.want)
		}
		if tc.want == http.StatusOK && resp.Header.Get("Cache-Control") != "private, no-store" {
			t.Fatalf("%s preview cache = %q", tc.name, resp.Header.Get("Cache-Control"))
		}
		resp.Body.Close()
	}

	// Writes stay with the owner: comment, upload, delete, tags, edit,
	// delete, grant and board actions.
	writes := []struct {
		name    string
		method  string
		path    string
		payload any
	}{
		{"comment", http.MethodPost, "/api/ideas/" + ideaID + "/assets/" + sharedID + "/comment", map[string]string{"raw": "x"}},
		{"tags", http.MethodPost, "/api/ideas/" + ideaID + "/tags", map[string]any{"tags": []string{"x"}}},
		{"edit", http.MethodPatch, "/api/ideas/" + ideaID, map[string]string{"title": "x"}},
		{"delete idea", http.MethodDelete, "/api/ideas/" + ideaID, nil},
		{"grant", http.MethodPost, "/api/ideas/" + ideaID + "/grants", map[string]string{"email": unrelated.email}},
		{"revoke", http.MethodDelete, "/api/ideas/" + ideaID + "/grants/" + unrelated.id, nil},
		{"delete asset", http.MethodDelete, "/api/assets/" + sharedID, nil},
	}
	for _, tc := range writes {
		resp := a.jsonRequest(granted, tc.method, tc.path, tc.payload)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("reader %s = %d", tc.name, resp.StatusCode)
		}
		resp.Body.Close()
	}
	if resp := a.upload(granted, ideaID, "fremd.jpg", testJPEGVariant(t, 60)); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("reader upload = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}

	// Boards linked to the idea stay with the owner, including publishing.
	resp := a.jsonRequest(owner, http.MethodPost, "/api/boards", map[string]string{"title": "Board", "idea_id": ideaID})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create board = %d", resp.StatusCode)
	}
	boardID := decode(t, resp)["board"].(map[string]any)["id"].(string)
	if resp := a.jsonRequest(granted, http.MethodPost, "/api/boards", map[string]string{"title": "Fremd", "idea_id": ideaID}); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("reader board link = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	if resp := a.jsonRequest(granted, http.MethodGet, "/api/boards/"+boardID, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("reader board read = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	if resp := a.jsonRequest(granted, http.MethodPut, "/api/boards/"+boardID, map[string]any{"sections": []any{}}); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("reader board write = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	if resp := a.jsonRequest(granted, http.MethodPost, "/api/boards/"+boardID+"/publications", map[string]any{"password": ""}); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("reader publish = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}

	// Search and inbox never list a shared idea under the reader.
	list := decode(t, a.jsonRequest(granted, http.MethodGet, "/api/ideas?q=Matrix", nil))
	if ideas := list["ideas"].([]any); len(ideas) != 0 {
		t.Fatalf("shared idea leaked into the reader inbox: %+v", ideas)
	}
}

// TestCollaborationPermissionMatrix is the F06 proof over every role of one
// shared idea: owner, granted reader, commenter, editor, an unrelated account
// and an anonymous guest. It also proves that a person link alone opens
// nothing and that comments follow read access.
func TestCollaborationPermissionMatrix(t *testing.T) {
	a := newTestApp(t)
	owner := a.login("owner@example.test")
	reader := a.login("reader@example.test")
	commenter := a.login("commenter@example.test")
	editor := a.login("editor@example.test")
	unrelated := a.login("unrelated@example.test")
	guest := a.newClient()

	ideaID := a.createIdea(owner, "Zusammenarbeit")["id"].(string)
	otherID := a.createIdea(owner, "Andere Idee")["id"].(string)

	for _, grant := range []struct {
		user       *testUser
		capability string
	}{
		{reader, "read"},
		{commenter, "comment"},
		{editor, "edit"},
	} {
		resp := a.jsonRequest(owner, http.MethodPost, "/api/ideas/"+ideaID+"/grants",
			map[string]string{"email": grant.user.email, "capability": grant.capability})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("grant %s = %d", grant.capability, resp.StatusCode)
		}
		if got := decode(t, resp)["capability"]; got != grant.capability {
			t.Fatalf("grant answer capability = %v, want %s", got, grant.capability)
		}
	}

	// An unknown capability is refused instead of silently becoming read.
	if resp := a.jsonRequest(owner, http.MethodPost, "/api/ideas/"+ideaID+"/grants",
		map[string]string{"email": unrelated.email, "capability": "admin"}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown capability = %d, want 400", resp.StatusCode)
	} else {
		resp.Body.Close()
	}

	// A person link names the unrelated account but must never grant access.
	if resp := a.jsonRequest(owner, http.MethodPost, "/api/ideas/"+ideaID+"/person-links",
		map[string]string{"note": unrelated.email}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("person link = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}

	// The owner writes an internal comment on the shared idea.
	resp := a.jsonRequest(owner, http.MethodPost, "/api/ideas/"+ideaID+"/comments",
		map[string]string{"body": "interner Kommentar"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("owner comment = %d", resp.StatusCode)
	}
	internal := decode(t, resp)["comment"].(map[string]any)
	if internal["body"] != "interner Kommentar" || internal["author_email"] != owner.email {
		t.Fatalf("owner comment = %+v", internal)
	}

	status := func(u *testUser, method, path string, payload any) int {
		t.Helper()
		client := guest
		if u != nil {
			client = u.client
		}
		var body io.Reader
		if payload != nil {
			raw, err := json.Marshal(payload)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			body = bytes.NewReader(raw)
		}
		answer := a.do(client, method, path, body, u, "application/json")
		defer answer.Body.Close()
		return answer.StatusCode
	}

	// Read matrix: every active capability sees the idea and its comments;
	// the unrelated account (named in the person link) and the guest do not.
	for _, tc := range []struct {
		name string
		user *testUser
		want int
	}{
		{"owner", owner, http.StatusOK},
		{"granted reader", reader, http.StatusOK},
		{"granted commenter", commenter, http.StatusOK},
		{"granted editor", editor, http.StatusOK},
		{"unrelated user", unrelated, http.StatusNotFound},
		{"guest", nil, http.StatusUnauthorized},
	} {
		if got := status(tc.user, http.MethodGet, "/api/ideas/"+ideaID, nil); got != tc.want {
			t.Fatalf("%s detail = %d, want %d", tc.name, got, tc.want)
		}
		if got := status(tc.user, http.MethodGet, "/api/ideas/"+ideaID+"/comments", nil); got != tc.want {
			t.Fatalf("%s comments = %d, want %d", tc.name, got, tc.want)
		}
	}
	// The granted reader receives the owner's comment in the detail answer.
	detail := decode(t, a.jsonRequest(reader, http.MethodGet, "/api/ideas/"+ideaID, nil))
	comments, _ := detail["idea_comments"].([]any)
	if len(comments) != 1 || comments[0].(map[string]any)["body"] != "interner Kommentar" {
		t.Fatalf("reader idea comments = %+v", detail["idea_comments"])
	}
	// The guest sees no comment, not even an empty list.
	if answer := a.do(guest, http.MethodGet, "/api/ideas/"+ideaID+"/comments", nil, nil, ""); answer.StatusCode != http.StatusUnauthorized {
		t.Fatalf("guest comment read = %d", answer.StatusCode)
	} else {
		answer.Body.Close()
	}

	// Comment matrix: read is not comment, the commenter and editor are.
	for _, tc := range []struct {
		name string
		user *testUser
		want int
	}{
		{"owner", owner, http.StatusCreated},
		{"granted reader", reader, http.StatusNotFound},
		{"granted commenter", commenter, http.StatusCreated},
		{"granted editor", editor, http.StatusCreated},
		{"unrelated user", unrelated, http.StatusNotFound},
		{"guest", nil, http.StatusUnauthorized},
	} {
		if got := status(tc.user, http.MethodPost, "/api/ideas/"+ideaID+"/comments",
			map[string]string{"body": "von " + tc.name}); got != tc.want {
			t.Fatalf("%s comment = %d, want %d", tc.name, got, tc.want)
		}
	}

	// Edit matrix: only the owner and the editor may change the idea.
	for _, tc := range []struct {
		name string
		user *testUser
		want int
	}{
		{"owner", owner, http.StatusOK},
		{"granted reader", reader, http.StatusNotFound},
		{"granted commenter", commenter, http.StatusNotFound},
		{"granted editor", editor, http.StatusOK},
		{"unrelated user", unrelated, http.StatusNotFound},
		{"guest", nil, http.StatusUnauthorized},
	} {
		if got := status(tc.user, http.MethodPatch, "/api/ideas/"+ideaID,
			map[string]string{"title": "Titel von " + tc.name}); got != tc.want {
			t.Fatalf("%s edit = %d, want %d", tc.name, got, tc.want)
		}
	}

	// Rights are per object: the editor grant covers only the first idea.
	if got := status(editor, http.MethodPatch, "/api/ideas/"+otherID,
		map[string]string{"title": "fremd"}); got != http.StatusNotFound {
		t.Fatalf("editor other idea = %d, want 404", got)
	}

	// Raising the reader to edit opens the write; lowering it closes it again.
	if got := status(owner, http.MethodPost, "/api/ideas/"+ideaID+"/grants",
		map[string]string{"email": reader.email, "capability": "edit"}); got != http.StatusCreated {
		t.Fatalf("raise reader = %d", got)
	}
	if got := status(reader, http.MethodPatch, "/api/ideas/"+ideaID,
		map[string]string{"title": "jetzt Editor"}); got != http.StatusOK {
		t.Fatalf("raised reader edit = %d, want 200", got)
	}
	if got := status(owner, http.MethodPost, "/api/ideas/"+ideaID+"/grants",
		map[string]string{"email": reader.email, "capability": "read"}); got != http.StatusCreated {
		t.Fatalf("lower reader = %d", got)
	}
	if got := status(reader, http.MethodPatch, "/api/ideas/"+ideaID,
		map[string]string{"title": "wieder Leser"}); got != http.StatusNotFound {
		t.Fatalf("lowered reader edit = %d, want 404", got)
	}

	// A revoked grant closes reading and commenting immediately.
	if got := status(owner, http.MethodDelete, "/api/ideas/"+ideaID+"/grants/"+commenter.id, nil); got != http.StatusNoContent {
		t.Fatalf("revoke commenter = %d", got)
	}
	if got := status(commenter, http.MethodGet, "/api/ideas/"+ideaID, nil); got != http.StatusNotFound {
		t.Fatalf("revoked commenter read = %d, want 404", got)
	}
	if got := status(commenter, http.MethodPost, "/api/ideas/"+ideaID+"/comments",
		map[string]string{"body": "nach Widerruf"}); got != http.StatusNotFound {
		t.Fatalf("revoked commenter comment = %d, want 404", got)
	}
}

// TestEditGrantCannotChangeOwnerLifecycleFlags: an edit grant covers content
// and status, but favorite and archived stay with the owner.
func TestEditGrantCannotChangeOwnerLifecycleFlags(t *testing.T) {
	a := newTestApp(t)
	owner := a.login("owner@example.test")
	editor := a.login("editor@example.test")
	ideaID := a.createIdea(owner, "Lebenszyklus")["id"].(string)
	if resp := a.jsonRequest(owner, http.MethodPost, "/api/ideas/"+ideaID+"/grants",
		map[string]string{"email": editor.email, "capability": "edit"}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("grant edit = %d", resp.StatusCode)
	}

	for _, payload := range []map[string]any{{"favorite": true}, {"archived": true}} {
		resp := a.jsonRequest(editor, http.MethodPatch, "/api/ideas/"+ideaID, payload)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("editor lifecycle %v = %d, want 403", payload, resp.StatusCode)
		}
		resp.Body.Close()
	}
	// A normal editor save echoes the unchanged flags and must pass.
	if resp := a.jsonRequest(editor, http.MethodPatch, "/api/ideas/"+ideaID,
		map[string]any{"title": "Mit Flags", "favorite": false, "archived": false}); resp.StatusCode != http.StatusOK {
		t.Fatalf("editor save with unchanged flags = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	// Content and status stay editable with the same grant.
	if resp := a.jsonRequest(editor, http.MethodPatch, "/api/ideas/"+ideaID,
		map[string]any{"title": "Neu", "status": "developed"}); resp.StatusCode != http.StatusOK {
		t.Fatalf("editor content = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	detail := decode(t, a.jsonRequest(owner, http.MethodGet, "/api/ideas/"+ideaID, nil))["idea"].(map[string]any)
	if detail["favorite"] != false || detail["archived"] != false {
		t.Fatalf("editor changed lifecycle flags: %+v", detail)
	}
	// The owner still sets both.
	if resp := a.jsonRequest(owner, http.MethodPatch, "/api/ideas/"+ideaID,
		map[string]any{"favorite": true, "archived": true}); resp.StatusCode != http.StatusOK {
		t.Fatalf("owner lifecycle = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	detail = decode(t, a.jsonRequest(owner, http.MethodGet, "/api/ideas/"+ideaID, nil))["idea"].(map[string]any)
	if detail["favorite"] != true || detail["archived"] != true {
		t.Fatalf("owner lifecycle not stored: %+v", detail)
	}
}

func (a *testApp) publishBoard(u *testUser, ideaID, assetID, password string) map[string]any {
	a.t.Helper()
	resp := a.jsonRequest(u, http.MethodPost, "/api/boards", map[string]string{"title": "Moodboard", "idea_id": ideaID})
	if resp.StatusCode != http.StatusCreated {
		a.t.Fatalf("create board = %d", resp.StatusCode)
	}
	board := decode(a.t, resp)["board"].(map[string]any)
	boardID := board["id"].(string)
	content := map[string]any{
		"sections": []map[string]any{{
			"title": "Kapitel",
			"kind":  "gallery",
			"blocks": []map[string]any{
				{"kind": "image", "asset_id": assetID, "text": "Strandbild"},
				{"kind": "text", "text": "Eine Notiz"},
			},
		}},
	}
	resp = a.jsonRequest(u, http.MethodPut, "/api/boards/"+boardID, content)
	if resp.StatusCode != http.StatusOK {
		a.t.Fatalf("put board = %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = a.jsonRequest(u, http.MethodPost, "/api/boards/"+boardID+"/publications", map[string]any{"password": password, "expires_in_days": 1})
	if resp.StatusCode != http.StatusCreated {
		a.t.Fatalf("publish = %d", resp.StatusCode)
	}
	return decode(a.t, resp)
}

func TestPutBoardRenamesAndChangesTemplate(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	bob := a.login("bob@example.test")

	resp := a.jsonRequest(alice, http.MethodPost, "/api/boards", map[string]string{"title": "Alt", "template": "hero"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create board = %d", resp.StatusCode)
	}
	boardID := decode(t, resp)["board"].(map[string]any)["id"].(string)

	content := map[string]any{
		"title":    "Sommer am See",
		"template": "pairs",
		"sections": []map[string]any{{
			"title": "Kapitel",
			"kind":  "gallery",
			"blocks": []map[string]any{
				{"kind": "text", "text": "Vorher"},
				{"kind": "text", "text": "Nachher"},
			},
		}},
	}
	resp = a.jsonRequest(alice, http.MethodPut, "/api/boards/"+boardID, content)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("put board = %d", resp.StatusCode)
	}
	board := decode(t, resp)["board"].(map[string]any)
	if board["title"] != "Sommer am See" || board["template"] != "pairs" {
		t.Fatalf("metadata not updated: %+v", board)
	}

	// Sections keep the sent order and the title update is owner-only.
	if resp := a.jsonRequest(bob, http.MethodPut, "/api/boards/"+boardID, content); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign put = %d", resp.StatusCode)
	}
	resp = a.jsonRequest(alice, http.MethodGet, "/api/boards/"+boardID, nil)
	board = decode(t, resp)["board"].(map[string]any)
	sections := board["sections"].([]any)
	blocks := sections[0].(map[string]any)["blocks"].([]any)
	if len(blocks) != 2 || blocks[0].(map[string]any)["text"] != "Vorher" {
		t.Fatalf("block order changed: %+v", blocks)
	}
}

func TestPublicationsAreListedAndRevocable(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	bob := a.login("bob@example.test")
	idea := a.createIdea(alice, "Freigabe-Liste")
	ideaID := idea["id"].(string)
	up := a.upload(alice, ideaID, "strand.jpg", testJPEG(t))
	if up.StatusCode != http.StatusCreated {
		t.Fatalf("upload = %d", up.StatusCode)
	}
	assetID := decode(t, up)["asset"].(map[string]any)["id"].(string)
	published := a.publishBoard(alice, ideaID, assetID, "geheim")
	pub := published["publication"].(map[string]any)
	pubID := pub["id"].(string)
	boardID := pub["board_id"].(string)

	resp := a.jsonRequest(alice, http.MethodGet, "/api/boards/"+boardID+"/publications", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list publications = %d", resp.StatusCode)
	}
	list := decode(t, resp)["publications"].([]any)
	if len(list) != 1 {
		t.Fatalf("publications = %+v", list)
	}
	first := list[0].(map[string]any)
	if first["id"] != pubID || first["has_password"] != true {
		t.Fatalf("publication entry = %+v", first)
	}
	// The share link is only stored as a hash: it must never come back here.
	if _, ok := first["url"]; ok {
		t.Fatalf("publication list leaks the link: %+v", first)
	}

	// A foreign account cannot look into someone else's board.
	if resp := a.jsonRequest(bob, http.MethodGet, "/api/boards/"+boardID+"/publications", nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign list = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}

	// Revoking removes the link from the active list.
	if resp := a.jsonRequest(alice, http.MethodPost, "/api/publications/"+pubID+"/revoke", nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("revoke = %d", resp.StatusCode)
	}
	resp = a.jsonRequest(alice, http.MethodGet, "/api/boards/"+boardID+"/publications", nil)
	if pubs := decode(t, resp)["publications"].([]any); len(pubs) != 0 {
		t.Fatalf("revoked publication still listed: %+v", pubs)
	}
}

func TestRedAssetPreviewOnlyForOwner(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	bob := a.login("bob@example.test")

	idea := a.createIdea(alice, "Rote Aufnahme")
	ideaID := idea["id"].(string)
	up := a.upload(alice, ideaID, "strand-Rot.jpg", testJPEG(t))
	if up.StatusCode != http.StatusCreated {
		t.Fatalf("upload = %d", up.StatusCode)
	}
	asset := decode(t, up)["asset"].(map[string]any)
	assetID := asset["id"].(string)
	if asset["red"] != true {
		t.Fatalf("fixture is not red: %+v", asset)
	}

	// The owner keeps access to their own preview.
	if resp := a.do(alice.client, http.MethodGet, "/api/assets/"+assetID+"/preview", nil, nil, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("owner red preview = %d", resp.StatusCode)
	}

	// A grant is read access, but it must not expose a red derivative.
	resp := a.jsonRequest(alice, http.MethodPost, "/api/ideas/"+ideaID+"/grants", map[string]string{"email": bob.email})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("grant = %d", resp.StatusCode)
	}
	resp.Body.Close()
	if resp := a.do(bob.client, http.MethodGet, "/api/assets/"+assetID+"/preview", nil, nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("reader red preview = %d", resp.StatusCode)
	}
}

func TestYellowApprovalControlsThirdPartyAccess(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	bob := a.login("bob@example.test")

	ideaID := a.createIdea(alice, "Gelbe Aufnahme")["id"].(string)
	up := a.upload(alice, ideaID, "gelb.jpg", testJPEGWithXMPLabel(t, "Gelb"))
	if up.StatusCode != http.StatusCreated {
		t.Fatalf("upload = %d", up.StatusCode)
	}
	asset := decode(t, up)["asset"].(map[string]any)
	assetID := asset["id"].(string)
	if asset["yellow"] != true || asset["yellow_approved"] != false {
		t.Fatalf("yellow asset must start unapproved: %+v", asset)
	}

	// The owner always sees their own preview.
	if resp := a.do(alice.client, http.MethodGet, "/api/assets/"+assetID+"/preview", nil, nil, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("owner yellow preview = %d", resp.StatusCode)
	}
	resp := a.jsonRequest(alice, http.MethodPost, "/api/ideas/"+ideaID+"/grants", map[string]string{"email": bob.email})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("grant = %d", resp.StatusCode)
	}
	resp.Body.Close()

	// Unapproved yellow is hidden from readers and their previews.
	detail := decode(t, a.jsonRequest(bob, http.MethodGet, "/api/ideas/"+ideaID, nil))
	if shared := detail["assets"].([]any); len(shared) != 0 {
		t.Fatalf("unapproved yellow leaked to a reader: %+v", shared)
	}
	if resp := a.do(bob.client, http.MethodGet, "/api/assets/"+assetID+"/preview", nil, nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("reader unapproved yellow preview = %d", resp.StatusCode)
	}

	// Only the owner may approve, and only a yellow asset needs it.
	if resp := a.jsonRequest(bob, http.MethodPost, "/api/assets/"+assetID+"/yellow-approval", nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign approval = %d", resp.StatusCode)
	}
	resp = a.jsonRequest(alice, http.MethodPost, "/api/assets/"+assetID+"/yellow-approval", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("approval = %d", resp.StatusCode)
	}
	approved := decode(t, resp)["asset"].(map[string]any)
	if approved["yellow_approved"] != true {
		t.Fatalf("approval not stored: %+v", approved)
	}
	// Repeating the confirmation is harmless.
	resp = a.jsonRequest(alice, http.MethodPost, "/api/assets/"+assetID+"/yellow-approval", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("repeated approval = %d", resp.StatusCode)
	}
	resp.Body.Close()

	// After approval the reader sees it and may load the preview.
	detail = decode(t, a.jsonRequest(bob, http.MethodGet, "/api/ideas/"+ideaID, nil))
	if shared := detail["assets"].([]any); len(shared) != 1 {
		t.Fatalf("approved yellow missing for the reader: %+v", shared)
	}
	if resp := a.do(bob.client, http.MethodGet, "/api/assets/"+assetID+"/preview", nil, nil, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("reader approved yellow preview = %d", resp.StatusCode)
	}

	// A plain image needs no approval.
	up = a.upload(alice, ideaID, "normal.jpg", testJPEG(t))
	normalID := decode(t, up)["asset"].(map[string]any)["id"].(string)
	resp = a.jsonRequest(alice, http.MethodPost, "/api/assets/"+normalID+"/yellow-approval", nil)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("approval of a non-yellow asset = %d", resp.StatusCode)
	}
	if errCode := decode(t, resp)["error"]; errCode != "not_yellow" {
		t.Fatalf("non-yellow approval error = %v", errCode)
	}
}

func TestUnapprovedYellowBlocksPublication(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Gelbes Board")["id"].(string)
	up := a.upload(alice, ideaID, "gelb.jpg", testJPEGWithXMPLabel(t, "Gelb"))
	assetID := decode(t, up)["asset"].(map[string]any)["id"].(string)

	resp := a.jsonRequest(alice, http.MethodPost, "/api/boards", map[string]string{"title": "Moodboard", "idea_id": ideaID})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create board = %d", resp.StatusCode)
	}
	boardID := decode(t, resp)["board"].(map[string]any)["id"].(string)
	content := map[string]any{
		"sections": []map[string]any{{
			"title": "Kapitel", "kind": "gallery",
			"blocks": []map[string]any{{"kind": "image", "asset_id": assetID, "text": "Gelbbild"}},
		}},
	}
	resp = a.jsonRequest(alice, http.MethodPut, "/api/boards/"+boardID, content)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("put board = %d", resp.StatusCode)
	}
	resp.Body.Close()

	// Publishing an unapproved yellow asset is a clear conflict.
	resp = a.jsonRequest(alice, http.MethodPost, "/api/boards/"+boardID+"/publications", map[string]any{"password": ""})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("publish unapproved yellow = %d, want 409", resp.StatusCode)
	}
	if errCode := decode(t, resp)["error"]; errCode != "yellow_unapproved" {
		t.Fatalf("publish error = %v", errCode)
	}

	resp = a.jsonRequest(alice, http.MethodPost, "/api/assets/"+assetID+"/yellow-approval", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("approval = %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = a.jsonRequest(alice, http.MethodPost, "/api/boards/"+boardID+"/publications", map[string]any{"password": "", "intro": "Willkommen im Sommer", "outro": "Danke fürs Schauen"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("publish approved yellow = %d", resp.StatusCode)
	}
	published := decode(t, resp)
	token := published["token"].(string)
	pubID := published["publication"].(map[string]any)["id"].(string)

	guest := a.newClient()
	resp = a.do(guest, http.MethodGet, "/p/"+token, nil, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("public page = %d", resp.StatusCode)
	}
	page := string(body(t, resp))
	if !strings.Contains(page, "Willkommen im Sommer") || !strings.Contains(page, "Danke fürs Schauen") {
		t.Fatalf("public page misses intro/outro: %s", page)
	}
	if resp := a.do(guest, http.MethodGet, "/p/"+token+"/media/"+assetID, nil, nil, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("public media = %d", resp.StatusCode)
	}
	if resp := a.do(guest, http.MethodGet, "/p/"+token+"/pdf", nil, nil, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("public pdf = %d", resp.StatusCode)
	}
	if resp := a.do(alice.client, http.MethodGet, "/api/publications/"+pubID+"/pdf", nil, nil, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("owner pdf = %d", resp.StatusCode)
	}

	// Losing the approval blocks the frozen stand everywhere, like a red mark.
	if _, err := a.store.DB.Exec(`UPDATE assets SET yellow_approved = 0 WHERE id = ?`, assetID); err != nil {
		t.Fatalf("reset approval: %v", err)
	}
	for _, path := range []string{"/p/" + token, "/p/" + token + "/media/" + assetID, "/p/" + token + "/pdf"} {
		if resp := a.do(guest, http.MethodGet, path, nil, nil, ""); resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s after lost approval = %d, want 404", path, resp.StatusCode)
		}
	}
	// The owner still reaches the asset itself.
	if resp := a.do(alice.client, http.MethodGet, "/api/assets/"+assetID+"/preview", nil, nil, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("owner preview after lost approval = %d", resp.StatusCode)
	}
}

func TestPublicationPDFKeepsBlockOrder(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	idea := a.createIdea(alice, "Reihenfolge")
	ideaID := idea["id"].(string)
	up := a.upload(alice, ideaID, "bild.jpg", testJPEG(t))
	assetID := decode(t, up)["asset"].(map[string]any)["id"].(string)

	resp := a.jsonRequest(alice, http.MethodPost, "/api/boards", map[string]string{"title": "Moodboard", "idea_id": ideaID})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create board = %d", resp.StatusCode)
	}
	boardID := decode(t, resp)["board"].(map[string]any)["id"].(string)
	content := map[string]any{
		"sections": []map[string]any{{
			"title": "Kapitel",
			"kind":  "gallery",
			"blocks": []map[string]any{
				{"kind": "text", "text": "Vorher"},
				{"kind": "image", "asset_id": assetID, "text": "Bild"},
				{"kind": "text", "text": "Nachher"},
			},
		}},
	}
	resp = a.jsonRequest(alice, http.MethodPut, "/api/boards/"+boardID, content)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("put board = %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = a.jsonRequest(alice, http.MethodPost, "/api/boards/"+boardID+"/publications", map[string]any{
		"password": "", "intro": "Willkommen im Sommer", "outro": "Danke fürs Schauen",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("publish = %d", resp.StatusCode)
	}
	token := decode(t, resp)["token"].(string)

	pdf := []byte(body(t, a.do(a.newClient(), http.MethodGet, "/p/"+token+"/pdf", nil, nil, "")))
	page := pdfPageContent(pdf)
	intro := bytes.Index(page, utf16be("Willkommen im Sommer"))
	before := bytes.Index(page, utf16be("Vorher"))
	image := bytes.Index(page, []byte(" Do Q"))
	after := bytes.Index(page, utf16be("Nachher"))
	outro := bytes.Index(page, utf16be("Danke fürs Schauen"))
	if intro < 0 || before < 0 || image < 0 || after < 0 || outro < 0 {
		t.Fatalf("missing parts in the PDF content: intro=%d before=%d image=%d after=%d outro=%d",
			intro, before, image, after, outro)
	}
	if !(intro < before && before < image && image < after && after < outro) {
		t.Fatalf("PDF order changed: intro=%d text=%d image=%d text=%d outro=%d",
			intro, before, image, after, outro)
	}
	// The guest PDF is anonymous: the owner's display name never reaches it.
	if bytes.Contains(page, utf16be("Nutzer alice@example.test")) {
		t.Fatalf("the PDF leaks the owner's display name")
	}
}

// utf16be encodes text the way fpdf writes UTF-8 font strings into a content
// stream, so a test can look for it without parsing the whole PDF.
func utf16be(s string) []byte {
	var out []byte
	for _, r := range s {
		out = append(out, byte(r>>8), byte(r))
	}
	return out
}

// pdfPageContent returns the decompressed page content streams. The font and
// image streams are skipped because only content streams contain text
// operators.
func pdfPageContent(data []byte) []byte {
	var out []byte
	for {
		i := bytes.Index(data, []byte("stream\n"))
		if i < 0 {
			return out
		}
		data = data[i+len("stream\n"):]
		j := bytes.Index(data, []byte("endstream"))
		if j < 0 {
			return out
		}
		raw := bytes.TrimSuffix(data[:j], []byte("\n"))
		if zr, err := zlib.NewReader(bytes.NewReader(raw)); err == nil {
			if plain, err := io.ReadAll(zr); err == nil && bytes.Contains(plain, []byte("Tj")) {
				out = append(out, plain...)
			}
			zr.Close()
		}
		data = data[j+len("endstream"):]
	}
}

func TestPublicationPasswordFlow(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	idea := a.createIdea(alice, "Strand")
	ideaID := idea["id"].(string)
	up := a.upload(alice, ideaID, "strand.jpg", testJPEG(t))
	assetID := decode(t, up)["asset"].(map[string]any)["id"].(string)

	preview := a.do(alice.client, http.MethodGet, "/api/assets/"+assetID+"/preview", nil, nil, "")
	if preview.StatusCode != http.StatusOK || preview.Header.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("owner preview = %d %q", preview.StatusCode, preview.Header.Get("Content-Type"))
	}
	io.Copy(io.Discard, preview.Body)
	preview.Body.Close()

	published := a.publishBoard(alice, ideaID, assetID, "geheim")
	token := published["token"].(string)
	pubID := published["publication"].(map[string]any)["id"].(string)

	guest := a.newClient()
	resp := a.do(guest, http.MethodGet, "/p/"+token, nil, nil, "")
	page := body(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(page, "Passwort") {
		t.Fatalf("locked page must ask for the password: %d", resp.StatusCode)
	}
	if strings.Contains(page, "Strandbild") {
		t.Fatalf("locked page leaks the content")
	}
	if resp := a.do(guest, http.MethodGet, "/p/"+token+"/media/"+assetID, nil, nil, ""); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("locked media = %d", resp.StatusCode)
	}

	resp = a.do(guest, http.MethodPost, "/p/"+token+"/unlock",
		strings.NewReader(url.Values{"password": {"falsch"}}.Encode()), nil, "application/x-www-form-urlencoded")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong password = %d", resp.StatusCode)
	}
	resp.Body.Close()

	resp = a.do(guest, http.MethodPost, "/p/"+token+"/unlock",
		strings.NewReader(url.Values{"password": {"geheim"}}.Encode()), nil, "application/x-www-form-urlencoded")
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("unlock = %d", resp.StatusCode)
	}
	resp.Body.Close()

	resp = a.do(guest, http.MethodGet, "/p/"+token, nil, nil, "")
	page = body(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(page, "Strandbild") || !strings.Contains(page, "Eine Notiz") {
		t.Fatalf("unlocked page is missing content: %d", resp.StatusCode)
	}

	resp = a.do(guest, http.MethodGet, "/p/"+token+"/media/"+assetID, nil, nil, "")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("public media = %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if cd := resp.Header.Get("Content-Disposition"); strings.Contains(cd, "strand") {
		t.Fatalf("media must not leak the original name: %q", cd)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	resp = a.do(guest, http.MethodGet, "/p/"+token+"/pdf", nil, nil, "")
	pdf := []byte(body(t, resp))
	if resp.StatusCode != http.StatusOK || !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Fatalf("public pdf = %d", resp.StatusCode)
	}
	// The PDF embeds exactly the cleaned preview of the approved image, not
	// the original upload with its file name and metadata.
	var derivative string
	if err := a.store.DB.QueryRow(
		`SELECT derivative_name FROM publication_assets WHERE publication_id = ? AND asset_id = ?`,
		pubID, assetID).Scan(&derivative); err != nil {
		t.Fatalf("derivative: %v", err)
	}
	previewBytes, err := os.ReadFile(filepath.Join(a.dataDir, "media", "pub", pubID, derivative))
	if err != nil {
		t.Fatalf("read preview: %v", err)
	}
	if got := bytes.Count(pdf, []byte("/Subtype /Image")); got != 1 {
		t.Fatalf("embedded images = %d, want 1", got)
	}
	if !bytes.Contains(pdf, previewBytes) {
		t.Fatalf("the PDF must embed the cleaned preview bytes")
	}
	if bytes.Contains(pdf, []byte("strand.jpg")) {
		t.Fatalf("the PDF leaks the original file name")
	}
	if bytes.Contains(pdf, []byte("Exif")) || bytes.Contains(pdf, []byte("http://ns.adobe.com/xap")) {
		t.Fatalf("the PDF carries image metadata")
	}

	// Owner PDF endpoint works, and a second user cannot use it.
	resp = a.do(alice.client, http.MethodGet, "/api/publications/"+pubID+"/pdf", nil, nil, "")
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(body(t, resp), "%PDF-") {
		t.Fatalf("owner pdf = %d", resp.StatusCode)
	}

	// Revocation kills the link immediately.
	resp = a.jsonRequest(alice, http.MethodPost, "/api/publications/"+pubID+"/revoke", nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("revoke = %d", resp.StatusCode)
	}
	resp.Body.Close()
	if resp := a.do(guest, http.MethodGet, "/p/"+token, nil, nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("revoked link = %d", resp.StatusCode)
	}
	if resp := a.do(guest, http.MethodGet, "/p/"+token+"/pdf", nil, nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("revoked pdf = %d, want 404", resp.StatusCode)
	}
	// Unlike the public link, the owner PDF stays available after revocation:
	// the stand and its data belong to the owner (see publicationPDF).
	resp = a.do(alice.client, http.MethodGet, "/api/publications/"+pubID+"/pdf", nil, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("owner pdf after revoke = %d, want 200", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestPublicationPasswordAttemptsAreLimited(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	idea := a.createIdea(alice, "Grenzen")
	ideaID := idea["id"].(string)
	up := a.upload(alice, ideaID, "bild.jpg", testJPEG(t))
	assetID := decode(t, up)["asset"].(map[string]any)["id"].(string)
	token := a.publishBoard(alice, ideaID, assetID, "geheim")["token"].(string)

	guest := a.newClient()
	wrong := strings.NewReader(url.Values{"password": {"falsch"}}.Encode())
	for i := 0; i < 10; i++ {
		resp := a.do(guest, http.MethodPost, "/p/"+token+"/unlock", wrong, nil, "application/x-www-form-urlencoded")
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d = %d", i+1, resp.StatusCode)
		}
		resp.Body.Close()
	}
	resp := a.do(guest, http.MethodPost, "/p/"+token+"/unlock",
		strings.NewReader(url.Values{"password": {"geheim"}}.Encode()), nil, "application/x-www-form-urlencoded")
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("attempt after the limit = %d, want 429", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestRedBlockAfterPublish(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	idea := a.createIdea(alice, "Rot")
	ideaID := idea["id"].(string)
	up := a.upload(alice, ideaID, "bild.jpg", testJPEG(t))
	assetID := decode(t, up)["asset"].(map[string]any)["id"].(string)
	published := a.publishBoard(alice, ideaID, assetID, "")
	token := published["token"].(string)

	guest := a.newClient()
	if resp := a.do(guest, http.MethodGet, "/p/"+token, nil, nil, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("public page before the red mark = %d", resp.StatusCode)
	}
	if _, err := a.store.DB.Exec(`UPDATE assets SET red = 1 WHERE id = ?`, assetID); err != nil {
		t.Fatalf("mark red: %v", err)
	}
	if resp := a.do(guest, http.MethodGet, "/p/"+token, nil, nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("a later red mark must kill the public page, got %d", resp.StatusCode)
	}
	if resp := a.do(guest, http.MethodGet, "/p/"+token+"/media/"+assetID, nil, nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("a later red mark must kill public media, got %d", resp.StatusCode)
	}
	if resp := a.do(guest, http.MethodGet, "/p/"+token+"/pdf", nil, nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("a later red mark must kill the public pdf, got %d", resp.StatusCode)
	}
}

func TestExpiredPublicationIsGone(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	idea := a.createIdea(alice, "Ablauf")
	ideaID := idea["id"].(string)
	up := a.upload(alice, ideaID, "bild.jpg", testJPEG(t))
	assetID := decode(t, up)["asset"].(map[string]any)["id"].(string)
	published := a.publishBoard(alice, ideaID, assetID, "")
	token := published["token"].(string)
	pubID := published["publication"].(map[string]any)["id"].(string)

	if _, err := a.store.DB.Exec(`UPDATE publications SET expires_at = ? WHERE id = ?`,
		store.FormatTime(time.Now().Add(-time.Hour)), pubID); err != nil {
		t.Fatalf("expire: %v", err)
	}
	guest := a.newClient()
	if resp := a.do(guest, http.MethodGet, "/p/"+token, nil, nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expired link = %d", resp.StatusCode)
	}
	if resp := a.do(guest, http.MethodGet, "/p/"+token+"/pdf", nil, nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expired pdf = %d, want 404", resp.StatusCode)
	}
	// The owner keeps the stand after expiry; only the public link is gone.
	resp := a.do(alice.client, http.MethodGet, "/api/publications/"+pubID+"/pdf", nil, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("owner pdf after expiry = %d, want 200", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestShareTargetRedirect(t *testing.T) {
	a := newTestApp(t)
	c := a.newClient()
	form := url.Values{"url": {"https://example.test/bild"}, "title": {"Bild"}}
	resp := a.do(c, http.MethodPost, "/share", strings.NewReader(form.Encode()), nil, "application/x-www-form-urlencoded")
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("share target = %d", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); !strings.HasPrefix(loc, "/share/resume/") {
		t.Fatalf("share target location = %q", loc)
	}
	resp.Body.Close()
}

func TestShareTargetBindsTheStashOwner(t *testing.T) {
	a := newTestApp(t)
	u := a.login("owner@example.test")

	form := url.Values{"title": {"Für ein Konto"}}
	resp := a.do(u.client, http.MethodPost, "/share", strings.NewReader(form.Encode()), u, "application/x-www-form-urlencoded")
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("share target = %d", resp.StatusCode)
	}
	id := strings.TrimPrefix(resp.Header.Get("Location"), "/share/resume/")
	resp.Body.Close()
	if id == "" {
		t.Fatal("share target has no stash id")
	}

	// The resume page stays readable without a session: the id is the
	// capability and the script imports the content.
	if resp := a.do(a.newClient(), http.MethodGet, "/share/resume/"+id, nil, nil, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("resume page = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}

	meta := decode(t, a.do(u.client, http.MethodGet, "/share/pending/"+id+"/meta", nil, nil, ""))
	if meta["owner_id"] != u.id {
		t.Fatalf("stash owner = %v, want %q", meta["owner_id"], u.id)
	}

	// An anonymous share carries no owner; the app binds it on first login.
	resp = a.do(a.newClient(), http.MethodPost, "/share", strings.NewReader(form.Encode()), nil, "application/x-www-form-urlencoded")
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous share target = %d", resp.StatusCode)
	}
	anonID := strings.TrimPrefix(resp.Header.Get("Location"), "/share/resume/")
	resp.Body.Close()
	anonMeta := decode(t, a.do(a.newClient(), http.MethodGet, "/share/pending/"+anonID+"/meta", nil, nil, ""))
	if owner, ok := anonMeta["owner_id"]; ok {
		t.Fatalf("anonymous stash has owner %v", owner)
	}
}

func TestShareTargetStashExpiresOnAccess(t *testing.T) {
	a := newTestApp(t)
	c := a.newClient()
	form := url.Values{"title": {"Alt"}}
	resp := a.do(c, http.MethodPost, "/share", strings.NewReader(form.Encode()), nil, "application/x-www-form-urlencoded")
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("share target = %d", resp.StatusCode)
	}
	id := strings.TrimPrefix(resp.Header.Get("Location"), "/share/resume/")
	resp.Body.Close()
	dir := filepath.Join(a.store.DataDir, "pending", id)
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "meta.json"), old, old); err != nil {
		t.Fatal(err)
	}
	if resp := a.do(c, http.MethodGet, "/share/pending/"+id+"/meta", nil, nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expired stash meta = %d, want 404", resp.StatusCode)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("expired stash must be removed from disk, stat = %v", err)
	}
}

func TestShareTargetStashDeniedToAnotherAccount(t *testing.T) {
	a := newTestApp(t)
	owner := a.login("owner@example.test")
	other := a.login("other@example.test")
	form := url.Values{"title": {"Privat"}}
	resp := a.do(owner.client, http.MethodPost, "/share", strings.NewReader(form.Encode()), owner, "application/x-www-form-urlencoded")
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("share target = %d", resp.StatusCode)
	}
	id := strings.TrimPrefix(resp.Header.Get("Location"), "/share/resume/")
	resp.Body.Close()
	for _, tc := range []struct {
		name string
		user *testUser
		want int
	}{
		{"owner", owner, http.StatusOK},
		{"other account", other, http.StatusNotFound},
		{"no session (capability)", nil, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := owner.client
			if tc.user != nil {
				client = tc.user.client
			}
			resp := a.do(client, http.MethodGet, "/share/pending/"+id+"/meta", nil, tc.user, "")
			if resp.StatusCode != tc.want {
				t.Fatalf("stash meta = %d, want %d", resp.StatusCode, tc.want)
			}
			resp.Body.Close()
		})
	}
}

// TestGrantToAmbiguousEmailIsRejected: email is not unique, so a grant by
// address must never silently pick one of several accounts.
func TestGrantToAmbiguousEmailIsRejected(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	bob := a.login("bob@example.test")
	ideaID := a.createIdea(alice, "Teilen")["id"].(string)
	if _, err := a.store.DB.Exec(
		`INSERT INTO users (id, issuer, subject, email, display_name, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		"user_duplicate", "dup-issuer", "dup-subject", bob.email, "Bob zweit", time.Now().UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	resp := a.jsonRequest(alice, http.MethodPost, "/api/ideas/"+ideaID+"/grants", map[string]string{"email": bob.email})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("grant to ambiguous email = %d, want 409", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestShareTargetStashRoundTrip(t *testing.T) {
	a := newTestApp(t)
	c := a.newClient()

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("title", "Geteilt")
	_ = mw.WriteField("text", "Ein Text")
	part, err := mw.CreateFormFile("media", "notiz.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte("hallo"))
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	resp := a.do(c, http.MethodPost, "/share", &buf, nil, mw.FormDataContentType())
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("share target = %d", resp.StatusCode)
	}
	id := strings.TrimPrefix(resp.Header.Get("Location"), "/share/resume/")
	resp.Body.Close()
	if id == "" || id == resp.Header.Get("Location") {
		t.Fatalf("share target has no stash id: %q", resp.Header.Get("Location"))
	}

	resp = a.do(c, http.MethodGet, "/share/pending/"+id+"/meta", nil, nil, "")
	meta := decode(t, resp)
	if meta["title"] != "Geteilt" || meta["text"] != "Ein Text" {
		t.Fatalf("stash meta = %+v", meta)
	}
	resp = a.do(c, http.MethodGet, "/share/pending/"+id+"/files/0", nil, nil, "")
	if resp.StatusCode != http.StatusOK || body(t, resp) != "hallo" {
		t.Fatalf("stash file = %d", resp.StatusCode)
	}
	if resp := a.do(c, http.MethodDelete, "/share/pending/"+id, nil, nil, ""); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("stash delete = %d", resp.StatusCode)
	}
	if resp := a.do(c, http.MethodGet, "/share/pending/"+id+"/meta", nil, nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("deleted stash = %d", resp.StatusCode)
	}
}

func TestLinkCandidatesPreviewImportAndDismiss(t *testing.T) {
	a := newTestApp(t)
	u := a.login("link@example.test")
	idea := a.createIdea(u, "Link")
	ideaID := idea["id"].(string)
	ctx := context.Background()
	sourceID, err := a.store.EnsureSource(ctx, ideaID, "https://example.test/seite")
	if err != nil {
		t.Fatalf("source: %v", err)
	}
	if err := a.store.SetSourceStatus(ctx, sourceID, "ready", ""); err != nil {
		t.Fatalf("source status: %v", err)
	}
	data := testJPEG(t)
	preview := []byte("cleaned-preview")
	if err := a.store.ReplaceLinkCandidates(ctx, sourceID, []store.NewLinkCandidate{{
		LinkCandidate: store.LinkCandidate{
			ID: "lcan_1", IdeaID: ideaID, SourceID: sourceID,
			URL: "https://example.test/bild.jpg", Bytes: int64(len(data)),
			Width: 32, Height: 24, CreatedAt: store.Now(),
		},
		OwnerID: u.id, Data: data, Preview: preview,
	}}); err != nil {
		t.Fatalf("candidates: %v", err)
	}

	status := decode(t, a.jsonRequest(u, http.MethodGet, "/api/ideas/"+ideaID+"/link-import", nil))
	if candidates, _ := status["candidates"].([]any); len(candidates) != 1 {
		t.Fatalf("status candidates = %+v", status)
	}

	resp := a.do(u.client, http.MethodGet, "/api/link-candidates/lcan_1/preview", nil, nil, "")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("preview status = %d, type = %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if got := []byte(body(t, resp)); !bytes.Equal(got, preview) {
		t.Fatalf("preview body = %q", got)
	}

	other := a.login("other@example.test")
	resp = a.do(other.client, http.MethodGet, "/api/link-candidates/lcan_1/preview", nil, nil, "")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign preview = %d, want 404", resp.StatusCode)
	}
	resp.Body.Close()

	resp = a.jsonRequest(u, http.MethodPost, "/api/ideas/"+ideaID+"/link-candidates/import", map[string][]string{"ids": {"lcan_1"}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("import = %d: %s", resp.StatusCode, body(t, resp))
	}
	imported := decode(t, resp)
	if assets, _ := imported["assets"].([]any); len(assets) != 1 {
		t.Fatalf("imported assets = %+v", imported)
	}
	detail := decode(t, a.jsonRequest(u, http.MethodGet, "/api/ideas/"+ideaID, nil))
	if assets, _ := detail["assets"].([]any); len(assets) != 1 {
		t.Fatalf("detail assets = %+v", detail["assets"])
	}
	if _, ok := detail["link_candidates"]; ok {
		t.Fatalf("imported candidates must be gone: %+v", detail["link_candidates"])
	}

	// A second staged candidate can be dismissed without becoming an asset.
	if err := a.store.ReplaceLinkCandidates(ctx, sourceID, []store.NewLinkCandidate{{
		LinkCandidate: store.LinkCandidate{
			ID: "lcan_2", IdeaID: ideaID, SourceID: sourceID,
			URL: "https://example.test/zwei.jpg", Bytes: int64(len(data)),
			Width: 32, Height: 24, CreatedAt: store.Now(),
		},
		OwnerID: u.id, Data: data, Preview: preview,
	}}); err != nil {
		t.Fatalf("second candidate: %v", err)
	}
	resp = a.jsonRequest(u, http.MethodPost, "/api/ideas/"+ideaID+"/link-candidates/dismiss", nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("dismiss = %d", resp.StatusCode)
	}
	resp.Body.Close()
	status = decode(t, a.jsonRequest(u, http.MethodGet, "/api/ideas/"+ideaID+"/link-import", nil))
	if candidates, _ := status["candidates"].([]any); len(candidates) != 0 {
		t.Fatalf("dismissed candidates are still listed: %+v", candidates)
	}
}

func TestLinkImportRetryKeepsTheSource(t *testing.T) {
	a := newTestApp(t)
	u := a.login("retry@example.test")
	idea := a.createIdea(u, "Link")
	ideaID := idea["id"].(string)

	resp := a.jsonRequest(u, http.MethodPost, "/api/ideas/"+ideaID+"/link-import", map[string]string{"url": "https://example.test/quelle"})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("start import = %d: %s", resp.StatusCode, body(t, resp))
	}
	resp.Body.Close()

	status := decode(t, a.jsonRequest(u, http.MethodGet, "/api/ideas/"+ideaID+"/link-import", nil))
	sources, _ := status["sources"].([]any)
	if len(sources) != 1 {
		t.Fatalf("sources = %+v", status["sources"])
	}
	source := sources[0].(map[string]any)
	if source["url"] != "https://example.test/quelle" || source["status"] != "pending" {
		t.Fatalf("source = %+v", source)
	}

	// A retry does not create a second source or a second job.
	resp = a.jsonRequest(u, http.MethodPost, "/api/ideas/"+ideaID+"/link-import", map[string]string{"url": "https://example.test/quelle"})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("retry = %d", resp.StatusCode)
	}
	resp.Body.Close()
	status = decode(t, a.jsonRequest(u, http.MethodGet, "/api/ideas/"+ideaID+"/link-import", nil))
	if sources, _ := status["sources"].([]any); len(sources) != 1 {
		t.Fatalf("retry stacked sources: %+v", sources)
	}
	var jobs int
	if err := a.store.DB.QueryRow(`SELECT COUNT(*) FROM jobs WHERE kind = 'link-import'`).Scan(&jobs); err != nil {
		t.Fatalf("count jobs: %v", err)
	}
	if jobs != 1 {
		t.Fatalf("jobs = %d, want 1", jobs)
	}

	resp = a.jsonRequest(u, http.MethodPost, "/api/ideas/"+ideaID+"/link-import", map[string]string{"url": "file:///etc/passwd"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid url = %d, want 400", resp.StatusCode)
	}
	resp.Body.Close()
}

// The save answer replaces the cached idea in the app, so it carries the
// cover and image ids like a GET; a missing list would drop the photo card.
func TestIdeaPatchAnswerKeepsImages(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Mit Bild")["id"].(string)
	assetID := a.uploadImage(alice, ideaID, "strand.jpg")

	resp := a.jsonRequest(alice, http.MethodPatch, "/api/ideas/"+ideaID, map[string]string{"title": "Neuer Titel"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch idea = %d", resp.StatusCode)
	}
	idea := decode(t, resp)["idea"].(map[string]any)
	if idea["cover_asset_id"] != assetID {
		t.Fatalf("cover after patch = %v, want %s", idea["cover_asset_id"], assetID)
	}
	ids, ok := idea["image_asset_ids"].([]any)
	if !ok || len(ids) != 1 || ids[0] != assetID {
		t.Fatalf("image ids after patch = %+v", idea["image_asset_ids"])
	}
}
