// Package redact removes credentials from error text before it reaches a log
// or a job status that an owner can read.
package redact

import (
	"net/url"
	"regexp"
)

var (
	// urlPattern matches absolute URLs in free text, including the quoted form
	// net/http puts into its errors. Double quotes, spaces and angle brackets
	// end a URL; an apostrophe does not, it is legal in a path and must not cut
	// the match before a query token.
	urlPattern = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://[^\s"<>]+`)
	// authPattern matches Authorization header values, which carry the API key
	// or base64 userinfo. Everything up to the next whitespace is dropped, so
	// punctuation and unusual characters cannot leave a suffix behind.
	authPattern = regexp.MustCompile(`(?i)\b(bearer|basic)\s+\S+`)
	// escapePattern drops the quoted fragment of a Go URL escape error: the
	// characters it shows are a prefix of the secret that broke the URL.
	escapePattern = regexp.MustCompile(`invalid URL escape "[^"]*"`)
)

// String removes credentials from free text. Every URL keeps only its scheme
// and host: userinfo, path, query and fragment may all carry secrets. A value
// that cannot be parsed as a URL is dropped as a whole rather than echoed.
func String(s string) string {
	s = urlPattern.ReplaceAllStringFunc(s, func(raw string) string {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			return "[redacted-url]"
		}
		return u.Scheme + "://" + u.Host
	})
	s = escapePattern.ReplaceAllString(s, "invalid URL escape")
	return authPattern.ReplaceAllString(s, "$1 [redacted]")
}

// Error renders err for a log line or for jobs.last_error, which the owner can
// read. It never returns a raw URL. A nil error renders empty.
func Error(err error) string {
	if err == nil {
		return ""
	}
	return String(err.Error())
}

// Wrap returns an error with a redacted message that still unwraps to err, so
// errors.Is and errors.As keep working for callers that inspect the cause.
func Wrap(err error) error {
	if err == nil {
		return nil
	}
	return redactedError{err: err, msg: String(err.Error())}
}

type redactedError struct {
	err error
	msg string
}

func (e redactedError) Error() string { return e.msg }
func (e redactedError) Unwrap() error { return e.err }
