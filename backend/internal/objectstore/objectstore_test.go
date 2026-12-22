package objectstore

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type recorded struct {
	method      string
	path        string
	host        string
	auth        string
	payloadHash string
	amzDate     string
	body        []byte
}

func newTestServer(t *testing.T) (*httptest.Server, func() []recorded) {
	t.Helper()
	var mu sync.Mutex
	var requests []recorded
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		requests = append(requests, recorded{
			method:      r.Method,
			path:        r.URL.EscapedPath(),
			host:        r.Host,
			auth:        r.Header.Get("Authorization"),
			payloadHash: r.Header.Get("x-amz-content-sha256"),
			amzDate:     r.Header.Get("x-amz-date"),
			body:        body,
		})
		mu.Unlock()
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "fehlt.jpg"):
			http.NotFound(w, r)
		case r.Method == http.MethodGet:
			_, _ = io.WriteString(w, "gespeichert")
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, func() []recorded {
		mu.Lock()
		defer mu.Unlock()
		return append([]recorded(nil), requests...)
	}
}

func TestEmptyConfigKeepsLocalOnly(t *testing.T) {
	st, err := New(Config{})
	if err != nil || st != nil {
		t.Fatalf("New(empty) = %v, %v; want nil, nil", st, err)
	}
}

func TestPutGetDeleteAndSignature(t *testing.T) {
	srv, requests := newTestServer(t)
	st, err := New(Config{
		Endpoint: srv.URL, Bucket: "bucket", Region: "eu-central-1", Prefix: "pre",
		AccessKey: "AKIDEXAMPLE", SecretKey: "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY",
	})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	fixed := time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC)
	st.(*s3).now = func() time.Time { return fixed }

	ctx := context.Background()
	if err := st.Put(ctx, "media/orig/test.txt", []byte("hello")); err != nil {
		t.Fatalf("put: %v", err)
	}
	if data, err := st.Get(ctx, "media/orig/test.txt"); err != nil || string(data) != "gespeichert" {
		t.Fatalf("get = %q, %v", data, err)
	}
	if err := st.Delete(ctx, "media/orig/test.txt"); err != nil {
		t.Fatalf("delete: %v", err)
	}

	reqs := requests()
	if len(reqs) != 3 {
		t.Fatalf("requests = %d, want 3", len(reqs))
	}
	put := reqs[0]
	if put.method != http.MethodPut || put.path != "/bucket/pre/media/orig/test.txt" {
		t.Fatalf("put request = %s %s", put.method, put.path)
	}
	if string(put.body) != "hello" {
		t.Fatalf("put body = %q", put.body)
	}
	payloadHash := sha256Hex([]byte("hello"))
	if put.payloadHash != payloadHash {
		t.Fatalf("payload hash = %q, want %q", put.payloadHash, payloadHash)
	}
	if put.amzDate != "20150830T123600Z" {
		t.Fatalf("amz date = %q", put.amzDate)
	}
	wantAuth := expectedAuthorization(put, "AKIDEXAMPLE", "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY", "eu-central-1")
	if put.auth != wantAuth {
		t.Fatalf("authorization =\n  %s\nwant\n  %s", put.auth, wantAuth)
	}
	if reqs[1].method != http.MethodGet || reqs[2].method != http.MethodDelete {
		t.Fatalf("methods = %s, %s", reqs[1].method, reqs[2].method)
	}
}

