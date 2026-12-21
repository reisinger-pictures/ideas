package api_test

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/reisinger-pictures/ideas/backend/internal/media"
)

// TestAssetOriginalServesTextInline covers a plain-text upload: the importer
// stores it as application/octet-stream, the handler sniffs it and serves it
// as text/plain so the browser displays it instead of downloading. Real
// binary content keeps the stored type.
func TestAssetOriginalServesTextInline(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Text")["id"].(string)

	notiz := []byte("Notiz\nzweite Zeile\n")
	up := a.upload(alice, ideaID, "notiz.txt", notiz)
	if up.StatusCode != http.StatusCreated {
		t.Fatalf("text upload = %d", up.StatusCode)
	}
	assetID := decode(t, up)["asset"].(map[string]any)["id"].(string)
	resp := a.do(alice.client, http.MethodGet, "/api/assets/"+assetID+"/original", nil, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("text original = %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Fatalf("text original type = %q", got)
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "inline;") {
		t.Fatalf("text original disposition = %q", cd)
	}
	if got := body(t, resp); got != string(notiz) {
		t.Fatalf("text original body = %q", got)
	}

	binary := []byte{0x00, 0x01, 0x02, 0xff, 0x00}
	up = a.upload(alice, ideaID, "daten.bin", binary)
	if up.StatusCode != http.StatusCreated {
		t.Fatalf("binary upload = %d", up.StatusCode)
	}
	binaryID := decode(t, up)["asset"].(map[string]any)["id"].(string)
	resp = a.do(alice.client, http.MethodGet, "/api/assets/"+binaryID+"/original", nil, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("binary original = %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); got != "application/octet-stream" {
		t.Fatalf("binary original type = %q", got)
	}
	resp.Body.Close()
}

// TestAssetOriginalIsOwnerOnly covers the original endpoint: only the account
// that owns the asset gets the untouched bytes. Everyone else gets 404, even
// with a read grant and regardless of the red or yellow mark.
func TestAssetOriginalIsOwnerOnly(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	bob := a.login("bob@example.test")
	ideaID := a.createIdea(alice, "Originale")["id"].(string)

	audio := []byte("RIFF\x00\x00\x00\x00WAVEfmt private bytes")
	up := a.upload(alice, ideaID, "geheimer-ton.wav", audio)
	if up.StatusCode != http.StatusCreated {
		t.Fatalf("audio upload = %d", up.StatusCode)
	}
	assetID := decode(t, up)["asset"].(map[string]any)["id"].(string)
	original := "/api/assets/" + assetID + "/original"

	// Nobody without a session reaches an original.
	if resp := a.do(a.newClient(), http.MethodGet, original, nil, nil, ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous original = %d, want 401", resp.StatusCode)
	}

	// The owner gets the untouched bytes, the stored type and a generic name.
	resp := a.do(alice.client, http.MethodGet, original, nil, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("owner original = %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); got != "audio/wav" {
		t.Fatalf("original content type = %q", got)
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "inline;") ||
		!strings.Contains(cd, "original") || strings.Contains(cd, "geheimer-ton") {
		t.Fatalf("original disposition = %q", cd)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "private, no-store" {
		t.Fatalf("original cache = %q", cc)
	}
	if got := body(t, resp); got != string(audio) {
		t.Fatalf("original body = %q", got)
	}

	// A foreign account gets nothing, and neither does a granted reader.
	resp = a.do(bob.client, http.MethodGet, original, nil, nil, "")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign original = %d, want 404", resp.StatusCode)
	}
	if leaked := body(t, resp); strings.Contains(leaked, "geheimer-ton") || strings.Contains(leaked, "RIFF") {
		t.Fatalf("foreign original leaked: %q", leaked)
	}
	grant := a.jsonRequest(alice, http.MethodPost, "/api/ideas/"+ideaID+"/grants", map[string]string{"email": bob.email})
	if grant.StatusCode != http.StatusCreated {
		t.Fatalf("grant = %d", grant.StatusCode)
	}
	grant.Body.Close()
	if resp := a.do(bob.client, http.MethodGet, original, nil, nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("granted reader original = %d, want 404", resp.StatusCode)
	}

	// Red and yellow assets stay owner-only too. Approving the yellow preview
	// explicitly does not open the original.
	red := a.upload(alice, ideaID, "geheim-Rot.jpg", testJPEGVariant(t, 40))
	if red.StatusCode != http.StatusCreated {
		t.Fatalf("red upload = %d", red.StatusCode)
	}
	redID := decode(t, red)["asset"].(map[string]any)["id"].(string)
	yellow := a.upload(alice, ideaID, "gelb.jpg", testJPEGWithXMPLabel(t, "Gelb"))
	if yellow.StatusCode != http.StatusCreated {
		t.Fatalf("yellow upload = %d", yellow.StatusCode)
	}
	yellowID := decode(t, yellow)["asset"].(map[string]any)["id"].(string)
	approval := a.jsonRequest(alice, http.MethodPost, "/api/assets/"+yellowID+"/yellow-approval", nil)
	if approval.StatusCode != http.StatusOK {
		t.Fatalf("yellow approval = %d", approval.StatusCode)
	}
	approval.Body.Close()
	for _, tc := range []struct {
		name string
		id   string
	}{
		{"red", redID},
		{"approved yellow", yellowID},
	} {
		path := "/api/assets/" + tc.id + "/original"
		owner := a.do(alice.client, http.MethodGet, path, nil, nil, "")
		if owner.StatusCode != http.StatusOK {
			t.Fatalf("%s owner original = %d", tc.name, owner.StatusCode)
		}
		owner.Body.Close()
		if reader := a.do(bob.client, http.MethodGet, path, nil, nil, ""); reader.StatusCode != http.StatusNotFound {
			t.Fatalf("%s reader original = %d, want 404", tc.name, reader.StatusCode)
		}
	}

	// A row whose file vanished from disk is a plain 404, not a server error.
	stored, err := a.store.AssetAnyUser(context.Background(), assetID)
	if err != nil {
		t.Fatalf("load stored asset: %v", err)
	}
	if err := os.Remove(media.OriginalPath(a.dataDir, stored.StoredName)); err != nil {
		t.Fatalf("remove original: %v", err)
	}
	if resp := a.do(alice.client, http.MethodGet, original, nil, nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing original = %d, want 404", resp.StatusCode)
	}
}
