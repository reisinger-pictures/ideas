package config

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestValidateRequiresRealPublicOriginOutsideTestMode(t *testing.T) {
	c := Config{
		PublicURL: "http://localhost:8080",
		OIDC:      OIDC{Issuer: "https://sso.example.test", ClientID: "ideas", ClientSecret: "secret"},
		Jobs:      Jobs{Slots: 3, PerOwner: 1},
	}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "real public origin") {
		t.Fatalf("localhost must be rejected in production, got %v", err)
	}

	c.TestMode = true
	if err := c.Validate(); err != nil {
		t.Fatalf("test mode may use a loopback origin: %v", err)
	}

	c.TestMode = false
	c.PublicURL = "https://ideas.example.test"
	if err := c.Validate(); err != nil {
		t.Fatalf("a real origin with OIDC must validate: %v", err)
	}
}

func validProduction() Config {
	return Config{
		PublicURL: "https://ideas.example.test",
		OIDC:      OIDC{Issuer: "https://sso.example.test", ClientID: "ideas", ClientSecret: "secret"},
		Jobs:      Jobs{Slots: 3, PerOwner: 1},
	}
}

// Outside test mode the public origin must be https: the session cookie is
// only Secure behind TLS, so a plain http production origin is refused.
func TestValidateRequiresHTTPSOutsideTestMode(t *testing.T) {
	c := validProduction()
	c.PublicURL = "http://ideas.example.test"
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "https") {
		t.Fatalf("http production origin must be rejected with an https message, got %v", err)
	}

	c.PublicURL = "https://ideas.example.test"
	if err := c.Validate(); err != nil {
		t.Fatalf("https production origin must validate: %v", err)
	}

	c.TestMode = true
	c.PublicURL = "http://127.0.0.1:8080"
	if err := c.Validate(); err != nil {
		t.Fatalf("test mode may use a loopback http origin: %v", err)
	}
}

// The AI base URL may only leave the machine over TLS: plain http is allowed
// for loopback or private IP addresses in the explicit test mode, and the URL
// never carries credentials of its own.
func TestValidateAIBaseURL(t *testing.T) {
	cases := []struct {
		name     string
		baseURL  string
		testMode bool
		wantErr  string // substring of the expected error; empty means valid
	}{
		{"empty disables AI", "", false, ""},
		{"https", "https://ai.example.test/v1", false, ""},
		{"https loopback", "https://127.0.0.1:8080/v1", false, ""},
		{"http external", "http://ai.example.test/v1", false, "https"},
		{"http external in test mode", "http://ai.example.test/v1", true, "https"},
		{"http loopback outside test mode", "http://127.0.0.1:8080/v1", false, "https"},
		{"http loopback in test mode", "http://127.0.0.1:8080/v1", true, ""},
		{"http localhost in test mode", "http://localhost:8080/v1", true, ""},
		{"http localhost with trailing dot in test mode", "http://localhost.:8080/v1", true, ""},
		{"http loopback with trailing dot in test mode", "http://127.0.0.1.:8080/v1", true, ""},
		{"http ipv6 loopback in test mode", "http://[::1]:8080/v1", true, ""},
		{"http private ipv6 in test mode", "http://[fd00::1]:8080/v1", true, ""},
		{"http ipv4-mapped loopback in test mode", "http://[::ffff:127.0.0.1]:8080/v1", true, ""},
		{"http private in test mode", "http://192.168.1.10:8080/v1", true, ""},
		{"http private outside test mode", "http://192.168.1.10:8080/v1", false, "https"},
		{"http localhost lookalike", "http://localhost.evil.test/v1", true, "https"},
		{"http loopback lookalike", "http://127.0.0.1.evil.test/v1", true, "https"},
		{"https without host", "https://:8080/v1", false, "absolute"},
		{"http without host", "http://", false, "absolute"},
		{"upper-case https scheme", "HTTPS://ai.example.test/v1", false, ""},
		{"userinfo with password", "https://user:pass@ai.example.test/v1", false, "credentials"},
		{"userinfo without password", "https://user@ai.example.test/v1", false, "credentials"},
		{"userinfo on loopback in test mode", "http://user:pass@127.0.0.1/v1", true, "credentials"},
		{"query token", "https://ai.example.test/v1?token=secret", false, "query"},
		{"query token in test mode", "http://127.0.0.1:8080/v1?token=secret", true, "query"},
		{"empty query", "https://ai.example.test/v1?", false, "query"},
		{"fragment token", "https://ai.example.test/v1#token=secret", false, "query"},
		{"relative", "ai.example.test/v1", false, "absolute"},
		{"path only", "/v1", false, "absolute"},
		{"broken", "https://[::1", false, "absolute"},
		{"wrong scheme", "ftp://ai.example.test/v1", false, "https"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := validProduction()
			c.TestMode = tc.testMode
			c.AI.BaseURL = tc.baseURL
			err := c.Validate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("base URL %q must validate: %v", tc.baseURL, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("base URL %q must be rejected", tc.baseURL)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error for %q = %v, want a %q message", tc.baseURL, err, tc.wantErr)
			}
			if !strings.Contains(err.Error(), "IDEAS_AI_BASE_URL") {
				t.Fatalf("error for %q must name the field: %v", tc.baseURL, err)
			}
			// The rejected URL itself must never be echoed: it may carry the
			// userinfo or token that caused the rejection.
			if u, perr := url.Parse(tc.baseURL); perr == nil {
				secrets := []string{u.RawQuery, u.Fragment}
				if u.User != nil {
					secrets = append(secrets, u.User.Username())
					if pass, ok := u.User.Password(); ok {
						secrets = append(secrets, pass)
					}
				}
				for _, secret := range secrets {
					if secret != "" && strings.Contains(err.Error(), secret) {
						t.Fatalf("error for %q echoes %q: %v", tc.baseURL, secret, err)
					}
				}
			}
		})
	}
}

