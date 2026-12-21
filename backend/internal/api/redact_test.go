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
		// Share stashes are bearer capabilities as well.
		"/share/pending/stash-id/meta":    "/share/pending/[token]/meta",
		"/share/pending/stash-id/files/0": "/share/pending/[token]/files/0",
		"/share/resume/stash-id":          "/share/resume/[token]",
		"/share/pending/":                 "/share/pending/",
		"/share/resume/":                  "/share/resume/",
	}
	for in, want := range cases {
		if got := redactedPath(in); got != want {
			t.Errorf("redactedPath(%q) = %q, want %q", in, got, want)
		}
	}
}
