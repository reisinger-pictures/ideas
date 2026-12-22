package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/reisinger-pictures/ideas/backend/internal/config"
	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

// planOf decodes the plan of a 200 answer.
func planOf(t *testing.T, out map[string]any) map[string]any {
	t.Helper()
	plan, ok := out["plan"].(map[string]any)
	if !ok {
		t.Fatalf("no plan in answer: %+v", out)
	}
	return plan
}

func stepsOf(t *testing.T, plan map[string]any) []any {
	t.Helper()
	steps, ok := plan["steps"].([]any)
	if !ok {
		t.Fatalf("no steps in plan: %+v", plan)
	}
	return steps
}

func TestDirectingPlanBuildsFromOwnedIdeas(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	first := a.createIdea(alice, "Strand")
	second := a.createIdea(alice, "Hafen")
	for _, idea := range []map[string]any{first, second} {
		resp := a.upload(alice, idea["id"].(string), "motiv.jpg", testJPEG(t))
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("upload = %d", resp.StatusCode)
		}
		resp.Body.Close()
	}
	red := a.upload(alice, first["id"].(string), "gesperrt-Rot.jpg", testJPEGVariant(t, 40))
	if red.StatusCode != http.StatusCreated {
		t.Fatalf("red upload = %d", red.StatusCode)
	}
	red.Body.Close()

	resp := a.jsonRequest(alice, http.MethodPost, "/api/directing-plans", map[string]any{
		"idea_ids":    []string{first["id"].(string), second["id"].(string)},
		"constraints": []string{"Goldene Stunde"},
		"exclusions":  []string{"keine Drohne"},
		"instruction": "Ruhige Serie",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("plan status = %d: %s", resp.StatusCode, body(t, resp))
	}
	plan := planOf(t, decode(t, resp))
	if plan["instruction"] != "Ruhige Serie" {
		t.Fatalf("instruction = %v", plan["instruction"])
	}
	steps := stepsOf(t, plan)
	if len(steps) != 2 {
		t.Fatalf("steps = %d, want 2", len(steps))
	}
	firstStep := steps[0].(map[string]any)
	if firstStep["idea_id"] != first["id"] || firstStep["position"].(float64) != 1 {
		t.Fatalf("first step = %+v", firstStep)
	}
	images := firstStep["image_ids"].([]any)
	if len(images) != 1 {
		t.Fatalf("image ids = %v, want only the visible image (red is blocked)", images)
	}
	constraints := plan["constraints"].([]any)
	if len(constraints) != 1 || constraints[0] != "Goldene Stunde" {
		t.Fatalf("constraints = %v", constraints)
	}
	exclusions := plan["exclusions"].([]any)
	if len(exclusions) != 1 || exclusions[0] != "keine Drohne" {
		t.Fatalf("exclusions = %v", exclusions)
	}
	if plan["ai"] != false {
		t.Fatalf("ai = %v without a configured adapter", plan["ai"])
	}
	if len(plan["checklist"].([]any)) == 0 {
		t.Fatalf("checklist = %v, want entries", plan["checklist"])
	}
}

