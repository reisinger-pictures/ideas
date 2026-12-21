package api

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/reisinger-pictures/ideas/backend/internal/auth"
)

// The share-target fallback for browsers where the service worker is not yet
// controlling the page. The payload is stashed server-side under an
// unguessable id, and a small same-origin page moves it into the same
// IndexedDB queue the service worker uses. Stashes expire after an hour.
const (
	shareStashLimit = 20 << 20
	// The whole pending area is capped: unauthenticated share posts must not
	// fill the volume that also holds the database and the originals.
	sharePendingLimit = 2 << 30
	shareStashTTL     = time.Hour
	maxShareFiles     = 10
)

var shareIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

type shareMeta struct {
	Title string `json:"title"`
	Text  string `json:"text"`
	URL   string `json:"url"`
	// OwnerID is the account of the posting session, empty for an anonymous
	// share. The resume page binds the entry to it so it can never surface in
	// another account's queue.
	OwnerID string      `json:"owner_id,omitempty"`
	Files   []shareFile `json:"files"`
}

type shareFile struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Size int64  `json:"size"`
}

func (s *Server) shareDir(id string) string {
	return filepath.Join(s.cfg.DataDir, "pending", id)
}

// cleanupPending removes stashes nobody picked up. It runs at startup and
// whenever a new share arrives.
func (s *Server) cleanupPending() {
	root := filepath.Join(s.cfg.DataDir, "pending")
	entries, err := os.ReadDir(root)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			s.logger.Warn("pending share cleanup", "err", err)
		}
		return
	}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || time.Since(info.ModTime()) < shareStashTTL {
			continue
		}
		if err := os.RemoveAll(filepath.Join(root, e.Name())); err != nil {
			s.logger.Warn("pending share cleanup", "id", e.Name(), "err", err)
		}
	}
}

// pendingBytes sums the size of all stashes waiting to be picked up.
func (s *Server) pendingBytes() int64 {
	var total int64
	root := filepath.Join(s.cfg.DataDir, "pending")
	_ = filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}

// liveShare returns the metadata of a stash that still exists and has not
// outlived its TTL. Expiry is enforced on access, not only when the next share
// arrives: an abandoned stash must not stay readable on a quiet instance.
func (s *Server) liveShare(id string) (shareMeta, bool) {
	dir := s.shareDir(id)
	info, err := os.Stat(filepath.Join(dir, "meta.json"))
	if err != nil {
		return shareMeta{}, false
	}
	if time.Since(info.ModTime()) >= shareStashTTL {
		_ = os.RemoveAll(dir)
		return shareMeta{}, false
	}
	raw, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	if err != nil {
		return shareMeta{}, false
	}
	var meta shareMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return shareMeta{}, false
	}
	return meta, true
}

// shareAllowed keeps a stash bound to the account that posted it. The id stays
// the capability for anonymous shares and for resumes without a session (see
// the resume page), but a different logged-in account never sees it.
func shareAllowed(r *http.Request, meta shareMeta) bool {
	if meta.OwnerID == "" {
		return true
	}
	sess, ok := auth.From(r.Context())
	return !ok || sess.User.ID == meta.OwnerID
}

