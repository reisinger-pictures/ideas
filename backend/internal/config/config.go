// Package config loads the runtime configuration from the environment and
// refuses to start a production server with an incomplete security-relevant
// configuration.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Addr           string
	DataDir        string
	WebDir         string
	PublicURL      string
	SecureCookies  bool
	SessionTTL     time.Duration
	MaxUploadBytes int64
	MaxPixels      int64
	TestMode       bool
	// TestAllowPrivate widens the test login from loopback to private
	// container addresses. Only the compose test profile sets it.
	TestAllowPrivate bool

	OIDC          OIDC
	Allowlist     Allowlist
	AI            AI
	Transcribe    Transcribe
	Jobs          Jobs
	ObjectStorage ObjectStorage
}

// ObjectStorage is the optional S3-compatible target for media originals.
// Empty means disabled: the local filesystem under DataDir stays the only
// storage, so a plain installation needs no object storage at all.
type ObjectStorage struct {
	Endpoint  string
	Bucket    string
	Region    string
	Prefix    string
	AccessKey string
	SecretKey string
}

// Enabled reports whether any object-storage setting is present. Validate
// rejects a partial configuration instead of silently staying local.
func (o ObjectStorage) Enabled() bool {
	return o.Endpoint != "" || o.Bucket != "" || o.AccessKey != "" || o.SecretKey != ""
}

// Jobs controls the background worker.
type Jobs struct {
	// Slots is how many jobs run at the same time (1..16).
	Slots int
	// PerOwner caps concurrent jobs per owner (1..Slots) so one account
	// cannot monopolize the queue.
	PerOwner int
	// Retention is how long finished (done or failed) jobs are kept before
	// the worker deletes them. Zero keeps them forever.
	Retention time.Duration
}

type OIDC struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	Scopes       []string
}

type Allowlist struct {
	Emails  []string
	Domains []string
	// Groups matches the groups claim of the verified ID token: the identity
	// provider stays the single place where people are managed.
	Groups []string
}

// AI is the OpenAI-compatible text adapter. It is optional: without it the
// product keeps working with manual editing only.
type AI struct {
	BaseURL string
	APIKey  string
	Model   string
	// MaxPendingPerUser bounds the open (pending or running) AI jobs of one
	// account; RequestsPerHour bounds how many AI jobs one account may start
	// in a rolling hour. Zero or negative disables the respective limit.
	MaxPendingPerUser int
	RequestsPerHour   int
}

func (a AI) Enabled() bool { return a.BaseURL != "" && a.Model != "" }

// Transcribe describes the on-demand local transcription process. Command may
// contain {input} and {output} placeholders; the process runs inside the
// container with a persistent model cache.
type Transcribe struct {
	Command   string
	ModelPath string
}