// A production start without SSO must name the missing field, one by one.
func TestValidateNamesMissingOIDCField(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
		field  string
	}{
		{"issuer", func(c *Config) { c.OIDC.Issuer = "" }, "IDEAS_OIDC_ISSUER"},
		{"client id", func(c *Config) { c.OIDC.ClientID = "" }, "IDEAS_OIDC_CLIENT_ID"},
		{"client secret", func(c *Config) { c.OIDC.ClientSecret = "" }, "IDEAS_OIDC_CLIENT_SECRET"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := validProduction()
			tc.mutate(&c)
			err := c.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("missing %s must be named in the error, got %v", tc.field, err)
			}
		})
	}
}

func TestCookiesSecureFollowsPublicOrigin(t *testing.T) {
	c := Config{PublicURL: "https://ideas.example.test"}
	if !c.CookiesSecure() {
		t.Fatalf("an https origin must force Secure cookies")
	}
	c.PublicURL = "http://127.0.0.1:8080"
	if c.CookiesSecure() {
		t.Fatalf("a loopback http origin must not set Secure cookies")
	}
	c.SecureCookies = true
	if !c.CookiesSecure() {
		t.Fatalf("the explicit flag must still force Secure cookies")
	}
}

// The AI quotas start with finite defaults; an explicit value, including 0
// for "off", wins.
func TestLoadAILimits(t *testing.T) {
	t.Setenv("IDEAS_TEST_MODE", "1")
	t.Setenv("IDEAS_PUBLIC_URL", "http://127.0.0.1:8080")
	t.Setenv("IDEAS_AI_MAX_PENDING_PER_USER", "")
	t.Setenv("IDEAS_AI_REQUESTS_PER_HOUR", "")
	c, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if c.AI.MaxPendingPerUser != 3 || c.AI.RequestsPerHour != 30 {
		t.Fatalf("AI limits = %d/%d, want the safe defaults 3/30", c.AI.MaxPendingPerUser, c.AI.RequestsPerHour)
	}

	t.Setenv("IDEAS_AI_MAX_PENDING_PER_USER", "7")
	t.Setenv("IDEAS_AI_REQUESTS_PER_HOUR", "0")
	c, err = Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if c.AI.MaxPendingPerUser != 7 || c.AI.RequestsPerHour != 0 {
		t.Fatalf("AI limits = %d/%d, want 7/0", c.AI.MaxPendingPerUser, c.AI.RequestsPerHour)
	}
}

// An explicit out-of-range job configuration must stop the start instead of
// silently falling back to the worker defaults.
func TestValidateRejectsOutOfRangeJobConfig(t *testing.T) {
	cases := []struct {
		name string
		jobs Jobs
	}{
		{"zero slots", Jobs{Slots: 0, PerOwner: 1}},
		{"negative slots", Jobs{Slots: -5, PerOwner: 1}},
		{"too many slots", Jobs{Slots: 17, PerOwner: 1}},
		{"zero per owner", Jobs{Slots: 3, PerOwner: 0}},
		{"more per owner than slots", Jobs{Slots: 2, PerOwner: 3}},
		{"negative retention", Jobs{Slots: 3, PerOwner: 1, Retention: -time.Hour}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := validProduction()
			c.Jobs = tc.jobs
			if err := c.Validate(); err == nil {
				t.Fatalf("jobs %+v must be rejected", tc.jobs)
			}
		})
	}
}

// Object storage is optional: without any setting the app starts unchanged on
// the local filesystem.
func TestObjectStorageIsOptional(t *testing.T) {
	c := validProduction()
	if c.ObjectStorage.Enabled() {
		t.Fatalf("an empty config must be disabled")
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("no object storage must validate: %v", err)
	}
}

