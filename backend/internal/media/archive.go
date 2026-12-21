package media

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"path"
	"strings"
)

// ErrNotArchive reports input that is not a readable ZIP archive.
var ErrNotArchive = errors.New("not a zip archive")

// ArchiveLimits bounds one archive independently of the per-file limits of the
// importer. A ZIP can declare any uncompressed size, so the adapter never
// trusts the central directory: it reads through a budget and stops there.
type ArchiveLimits struct {
	// MaxEntries is how many archive entries are inspected (default 100).
	MaxEntries int
	// MaxTotal is the uncompressed byte budget of the whole import
	// (default four times the per-file limit).
	MaxTotal int64
}

// ArchiveItem is one entry that passed the validation pipeline.
type ArchiveItem struct {
	// Name is the sanitized base name the entry was imported under.
	Name   string
	Result Result
}

// ArchiveRejection is one entry the validation pipeline refused.
type ArchiveRejection struct {
	Name string
	Err  error
}

// ArchiveResult is the outcome of one archive import. A rejected entry never
// aborts the others; Truncated means the archive was larger than the limits.
type ArchiveResult struct {
	Items      []ArchiveItem
	Rejected   []ArchiveRejection
	Duplicates int
	Truncated  bool
}

// ImportArchive unpacks a ZIP archive and runs every regular file through the
// same Save pipeline as an upload: content sniffing, size and pixel limits,
// EXIF orientation and the red/yellow markers. Directory entries, hidden
// system files (".DS_Store", "__MACOSX") and non-regular entries are skipped;
// paths are flattened to their base name, so an entry can never escape the
// media directory.
func (im *Importer) ImportArchive(r io.ReaderAt, size int64, limits ArchiveLimits) (ArchiveResult, error) {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return ArchiveResult{}, ErrNotArchive
	}
	res := ArchiveResult{Items: []ArchiveItem{}, Rejected: []ArchiveRejection{}}
	maxEntries := limits.MaxEntries
	if maxEntries <= 0 {
		maxEntries = 100
	}
	maxTotal := limits.MaxTotal
	if maxTotal <= 0 {
		maxBytes := im.MaxBytes
		if maxBytes <= 0 {
			maxBytes = 25 << 20
		}
		maxTotal = 4 * maxBytes
	}
	seen := map[string]bool{}
	remaining := maxTotal
	inspected := 0
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		name, ok := archiveEntryName(f.Name)
		if !ok {
			continue
		}
		if !f.Mode().IsRegular() {
			// Symlinks and device nodes carry no importable content.
			continue
		}
		if inspected >= maxEntries || remaining <= 0 {
			res.Truncated = true
			break
		}
		inspected++
		rc, err := f.Open()
		if err != nil {
			res.Rejected = append(res.Rejected, ArchiveRejection{Name: name, Err: err})
			continue
		}
		data, readErr := io.ReadAll(io.LimitReader(rc, remaining+1))
		rc.Close()
		if readErr != nil {
			res.Rejected = append(res.Rejected, ArchiveRejection{Name: name, Err: readErr})
			continue
		}
		if int64(len(data)) > remaining {
			res.Truncated = true
			break
		}
		remaining -= int64(len(data))
		sum := sha256.Sum256(data)
		key := hex.EncodeToString(sum[:])
		if seen[key] {
			res.Duplicates++
			continue
		}
		saved, err := im.Save(bytes.NewReader(data), name)
		if err != nil {
			res.Rejected = append(res.Rejected, ArchiveRejection{Name: name, Err: err})
			continue
		}
		seen[key] = true
		res.Items = append(res.Items, ArchiveItem{Name: name, Result: saved})
	}
	return res, nil
}

// archiveEntryName flattens an archive path to a safe base name. Directory
// entries, empty names, dot files and ".." are dropped; the importer only ever
// sees a plain file name, never a path.
func archiveEntryName(raw string) (string, bool) {
	clean := strings.ReplaceAll(raw, "\\", "/")
	if strings.HasSuffix(clean, "/") {
		return "", false
	}
	name := path.Base(clean)
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, ".") {
		return "", false
	}
	return name, true
}
