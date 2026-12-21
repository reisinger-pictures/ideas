package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/reisinger-pictures/ideas/backend/internal/ai"
	"github.com/reisinger-pictures/ideas/backend/internal/config"
	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

func aiApp(t *testing.T) *testApp {
	t.Helper()
	return newTestAppWith(t, func(c *config.Config) {
		c.AI = config.AI{BaseURL: "http://ai.example.test", Model: "test-model"}
	})
}

// aiAppWithLimits configures the AI adapter with explicit per-account limits;
// zero or a negative value disables the respective limit.
func aiAppWithLimits(t *testing.T, pending, perHour int) *testApp {
	t.Helper()
	return newTestAppWith(t, func(c *config.Config) {
		c.AI = config.AI{
			BaseURL: "http://ai.example.test", Model: "test-model",
			MaxPendingPerUser: pending, RequestsPerHour: perHour,
		}
	})
}

func requestAIFor(t *testing.T, a *testApp, u *testUser, ideaID, kind string) *http.Response {
	t.Helper()
	return a.jsonRequest(u, http.MethodPost, "/api/ideas/"+ideaID+"/ai", map[string]string{"kind": kind})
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
	revision, err := a.store.IdeaRevision(ctx, alice.id, ideaID)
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
	claimed, err := a.store.ClaimJob(ctx, time.Minute)
	if err != nil || claimed.ID != jobID {
		t.Fatalf("claim job = %+v err=%v", claimed, err)
	}
	if err := a.store.CompleteJob(ctx, jobID, claimed.Attempts); err != nil {
		t.Fatalf("complete job: %v", err)
	}
	next := decode(t, a.jsonRequest(alice, http.MethodPost, path, map[string]string{"kind": "variants"}))["job"].(map[string]any)
	if next["id"] == jobID {
		t.Fatalf("a finished job was reused instead of starting a new AI call")
	}
}

func TestAIQuotaPerAccountKeepsOtherAccountsServed(t *testing.T) {
	a := aiAppWithLimits(t, 2, 0)
	alice := a.login("alice@example.test")
	bob := a.login("bob@example.test")
	aliceIdea := a.createIdea(alice, "Alice")["id"].(string)
	aliceSecond := a.createIdea(alice, "Alice zwei")["id"].(string)
	bobIdea := a.createIdea(bob, "Bob")["id"].(string)

	first := decode(t, requestAIFor(t, a, alice, aliceIdea, "variants"))["job"].(map[string]any)
	second := decode(t, requestAIFor(t, a, alice, aliceSecond, "title"))["job"].(map[string]any)
	if second["id"] == first["id"] {
		t.Fatalf("two kinds created one job")
	}

	// A repeat of queued work is idempotent and needs no free slot.
	repeat := decode(t, requestAIFor(t, a, alice, aliceIdea, "variants"))["job"].(map[string]any)
	if repeat["id"] != first["id"] {
		t.Fatalf("repeat at the quota created a new job: %v != %v", repeat["id"], first["id"])
	}

	resp := requestAIFor(t, a, alice, aliceIdea, "summary")
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("third open job = %d, want 429", resp.StatusCode)
	}
	retry, err := strconv.Atoi(resp.Header.Get("Retry-After"))
	if err != nil || retry < 1 {
		t.Fatalf("429 Retry-After = %q", resp.Header.Get("Retry-After"))
	}
	if out := decode(t, resp); out["error"] != "ai_quota_exceeded" {
		t.Fatalf("quota error code = %v", out["error"])
	}

	// Alice's quota never leaks to Bob.
	if resp := requestAIFor(t, a, bob, bobIdea, "variants"); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("bob after alice hit her quota = %d, want 202", resp.StatusCode)
	} else {
		resp.Body.Close()
	}

	// Finishing a job frees the slot. The old dedupe key then leads to the
	// :again_ path, which passes the same quota.
	firstID := first["id"].(string)
	// The job was never claimed: mark this one attempt running so the fenced
	// completion accepts it, without touching the other queued jobs.
	if _, err := a.store.DB.Exec(`UPDATE jobs SET status = 'running' WHERE id = ?`, firstID); err != nil {
		t.Fatalf("mark running: %v", err)
	}
	if err := a.store.CompleteJob(context.Background(), firstID, 0); err != nil {
		t.Fatalf("complete: %v", err)
	}
	again := decode(t, requestAIFor(t, a, alice, aliceIdea, "variants"))["job"].(map[string]any)
	if again["id"] == first["id"] {
		t.Fatalf("a finished job was reused")
	}
	if resp := requestAIFor(t, a, alice, aliceIdea, "summary"); resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("after the again job = %d, want 429", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
}

