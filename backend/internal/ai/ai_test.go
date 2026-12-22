package ai

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

func chatServer(t *testing.T, content string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"role": "assistant", "content": content}},
			},
		})
	}))
}

func TestCompleteValidatesSchema(t *testing.T) {
	srv := chatServer(t, `{"title": "Ein Titel"}`)
	defer srv.Close()
	c := New(srv.URL, "", "test-model")
	c.HTTP = srv.Client()
	out, err := c.Complete(context.Background(), "system", "user", schemaFor("title"))
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if out["title"] != "Ein Titel" {
		t.Fatalf("unexpected answer: %+v", out)
	}
}

func TestCompleteAcceptsFencedJSON(t *testing.T) {
	srv := chatServer(t, "```json\n{\"summary\": \"Kurz\"}\n```")
	defer srv.Close()
	c := New(srv.URL, "", "test-model")
	c.HTTP = srv.Client()
	out, err := c.Complete(context.Background(), "system", "user", schemaFor("summary"))
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if out["summary"] != "Kurz" {
		t.Fatalf("unexpected answer: %+v", out)
	}
}

func TestCompleteRejectsInvalidAnswers(t *testing.T) {
	cases := []string{
		`{"title": 42}`,
		`{"title": "ok", "extra": "not allowed"}`,
		`{"other": "missing title"}`,
		`not json at all`,
	}
	for _, content := range cases {
		srv := chatServer(t, content)
		c := New(srv.URL, "", "test-model")
		c.HTTP = srv.Client()
		if _, err := c.Complete(context.Background(), "system", "user", schemaFor("title")); err == nil {
			t.Errorf("answer %q must be rejected", content)
		}
		srv.Close()
	}
}

func TestCompleteLimitViolation(t *testing.T) {
	srv := chatServer(t, `{"tags": ["a", "b", "c", "d", "e", "f"]}`)
	defer srv.Close()
	c := New(srv.URL, "", "test-model")
	c.HTTP = srv.Client()
	if _, err := c.Complete(context.Background(), "system", "user", schemaFor("tags")); err == nil {
		t.Fatalf("more than five tags must be rejected")
	}
}

func TestUnconfigured(t *testing.T) {
	c := New("", "", "")
	if _, err := c.Complete(context.Background(), "s", "u", Schema{}); !errors.Is(err, ErrUnconfigured) {
		t.Fatalf("expected ErrUnconfigured, got %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A transport error must name the host but not echo the base URL: it may carry
// a query token. The cause is a *net.OpError behind two *url.Error values, so a
// single unwrap would leave a *url.Error (and its Post "..." prefix) behind.
func TestCompleteDoesNotLeakBaseURLInErrors(t *testing.T) {
	base := "http://127.0.0.1:8080/v1?token=secret-token"
	cause := &net.OpError{
		Op:   "dial",
		Net:  "tcp",
		Addr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8080},
		Err:  errors.New("connection refused"),
	}
	inner := &url.Error{Op: "Post", URL: base + "/chat/completions", Err: cause}
	outer := &url.Error{Op: "Post", URL: base + "/chat/completions", Err: inner}
	c := New(base, "", "test-model")
	c.HTTP = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, outer
	})}
	_, err := c.Complete(context.Background(), "s", "u", Schema{})
	if err == nil {
		t.Fatal("a failing transport must fail the request")
	}
	if strings.Contains(err.Error(), "secret-token") || strings.Contains(err.Error(), "token=") {
		t.Fatalf("error leaks the base URL: %v", err)
	}
	if !strings.Contains(err.Error(), "127.0.0.1:8080") {
		t.Fatalf("error must name the host: %v", err)
	}
	// A single unwrap would leave the inner *url.Error in the chain; only the
	// loop removes every level.
	var uerr *url.Error
	if errors.As(err, &uerr) {
		t.Fatalf("error still wraps a *url.Error: %v", err)
	}
	if strings.Contains(err.Error(), `Post "`) || strings.Contains(err.Error(), "/chat/completions") {
		t.Fatalf("error leaks the raw *url.Error: %v", err)
	}
	if !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("error must keep the cause: %v", err)
	}
}

