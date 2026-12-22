package pdf

import (
	"bytes"
	"compress/zlib"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestElementsPreserveOrderAndParagraphs(t *testing.T) {
	doc := Doc{
		Title:    "Moodboard für Flo",
		Subtitle: "Geteilte Idee",
		Sections: []Section{
			{
				Title: "Kapitel eins",
				Blocks: []Block{
					{Text: "Erster Absatz\n\nZweiter Absatz"},
					{Image: &Image{Path: "/tmp/eins.jpg", Caption: "Strandbild"}},
					{Text: "Dritter Absatz"},
				},
			},
			{
				Title: "Kapitel zwei",
				Blocks: []Block{
					{Image: &Image{Path: "/tmp/zwei.jpg"}},
					{Text: "Noch ein Absatz"},
				},
			},
		},
	}

	got := Elements(doc)
	want := []struct {
		kind  ElementKind
		style TextStyle
		text  string
	}{
		{TextElement, TitleText, "Moodboard für Flo"},
		{TextElement, SubtitleText, "Geteilte Idee"},
		{TextElement, SectionText, "Kapitel eins"},
		{TextElement, BodyText, "Erster Absatz\nZweiter Absatz"},
		{ImageElement, 0, ""},
		{TextElement, BodyText, "Dritter Absatz"},
		{TextElement, SectionText, "Kapitel zwei"},
		{ImageElement, 0, ""},
		{TextElement, BodyText, "Noch ein Absatz"},
		{TextElement, CaptionText, snapshotNote},
	}
	if len(got) != len(want) {
		t.Fatalf("elements = %d, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		if got[i].Kind != w.kind || got[i].Style != w.style || got[i].Text != w.text {
			t.Fatalf("element %d = %+v, want kind %d style %d text %q", i, got[i], w.kind, w.style, w.text)
		}
	}
	if got[4].Image.Caption != "Strandbild" || got[4].Image.Path != "/tmp/eins.jpg" {
		t.Fatalf("image element lost its data: %+v", got[4])
	}
}

func TestCleanKeepsParagraphs(t *testing.T) {
	in := "  Erster\tAbsatz \r\n\r\n\r\n Zweiter Absatz\n"
	want := "Erster Absatz\nZweiter Absatz"
	if got := cleanParagraphs(in); got != want {
		t.Fatalf("cleanParagraphs(%q) = %q, want %q", in, got, want)
	}
}

func TestCleanText(t *testing.T) {
	in := "a\x00b\t\tc\n\nd  "
	if got := clean(in); got != "ab c d" {
		t.Fatalf("clean(%q) = %q", in, got)
	}
}

func TestFitImage(t *testing.T) {
	cases := []struct {
		name                 string
		contentW, imgW, imgH float64
		remaining, maxHeight float64
		wantW, wantH         float64
		wantPage             bool
	}{
		{"wide image fits", 174, 1000, 500, 200, 261, 174, 87, false},
		{"wide image needs a page", 174, 1000, 500, 50, 261, 174, 87, true},
		{"tall image is capped to the page", 174, 100, 1000, 50, 261, 26.1, 261, true},
		{"tall image on an empty page", 174, 100, 1000, 261, 261, 26.1, 261, false},
		{"broken aspect is ignored", 174, 0, 100, 200, 261, 0, 0, false},
	}
	for _, c := range cases {
		w, h, newPage := fitImage(c.contentW, c.imgW, c.imgH, c.remaining, c.maxHeight)
		if !almostEqual(w, c.wantW) || !almostEqual(h, c.wantH) || newPage != c.wantPage {
			t.Errorf("%s: got w=%v h=%v page=%v, want w=%v h=%v page=%v",
				c.name, w, h, newPage, c.wantW, c.wantH, c.wantPage)
		}
		if h > c.maxHeight+0.001 {
			t.Errorf("%s: height %v exceeds the content height %v", c.name, h, c.maxHeight)
		}
	}
}

func almostEqual(a, b float64) bool {
	d := a - b
	return d < 0.0001 && d > -0.0001
}

func TestRenderUmlautsAndPageBreaks(t *testing.T) {
	long := strings.Repeat("Größe und Übersicht über die Bäume. ", 200)
	doc := Doc{
		Title:    "Moodboard für Flo",
		Subtitle: "Geteilte Idee",
		Sections: []Section{
			{Title: "Kapitel eins", Blocks: []Block{{Text: "Über die Brücke – schön."}}},
			{Title: "Kapitel zwei", Blocks: []Block{{Text: long}}},
		},
	}
	out := render(t, doc)
	if !bytes.HasPrefix(out, []byte("%PDF-")) {
		t.Fatalf("output is not a PDF")
	}
	if pages := pageCount(t, out); pages < 2 {
		t.Fatalf("a long chapter must span pages, got %d", pages)
	}
	if !bytes.Contains(out, []byte("/FontFile2")) || !bytes.Contains(out, []byte("/Encoding /Identity-H")) {
		t.Fatalf("the font is not embedded as a subset")
	}
	text := contentText(out)
	for _, r := range []string{"Ü", "ü", "ä", "ö", "ß"} {
		if !strings.ContainsRune(text, []rune(r)[0]) {
			t.Errorf("umlaut %q is missing from the text layer", r)
		}
	}
}

func TestLongChapterWithManyImagesPaginates(t *testing.T) {
	dir := t.TempDir()
	doc := Doc{Title: "Langes Kapitel", Sections: []Section{{Title: "Bilder"}}}
	for i := 0; i < 8; i++ {
		doc.Sections[0].Blocks = append(doc.Sections[0].Blocks,
			Block{Text: strings.Repeat("Ein Absatz zwischen den Bildern. ", 40)},
			Block{Image: &Image{Path: writeJPEG(t, dir, i, 200, 1600), Caption: "Hochkant"}})
	}
	out := render(t, doc)
	if pages := pageCount(t, out); pages < 3 {
		t.Fatalf("many tall images must span pages, got %d", pages)
	}
	if got, want := imageCount(out), 8; got != want {
		t.Fatalf("embedded images = %d, want %d", got, want)
	}
	// Every placed image must stay inside the content area of its page: with
	// a fixed A4 page the bottom edge is the margin, not the page end.
	const mmPt = 72.0 / 25.4
	boxes := imageBoxes(out)
	if len(boxes) != 8 {
		t.Fatalf("placed images = %d, want 8", len(boxes))
	}
	for i, b := range boxes {
		if b[1] < 18*mmPt-0.5 || b[1]+b[3] > (297-18)*mmPt+0.5 {
			t.Errorf("image %d is outside the content area: x=%v y=%v w=%v h=%v", i, b[0], b[1], b[2], b[3])
		}
		if b[0] < 18*mmPt-0.5 || b[0]+b[2] > (210-18)*mmPt+0.5 {
			t.Errorf("image %d is outside the content width: x=%v w=%v", i, b[0], b[2])
		}
	}
}

var imageBoxPattern = regexp.MustCompile(`q ([\d.]+) 0 0 ([\d.]+) ([\d.]+) ([\d.]+) cm /I\S+ Do Q`)

// imageBoxes returns x, y, width and height (in points) of every placed image.
func imageBoxes(data []byte) [][4]float64 {
	var out [][4]float64
	for _, s := range streams(data) {
		for _, m := range imageBoxPattern.FindAllSubmatch(s, -1) {
			var box [4]float64
			for i := 0; i < 4; i++ {
				box[i], _ = strconv.ParseFloat(string(m[i+1]), 64)
			}
			out = append(out, box)
		}
	}
	return out
}

func TestMissingImageIsSkipped(t *testing.T) {
	doc := Doc{Title: "T", Sections: []Section{{Title: "S", Blocks: []Block{{Image: &Image{Path: "/does/not/exist.jpg"}}}}}}
	if out := render(t, doc); !bytes.HasPrefix(out, []byte("%PDF-")) {
		t.Fatalf("a missing image must be skipped")
	}
}

func render(t *testing.T, d Doc) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := Render(&buf, d); err != nil {
		t.Fatalf("render: %v", err)
	}
	return buf.Bytes()
}

