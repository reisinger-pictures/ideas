// Package api wires the HTTP surface: JSON endpoints under /api, the auth
// routes, the public share pages and the static Rune output.
package api

import (
	"context"
	"html/template"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/reisinger-pictures/ideas/backend/internal/auth"
	"github.com/reisinger-pictures/ideas/backend/internal/config"
	"github.com/reisinger-pictures/ideas/backend/internal/mcp"
	"github.com/reisinger-pictures/ideas/backend/internal/media"
	"github.com/reisinger-pictures/ideas/backend/internal/portal"
	"github.com/reisinger-pictures/ideas/backend/internal/publication"
	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

type Server struct {
	cfg    config.Config
	store  *store.Store
	auth   *auth.Manager
	media  *media.Importer
	pub    *publication.Service
	portal *portal.Service
	mcp    *mcp.Handler
	logger *slog.Logger

	// Password attempts on guest publications, keyed by publication and
	// client address (see public.go).
	unlockMu       sync.Mutex
	unlockAttempts map[string]unlockBucket

	publicTmpl  *template.Template
	unlockTmpl  *template.Template
	inviteTmpl  *template.Template
	captureTmpl *template.Template
}

func New(cfg config.Config, st *store.Store, am *auth.Manager, im *media.Importer, pub *publication.Service, pt *portal.Service, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	s := &Server{
		cfg: cfg, store: st, auth: am, media: im, pub: pub,
		portal: pt, mcp: mcp.New(st), logger: logger,
	}
	s.cleanupPending()
	var err error
	s.publicTmpl, err = template.New("public").Parse(publicPageHTML)
	if err != nil {
		logger.Error("parse public template", "err", err)
	}
	s.unlockTmpl, err = template.New("unlock").Parse(unlockPageHTML)
	if err != nil {
		logger.Error("parse unlock template", "err", err)
	}
	s.inviteTmpl, err = template.New("invite").Parse(invitePageHTML)
	if err != nil {
		logger.Error("parse invite template", "err", err)
	}
	s.captureTmpl, err = template.New("capture").Parse(capturePageHTML)
	if err != nil {
		logger.Error("parse capture template", "err", err)
	}
	return s
}

// Routes builds the router. Go 1.22 method patterns keep the dispatch exact:
// the SPA fallback only ever sees paths that are not reserved.
func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", s.healthz)

	mux.HandleFunc("GET /api/me", s.require(s.me))

	mux.HandleFunc("GET /auth/login", s.auth.Login)
	mux.HandleFunc("GET /auth/callback", s.auth.Callback)
	// GET /auth/logout stays for plain link navigation and is deliberately
	// unguarded: a cross-site logout can only end the victim's session, never
	// act with it. The POST variant below is origin-checked, and the session
	// cookie is HttpOnly, SameSite=Lax and Secure in production.
	mux.HandleFunc("GET /auth/logout", s.auth.Logout)
	mux.HandleFunc("POST /auth/logout", s.originOnly(s.auth.Logout))
	mux.HandleFunc("POST /auth/test-login", s.originOnly(s.auth.TestLogin))

	mux.HandleFunc("GET /api/ideas", s.require(s.listIdeas))
	mux.HandleFunc("GET /api/ideas/shared", s.require(s.listSharedIdeas))
	mux.HandleFunc("POST /api/ideas", s.require(s.createIdea))
	mux.HandleFunc("GET /api/ideas/{id}", s.require(s.getIdea))
	mux.HandleFunc("PATCH /api/ideas/{id}", s.require(s.patchIdea))
	mux.HandleFunc("DELETE /api/ideas/{id}", s.require(s.deleteIdea))
	mux.HandleFunc("POST /api/ideas/{id}/assets", s.require(s.uploadAsset))
	mux.HandleFunc("POST /api/ideas/{id}/assets/{assetID}/comment", s.require(s.commentAsset))
	mux.HandleFunc("POST /api/ideas/{id}/assets/{assetID}/transcribe", s.require(s.transcribeAsset))
	mux.HandleFunc("POST /api/ideas/{id}/ai", s.require(s.requestAI))
	mux.HandleFunc("GET /api/jobs/{id}", s.require(s.getJob))
	mux.HandleFunc("POST /api/directing-plans", s.require(s.createDirectingPlan))
	mux.HandleFunc("POST /api/ideas/{id}/tags", s.require(s.setTags))
	mux.HandleFunc("POST /api/ideas/{id}/grants", s.require(s.createGrant))
	mux.HandleFunc("GET /api/ideas/{id}/grants", s.require(s.listGrants))
	mux.HandleFunc("DELETE /api/ideas/{id}/grants/{userID}", s.require(s.revokeGrant))
	mux.HandleFunc("GET /api/ideas/{id}/comments", s.require(s.listIdeaComments))
	mux.HandleFunc("POST /api/ideas/{id}/comments", s.require(s.addIdeaComment))
	mux.HandleFunc("POST /api/ideas/{id}/person-links", s.require(s.addPersonLink))
	mux.HandleFunc("GET /api/ideas/{id}/prep", s.require(s.listPrep))
	mux.HandleFunc("POST /api/ideas/{id}/prep", s.require(s.createPrep))
	mux.HandleFunc("PATCH /api/ideas/{id}/prep/{itemID}", s.require(s.updatePrep))
	mux.HandleFunc("DELETE /api/ideas/{id}/prep/{itemID}", s.require(s.deletePrep))
	mux.HandleFunc("GET /api/ideas/{id}/prep/shopping.pdf", s.require(s.shoppingPDF))
	mux.HandleFunc("GET /api/ideas/{id}/link-import", s.require(s.getLinkImport))
	mux.HandleFunc("POST /api/ideas/{id}/link-import", s.require(s.startLinkImport))
	mux.HandleFunc("POST /api/ideas/{id}/link-candidates/import", s.require(s.importLinkCandidates))
	mux.HandleFunc("POST /api/ideas/{id}/link-candidates/dismiss", s.require(s.dismissLinkCandidates))
	mux.HandleFunc("GET /api/link-candidates/{id}/preview", s.require(s.previewLinkCandidate))
	mux.HandleFunc("POST /api/ideas/{id}/collections", s.require(s.createCollection))
	mux.HandleFunc("GET /api/ideas/{id}/collections", s.require(s.listCollections))
	mux.HandleFunc("DELETE /api/collections/{id}", s.require(s.deleteCollection))
	mux.HandleFunc("GET /api/assets/{id}/preview", s.require(s.assetPreview))
	mux.HandleFunc("GET /api/assets/{id}/original", s.require(s.assetOriginal))
	mux.HandleFunc("POST /api/assets/{id}/yellow-approval", s.require(s.approveYellow))
	mux.HandleFunc("DELETE /api/assets/{id}", s.require(s.deleteAsset))
	mux.HandleFunc("GET /api/visual-index", s.require(s.visualIndex))
	mux.HandleFunc("GET /api/visual-search", s.require(s.visualSearch))
	mux.HandleFunc("GET /api/duplicates", s.require(s.duplicateSuggestions))
	mux.HandleFunc("GET /api/tags", s.require(s.listTags))

	mux.HandleFunc("GET /api/shootings", s.require(s.listShootings))
	mux.HandleFunc("POST /api/shootings", s.require(s.createShooting))
	mux.HandleFunc("DELETE /api/shootings/{id}", s.require(s.deleteShooting))
	mux.HandleFunc("POST /api/ideas/{id}/shootings", s.require(s.linkShooting))
	mux.HandleFunc("DELETE /api/ideas/{id}/shootings/{shootingID}", s.require(s.unlinkShooting))
	mux.HandleFunc("POST /api/ideas/{id}/finished-assets", s.require(s.linkFinishedAsset))
	mux.HandleFunc("DELETE /api/ideas/{id}/finished-assets/{assetID}", s.require(s.unlinkFinishedAsset))
	mux.HandleFunc("POST /api/ideas/{id}/handoffs", s.require(s.createHandoff))
	mux.HandleFunc("GET /api/ideas/{id}/handoffs", s.require(s.listHandoffs))
	mux.HandleFunc("POST /api/handoffs/{id}/deliver", s.require(s.deliverHandoff))

	mux.HandleFunc("GET /api/layout", s.require(s.getLayout))
	mux.HandleFunc("PUT /api/layout", s.require(s.putLayout))
	mux.HandleFunc("GET /api/branding", s.require(s.getBranding))
	mux.HandleFunc("PUT /api/branding", s.require(s.putBranding))

	mux.HandleFunc("POST /api/boards", s.require(s.createBoard))
	mux.HandleFunc("GET /api/boards", s.require(s.listBoards))
	mux.HandleFunc("GET /api/boards/{id}", s.require(s.getBoard))
	mux.HandleFunc("PUT /api/boards/{id}", s.require(s.putBoard))
	mux.HandleFunc("DELETE /api/boards/{id}", s.require(s.deleteBoard))
	mux.HandleFunc("GET /api/boards/{id}/publication-preview", s.require(s.previewBoard))
	mux.HandleFunc("GET /api/boards/{id}/publication-preview.pdf", s.require(s.previewBoardPDF))
	mux.HandleFunc("POST /api/boards/{id}/publications", s.require(s.publishBoard))
	mux.HandleFunc("GET /api/boards/{id}/publications", s.require(s.listPublications))
	mux.HandleFunc("POST /api/publications/{id}/revoke", s.require(s.revokePublication))
	mux.HandleFunc("GET /api/publications/{id}/pdf", s.require(s.publicationPDF))
	mux.HandleFunc("POST /api/publications/{id}/invitations", s.require(s.createInvitation))
	mux.HandleFunc("GET /api/publications/{id}/feedback", s.require(s.publicationFeedback))

	mux.HandleFunc("POST /mcp", s.require(s.mcpEndpoint))
	mux.HandleFunc("GET /capture", s.captureForm)
	mux.HandleFunc("POST /capture", s.captureForm)

	mux.HandleFunc("GET /p/{token}", s.publicPage)
	mux.HandleFunc("POST /p/{token}/unlock", s.originOnly(s.publicUnlock))
	mux.HandleFunc("GET /p/{token}/media/{assetID}", s.publicMedia)
	mux.HandleFunc("GET /p/{token}/pdf", s.publicPDF)
	mux.HandleFunc("GET /i/{invite}", s.invitedPage)
	mux.HandleFunc("POST /i/{invite}/unlock", s.originOnly(s.invitedUnlock))
	mux.HandleFunc("GET /i/{invite}/media/{assetID}", s.invitedMedia)
	mux.HandleFunc("POST /i/{invite}/selections", s.originOnly(s.saveInvitationSelection))
	mux.HandleFunc("POST /share", s.originOnly(s.shareTarget))
	mux.HandleFunc("GET /share/resume/{id}", s.shareResume)
	mux.HandleFunc("GET /share/pending/{id}/meta", s.sharePendingMeta)
	mux.HandleFunc("GET /share/pending/{id}/files/{index}", s.sharePendingFile)
	mux.HandleFunc("DELETE /share/pending/{id}", s.sharePendingDelete)

	mux.Handle("/", s.staticHandler())

	return s.recoverer(s.logRequests(s.securityHeaders(s.auth.Middleware(mux))))
}

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	// The compose healthcheck must not stay green with a dead database.
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.store.DB.PingContext(ctx); err != nil {
		s.fail(w, r, http.StatusServiceUnavailable, "unavailable", "database unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	sess := session(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"user": map[string]string{
			"id":           sess.User.ID,
			"email":        sess.User.Email,
			"display_name": sess.User.DisplayName,
		},
		"csrf": sess.CSRF,
		// The frontend shows the AI card as unavailable instead of offering a
		// request that the server would refuse.
		"ai_enabled": s.cfg.AI.Enabled(),
	})
}

