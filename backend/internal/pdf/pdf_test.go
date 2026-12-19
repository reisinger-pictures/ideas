package pdf

import (
	"bytes"
	"strings"
	"testing"
)

func TestRenderUmlautsAndPageBreaks(t *testing.T) {
	long := strings.Repeat("Größe und Übersicht über die Bäume. ", 200)
	doc := Doc{
		Title:    "Moodboard für Flo",
		Subtitle: "Geteilte Idee",
		Sections: []Section{
			{Title: "Kapitel eins", Text: "Über die Brücke – schön."},
			{Title: "Kapitel zwei", Text: long},
		},
	}
	var buf bytes.Buffer
	if err := Render(&buf, doc); err != nil {
		t.Fatalf("render: %v", err)
	}
	if !bytes.HasPrefix(buf.Bytes(), []byte("%PDF-")) {
		t.Fatalf("output is not a PDF")
	}
	if buf.Len() < 1000 {
		t.Fatalf("PDF is suspiciously small: %d bytes", buf.Len())
	}
}

func TestCleanText(t *testing.T) {
	in := "a\x00b\t\tc\n\nd  "
	if got := clean(in); got != "ab c d" {
		t.Fatalf("clean(%q) = %q", in, got)
	}
}

func TestMissingImageIsSkipped(t *testing.T) {
	var buf bytes.Buffer
	err := Render(&buf, Doc{Title: "T", Sections: []Section{{Title: "S", Images: []Image{{Path: "/does/not/exist.jpg"}}}}})
	if err != nil {
		t.Fatalf("a missing image must be skipped, got %v", err)
	}
}