func TestAIHourlyQuotaResetsWithTheWindow(t *testing.T) {
	a := aiAppWithLimits(t, 0, 2)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Fenster")["id"].(string)

	for _, kind := range []string{"variants", "title"} {
		if resp := requestAIFor(t, a, alice, ideaID, kind); resp.StatusCode != http.StatusAccepted {
			t.Fatalf("%s = %d, want 202", kind, resp.StatusCode)
		} else {
			resp.Body.Close()
		}
	}
	resp := requestAIFor(t, a, alice, ideaID, "summary")
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("third request in the hour = %d, want 429", resp.StatusCode)
	}
	if resp.Header.Get("Retry-After") == "" {
		t.Fatalf("429 answer misses Retry-After")
	}
	resp.Body.Close()

	// Age the requests beyond the window: the account is served again. The
	// open-job limit is off here, so no slot bookkeeping is involved.
	if _, err := a.store.DB.Exec(`UPDATE jobs SET created_at = ? WHERE owner_id = ?`,
		store.FormatTime(time.Now().Add(-2*time.Hour)), alice.id); err != nil {
		t.Fatalf("age jobs: %v", err)
	}
	if resp := requestAIFor(t, a, alice, ideaID, "summary"); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("after the window = %d, want 202", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
}

// A negative limit is disabled, exactly like zero.
func TestAIQuotaNegativeLimitsAreDisabled(t *testing.T) {
	a := aiAppWithLimits(t, -1, -1)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Ohne Grenze")["id"].(string)

	for _, kind := range []string{"variants", "title", "summary"} {
		if resp := requestAIFor(t, a, alice, ideaID, kind); resp.StatusCode != http.StatusAccepted {
			t.Fatalf("%s with disabled limits = %d, want 202", kind, resp.StatusCode)
		} else {
			resp.Body.Close()
		}
	}
}

// The hourly quota counts per account: another account is served, a repeat of
// queued work returns its job, and a refused request leaves no job behind.
func TestAIHourlyQuotaIsPerAccountAndIdempotent(t *testing.T) {
	a := aiAppWithLimits(t, 0, 1)
	alice := a.login("alice@example.test")
	bob := a.login("bob@example.test")
	aliceIdea := a.createIdea(alice, "Alice")["id"].(string)
	bobIdea := a.createIdea(bob, "Bob")["id"].(string)

	first := decode(t, requestAIFor(t, a, alice, aliceIdea, "variants"))["job"].(map[string]any)
	repeat := decode(t, requestAIFor(t, a, alice, aliceIdea, "variants"))["job"].(map[string]any)
	if repeat["id"] != first["id"] {
		t.Fatalf("repeat at the hourly quota created a new job: %v != %v", repeat["id"], first["id"])
	}

	countJobs := func(owner string) int {
		t.Helper()
		var n int
		if err := a.store.DB.QueryRow(`SELECT COUNT(*) FROM jobs WHERE owner_id = ?`, owner).Scan(&n); err != nil {
			t.Fatalf("count jobs: %v", err)
		}
		return n
	}
	before := countJobs(alice.id)
	resp := requestAIFor(t, a, alice, aliceIdea, "title")
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second kind in the hour = %d, want 429", resp.StatusCode)
	}
	if resp.Header.Get("Retry-After") == "" {
		t.Fatalf("hourly 429 misses Retry-After")
	}
	if out := decode(t, resp); out["error"] != "ai_quota_exceeded" {
		t.Fatalf("hourly quota error code = %v", out["error"])
	}
	if after := countJobs(alice.id); after != before {
		t.Fatalf("a refused request created a job: %d -> %d", before, after)
	}

	if resp := requestAIFor(t, a, bob, bobIdea, "variants"); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("bob after alice hit the hourly quota = %d, want 202", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
}

