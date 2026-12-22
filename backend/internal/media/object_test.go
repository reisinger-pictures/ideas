package media

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/reisinger-pictures/ideas/backend/internal/objectstore"
)

// memoryObjects is an in-memory object store for the media tests.
type memoryObjects struct {
	mu      sync.Mutex
	data    map[string][]byte
	failPut bool
}

func newMemoryObjects() *memoryObjects { return &memoryObjects{data: map[string][]byte{}} }

func (m *memoryObjects) Put(_ context.Context, key string, data []byte) error {
	if m.failPut {
		return errors.New("object storage unavailable")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[key] = append([]byte(nil), data...)
	return nil
}

func (m *memoryObjects) Get(_ context.Context, key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, ok := m.data[key]
	if !ok {
		return nil, objectstore.ErrNotFound
	}
	return append([]byte(nil), data...), nil
}

func (m *memoryObjects) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, key)
	return nil
}

// TestSaveMirrorsOriginalToObjectStorage: the local file stays primary, the
// object store gets a copy under a content-hash key, and Remove deletes both.
func TestSaveMirrorsOriginalToObjectStorage(t *testing.T) {
	objects := newMemoryObjects()
	im := newImporter(t, 1_000_000)
	im.Objects = objects
	data := makeJPEG(t, 30, 20)
	res, err := im.Save(bytes.NewReader(data), "urlaub.jpg")
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if _, err := os.Stat(OriginalPath(im.DataDir, res.StoredName)); err != nil {
		t.Fatalf("local original missing: %v", err)
	}
	key := ObjectKey(res.StoredName)
	if mirrored, ok := objects.data[key]; !ok || !bytes.Equal(mirrored, data) {
		t.Fatalf("mirrored object = %d bytes, want the upload", len(mirrored))
	}
	if bytes.Contains([]byte(key), []byte("urlaub")) {
		t.Fatalf("object key leaks the original name: %q", key)
	}

	im.Remove(res.StoredName)
	if _, ok := objects.data[key]; ok {
		t.Fatalf("Remove left the object-storage copy behind")
	}
	if _, err := os.Stat(OriginalPath(im.DataDir, res.StoredName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Remove left the local original behind: %v", err)
	}
}

// TestOpenOriginalFallsBackToObjectStorage: when the local copy is gone the
// owner route can still read the mirrored original.
func TestOpenOriginalFallsBackToObjectStorage(t *testing.T) {
	objects := newMemoryObjects()
	im := newImporter(t, 1_000_000)
	im.Objects = objects
	data := makeJPEG(t, 30, 20)
	res, err := im.Save(bytes.NewReader(data), "urlaub.jpg")
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if err := os.Remove(OriginalPath(im.DataDir, res.StoredName)); err != nil {
		t.Fatalf("remove local original: %v", err)
	}
	f, size, err := im.OpenOriginal(context.Background(), res.StoredName)
	if err != nil {
		t.Fatalf("open original: %v", err)
	}
	defer f.Close()
	got, err := io.ReadAll(f)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(got, data) || size != int64(len(data)) {
		t.Fatalf("fallback = %d bytes (%d), want the upload (%d)", len(got), size, len(data))
	}

	// Without the object store a missing local file is a plain not-exist.
	local := newImporter(t, 1_000_000)
	if _, _, err := local.OpenOriginal(context.Background(), "fehlt.jpg"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist, got %v", err)
	}
}

// TestSaveFailsCleanlyWhenMirrorFails: a configured but broken object store
// must not leave a half-written local original.
func TestSaveFailsCleanlyWhenMirrorFails(t *testing.T) {
	objects := newMemoryObjects()
	objects.failPut = true
	im := newImporter(t, 1_000_000)
	im.Objects = objects
	data := makeJPEG(t, 10, 10)
	if _, err := im.Save(bytes.NewReader(data), "urlaub.jpg"); err == nil {
		t.Fatalf("a failing mirror must fail the save")
	}
	entries, err := os.ReadDir(filepath.Join(im.DataDir, "media", "orig"))
	if err == nil && len(entries) != 0 {
		t.Fatalf("a failed save left %d original(s) behind", len(entries))
	}
}
