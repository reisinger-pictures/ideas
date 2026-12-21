package api

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/reisinger-pictures/ideas/backend/internal/ai"
	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

// aiKinds are the text kinds the adapter can produce for an idea.
var aiKinds = map[string]bool{
	"title": true, "tags": true, "summary": true, "presentation": true, "variants": true,
}

// aiJobKind is the job kind of AI text generation. Quotas count per account
// over this kind only.
const aiJobKind = "ai-variant"

// aiWindow is the rolling window of the per-account request limit.
const aiWindow = time.Hour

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
	revision, err := s.store.IdeaRevision(r.Context(), user.ID, ideaID)
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	payload := ai.JobPayload{IdeaID: ideaID, Revision: revision, Kind: req.Kind}
	key := fmt.Sprintf("ai:%s:%s:%d", ideaID, req.Kind, revision)

	// A repeated request for work that is still queued returns that job and
	// costs no provider call, so it stays idempotent even at the quota.
	if job, err := s.store.OpenJobByDedupe(r.Context(), user.ID, key); err == nil {
		s.auditAIJob(user.ID, job.ID, req.Kind)
		writeJSON(w, http.StatusAccepted, map[string]any{"job": job})
		return
	} else if !errors.Is(err, store.ErrNotFound) {
		s.internal(w, r, err)
		return
	}

	if !s.allowAIRequest(w, r, user.ID) {
		return
	}
	job, err := s.store.EnqueueJob(r.Context(), user.ID, aiJobKind, key, payload)
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	// A finished or failed job keeps its dedupe key; a new request must run
	// again instead of returning the old job forever. The quota above covers
	// this path too, because it runs before either enqueue.
	if job.Status == "done" || job.Status == "failed" {
		job, err = s.store.EnqueueJob(r.Context(), user.ID, aiJobKind, key+":"+store.NewID("again_"), payload)
		if err != nil {
			s.failStore(w, r, err)
			return
		}
	}
	s.auditAIJob(user.ID, job.ID, req.Kind)
	writeJSON(w, http.StatusAccepted, map[string]any{"job": job})
}

// allowAIRequest enforces the per-account AI limits before new work is
// queued. It answers 429 with a Retry-After hint and reports false then.
func (s *Server) allowAIRequest(w http.ResponseWriter, r *http.Request, ownerID string) bool {
	ctx := r.Context()
	if max := s.cfg.AI.MaxPendingPerUser; max > 0 {
		open, err := s.store.CountOpenJobs(ctx, ownerID, aiJobKind)
		if err != nil {
			s.internal(w, r, err)
			return false
		}
		if open >= max {
			// A running job frees its slot when it finishes, which is not
			// predictable: a minute is an honest short hint.
			s.aiQuotaExceeded(w, r, time.Minute)
			return false
		}
	}
	if perHour := s.cfg.AI.RequestsPerHour; perHour > 0 {
		count, oldest, err := s.store.CountJobsSince(ctx, ownerID, aiJobKind, time.Now().Add(-aiWindow))
		if err != nil {
			s.internal(w, r, err)
			return false
		}
		if count >= perHour {
			s.aiQuotaExceeded(w, r, aiWindow-time.Since(oldest))
			return false
		}
	}
	return true
}

// aiQuotaExceeded answers 429 with the machine-readable code and a Retry-After
// hint in whole seconds.
func (s *Server) aiQuotaExceeded(w http.ResponseWriter, r *http.Request, retry time.Duration) {
	secs := int(retry / time.Second)
	if retry%time.Second != 0 {
		secs++
	}
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	s.fail(w, r, http.StatusTooManyRequests, "ai_quota_exceeded", "AI request limit reached, retry later")
}

// auditAIJob records one accepted AI request: who, which job and which result
// kind. The prompt and the idea text never reach the log.
func (s *Server) auditAIJob(ownerID, jobID, kind string) {
	s.logger.Info("ai job accepted", "owner_id", ownerID, "job_id", jobID, "kind", kind)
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
