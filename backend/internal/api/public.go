package api

import (
	"bytes"
	"html/template"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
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
		Secure: s.cfg.SecureCookies, SameSite: http.SameSiteLaxMode, MaxAge: 3600,
	})
	return nil
}

type pageView struct {
	Title    string
	Token    string
	Sections []sectionView
}

type sectionView struct {
	Title  string
	Blocks []blockView
}

type blockView struct {
	Kind     string
	Text     string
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
	view := pageView{Title: snap.Title, Token: token}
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
				sv.Blocks = append(sv.Blocks, blockView{
					Kind:     "image",
					Text:     b.Text,
					ImageURL: "/p/" + url.PathEscape(token) + "/media/" + url.PathEscape(b.AssetID),
				})
			}
		}
		view.Sections = append(view.Sections, sv)
	}
	s.render(w, s.publicTmpl, http.StatusOK, view)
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
	if bcrypt.CompareHashAndPassword([]byte(p.PasswordHash), []byte(r.PostFormValue("password"))) != nil {
		s.render(w, s.unlockTmpl, http.StatusUnauthorized, unlockView{Token: token, Error: "Das Passwort ist nicht korrekt."})
		return
	}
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

// shareTarget is the PWA share-target fallback: the shared payload lands in
// the app as a pending capture.
func (s *Server) shareTarget(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	_ = r.ParseForm()
	http.Redirect(w, r, "/?share=pending", http.StatusSeeOther)
}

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
