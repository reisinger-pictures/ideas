// Package media validates, stores and derives uploads. Originals live outside
// the webroot; only explicitly derived, cleaned previews are ever served.
package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/reisinger-pictures/ideas/backend/internal/fingerprint"
	"github.com/reisinger-pictures/ideas/backend/internal/objectstore"
)

var (
	ErrTooLarge      = errors.New("file too large")
	ErrTooManyPixels = errors.New("image dimensions exceed the limit")
	ErrUnsupported   = errors.New("unsupported file type")
)

type Importer struct {
	DataDir   string
	MaxBytes  int64
	MaxPixels int64
	// Objects is the optional object-storage mirror for originals. A nil
	// store keeps everything on the local filesystem, which stays the
	// primary and always-written storage.
	Objects objectstore.Store
}

type Result struct {
	Kind         string
	OriginalName string
	StoredName   string
	Mime         string
	Bytes        int64
	Width        int
	Height       int
	SHA256       string
	// Fingerprint is the perceptual hash of an image (see the fingerprint
	// package); it stays empty for audio and other files.
	Fingerprint string
	Red         bool
	Yellow      bool
}

func (im *Importer) mediaDir(sub string) (string, error) {
	dir := filepath.Join(im.DataDir, "media", sub)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}
	return dir, nil
}

// Save validates an upload by its actual content, stores the original
// unmodified (outside the webroot) and derives a cleaned preview for images.
// The red/yellow markers are read before any metadata is dropped.
func (im *Importer) Save(r io.Reader, originalName string) (Result, error) {
	return im.SaveContext(context.Background(), r, originalName)
}

// SaveContext is Save with a caller context for the optional object-storage
// mirror. The local file is always written first; the mirror only adds a copy.
func (im *Importer) SaveContext(ctx context.Context, r io.Reader, originalName string) (Result, error) {
	maxBytes := im.MaxBytes
	if maxBytes <= 0 {
		maxBytes = 25 << 20
	}
	maxPixels := im.MaxPixels
	if maxPixels <= 0 {
		maxPixels = 24_000_000
	}
	var buf bytes.Buffer
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(&buf, h), io.LimitReader(r, maxBytes+1))
	if err != nil {
		return Result{}, err
	}
	if n > maxBytes {
		return Result{}, ErrTooLarge
	}
	data := buf.Bytes()
	mime := detectMime(data)
	res := Result{
		OriginalName: filepath.Base(originalName),
		Mime:         mime,
		Bytes:        n,
		SHA256:       hex.EncodeToString(h.Sum(nil)),
	}
	// Every label counts: one red marker wins over a yellow one, and an
	// unrecognised representation must never hide a marker (see xmpLabels).
	red := isRedName(res.OriginalName)
	yellow := false
	for _, label := range xmpLabels(data) {
		if isRedLabel(label) {
			red = true
		}
		if isYellowLabel(label) {
			yellow = true
		}
	}
	res.Red = red
	res.Yellow = !red && yellow

	ext := extensionFor(mime)
	res.StoredName = res.SHA256[:32] + ext
	origDir, err := im.mediaDir("orig")
	if err != nil {
		return Result{}, err
	}
	original := filepath.Join(origDir, res.StoredName)
	if err := os.WriteFile(original, data, 0o640); err != nil {
		return Result{}, err
	}
	if im.Objects != nil {
		if err := im.Objects.Put(ctx, ObjectKey(res.StoredName), data); err != nil {
			_ = os.Remove(original)
			return Result{}, err
		}
	}

	switch {
	case strings.HasPrefix(mime, "image/"):
		if err := im.prepareImage(&res, data, maxPixels); err != nil {
			im.discardOriginal(ctx, res.StoredName)
			return Result{}, err
		}
	case strings.HasPrefix(mime, "audio/"):
		res.Kind = "audio"
	default:
		res.Kind = "file"
	}
	return res, nil
}

// discardOriginal removes the local and the mirrored copy of a rejected
// import, so a failed validation leaves nothing behind.
func (im *Importer) discardOriginal(ctx context.Context, stored string) {
	_ = os.Remove(OriginalPath(im.DataDir, stored))
	if im.Objects != nil {
		_ = im.Objects.Delete(ctx, ObjectKey(stored))
	}
}

// ObjectKey is the object-storage key of a stored original. It is a fixed
// namespace plus the content hash, never an original file name.
func ObjectKey(stored string) string { return "media/orig/" + filepath.Base(stored) }

// OpenOriginal opens an untouched original: the local file first, the
// optional object store only when the local copy is gone. The size is
// returned for the HTTP handler.
func (im *Importer) OpenOriginal(ctx context.Context, stored string) (io.ReadSeekCloser, int64, error) {
	f, err := os.Open(OriginalPath(im.DataDir, stored))
	if err == nil {
		info, statErr := f.Stat()
		if statErr != nil {
			f.Close()
			return nil, 0, statErr
		}
		return f, info.Size(), nil
	}
	if !errors.Is(err, os.ErrNotExist) || im.Objects == nil {
		return nil, 0, err
	}
	data, getErr := im.Objects.Get(ctx, ObjectKey(stored))
	if getErr != nil {
		return nil, 0, getErr
	}
	return readSeekCloser{bytes.NewReader(data)}, int64(len(data)), nil
}

type readSeekCloser struct{ io.ReadSeeker }

func (readSeekCloser) Close() error { return nil }