func writeJPEG(t *testing.T, dir string, i, w, h int) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x + i), G: uint8(y), B: uint8(i * 20), A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	path := filepath.Join(dir, "img"+strconv.Itoa(i)+".jpg")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write jpeg: %v", err)
	}
	return path
}

var countPattern = regexp.MustCompile(`(?s)/Type /Pages.*?/Count (\d+)`)

func pageCount(t *testing.T, data []byte) int {
	t.Helper()
	m := countPattern.FindSubmatch(data)
	if m == nil {
		t.Fatalf("no page count in the PDF")
	}
	n, err := strconv.Atoi(string(m[1]))
	if err != nil {
		t.Fatalf("page count: %v", err)
	}
	return n
}

func imageCount(data []byte) int {
	return bytes.Count(data, []byte("/Subtype /Image"))
}

// contentText returns the text shown on the pages. fpdf writes UTF-8 fonts as
// UTF-16BE strings in the (zlib compressed) page streams, so decoding those
// streams is enough to see the actual text layer.
func contentText(data []byte) string {
	var b strings.Builder
	for _, s := range streams(data) {
		if !bytes.Contains(s, []byte("Tj")) {
			continue // not a page content stream
		}
		for i := 0; i+1 < len(s); i++ {
			if s[i] > 0 {
				continue
			}
			if r := rune(s[i+1]); r >= 0x20 {
				b.WriteRune(r)
				i++
			}
		}
	}
	return b.String()
}

