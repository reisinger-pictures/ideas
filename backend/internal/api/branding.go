package api

import (
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

var accentPattern = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

type brandingRequest struct {
	Name    string `json:"name"`
	Tagline string `json:"tagline"`
	Accent  string `json:"accent"`
}

type brandingAnswer struct {
	// Organisation is the internal name of the caller's organisation, empty
	// when the account has none.
	Organisation string         `json:"organisation"`
	Branding     store.Branding `json:"branding"`
}

// getBranding answers the branding of the caller's organisation. Without one
// the neutral defaults come back, so the client always has a usable answer.
func (s *Server) getBranding(w http.ResponseWriter, r *http.Request) {
	org, err := s.store.OrganisationForUser(r.Context(), session(r).User.ID)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusOK, brandingAnswer{})
		return
	}
	if err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, brandingAnswer{Organisation: org.Name, Branding: org.Branding})
}

// putBranding stores the branding of the caller's organisation. It never
// invents an organisation: an account without one keeps the defaults.
func (s *Server) putBranding(w http.ResponseWriter, r *http.Request) {
	var req brandingRequest
	if !s.decode(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Tagline = strings.TrimSpace(req.Tagline)
	req.Accent = strings.TrimSpace(req.Accent)
	if len([]rune(req.Name)) > 120 || len([]rune(req.Tagline)) > 200 {
		s.fail(w, r, http.StatusBadRequest, "invalid_input", "name or tagline is too long")
		return
	}
	if req.Accent != "" && !accentPattern.MatchString(req.Accent) {
		s.fail(w, r, http.StatusBadRequest, "invalid_accent", "accent must be #RRGGBB")
		return
	}
	org, err := s.store.SaveOrganisationBranding(r.Context(), session(r).User.ID,
		store.Branding{Name: req.Name, Tagline: req.Tagline, Accent: req.Accent})
	if errors.Is(err, store.ErrNotFound) {
		s.fail(w, r, http.StatusConflict, "no_organisation", "this account has no organisation")
		return
	}
	if err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, brandingAnswer{Organisation: org.Name, Branding: org.Branding})
}
