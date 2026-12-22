package api

import (
	"bytes"
	"net/http"
	"strings"
	"time"

	"github.com/reisinger-pictures/ideas/backend/internal/pdf"
	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

// prepRequest is the body of a create or update of one preparation entry.
// The same shape serves every list; price and quantity only show up in the
// shopping list of the owner.
type prepRequest struct {
	Kind       string `json:"kind"`
	Title      string `json:"title"`
	Note       string `json:"note"`
	Quantity   int    `json:"quantity"`
	PriceCents int64  `json:"price_cents"`
}

// normalizePrep trims and validates one entry. It returns a German-free,
// machine-readable error text for the API answer, empty when the entry is ok.
func normalizePrep(req *prepRequest) string {
	req.Kind = strings.TrimSpace(req.Kind)
	req.Title = strings.TrimSpace(req.Title)
	if !store.ValidPrepKind(req.Kind) {
		return "unknown list kind"
	}
	if req.Title == "" || len([]rune(req.Title)) > 200 {
		return "title must be 1 to 200 characters"
	}
	if len([]rune(req.Note)) > 2000 {
		return "note is too long"
	}
	if req.Quantity <= 0 {
		req.Quantity = 1
	}
	if req.Quantity > 999 {
		return "quantity must be at most 999"
	}
	// Costs belong to the shopping list; other lists ignore a stray price.
	if req.Kind != "shopping" {
		req.PriceCents = 0
	}
	if req.PriceCents < 0 || req.PriceCents > 100_000_000 {
		return "price is out of range"
	}
	return ""
}

// ideaPrep returns the preparation of one idea for the calling account:
// with costs for the owner, without any cost for a granted reader.
func (s *Server) ideaPrep(r *http.Request, owner bool) ([]store.PrepItem, error) {
	id := r.PathValue("id")
	if owner {
		return s.store.OwnerPrepItems(r.Context(), session(r).User.ID, id)
	}
	return s.store.PrepItems(r.Context(), id)
}

func (s *Server) listPrep(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	_, owner, err := s.store.GetIdeaReadable(r.Context(), user.ID, r.PathValue("id"))
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	items, err := s.ideaPrep(r, owner)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "can_edit": owner})
}

func (s *Server) createPrep(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	id := r.PathValue("id")
	if _, err := s.store.GetIdea(r.Context(), user.ID, id); err != nil {
		s.failStore(w, r, err)
		return
	}
	var req prepRequest
	if !s.decode(w, r, &req) {
		return
	}
	if message := normalizePrep(&req); message != "" {
		s.fail(w, r, http.StatusBadRequest, "invalid_input", message)
		return
	}
	item, err := s.store.CreatePrepItem(r.Context(), user.ID, id, req.Kind, req.Title, req.Note,
		req.Quantity, req.PriceCents)
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"item": item})
}

func (s *Server) updatePrep(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	id := r.PathValue("id")
	if _, err := s.store.GetIdea(r.Context(), user.ID, id); err != nil {
		s.failStore(w, r, err)
		return
	}
	var req prepRequest
	if !s.decode(w, r, &req) {
		return
	}
	if message := normalizePrep(&req); message != "" {
		s.fail(w, r, http.StatusBadRequest, "invalid_input", message)
		return
	}
	item, err := s.store.UpdatePrepItem(r.Context(), user.ID, id, r.PathValue("itemID"),
		req.Kind, req.Title, req.Note, req.Quantity, req.PriceCents)
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"item": item})
}

func (s *Server) deletePrep(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	if err := s.store.DeletePrepItem(r.Context(), user.ID, r.PathValue("id"), r.PathValue("itemID")); err != nil {
		s.failStore(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// shoppingPDF prints the shopping list of one idea. It is owner-only: a
// granted reader gets the same 404 as for an unknown idea, and the document
// never exists for a shared stand.
func (s *Server) shoppingPDF(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	idea, err := s.store.GetIdea(r.Context(), user.ID, r.PathValue("id"))
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	items, err := s.store.OwnerPrepItems(r.Context(), user.ID, idea.ID)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	list := pdf.ShoppingList{IdeaTitle: idea.Title, Stand: time.Now().Format("2006-01-02")}
	for _, item := range items {
		if item.Kind != "shopping" {
			continue
		}
		var price int64
		if item.PriceCents != nil {
			price = *item.PriceCents
		}
		list.Items = append(list.Items, pdf.ShoppingItem{
			Title: item.Title, Note: item.Note, Quantity: item.Quantity, PriceCents: price,
		})
	}
	var buf bytes.Buffer
	if err := pdf.RenderShoppingList(&buf, list); err != nil {
		s.internal(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `inline; filename="einkaufsliste.pdf"`)
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}
