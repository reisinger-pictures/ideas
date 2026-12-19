package transcribe

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

func fakeCommand(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-transcriber.sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o750); err != nil {
		t.Fatalf("write fake command: %v", err)
	}
	return path
}

func TestTranscribeRunsConfiguredCommand(t *testing.T) {
	cmd := fakeCommand(t, `printf 'Hallo aus der Transkription' > "$2"`)
	tr := &Transcriber{Command: cmd + " {input} {output}"}
	input := filepath.Join(t.TempDir(), "audio.wav")
	if err := os.WriteFile(input, []byte("RIFF0000WAVE"), 0o600); err != nil {
		t.Fatalf("write input: %v", err)
	}
	text, err := tr.Transcribe(context.Background(), input)
	if err != nil {
		t.Fatalf("transcribe: %v", err)
	}
	if text != "Hallo aus der Transkription" {
		t.Fatalf("text = %q", text)
	}
}

func TestTranscribeUnconfigured(t *testing.T) {
	tr := &Transcriber{}
	if _, err := tr.Transcribe(context.Background(), "x.wav"); !errors.Is(err, ErrUnconfigured) {
		t.Fatalf("expected ErrUnconfigured, got %v", err)
	}
}

func TestTranscribeCommandFailure(t *testing.T) {
	cmd := fakeCommand(t, `echo "kaputt" >&2; exit 3`)
	tr := &Transcriber{Command: cmd + " {input} {output}"}
	if _, err := tr.Transcribe(context.Background(), "x.wav"); err == nil {
		t.Fatalf("a failing command must return an error")
	}
}

func TestHandlerStoresTranscript(t *testing.T) {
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
	idea, err := st.CreateIdea(ctx, u.ID, "Ton", "", "")
	if err != nil {
		t.Fatalf("idea: %v", err)
	}
	asset := store.Asset{
		ID: "asset_audio", OwnerID: u.ID, IdeaID: idea.ID, Kind: "audio",
		OriginalName: "notiz.wav", StoredName: "a.wav", Mime: "audio/wav",
		Sha256: "abc", CreatedAt: store.Now(),
	}
	if _, _, err := st.CreateAsset(ctx, asset); err != nil {
		t.Fatalf("asset: %v", err)
	}
	cmd := fakeCommand(t, `printf 'Notiztext' > "$2"`)
	tr := &Transcriber{Command: cmd + " {input} {output}"}
	h := Handler(tr, st)
	if err := h(ctx, store.Job{OwnerID: u.ID, Kind: "transcribe", Payload: `{"asset_id":"asset_audio"}`}); err != nil {
		t.Fatalf("handler: %v", err)
	}
	results, err := st.AIResults(ctx, u.ID, idea.ID)
	if err != nil {
		t.Fatalf("ai results: %v", err)
	}
	if len(results) != 1 || results[0]["kind"] != "transcript" || results[0]["content"] != "Notiztext" {
		t.Fatalf("unexpected results: %+v", results)
	}
}

func TestHandlerRejectsForeignAsset(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	u, _ := st.UpsertUser(ctx, "test", "a@example.test", "a@example.test", "A")
	other, _ := st.UpsertUser(ctx, "test", "b@example.test", "b@example.test", "B")
	idea, _ := st.CreateIdea(ctx, u.ID, "Ton", "", "")
	asset := store.Asset{
		ID: "asset_audio2", OwnerID: u.ID, IdeaID: idea.ID, Kind: "audio",
		OriginalName: "notiz.wav", StoredName: "b.wav", Mime: "audio/wav",
		Sha256: "def", CreatedAt: store.Now(),
	}
	if _, _, err := st.CreateAsset(ctx, asset); err != nil {
		t.Fatalf("asset: %v", err)
	}
	tr := &Transcriber{Command: fakeCommand(t, `printf 'x' > "$2"`) + " {input} {output}"}
	h := Handler(tr, st)
	err = h(ctx, store.Job{OwnerID: other.ID, Kind: "transcribe", Payload: `{"asset_id":"asset_audio2"}`})
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("foreign asset must be denied, got %v", err)
	}
}