func Load() (Config, error) {
	c := Config{
		Addr:             env("IDEAS_ADDR", ":8080"),
		DataDir:          env("IDEAS_DATA_DIR", "/data"),
		WebDir:           env("IDEAS_WEB_DIR", "/srv/web"),
		PublicURL:        strings.TrimRight(env("IDEAS_PUBLIC_URL", "http://localhost:8080"), "/"),
		SessionTTL:       duration("IDEAS_SESSION_TTL", 7*24*time.Hour),
		MaxUploadBytes:   int64(envInt("IDEAS_MAX_UPLOAD_BYTES", 50<<20)),
		MaxPixels:        int64(envInt("IDEAS_MAX_PIXELS", 50_000_000)),
		TestMode:         env("IDEAS_TEST_MODE", "0") == "1",
		TestAllowPrivate: env("IDEAS_TEST_ALLOW_PRIVATE", "0") == "1",
		OIDC: OIDC{
			Issuer:       env("IDEAS_OIDC_ISSUER", ""),
			ClientID:     env("IDEAS_OIDC_CLIENT_ID", ""),
			ClientSecret: env("IDEAS_OIDC_CLIENT_SECRET", ""),
			Scopes:       strings.Fields(env("IDEAS_OIDC_SCOPES", "openid profile email")),
		},
		Allowlist: Allowlist{
			Emails:  splitList(env("IDEAS_ALLOWED_EMAILS", "")),
			Domains: splitList(env("IDEAS_ALLOWED_DOMAINS", "")),
			Groups:  splitList(env("IDEAS_ALLOWED_GROUPS", "")),
		},
		AI: AI{
			BaseURL:           strings.TrimRight(env("IDEAS_AI_BASE_URL", ""), "/"),
			APIKey:            env("IDEAS_AI_API_KEY", ""),
			Model:             env("IDEAS_AI_MODEL", ""),
			MaxPendingPerUser: envInt("IDEAS_AI_MAX_PENDING_PER_USER", 3),
			RequestsPerHour:   envInt("IDEAS_AI_REQUESTS_PER_HOUR", 30),
		},
		Transcribe: Transcribe{
			Command:   env("IDEAS_TRANSCRIBE_CMD", ""),
			ModelPath: env("IDEAS_WHISPER_MODEL", "/data/models/ggml-base.bin"),
		},
		Jobs: Jobs{
			Slots:     envInt("IDEAS_JOB_SLOTS", 3),
			PerOwner:  envInt("IDEAS_JOB_PER_OWNER", 1),
			Retention: duration("IDEAS_JOB_RETENTION", 7*24*time.Hour),
		},
		ObjectStorage: ObjectStorage{
			Endpoint:  strings.TrimRight(env("IDEAS_OBJECT_STORAGE_ENDPOINT", ""), "/"),
			Bucket:    env("IDEAS_OBJECT_STORAGE_BUCKET", ""),
			Region:    env("IDEAS_OBJECT_STORAGE_REGION", "us-east-1"),
			Prefix:    env("IDEAS_OBJECT_STORAGE_PREFIX", "ideas"),
			AccessKey: env("IDEAS_OBJECT_STORAGE_ACCESS_KEY", ""),
			SecretKey: env("IDEAS_OBJECT_STORAGE_SECRET_KEY", ""),
		},
	}
	if u, err := url.Parse(c.PublicURL); err == nil && u.Scheme == "https" {
		c.SecureCookies = true
	}
	if err := c.Validate(); err != nil {
		return Config{}, err
	}
	return c, nil
}

// Validate enforces that a production start cannot silently run without SSO:
// without an explicit test mode the OIDC configuration is mandatory.
func (c Config) Validate() error {
	var errs []error
	if c.PublicURL == "" {
		errs = append(errs, errors.New("IDEAS_PUBLIC_URL is empty"))
	}
	if !c.TestMode {
		if strings.HasPrefix(c.PublicURL, "http://localhost") || strings.HasPrefix(c.PublicURL, "http://127.0.0.1") {
			errs = append(errs, errors.New("IDEAS_PUBLIC_URL must be the real public origin outside test mode"))
		}
		if c.PublicURL != "" {
			if u, err := url.Parse(c.PublicURL); err != nil || u.Scheme != "https" || u.Host == "" {
				errs = append(errs, errors.New("IDEAS_PUBLIC_URL must be an https origin outside test mode (cookies are Secure only over TLS)"))
			}
		}
		if c.OIDC.Issuer == "" {
			errs = append(errs, errors.New("IDEAS_OIDC_ISSUER is required (or set IDEAS_TEST_MODE=1 for a loopback test server)"))
		}
		if c.OIDC.ClientID == "" {
			errs = append(errs, errors.New("IDEAS_OIDC_CLIENT_ID is required"))
		}
		if c.OIDC.ClientSecret == "" {
			errs = append(errs, errors.New("IDEAS_OIDC_CLIENT_SECRET is required"))
		}
	}
	if c.AI.BaseURL != "" {
		if err := validateAIBaseURL(c.AI.BaseURL, c.TestMode); err != nil {
			errs = append(errs, err)
		}
	}
	if c.ObjectStorage.Enabled() {
		var missing []string
		for _, field := range []struct{ name, value string }{
			{"IDEAS_OBJECT_STORAGE_ENDPOINT", c.ObjectStorage.Endpoint},
			{"IDEAS_OBJECT_STORAGE_BUCKET", c.ObjectStorage.Bucket},
			{"IDEAS_OBJECT_STORAGE_ACCESS_KEY", c.ObjectStorage.AccessKey},
			{"IDEAS_OBJECT_STORAGE_SECRET_KEY", c.ObjectStorage.SecretKey},
		} {
			if field.value == "" {
				missing = append(missing, field.name)
			}
		}
		if len(missing) > 0 {
			errs = append(errs, fmt.Errorf("object storage is partially configured, missing %s (leave every IDEAS_OBJECT_STORAGE_* empty to stay local)", strings.Join(missing, ", ")))
		}
		if c.ObjectStorage.Endpoint != "" {
			if err := validateEndpointURL(c.ObjectStorage.Endpoint, "IDEAS_OBJECT_STORAGE_ENDPOINT", "the access key has its own field", c.TestMode); err != nil {
				errs = append(errs, err)
			}
		}
	}
	// The worker's safe defaults only apply to unset fields; an explicit
	// out-of-range value must stop the start instead of silently falling back.
	if c.Jobs.Slots < 1 || c.Jobs.Slots > 16 {
		errs = append(errs, fmt.Errorf("IDEAS_JOB_SLOTS must be between 1 and 16, got %d", c.Jobs.Slots))
	}
	if c.Jobs.PerOwner < 1 || c.Jobs.PerOwner > c.Jobs.Slots {
		errs = append(errs, fmt.Errorf("IDEAS_JOB_PER_OWNER must be between 1 and IDEAS_JOB_SLOTS (%d), got %d", c.Jobs.Slots, c.Jobs.PerOwner))
	}
	if c.Jobs.Retention < 0 {
		errs = append(errs, fmt.Errorf("IDEAS_JOB_RETENTION must not be negative, got %s", c.Jobs.Retention))
	}
	return errors.Join(errs...)
}

