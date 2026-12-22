package api

import (
	"bytes"
	"fmt"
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
	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

const (
	pubCookieName = "ideas_pub_access"
	// A personal invitation is a separate capability under /i/, so its
	// password unlock cookie is separate from the one of the share page.
	inviteCookieName = "ideas_invite_access"
)

type pubAccess struct {
	PublicationID string `json:"p"`
	Expires       int64  `json:"e"`
}

func (s *Server) unlockedCookie(r *http.Request, name, publicationID string) bool {
	var v pubAccess
	if err := s.auth.Unseal(r, name, &v); err != nil {
		return false
	}
	return v.PublicationID == publicationID && time.Now().Unix() < v.Expires
}

func (s *Server) setUnlockedCookie(w http.ResponseWriter, name, path, publicationID string) error {
	sealed, err := s.auth.Seal(pubAccess{PublicationID: publicationID, Expires: time.Now().Add(time.Hour).Unix()})
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: sealed, Path: path, HttpOnly: true,
		Secure: s.cfg.CookiesSecure(), SameSite: http.SameSiteLaxMode, MaxAge: 3600,
	})
	return nil
}

func (s *Server) unlocked(r *http.Request, publicationID string) bool {
	return s.unlockedCookie(r, pubCookieName, publicationID)
}

type pageView struct {
	Title string
	// Template is the normalized layout name; the page styles it.
	Template string
	// Brand, Tagline and Accent come from the organisation mark frozen in the
	// snapshot; empty fields render nothing.
	Brand   string
	Tagline string
	// Accent stays available for non-text decoration. AccentCSS holds the
	// contrast-checked text colours per colour scheme, so a light accent is
	// never used as ink where it would be unreadable.
	Accent    string
	AccentCSS template.CSS
	Intro     string
	Outro     string
	PDFURL    string
	Sections  []sectionView
	// Invite is set on a personal invitation page: the token every selection
	// form posts back to. The stand page leaves it empty.
	Invite string
	// Recipient is the owner's label of the invited guest.
	Recipient string
	// Favorites counts the guest's saved favourites for the summary line.
	Favorites int
	// Error is the German message of a rejected save, announced once.
	Error string
	// Status confirms a saved selection, announced politely.
	Status string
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
	// Selection state of the invited guest, empty on the public stand page.
	AssetID  string
	Favorite bool
	Note     string
	// NoteInvalid marks the note field of a rejected save, so the page can
	// point it at the German error message.
	NoteInvalid bool
	// Saved marks the picture whose selection was just stored; its status
	// line takes the focus.
	Saved bool
	// Number is the 1-based position of the picture on the page. It names a
	// picture without a caption, so labels stay distinct instead of every
	// one reading "Bild".
	Number int
}

type unlockView struct {
	// Action is the form target: the share page or the invitation page.
	Action string
	Error  string
}