func session(r *http.Request) auth.Session {
	s, _ := auth.From(r.Context())
	return s
}

func isMutation(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	return true
}

// require enforces login, the CSRF header and a same-origin browser request
// for every mutation.
func (s *Server) require(h http.HandlerFunc) http.HandlerFunc {
	guarded := auth.Require(h)
	return func(w http.ResponseWriter, r *http.Request) {
		if isMutation(r) && !s.auth.OriginAllowed(r) {
			s.fail(w, r, http.StatusForbidden, "origin_not_allowed", "origin not allowed")
			return
		}
		guarded.ServeHTTP(w, r)
	}
}

// originOnly guards unauthenticated form posts (test login, unlock, share).
func (s *Server) originOnly(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if isMutation(r) && !s.auth.OriginAllowed(r) {
			s.fail(w, r, http.StatusForbidden, "origin_not_allowed", "origin not allowed")
			return
		}
		h(w, r)
	}
}

const contentSecurityPolicy = "default-src 'self'; img-src 'self' data: blob:; media-src 'self' blob:; " +
	"style-src 'self' 'unsafe-inline'; script-src 'self' 'wasm-unsafe-eval'; " +
	"connect-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Permissions-Policy", "camera=(), microphone=(self), geolocation=()")
		next.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(b)
	r.bytes += int64(n)
	return n, err
}