// A partial object-storage configuration is a start error, not a silent
// fallback to local: the operator sees exactly which field is missing.
func TestObjectStoragePartialConfigIsRejected(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
		want   []string
	}{
		{"endpoint only", func(c *Config) { c.ObjectStorage.Endpoint = "https://s3.example.test" },
			[]string{"IDEAS_OBJECT_STORAGE_BUCKET", "IDEAS_OBJECT_STORAGE_ACCESS_KEY", "IDEAS_OBJECT_STORAGE_SECRET_KEY"}},
		{"bucket only", func(c *Config) { c.ObjectStorage.Bucket = "fotos" },
			[]string{"IDEAS_OBJECT_STORAGE_ENDPOINT", "IDEAS_OBJECT_STORAGE_ACCESS_KEY", "IDEAS_OBJECT_STORAGE_SECRET_KEY"}},
		{"keys without target", func(c *Config) { c.ObjectStorage.AccessKey = "a"; c.ObjectStorage.SecretKey = "s" },
			[]string{"IDEAS_OBJECT_STORAGE_ENDPOINT", "IDEAS_OBJECT_STORAGE_BUCKET"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := validProduction()
			tc.mutate(&c)
			err := c.Validate()
			if err == nil {
				t.Fatalf("partial config must be rejected")
			}
			for _, field := range tc.want {
				if !strings.Contains(err.Error(), field) {
					t.Fatalf("error %v does not name %s", err, field)
				}
			}
		})
	}

	// The complete configuration validates, including the defaults for
	// region and prefix.
	c := validProduction()
	c.ObjectStorage = ObjectStorage{
		Endpoint: "https://s3.example.test", Bucket: "fotos",
		AccessKey: "a", SecretKey: "s", Region: "us-east-1", Prefix: "ideas",
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("complete object storage must validate: %v", err)
	}
}

// The object-storage endpoint follows the same rule as the AI endpoint: https
// everywhere, plain http only for loopback or private addresses in test mode.
func TestObjectStorageEndpointValidation(t *testing.T) {
	cases := []struct {
		name     string
		endpoint string
		testMode bool
		wantErr  string
	}{
		{"https", "https://s3.example.test", false, ""},
		{"http external", "http://s3.example.test", false, "https"},
		{"http external in test mode", "http://s3.example.test", true, "https"},
		{"http loopback in test mode", "http://127.0.0.1:9000", true, ""},
		{"http loopback outside test mode", "http://127.0.0.1:9000", false, "https"},
		{"credentials", "https://user:pass@s3.example.test", false, "credentials"},
		{"query", "https://s3.example.test?token=x", false, "query"},
		{"relative", "s3.example.test", false, "absolute"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := validProduction()
			c.TestMode = tc.testMode
			c.ObjectStorage = ObjectStorage{
				Endpoint: tc.endpoint, Bucket: "fotos", AccessKey: "a", SecretKey: "s",
			}
			err := c.Validate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("endpoint %q must validate: %v", tc.endpoint, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("endpoint %q = %v, want a %q message", tc.endpoint, err, tc.wantErr)
			}
			if !strings.Contains(err.Error(), "IDEAS_OBJECT_STORAGE_ENDPOINT") {
				t.Fatalf("error must name the field: %v", err)
			}
		})
	}
}

// Load keeps object storage off by default and only builds it from complete
// environment settings.
func TestLoadObjectStorage(t *testing.T) {
	t.Setenv("IDEAS_TEST_MODE", "1")
	t.Setenv("IDEAS_PUBLIC_URL", "http://127.0.0.1:8080")
	for _, key := range []string{
		"IDEAS_OBJECT_STORAGE_ENDPOINT", "IDEAS_OBJECT_STORAGE_BUCKET",
		"IDEAS_OBJECT_STORAGE_REGION", "IDEAS_OBJECT_STORAGE_PREFIX",
		"IDEAS_OBJECT_STORAGE_ACCESS_KEY", "IDEAS_OBJECT_STORAGE_SECRET_KEY",
	} {
		t.Setenv(key, "")
	}
	c, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if c.ObjectStorage.Enabled() {
		t.Fatalf("object storage must default to off: %+v", c.ObjectStorage)
	}
	if c.ObjectStorage.Region != "us-east-1" || c.ObjectStorage.Prefix != "ideas" {
		t.Fatalf("defaults = %+v", c.ObjectStorage)
	}

	t.Setenv("IDEAS_OBJECT_STORAGE_ENDPOINT", "https://s3.example.test/")
	t.Setenv("IDEAS_OBJECT_STORAGE_BUCKET", "fotos")
	t.Setenv("IDEAS_OBJECT_STORAGE_ACCESS_KEY", "a")
	t.Setenv("IDEAS_OBJECT_STORAGE_SECRET_KEY", "s")
	c, err = Load()
	if err != nil {
		t.Fatalf("load configured: %v", err)
	}
	if !c.ObjectStorage.Enabled() || c.ObjectStorage.Endpoint != "https://s3.example.test" {
		t.Fatalf("configured object storage = %+v", c.ObjectStorage)
	}
	if strings.Contains(c.String(), "s3.example.test") || strings.Contains(c.String(), "secret") {
		t.Fatalf("the startup summary leaks configuration details: %s", c.String())
	}
}
