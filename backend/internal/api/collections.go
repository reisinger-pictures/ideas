package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/reisinger-pictures/ideas/backend/internal/media"
	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

const maxCollectionName = 200

// archiveRejection is one archive entry the import pipeline refused, with a
// stable error code instead of an internal message.
type archiveRejection struct {
	Name  string `json:"name"`
	Error string `json:"error"`
}

func archiveErrorCode(err error) string {
	switch {
	case errors.Is(err, media.ErrTooLarge):
		return "too_large"
	case errors.Is(err, media.ErrTooManyPixels):
		return "too_many_pixels"
	case errors.Is(err, media.ErrUnsupported):
		return "unsupported"
	default:
		return "invalid"
	}
}

// defaultCollectionName derives a readable German name from the archive file
// name; the client may send its own name field instead.
func defaultCollectionName(fileName string) string {
	name := strings.TrimSpace(filepath.Base(fileName))
	if ext := filepath.Ext(name); ext != "" && strings.EqualFold(ext, ".zip") {
		name = strings.TrimSuffix(name, ext)
	}
	if name == "" || name == "." {
		return "Sammlung"
	}
	return name
}

// discardImports removes stored originals that never became an asset row, so a
// failed collection import leaves no files behind.
func (s *Server) discardImports(items []media.ArchiveItem) {
	for _, item := range items {
		if refs, err := s.store.AssetRefs(context.Background(), item.Result.StoredName); err == nil && refs == 0 {
			s.media.Remove(item.Result.StoredName)
		}
	}
}

// createCollection imports one explicit local archive into a new offline
// collection. Every entry runs through the same validation pipeline as an
// upload; rejected entries are reported, not silently dropped.
func (s *Server) createCollection(w http.ResponseWriter, r *http.Request) {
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
	// Multipart parts above the memory limit are temp files; remove them.
	defer func() { _ = r.MultipartForm.RemoveAll() }()
	file, header, err := r.FormFile("file")
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "missing_file", "file field is required")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		s.internal(w, r, err)
		return
	}
	if int64(len(data)) > limit {
		s.fail(w, r, http.StatusRequestEntityTooLarge, "too_large", "upload too large")
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		name = defaultCollectionName(header.Filename)
	}
	if len([]rune(name)) > maxCollectionName {
		s.fail(w, r, http.StatusBadRequest, "invalid_input", "name is too long")
		return
	}

	collection, err := s.store.CreateCollection(r.Context(), user.ID, ideaID, name)
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	imported, err := s.media.ImportArchive(bytes.NewReader(data), int64(len(data)), media.ArchiveLimits{})
	if err != nil {
		_, _ = s.store.DeleteCollection(r.Context(), user.ID, collection.ID)
		s.fail(w, r, http.StatusUnsupportedMediaType, "invalid_archive", "file must be a zip archive")
		return
	}

	assets := make([]store.Asset, 0, len(imported.Items))
	for i, item := range imported.Items {
		asset, created, err := s.storeImportedAsset(r.Context(), user.ID, ideaID, item.Result)
		if err != nil {
			s.discardImports(imported.Items[i:])
			_, _ = s.store.DeleteCollection(r.Context(), user.ID, collection.ID)
			s.internal(w, r, err)
			return
		}
		// Only an asset this import created is tied to the collection. A
		// reused upload keeps its own provenance and survives a later delete.
		var linkErr error
		if created {
			linkErr = s.store.AddImportedCollectionAsset(r.Context(), user.ID, collection.ID, asset.ID)
		} else {
			linkErr = s.store.AddCollectionAsset(r.Context(), user.ID, collection.ID, asset.ID)
		}
		if linkErr != nil {
			s.discardImports(imported.Items[i+1:])
			_, _ = s.store.DeleteCollection(r.Context(), user.ID, collection.ID)
			s.internal(w, r, linkErr)
			return
		}
		assets = append(assets, asset)
	}
	if len(assets) == 0 {
		s.discardImports(imported.Items)
		_, _ = s.store.DeleteCollection(r.Context(), user.ID, collection.ID)
		s.fail(w, r, http.StatusUnprocessableEntity, "no_importable_files", "archive contains no importable files")
		return
	}
	if collection, err = s.store.Collection(r.Context(), user.ID, collection.ID); err != nil {
		s.internal(w, r, err)
		return
	}
	rejected := make([]archiveRejection, 0, len(imported.Rejected))
	for _, rejection := range imported.Rejected {
		rejected = append(rejected, archiveRejection{Name: rejection.Name, Error: archiveErrorCode(rejection.Err)})
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"collection": collection,
		"assets":     assets,
		"rejected":   rejected,
		"duplicates": imported.Duplicates,
		"truncated":  imported.Truncated,
	})
}

func (s *Server) listCollections(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	ideaID := r.PathValue("id")
	if _, err := s.store.GetIdea(r.Context(), user.ID, ideaID); err != nil {
		s.failStore(w, r, err)
		return
	}
	collections, err := s.store.Collections(r.Context(), user.ID, ideaID)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"collections": collections})
}

// deleteCollection removes one owned collection and the member files its
// import created. Assets that another collection, a publication, a board block
// or a share selection still needs are kept (their files too), and so is every
// member the import did not create. Everything else is deleted with its
// original, preview and optional object-storage copy.
func (s *Server) deleteCollection(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	collection, err := s.store.Collection(r.Context(), user.ID, r.PathValue("id"))
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	assets, err := s.store.CollectionAssets(r.Context(), user.ID, collection.ID)
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	imported, err := s.store.CollectionImportedAssetIDs(r.Context(), user.ID, collection.ID)
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	deleted, kept := 0, 0
	for _, asset := range assets {
		// A reused upload or a later added member is not owned by this
		// import, so its collection delete must never remove it.
		if !imported[asset.ID] {
			kept++
			continue
		}
		refs, err := s.store.AssetProtectedRefs(r.Context(), asset.ID, collection.ID)
		if err != nil {
			s.internal(w, r, err)
			return
		}
		if refs > 0 {
			kept++
			continue
		}
		if _, err := s.store.DeleteAsset(r.Context(), user.ID, asset.ID); err != nil {
			s.failStore(w, r, err)
			return
		}
		if refs, err := s.store.AssetRefs(r.Context(), asset.StoredName); err == nil && refs == 0 {
			s.media.Remove(asset.StoredName)
		}
		deleted++
	}
	if _, err := s.store.DeleteCollection(r.Context(), user.ID, collection.ID); err != nil {
		s.failStore(w, r, err)
		return
	}
	if err := s.store.ReindexIdea(r.Context(), collection.IdeaID); err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted_assets": deleted, "kept_assets": kept})
}