// CleanPreview turns a fetched image into a metadata-free JPEG preview and
// returns its upright pixel size. It applies the same pixel limit as Save but
// stores nothing; link candidates are shown with it before they become assets.
func (im *Importer) CleanPreview(data []byte) ([]byte, int, int, error) {
	maxPixels := int64(24_000_000)
	if im != nil && im.MaxPixels > 0 {
		maxPixels = im.MaxPixels
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, 0, 0, ErrUnsupported
	}
	if int64(cfg.Width)*int64(cfg.Height) > maxPixels {
		return nil, 0, 0, ErrTooManyPixels
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, 0, 0, ErrUnsupported
	}
	img = applyOrientation(img, exifOrientation(data))
	width, height := img.Bounds().Dx(), img.Bounds().Dy()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, resizeMax(img, 800), &jpeg.Options{Quality: 82}); err != nil {
		return nil, 0, 0, err
	}
	return buf.Bytes(), width, height, nil
}

func (im *Importer) prepareImage(res *Result, data []byte, maxPixels int64) error {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return ErrUnsupported
	}
	if int64(cfg.Width)*int64(cfg.Height) > maxPixels {
		return ErrTooManyPixels
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return ErrUnsupported
	}
	img = applyOrientation(img, exifOrientation(data))
	res.Width, res.Height = img.Bounds().Dx(), img.Bounds().Dy()
	res.Kind = "image"
	// The fingerprint is taken from the upright pixels, so two uploads of the
	// same photo compare equal regardless of their EXIF orientation.
	res.Fingerprint = fingerprint.Of(img)

	previewDir, err := im.mediaDir("preview")
	if err != nil {
		return err
	}
	clean := resizeMax(img, 1600)
	f, err := os.Create(filepath.Join(previewDir, PreviewName(res.StoredName)))
	if err != nil {
		return err
	}
	defer f.Close()
	return jpeg.Encode(f, clean, &jpeg.Options{Quality: 85})
}

// PreviewName is the cleaned preview of an original. It contains no metadata
// and no original file name, so it is the anonymized preview the owner
// reviews and explicitly approves before a yellow asset is shared.
func PreviewName(stored string) string { return stored + ".jpg" }

// OriginalPath is where the untouched upload lives (never served).
func OriginalPath(dataDir, stored string) string {
	return filepath.Join(dataDir, "media", "orig", filepath.Base(stored))
}

// PreviewPath is where the cleaned preview lives.
func PreviewPath(dataDir, stored string) string {
	return filepath.Join(dataDir, "media", "preview", PreviewName(filepath.Base(stored)))
}

// Remove deletes the stored original and preview of an asset.
func Remove(dataDir, stored string) {
	_ = os.Remove(OriginalPath(dataDir, stored))
	_ = os.Remove(PreviewPath(dataDir, stored))
}

// Remove deletes the stored original and preview of an asset managed by this
// importer, including the optional object-storage copy.
func (im *Importer) Remove(stored string) {
	Remove(im.DataDir, stored)
	if im.Objects != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = im.Objects.Delete(ctx, ObjectKey(stored))
	}
}

func detectMime(data []byte) string {
	if len(data) < 12 {
		return "application/octet-stream"
	}
	switch {
	case bytes.HasPrefix(data, []byte{0xff, 0xd8, 0xff}):
		return "image/jpeg"
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case bytes.HasPrefix(data, []byte("GIF8")):
		return "image/gif"
	case bytes.HasPrefix(data, []byte("RIFF")) && bytes.HasPrefix(data[8:], []byte("WEBP")):
		return "image/webp"
	case bytes.HasPrefix(data, []byte("ID3")):
		return "audio/mpeg"
	case bytes.HasPrefix(data, []byte("OggS")):
		return "audio/ogg"
	case bytes.HasPrefix(data, []byte("RIFF")) && bytes.HasPrefix(data[8:], []byte("WAVE")):
		return "audio/wav"
	case bytes.HasPrefix(data, []byte("%PDF")):
		return "application/pdf"
	}
	return "application/octet-stream"
}

func extensionFor(mime string) string {
	switch mime {
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "audio/mpeg":
		return ".mp3"
	case "audio/ogg":
		return ".ogg"
	case "audio/wav":
		return ".wav"
	}
	return ".bin"
}

// isRedName implements the "-Rot" convention: a red mark in the file name
// blocks sharing, AI, export and third-party previews.
func isRedName(name string) bool {
	return strings.Contains(strings.ToLower(name), "-rot")
}

func isRedLabel(label string) bool {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "rot", "red":
		return true
	}
	return false
}

func isYellowLabel(label string) bool {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "gelb", "yellow":
		return true
	}
	return false
}

func resizeMax(src image.Image, max int) image.Image {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if w <= max && h <= max {
		return src
	}
	scale := float64(max) / float64(w)
	if h > w {
		scale = float64(max) / float64(h)
	}
	nw, nh := int(float64(w)*scale), int(float64(h)*scale)
	if nw < 1 {
		nw = 1
	}
	if nh < 1 {
		nh = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Over, nil)
	return dst
}

// applyOrientation rotates/flips according to the EXIF orientation value so
// previews are upright without keeping any metadata.
func applyOrientation(src image.Image, orientation int) image.Image {
	if orientation < 2 || orientation > 8 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	var dst *image.RGBA
	if orientation >= 5 {
		dst = image.NewRGBA(image.Rect(0, 0, h, w))
	} else {
		dst = image.NewRGBA(image.Rect(0, 0, w, h))
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := src.At(b.Min.X+x, b.Min.Y+y)
			var nx, ny int
			switch orientation {
			case 2:
				nx, ny = w-1-x, y
			case 3:
				nx, ny = w-1-x, h-1-y
			case 4:
				nx, ny = x, h-1-y
			case 5:
				nx, ny = y, x
			case 6:
				nx, ny = h-1-y, x
			case 7:
				nx, ny = h-1-y, w-1-x
			case 8:
				nx, ny = y, w-1-x
			default:
				nx, ny = x, y
			}
			dst.Set(nx, ny, c)
		}
	}
	return dst
}