func TestDirectingPlanConflictBecomesQuestion(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	idea := a.createIdea(alice, "Porträt")

	resp := a.jsonRequest(alice, http.MethodPost, "/api/directing-plans", map[string]any{
		"idea_ids":    []string{idea["id"].(string)},
		"constraints": []string{"mit Hut"},
		"exclusions":  []string{"ohne Hut"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("plan status = %d: %s", resp.StatusCode, body(t, resp))
	}
	plan := planOf(t, decode(t, resp))
	if len(plan["constraints"].([]any)) != 0 || len(plan["exclusions"].([]any)) != 0 {
		t.Fatalf("conflicting lines were applied: %+v", plan)
	}
	questions := plan["questions"].([]any)
	var question map[string]any
	for _, raw := range questions {
		q := raw.(map[string]any)
		if q["kind"] == "conflict" {
			question = q
		}
	}
	if question == nil || !strings.Contains(question["text"].(string), "welche Vorgabe gilt") {
		t.Fatalf("questions = %v, want the conflict", questions)
	}
}

func TestDirectingPlanScopesIdeas(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	bob := a.login("bob@example.test")
	idea := a.createIdea(alice, "Privat")
	id := idea["id"].(string)
	path := "/api/directing-plans"
	payload := map[string]any{"idea_ids": []string{id}}

	if resp := a.jsonRequest(bob, http.MethodPost, path, payload); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign plan = %d, want 404", resp.StatusCode)
	}
	if resp := a.jsonRequest(alice, http.MethodPost, path, map[string]any{"idea_ids": []string{"idea_missing"}}); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown idea = %d, want 404", resp.StatusCode)
	}

	if err := a.store.Grant(context.Background(), alice.id, id, bob.id, store.CapabilityRead); err != nil {
		t.Fatalf("grant: %v", err)
	}
	resp := a.jsonRequest(bob, http.MethodPost, path, payload)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("granted plan = %d: %s", resp.StatusCode, body(t, resp))
	}
	plan := planOf(t, decode(t, resp))
	if got := stepsOf(t, plan)[0].(map[string]any)["idea_id"]; got != id {
		t.Fatalf("step idea = %v, want %s", got, id)
	}
}

func TestDirectingPlanDoesNotSendSharedIdeasToAI(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"role": "assistant", "content": `{"order": [], "descriptions": [], "questions": [], "checklist": []}`}},
			},
		})
	}))
	defer srv.Close()
	a := newTestAppWith(t, func(c *config.Config) {
		c.AI.BaseURL = srv.URL
		c.AI.Model = "test-model"
	})
	alice := a.login("alice@example.test")
	bob := a.login("bob@example.test")
	id := a.createIdea(alice, "Nur geliehen")["id"].(string)
	if err := a.store.Grant(context.Background(), alice.id, id, bob.id, store.CapabilityRead); err != nil {
		t.Fatalf("grant: %v", err)
	}

	resp := a.jsonRequest(bob, http.MethodPost, "/api/directing-plans", map[string]any{
		"idea_ids": []string{id},
		"ai":       true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("plan status = %d: %s", resp.StatusCode, body(t, resp))
	}
	if calls.Load() != 0 {
		t.Fatalf("provider called %d times for a granted idea", calls.Load())
	}
	plan := planOf(t, decode(t, resp))
	if plan["ai"] != false || plan["warning"] == "" {
		t.Fatalf("plan = %+v, want a deterministic plan with a notice", plan)
	}
}

func TestDirectingPlanRejectsBadInput(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	idea := a.createIdea(alice, "Eine")["id"].(string)
	many := make([]string, 21)
	for i := range many {
		many[i] = fmt.Sprintf("idea_%d", i)
	}
	tooManyConstraints := make([]string, 11)
	for i := range tooManyConstraints {
		tooManyConstraints[i] = fmt.Sprintf("Vorgabe %d", i)
	}
	cases := []map[string]any{
		{"idea_ids": []string{}},
		{"idea_ids": many},
		{"idea_ids": []string{idea}, "constraints": tooManyConstraints},
		{"idea_ids": []string{idea}, "instruction": strings.Repeat("x", 2001)},
	}
	for index, payload := range cases {
		resp := a.jsonRequest(alice, http.MethodPost, "/api/directing-plans", payload)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("case %d status = %d, want 400", index, resp.StatusCode)
		}
		resp.Body.Close()
	}
}

// chatPlanServer answers every chat completion with the current plan draft.
func chatPlanServer(t *testing.T, content func() string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"role": "assistant", "content": content()}},
			},
		})
	}))
}

