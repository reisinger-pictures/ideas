package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/reisinger-pictures/ideas/backend/internal/media"
	"github.com/reisinger-pictures/ideas/backend/internal/store"
	"github.com/reisinger-pictures/ideas/backend/internal/transcribe"
)

func (s *Server) uploadAsset(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	ideaID := r.PathValue("id")
	if _, err := s.store.GetIdea(r.Context(), user.ID, ideaID); err != nil {
		s.failStore(w, r, err)
		return
	}
	limit := s.cfg.MaxUploadBytes
	if limit <= 0 {
		limit = 50 << 20
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit+1<<20)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			s.fail(w, r, http.StatusRequestEntityTooLarge, "too_large", "upload too large")
			return
		}
		s.fail(w, r, http.StatusBadRequest, "invalid_multipart", "expected multipart form with a file field")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "missing_file", "file field is required")
		return
	}
	defer file.Close()

	res, err := s.media.Save(file, header.Filename)
	if err != nil {
		switch {
		case errors.Is(err, media.ErrTooLarge):
			s.fail(w, r, http.StatusRequestEntityTooLarge, "too_large", "upload too large")
		case errors.Is(err, media.ErrTooManyPixels):
			s.fail(w, r, http.StatusUnprocessableEntity, "too_many_pixels", "image dimensions exceed the limit")
		case errors.Is(err, media.ErrUnsupported):
			s.fail(w, r, http.StatusUnsupportedMediaType, "unsupported", "unsupported file type")
		default:
			s.internal(w, r, err)
		}
		return
	}
	stored, created, err := s.storeImportedAsset(r.Context(), user.ID, ideaID, res)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	if !created {
		writeJSON(w, http.StatusOK, map[string]any{"asset": stored})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"asset": stored})
}

// storeImportedAsset persists one validated import and returns the stored row.
// The freshly written file is removed again when the row cannot be stored or
// when an identical asset already exists and nothing references the file.
func (s *Server) storeImportedAsset(ctx context.Context, ownerID, ideaID string, res media.Result) (store.Asset, bool, error) {
	a := store.Asset{
		ID:           store.NewID("asset_"),
		OwnerID:      ownerID,
		IdeaID:       ideaID,
		Kind:         res.Kind,
		OriginalName: res.OriginalName,
		StoredName:   res.StoredName,
		Mime:         res.Mime,
		Bytes:        res.Bytes,
		Width:        res.Width,
		Height:       res.Height,
		Sha256:       res.SHA256,
		Fingerprint:  res.Fingerprint,
		Red:          res.Red,
		Yellow:       res.Yellow,
		CreatedAt:    store.Now(),
	}
	stored, created, err := s.store.CreateAsset(ctx, a)
	if err != nil {
		if refs, refErr := s.store.AssetRefs(ctx, a.StoredName); refErr == nil && refs == 0 {
			s.media.Remove(a.StoredName)
		}
		return store.Asset{}, false, err
	}
	if !created {
		// The identical upload already exists. Drop the freshly written file
		// only if no asset row references it (it may be an older stored name).
		if refs, refErr := s.store.AssetRefs(ctx, a.StoredName); refErr == nil && refs == 0 {
			s.media.Remove(a.StoredName)
		}
	}
	return stored, created, nil
}