// validateAIBaseURL keeps idea text and the API key off plaintext links.
func validateAIBaseURL(raw string, testMode bool) error {
	return validateEndpointURL(raw, "IDEAS_AI_BASE_URL", "credentials belong in IDEAS_AI_API_KEY", testMode)
}

// validateEndpointURL keeps secrets and content off plaintext links: the
// endpoint must be https, except for loopback or private IP addresses (and
// localhost) in the explicit test mode. Host names are deliberately not
// resolved: a DNS answer could change between the check and the request
// (TOCTOU). Credentials never belong in the URL. The raw URL is never echoed
// because it could carry a secret.
func validateEndpointURL(raw, field, credentialHint string, testMode bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" || u.Hostname() == "" {
		return fmt.Errorf("%s must be an absolute URL", field)
	}
	if u.User != nil {
		return fmt.Errorf("%s must not contain credentials; %s", field, credentialHint)
	}
	// A query or fragment can carry a token that would end up in logs and in
	// jobs.last_error through the HTTP client error. There is no use for one in
	// an endpoint: the adapter appends its own path.
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return fmt.Errorf("%s must not contain a query or fragment (they would leak into logs); %s", field, credentialHint)
	}
	if strings.EqualFold(u.Scheme, "https") {
		return nil
	}
	// A trailing dot is the fully qualified form of the same host, so trim it
	// before classifying.
	host := strings.TrimSuffix(u.Hostname(), ".")
	if strings.EqualFold(u.Scheme, "http") && testMode && localHost(host) {
		return nil
	}
	return fmt.Errorf("%s must use https (plain http is only allowed for loopback or private IP addresses in test mode)", field)
}

// localHost reports loopback or private IP addresses (and localhost): the only
// places where plain http cannot leak idea text beyond the machine or the local
// network. Host names are deliberately not resolved (TOCTOU), and one that
// merely looks like such a host is not enough.
func localHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate())
}

func (c Config) RedirectURL() string { return c.PublicURL + "/auth/callback" }

// CookiesSecure reports whether browser cookies must carry the Secure
// attribute. It follows the public origin: an https deployment always sets
// Secure cookies, even if a caller forgot to set the flag. Validate requires
// https outside test mode, so production cookies are always Secure.
func (c Config) CookiesSecure() bool {
	if c.SecureCookies {
		return true
	}
	u, err := url.Parse(c.PublicURL)
	return err == nil && u.Scheme == "https"
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	v, err := strconv.Atoi(env(key, ""))
	if err != nil {
		return def
	}
	return v
}

func duration(key string, def time.Duration) time.Duration {
	d, err := time.ParseDuration(env(key, ""))
	if err != nil {
		return def
	}
	return d
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, strings.ToLower(p))
		}
	}
	return out
}

// String never prints secrets; it is used in startup logs.
func (c Config) String() string {
	return fmt.Sprintf("addr=%s data=%s web=%s public=%s test=%t oidc=%t ai=%t transcribe=%t object_storage=%t",
		c.Addr, c.DataDir, c.WebDir, c.PublicURL, c.TestMode, c.OIDC.Issuer != "", c.AI.Enabled(), c.Transcribe.Command != "", c.ObjectStorage.Enabled())
}
