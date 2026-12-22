package api

import (
	"strings"
	"testing"
)

func TestContrastRatio(t *testing.T) {
	if got, ok := contrastRatio("#000000", "#ffffff"); !ok || got < 20.9 || got > 21.1 {
		t.Fatalf("black on white = %v (%v), want 21", got, ok)
	}
	if _, ok := contrastRatio("nope", "#ffffff"); ok {
		t.Fatal("an invalid colour must not produce a ratio")
	}
}

func TestAccentCSSFallsBackPerColourScheme(t *testing.T) {
	// #AABBCC is unreadable on the light page but fine on the dark one.
	css := string(accentCSS("#AABBCC"))
	if !strings.Contains(css, "body { --accent-heading: initial; --accent-brand: initial; }") {
		t.Fatalf("light scheme must fall back: %s", css)
	}
	if !strings.Contains(css, "--accent-heading: #AABBCC; --accent-brand: #AABBCC; }") {
		t.Fatalf("dark scheme may keep the accent: %s", css)
	}

	// A very dark accent is the opposite case.
	css = string(accentCSS("#000000"))
	if !strings.Contains(css, "body { --accent-heading: #000000; --accent-brand: #000000; }") {
		t.Fatalf("light scheme may keep a dark accent: %s", css)
	}
	if !strings.Contains(css, "@media (prefers-color-scheme: dark) { body { --accent-heading: initial; --accent-brand: initial; } }") {
		t.Fatalf("dark scheme must fall back for a dark accent: %s", css)
	}

	if css := accentCSS("AABBCC"); css != "" {
		t.Fatalf("an invalid accent renders no CSS: %q", css)
	}
}