// A request-creation error must keep the host and the cause but never echo the
// URL: the parse error contains it, including userinfo or a query token.
func TestRequestErrorKeepsHostAndCause(t *testing.T) {
	cause := errors.New(`parse "https://host:8443/v1/chat/completions?token=secret": invalid URL escape "%zz"`)
	cases := []struct {
		name    string
		baseURL string
		host    string // empty: the base URL itself is not parseable
	}{
		{"parseable base", "https://host:8443/v1", "host:8443"},
		{"unparseable base", "https://host/%zz?token=secret", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := requestError(tc.baseURL, cause)
			if tc.host != "" && !strings.Contains(err.Error(), tc.host) {
				t.Fatalf("error must name the host %q: %v", tc.host, err)
			}
			if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "token=") ||
				strings.Contains(err.Error(), "/chat/completions") {
				t.Fatalf("error leaks the raw URL: %v", err)
			}
			if !errors.Is(err, cause) {
				t.Fatalf("error must keep the cause: %v", err)
			}
		})
	}
}

func TestHandlerStaleRevisionIsNoop(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	u, err := st.UpsertUser(ctx, "test", "a@example.test", "a@example.test", "A")
	if err != nil {
		t.Fatalf("user: %v", err)
	}
	idea, err := st.CreateIdea(ctx, u.ID, "Titel", "Notiz", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	payload, _ := json.Marshal(JobPayload{IdeaID: idea.ID, Revision: 99, Kind: "title"})
	h := Handler(New("", "", ""), st)
	if err := h(ctx, store.Job{OwnerID: u.ID, Kind: "ai-variant", Payload: string(payload)}); err != nil {
		t.Fatalf("a stale revision must be a silent no-op, got %v", err)
	}
	results, err := st.AIResults(ctx, u.ID, idea.ID)
	if err != nil {
		t.Fatalf("ai results: %v", err)
	}
	if len(results) != 0 {
		t.Fatalf("stale revision must not store a result: %+v", results)
	}
}

func TestHandlerUnconfiguredFailsClearly(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	u, err := st.UpsertUser(ctx, "test", "a@example.test", "a@example.test", "A")
	if err != nil {
		t.Fatalf("user: %v", err)
	}
	idea, err := st.CreateIdea(ctx, u.ID, "Titel", "Notiz", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	rev, err := st.IdeaRevision(ctx, u.ID, idea.ID)
	if err != nil {
		t.Fatalf("revision: %v", err)
	}
	payload, _ := json.Marshal(JobPayload{IdeaID: idea.ID, Revision: rev, Kind: "summary"})
	h := Handler(New("", "", ""), st)
	err = h(ctx, store.Job{OwnerID: u.ID, Kind: "ai-variant", Payload: string(payload)})
	if !errors.Is(err, ErrUnconfigured) {
		t.Fatalf("expected ErrUnconfigured, got %v", err)
	}
}

// A job runs only on the idea of its own owner. A job of A that carries the
// idea of B is refused before the provider is asked, even when A may read
// B's idea through a grant.
func TestHandlerRefusesForeignIdeaBeforeProviderCall(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	alice, err := st.UpsertUser(ctx, "test", "alice@example.test", "alice@example.test", "Alice")
	if err != nil {
		t.Fatalf("alice: %v", err)
	}
	bob, err := st.UpsertUser(ctx, "test", "bob@example.test", "bob@example.test", "Bob")
	if err != nil {
		t.Fatalf("bob: %v", err)
	}
	idea, err := st.CreateIdea(ctx, bob.ID, "Bobs Idee", "Notiz", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	if err := st.Grant(ctx, bob.ID, idea.ID, alice.ID, store.CapabilityRead); err != nil {
		t.Fatalf("grant: %v", err)
	}

	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"role": "assistant", "content": `{"summary": "Kurz"}`}},
			},
		})
	}))
	defer srv.Close()
	c := New(srv.URL, "", "test-model")
	c.HTTP = srv.Client()

	rev, err := st.IdeaRevision(ctx, bob.ID, idea.ID)
	if err != nil {
		t.Fatalf("revision: %v", err)
	}
	payload, err := json.Marshal(JobPayload{IdeaID: idea.ID, Revision: rev, Kind: "summary"})
	if err != nil {
		t.Fatalf("payload: %v", err)
	}
	h := Handler(c, st)
	if err := h(ctx, store.Job{OwnerID: alice.ID, Kind: "ai-variant", Payload: string(payload)}); err == nil {
		t.Fatalf("a job of alice processed bob's idea")
	}
	if calls != 0 {
		t.Fatalf("provider called %d times for a foreign idea", calls)
	}
	if results, err := st.AIResults(ctx, bob.ID, idea.ID); err != nil || len(results) != 0 {
		t.Fatalf("foreign job stored results: %+v err=%v", results, err)
	}

	// The same payload under its owner is processed: the refusal is about the
	// owner, not about the payload.
	if err := h(ctx, store.Job{OwnerID: bob.ID, Kind: "ai-variant", Payload: string(payload)}); err != nil {
		t.Fatalf("owner job: %v", err)
	}
	if calls != 1 {
		t.Fatalf("provider calls = %d, want 1", calls)
	}
	if results, err := st.AIResults(ctx, bob.ID, idea.ID); err != nil || len(results) != 1 {
		t.Fatalf("owner results = %+v err=%v", results, err)
	}
}

