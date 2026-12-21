package pdf

import (
	"fmt"
	"io"

	"github.com/go-pdf/fpdf"
	"golang.org/x/image/font/gofont/goregular"
)

// ShoppingItem is one line of the printable shopping list. PriceCents is the
// unit price; the line total is quantity times price.
type ShoppingItem struct {
	Title      string
	Note       string
	Quantity   int
	PriceCents int64
}

// ShoppingList is the printable form of one idea's shopping list. It is built
// only for the owner: a shared stand never carries costs, so it never renders
// this document.
type ShoppingList struct {
	IdeaTitle string
	Stand     string
	Items     []ShoppingItem
}

// PriceLabel formats cents as German euros: 1250 becomes "12,50 €".
func PriceLabel(cents int64) string {
	sign := ""
	if cents < 0 {
		sign = "-"
		cents = -cents
	}
	return fmt.Sprintf("%s%d,%02d €", sign, cents/100, cents%100)
}

// ShoppingTotal sums quantity times unit price over all lines.
func ShoppingTotal(items []ShoppingItem) int64 {
	var total int64
	for _, item := range items {
		quantity := item.Quantity
		if quantity <= 0 {
			quantity = 1
		}
		total += int64(quantity) * item.PriceCents
	}
	return total
}

// RenderShoppingList writes an A4 portrait shopping list with the embedded Go
// font, a line per entry and the total at the end. Long titles and notes wrap
// instead of running off the page.
func RenderShoppingList(w io.Writer, list ShoppingList) error {
	p := fpdf.New("P", "mm", "A4", "")
	p.SetMargins(18, 18, 18)
	p.SetAutoPageBreak(true, 18)
	p.AddUTF8FontFromBytes("goregular", "", goregular.TTF)
	p.SetFont("goregular", "", 11)
	title := "Einkaufsliste"
	if idea := clean(list.IdeaTitle); idea != "" {
		title += " · " + idea
	}
	p.SetTitle(title, true)
	p.SetSubject("Einkaufsliste", true)
	p.SetCreator("Ideas", true)
	p.SetLang("de-DE")
	p.AddPage()

	pageW, _ := p.GetPageSize()
	left, _, right, _ := p.GetMargins()
	contentW := pageW - left - right
	const priceW = 30.0

	p.SetFont("goregular", "", 20)
	p.MultiCell(contentW, 9, "Einkaufsliste", "", "L", false)
	p.SetFont("goregular", "", 11)
	if idea := clean(list.IdeaTitle); idea != "" {
		p.MultiCell(contentW, 6, "Idee: "+idea, "", "L", false)
	}
	if line := metaLine(list.Stand); line != "" {
		p.SetFont("goregular", "", 10)
		p.MultiCell(contentW, 5, line, "", "L", false)
	}
	p.Ln(4)

	if len(list.Items) == 0 {
		p.SetFont("goregular", "", 11)
		p.MultiCell(contentW, 6, "Noch keine Einträge in der Einkaufsliste.", "", "L", false)
	}
	for _, item := range list.Items {
		quantity := item.Quantity
		if quantity <= 0 {
			quantity = 1
		}
		p.SetFont("goregular", "", 11)
		p.CellFormat(contentW-priceW, 6, fmt.Sprintf("%d × %s", quantity, clean(item.Title)),
			"", 0, "L", false, 0, "")
		p.CellFormat(priceW, 6, PriceLabel(item.PriceCents), "", 1, "R", false, 0, "")
		if note := clean(item.Note); note != "" {
			p.SetFont("goregular", "", 9)
			p.SetX(left + 6)
			p.MultiCell(contentW-priceW-6, 5, note, "", "L", false)
		}
	}

	p.Ln(3)
	p.SetDrawColor(120, 120, 120)
	p.Line(left, p.GetY(), left+contentW, p.GetY())
	p.Ln(2)
	p.SetFont("goregular", "", 13)
	p.CellFormat(contentW-priceW, 8, "Gesamt", "", 0, "L", false, 0, "")
	p.CellFormat(priceW, 8, PriceLabel(ShoppingTotal(list.Items)), "", 1, "R", false, 0, "")
	p.SetFont("goregular", "", 9)
	p.MultiCell(contentW, 5,
		"Nur für den Eigentümer. Preise erscheinen nicht auf geteilten Seiten.",
		"", "L", false)
	return p.Output(w)
}
