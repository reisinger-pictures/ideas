// Package pdf renders a published moodboard snapshot as a PDF with an
// embedded Go font. Only cleaned derivatives are drawn; no original file name
// or metadata reaches the document.
package pdf

import (
	"fmt"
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
	// Author is the approved sender shown under the title; empty hides it.
	Author string
	// Stand is the date of this snapshot; empty hides it.
	Stand    string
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
	MetaText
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
	if t := metaLine(d.Author, d.Stand); t != "" {
		out = append(out, Element{Kind: TextElement, Style: MetaText, Text: t})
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
	// The document is a frozen copy: say so rather than imply live content.
	out = append(out, Element{Kind: TextElement, Style: CaptionText, Text: snapshotNote})
	return out
}

// snapshotNote explains that the PDF does not follow later changes.
const snapshotNote = "Diese PDF ist eine Momentaufnahme der geteilten Seite. Spätere Änderungen erscheinen hier nicht."

// metaLine joins the visible sender and date; empty parts are dropped.
func metaLine(author, stand string) string {
	var parts []string
	if a := clean(author); a != "" {
		parts = append(parts, "Von "+a)
	}
	if s := clean(stand); s != "" {
		parts = append(parts, "Stand "+s)
	}
	return strings.Join(parts, " · ")
}

type textStyle struct {
	size, line float64
}

var textStyles = map[TextStyle]textStyle{
	TitleText:    {size: 20, line: 9},
	SubtitleText: {size: 11, line: 6},
	MetaText:     {size: 10, line: 5},
	SectionText:  {size: 17, line: 9},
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
	p.SetAuthor(clean(d.Author), true)
	p.SetSubject("Moodboard", true)
	p.SetKeywords("Moodboard, Fotografie, Ideen", true)
	p.SetCreator("Ideas", true)
	// German document language so screen readers pick the right voice.
	p.SetLang("de-DE")
	shortTitle := shortText(clean(d.Title), 48)
	p.AliasNbPages("{nb}")
	p.SetFooterFunc(func() {
		p.SetY(-14)
		p.SetFont("goregular", "", 8)
		label := fmt.Sprintf("%s · Seite %d von {nb}", shortTitle, p.PageNo())
		p.CellFormat(0, 10, label, "", 0, "C", false, 0, "")
	})
	p.AddPage()

	pageW, _ := p.GetPageSize()
	left, _, right, _ := p.GetMargins()
	contentW := pageW - left - right
	// Images may use the full content width; running text is inset so a line
	// stays in the 65-80 character range that reads well at 11 pt.
	textW := contentW - 2*textInset

	imageNo := 0
	for _, el := range Elements(d) {
		if el.Kind == ImageElement {
			imageNo++
			drawImage(p, el.Image, contentW, textW, imageNo)
			continue
		}
		st := textStyles[el.Style]
		p.SetFont("goregular", "", st.size)
		if el.Style == SectionText {
			p.Ln(6)
		}
		p.SetX(left + textInset)
		p.MultiCell(textW, st.line, el.Text, "", "L", false)
		switch el.Style {
		case TitleText, SubtitleText:
			p.Ln(6)
		case MetaText:
			p.Ln(8)
		case SectionText:
			p.Ln(4)
		}
	}
	return p.Output(w)
}

// textInset is the extra margin that narrows running text on each side.
const textInset = 12.0

// shortText cuts s to at most n runes with an ellipsis.
func shortText(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// drawImage places a cleaned preview so it never runs past the bottom margin:
// a picture that does not fit the rest of the page starts a new one, and one
// that is taller than a whole page is scaled down to the content height. The
// caption stays directly under its image and carries the image number.
func drawImage(p *fpdf.Fpdf, img Image, contentW, textW float64, no int) {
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
	if caption := clean(img.Caption); caption != "" {
		p.SetFont("goregular", "", textStyles[CaptionText].size)
		p.SetX(left + textInset)
		p.MultiCell(textW, textStyles[CaptionText].line,
			fmt.Sprintf("Bild %02d · %s", no, caption), "", "L", false)
	}
	p.Ln(6)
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
