package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/reisinger-pictures/ideas/backend/internal/ai"
	"github.com/reisinger-pictures/ideas/backend/internal/config"
)

func aiApp(t *testing.T) *testApp {
	t.Helper()
	return newTestAppWith(t, func(c *config.Config) {
		c.AI = config.AI{BaseURL: "http://ai.example.test", Model: "test-model"}
	})
}

func TestAIRequestNeedsConfiguration(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Ohne KI")["id"].(string)

	me := decode(t, a.do(alice.client, http.MethodGet, "/api/me", nil, nil, ""))
	if me["ai_enabled"] != false {
		t.Fatalf("ai_enabled without configuration = %v", me["ai_enabled"])
	}
	resp := a.jsonRequest(alice, http.MethodPost, "/api/ideas/"+ideaID+"/ai", map[string]string{"kind": "variants"})
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("disabled AI request = %d, want 503", resp.StatusCode)
	}
	if out := decode(t, resp); out["error"] != "ai_disabled" {
		t.Fatalf("disabled AI answer = %+v", out)
	}
}

func TestAIRequestIsOwnerBoundAndRevisionBound(t *testing.T) {
	a := aiApp(t)
	alice := a.login("alice@example.test")
	bob := a.login("bob@example.test")
	ideaID := a.createIdea(alice, "Mit KI")["id"].(string)

	me := decode(t, a.do(alice.client, http.MethodGet, "/api/me", nil, nil, ""))
	if me["ai_enabled"] != true {
		t.Fatalf("ai_enabled with configuration = %v", me["ai_enabled"])
	}

	path := "/api/ideas/" + ideaID + "/ai"
	if resp := a.jsonRequest(bob, http.MethodPost, path, map[string]string{"kind": "variants"}); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign AI request = %d, want 404", resp.StatusCode)
	}
	resp := a.jsonRequest(alice, http.MethodPost, path, map[string]string{"kind": "nonsense"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown AI kind = %d, want 400", resp.StatusCode)
	}
	resp.Body.Close()

	resp = a.jsonRequest(alice, http.MethodPost, path, map[string]string{"kind": "variants"})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("AI request = %d, want 202", resp.StatusCode)
	}
	jobOut := decode(t, resp)["job"].(map[string]any)
	jobID := jobOut["id"].(string)
	if jobOut["kind"] != "ai-variant" {
		t.Fatalf("job = %+v", jobOut)
	}

	ctx := context.Background()
	stored, err := a.store.Job(ctx, alice.id, jobID)
	if err != nil {
		t.Fatalf("stored job: %v", err)
	}
	var payload ai.JobPayload
	if err := json.Unmarshal([]byte(stored.Payload), &payload); err != nil {
		t.Fatalf("job payload: %v", err)
	}
	revision, err := a.store.IdeaRevision(ctx, ideaID)
	if err != nil {
		t.Fatalf("revision: %v", err)
	}
	if payload.IdeaID != ideaID || payload.Kind != "variants" || payload.Revision != revision {
		t.Fatalf("payload = %+v, want idea %s kind variants revision %d", payload, ideaID, revision)
	}

	// A pending request is idempotent instead of stacking AI calls.
	again := decode(t, a.jsonRequest(alice, http.MethodPost, path, map[string]string{"kind": "variants"}))["job"].(map[string]any)
	if again["id"] != jobID {
		t.Fatalf("duplicate AI request created a second job: %v != %s", again["id"], jobID)
	}

	// Job status is owner-only and never carries the private payload.
	status := decode(t, a.do(alice.client, http.MethodGet, "/api/jobs/"+jobID, nil, nil, ""))
	job := status["job"].(map[string]any)
	if job["status"] != "pending" {
		t.Fatalf("job status = %+v", job)
	}
	if _, ok := job["payload"]; ok {
		t.Fatalf("job status leaks the payload: %+v", job)
	}
	if resp := a.do(bob.client, http.MethodGet, "/api/jobs/"+jobID, nil, nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign job status = %d, want 404", resp.StatusCode)
	}

	// A finished job keeps its dedupe key; the next request must run again.
	if err := a.store.CompleteJob(ctx, jobID); err != nil {
		t.Fatalf("complete job: %v", err)
	}
	next := decode(t, a.jsonRequest(alice, http.MethodPost, path, map[string]string{"kind": "variants"}))["job"].(map[string]any)
	if next["id"] == jobID {
		t.Fatalf("a finished job was reused instead of starting a new AI call")
	}
}
