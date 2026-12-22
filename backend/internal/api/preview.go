package api

import (
	"errors"
	"net/http"
	"net/url"

	"github.com/reisinger-pictures/ideas/backend/internal/publication"
)

// previewBuild renders the current board for its owner without persisting a
// publication. It shares the exact builder Publish uses.
func (s *Server) previewBuild(w http.ResponseWriter, r *http.Request) (publication.Built, bool) {
	user := session(r).User
	query := r.URL.Query()
	built, err := s.pub.Build(r.Context(), user.ID, r.PathValue("id"),
		query.Get("intro"), query.Get("outro"))
	if err != nil {
		switch {
		case errors.Is(err, publication.ErrRedAsset):
			s.fail(w, r, http.StatusConflict, "red_asset", "a red marked image cannot be published")
		default:
			s.failStore(w, r, err)
		}
		return publication.Built{}, false
	}
	return built, true
}

// previewBoard shows the guest page an owner would get, with image URLs on the
// owner-authenticated asset preview route instead of token URLs.
func (s *Server) previewBoard(w http.ResponseWriter, r *http.Request) {
	built, ok := s.previewBuild(w, r)
	if !ok {
		return
	}
	boardID := r.PathValue("id")
	view := pageViewFor(built.Snapshot,
		func(assetID string) string { return "/api/assets/" + url.PathEscape(assetID) + "/preview" },
		"/api/boards/"+url.PathEscape(boardID)+"/publication-preview.pdf")
	s.render(w, s.publicTmpl, http.StatusOK, view)
}

// previewBoardPDF is the owner counterpart of the guest PDF: same layout, but
// drawn from the cleaned preview files instead of a persisted stand.
func (s *Server) previewBoardPDF(w http.ResponseWriter, r *http.Request) {
	built, ok := s.previewBuild(w, r)
	if !ok {
		return
	}
	opts, ok := s.printOptions(w, r)
	if !ok {
		return
	}
	data, err := s.pub.PreviewPDFVariant(built, opts)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	writePDF(w, data)
}