func streams(data []byte) [][]byte {
	var out [][]byte
	for {
		i := bytes.Index(data, []byte("stream\n"))
		if i < 0 {
			return out
		}
		data = data[i+len("stream\n"):]
		j := bytes.Index(data, []byte("endstream"))
		if j < 0 {
			return out
		}
		raw := bytes.TrimSuffix(data[:j], []byte("\n"))
		if r, err := zlib.NewReader(bytes.NewReader(raw)); err == nil {
			if plain, err := io.ReadAll(r); err == nil {
				out = append(out, plain)
			}
			r.Close()
		} else {
			out = append(out, raw)
		}
		data = data[j+len("endstream"):]
	}
}

func TestElementsCarryStand(t *testing.T) {
	got := Elements(Doc{Title: "Titel", Stand: "2026-12-20"})
	var meta string
	for _, el := range got {
		if el.Style == MetaText {
			meta = el.Text
		}
	}
	if meta != "Stand 2026-12-20" {
		t.Fatalf("meta = %q", meta)
	}

	// Without a date the line disappears; the snapshot note stays.
	bare := Elements(Doc{Title: "Titel"})
	if len(bare) != 2 || bare[1].Text != snapshotNote {
		t.Fatalf("bare elements = %+v", bare)
	}
}

func TestElementsCarryIntroAndOutro(t *testing.T) {
	got := Elements(Doc{
		Title: "Titel",
		Intro: "Willkommen\nzum Moodboard",
		Outro: "Danke fürs Schauen",
		Sections: []Section{{
			Title:  "Kapitel",
			Blocks: []Block{{Text: "Inhalt"}},
		}},
	})
	var styles []TextStyle
	var texts []string
	for _, el := range got {
		if el.Kind == TextElement {
			styles = append(styles, el.Style)
			texts = append(texts, el.Text)
		}
	}
	want := []TextStyle{TitleText, IntroText, SectionText, BodyText, OutroText, CaptionText}
	if len(styles) != len(want) {
		t.Fatalf("styles = %v, want %v", styles, want)
	}
	for i := range want {
		if styles[i] != want[i] {
			t.Fatalf("style %d = %d, want %d", i, styles[i], want[i])
		}
	}
	if texts[1] != "Willkommen\nzum Moodboard" || texts[4] != "Danke fürs Schauen" {
		t.Fatalf("intro/outro text = %q / %q", texts[1], texts[4])
	}
}

