// Package objectstore writes media originals to an optional S3-compatible
// object store. It is disabled by default: the local filesystem stays the
// primary storage and an installation without any object-storage
// configuration keeps working unchanged.
//
// The client speaks the S3 REST API with AWS Signature Version 4 and path-style
// addressing, built only on the standard library. That keeps the dependency
// out of the module while remaining compatible with S3, MinIO and similar
// servers.
package objectstore

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

// ErrNotFound reports a missing object.
var ErrNotFound = errors.New("object not found")

// Store is the small object-storage surface the media importer needs. The
// local filesystem is not an implementation: a nil Store means local-only.
type Store interface {
	Put(ctx context.Context, key string, data []byte) error
	Get(ctx context.Context, key string) ([]byte, error)
	Delete(ctx context.Context, key string) error
}

// Config describes one S3-compatible target. Every field except Region and
// Prefix is required when the storage is enabled at all.
type Config struct {
	Endpoint  string
	Bucket    string
	Region    string
	Prefix    string
	AccessKey string
	SecretKey string
}

// Enabled reports whether any object-storage setting is present. A partially
// filled config is caught by the config package's start validation.
func (c Config) Enabled() bool {
	return c.Endpoint != "" || c.Bucket != "" || c.AccessKey != "" || c.SecretKey != ""
}

// New builds the client. It returns a nil Store when the config is empty, so
// callers can keep the plain local path without a special case.
func New(cfg Config) (Store, error) {
	if !cfg.Enabled() {
		return nil, nil
	}
	if cfg.Endpoint == "" || cfg.Bucket == "" || cfg.AccessKey == "" || cfg.SecretKey == "" {
		return nil, errors.New("object storage needs endpoint, bucket, access key and secret key")
	}
	u, err := url.Parse(cfg.Endpoint)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, errors.New("object storage endpoint must be an absolute URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("object storage endpoint must be an http(s) URL")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("object storage endpoint must not contain credentials, a query or a fragment")
	}
	if cfg.Bucket == "." || cfg.Bucket == ".." || strings.ContainsAny(cfg.Bucket, "/\\") {
		return nil, errors.New("object storage bucket must be a plain name")
	}
	region := cfg.Region
	if region == "" {
		region = "us-east-1"
	}
	prefix := strings.Trim(cfg.Prefix, "/")
	if strings.Contains(prefix, "\\") {
		return nil, errors.New("object storage prefix must use '/' as separator")
	}
	for _, part := range strings.Split(prefix, "/") {
		if part == ".." {
			return nil, errors.New("object storage prefix must not contain '..'")
		}
	}
	return &s3{
		endpoint:  u,
		bucket:    cfg.Bucket,
		region:    region,
		prefix:    prefix,
		accessKey: cfg.AccessKey,
		secretKey: cfg.SecretKey,
		client:    &http.Client{Timeout: 30 * time.Second},
		now:       time.Now,
	}, nil
}

type s3 struct {
	endpoint  *url.URL
	bucket    string
	region    string
	prefix    string
	accessKey string
	secretKey string
	client    *http.Client
	// now is injectable in tests to pin the signature timestamp.
	now func() time.Time
}

func (s *s3) Put(ctx context.Context, key string, data []byte) error {
	resp, err := s.do(ctx, http.MethodPut, key, data)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return statusError(http.MethodPut, key, resp.StatusCode)
}

// maxObject bounds one read from the object store. Uploads are already bounded
// by IDEAS_MAX_UPLOAD_BYTES; this only protects against a broken remote.
const maxObject = 512 << 20

func (s *s3) Get(ctx context.Context, key string) ([]byte, error) {
	resp, err := s.do(ctx, http.MethodGet, key, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if err := statusError(http.MethodGet, key, resp.StatusCode); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxObject+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxObject {
		return nil, errors.New("object storage object too large")
	}
	return data, nil
}

func (s *s3) Delete(ctx context.Context, key string) error {
	resp, err := s.do(ctx, http.MethodDelete, key, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusNotFound {
		// Deleting an already gone object is the desired end state.
		return nil
	}
	return statusError(http.MethodDelete, key, resp.StatusCode)
}

func statusError(method, key string, status int) error {
	if status >= 200 && status < 300 {
		return nil
	}
	// The key is a content hash or a fixed media path, never user data.
	return fmt.Errorf("object storage %s %q: status %d", method, key, status)
}

// objectKey joins the configured namespace with a caller key and keeps the
// result below the prefix: a caller can never address another bucket area.
func (s *s3) objectKey(key string) (string, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return "", errors.New("empty object key")
	}
	clean := path.Clean("/" + strings.ReplaceAll(key, "\\", "/"))
	if clean == "/" {
		return "", errors.New("empty object key")
	}
	return path.Join(s.prefix, strings.TrimPrefix(clean, "/")), nil
}

func (s *s3) do(ctx context.Context, method, key string, payload []byte) (*http.Response, error) {
	objectKey, err := s.objectKey(key)
	if err != nil {
		return nil, err
	}
	u := *s.endpoint
	u.Path = strings.TrimRight(u.Path, "/") + "/" + s.bucket + "/" + objectKey
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	amzDate := now.Format("20060102T150405Z")
	date := now.Format("20060102")
	payloadHash := sha256Hex(payload)
	req.Header.Set("x-amz-content-sha256", payloadHash)
	req.Header.Set("x-amz-date", amzDate)
	sign(req, s.accessKey, s.secretKey, s.region, date, amzDate, payloadHash)
	return s.client.Do(req)
}

// sign adds the SigV4 Authorization header. Only host, payload hash and
// timestamp are signed: they are the headers this client sends.
func sign(req *http.Request, accessKey, secretKey, region, date, amzDate, payloadHash string) {
	const signedHeaders = "host;x-amz-content-sha256;x-amz-date"
	canonical := strings.Join([]string{
		req.Method,
		req.URL.EscapedPath(),
		req.URL.RawQuery,
		"host:" + req.URL.Host + "\n" +
			"x-amz-content-sha256:" + payloadHash + "\n" +
			"x-amz-date:" + amzDate + "\n",
		signedHeaders,
		payloadHash,
	}, "\n")
	scope := date + "/" + region + "/s3/aws4_request"
	toSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		sha256Hex([]byte(canonical)),
	}, "\n")
	signature := hex.EncodeToString(hmacSHA256(signingKey(secretKey, date, region, "s3"), []byte(toSign)))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+accessKey+"/"+scope+
		", SignedHeaders="+signedHeaders+", Signature="+signature)
}

func signingKey(secret, date, region, service string) []byte {
	k := hmacSHA256([]byte("AWS4"+secret), []byte(date))
	k = hmacSHA256(k, []byte(region))
	k = hmacSHA256(k, []byte(service))
	return hmacSHA256(k, []byte("aws4_request"))
}

func hmacSHA256(key, data []byte) []byte {
	h := hmac.New(sha256.New, key)
	h.Write(data)
	return h.Sum(nil)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