// redactedPath hides credentials that live in the path. The share token is a
// bearer secret: anyone who reads it in a log can open the publication.
func redactedPath(p string) string {
	parts := strings.Split(p, "/")
	if len(parts) > 2 && parts[1] == "p" && parts[2] != "" {
		parts[2] = "[token]"
	}
	// Share stashes are bearer capabilities too: /share/pending/{id}/… and
	// /share/resume/{id} must never reach a log verbatim.
	if len(parts) > 3 && parts[1] == "share" && (parts[2] == "pending" || parts[2] == "resume") && parts[3] != "" {
		parts[3] = "[token]"
	}
	// A personal invitation token is a bearer capability as well.
	if len(parts) > 2 && parts[1] == "i" && parts[2] != "" {
		parts[2] = "[token]"
	}
	return strings.Join(parts, "/")
}

// logRequests logs method, path, status, size and duration. Query strings,
// cookies, headers, bodies and share tokens are never logged.
func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		s.logger.Info("request",
			"method", r.Method,
			"path", redactedPath(r.URL.Path),
			"status", status,
			"bytes", rec.bytes,
			"duration", time.Since(start).Round(time.Millisecond).String(),
		)
	})
}

// recoverer keeps one broken handler from killing the process.
func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.logger.Error("handler crashed", "path", redactedPath(r.URL.Path), "reason", rec, "stack", string(debug.Stack()))
				s.fail(w, r, http.StatusInternalServerError, "internal", "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// staticHandler serves the built Rune output and falls back to index.html for
// client-side routes. Reserved prefixes are never handled by the SPA.
func (s *Server) staticHandler() http.Handler {
	root := s.cfg.WebDir
	files := http.FileServer(http.Dir(root))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.NotFound(w, r)
			return
		}
		cleaned := path.Clean(r.URL.Path)
		if reserved(cleaned) {
			s.notFound(w, r)
			return
		}
		if cleaned != "/" {
			full := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(cleaned, "/")))
			if info, err := os.Stat(full); err == nil && !info.IsDir() {
				if strings.HasPrefix(cleaned, "/assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				} else {
					w.Header().Set("Cache-Control", "no-cache")
				}
				files.ServeHTTP(w, r)
				return
			}
		}
		data, err := os.ReadFile(filepath.Join(root, "index.html"))
		if err != nil {
			http.Error(w, "app not built", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(data)
		}
	})
}

func reserved(p string) bool {
	for _, prefix := range []string{"/api", "/auth", "/capture", "/i", "/mcp", "/p", "/healthz", "/share"} {
		if p == prefix || strings.HasPrefix(p, prefix+"/") {
			return true
		}
	}
	return false
}
