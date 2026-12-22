// Package pdf renders a published moodboard snapshot as a PDF with an
// embedded Go font. Only cleaned derivatives are drawn; no original file name
// or metadata reaches the document.
package pdf

import (
	"encoding/hex"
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
	// Template is the board template that decides how many images share a row.
	// Unknown or empty values fall back to one image per row.
	Template string
	// Format is the paper size: "a4" (default), "a5" or "letter".
	Format string
	// Landscape rotates the page; the layout follows the available space.
	Landscape bool
	// Branding is the organisation's mark; the zero value keeps the neutral
	// document unchanged.
	Branding Branding
	// Stand is the date of this snapshot; empty hides it.
	Stand string
	// Intro and Outro are the owner's personal words; empty hides them.
	Intro    string
	Outro    string
	Sections []Section
}

// Branding is the optional organisation mark of a document. Accent is a
// "#RRGGBB" colour; an invalid value is ignored.
type Branding struct {
	Name    string
	Tagline string
	Accent  string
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
	IntroText
	BodyText
	OutroText
	CaptionText
	BrandText
	TaglineText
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
// the organisation brand, the title, the subtitle with its tagline, the intro
// note and then, per section, the section title followed by its text and image
// blocks in exactly the approved order. The outro note and the snapshot note
// close the document.
func Elements(d Doc) []Element {
	var out []Element
	if t := clean(d.Branding.Name); t != "" {
		out = append(out, Element{Kind: TextElement, Style: BrandText, Text: t})
	}
	if t := clean(d.Title); t != "" {
		out = append(out, Element{Kind: TextElement, Style: TitleText, Text: t})
	}
	if t := clean(d.Subtitle); t != "" {
		out = append(out, Element{Kind: TextElement, Style: SubtitleText, Text: t})
	}
	if t := clean(d.Branding.Tagline); t != "" {
		out = append(out, Element{Kind: TextElement, Style: TaglineText, Text: t})
	}
	if t := metaLine(d.Stand); t != "" {
		out = append(out, Element{Kind: TextElement, Style: MetaText, Text: t})
	}
	if t := cleanParagraphs(d.Intro); t != "" {
		out = append(out, Element{Kind: TextElement, Style: IntroText, Text: t})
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
	if t := cleanParagraphs(d.Outro); t != "" {
		out = append(out, Element{Kind: TextElement, Style: OutroText, Text: t})
	}
	// The document is a frozen copy: say so rather than imply live content.
	out = append(out, Element{Kind: TextElement, Style: CaptionText, Text: snapshotNote})
	return out
}

// snapshotNote explains that the PDF does not follow later changes.
const snapshotNote = "Diese PDF ist eine Momentaufnahme der geteilten Seite. Spätere Änderungen erscheinen hier nicht."

// metaLine shows the date of the snapshot; empty hides the line.
func metaLine(stand string) string {
	if s := clean(stand); s != "" {
		return "Stand " + s
	}
	return ""
}

type textStyle struct {
	size, line float64
}

var textStyles = map[TextStyle]textStyle{
	TitleText:    {size: 20, line: 9},
	SubtitleText: {size: 11, line: 6},
	MetaText:     {size: 10, line: 5},
	SectionText:  {size: 17, line: 9},
	IntroText:    {size: 11, line: 6},
	BodyText:     {size: 11, line: 6},
	OutroText:    {size: 11, line: 6},
	CaptionText:  {size: 9, line: 5},
	BrandText:    {size: 10, line: 5},
	TaglineText:  {size: 10, line: 5},
}

// Render writes a PDF with automatic page breaks and UTF-8 text (the Go font
// covers German umlauts). The default is A4 portrait; Format and Landscape
// select additional print variants.
func Render(w io.Writer, d Doc) error {
	orientation := "P"
	if d.Landscape {
		orientation = "L"
	}
	p := fpdf.New(orientation, "mm", pageSize(d.Format), "")
	p.SetMargins(18, 18, 18)
	p.SetAutoPageBreak(true, 18)
	p.AddUTF8FontFromBytes("goregular", "", goregular.TTF)
	p.SetFont("goregular", "", 11)
	p.SetTitle(clean(d.Title), true)
	p.SetSubject("Moodboard", true)
	p.SetKeywords("Moodboard, Fotografie, Ideen", true)
	p.SetCreator("Ideas", true)
	// German document language so screen readers pick the right voice.
	p.SetLang("de-DE")
	shortTitle := shortText(clean(d.Title), 48)
	brand := shortText(clean(d.Branding.Name), 32)
	p.AliasNbPages("{nb}")
	p.SetFooterFunc(func() {
		p.SetY(-14)
		p.SetFont("goregular", "", 8)
		label := fmt.Sprintf("%s · Seite %d von {nb}", shortTitle, p.PageNo())
		if brand != "" {
			label = fmt.Sprintf("%s · %s · Seite %d von {nb}", brand, shortTitle, p.PageNo())
		}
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
	elements := Elements(d)
	columns := templateColumns(d.Template)
	for i := 0; i < len(elements); {
		el := elements[i]
		if el.Kind == ImageElement {
			// Consecutive images share a row, as many as the template allows.
			row := []Image{el.Image}
			for len(row) < columns && i+len(row) < len(elements) && elements[i+len(row)].Kind == ImageElement {
				row = append(row, elements[i+len(row)].Image)
			}
			imageNo = drawImageRow(p, row, contentW, imageNo)
			i += len(row)
			continue
		}
		st := textStyles[el.Style]
		p.SetFont("goregular", "", st.size)
		if el.Style == SectionText || el.Style == OutroText {
			p.Ln(6)
		}
		p.SetX(left + textInset)
		p.MultiCell(textW, st.line, el.Text, "", "L", false)
		switch el.Style {
		case BrandText:
			p.Ln(2)
		case TitleText:
			accentRule(p, d.Branding.Accent, left+textInset, textW)
			p.Ln(6)
		case SubtitleText:
			p.Ln(6)
		case TaglineText:
			p.Ln(4)
		case MetaText:
			p.Ln(8)
		case SectionText:
			p.Ln(4)
		case OutroText:
			p.Ln(4)
		}
		i++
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

// templateColumns maps a board template to the number of images that share a
// row. Unknown templates keep the single large picture of the hero layout.
func templateColumns(template string) int {
	switch template {
	case "pairs":
		return 2
	case "quiet":
		return 3
	case "mosaic":
		return 4
	default:
		return 1
	}
}

// pageSize maps a print format to the fpdf paper name. Unknown values keep the
// historical A4 default, so an old caller never changes its output.
func pageSize(format string) string {
	switch format {
	case "a5":
		return "A5"
	case "letter":
		return "Letter"
	default:
		return "A4"
	}
}

// accentRule draws the organisation colour under the title. An empty or
// invalid colour draws nothing, so neutral documents stay unchanged.
func accentRule(p *fpdf.Fpdf, accent string, x, width float64) {
	r, g, b, ok := accentRGB(accent)
	if !ok {
		return
	}
	p.SetDrawColor(r, g, b)
	p.SetLineWidth(0.8)
	y := p.GetY() + 1
	p.Line(x, y, x+width, y)
	p.SetDrawColor(0, 0, 0)
}

// accentRGB parses "#RRGGBB". Anything else is not a colour we trust in a
// document.
func accentRGB(accent string) (r, g, b int, ok bool) {
	if len(accent) != 7 || accent[0] != '#' {
		return 0, 0, 0, false
	}
	value, err := hex.DecodeString(accent[1:])
	if err != nil {
		return 0, 0, 0, false
	}
	return int(value[0]), int(value[1]), int(value[2]), true
}

// imageGap separates images of one row in millimetres.
const imageGap = 6.0

// drawImageRow places one template row of images side by side, each with its
// caption underneath, and returns the next image number. A row that does not
// fit the rest of the page starts a new one; an image taller than a page is
// scaled down to the content height.
func drawImageRow(p *fpdf.Fpdf, imgs []Image, contentW float64, no int) int {
	if len(imgs) == 0 {
		return no
	}
	colW := (contentW - imageGap*float64(len(imgs)-1)) / float64(len(imgs))
	_, pageH := p.GetPageSize()
	left, top, _, bottom := p.GetMargins()
	maxH := pageH - top - bottom
	remaining := pageH - bottom - p.GetY()

	type placed struct {
		img    Image
		format string
		w, h   float64
		ok     bool
	}
	row := make([]placed, len(imgs))
	rowH := 0.0
	for i, img := range imgs {
		cfg, format, err := imageConfig(img.Path)
		if err != nil {
			continue
		}
		w, h, _ := fitImage(colW, float64(cfg.Width), float64(cfg.Height), maxH, maxH)
		if w <= 0 || h <= 0 {
			continue
		}
		row[i] = placed{img: img, format: format, w: w, h: h, ok: true}
		if h > rowH {
			rowH = h
		}
	}
	if rowH <= 0 {
		return no + len(imgs)
	}
	if rowH > remaining {
		p.AddPage()
	}
	startY := p.GetY()
	for i, pl := range row {
		if !pl.ok {
			continue
		}
		x := left + float64(i)*(colW+imageGap)
		p.ImageOptions(pl.img.Path, x, startY, pl.w, pl.h, false,
			fpdf.ImageOptions{ImageType: pl.format}, 0, "")
	}
	captionY := startY + rowH + 2
	hasCaption := false
	maxEnd := captionY
	p.SetFont("goregular", "", textStyles[CaptionText].size)
	for i, pl := range row {
		if !pl.ok {
			continue
		}
		caption := clean(pl.img.Caption)
		if caption == "" {
			continue
		}
		hasCaption = true
		p.SetXY(left+float64(i)*(colW+imageGap), captionY)
		p.MultiCell(colW, textStyles[CaptionText].line,
			fmt.Sprintf("Bild %02d · %s", no+i, caption), "", "L", false)
		if end := p.GetY(); end > maxEnd {
			maxEnd = end
		}
	}
	if hasCaption {
		p.SetY(maxEnd + 6)
	} else {
		p.SetY(startY + rowH + 6)
	}
	return no + len(imgs)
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