func TestDirectingPlanUsesModelDraft(t *testing.T) {
	var answer atomic.Value
	answer.Store(`{}`)
	srv := chatPlanServer(t, func() string { return answer.Load().(string) })
	defer srv.Close()
	a := newTestAppWith(t, func(c *config.Config) {
		c.AI.BaseURL = srv.URL
		c.AI.Model = "test-model"
	})
	alice := a.login("alice@example.test")
	first := a.createIdea(alice, "Strand")["id"].(string)
	second := a.createIdea(alice, "Hafen")["id"].(string)
	answer.Store(fmt.Sprintf(
		`{"order": [%q, %q], "descriptions": [{"idea_id": %q, "description": "Hafen zuerst, ruhige Kamera."}], "questions": ["Welches Objektiv?"], "checklist": ["Akkus laden"]}`,
		second, first, second))

	resp := a.jsonRequest(alice, http.MethodPost, "/api/directing-plans", map[string]any{
		"idea_ids": []string{first, second},
		"ai":       true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("plan status = %d: %s", resp.StatusCode, body(t, resp))
	}
	plan := planOf(t, decode(t, resp))
	if plan["ai"] != true {
		t.Fatalf("ai = %v, want true", plan["ai"])
	}
	steps := stepsOf(t, plan)
	if steps[0].(map[string]any)["idea_id"] != second {
		t.Fatalf("model order not applied: %+v", steps)
	}
	if steps[0].(map[string]any)["description"] != "Hafen zuerst, ruhige Kamera." {
		t.Fatalf("model description not applied: %+v", steps[0])
	}
	questions := plan["questions"].([]any)
	if questions[0].(map[string]any)["text"] != "Welches Objektiv?" {
		t.Fatalf("model question missing: %v", questions)
	}
}

func TestDirectingPlanDiscardsInvalidModelDraft(t *testing.T) {
	srv := chatPlanServer(t, func() string {
		return `{"order": ["idea_foreign"], "descriptions": [], "questions": [], "checklist": []}`
	})
	defer srv.Close()
	a := newTestAppWith(t, func(c *config.Config) {
		c.AI.BaseURL = srv.URL
		c.AI.Model = "test-model"
	})
	alice := a.login("alice@example.test")
	idea := a.createIdea(alice, "Strand")["id"].(string)

	resp := a.jsonRequest(alice, http.MethodPost, "/api/directing-plans", map[string]any{
		"idea_ids": []string{idea},
		"ai":       true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("plan status = %d: %s", resp.StatusCode, body(t, resp))
	}
	plan := planOf(t, decode(t, resp))
	if plan["ai"] != false {
		t.Fatalf("ai = %v, an invalid draft must not count", plan["ai"])
	}
	if plan["warning"] == "" {
		t.Fatalf("warning = %v, want a notice about the discarded draft", plan["warning"])
	}
	steps := stepsOf(t, plan)
	if steps[0].(map[string]any)["idea_id"] != idea {
		t.Fatalf("fallback plan lost the selection: %+v", steps)
	}
}

// Without the explicit opt-in the configured provider is never asked: idea
// text must not leave the server on a plain plan request.
func TestDirectingPlanStaysRuleBasedWithoutOptIn(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "unexpected", http.StatusTeapot)
	}))
	defer srv.Close()
	a := newTestAppWith(t, func(c *config.Config) {
		c.AI.BaseURL = srv.URL
		c.AI.Model = "test-model"
	})
	alice := a.login("alice@example.test")
	idea := a.createIdea(alice, "Strand")["id"].(string)

	resp := a.jsonRequest(alice, http.MethodPost, "/api/directing-plans", map[string]any{
		"idea_ids": []string{idea},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("plan status = %d: %s", resp.StatusCode, body(t, resp))
	}
	if calls.Load() != 0 {
		t.Fatalf("provider called %d times without opt-in", calls.Load())
	}
	plan := planOf(t, decode(t, resp))
	if plan["ai"] != false {
		t.Fatalf("ai = %v, want a rule-based plan", plan["ai"])
	}
}

func TestDirectingPlanNeedsLogin(t *testing.T) {
	a := newTestApp(t)
	client := a.newClient()
	resp := a.do(client, http.MethodPost, "/api/directing-plans", strings.NewReader(`{"idea_ids":["idea_1"]}`), nil, "application/json")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous plan = %d, want 401", resp.StatusCode)
	}
	resp.Body.Close()
}
