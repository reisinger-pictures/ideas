package api

import (
	"errors"
	"io"
	"net/http"

	"github.com/reisinger-pictures/ideas/backend/internal/mcp"
)

// mcpEndpoint speaks the read-only MCP contract over JSON-RPC 2.0. The
// session middleware and require() already authenticated the account and
// checked the CSRF header; the account id is the only scope the handler gets.
func (s *Server) mcpEndpoint(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	r.Body = http.MaxBytesReader(w, r.Body, mcp.MaxRequestBytes)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			s.fail(w, r, http.StatusRequestEntityTooLarge, "too_large", "request body too large")
			return
		}
		s.fail(w, r, http.StatusBadRequest, "invalid_body", "could not read the request body")
		return
	}
	reply, ok := s.mcp.Handle(r.Context(), user.ID, raw)
	if !ok {
		// A JSON-RPC notification has no response body.
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(reply)
}
