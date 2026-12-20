package api

import (
	"bytes"
	"html/template"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/reisinger-pictures/ideas/backend/internal/publication"
)

const pubCookieName = "ideas_pub_access"

type pubAccess struct {
	PublicationID string `json:"p"`
	Expires       int64  `json:"e"`
}

func (s *Server) unlocked(r *http.Request, publicationID string) bool {
	var v pubAccess
	if err := s.auth.Unseal(r, pubCookieName, &v); err != nil {
		return false
	}
	return v.PublicationID == publicationID && time.Now().Unix() < v.Expires
}

func (s *Server) setUnlocked(w http.ResponseWriter, publicationID string) error {
	sealed, err := s.auth.Seal(pubAccess{PublicationID: publicationID, Expires: time.Now().Add(time.Hour).Unix()})
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name: pubCookieName, Value: sealed, Path: "/p/", HttpOnly: true,
		Secure: s.cfg.CookiesSecure(), SameSite: http.SameSiteLaxMode, MaxAge: 3600,
	})
	return nil
}

type pageView struct {
	Title string
	// Template is the normalized layout name; the page styles it.
	Template string
	Intro    string
	Outro    string
	PDFURL   string
	Sections []sectionView
}

type sectionView struct {
	Title  string
	Blocks []blockView
}

type blockView struct {
	Kind string
	Text string
	// Alt is the alternative text of an image. A caption already describes
	// the picture, so the alt stays empty then and only one of both is read.
	Alt      string
	ImageURL string
}

type unlockView struct {
	Token string
	Error string
}

func (s *Server) publicPage(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	p, snap, err := s.pub.Resolve(r.Context(), token)
	if err != nil {
		s.publicNotFound(w, r)
		return
	}
	if p.PasswordHash != "" && !s.unlocked(r, p.ID) {
		s.render(w, s.unlockTmpl, http.StatusOK, unlockView{Token: token})
		return
	}
	escaped := url.PathEscape(token)
	view := pageViewFor(snap,
		func(assetID string) string { return "/p/" + escaped + "/media/" + url.PathEscape(assetID) },
		"/p/"+escaped+"/pdf")
	s.render(w, s.publicTmpl, http.StatusOK, view)
}

// pageViewFor maps a snapshot to the guest page model. The two URL callbacks
// are the only difference between the public page and the owner preview.
func pageViewFor(snap publication.Snapshot, mediaURL func(assetID string) string, pdfURL string) pageView {
	view := pageView{
		Title:    snap.Title,
		Template: templateName(snap.Template),
		Intro:    snap.Intro,
		Outro:    snap.Outro,
		PDFURL:   pdfURL,
	}
	for _, sec := range snap.Sections {
		sv := sectionView{Title: sec.Title}
		for _, b := range sec.Blocks {
			switch b.Kind {
			case "text":
				if strings.TrimSpace(b.Text) != "" {
					sv.Blocks = append(sv.Blocks, blockView{Kind: "text", Text: b.Text})
				}
			case "image":
				if b.AssetID == "" {
					continue
				}
				alt := "Foto aus dem Moodboard"
				if strings.TrimSpace(b.Text) != "" {
					// The caption under the image already says the same.
					alt = ""
				}
				sv.Blocks = append(sv.Blocks, blockView{
					Kind:     "image",
					Text:     b.Text,
					Alt:      alt,
					ImageURL: mediaURL(b.AssetID),
				})
			}
		}
		view.Sections = append(view.Sections, sv)
	}
	return view
}

// templateName keeps the known board templates and falls back to the hero
// layout, so a stored value never becomes an arbitrary CSS class.
func templateName(template string) string {
	switch template {
	case "pairs", "quiet":
		return template
	default:
		return "hero"
	}
}

// Password guessing against a guest link is bounded per publication and
// client address: 10 tries per 15 minutes, then a short lockout. The counters
// live in memory; a restart clears them, which is fine for a soft limit.
const (
	unlockLimit  = 10
	unlockWindow = 15 * time.Minute
)

type unlockBucket struct {
	count int
	reset time.Time
}

