package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/reisinger-pictures/ideas/backend/internal/publication"
	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

type createBoardRequest struct {
	Title    string `json:"title"`
	Template string `json:"template"`
	IdeaID   string `json:"idea_id"`
}

func (s *Server) createBoard(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	var req createBoardRequest
	if !s.decode(w, r, &req) {
		return
	}
	req.Title = strings.TrimSpace(req.Title)
	if len([]rune(req.Title)) > 200 || len(req.Template) > 50 {
		s.fail(w, r, http.StatusBadRequest, "invalid_input", "title or template is too long")
		return
	}
	if req.IdeaID != "" {
		if _, err := s.store.GetIdea(r.Context(), user.ID, req.IdeaID); err != nil {
			s.failStore(w, r, err)
			return
		}
	}
	b, err := s.store.CreateBoard(r.Context(), user.ID, req.IdeaID, req.Title, req.Template)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"board": b})
}

func (s *Server) listBoards(w http.ResponseWriter, r *http.Request) {
	boards, err := s.store.Boards(r.Context(), session(r).User.ID)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"boards": boards})
}

func (s *Server) getBoard(w http.ResponseWriter, r *http.Request) {
	b, err := s.store.Board(r.Context(), session(r).User.ID, r.PathValue("id"))
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"board": b})
}

type putBoardRequest struct {
	// Title and template are optional: an old client that only sends sections
	// keeps the board's name and template.
	Title    *string         `json:"title"`
	Template *string         `json:"template"`
	Sections []store.Section `json:"sections"`
}

func (s *Server) putBoard(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	id := r.PathValue("id")
	var req putBoardRequest
	if !s.decode(w, r, &req) {
		return
	}
	if req.Title != nil {
		*req.Title = strings.TrimSpace(*req.Title)
		if len([]rune(*req.Title)) > 200 {
			s.fail(w, r, http.StatusBadRequest, "invalid_input", "title is too long")
			return
		}
	}
	if req.Template != nil && len(*req.Template) > 50 {
		s.fail(w, r, http.StatusBadRequest, "invalid_input", "template is too long")
		return
	}
	if len(req.Sections) > 50 {
		s.fail(w, r, http.StatusBadRequest, "invalid_input", "too many sections")
		return
	}
	blocks := 0
	for _, sec := range req.Sections {
		if len([]rune(sec.Title)) > 200 {
			s.fail(w, r, http.StatusBadRequest, "invalid_input", "section title is too long")
			return
		}
		for _, b := range sec.Blocks {
			blocks++
			switch b.Kind {
			case "image", "text", "gallery", "link":
			default:
				s.fail(w, r, http.StatusBadRequest, "invalid_input", "block kind must be image, text, gallery or link")
				return
			}
			switch b.Display {
			case "", "single", "gallery", "text":
			default:
				s.fail(w, r, http.StatusBadRequest, "invalid_input", "block display must be single, gallery or text")
				return
			}
			if len(b.AssetIDs) > 4 {
				s.fail(w, r, http.StatusBadRequest, "invalid_input", "a gallery holds at most 4 images")
				return
			}
			if len([]rune(b.Text)) > 5000 {
				s.fail(w, r, http.StatusBadRequest, "invalid_input", "block text is too long")
				return
			}
		}
	}
	if blocks > 500 {
		s.fail(w, r, http.StatusBadRequest, "invalid_input", "too many blocks")
		return
	}
	if err := s.store.ReplaceBoardContent(r.Context(), user.ID, id, req.Title, req.Template, req.Sections); err != nil {
		if errors.Is(err, store.ErrBlockAsset) {
			s.fail(w, r, http.StatusBadRequest, "invalid_input", "a block references an unknown asset")
			return
		}
		s.failStore(w, r, err)
		return
	}
	b, err := s.store.Board(r.Context(), user.ID, id)
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"board": b})
}

