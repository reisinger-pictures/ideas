package ai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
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

// A failed request must not echo the base URL: it may carry a query token.
func TestCompleteDoesNotLeakBaseURLInErrors(t *testing.T) {
	srv := chatServer(t, `{}`)
	base := srv.URL + "/v1?token=secret-token"
	srv.Close()
	c := New(base, "", "test-model")
	_, err := c.Complete(context.Background(), "s", "u", Schema{})
	if err == nil {
		t.Fatal("a request to a closed server must fail")
	}
	if strings.Contains(err.Error(), "secret-token") || strings.Contains(err.Error(), "token=") {
		t.Fatalf("error leaks the base URL: %v", err)
	}
}

// A base URL that http.NewRequest rejects must not be echoed either: its parse
// error contains the full URL with the token.
func TestCompleteDoesNotLeakBaseURLInRequestErrors(t *testing.T) {
	c := New("https://host/%zz?token=secret", "", "test-model")
	_, err := c.Complete(context.Background(), "s", "u", Schema{})
	if err == nil {
		t.Fatal("an invalid base URL must fail")
	}
	if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "token=") {
		t.Fatalf("error leaks the base URL: %v", err)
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
	if err := st.Grant(ctx, bob.ID, idea.ID, alice.ID); err != nil {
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