func TestAIAcceptedRequestWritesOneAuditEntry(t *testing.T) {
	var logged bytes.Buffer
	a := newTestAppLogged(t, func(c *config.Config) {
		c.AI = config.AI{BaseURL: "http://ai.example.test", Model: "test-model", MaxPendingPerUser: 1}
	}, slog.New(slog.NewJSONHandler(&logged, nil)))
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Audit-Titel")["id"].(string)

	job := decode(t, requestAIFor(t, a, alice, ideaID, "variants"))["job"].(map[string]any)
	if resp := requestAIFor(t, a, alice, ideaID, "title"); resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second open job = %d, want 429", resp.StatusCode)
	} else {
		resp.Body.Close()
	}

	entries := auditEntries(t, logged.String())
	if len(entries) != 1 {
		t.Fatalf("audit entries = %d, want exactly one per accepted request: %v", len(entries), entries)
	}
	entry := entries[0]
	if entry["owner_id"] != alice.id || entry["job_id"] != job["id"] || entry["kind"] != "variants" {
		t.Fatalf("audit entry = %v", entry)
	}
	// The log carries identifiers only, never the idea text.
	for _, secret := range []string{"Audit-Titel", "Geheimer Text"} {
		if strings.Contains(logged.String(), secret) {
			t.Fatalf("log leaks idea text %q: %s", secret, logged.String())
		}
	}
}

// auditEntries filters the JSON log for accepted AI requests.
func auditEntries(t *testing.T, raw string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		if line == "" {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("log line is not JSON: %q", line)
		}
		if entry["msg"] == "ai job accepted" {
			out = append(out, entry)
		}
	}
	return out
}

// grantRead shares the idea with reader as a read-only grant.
func grantRead(t *testing.T, a *testApp, owner, reader *testUser, ideaID string) {
	t.Helper()
	resp := a.jsonRequest(owner, http.MethodPost, "/api/ideas/"+ideaID+"/grants", map[string]string{"email": reader.email})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("grant = %d, want 201", resp.StatusCode)
	}
	resp.Body.Close()
}

// A read grant is not an AI grant: the reader may open the idea but gets the
// owner-only 404 for AI requests, and no job is queued for the owner.
func TestAIRequestDeniedToGrantReader(t *testing.T) {
	a := aiApp(t)
	owner := a.login("owner@example.test")
	reader := a.login("reader@example.test")
	ideaID := a.createIdea(owner, "Geteilte Idee")["id"].(string)
	grantRead(t, a, owner, reader, ideaID)

	if resp := a.jsonRequest(reader, http.MethodGet, "/api/ideas/"+ideaID, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("granted read = %d, want 200", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	if resp := requestAIFor(t, a, reader, ideaID, "variants"); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("grant reader AI request = %d, want 404", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	var queued int
	if err := a.store.DB.QueryRow(`SELECT COUNT(*) FROM jobs WHERE owner_id = ?`, owner.id).Scan(&queued); err != nil {
		t.Fatalf("count jobs: %v", err)
	}
	if queued != 0 {
		t.Fatalf("the reader queued %d jobs for the owner", queued)
	}
}

// Job state is owner-only as well: a grant reader gets the same 404 as for an
// unknown job, while the owner still reads it.
func TestJobStatusDeniedToGrantReader(t *testing.T) {
	a := aiApp(t)
	owner := a.login("owner@example.test")
	reader := a.login("reader@example.test")
	ideaID := a.createIdea(owner, "Job-Idee")["id"].(string)
	grantRead(t, a, owner, reader, ideaID)
	jobID := decode(t, requestAIFor(t, a, owner, ideaID, "variants"))["job"].(map[string]any)["id"].(string)

	if resp := a.do(reader.client, http.MethodGet, "/api/jobs/"+jobID, nil, nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("grant reader job status = %d, want 404", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	if resp := a.do(owner.client, http.MethodGet, "/api/jobs/"+jobID, nil, nil, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("owner job status = %d, want 200", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
}

// The hourly limit also covers the retry path of an existing dedupe key: a
// finished job must not run again for free just because its key still exists.
func TestAIHourlyQuotaCoversTheRetryPath(t *testing.T) {
	a := aiAppWithLimits(t, 0, 1)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Wiederholung")["id"].(string)
	job := decode(t, requestAIFor(t, a, alice, ideaID, "variants"))["job"].(map[string]any)

	claimed, err := a.store.ClaimJob(context.Background(), time.Minute)
	if err != nil || claimed.ID != job["id"] {
		t.Fatalf("claim job = %+v err=%v", claimed, err)
	}
	if err := a.store.CompleteJob(context.Background(), claimed.ID, claimed.Attempts); err != nil {
		t.Fatalf("complete job: %v", err)
	}

	// The dedupe key now points at a finished job: without the quota check the
	// request would take the :again_ path and start a second provider call.
	resp := requestAIFor(t, a, alice, ideaID, "variants")
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("repeat after a finished job at the hourly limit = %d, want 429", resp.StatusCode)
	}
	resp.Body.Close()
}
