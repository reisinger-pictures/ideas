// Package pdf renders a published moodboard snapshot as a PDF with an
// embedded Go font. Only cleaned derivatives are drawn; no original file name
// or metadata reaches the document.
package pdf

import (
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"strings"

	"github.com/go-pdf/fpdf"
	"golang.org/x/image/font/gofont/goregular"
)

// Doc is the layout input of one publication.
type Doc struct {
	Title    string
	Subtitle string
	Sections []Section
}

// Section is one chapter of the approved snapshot.
type Section struct {
	Title  string
	Blocks []Block
}

// Block is one snapshot block. Image is nil for a text block, otherwise it
// carries the cleaned preview to draw and the approved caption.
type Block struct {
	Text  string
	Image *Image
}

type Image struct {
	Path    string
	Caption string
}

// ElementKind is what a rendered element draws.
type ElementKind int

const (
	TextElement ElementKind = iota
	ImageElement
)

// TextStyle selects font size and line height for a text element.
type TextStyle int

const (
	TitleText TextStyle = iota
	SubtitleText
	SectionText
	BodyText
	CaptionText
)

// Element is one draw step in document order. Text is already cleaned and
// keeps paragraph breaks as newlines.
type Element struct {
	Kind  ElementKind
	Style TextStyle
	Text  string
	Image Image
}

// Elements flattens a document into the ordered elements the renderer draws:
// the title, the subtitle and then, per section, the section title followed by
// its text and image blocks in exactly the approved order.
func Elements(d Doc) []Element {
	var out []Element
	if t := clean(d.Title); t != "" {
		out = append(out, Element{Kind: TextElement, Style: TitleText, Text: t})
	}
	if t := clean(d.Subtitle); t != "" {
		out = append(out, Element{Kind: TextElement, Style: SubtitleText, Text: t})
	}
	for _, sec := range d.Sections {
		if t := clean(sec.Title); t != "" {
			out = append(out, Element{Kind: TextElement, Style: SectionText, Text: t})
		}
		for _, b := range sec.Blocks {
			if b.Image != nil {
				if b.Image.Path == "" {
					continue
				}
				out = append(out, Element{Kind: ImageElement, Image: *b.Image})
				continue
			}
			if t := cleanParagraphs(b.Text); t != "" {
				out = append(out, Element{Kind: TextElement, Style: BodyText, Text: t})
			}
		}
	}
	return out
}

type textStyle struct {
	size, line float64
}

var textStyles = map[TextStyle]textStyle{
	TitleText:    {size: 20, line: 9},
	SubtitleText: {size: 11, line: 6},
	SectionText:  {size: 15, line: 8},
	BodyText:     {size: 11, line: 6},
	CaptionText:  {size: 9, line: 5},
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

	for _, el := range Elements(d) {
		if el.Kind == ImageElement {
			drawImage(p, el.Image, contentW)
			continue
		}
		st := textStyles[el.Style]
		p.SetFont("goregular", "", st.size)
		p.MultiCell(contentW, st.line, el.Text, "", "L", false)
		switch el.Style {
		case TitleText, SubtitleText:
			p.Ln(6)
		case SectionText:
			p.Ln(2)
		}
	}
	return p.Output(w)
}

// drawImage places a cleaned preview so it never runs past the bottom margin:
// a picture that does not fit the rest of the page starts a new one, and one
// that is taller than a whole page is scaled down to the content height.
func drawImage(p *fpdf.Fpdf, img Image, contentW float64) {
	if img.Path == "" {
		return
	}
	cfg, format, err := imageConfig(img.Path)
	if err != nil {
		return
	}
	_, pageH := p.GetPageSize()
	left, top, _, bottom := p.GetMargins()
	maxH := pageH - top - bottom
	remaining := pageH - bottom - p.GetY()
	w, h, newPage := fitImage(contentW, float64(cfg.Width), float64(cfg.Height), remaining, maxH)
	if w <= 0 || h <= 0 {
		return
	}
	if newPage {
		p.AddPage()
	}
	p.ImageOptions(img.Path, left, p.GetY(), w, h, false,
		fpdf.ImageOptions{ImageType: format}, 0, "")
	p.SetY(p.GetY() + h)
	if img.Caption != "" {
		p.SetFont("goregular", "", textStyles[CaptionText].size)
		p.MultiCell(contentW, textStyles[CaptionText].line, clean(img.Caption), "", "L", false)
	}
	p.Ln(4)
}

// fitImage returns the drawn size of an image at contentW and whether it must
// start on a fresh page. The height never exceeds maxHeight (the full content
// height), so a tall image cannot overflow a page.
func fitImage(contentW, imgW, imgH, remaining, maxHeight float64) (w, h float64, newPage bool) {
	if contentW <= 0 || imgW <= 0 || imgH <= 0 || maxHeight <= 0 {
		return 0, 0, false
	}
	w = contentW
	h = contentW * imgH / imgW
	if h > maxHeight {
		h = maxHeight
		w = maxHeight * imgW / imgH
	}
	newPage = h > remaining
	return w, h, newPage
}

func imageConfig(path string) (image.Config, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return image.Config{}, "", err
	}
	defer f.Close()
	cfg, format, err := image.DecodeConfig(f)
	if format == "jpeg" {
		format = "jpg"
	}
	return cfg, format, err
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

// cleanParagraphs cleans every line but keeps paragraph breaks: the approved
// snapshot separates paragraphs with newlines and the PDF must not merge them
// into one run of text.
func cleanParagraphs(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if line = clean(line); line != "" {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}
