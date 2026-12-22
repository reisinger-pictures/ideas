package media

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"testing"
)

func testImage(w, h int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 20), G: uint8(y * 30), B: 90, A: 255})
		}
	}
	return img
}

func makeJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, testImage(w, h), &jpeg.Options{Quality: 80}); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	return buf.Bytes()
}

func makePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, testImage(w, h)); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

// insertSegment puts a JPEG segment directly after SOI.
func insertSegment(data []byte, marker byte, payload []byte) []byte {
	seg := []byte{0xff, marker}
	var length [2]byte
	binary.BigEndian.PutUint16(length[:], uint16(len(payload)+2))
	seg = append(seg, length[:]...)
	seg = append(seg, payload...)
	out := make([]byte, 0, len(data)+len(seg))
	out = append(out, data[:2]...)
	out = append(out, seg...)
	out = append(out, data[2:]...)
	return out
}

func jpegWithOrientation(t *testing.T, orientation int) []byte {
	t.Helper()
	data := makeJPEG(t, 8, 6)
	tiff := []byte{
		'I', 'I', 42, 0, 8, 0, 0, 0,
		1, 0,
		0x12, 0x01, 3, 0, 1, 0, 0, 0, byte(orientation), 0, 0, 0,
		0, 0, 0, 0,
	}
	payload := append([]byte("Exif\x00\x00"), tiff...)
	return insertSegment(data, 0xe1, payload)
}

func jpegWithXMPLabel(t *testing.T, label string) []byte {
	t.Helper()
	data := makeJPEG(t, 8, 6)
	xmp := []byte(`<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF><rdf:Description xmp:Label="` + label + `"/></rdf:RDF></x:xmpmeta>`)
	return insertSegment(data, 0xe1, append([]byte("http://ns.adobe.com/xap/1.0/\x00"), xmp...))
}

// jpegWithXMPRaw embeds an arbitrary XMP packet.
func jpegWithXMPRaw(t *testing.T, xmp string) []byte {
	t.Helper()
	data := makeJPEG(t, 8, 6)
	return insertSegment(data, 0xe1, append([]byte("http://ns.adobe.com/xap/1.0/\x00"), xmp...))
}

func newImporter(t *testing.T, maxPixels int64) *Importer {
	t.Helper()
	return &Importer{DataDir: t.TempDir(), MaxBytes: 10 << 20, MaxPixels: maxPixels}
}

func TestSaveJPEGDerivesCleanPreview(t *testing.T) {
	im := newImporter(t, 1_000_000)
	res, err := im.Save(bytes.NewReader(makeJPEG(t, 40, 30)), "urlaub.jpg")
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if res.Kind != "image" || res.Width != 40 || res.Height != 30 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if res.Red || res.Yellow {
		t.Fatalf("plain image must not be marked: %+v", res)
	}
	if _, err := os.Stat(OriginalPath(im.DataDir, res.StoredName)); err != nil {
		t.Fatalf("original missing: %v", err)
	}
	if _, err := os.Stat(PreviewPath(im.DataDir, res.StoredName)); err != nil {
		t.Fatalf("preview missing: %v", err)
	}
}

func TestSavePNG(t *testing.T) {
	im := newImporter(t, 1_000_000)
	res, err := im.Save(bytes.NewReader(makePNG(t, 12, 9)), "grafik.png")
	if err != nil {
		t.Fatalf("save png: %v", err)
	}
	if res.Kind != "image" || res.Width != 12 || res.Height != 9 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if res.Fingerprint == "" {
		t.Fatalf("an image upload needs a fingerprint: %+v", res)
	}
}

// TestSaveAudioHasNoFingerprint pins the boundary: only images carry a
// perceptual hash, so an audio asset can never enter the visual index.
func TestSaveAudioHasNoFingerprint(t *testing.T) {
	im := newImporter(t, 1_000_000)
	res, err := im.Save(bytes.NewReader([]byte("RIFF\x00\x00\x00\x00WAVEfmt ")), "notiz.wav")
	if err != nil {
		t.Fatalf("save audio: %v", err)
	}
	if res.Kind != "audio" || res.Fingerprint != "" {
		t.Fatalf("audio result = %+v, want kind audio and no fingerprint", res)
	}
}

func TestRedViaFileName(t *testing.T) {
	im := newImporter(t, 1_000_000)
	res, err := im.Save(bytes.NewReader(makeJPEG(t, 10, 10)), "strand-Rot.jpg")
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if !res.Red {
		t.Fatalf("a -Rot file name must mark the asset red")
	}
}

