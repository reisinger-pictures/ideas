package api_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"testing"

	"github.com/reisinger-pictures/ideas/backend/internal/media"
	"github.com/reisinger-pictures/ideas/backend/internal/objectstore"
)

// testObjects is an in-memory object store for the API tests.
type testObjects map[string][]byte

func (o testObjects) Put(_ context.Context, key string, data []byte) error {
	o[key] = append([]byte(nil), data...)
	return nil
}

func (o testObjects) Get(_ context.Context, key string) ([]byte, error) {
	data, ok := o[key]
	if !ok {
		return nil, objectstore.ErrNotFound
	}
	return data, nil
}

func (o testObjects) Delete(_ context.Context, key string) error {
	delete(o, key)
	return nil
}

// TestAppStartsWithoutObjectStorage is the negative case: no storage config,
// no object store, and the app serves normally on the local filesystem.
func TestAppStartsWithoutObjectStorage(t *testing.T) {
	a := newTestApp(t)
	if a.im.Objects != nil {
		t.Fatalf("an unconfigured app must not have an object store")
	}
	resp := a.do(a.newClient(), http.MethodGet, "/healthz", nil, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz without object storage = %d", resp.StatusCode)
	}
	resp.Body.Close()
}

// TestAssetOriginalFallsBackToObjectStorage proves the optional storage is a
// mirror, not a second source of truth: the local copy wins, the object copy
// serves only when it is gone, and deleting the asset removes both.
func TestAssetOriginalFallsBackToObjectStorage(t *testing.T) {
	a := newTestApp(t)
	objects := testObjects{}
	a.im.Objects = objects
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Speicher")["id"].(string)
	upload := []byte("RIFF\x00\x00\x00\x00WAVEfmt gespeichert")
	up := a.upload(alice, ideaID, "ton.wav", upload)
	if up.StatusCode != http.StatusCreated {
		t.Fatalf("upload = %d", up.StatusCode)
	}
	assetID := decode(t, up)["asset"].(map[string]any)["id"].(string)
	var stored string
	if err := a.store.DB.QueryRow(`SELECT stored_name FROM assets WHERE id = ?`, assetID).Scan(&stored); err != nil {
		t.Fatalf("stored name: %v", err)
	}
	key := media.ObjectKey(stored)
	if _, ok := objects[key]; !ok {
		t.Fatalf("upload was not mirrored to the object store")
	}
	if err := os.Remove(media.OriginalPath(a.dataDir, stored)); err != nil {
		t.Fatalf("remove local original: %v", err)
	}

	resp := a.do(alice.client, http.MethodGet, "/api/assets/"+assetID+"/original", nil, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("original from object storage = %d", resp.StatusCode)
	}
	if got := body(t, resp); got != string(upload) {
		t.Fatalf("original from object storage = %q", got)
	}

	if resp := a.jsonRequest(alice, http.MethodDelete, "/api/assets/"+assetID, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete asset = %d", resp.StatusCode)
	}
	if _, ok := objects[key]; ok {
		t.Fatalf("deleting the asset left the object-storage copy behind")
	}
}

// TestObjectStorageFailureIsVisible: a configured store that rejects writes
// makes the upload fail instead of silently keeping only a local file.
func TestObjectStorageFailureIsVisible(t *testing.T) {
	a := newTestApp(t)
	a.im.Objects = failingObjects{}
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Kaputter Speicher")["id"].(string)
	up := a.upload(alice, ideaID, "bild.jpg", testJPEG(t))
	if up.StatusCode != http.StatusInternalServerError {
		t.Fatalf("upload with a failing object store = %d, want 500", up.StatusCode)
	}
}

type failingObjects struct{}

func (failingObjects) Put(context.Context, string, []byte) error {
	return errors.New("object storage unavailable")
}
func (failingObjects) Get(context.Context, string) ([]byte, error) {
	return nil, errors.New("object storage unavailable")
}
func (failingObjects) Delete(context.Context, string) error {
	return errors.New("object storage unavailable")
}