func TestShoppingListRendersItemsAndTotal(t *testing.T) {
	list := ShoppingList{
		IdeaTitle: "Shooting am Strand",
		Stand:     "2026-12-21",
		Items: []ShoppingItem{
			{Title: "Sonnenblumen", Note: "Zwei Sträuße", Quantity: 2, PriceCents: 1250},
			{Title: "Film", Quantity: 1, PriceCents: 899},
			{Title: "Kabelbinder", Quantity: 3, PriceCents: 0},
		},
	}
	var buf bytes.Buffer
	if err := RenderShoppingList(&buf, list); err != nil {
		t.Fatalf("render shopping list: %v", err)
	}
	out := buf.Bytes()
	if !bytes.HasPrefix(out, []byte("%PDF-")) {
		t.Fatalf("output is not a PDF")
	}
	text := contentText(out)
	for _, want := range []string{
		"Einkaufsliste", "Shooting am Strand", "Stand 2026-12-21",
		"2 × Sonnenblumen", "Zwei Sträuße", "12,50", "Gesamt", "33,99",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("shopping list text is missing %q", want)
		}
	}
	if got, want := ShoppingTotal(list.Items), int64(3399); got != want {
		t.Fatalf("total = %d, want %d", got, want)
	}
	if got, want := PriceLabel(1250), "12,50 €"; got != want {
		t.Fatalf("price label = %q, want %q", got, want)
	}
}

func TestTemplateColumns(t *testing.T) {
	cases := map[string]int{"": 1, "hero": 1, "pairs": 2, "quiet": 3, "mosaic": 4, "custom": 1}
	for template, want := range cases {
		if got := templateColumns(template); got != want {
			t.Errorf("templateColumns(%q) = %d, want %d", template, got, want)
		}
	}
}

func TestPairsTemplateDrawsImagesSideBySide(t *testing.T) {
	dir := t.TempDir()
	doc := Doc{
		Title:    "Paare",
		Template: "pairs",
		Sections: []Section{{Title: "Bilder", Blocks: []Block{
			{Image: &Image{Path: writeJPEG(t, dir, 0, 800, 600), Caption: "Eins"}},
			{Image: &Image{Path: writeJPEG(t, dir, 1, 800, 600), Caption: "Zwei"}},
		}}},
	}
	boxes := imageBoxes(render(t, doc))
	if len(boxes) != 2 {
		t.Fatalf("placed images = %d, want 2", len(boxes))
	}
	// imageBoxes returns [width, height, x, y] in points.
	if boxes[0][2] >= boxes[1][2] {
		t.Fatalf("images are not side by side: %v %v", boxes[0], boxes[1])
	}
	if boxes[0][3] != boxes[1][3] {
		t.Fatalf("images of one pair start at different heights: %v %v", boxes[0], boxes[1])
	}
	// Two columns never use the full content width of one hero image.
	const mmPt = 72.0 / 25.4
	if boxes[0][0] >= 174*mmPt {
		t.Fatalf("pair image is not narrower: width %v", boxes[0][0])
	}
}

// validPDF checks the structural minimum of a PDF: version header, catalog and
// page tree, cross-reference table, trailer and the closing marker.
func validPDF(t *testing.T, data []byte) {
	t.Helper()
	if !bytes.HasPrefix(data, []byte("%PDF-1.")) {
		t.Fatalf("missing PDF header: %q", data[:min(len(data), 8)])
	}
	for _, want := range []string{"/Type /Catalog", "/Type /Pages", "xref", "trailer", "startxref"} {
		if !bytes.Contains(data, []byte(want)) {
			t.Fatalf("PDF misses %q", want)
		}
	}
	if !bytes.HasSuffix(bytes.TrimSpace(data), []byte("%%EOF")) {
		t.Fatalf("PDF does not end with its EOF marker")
	}
}

var mediaBoxPattern = regexp.MustCompile(`/MediaBox \[0 0 ([\d.]+) ([\d.]+)\]`)

// mediaBox returns the page size in points of the first page.
func mediaBox(t *testing.T, data []byte) (w, h float64) {
	t.Helper()
	m := mediaBoxPattern.FindSubmatch(data)
	if m == nil {
		t.Fatalf("no MediaBox in the PDF")
	}
	w, _ = strconv.ParseFloat(string(m[1]), 64)
	h, _ = strconv.ParseFloat(string(m[2]), 64)
	return w, h
}

