package api

import (
	"html/template"
	"strings"
	"testing"
)

func renderPublicPage(t *testing.T, view pageView) string {
	t.Helper()
	tmpl, err := template.New("public").Parse(publicPageHTML)
	if err != nil {
		t.Fatalf("parse public page: %v", err)
	}
	var out strings.Builder
	if err := tmpl.Execute(&out, view); err != nil {
		t.Fatalf("render public page: %v", err)
	}
	return out.String()
}

func TestTheBrandLineShowsATaglineWithoutABrand(t *testing.T) {
	page := renderPublicPage(t, pageView{Title: "Titel", Tagline: "Nur Zusatz"})
	if !strings.Contains(page, `<p class="brand">Nur Zusatz</p>`) {
		t.Fatalf("tagline without brand is missing: %s", page)
	}
}

func TestTheBrandLineJoinsBrandAndTagline(t *testing.T) {
	page := renderPublicPage(t, pageView{Title: "Titel", Brand: "Studio Nord", Tagline: "Fotografie"})
	if !strings.Contains(page, `<p class="brand">Studio Nord · Fotografie</p>`) {
		t.Fatalf("brand and tagline are not joined: %s", page)
	}
}
