package api

import (
	"fmt"
	"net/http"

	"github.com/reisinger-pictures/ideas/backend/internal/ai"
	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

// aiKinds are the text kinds the adapter can produce for an idea.
var aiKinds = map[string]bool{
	"title": true, "tags": true, "summary": true, "presentation": true, "variants": true,
}

type aiRequest struct {
	Kind string `json:"kind"`
}

// requestAI enqueues one text generation for the current idea revision.
// Without a configured adapter the request is refused; there is no fallback.
func (s *Server) requestAI(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	ideaID := r.PathValue("id")
	if !s.cfg.AI.Enabled() {
		s.fail(w, r, http.StatusServiceUnavailable, "ai_disabled", "AI is not configured")
		return
	}
	var req aiRequest
	if !s.decode(w, r, &req) {
		return
	}
	if req.Kind == "" {
		req.Kind = "variants"
	}
	if !aiKinds[req.Kind] {
		s.fail(w, r, http.StatusBadRequest, "invalid_kind", "unknown AI result kind")
		return
	}
	// Only the owner may spend AI requests on an idea; readers get the same
	// 404 as for the idea itself.
	if _, err := s.store.GetIdea(r.Context(), user.ID, ideaID); err != nil {
		s.failStore(w, r, err)
		return
	}
	revision, err := s.store.IdeaRevision(r.Context(), ideaID)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	payload := ai.JobPayload{IdeaID: ideaID, Revision: revision, Kind: req.Kind}
	key := fmt.Sprintf("ai:%s:%s:%d", ideaID, req.Kind, revision)
	job, err := s.store.EnqueueJob(r.Context(), user.ID, "ai-variant", key, payload)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	// A finished or failed job keeps its dedupe key; a new request must run
	// again instead of returning the old job forever.
	if job.Status == "done" || job.Status == "failed" {
		job, err = s.store.EnqueueJob(r.Context(), user.ID, "ai-variant", key+":"+store.NewID("again_"), payload)
		if err != nil {
			s.internal(w, r, err)
			return
		}
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job": job})
}

// getJob returns the state of one background job of the signed-in account.
// The payload stays private; the answer carries status and last error only.
func (s *Server) getJob(w http.ResponseWriter, r *http.Request) {
	job, err := s.store.Job(r.Context(), session(r).User.ID, r.PathValue("id"))
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"job": job})
}
