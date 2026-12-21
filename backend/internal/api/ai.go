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
	// costs no provider call, so it stays idempotent even at the quota. This
	// early return only matches the original key; the ":again_" key below is
	// always checked against the quota like any new job and can be refused.
	if job, err := s.store.OpenJobByDedupe(r.Context(), user.ID, key); err == nil {
		s.auditAIJob(user.ID, job.ID, req.Kind)
		writeJSON(w, http.StatusAccepted, map[string]any{"job": job})
		return
	} else if !errors.Is(err, store.ErrNotFound) {
		s.internal(w, r, err)
		return
	}

	quota := store.Quota{MaxOpen: s.cfg.AI.MaxPendingPerUser, MaxPerHour: s.cfg.AI.RequestsPerHour, Window: aiWindow}
	job, err := s.enqueueAIJob(w, r, user.ID, key, payload, quota)
	if err != nil {
		return
	}
	// A finished or failed job keeps its dedupe key; a new request must run
	// again instead of returning the old job forever. The quota check is part
	// of each enqueue, so this second insert counts exactly once as well.
	if job.Status == "done" || job.Status == "failed" {
		job, err = s.enqueueAIJob(w, r, user.ID, key+":"+store.NewID("again_"), payload, quota)
		if err != nil {
			return
		}
	}
	s.auditAIJob(user.ID, job.ID, req.Kind)
	writeJSON(w, http.StatusAccepted, map[string]any{"job": job})
}

// enqueueAIJob inserts one AI job within the per-account quota and answers the
// request itself on failure: 429 with Retry-After when a limit is full, the
// store error otherwise. The check and the insert are atomic in the store.
func (s *Server) enqueueAIJob(w http.ResponseWriter, r *http.Request, ownerID, key string, payload ai.JobPayload, quota store.Quota) (store.Job, error) {
	job, err := s.store.EnqueueJobWithinQuota(r.Context(), ownerID, aiJobKind, key, payload, quota)
	if err == nil {
		return job, nil
	}
	var full *store.QuotaError
	if errors.As(err, &full) {
		s.aiQuotaExceeded(w, r, full.RetryAfter)
		return store.Job{}, err
	}
	s.failStore(w, r, err)
	return store.Job{}, err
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
