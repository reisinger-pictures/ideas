package linkimport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/reisinger-pictures/ideas/backend/internal/jobs"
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
	return pngOfSize(t, 4, 4)
}

func testLargePNG(t *testing.T) []byte {
	t.Helper()
	return pngOfSize(t, 200, 120)
}

func pngOfSize(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for x := 0; x < width; x++ {
		for y := 0; y < height; y++ {
			img.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 10, A: 255})
		}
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

	// A refused target cannot improve on retry: the error is permanent.
	if err := h(ctx, job); !errors.Is(err, jobs.ErrPermanent) {
		t.Fatalf("a refused target must end the retries, got %v", err)
	}
	if err := h(ctx, job); !errors.Is(err, jobs.ErrPermanent) {
		t.Fatalf("the failing fetch must be reported again as permanent, got %v", err)
	}
	sources, err := st.Sources(ctx, idea.ID)
	if err != nil {
		t.Fatalf("sources: %v", err)
	}
	if len(sources) != 1 || !strings.Contains(sources[0]["url"], "example.test") {
		t.Fatalf("the source must be stored exactly once even after failed fetches: %+v", sources)
	}
	if sources[0]["status"] != "error" || sources[0]["error"] == "" {
		t.Fatalf("the refused target must show as an error at once: %+v", sources[0])
	}
}

func TestJobStagesCandidatesForSelection(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	u, err := st.UpsertUser(ctx, "test", "picker@example.test", "picker@example.test", "P")
	if err != nil {
		t.Fatalf("user: %v", err)
	}
	idea, err := st.CreateIdea(ctx, u.ID, "Link", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}

	large := testLargePNG(t)
	icon := testPNG(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><head><title>Seite</title>
				<meta property="og:image" content="/lead.png"></head>
				<body><img src="/lead.png"><img src="/same.png"><img src="/icon.png"></body></html>`))
		case "/lead.png", "/same.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(large)
		case "/icon.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(icon)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	f := fetcherFor(t, srv)
	im := &media.Importer{DataDir: t.TempDir(), MaxBytes: 1 << 20, MaxPixels: 1_000_000}
	h := Handler(f, st, im)
	payload, _ := json.Marshal(JobPayload{IdeaID: idea.ID, URL: "http://example.test/"})
	job := store.Job{ID: "job_1", OwnerID: u.ID, Kind: "link-import", Payload: string(payload), Attempts: 1, MaxAttempts: 3}

	for run := 0; run < 2; run++ {
		if err := h(ctx, job); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		candidates, err := st.LinkCandidates(ctx, u.ID, idea.ID)
		if err != nil {
			t.Fatalf("candidates: %v", err)
		}
		// Two URLs with identical bytes collapse into one candidate; the tiny
		// icon is filtered out.
		if len(candidates) != 1 {
			t.Fatalf("run %d: candidates = %d, want 1", run, len(candidates))
		}
		if candidates[0].Width != 200 || candidates[0].Height != 120 {
			t.Fatalf("run %d: size = %dx%d", run, candidates[0].Width, candidates[0].Height)
		}
	}
	candidates, _ := st.LinkCandidates(ctx, u.ID, idea.ID)
	preview, err := st.LinkCandidatePreview(ctx, u.ID, candidates[0].ID)
	if err != nil || len(preview) == 0 {
		t.Fatalf("preview: %d bytes, err %v", len(preview), err)
	}
	_, data, err := st.LinkCandidate(ctx, u.ID, idea.ID, candidates[0].ID)
	if err != nil || !bytes.Equal(data, large) {
		t.Fatalf("original bytes were not kept: err %v", err)
	}
	sources, _ := st.Sources(ctx, idea.ID)
	if len(sources) != 1 || sources[0]["status"] != "ready" {
		t.Fatalf("source status = %+v, want ready", sources)
	}
}

func TestFetchCollectsAllOpenGraphImagesAndToleratesNone(t *testing.T) {
	img := testPNG(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head>
				<meta property="og:image" content="/a.png">
				<meta property="og:image" content="/b.png"></head></html>`))
		case "/empty":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head><title>Ohne Bild</title></head></html>`))
		case "/a.png", "/b.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(img)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	f := fetcherFor(t, srv)
	res, err := f.Fetch(context.Background(), "http://example.test/")
	if err != nil || len(res.Images) != 2 {
		t.Fatalf("multiple og images: %d, err %v", len(res.Images), err)
	}
	res, err = f.Fetch(context.Background(), "http://example.test/empty")
	if err != nil || len(res.Images) != 0 || res.Title != "Ohne Bild" {
		t.Fatalf("missing image: %+v, err %v", res, err)
	}
}

func TestFetchSkipsBlockedImageAddresses(t *testing.T) {
	img := testPNG(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><body>
				<img src="http://127.0.0.1:9/secret.png">
				<img src="http://169.254.169.254/latest/meta-data/">
				<img src="/ok.png"></body></html>`))
		case "/ok.png":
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
	if len(res.Images) != 1 || !strings.HasSuffix(res.Images[0].URL, "/ok.png") {
		t.Fatalf("blocked image addresses must be skipped: %+v", res.Images)
	}
}

func TestFetchRespectsByteCountAndTimeLimits(t *testing.T) {
	img := testPNG(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/slow":
			time.Sleep(150 * time.Millisecond)
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><title>spät</title></html>`))
		case "/one.png", "/two.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(img)
		default:
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><body><img src="/one.png"><img src="/two.png"></body></html>`))
		}
	}))
	defer srv.Close()

	f := fetcherFor(t, srv)
	f.MaxImages = 1
	res, err := f.Fetch(context.Background(), "http://example.test/")
	if err != nil || len(res.Images) != 1 {
		t.Fatalf("image count limit: %d images, err %v", len(res.Images), err)
	}

	f = fetcherFor(t, srv)
	f.MaxHTML = 32
	if _, err := f.Fetch(context.Background(), "http://example.test/"); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("html byte limit: %v", err)
	}

	f = fetcherFor(t, srv)
	f.Timeout = 20 * time.Millisecond
	if _, err := f.Fetch(context.Background(), "http://example.test/slow"); err == nil {
		t.Fatal("a slow page must hit the time limit")
	}
}
