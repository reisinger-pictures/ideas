package api

import (
	"errors"
	"net/http"

	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

// layoutScreens are the screen classes a layout is stored for. The classes
// come from the client's window width, so the set is closed here.
var layoutScreens = map[string]bool{"desktop": true, "mobile": true}

type layoutRequest struct {
	Screen string `json:"screen"`
	View   string `json:"view"`
	Tile   int    `json:"tile"`
}

type layoutAnswer struct {
	Screen string `json:"screen"`
	View   string `json:"view"`
	Tile   int    `json:"tile"`
}

func layoutOf(screen string, settings store.LayoutSettings) layoutAnswer {
	return layoutAnswer{Screen: screen, View: settings.View, Tile: settings.Tile}
}

// getLayout answers the layout of one screen class. Without a saved one the
// defaults come back, so a fresh account still gets a usable collection.
func (s *Server) getLayout(w http.ResponseWriter, r *http.Request) {
	screen := r.URL.Query().Get("screen")
	if !layoutScreens[screen] {
		s.fail(w, r, http.StatusBadRequest, "invalid_screen", "screen must be desktop or mobile")
		return
	}
	settings, err := s.store.GetLayout(r.Context(), session(r).User.ID, screen)
	if errors.Is(err, store.ErrNotFound) {
		settings = store.DefaultLayout()
	} else if err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"layout": layoutOf(screen, settings)})
}

// putLayout saves the layout of one screen class for the signed-in account.
func (s *Server) putLayout(w http.ResponseWriter, r *http.Request) {
	var req layoutRequest
	if !s.decode(w, r, &req) {
		return
	}
	if !layoutScreens[req.Screen] {
		s.fail(w, r, http.StatusBadRequest, "invalid_screen", "screen must be desktop or mobile")
		return
	}
	if req.View != "grid" && req.View != "list" {
		s.fail(w, r, http.StatusBadRequest, "invalid_view", "view must be grid or list")
		return
	}
	if req.Tile < 0 || req.Tile > 3 {
		s.fail(w, r, http.StatusBadRequest, "invalid_tile", "tile must be between 0 and 3")
		return
	}
	settings := store.LayoutSettings{View: req.View, Tile: req.Tile}
	if err := s.store.SaveLayout(r.Context(), session(r).User.ID, req.Screen, settings); err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"layout": layoutOf(req.Screen, settings)})
}
