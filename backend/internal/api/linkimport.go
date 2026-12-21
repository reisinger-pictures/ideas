package api

import (
	"bytes"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/reisinger-pictures/ideas/backend/internal/linkimport"
	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

// validSourceURL accepts exactly the links the link importer may fetch: http
// or https, a host and no embedded credentials. The SSRF checks of the actual
// target happen in linkimport on every request and redirect.
func validSourceURL(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return "", false
	}
	return raw, true
}

// linkImportStatus is the lightweight poll answer of the idea's link imports.
type linkImportStatus struct {
	Sources    []map[string]string   `json:"sources"`
	Candidates []store.LinkCandidate `json:"candidates"`
}

// getLinkImport returns the source states and the pending candidate images.
func (s *Server) getLinkImport(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	ideaID := r.PathValue("id")
	if _, err := s.store.GetIdea(r.Context(), user.ID, ideaID); err != nil {
		s.failStore(w, r, err)
		return
	}
	sources, err := s.store.Sources(r.Context(), ideaID)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	candidates, err := s.store.LinkCandidates(r.Context(), user.ID, ideaID)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, linkImportStatus{Sources: sources, Candidates: candidates})
}

type linkImportRequest struct {
	URL string `json:"url"`
}

// startLinkImport stores the link and (re)starts the isolated fetch. The URL
// validation is the same as for a new idea, and the fetcher checks the target
// itself again.
func (s *Server) startLinkImport(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	ideaID := r.PathValue("id")
	if _, err := s.store.GetIdea(r.Context(), user.ID, ideaID); err != nil {
		s.failStore(w, r, err)
		return
	}
	var req linkImportRequest
	if !s.decode(w, r, &req) {
		return
	}
	sourceURL, ok := validSourceURL(req.URL)
	if !ok {
		s.fail(w, r, http.StatusBadRequest, "invalid_source_url", "source_url must be an http(s) link without credentials")
		return
	}
	sourceID, err := s.store.EnsureSource(r.Context(), ideaID, sourceURL)
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	job, err := s.store.RequeueJob(r.Context(), user.ID, "link-import",
		"link-import:"+sourceID, linkimport.JobPayload{IdeaID: ideaID, URL: sourceURL})
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	// A still running fetch keeps its own status.
	if job.Status == "pending" {
		if err := s.store.SetSourceStatus(r.Context(), sourceID, "pending", ""); err != nil {
			s.internal(w, r, err)
			return
		}
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"source_id": sourceID})
}

// previewLinkCandidate serves the cleaned preview of one candidate. Only its
// owner can read it; the stored original is never served.
func (s *Server) previewLinkCandidate(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	preview, err := s.store.LinkCandidatePreview(r.Context(), user.ID, r.PathValue("id"))
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Content-Disposition", `inline; filename="kandidat.jpg"`)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(preview)
}

type linkSelectionRequest struct {
	IDs []string `json:"ids"`
}

// importLinkCandidates turns the selected candidates into assets of the idea.
// Every candidate is revalidated and stored through the media importer, and
// the whole pending set is dropped afterwards.
func (s *Server) importLinkCandidates(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	ideaID := r.PathValue("id")
	if _, err := s.store.GetIdea(r.Context(), user.ID, ideaID); err != nil {
		s.failStore(w, r, err)
		return
	}
	var req linkSelectionRequest
	if !s.decode(w, r, &req) {
		return
	}
	if len(req.IDs) == 0 || len(req.IDs) > 20 {
		s.fail(w, r, http.StatusBadRequest, "invalid_input", "ids must name 1 to 20 candidates")
		return
	}
	imported := []store.Asset{}
	for _, id := range req.IDs {
		candidate, data, err := s.store.LinkCandidate(r.Context(), user.ID, ideaID, id)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			s.internal(w, r, err)
			return
		}
		mres, err := s.media.Save(bytes.NewReader(data), linkimport.ImageName(candidate.URL))
		if err != nil {
			continue
		}
		asset := store.Asset{
			ID:           store.NewID("asset_"),
			OwnerID:      user.ID,
			IdeaID:       ideaID,
			Kind:         mres.Kind,
			OriginalName: mres.OriginalName,
			StoredName:   mres.StoredName,
			Mime:         mres.Mime,
			Bytes:        mres.Bytes,
			Width:        mres.Width,
			Height:       mres.Height,
			Sha256:       mres.SHA256,
			Red:          mres.Red,
			Yellow:       mres.Yellow,
			CreatedAt:    store.Now(),
		}
		stored, created, err := s.store.CreateAsset(r.Context(), asset)
		if err != nil {
			if refs, refErr := s.store.AssetRefs(r.Context(), asset.StoredName); refErr == nil && refs == 0 {
				s.media.Remove(asset.StoredName)
			}
			s.internal(w, r, err)
			return
		}
		if !created {
			if refs, refErr := s.store.AssetRefs(r.Context(), asset.StoredName); refErr == nil && refs == 0 {
				s.media.Remove(asset.StoredName)
			}
		}
		imported = append(imported, stored)
	}
	if err := s.store.DeleteLinkCandidates(r.Context(), user.ID, ideaID); err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"assets": imported})
}

// dismissLinkCandidates drops the pending images; the source link stays.
func (s *Server) dismissLinkCandidates(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	ideaID := r.PathValue("id")
	if _, err := s.store.GetIdea(r.Context(), user.ID, ideaID); err != nil {
		s.failStore(w, r, err)
		return
	}
	if err := s.store.DeleteLinkCandidates(r.Context(), user.ID, ideaID); err != nil {
		s.internal(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