func clientHost(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// allowUnlock counts one attempt and reports whether it may run bcrypt.
func (s *Server) allowUnlock(publicationID, host string) bool {
	key := publicationID + "|" + host
	now := time.Now()
	s.unlockMu.Lock()
	defer s.unlockMu.Unlock()
	if s.unlockAttempts == nil {
		s.unlockAttempts = map[string]unlockBucket{}
	}
	b := s.unlockAttempts[key]
	if now.After(b.reset) {
		b = unlockBucket{reset: now.Add(unlockWindow)}
	}
	if b.count >= unlockLimit {
		s.unlockAttempts[key] = b
		return false
	}
	b.count++
	s.unlockAttempts[key] = b
	if len(s.unlockAttempts) > 4096 {
		for k, v := range s.unlockAttempts {
			if now.After(v.reset) {
				delete(s.unlockAttempts, k)
			}
		}
	}
	return true
}

func (s *Server) resetUnlock(publicationID, host string) {
	s.unlockMu.Lock()
	delete(s.unlockAttempts, publicationID+"|"+host)
	s.unlockMu.Unlock()
}

func (s *Server) publicUnlock(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_form", "invalid form")
		return
	}
	p, _, err := s.pub.Resolve(r.Context(), token)
	if err != nil {
		s.publicNotFound(w, r)
		return
	}
	if p.PasswordHash == "" {
		http.Redirect(w, r, "/p/"+token, http.StatusSeeOther)
		return
	}
	host := clientHost(r)
	if !s.allowUnlock(p.ID, host) {
		s.render(w, s.unlockTmpl, http.StatusTooManyRequests, unlockView{Token: token, Error: "Zu viele Versuche. Bitte später erneut versuchen."})
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(p.PasswordHash), []byte(r.PostFormValue("password"))) != nil {
		s.render(w, s.unlockTmpl, http.StatusUnauthorized, unlockView{Token: token, Error: "Das Passwort ist nicht korrekt."})
		return
	}
	s.resetUnlock(p.ID, host)
	if err := s.setUnlocked(w, p.ID); err != nil {
		s.internal(w, r, err)
		return
	}
	http.Redirect(w, r, "/p/"+token, http.StatusSeeOther)
}

func (s *Server) publicMedia(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	assetID := r.PathValue("assetID")
	p, _, err := s.pub.Resolve(r.Context(), token)
	if err != nil {
		s.publicNotFound(w, r)
		return
	}
	if p.PasswordHash != "" && !s.unlocked(r, p.ID) {
		s.fail(w, r, http.StatusForbidden, "locked", "this publication is locked")
		return
	}
	derivative, err := s.store.PublicationAsset(r.Context(), p.ID, assetID)
	if err != nil {
		s.publicNotFound(w, r)
		return
	}
	// Recheck after the token lookup: an asset may have been marked red in the
	// meantime.
	if blocked, err := s.store.PublicationBlocked(r.Context(), p.ID); err != nil || blocked {
		s.publicNotFound(w, r)
		return
	}
	path, err := s.pub.MediaPath(p.ID, derivative)
	if err != nil {
		s.publicNotFound(w, r)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		s.publicNotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		s.internal(w, r, err)
		return
	}
	name := filepath.Base(derivative)
	ct := mime.TypeByExtension(filepath.Ext(name))
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", `inline; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, name, info.ModTime(), f)
}

func (s *Server) publicPDF(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	p, snap, err := s.pub.Resolve(r.Context(), token)
	if err != nil {
		s.publicNotFound(w, r)
		return
	}
	if p.PasswordHash != "" && !s.unlocked(r, p.ID) {
		s.fail(w, r, http.StatusForbidden, "locked", "this publication is locked")
		return
	}
	if blocked, err := s.store.PublicationBlocked(r.Context(), p.ID); err != nil || blocked {
		s.publicNotFound(w, r)
		return
	}
	data, err := s.pub.PDF(r.Context(), p, snap)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	writePDF(w, data)
}

// shareTarget lives in share.go: it stashes the payload for the resume page.

func (s *Server) render(w http.ResponseWriter, tmpl *template.Template, status int, data any) {
	if tmpl == nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		s.logger.Error("render page", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) publicNotFound(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write([]byte(notFoundHTML))
}
