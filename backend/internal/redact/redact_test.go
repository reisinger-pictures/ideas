package redact

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestString(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"plain text", "connection refused", "connection refused"},
		{"no url", "idea 42 is missing", "idea 42 is missing"},
		{"query token", "https://host/x?token=secret", "https://host"},
		{"userinfo", "https://alice:hunter2@host/v1", "https://host"},
		{"userinfo and query", "https://alice:hunter2@host/v1?api_key=secret", "https://host"},
		{"fragment token", "https://host/v1#token=secret", "https://host"},
		{
			"quoted net/http error",
			`Get "https://host/x?token=secret": dial tcp: connection refused`,
			`Get "https://host": dial tcp: connection refused`,
		},
		{
			"apostrophe in path before the token",
			`Get "https://shop.example/it's/signed?sig=TOPSECRET": boom`,
			`Get "https://shop.example": boom`,
		},
		{
			"two urls",
			"first https://a.test/x?token=one then https://b.test/y?token=two",
			"first https://a.test then https://b.test",
		},
		{"unparsable url", "https://host/%zz?token=secret", "[redacted-url]"},
		{
			"parse error detail drops the escape prefix",
			`parse "https://host/%secret": invalid URL escape "%se"`,
			`parse "[redacted-url]": invalid URL escape`,
		},
		{
			"bearer header",
			"Authorization: Bearer sk-live-secret",
			"Authorization: Bearer [redacted]",
		},
		{
			"basic header",
			"Authorization: Basic YWxpY2U6aHVudGVyMg==",
			"Authorization: Basic [redacted]",
		},
		{
			"bearer header with a suffix",
			"Authorization: Bearer sk-live-secret:extra",
			"Authorization: Bearer [redacted]",
		},
		{
			"bearer header with punctuation",
			"Authorization: Bearer !secret",
			"Authorization: Bearer [redacted]",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := String(tc.in)
			if got != tc.want {
				t.Fatalf("String(%q) = %q, want %q", tc.in, got, tc.want)
			}
			for _, secret := range []string{"secret", "TOPSECRET", "hunter2", "alice", "YWxpY2U6aHVudGVyMg=="} {
				if strings.Contains(tc.in, secret) && strings.Contains(got, secret) {
					t.Fatalf("String(%q) leaked %q: %q", tc.in, secret, got)
				}
			}
		})
	}
}

func TestError(t *testing.T) {
	if got := Error(nil); got != "" {
		t.Fatalf("Error(nil) = %q, want empty", got)
	}
	err := errors.New(`Post "https://user:pass@host/x?token=secret": boom`)
	if got := Error(err); strings.Contains(got, "secret") || strings.Contains(got, "pass") {
		t.Fatalf("Error() leaked credentials: %q", got)
	}
}

// A wrapped error keeps its identity for errors.Is while its message is safe.
func TestWrapKeepsTheCause(t *testing.T) {
	err := Wrap(fmt.Errorf(`Get "https://user:pass@host/x?token=secret": %w`, context.Canceled))
	if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "pass") {
		t.Fatalf("Wrap() leaked credentials: %q", err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Wrap() lost the sentinel: %v", err)
	}
	if Wrap(nil) != nil {
		t.Fatalf("Wrap(nil) must stay nil")
	}
}
