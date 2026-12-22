package api

import (
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/reisinger-pictures/ideas/backend/internal/auth"
)

// capturePage is the server-rendered quick capture form. The browser
// extension and the native share helper only open it with prefilled query
// values; saving happens through the signed-in session of the browser, so
// both paths respect the account separation of the browser profile.
type capturePage struct {
	CSRF  string
	Title string
	Text  string
	URL   string
	Error string
}

const capturePageHTML = `<!doctype html>
<html lang="de">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow">
<title>Schnellerfassung – Ideen</title>
<style>` + sharedCSS + `
form.capture { max-width: 560px; margin: 8vh auto 0; background: var(--card); border: 1px solid var(--line); border-radius: 12px; padding: 24px; }
form.capture h1 { font-size: 1.3rem; margin: 0 0 4px; }
form.capture .meta { color: var(--muted); font-size: 0.9rem; margin: 0 0 16px; }
form.capture label { display: block; margin: 14px 0 6px; font-size: 0.92rem; }
form.capture input, form.capture textarea { width: 100%; padding: 10px 12px; font: inherit; border: 1px solid var(--line); border-radius: 8px; background: var(--bg); color: var(--fg); }
form.capture button { margin-top: 16px; padding: 10px 16px; font: inherit; border: 0; border-radius: 8px; background: var(--fg); color: var(--bg); cursor: pointer; }
form.capture .error { color: var(--danger); margin: 12px 0 0; }
form.capture a { color: inherit; }
</style>
</head>
<body>
<main>
<form class="capture" method="post" action="/capture">
<h1>Schnellerfassung</h1>
<p class="meta">Neue Idee in Ideas anlegen. Bilder werden hier nicht übertragen.</p>
<input type="hidden" name="csrf" value="{{.CSRF}}">
<label for="capture-title">Titel</label>
<input id="capture-title" name="title" value="{{.Title}}" maxlength="300" autocomplete="off">
<label for="capture-text">Text</label>
<textarea id="capture-text" name="text" rows="8" autofocus>{{.Text}}</textarea>
<label for="capture-url">Link</label>
<input id="capture-url" name="url" value="{{.URL}}" inputmode="url" autocomplete="off">
{{if .Error}}<p class="error" role="alert">{{.Error}}</p>{{end}}
{{if .CSRF}}<button type="submit">Idee speichern</button>{{else}}<p class="meta"><a href="/auth/login">Jetzt anmelden</a></p>{{end}}
<p class="meta"><a href="/">Zur App</a></p>
</form>
</main>
</body>
</html>
`

// captureForm serves and saves the quick capture page. It is an HTML form, so
// the CSRF token travels in the form body instead of the X-CSRF-Token header;
// the Origin check is the same as for every other browser mutation.
func (s *Server) captureForm(w http.ResponseWriter, r *http.Request) {
	sess, ok := auth.From(r.Context())
	if !ok {
		// Expired session: keep the prefilled content and offer sign-in
		// instead of a bare English "unauthorized".
		page := capturePage{
			Title: strings.TrimSpace(r.URL.Query().Get("title")),
			Text:  r.URL.Query().Get("text"),
			URL:   strings.TrimSpace(r.URL.Query().Get("url")),
			Error: "Die Sitzung ist abgelaufen. Bitte anmelden und den Text erneut senden.",
		}
		if r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
			if err := r.ParseForm(); err == nil {
				page.Title = strings.TrimSpace(r.FormValue("title"))
				page.Text = r.FormValue("text")
				page.URL = strings.TrimSpace(r.FormValue("url"))
			}
		}
		s.renderCapture(w, http.StatusUnauthorized, page)
		return
	}
	page := capturePage{CSRF: sess.CSRF}
	switch r.Method {
	case http.MethodGet:
		page.Title = strings.TrimSpace(r.URL.Query().Get("title"))
		page.Text = r.URL.Query().Get("text")
		page.URL = strings.TrimSpace(r.URL.Query().Get("url"))
	case http.MethodPost:
		if !s.auth.OriginAllowed(r) {
			s.fail(w, r, http.StatusForbidden, "origin_not_allowed", "origin not allowed")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "invalid form", http.StatusBadRequest)
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.FormValue("csrf")), []byte(sess.CSRF)) != 1 {
			page.Error = "Die Sitzung ist abgelaufen. Bitte anmelden und den Text erneut senden."
			s.renderCapture(w, http.StatusForbidden, page)
			return
		}
		page.Title = strings.TrimSpace(r.FormValue("title"))
		page.Text = r.FormValue("text")
		page.URL = strings.TrimSpace(r.FormValue("url"))
		body := captureBody(page.Text, page.URL)
		if strings.TrimSpace(body) == "" {
			page.Error = "Bitte Text oder Link eingeben."
			break
		}
		title := page.Title
		if title == "" {
			title = captureTitle(body)
		}
		if len([]rune(title)) > 300 || len([]rune(body)) > 200_000 {
			page.Error = "Der Text ist zu lang."
			break
		}
		if _, err := s.store.CreateIdea(r.Context(), sess.User.ID, title, body, ""); err != nil {
			s.internal(w, r, err)
			return
		}
		http.Redirect(w, r, "/?captured=1", http.StatusSeeOther)
		return
	default:
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.captureTmpl == nil {
		http.Error(w, "capture page unavailable", http.StatusInternalServerError)
		return
	}
	s.renderCapture(w, http.StatusOK, page)
}

// renderCapture writes the quick capture page with its status. An empty CSRF
// marks an expired session: the page then offers a sign-in link instead of a
// submit button that cannot succeed.
func (s *Server) renderCapture(w http.ResponseWriter, status int, page capturePage) {
	if s.captureTmpl == nil {
		http.Error(w, "capture page unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := s.captureTmpl.Execute(w, page); err != nil {
		s.logger.Error("render capture page", "err", err)
	}
}

// captureBody joins the free text and the link the way the form shows them.
func captureBody(text, link string) string {
	text = strings.TrimRight(text, "\n")
	switch {
	case link == "":
		return text
	case text == "":
		return link
	default:
		return text + "\n\n" + link
	}
}

// captureTitle derives a short title from the first line when none was given.
func captureTitle(body string) string {
	line := strings.TrimSpace(strings.SplitN(body, "\n", 2)[0])
	runes := []rune(line)
	if len(runes) > 80 {
		runes = runes[:80]
	}
	return string(runes)
}