func TestRedAndYellowViaXMP(t *testing.T) {
	im := newImporter(t, 1_000_000)
	red, err := im.Save(bytes.NewReader(jpegWithXMPLabel(t, "Rot")), "bild.jpg")
	if err != nil {
		t.Fatalf("save red xmp: %v", err)
	}
	if !red.Red {
		t.Fatalf("XMP label Rot must mark the asset red")
	}
	yellow, err := im.Save(bytes.NewReader(jpegWithXMPLabel(t, "Gelb")), "bild2.jpg")
	if err != nil {
		t.Fatalf("save yellow xmp: %v", err)
	}
	if yellow.Red || !yellow.Yellow {
		t.Fatalf("XMP label Gelb must mark the asset yellow: %+v", yellow)
	}
}

// TestMarkerMatrix pins the full marker decision: a red name or red XMP label
// always wins, yellow only applies without red, unknown labels are ignored.
func TestMarkerMatrix(t *testing.T) {
	cases := []struct {
		name       string
		fileName   string
		label      string
		wantRed    bool
		wantYellow bool
	}{
		{name: "plain", fileName: "strand.jpg"},
		{name: "red name", fileName: "strand-Rot.jpg", wantRed: true},
		{name: "red name lowercase", fileName: "strand-rot.jpg", wantRed: true},
		{name: "yellow xmp", fileName: "strand.jpg", label: "Gelb", wantYellow: true},
		{name: "yellow xmp english", fileName: "strand.jpg", label: "Yellow", wantYellow: true},
		{name: "red xmp neutral name", fileName: "strand.jpg", label: "Rot", wantRed: true},
		{name: "red name wins over yellow xmp", fileName: "strand-Rot.jpg", label: "Gelb", wantRed: true},
		{name: "unknown label", fileName: "strand.jpg", label: "Blau"},
		{name: "unknown label with red name", fileName: "strand-Rot.jpg", label: "Blau", wantRed: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			im := newImporter(t, 1_000_000)
			res, err := im.Save(bytes.NewReader(jpegWithXMPLabel(t, tc.label)), tc.fileName)
			if err != nil {
				t.Fatalf("save: %v", err)
			}
			if res.Red != tc.wantRed || res.Yellow != tc.wantYellow {
				t.Fatalf("red/yellow = %v/%v, want %v/%v", res.Red, res.Yellow, tc.wantRed, tc.wantYellow)
			}
		})
	}

	t.Run("broken file", func(t *testing.T) {
		im := newImporter(t, 1_000_000)
		data := append([]byte{0xff, 0xd8, 0xff, 0xe0}, bytes.Repeat([]byte{0x41}, 32)...)
		if _, err := im.Save(bytes.NewReader(data), "kaputt-Rot.jpg"); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("expected ErrUnsupported, got %v", err)
		}
	})
}

func TestEXIFOrientationIsApplied(t *testing.T) {
	im := newImporter(t, 1_000_000)
	res, err := im.Save(bytes.NewReader(jpegWithOrientation(t, 6)), "gedreht.jpg")
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if res.Width != 6 || res.Height != 8 {
		t.Fatalf("orientation 6 must swap the dimensions, got %dx%d", res.Width, res.Height)
	}
}

