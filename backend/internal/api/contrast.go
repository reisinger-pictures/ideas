package api

import (
	"fmt"
	"html/template"
	"math"
	"strconv"
)

// Backgrounds of the guest page, mirrored from sharedCSS. The header text sits
// directly on them in both colour schemes.
const (
	pageLightBG = "#faf8f5"
	pageDarkBG  = "#171614"
)

// WCAG 2.2 minimum contrast: normal text needs 4.5:1, large text 3:1. The page
// title is at least 1.5rem and bold, the brand line is small.
const (
	contrastText  = 4.5
	contrastLarge = 3.0
)

// parseHexColor reads a #RRGGBB colour as three channels in [0, 1].
func parseHexColor(s string) (r, g, b float64, ok bool) {
	if len(s) != 7 || s[0] != '#' {
		return 0, 0, 0, false
	}
	v, err := strconv.ParseUint(s[1:], 16, 32)
	if err != nil {
		return 0, 0, 0, false
	}
	return float64(v>>16&0xff) / 255, float64(v>>8&0xff) / 255, float64(v&0xff) / 255, true
}

// linearChannel converts one sRGB channel to its linear-light value.
func linearChannel(c float64) float64 {
	if c <= 0.04045 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

// relativeLuminance is the WCAG definition for an opaque sRGB colour.
func relativeLuminance(s string) (float64, bool) {
	r, g, b, ok := parseHexColor(s)
	if !ok {
		return 0, false
	}
	return 0.2126*linearChannel(r) + 0.7152*linearChannel(g) + 0.0722*linearChannel(b), true
}

// contrastRatio returns (lighter+0.05)/(darker+0.05).
func contrastRatio(a, b string) (float64, bool) {
	la, ok := relativeLuminance(a)
	if !ok {
		return 0, false
	}
	lb, ok := relativeLuminance(b)
	if !ok {
		return 0, false
	}
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05), true
}

// accentInk returns the accent when it reaches min against bg. Otherwise it
// returns "initial": the custom property is then guaranteed-invalid and
// var(--accent-…, fallback) uses the surrounding text colour.
func accentInk(accent, bg string, min float64) string {
	if ratio, ok := contrastRatio(accent, bg); ok && ratio >= min {
		return accent
	}
	return "initial"
}

// accentCSS keeps the accent for decoration (--accent stays on the body) but
// only uses it as text colour where it reaches the WCAG contrast for the
// current colour scheme. A light accent such as #AABBCC is unreadable on the
// light page, so the light scheme falls back to the foreground and muted
// colours while the dark scheme can still show it.
func accentCSS(accent string) template.CSS {
	if !accentPattern.MatchString(accent) {
		return ""
	}
	return template.CSS(fmt.Sprintf(
		"body { --accent-heading: %s; --accent-brand: %s; }\n"+
			"@media (prefers-color-scheme: dark) { body { --accent-heading: %s; --accent-brand: %s; } }\n",
		accentInk(accent, pageLightBG, contrastLarge),
		accentInk(accent, pageLightBG, contrastText),
		accentInk(accent, pageDarkBG, contrastLarge),
		accentInk(accent, pageDarkBG, contrastText),
	))
}
