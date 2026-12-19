package linkimport

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/reisinger-pictures/ideas/backend/internal/media"
	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

func TestPublicIPMatrix(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "10.0.0.1", "172.16.0.1", "192.168.1.1", "169.254.169.254",
		"0.0.0.0", "224.0.0.1", "100.64.0.1", "::1", "fe80::1", "fc00::1", "::ffff:127.0.0.1",
	}
	for _, s := range blocked {
		if ip := net.ParseIP(s); ip == nil || publicIP(ip) {
			t.Errorf("%s must be blocked", s)
		}
	}
	allowed := []string{"93.184.216.34", "8.8.8.8", "2606:4700:4700::1111"}
	for _, s := range allowed {
		if ip := net.ParseIP(s); ip == nil || !publicIP(ip) {
			t.Errorf("%s must be allowed", s)
		}
	}
}

func TestFetchBlocksInternalTargets(t *testing.T) {
	f := New()
	targets := []string{
		"http://127.0.0.1:9/",
		"http://localhost:9/",
		"http://169.254.169.254/latest/meta-data/",
		"http://[::1]:9/",
		"http://[::ffff:127.0.0.1]:9/",
		"http://192.168.0.1/",
		"file:///etc/passwd",
	}
	for _, target := range targets {
		if _, err := f.Fetch(context.Background(), target); err == nil {
			t.Errorf("%s must be blocked", target)
		}
	}
}

func testPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for i := 0; i < 4; i++ {
		img.Set(i, i, color.RGBA{R: 200, G: 10, B: 10, A: 255})
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

// fetcherFor allows the fake host but keeps real IP validation for everything
// else, and dials the httptest server for the fake host.
func fetcherFor(t *testing.T, srv *httptest.Server) *Fetcher {
	t.Helper()
	f := New()
	f.checkURL = func(ctx context.Context, u *url.URL) error {
		if u.Hostname() == "example.test" {
			if u.Scheme != "http" && u.Scheme != "https" {
				return ErrBlocked
			}
			return nil
		}
		return checkPublicURL(ctx, u)
	}
	f.Client.Transport = &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		},
	}
	return f
}

func TestFetchParsesTitleAndImages(t *testing.T) {
	img := testPNG(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><head><title>Mein Link</title>
				<meta property="og:image" content="/img1.png"></head>
				<body><img src="/img2.png"><img src="/img1.png"></body></html>`))
		case "/img1.png", "/img2.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(img)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	f := fetcherFor(t, srv)
	res, err := f.Fetch(context.Background(), "http://example.test/")
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if res.Title != "Mein Link" {
		t.Fatalf("title = %q", res.Title)
	}
	if len(res.Images) != 2 {
		t.Fatalf("expected two deduplicated images, got %d", len(res.Images))
	}
	if !bytes.Equal(res.Images[0].Data, img) {
		t.Fatalf("image bytes were not stored")
	}
}

func TestRedirectToInternalIsBlocked(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:9/secret", http.StatusFound)
	}))
	defer srv.Close()

	f := fetcherFor(t, srv)
	_, err := f.Fetch(context.Background(), "http://example.test/")
	if err == nil {
		t.Fatalf("a redirect to an internal address must be blocked")
	}
}

func TestRedirectLoopIsBounded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://example.test/again", http.StatusFound)
	}))
	defer srv.Close()

	f := fetcherFor(t, srv)
	if _, err := f.Fetch(context.Background(), "http://example.test/"); err == nil {
		t.Fatalf("an endless redirect must stop with an error")
	}
}

func TestActiveContentIsDiscarded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><head><title>T</title><script>alert(1)</script></head>
			<body><iframe src="http://127.0.0.1/"></iframe><form action="/x"></form></body></html>`))
	}))
	defer srv.Close()

	f := fetcherFor(t, srv)
	res, err := f.Fetch(context.Background(), "http://example.test/")
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if res.Title != "T" || len(res.Images) != 0 {
		t.Fatalf("active content must be discarded: %+v", res)
	}
}

func TestJobKeepsSourceWhenFetchFails(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	u, err := st.UpsertUser(ctx, "test", "a@example.test", "a@example.test", "A")
	if err != nil {
		t.Fatalf("user: %v", err)
	}
	idea, err := st.CreateIdea(ctx, u.ID, "Link", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}

	f := New()
	f.checkURL = func(ctx context.Context, u *url.URL) error { return ErrBlocked }
	im := &media.Importer{DataDir: t.TempDir(), MaxBytes: 1 << 20, MaxPixels: 1_000_000}
	h := Handler(f, st, im)
	payload, _ := json.Marshal(JobPayload{IdeaID: idea.ID, URL: "https://example.test/page"})
	job := store.Job{ID: "job_1", OwnerID: u.ID, Kind: "link-import", Payload: string(payload)}

	if err := h(ctx, job); err == nil {
		t.Fatalf("the failing fetch must be reported")
	}
	if err := h(ctx, job); err == nil {
		t.Fatalf("the failing fetch must be reported again")
	}
	sources, err := st.Sources(ctx, idea.ID)
	if err != nil {
		t.Fatalf("sources: %v", err)
	}
	if len(sources) != 1 || !strings.Contains(sources[0]["url"], "example.test") {
		t.Fatalf("the source must be stored exactly once even after failed fetches: %+v", sources)
	}
}