func TestRenderPrintFormatsProduceValidPDF(t *testing.T) {
	cases := []struct {
		name      string
		format    string
		landscape bool
		w, h      float64
	}{
		{"default is a4 portrait", "", false, 595.28, 841.89},
		{"a4 portrait", "a4", false, 595.28, 841.89},
		{"a5 portrait", "a5", false, 420.94, 595.28},
		{"a5 landscape", "a5", true, 595.28, 420.94},
		{"letter portrait", "letter", false, 612, 792},
		{"letter landscape", "letter", true, 792, 612},
		{"unknown format keeps a4", "b7", false, 595.28, 841.89},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out := render(t, Doc{
				Title:     "Druck",
				Format:    c.format,
				Landscape: c.landscape,
				Sections:  []Section{{Title: "Kapitel", Blocks: []Block{{Text: "Inhalt"}}}},
			})
			validPDF(t, out)
			w, h := mediaBox(t, out)
			if !almostEqual(w, c.w) || !almostEqual(h, c.h) {
				t.Fatalf("page = %vx%v, want %vx%v", w, h, c.w, c.h)
			}
		})
	}
}

func TestBrandingAddsElementsAndAccent(t *testing.T) {
	doc := Doc{
		Title:    "Titel",
		Branding: Branding{Name: "Studio Nord", Tagline: "Fotografie mit Weitblick", Accent: "#AABBCC"},
	}
	got := Elements(doc)
	if len(got) < 4 {
		t.Fatalf("branded elements = %+v", got)
	}
	if got[0].Style != BrandText || got[0].Text != "Studio Nord" {
		t.Fatalf("first element = %+v", got[0])
	}
	if got[1].Style != TitleText || got[2].Style != TaglineText || got[2].Text != "Fotografie mit Weitblick" {
		t.Fatalf("branding order = %+v", got[:3])
	}

	out := render(t, doc)
	validPDF(t, out)
	text := contentText(out)
	if !strings.Contains(text, "Studio Nord") || !strings.Contains(text, "Fotografie mit Weitblick") {
		t.Fatalf("branding text is missing from the PDF")
	}

	// The neutral document has no brand element at all.
	for _, el := range Elements(Doc{Title: "Titel"}) {
		if el.Style == BrandText || el.Style == TaglineText {
			t.Fatalf("unbranded document gained %+v", el)
		}
	}
}

func TestAccentRGB(t *testing.T) {
	if r, g, b, ok := accentRGB("#AABBCC"); !ok || r != 0xAA || g != 0xBB || b != 0xCC {
		t.Fatalf("accent = %d,%d,%d,%v", r, g, b, ok)
	}
	for _, bad := range []string{"", "AABBCC", "#AABB", "#AABBCCDD", "#GGGGGG", "red"} {
		if _, _, _, ok := accentRGB(bad); ok {
			t.Errorf("accentRGB(%q) accepted an invalid colour", bad)
		}
	}
}

func TestMosaicTemplateDrawsFourAcross(t *testing.T) {
	dir := t.TempDir()
	var blocks []Block
	for i := 0; i < 4; i++ {
		blocks = append(blocks, Block{Image: &Image{Path: writeJPEG(t, dir, i, 800, 600)}})
	}
	doc := Doc{Title: "Mosaik", Template: "mosaic", Sections: []Section{{Title: "Bilder", Blocks: blocks}}}
	boxes := imageBoxes(render(t, doc))
	if len(boxes) != 4 {
		t.Fatalf("placed images = %d, want 4", len(boxes))
	}
	for i := 1; i < len(boxes); i++ {
		if boxes[i][2] <= boxes[i-1][2] {
			t.Fatalf("mosaic images are not side by side: %v %v", boxes[i-1], boxes[i])
		}
		if boxes[i][3] != boxes[0][3] {
			t.Fatalf("mosaic images start at different heights: %v %v", boxes[0], boxes[i])
		}
	}
}
