package api

import (
	"net/http"

	"github.com/reisinger-pictures/ideas/backend/internal/publication"
)

// printOptions parses the optional print variant of a PDF request. Unknown
// values are a client error instead of a silent fallback: a typo must not
// produce a document nobody asked for.
func (s *Server) printOptions(w http.ResponseWriter, r *http.Request) (publication.PDFOptions, bool) {
	var opts publication.PDFOptions
	switch format := r.URL.Query().Get("format"); format {
	case "", "a4":
	case "a5", "letter":
		opts.Format = format
	default:
		s.fail(w, r, http.StatusBadRequest, "invalid_format", "format must be a4, a5 or letter")
		return opts, false
	}
	switch orientation := r.URL.Query().Get("orientation"); orientation {
	case "", "portrait":
	case "landscape":
		opts.Landscape = true
	default:
		s.fail(w, r, http.StatusBadRequest, "invalid_orientation", "orientation must be portrait or landscape")
		return opts, false
	}
	return opts, true
}
