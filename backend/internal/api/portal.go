package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/reisinger-pictures/ideas/backend/internal/portal"
	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

type shootingRequest struct {
	Title  string `json:"title"`
	ShotOn string `json:"shot_on"`
}

// createShooting stores one private shooting of the owner.
func (s *Server) createShooting(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	var req shootingRequest
	if !s.decode(w, r, &req) {
		return
	}
	title := strings.TrimSpace(req.Title)
	shotOn := strings.TrimSpace(req.ShotOn)
	if title == "" || len([]rune(title)) > 200 {
		s.fail(w, r, http.StatusBadRequest, "invalid_input", "title is required and must be short")
		return
	}
	if shotOn != "" {
		if _, err := time.Parse("2006-01-02", shotOn); err != nil {
			s.fail(w, r, http.StatusBadRequest, "invalid_input", "shot_on must be a date")
			return
		}
	}
	sh, err := s.store.CreateShooting(r.Context(), user.ID, title, shotOn)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"shooting": sh})
}

func (s *Server) listShootings(w http.ResponseWriter, r *http.Request) {
	shootings, err := s.store.Shootings(r.Context(), session(r).User.ID)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"shootings": shootings})
}

func (s *Server) deleteShooting(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteShooting(r.Context(), session(r).User.ID, r.PathValue("id")); err != nil {
		s.failStore(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type shootingLinkRequest struct {
	// Either an existing shooting or the title of a new one; the UI creates
	// and links in one request.
	ShootingID string `json:"shooting_id"`
	Title      string `json:"title"`
	ShotOn     string `json:"shot_on"`
}

func (s *Server) linkShooting(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	ideaID := r.PathValue("id")
	var req shootingLinkRequest
	if !s.decode(w, r, &req) {
		return
	}
	title := strings.TrimSpace(req.Title)
	shotOn := strings.TrimSpace(req.ShotOn)
	created := false
	var sh store.Shooting
	var err error
	switch {
	case strings.TrimSpace(req.ShootingID) != "":
		sh, err = s.store.Shooting(r.Context(), user.ID, req.ShootingID)
	case title != "":
		if len([]rune(title)) > 200 {
			s.fail(w, r, http.StatusBadRequest, "invalid_input", "title is too long")
			return
		}
		if shotOn != "" {
			if _, parseErr := time.Parse("2006-01-02", shotOn); parseErr != nil {
				s.fail(w, r, http.StatusBadRequest, "invalid_input", "shot_on must be a date")
				return
			}
		}
		sh, err = s.store.CreateShooting(r.Context(), user.ID, title, shotOn)
		created = true
	default:
		s.fail(w, r, http.StatusBadRequest, "invalid_input", "shooting_id or title is required")
		return
	}
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	if err := s.store.LinkShooting(r.Context(), user.ID, ideaID, sh.ID); err != nil {
		if created {
			_ = s.store.DeleteShooting(r.Context(), user.ID, sh.ID)
		}
		s.failStore(w, r, err)
		return
	}
	if created {
		writeJSON(w, http.StatusCreated, map[string]any{"shooting": sh})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) unlinkShooting(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	if err := s.store.UnlinkShooting(r.Context(), user.ID, r.PathValue("id"), r.PathValue("shootingID")); err != nil {
		s.failStore(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type finishedAssetRequest struct {
	AssetID string `json:"asset_id"`
}

func (s *Server) linkFinishedAsset(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	var req finishedAssetRequest
	if !s.decode(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.AssetID) == "" {
		s.fail(w, r, http.StatusBadRequest, "invalid_input", "asset_id is required")
		return
	}
	if err := s.store.LinkFinishedAsset(r.Context(), user.ID, r.PathValue("id"), req.AssetID); err != nil {
		s.failStore(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) unlinkFinishedAsset(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	if err := s.store.UnlinkFinishedAsset(r.Context(), user.ID, r.PathValue("id"), r.PathValue("assetID")); err != nil {
		s.failStore(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type handoffRequest struct {
	Target   string   `json:"target"`
	AssetIDs []string `json:"asset_ids"`
}

// handoffError maps the portal errors to one HTTP answer.
func (s *Server) handoffError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, portal.ErrUnknownTarget):
		s.fail(w, r, http.StatusBadRequest, "invalid_target", "unknown handoff target")
	case errors.Is(err, portal.ErrBlockedAsset):
		s.fail(w, r, http.StatusConflict, "asset_blocked",
			"a red marked or unapproved yellow marked image cannot be handed over")
	case errors.Is(err, portal.ErrNoMaterial):
		s.fail(w, r, http.StatusBadRequest, "no_material", "the idea has no image to hand over")
	case errors.Is(err, portal.ErrNotImage):
		s.fail(w, r, http.StatusBadRequest, "not_image", "only images can be handed over")
	case errors.Is(err, portal.ErrNotPrepared):
		s.fail(w, r, http.StatusConflict, "not_prepared", "the handoff is not prepared")
	case errors.Is(err, store.ErrNotFound):
		s.notFound(w, r)
	default:
		s.internal(w, r, err)
	}
}

func (s *Server) createHandoff(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	var req handoffRequest
	if !s.decode(w, r, &req) {
		return
	}
	if len(req.AssetIDs) > 100 {
		s.fail(w, r, http.StatusBadRequest, "invalid_input", "too many assets")
		return
	}
	pkg, err := s.portal.Prepare(r.Context(), user.ID, r.PathValue("id"), req.Target, req.AssetIDs)
	if err != nil {
		s.handoffError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"handoff": pkg.Handoff})
}

func (s *Server) listHandoffs(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	ideaID := r.PathValue("id")
	if _, err := s.store.GetIdea(r.Context(), user.ID, ideaID); err != nil {
		s.failStore(w, r, err)
		return
	}
	handoffs, err := s.store.IdeaHandoffs(r.Context(), user.ID, ideaID)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"handoffs": handoffs})
}

func (s *Server) deliverHandoff(w http.ResponseWriter, r *http.Request) {
	pkg, err := s.portal.Deliver(r.Context(), session(r).User.ID, r.PathValue("id"))
	if err != nil {
		// A rejected handoff still has its new status; the error answer is
		// what the client acts on.
		s.handoffError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"handoff": pkg.Handoff})
}