// expectedAuthorization spells the SigV4 canonical request out literally, so
// the production signing code is checked against the documented format.
func expectedAuthorization(r recorded, accessKey, secretKey, region string) string {
	const signedHeaders = "host;x-amz-content-sha256;x-amz-date"
	canonical := r.method + "\n" +
		r.path + "\n" +
		"\n" +
		"host:" + r.host + "\n" +
		"x-amz-content-sha256:" + r.payloadHash + "\n" +
		"x-amz-date:" + r.amzDate + "\n" +
		"\n" +
		signedHeaders + "\n" +
		r.payloadHash
	date := r.amzDate[:8]
	scope := date + "/" + region + "/s3/aws4_request"
	stringToSign := "AWS4-HMAC-SHA256\n" + r.amzDate + "\n" + scope + "\n" + sha256Hex([]byte(canonical))
	mac := func(key, data []byte) []byte {
		h := hmac.New(sha256.New, key)
		h.Write(data)
		return h.Sum(nil)
	}
	key := mac([]byte("AWS4"+secretKey), []byte(date))
	key = mac(key, []byte(region))
	key = mac(key, []byte("s3"))
	key = mac(key, []byte("aws4_request"))
	signature := hex.EncodeToString(mac(key, []byte(stringToSign)))
	return "AWS4-HMAC-SHA256 Credential=" + accessKey + "/" + scope +
		", SignedHeaders=" + signedHeaders + ", Signature=" + signature
}

// TestKeysAreEscapedAndNamespaced: a key with a space is URI-encoded on the
// wire and a caller cannot climb out of the configured prefix.
func TestKeysAreEscapedAndNamespaced(t *testing.T) {
	srv, requests := newTestServer(t)
	st, err := New(Config{
		Endpoint: srv.URL, Bucket: "bucket", Prefix: "pre",
		AccessKey: "AK", SecretKey: "SK",
	})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	ctx := context.Background()
	if err := st.Put(ctx, "media/orig/a b.jpg", []byte("x")); err != nil {
		t.Fatalf("put: %v", err)
	}
	if err := st.Put(ctx, "../../etc/passwd", []byte("x")); err != nil {
		t.Fatalf("put traversal: %v", err)
	}
	reqs := requests()
	if reqs[0].path != "/bucket/pre/media/orig/a%20b.jpg" {
		t.Fatalf("escaped path = %q", reqs[0].path)
	}
	if reqs[1].path != "/bucket/pre/etc/passwd" {
		t.Fatalf("traversal path = %q, want it below the prefix", reqs[1].path)
	}
}

func TestGetMissingIsNotFound(t *testing.T) {
	srv, _ := newTestServer(t)
	st, err := New(Config{Endpoint: srv.URL, Bucket: "bucket", AccessKey: "AK", SecretKey: "SK"})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if _, err := st.Get(context.Background(), "fehlt.jpg"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestErrorsNeverLeakTheSecret(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "kaputt", http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	const secret = "super-geheim"
	st, err := New(Config{Endpoint: srv.URL, Bucket: "bucket", AccessKey: "AK", SecretKey: secret})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	err = st.Put(context.Background(), "media/orig/x.jpg", []byte("x"))
	if err == nil || !strings.Contains(err.Error(), "status 500") {
		t.Fatalf("expected a status error, got %v", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("the error leaks the secret key: %v", err)
	}
}

func TestNewRejectsUnsafeConfig(t *testing.T) {
	cases := []Config{
		{Endpoint: "https://s3.example.test"}, // bucket and credentials missing
		{Endpoint: "s3.example.test", Bucket: "b", AccessKey: "a", SecretKey: "s"},
		{Endpoint: "https://user:pass@s3.example.test", Bucket: "b", AccessKey: "a", SecretKey: "s"},
		{Endpoint: "https://s3.example.test?token=x", Bucket: "b", AccessKey: "a", SecretKey: "s"},
		{Endpoint: "ftp://s3.example.test", Bucket: "b", AccessKey: "a", SecretKey: "s"},
		{Endpoint: "https://s3.example.test", Bucket: "a/b", AccessKey: "a", SecretKey: "s"},
		{Endpoint: "https://s3.example.test", Bucket: "b", Prefix: "a/../b", AccessKey: "a", SecretKey: "s"},
	}
	for _, cfg := range cases {
		if _, err := New(cfg); err == nil {
			t.Fatalf("config %+v must be rejected", cfg)
		}
	}
}
