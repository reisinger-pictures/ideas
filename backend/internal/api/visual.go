package api

import (
	"net/http"
	"strconv"
	"strings"
)

// visualIndex answers the owner's indexed images: the inspection view of the
// media index, which only ever holds allowed media.
func (s *Server) visualIndex(w http.ResponseWriter, r *http.Request) {
	entries, err := s.store.VisualIndex(r.Context(), session(r).User.ID)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

// visualSearch answers visual research in two modes: q searches the owner's
// text index and attaches allowed images, asset ranks similar images. Both are
// owner-scoped; a blocked or foreign asset is a plain 404.
func (s *Server) visualSearch(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	assetID := strings.TrimSpace(r.URL.Query().Get("asset"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit < 0 {
		limit = 0
	}
	switch {
	case q != "":
		matches, err := s.store.VisualSearch(r.Context(), user.ID, q, limit)
		if err != nil {
			s.internal(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"matches": matches})
	case assetID != "":
		similar, err := s.store.SimilarAssets(r.Context(), user.ID, assetID, 0, limit)
		if err != nil {
			s.failStore(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"similar": similar})
	default:
		s.fail(w, r, http.StatusBadRequest, "invalid_input", "q or asset is required")
	}
}

// duplicateSuggestions lists exact duplicates of allowed images. The endpoint
// is read-only: it never deletes or merges anything.
func (s *Server) duplicateSuggestions(w http.ResponseWriter, r *http.Request) {
	groups, err := s.store.DuplicateSuggestions(r.Context(), session(r).User.ID)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"groups": groups})
}