// shareTarget is the PWA share-target fallback: the payload is parked for the
// resume page instead of being dropped.
func (s *Server) shareTarget(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, shareStashLimit+(1<<20))
	err := r.ParseMultipartForm(4 << 20)
	// Text-only shares arrive as a plain form; their values are already parsed.
	if err != nil && !errors.Is(err, http.ErrNotMultipart) {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			s.fail(w, r, http.StatusRequestEntityTooLarge, "too_large", "shared content too large")
			return
		}
		s.fail(w, r, http.StatusBadRequest, "invalid_multipart", "expected a multipart share form")
		return
	}
	files := []*multipart.FileHeader(nil)
	if r.MultipartForm != nil {
		files = r.MultipartForm.File["media"]
	}
	if len(files) > maxShareFiles {
		s.fail(w, r, http.StatusBadRequest, "too_many_files", "too many shared files")
		return
	}
	s.cleanupPending()
	if s.pendingBytes() >= sharePendingLimit {
		s.fail(w, r, http.StatusInsufficientStorage, "storage_full", "shared storage full")
		return
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		s.internal(w, r, err)
		return
	}
	id := base64.RawURLEncoding.EncodeToString(raw)
	dir := s.shareDir(id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		s.internal(w, r, err)
		return
	}
	meta := shareMeta{
		Title: r.FormValue("title"),
		Text:  r.FormValue("text"),
		URL:   r.FormValue("url"),
	}
	if sess, ok := auth.From(r.Context()); ok {
		meta.OwnerID = sess.User.ID
	}
	for i, header := range files {
		src, err := header.Open()
		if err != nil {
			_ = os.RemoveAll(dir)
			s.internal(w, r, err)
			return
		}
		dst, err := os.OpenFile(filepath.Join(dir, strconv.Itoa(i)), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
		if err != nil {
			src.Close()
			_ = os.RemoveAll(dir)
			s.internal(w, r, err)
			return
		}
		n, copyErr := io.Copy(dst, io.LimitReader(src, shareStashLimit))
		src.Close()
		closeErr := dst.Close()
		if copyErr != nil || closeErr != nil {
			_ = os.RemoveAll(dir)
			s.internal(w, r, errors.Join(copyErr, closeErr))
			return
		}
		meta.Files = append(meta.Files, shareFile{
			Name: filepath.Base(header.Filename),
			Type: header.Header.Get("Content-Type"),
			Size: n,
		})
	}
	metaRaw, err := json.Marshal(meta)
	if err != nil {
		_ = os.RemoveAll(dir)
		s.internal(w, r, err)
		return
	}
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), metaRaw, 0o600); err != nil {
		_ = os.RemoveAll(dir)
		s.internal(w, r, err)
		return
	}
	http.Redirect(w, r, "/share/resume/"+id, http.StatusSeeOther)
}

// shareResume is the same-origin page that imports a stash into IndexedDB.
// It is static HTML; the id comes from the URL and is read by the script.
func (s *Server) shareResume(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, shareResumeHTML)
}

func (s *Server) sharePendingMeta(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !shareIDPattern.MatchString(id) {
		s.notFound(w, r)
		return
	}
	meta, ok := s.liveShare(id)
	if !ok || !shareAllowed(r, meta) {
		s.notFound(w, r)
		return
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(raw)
}

func (s *Server) sharePendingFile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	index, err := strconv.Atoi(r.PathValue("index"))
	if !shareIDPattern.MatchString(id) || err != nil || index < 0 || index >= maxShareFiles {
		s.notFound(w, r)
		return
	}
	meta, ok := s.liveShare(id)
	if !ok || index >= len(meta.Files) || !shareAllowed(r, meta) {
		s.notFound(w, r)
		return
	}
	f, err := os.Open(filepath.Join(s.shareDir(id), strconv.Itoa(index)))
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
	// Only the types the share target is meant for are served inline under
	// the app's origin; everything else is a download.
	file := meta.Files[index]
	contentType, disposition := "application/octet-stream", "attachment"
	if parsed, _, err := mime.ParseMediaType(file.Type); err == nil {
		switch parsed {
		case "image/jpeg", "image/png", "image/gif", "image/webp",
			"audio/mpeg", "audio/ogg", "audio/wav", "text/plain":
			contentType, disposition = parsed, "inline"
		}
	}
	// The name is client-supplied: only the sanitized media type form is used.
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": file.Name}))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, file.Name, info.ModTime(), f)
}

func (s *Server) sharePendingDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !shareIDPattern.MatchString(id) {
		s.notFound(w, r)
		return
	}
	// The id is the capability; deleting an unknown stash is not an error.
	if meta, ok := s.liveShare(id); ok && !shareAllowed(r, meta) {
		s.notFound(w, r)
		return
	}
	if err := os.RemoveAll(s.shareDir(id)); err != nil {
		s.internal(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

const shareResumeHTML = `<!doctype html>
<html lang="de">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow">
<title>Geteilte Inhalte übernehmen – Ideas</title>
<style>
html,body{margin:0;height:100%;background:#14161a;color:#f2f3f5;font:14px/1.4 system-ui,sans-serif}
main{display:grid;place-items:center;height:100%;padding:16px;box-sizing:border-box;text-align:center}
p{max-width:32em}
a{color:#8ab4ff}
</style>
</head>
<body>
<main>
<div>
<h1>Geteilte Inhalte</h1>
<p id="status" role="status" aria-live="polite">Inhalte werden übernommen …</p>
<p><a href="/">Zur App</a></p>
</div>
</main>
<script src="/share-resume.js"></script>
</body>
</html>
`
