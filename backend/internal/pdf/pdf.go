// Package pdf renders a published moodboard snapshot as a PDF with an
// embedded Go font. Only cleaned derivatives are drawn; no original file name
// or metadata reaches the document.
package pdf

import (
	"io"
	"os"
	"strings"

	"github.com/go-pdf/fpdf"
	"golang.org/x/image/font/gofont/goregular"
)

type Doc struct {
	Title    string
	Subtitle string
	Sections []Section
}

type Section struct {
	Title  string
	Text   string
	Images []Image
}

type Image struct {
	Path    string
	Caption string
}

// Render writes an A4 portrait PDF with automatic page breaks and UTF-8 text
// (the Go font covers German umlauts).
func Render(w io.Writer, d Doc) error {
	p := fpdf.New("P", "mm", "A4", "")
	p.SetMargins(18, 18, 18)
	p.SetAutoPageBreak(true, 18)
	p.AddUTF8FontFromBytes("goregular", "", goregular.TTF)
	p.SetFont("goregular", "", 11)
	p.SetTitle(clean(d.Title), true)
	p.SetCreator("Ideas", true)
	p.SetAuthor("", true)
	p.AddPage()

	pageW, _ := p.GetPageSize()
	left, _, right, _ := p.GetMargins()
	contentW := pageW - left - right

	p.SetFont("goregular", "", 20)
	p.MultiCell(contentW, 9, clean(d.Title), "", "L", false)
	if d.Subtitle != "" {
		p.SetFont("goregular", "", 11)
		p.MultiCell(contentW, 6, clean(d.Subtitle), "", "L", false)
	}
	p.Ln(6)

	for _, sec := range d.Sections {
		p.SetFont("goregular", "", 15)
		p.MultiCell(contentW, 8, clean(sec.Title), "", "L", false)
		if sec.Text != "" {
			p.SetFont("goregular", "", 11)
			p.MultiCell(contentW, 6, clean(sec.Text), "", "L", false)
		}
		for _, img := range sec.Images {
			if img.Path == "" {
				continue
			}
			if _, err := os.Stat(img.Path); err != nil {
				continue
			}
			p.ImageOptions(img.Path, left, 0, contentW, 0, true,
				fpdf.ImageOptions{ImageType: "JPG"}, 0, "")
			if img.Caption != "" {
				p.SetFont("goregular", "", 9)
				p.MultiCell(contentW, 5, clean(img.Caption), "", "L", false)
			}
			p.Ln(4)
		}
		p.Ln(4)
	}
	return p.Output(w)
}

// clean drops control characters and collapses whitespace runs so no raw
// metadata slips into the text layer.
func clean(s string) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			if r == '\n' || r == '\t' || r == '\r' {
				r = ' '
			} else {
				continue
			}
		}
		if r == ' ' {
			if space {
				continue
			}
			space = true
		} else {
			space = false
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}