func TestPromptsContainOnlyIdeaText(t *testing.T) {
	in := Input{Title: "Strand", Body: "Sonnenuntergang am Meer", Tags: []string{"urlaub"}}
	for _, build := range []func(Input) (string, string){TitlePrompt, TagsPrompt, SummaryPrompt, PresentationPrompt, VariantsPrompt} {
		_, user := build(in)
		if !strings.Contains(user, "Strand") || !strings.Contains(user, "Sonnenuntergang am Meer") {
			t.Fatalf("prompt lost the idea text: %q", user)
		}
		if strings.Contains(user, ".jpg") || strings.Contains(user, "/") {
			t.Fatalf("prompt must not contain file names or paths: %q", user)
		}
	}
}

func TestPlanSchemaValidatesNestedObjects(t *testing.T) {
	valid := map[string]any{
		"order": []any{"idea_1", "idea_2"},
		"descriptions": []any{
			map[string]any{"idea_id": "idea_1", "description": "Ruhiger Auftakt"},
		},
		"questions": []any{"Welche Location?"},
		"checklist": []any{"Akkus laden"},
	}
	if err := PlanSchema().Validate(valid); err != nil {
		t.Fatalf("valid plan rejected: %v", err)
	}
	invalid := []map[string]any{
		{"descriptions": []any{map[string]any{"idea_id": "idea_1"}}},
		{"descriptions": []any{map[string]any{"idea_id": "idea_1", "description": "x", "extra": "y"}}},
		{"descriptions": []any{"kein Objekt"}},
		{"order": []any{"idea_1", "idea_2", "idea_3", "idea_4", "idea_5", "idea_6", "idea_7", "idea_8", "idea_9", "idea_10", "idea_11", "idea_12", "idea_13", "idea_14", "idea_15", "idea_16", "idea_17", "idea_18", "idea_19", "idea_20", "idea_21"}},
	}
	for index, answer := range invalid {
		if err := PlanSchema().Validate(answer); err == nil {
			t.Errorf("invalid plan %d was accepted: %+v", index, answer)
		}
	}
}

func TestPlanPromptCarriesRequirementsAndNoAssetIDs(t *testing.T) {
	system, user := PlanPrompt(PlanInput{
		Ideas: []PlanIdea{
			{ID: "idea_1", Title: "Strand", Body: "Gegenlicht", Tags: []string{"ruhig"}, Images: 2},
			{ID: "idea_2", Title: "Hafen", Body: "Blau", Images: 0},
		},
		Constraints: []string{"Goldene Stunde"},
		Exclusions:  []string{"keine Drohne"},
		Instruction: "Ruhige Serie",
	})
	for _, want := range []string{"idea_1", "idea_2", "Goldene Stunde", "keine Drohne", "Ruhige Serie"} {
		if !strings.Contains(user, want) {
			t.Fatalf("plan prompt misses %q: %q", want, user)
		}
	}
	if strings.Contains(user, "asset_") || strings.Contains(user, ".jpg") {
		t.Fatalf("plan prompt must not contain asset ids or file names: %q", user)
	}
	if !strings.Contains(system, "question") {
		t.Fatalf("system prompt must ask for questions on contradictions: %q", system)
	}
}

func TestCompletePlanAnswer(t *testing.T) {
	srv := chatServer(t, `{"order": ["idea_1"], "descriptions": [{"idea_id": "idea_1", "description": "Ruhig"}], "questions": [], "checklist": ["Akkus laden"]}`)
	defer srv.Close()
	c := New(srv.URL, "", "test-model")
	c.HTTP = srv.Client()
	out, err := c.Complete(context.Background(), "system", "user", PlanSchema())
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if len(out["order"].([]any)) != 1 {
		t.Fatalf("unexpected answer: %+v", out)
	}
}
