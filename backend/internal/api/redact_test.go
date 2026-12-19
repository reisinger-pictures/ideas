package api

import "testing"

func TestRedactedPath(t *testing.T) {
	cases := map[string]string{
		"/p/secret-token":               "/p/[token]",
		"/p/secret-token/media/asset_1": "/p/[token]/media/asset_1",
		"/p/secret-token/pdf":           "/p/[token]/pdf",
		"/p/":                           "/p/",
		"/api/ideas/idea_1":             "/api/ideas/idea_1",
		"/":                             "/",
	}
	for in, want := range cases {
		if got := redactedPath(in); got != want {
			t.Errorf("redactedPath(%q) = %q, want %q", in, got, want)
		}
	}
}