func (s *Server) publicPage(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	p, snap, err := s.pub.Resolve(r.Context(), token)
	if err != nil {
		s.publicNotFound(w, r)
		return
	}
	if p.PasswordHash != "" && !s.unlocked(r, p.ID) {
		s.render(w, s.unlockTmpl, http.StatusOK, unlockView{Action: "/p/" + token + "/unlock"})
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
	if snap.Branding != nil {
		view.Brand = snap.Branding.Name
		view.Tagline = snap.Branding.Tagline
		if accentPattern.MatchString(snap.Branding.Accent) {
			view.Accent = snap.Branding.Accent
			view.AccentCSS = accentCSS(snap.Branding.Accent)
		}
	}
	images := 0
	for _, sec := range snap.Sections {
		sv := sectionView{Title: sec.Title}
		blocks := sec.Blocks
		for i := 0; i < len(blocks); i++ {
			b := blocks[i]
			switch b.Kind {
			case "text":
				if strings.TrimSpace(b.Text) != "" {
					sv.Blocks = append(sv.Blocks, blockView{Kind: "text", Text: b.Text})
				}
			case "image":
				if b.AssetID == "" {
					continue
				}
				if b.Display == "gallery" {
					// A gallery is a run of image blocks. Only its first picture
					// carries the caption, so a later caption starts a new
					// gallery: two galleries in one section keep their own text.
					j := i
					for j < len(blocks) && blocks[j].Kind == "image" && blocks[j].Display == "gallery" && blocks[j].AssetID != "" {
						j++
					}
					start := i
					for k := i + 1; k < j; k++ {
						if strings.TrimSpace(blocks[k].Text) != "" {
							appendGallery(&sv, blocks[start:k], mediaURL, &images)
							start = k
						}
					}
					appendGallery(&sv, blocks[start:j], mediaURL, &images)
					i = j - 1
					continue
				}
				images++
				alt := fmt.Sprintf("Bild %d im Moodboard", images)
				if strings.TrimSpace(b.Text) != "" {
					// The caption under the image already says the same.
					alt = ""
				}
				sv.Blocks = append(sv.Blocks, blockView{
					Kind:     "image",
					Text:     b.Text,
					Alt:      alt,
					ImageURL: mediaURL(b.AssetID),
					AssetID:  b.AssetID,
					Number:   images,
				})
			}
		}
		view.Sections = append(view.Sections, sv)
	}
	return view
}

// appendGallery adds the pictures of one gallery: the caption is the
// figcaption on the first picture only, while every other member carries it as
// alt text instead of being nameless. A gallery without a caption numbers its
// pictures so each one still has a meaningful alt text.
func appendGallery(sv *sectionView, pictures []publication.Block, mediaURL func(assetID string) string, images *int) {
	if len(pictures) == 0 {
		return
	}
	shared := strings.TrimSpace(pictures[0].Text)
	total := len(pictures)
	for k, picture := range pictures {
		*images++
		alt, caption := "", ""
		switch {
		case k == 0 && shared != "":
			caption = picture.Text
		case shared != "":
			alt = shared
		case total > 1:
			alt = fmt.Sprintf("Galeriebild %d von %d", k+1, total)
		default:
			alt = fmt.Sprintf("Bild %d im Moodboard", *images)
		}
		sv.Blocks = append(sv.Blocks, blockView{
			Kind:     "image",
			Text:     caption,
			Alt:      alt,
			ImageURL: mediaURL(picture.AssetID),
			AssetID:  picture.AssetID,
			Number:   *images,
		})
	}
}

// templateName keeps the known board templates and falls back to the hero
// layout, so a stored value never becomes an arbitrary CSS class.
func templateName(template string) string {
	switch template {
	case "pairs", "quiet", "mosaic":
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

// unlockPublication checks the password of one already resolved publication
// and sets the access cookie of its page family. On failure it renders the
// unlock page instead of redirecting.
func (s *Server) unlockPublication(w http.ResponseWriter, r *http.Request, p store.Publication, cookieName, cookiePath, action, redirect string) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_form", "invalid form")
		return
	}
	if p.PasswordHash == "" {
		http.Redirect(w, r, redirect, http.StatusSeeOther)
		return
	}
	host := clientHost(r)
	if !s.allowUnlock(p.ID, host) {
		s.render(w, s.unlockTmpl, http.StatusTooManyRequests, unlockView{Action: action, Error: "Zu viele Versuche. Bitte später erneut versuchen."})
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(p.PasswordHash), []byte(r.PostFormValue("password"))) != nil {
		s.render(w, s.unlockTmpl, http.StatusUnauthorized, unlockView{Action: action, Error: "Das Passwort ist nicht korrekt."})
		return
	}
	s.resetUnlock(p.ID, host)
	if err := s.setUnlockedCookie(w, cookieName, cookiePath, p.ID); err != nil {
		s.internal(w, r, err)
		return
	}
	http.Redirect(w, r, redirect, http.StatusSeeOther)
}

func (s *Server) publicUnlock(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	p, _, err := s.pub.Resolve(r.Context(), token)
	if err != nil {
		s.publicNotFound(w, r)
		return
	}
	s.unlockPublication(w, r, p, pubCookieName, "/p/", "/p/"+token+"/unlock", "/p/"+token)
}

// servePublicationMedia serves one frozen derivative of a resolved stand.
// Callers check the password of their page family first; the block status is
// checked again here after the lookup.
func (s *Server) servePublicationMedia(w http.ResponseWriter, r *http.Request, p store.Publication, assetID string) {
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

func (s *Server) publicMedia(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	p, _, err := s.pub.Resolve(r.Context(), token)
	if err != nil {
		s.publicNotFound(w, r)
		return
	}
	if p.PasswordHash != "" && !s.unlocked(r, p.ID) {
		s.fail(w, r, http.StatusForbidden, "locked", "this publication is locked")
		return
	}
	s.servePublicationMedia(w, r, p, r.PathValue("assetID"))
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
