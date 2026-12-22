package media

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

type archiveFile struct {
	name string
	data []byte
}

func makeZip(t *testing.T, files ...archiveFile) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range files {
		w, err := zw.Create(f.name)
		if err != nil {
			t.Fatalf("zip create %s: %v", f.name, err)
		}
		if _, err := w.Write(f.data); err != nil {
			t.Fatalf("zip write %s: %v", f.name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func importZip(t *testing.T, im *Importer, limits ArchiveLimits, files ...archiveFile) ArchiveResult {
	t.Helper()
	data := makeZip(t, files...)
	res, err := im.ImportArchive(bytes.NewReader(data), int64(len(data)), limits)
	if err != nil {
		t.Fatalf("import archive: %v", err)
	}
	return res
}

// TestImportArchiveUsesTheSavePipeline proves that every archive entry runs
// through the same validation as an upload: content sniffing, pixel limits,
// red/yellow markers, path flattening and content deduplication.
func TestImportArchiveUsesTheSavePipeline(t *testing.T) {
	im := newImporter(t, 1_000_000)
	res := importZip(t, im, ArchiveLimits{},
		archiveFile{name: "urlaub.jpg", data: makeJPEG(t, 40, 30)},
		archiveFile{name: "unterordner/grafik.png", data: makePNG(t, 12, 9)},
		archiveFile{name: "kopie.jpg", data: makeJPEG(t, 40, 30)},
		archiveFile{name: "wichtig-Rot.jpg", data: makeJPEG(t, 30, 20)},
		archiveFile{name: "gelb.jpg", data: jpegWithXMPLabel(t, "Gelb")},
		archiveFile{name: "kaputt.jpg", data: append([]byte{0xff, 0xd8, 0xff, 0xe0}, bytes.Repeat([]byte{0x41}, 32)...)},
		archiveFile{name: "ordner/", data: nil},
		archiveFile{name: "../pfad/ausbruch.jpg", data: makeJPEG(t, 10, 10)},
		archiveFile{name: ".DS_Store", data: []byte("junk")},
	)
	if len(res.Items) != 5 {
		t.Fatalf("imported %d entries, want 5: %+v", len(res.Items), res.Items)
	}
	if len(res.Rejected) != 1 || res.Rejected[0].Name != "kaputt.jpg" || !errors.Is(res.Rejected[0].Err, ErrUnsupported) {
		t.Fatalf("rejected = %+v, want the corrupt image", res.Rejected)
	}
	if res.Duplicates != 1 {
		t.Fatalf("duplicates = %d, want 1", res.Duplicates)
	}
	if res.Truncated {
		t.Fatalf("a small archive must not be truncated")
	}

	byName := map[string]ArchiveItem{}
	for _, item := range res.Items {
		byName[item.Name] = item
		if base := filepath.Base(item.Result.OriginalName); base != item.Result.OriginalName {
			t.Fatalf("entry %q kept a path in its original name: %q", item.Name, item.Result.OriginalName)
		}
		if _, err := os.Stat(OriginalPath(im.DataDir, item.Result.StoredName)); err != nil {
			t.Fatalf("entry %q has no stored original: %v", item.Name, err)
		}
	}
	if !byName["wichtig-Rot.jpg"].Result.Red {
		t.Fatalf("a -Rot archive entry must be marked red")
	}
	if !byName["gelb.jpg"].Result.Yellow {
		t.Fatalf("an XMP Gelb archive entry must be marked yellow")
	}
	if _, ok := byName["ausbruch.jpg"]; !ok {
		t.Fatalf("a traversal entry must be imported under its base name, got %+v", byName)
	}
}

// TestImportArchiveBudget stops on huge archives instead of trusting the sizes
// the archive declares.
func TestImportArchiveBudget(t *testing.T) {
	first := makeJPEG(t, 20, 20)
	second := makeJPEG(t, 21, 20)

	im := newImporter(t, 1_000_000)
	byEntry := importZip(t, im, ArchiveLimits{MaxEntries: 1},
		archiveFile{name: "eins.jpg", data: first},
		archiveFile{name: "zwei.jpg", data: second},
	)
	if len(byEntry.Items) != 1 || !byEntry.Truncated {
		t.Fatalf("entry limit = %d items, truncated %v; want 1 and true", len(byEntry.Items), byEntry.Truncated)
	}

	im = newImporter(t, 1_000_000)
	byBytes := importZip(t, im, ArchiveLimits{MaxTotal: int64(len(first))},
		archiveFile{name: "eins.jpg", data: first},
		archiveFile{name: "zwei.jpg", data: second},
	)
	if len(byBytes.Items) != 1 || !byBytes.Truncated {
		t.Fatalf("byte budget = %d items, truncated %v; want 1 and true", len(byBytes.Items), byBytes.Truncated)
	}
}

// TestImportArchiveKeepsThePixelLimit: an entry over the pixel limit is
// rejected like an upload, the remaining entries are still imported.
func TestImportArchiveKeepsThePixelLimit(t *testing.T) {
	im := newImporter(t, 10)
	res := importZip(t, im, ArchiveLimits{},
		archiveFile{name: "gross.jpg", data: makeJPEG(t, 20, 20)},
		archiveFile{name: "klein.png", data: makePNG(t, 2, 2)},
	)
	if len(res.Items) != 1 || res.Items[0].Name != "klein.png" {
		t.Fatalf("imported = %+v, want only the small image", res.Items)
	}
	if len(res.Rejected) != 1 || !errors.Is(res.Rejected[0].Err, ErrTooManyPixels) {
		t.Fatalf("rejected = %+v, want the pixel limit", res.Rejected)
	}
}

func TestImportArchiveRejectsNonZip(t *testing.T) {
	im := newImporter(t, 1_000_000)
	data := []byte("kein archiv")
	if _, err := im.ImportArchive(bytes.NewReader(data), int64(len(data)), ArchiveLimits{}); !errors.Is(err, ErrNotArchive) {
		t.Fatalf("expected ErrNotArchive, got %v", err)
	}
}

// TestImportArchiveKeepsOriginalNamePlain is the traversal guard: no entry
// name may survive as a path, regardless of separators.
func TestImportArchiveKeepsOriginalNamePlain(t *testing.T) {
	for _, raw := range []string{"../x.jpg", `..\x.jpg`, "/etc/x.jpg", "a/../../x.jpg"} {
		if name, ok := archiveEntryName(raw); !ok || name != "x.jpg" {
			t.Fatalf("archiveEntryName(%q) = %q, %v; want x.jpg", raw, name, ok)
		}
	}
	for _, raw := range []string{"", ".", "..", "ordner/", ".hidden.jpg"} {
		if name, ok := archiveEntryName(raw); ok {
			t.Fatalf("archiveEntryName(%q) = %q, want it dropped", raw, name)
		}
	}
}
