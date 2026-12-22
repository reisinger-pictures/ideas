// Package transcribe runs the configured local speech-to-text process on
// demand. The command is executed without a shell, with a context timeout and
// a persistent model cache under the data directory.
package transcribe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/reisinger-pictures/ideas/backend/internal/jobs"
	"github.com/reisinger-pictures/ideas/backend/internal/media"
	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

// ErrUnconfigured is returned when no transcription command is configured.
var ErrUnconfigured = errors.New("transcription is not configured")

type Transcriber struct {
	Command   string
	ModelPath string
	Timeout   time.Duration
	// FFmpeg is the converter used for non-WAV input; empty means "ffmpeg".
	FFmpeg string
}

func (t *Transcriber) timeout() time.Duration {
	if t.Timeout > 0 {
		return t.Timeout
	}
	return 10 * time.Minute
}

// Transcribe runs the configured command and returns the transcript text.
func (t *Transcriber) Transcribe(ctx context.Context, inputPath string) (string, error) {
	command := strings.TrimSpace(t.Command)
	if command == "" {
		return "", ErrUnconfigured
	}
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return "", ErrUnconfigured
	}
	ctx, cancel := context.WithTimeout(ctx, t.timeout())
	defer cancel()

	src := inputPath
	if !strings.EqualFold(filepath.Ext(inputPath), ".wav") {
		if converted, cleanup, err := t.toWAV(ctx, inputPath); err == nil {
			src = converted
			defer cleanup()
		}
		// Without ffmpeg the configured command still gets the original file.
	}

	out, err := os.CreateTemp("", "ideas-transcript-*.txt")
	if err != nil {
		return "", err
	}
	outName := out.Name()
	_ = out.Close()
	defer os.Remove(outName)

	argv := make([]string, 0, len(fields))
	hasInput, hasOutput := false, false
	for _, f := range fields {
		if strings.Contains(f, "{input}") {
			hasInput = true
			f = strings.ReplaceAll(f, "{input}", src)
		}
		if strings.Contains(f, "{output}") {
			hasOutput = true
			f = strings.ReplaceAll(f, "{output}", outName)
		}
		if strings.Contains(f, "{model}") {
			f = strings.ReplaceAll(f, "{model}", t.ModelPath)
		}
		argv = append(argv, f)
	}
	if !hasInput {
		argv = append(argv, src)
	}
	if !hasOutput {
		argv = append(argv, outName)
	}

	var stderr cappedBuffer
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("transcription timed out: %w", ctx.Err())
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			return "", fmt.Errorf("transcription failed: %w", err)
		}
		return "", fmt.Errorf("transcription failed: %w (%s)", err, msg)
	}
	data, err := os.ReadFile(outName)
	if err != nil {
		return "", err
	}
	text := strings.TrimSpace(string(data))
	if text == "" {
		return "", errors.New("transcription produced no text")
	}
	return text, nil
}

func (t *Transcriber) toWAV(ctx context.Context, inputPath string) (string, func(), error) {
	ffmpeg := t.FFmpeg
	if ffmpeg == "" {
		ffmpeg = "ffmpeg"
	}
	bin, err := exec.LookPath(ffmpeg)
	if err != nil {
		return "", func() {}, err
	}
	dir, err := os.MkdirTemp("", "ideas-audio-*")
	if err != nil {
		return "", func() {}, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	dst := filepath.Join(dir, "input.wav")
	var stderr cappedBuffer
	cmd := exec.CommandContext(ctx, bin, "-y", "-i", inputPath, "-ar", "16000", "-ac", "1", dst)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		cleanup()
		return "", func() {}, fmt.Errorf("audio conversion failed: %w", err)
	}
	return dst, cleanup, nil
}

// cappedBuffer keeps the last part of a process log so an error message stays
// bounded.
type cappedBuffer struct{ buf bytes.Buffer }

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if c.buf.Len() < 4096 {
		room := 4096 - c.buf.Len()
		if len(p) > room {
			p = p[:room]
		}
		c.buf.Write(p)
	}
	return len(p), nil
}

func (c *cappedBuffer) String() string { return c.buf.String() }

// JobPayload is the transcribe job input. IdeaID binds the job to its idea so
// deleting the idea removes the job; the handler still works from the asset.
type JobPayload struct {
	AssetID string `json:"asset_id"`
	IdeaID  string `json:"idea_id,omitempty"`
}

// Handler transcribes one audio asset and stores the text as an AI result of
// the current idea revision.
func Handler(t *Transcriber, st *store.Store) jobs.Handler {
	return func(ctx context.Context, j store.Job) error {
		var p JobPayload
		if err := json.Unmarshal([]byte(j.Payload), &p); err != nil {
			return fmt.Errorf("invalid transcribe payload: %w", err)
		}
		if p.AssetID == "" {
			return errors.New("transcribe payload needs asset_id")
		}
		a, err := st.AssetAnyUser(ctx, p.AssetID)
		if err != nil {
			return fmt.Errorf("transcribe asset: %w", err)
		}
		if a.OwnerID != j.OwnerID {
			return store.ErrNotFound
		}
		if a.Kind != "audio" {
			return errors.New("transcribe needs an audio asset")
		}
		// A blocked asset never reaches a model: red is a hard block, yellow
		// waits for the owner's approval of the anonymized preview.
		if a.Red || (a.Yellow && !a.YellowApproved) {
			return store.ErrAssetBlocked
		}
		text, err := t.Transcribe(ctx, media.OriginalPath(st.DataDir, a.StoredName))
		if err != nil {
			return err
		}
		rev, err := st.IdeaRevision(ctx, j.OwnerID, a.IdeaID)
		if err != nil {
			return err
		}
		if err := st.SaveAIResultOnce(ctx, j.OwnerID, a.IdeaID, rev, "transcript", text); err != nil {
			return err
		}
		return st.ReindexIdea(ctx, a.IdeaID)
	}
}
