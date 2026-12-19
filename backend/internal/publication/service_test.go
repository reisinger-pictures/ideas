package publication

import (
	"strings"
	"testing"
)

func TestTokenAndHash(t *testing.T) {
	token, err := NewToken()
	if err != nil {
		t.Fatalf("new token: %v", err)
	}
	// 32 random bytes in unpadded base64url.
	if len(token) != 43 {
		t.Fatalf("token length = %d", len(token))
	}
	if strings.ContainsAny(token, "+/=") {
		t.Fatalf("token is not base64url: %q", token)
	}
	h := HashToken(token)
	if len(h) != 64 {
		t.Fatalf("hash length = %d", len(h))
	}
	if h != HashToken(token) {
		t.Fatalf("hash is not deterministic")
	}
	if h == HashToken(token+"x") {
		t.Fatalf("different tokens must hash differently")
	}
	other, err := NewToken()
	if err != nil {
		t.Fatalf("new token: %v", err)
	}
	if other == token {
		t.Fatalf("two tokens are equal")
	}
}

func TestMediaPathRejectsTraversal(t *testing.T) {
	s := &Service{DataDir: "/data"}
	for _, name := range []string{"", ".", "..", "../ideas.db", "a/b.jpg"} {
		if _, err := s.MediaPath("pub_x", name); err == nil {
			t.Errorf("derivative %q must be rejected", name)
		}
	}
	got, err := s.MediaPath("pub_x", "abc.jpg.jpg")
	if err != nil {
		t.Fatalf("valid derivative rejected: %v", err)
	}
	if got != "/data/media/pub/pub_x/abc.jpg.jpg" {
		t.Fatalf("path = %q", got)
	}
}