// transcribeAsset enqueues the local speech-to-text job for one audio asset.
// The result lands in ai_results under the current idea revision and is
// returned by GET /api/ideas/{id}.
func (s *Server) transcribeAsset(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	ideaID, assetID := r.PathValue("id"), r.PathValue("assetID")
	if s.cfg.Transcribe.Command == "" {
		s.fail(w, r, http.StatusServiceUnavailable, "transcribe_disabled", "transcription is not configured")
		return
	}
	if _, err := s.store.GetIdea(r.Context(), user.ID, ideaID); err != nil {
		s.failStore(w, r, err)
		return
	}
	a, err := s.store.AssetAnyUser(r.Context(), assetID)
	if err != nil || a.OwnerID != user.ID || a.IdeaID != ideaID {
		s.notFound(w, r)
		return
	}
	if a.Kind != "audio" {
		s.fail(w, r, http.StatusUnprocessableEntity, "not_audio", "transcription needs an audio asset")
		return
	}
	if a.Red || (a.Yellow && !a.YellowApproved) {
		s.fail(w, r, http.StatusUnprocessableEntity, "asset_blocked", "a blocked asset cannot be transcribed")
		return
	}
	var req struct {
		Retry bool `json:"retry"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	key := "transcribe:" + assetID
	if req.Retry {
		// A failed job keeps its dedupe key, so an explicit retry needs a
		// fresh one; the handler still stores each transcript only once.
		key += ":" + store.NewID("try_")
	}
	job, err := s.store.EnqueueJob(r.Context(), user.ID, "transcribe", key, transcribe.JobPayload{AssetID: assetID, IdeaID: ideaID})
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job": job})
}

// assetPreview serves the cleaned preview to the owner and to granted readers of
// the idea. It never reveals the original file name or metadata.
func (s *Server) assetPreview(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	a, err := s.store.AssetAnyUser(r.Context(), r.PathValue("id"))
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	// A grant is read access to the idea, so it covers its previews too. The
	// readable check returns ErrNotFound for everyone without access.
	if _, _, err := s.store.GetIdeaReadable(r.Context(), user.ID, a.IdeaID); err != nil {
		s.failStore(w, r, err)
		return
	}
	// A red mark blocks every derivative for third parties, even when the
	// reader holds a grant on the idea. A yellow mark is only shareable after
	// the owner approved the anonymized preview. The owner always sees their
	// own file.
	blocked := a.Red || (a.Yellow && !a.YellowApproved)
	if a.Kind != "image" || (blocked && a.OwnerID != user.ID) {
		s.notFound(w, r)
		return
	}
	path := media.PreviewPath(s.cfg.DataDir, a.StoredName)
	f, err := os.Open(path)
	if err != nil {
		s.notFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		s.internal(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Content-Disposition", `inline; filename="preview.jpg"`)
	// A revoked grant must close direct media links immediately, so the
	// authenticated preview is never cached by the browser or a proxy.
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, "preview.jpg", info.ModTime(), f)
}

// assetOriginal streams the untouched upload of one asset to its owner only.
// Originals live outside the webroot and may still carry EXIF or other
// metadata, so granted readers and guests never reach them. That also keeps
// the red/yellow rules intact: a red mark blocks every third party, and a
// yellow approval only ever covers the cleaned preview. The original file
// name is never revealed.
func (s *Server) assetOriginal(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	a, err := s.store.Asset(r.Context(), user.ID, r.PathValue("id"))
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	// Local filesystem first, the optional object-storage mirror only as a
	// fallback when the local copy is gone.
	f, _, err := s.media.OpenOriginal(r.Context(), a.StoredName)
	if err != nil {
		s.notFound(w, r)
		return
	}
	defer f.Close()
	contentType := a.Mime
	if contentType == "application/octet-stream" {
		// The importer stores plain text without a type. Sniffing a small
		// prefix lets a text file display inline instead of downloading;
		// everything else keeps the stored type.
		prefix := make([]byte, 512)
		n, readErr := io.ReadFull(f, prefix)
		if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
			s.internal(w, r, readErr)
			return
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			s.internal(w, r, err)
			return
		}
		if sniffed := http.DetectContentType(prefix[:n]); strings.HasPrefix(sniffed, "text/plain") {
			contentType = sniffed
		}
	}
	w.Header().Set("Content-Type", contentType)
	// A generic name: the stored file name is a hash, the original one is
	// private data.
	w.Header().Set("Content-Disposition", `inline; filename="original"`)
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, "original", time.Time{}, f)
}

// approveYellow records that the owner reviewed the cleaned, metadata-free
// preview of a yellow marked asset and wants it shared. A red mark stays a
// hard block; an asset without a yellow mark needs no approval.
func (s *Server) approveYellow(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	a, err := s.store.Asset(r.Context(), user.ID, r.PathValue("id"))
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	if !a.Yellow {
		s.fail(w, r, http.StatusUnprocessableEntity, "not_yellow", "only a yellow marked asset needs an approval")
		return
	}
	updated, err := s.store.SetYellowApproved(r.Context(), user.ID, a.ID, true)
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"asset": updated})
}

func (s *Server) deleteAsset(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	a, err := s.store.DeleteAsset(r.Context(), user.ID, r.PathValue("id"))
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	refs, err := s.store.AssetRefs(r.Context(), a.StoredName)
	if err == nil && refs == 0 {
		s.media.Remove(a.StoredName)
	}
	w.WriteHeader(http.StatusNoContent)
}