func (s *Server) deleteBoard(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	boardID := r.PathValue("id")
	// The rows cascade with the board; the rendered derivatives under
	// media/pub do not, so collect them before the delete.
	pubIDs, err := s.store.PublicationIDsByBoard(r.Context(), user.ID, boardID)
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	if err := s.store.DeleteBoard(r.Context(), user.ID, boardID); err != nil {
		s.failStore(w, r, err)
		return
	}
	for _, id := range pubIDs {
		if err := os.RemoveAll(filepath.Join(s.cfg.DataDir, "media", "pub", id)); err != nil {
			s.logger.Warn("publication derivative cleanup", "id", id, "err", err)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

type publishRequest struct {
	Password      string `json:"password"`
	ExpiresInDays int    `json:"expires_in_days"`
	Intro         string `json:"intro"`
	Outro         string `json:"outro"`
}

func (s *Server) publishBoard(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	boardID := r.PathValue("id")
	var req publishRequest
	if !s.decode(w, r, &req) {
		return
	}
	if req.ExpiresInDays < 0 || req.ExpiresInDays > 3650 {
		s.fail(w, r, http.StatusBadRequest, "invalid_input", "expires_in_days must be between 0 and 3650")
		return
	}
	intro, outro := strings.TrimSpace(req.Intro), strings.TrimSpace(req.Outro)
	if len([]rune(intro)) > 1000 || len([]rune(outro)) > 1000 {
		s.fail(w, r, http.StatusBadRequest, "invalid_input", "intro and outro must be at most 1000 characters")
		return
	}
	var expires time.Time
	if req.ExpiresInDays > 0 {
		expires = time.Now().Add(time.Duration(req.ExpiresInDays) * 24 * time.Hour)
	}
	res, err := s.pub.Publish(r.Context(), user.ID, boardID, req.Password, expires, intro, outro)
	if err != nil {
		switch {
		case errors.Is(err, publication.ErrRedAsset):
			s.fail(w, r, http.StatusConflict, "red_asset", "a red marked image cannot be published")
		case errors.Is(err, publication.ErrYellowUnapproved):
			s.fail(w, r, http.StatusConflict, "yellow_unapproved", "a yellow marked image needs the owner's approval before it can be published")
		case errors.Is(err, publication.ErrBlockedAsset):
			s.fail(w, r, http.StatusConflict, "asset_blocked", "a blocked image cannot be published")
		case errors.Is(err, publication.ErrPasswordTooLong):
			s.fail(w, r, http.StatusBadRequest, "invalid_input", "password is too long")
		default:
			s.failStore(w, r, err)
		}
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"publication": res.Publication,
		"token":       res.Token,
		"url":         res.URL,
	})
}

func (s *Server) revokePublication(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	id := r.PathValue("id")
	if _, err := s.store.Publication(r.Context(), user.ID, id); err != nil {
		s.failStore(w, r, err)
		return
	}
	if err := s.store.RevokePublication(r.Context(), user.ID, id); err != nil {
		s.internal(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// listPublications shows the active publications of a board so the owner can
// see and revoke what is still public. The share link itself cannot be shown
// again: the token is only stored as a hash.
func (s *Server) listPublications(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	if _, err := s.store.Board(r.Context(), user.ID, r.PathValue("id")); err != nil {
		s.failStore(w, r, err)
		return
	}
	pubs, err := s.store.Publications(r.Context(), user.ID, r.PathValue("id"))
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	type view struct {
		ID          string `json:"id"`
		CreatedAt   string `json:"created_at"`
		ExpiresAt   string `json:"expires_at,omitempty"`
		HasPassword bool   `json:"has_password"`
	}
	views := make([]view, 0, len(pubs))
	for _, p := range pubs {
		views = append(views, view{
			ID:          p.ID,
			CreatedAt:   p.CreatedAt,
			ExpiresAt:   p.ExpiresAt,
			HasPassword: p.PasswordHash != "",
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"publications": views})
}

func (s *Server) publicationPDF(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	p, err := s.store.Publication(r.Context(), user.ID, r.PathValue("id"))
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	// Red blocks export on every path. Revoked or expired stands stay
	// downloadable for their owner: the data is theirs.
	if blocked, err := s.store.PublicationBlocked(r.Context(), p.ID); err != nil {
		s.internal(w, r, err)
		return
	} else if blocked {
		s.notFound(w, r)
		return
	}
	var snap publication.Snapshot
	if err := json.Unmarshal([]byte(p.Snapshot), &snap); err != nil {
		s.internal(w, r, err)
		return
	}
	opts, ok := s.printOptions(w, r)
	if !ok {
		return
	}
	data, err := s.pub.PDFVariant(r.Context(), p, snap, opts)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	writePDF(w, data)
}

func writePDF(w http.ResponseWriter, data []byte) {
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `inline; filename="moodboard.pdf"`)
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