// TestXMPMarkerVariants keeps the marker detection fail-closed for valid XMP
// representations that a raw substring search would miss.
func TestXMPMarkerVariants(t *testing.T) {
	const head = `<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF><rdf:Description xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#" `
	cases := []struct {
		name       string
		xmp        string
		wantRed    bool
		wantYellow bool
	}{
		{
			name:    "whitespace around the assignment",
			xmp:     head + `xmlns:xmp="http://ns.adobe.com/xap/1.0/" xmp:Label = "Rot"/></rdf:RDF></x:xmpmeta>`,
			wantRed: true,
		},
		{
			name:       "foreign namespace prefix",
			xmp:        head + `xmlns:photoshop="http://ns.adobe.com/photoshop/1.0/" photoshop:Label="Gelb"/></rdf:RDF></x:xmpmeta>`,
			wantYellow: true,
		},
		{
			name:    "element form",
			xmp:     head + `><xmp:Label xmlns:xmp="http://ns.adobe.com/xap/1.0/">Rot</xmp:Label></rdf:Description></rdf:RDF></x:xmpmeta>`,
			wantRed: true,
		},
		{
			name:    "red wins over yellow across several labels",
			xmp:     head + `xmlns:a="http://ns.adobe.com/xap/1.0/" a:Label="Gelb" xmlns:b="http://ns.adobe.com/photoshop/1.0/" b:Label="Rot"/></rdf:RDF></x:xmpmeta>`,
			wantRed: true,
		},
		{
			name:    "entity encoded value",
			xmp:     head + `xmlns:xmp="http://ns.adobe.com/xap/1.0/" xmp:Label="R&#111;t"/></rdf:RDF></x:xmpmeta>`,
			wantRed: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			im := newImporter(t, 1_000_000)
			res, err := im.Save(bytes.NewReader(jpegWithXMPRaw(t, tc.xmp)), "bild.jpg")
			if err != nil {
				t.Fatalf("save: %v", err)
			}
			if res.Red != tc.wantRed || res.Yellow != tc.wantYellow {
				t.Fatalf("red/yellow = %v/%v, want %v/%v", res.Red, res.Yellow, tc.wantRed, tc.wantYellow)
			}
		})
	}
}

// TestXMPMarkerAfterLargePrefix pins the end of the 4 MiB scan window: a label
// that follows a large image payload must still be found.
func TestXMPMarkerAfterLargePrefix(t *testing.T) {
	packet := []byte(`<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF><rdf:Description xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#" xmlns:xmp="http://ns.adobe.com/xap/1.0/" xmp:Label="Rot"/></rdf:RDF></x:xmpmeta>`)
	data := append(bytes.Repeat([]byte{0}, 5<<20), packet...)
	labels := xmpLabels(data)
	if len(labels) != 1 || labels[0] != "Rot" {
		t.Fatalf("labels = %v, want [Rot]", labels)
	}
}

func TestOversizedPixelsRejected(t *testing.T) {
	im := newImporter(t, 10)
	_, err := im.Save(bytes.NewReader(makeJPEG(t, 20, 20)), "gross.jpg")
	if !errors.Is(err, ErrTooManyPixels) {
		t.Fatalf("expected ErrTooManyPixels, got %v", err)
	}
	if _, err := os.Stat(PreviewPath(im.DataDir, "unused")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("no preview must exist after a rejected image")
	}
}

func TestCorruptImageRejected(t *testing.T) {
	im := newImporter(t, 1_000_000)
	data := append([]byte{0xff, 0xd8, 0xff, 0xe0}, bytes.Repeat([]byte{0x41}, 32)...)
	_, err := im.Save(bytes.NewReader(data), "kaputt.jpg")
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported, got %v", err)
	}
}

func TestTooLargeRejected(t *testing.T) {
	im := &Importer{DataDir: t.TempDir(), MaxBytes: 8, MaxPixels: 1_000_000}
	_, err := im.Save(bytes.NewReader(makeJPEG(t, 4, 4)), "gross.jpg")
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("expected ErrTooLarge, got %v", err)
	}
}

func TestExifOrientationBoundsChecked(t *testing.T) {
	if got := exifOrientation([]byte{0xff, 0xd8, 0xff, 0xe1, 0xff, 0xff}); got != 0 {
		t.Fatalf("corrupt exif must return 0, got %d", got)
	}
	if got := tiffOrientation([]byte("II*\x00\xff\xff\xff\xff")); got != 0 {
		t.Fatalf("out of range IFD must return 0, got %d", got)
	}
}

func TestCleanPreviewKeepsTheUprightSize(t *testing.T) {
	im := newImporter(t, 1_000_000)
	preview, width, height, err := im.CleanPreview(jpegWithOrientation(t, 6))
	if err != nil {
		t.Fatalf("clean preview: %v", err)
	}
	if len(preview) == 0 {
		t.Fatal("empty preview")
	}
	// The 8×6 source is turned upright by the EXIF orientation.
	if width != 6 || height != 8 {
		t.Fatalf("size = %d×%d, want 6×8", width, height)
	}
	limited := newImporter(t, 100)
	if _, _, _, err := limited.CleanPreview(makeJPEG(t, 200, 200)); !errors.Is(err, ErrTooManyPixels) {
		t.Fatalf("expected ErrTooManyPixels, got %v", err)
	}
	if _, _, _, err := im.CleanPreview([]byte("kein bild")); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported, got %v", err)
	}
}
