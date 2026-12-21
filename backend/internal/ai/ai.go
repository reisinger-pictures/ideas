// Package ai is the optional OpenAI-compatible text adapter. It validates the
// model answer against a strict schema and only ever sees idea text: never red
// assets, person links or file names.
package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/reisinger-pictures/ideas/backend/internal/jobs"
	"github.com/reisinger-pictures/ideas/backend/internal/redact"
	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

// ErrUnconfigured is returned when no AI endpoint is configured. There is no
// cloud fallback.
var ErrUnconfigured = errors.New("AI is not configured")

type Client struct {
	BaseURL string
	APIKey  string
	Model   string
	HTTP    *http.Client
}

func New(baseURL, apiKey, model string) *Client {
	return &Client{
		BaseURL: strings.TrimRight(baseURL, "/"),
		APIKey:  apiKey,
		Model:   model,
		HTTP:    &http.Client{Timeout: 60 * time.Second},
	}
}

func (c *Client) Enabled() bool { return c != nil && c.BaseURL != "" && c.Model != "" }

// Field describes one allowed answer field.
type Field struct {
	Type     string // "string", "strings", "number", "bool"
	Required bool
	MaxLen   int
	MaxItems int
	Enum     []string
}

// Schema is strict: unknown fields are rejected.
type Schema map[string]Field

func (s Schema) Validate(v map[string]any) error {
	for k := range v {
		if _, ok := s[k]; !ok {
			return fmt.Errorf("unexpected field %q", k)
		}
	}
	for k, f := range s {
		raw, ok := v[k]
		if !ok {
			if f.Required {
				return fmt.Errorf("missing field %q", k)
			}
			continue
		}
		switch f.Type {
		case "string":
			str, ok := raw.(string)
			if !ok {
				return fmt.Errorf("field %q must be a string", k)
			}
			if f.MaxLen > 0 && len([]rune(str)) > f.MaxLen {
				return fmt.Errorf("field %q is too long", k)
			}
			if len(f.Enum) > 0 && !contains(f.Enum, str) {
				return fmt.Errorf("field %q has a value outside the allowed set", k)
			}
		case "strings":
			arr, ok := raw.([]any)
			if !ok {
				return fmt.Errorf("field %q must be a list of strings", k)
			}
			if f.MaxItems > 0 && len(arr) > f.MaxItems {
				return fmt.Errorf("field %q has too many items", k)
			}
			for _, item := range arr {
				str, ok := item.(string)
				if !ok {
					return fmt.Errorf("field %q must be a list of strings", k)
				}
				if f.MaxLen > 0 && len([]rune(str)) > f.MaxLen {
					return fmt.Errorf("field %q has an item that is too long", k)
				}
			}
		case "number":
			if _, ok := raw.(float64); !ok {
				return fmt.Errorf("field %q must be a number", k)
			}
		case "bool":
			if _, ok := raw.(bool); !ok {
				return fmt.Errorf("field %q must be a boolean", k)
			}
		default:
			return fmt.Errorf("unsupported field type for %q", k)
		}
	}
	return nil
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// Complete asks the model for a JSON object and validates it against schema.
func (c *Client) Complete(ctx context.Context, system, user string, schema Schema) (map[string]any, error) {
	if !c.Enabled() {
		return nil, ErrUnconfigured
	}
	body := map[string]any{
		"model": c.Model,
		"messages": []map[string]string{
			{"role": "system", "content": system},
			{"role": "user", "content": user},
		},
		"temperature":     0.4,
		"response_format": map[string]string{"type": "json_object"},
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/chat/completions", bytes.NewReader(raw))
	if err != nil {
		return nil, requestError(c.BaseURL, err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		// Transport errors embed the request URL, which may carry a query
		// token. Return the host and the redacted cause only, never the full
		// URL; a redirect error can nest another *url.Error, so unwrap them
		// all.
		var uerr *url.Error
		for errors.As(err, &uerr) && uerr.Err != nil {
			err = uerr.Err
		}
		return nil, fmt.Errorf("AI request to %s failed: %w", req.URL.Host, redact.Wrap(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("AI request failed with status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	var answer struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(data, &answer); err != nil {
		return nil, fmt.Errorf("AI answer is not valid JSON: %w", err)
	}
	if len(answer.Choices) == 0 {
		return nil, errors.New("AI answer is empty")
	}
	content := strings.TrimSpace(answer.Choices[0].Message.Content)
	var out map[string]any
	if err := json.Unmarshal([]byte(content), &out); err != nil {
		extracted, ok := extractObject(content)
		if !ok {
			return nil, fmt.Errorf("AI answer is not a JSON object: %w", err)
		}
		if err := json.Unmarshal([]byte(extracted), &out); err != nil {
			return nil, fmt.Errorf("AI answer is not a JSON object: %w", err)
		}
	}
	if err := schema.Validate(out); err != nil {
		return nil, fmt.Errorf("AI answer rejected: %w", err)
	}
	return out, nil
}

// requestError reports a failed request creation without echoing the URL: the
// parse error contains it and it may carry userinfo or a query token. Only the
// base URL host and the redacted cause are kept.
func requestError(baseURL string, err error) error {
	if u, perr := url.Parse(baseURL); perr == nil {
		return fmt.Errorf("AI request to %s failed: %w", u.Host, redact.Wrap(err))
	}
	return fmt.Errorf("AI request failed: %w", redact.Wrap(err))
}

func extractObject(s string) (string, bool) {
	start := strings.IndexByte(s, '{')
	end := strings.LastIndexByte(s, '}')
	if start < 0 || end <= start {
		return "", false
	}
	return s[start : end+1], true
}

// Input is everything the AI is allowed to see. It deliberately has no field
// for assets, file names or person links.
type Input struct {
	Title string
	Body  string
	Tags  []string
}

func NewInput(i store.Idea) Input {
	return Input{Title: i.Title, Body: i.Body, Tags: i.Tags}
}

const systemPrompt = `You help organize photo ideas. Answer in German.
Use only the text the user provides. Never invent people, places or file names.
Reply with a single JSON object and nothing else.`

func truncate(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max])
}

func contextText(in Input) string {
	var b strings.Builder
	b.WriteString("Titel: ")
	b.WriteString(truncate(in.Title, 300))
	b.WriteString("\nNotiz: ")
	b.WriteString(truncate(in.Body, 4000))
	if len(in.Tags) > 0 {
		b.WriteString("\nTags: ")
		b.WriteString(strings.Join(in.Tags, ", "))
	}
	return b.String()
}

func TitlePrompt(in Input) (string, string) {
	return systemPrompt, "Schlage einen kurzen Titel vor.\n" + contextText(in) +
		"\nAntworte als {\"title\": \"...\"}."
}

func TagsPrompt(in Input) (string, string) {
	return systemPrompt, "Schlage höchstens 5 kurze Tags vor.\n" + contextText(in) +
		"\nAntworte als {\"tags\": [\"...\"]}."
}

func SummaryPrompt(in Input) (string, string) {
	return systemPrompt, "Fasse die Idee in zwei bis drei Sätzen zusammen.\n" + contextText(in) +
		"\nAntworte als {\"summary\": \"...\"}."
}

func PresentationPrompt(in Input) (string, string) {
	return systemPrompt, "Schreibe einen kurzen Präsentationstext für ein Moodboard.\n" + contextText(in) +
		"\nAntworte als {\"text\": \"...\"}."
}

func VariantsPrompt(in Input) (string, string) {
	return systemPrompt, "Beschreibe drei mögliche Bildvarianten als Stichpunkte.\n" + contextText(in) +
		"\nAntworte als {\"variants\": [\"...\"]}."
}

// Schemas of the supported answer kinds.
func schemaFor(kind string) Schema {
	switch kind {
	case "title":
		return Schema{"title": {Type: "string", Required: true, MaxLen: 120}}
	case "tags":
		return Schema{"tags": {Type: "strings", Required: true, MaxItems: 5, MaxLen: 40}}
	case "presentation":
		return Schema{"text": {Type: "string", Required: true, MaxLen: 2000}}
	case "variants":
		return Schema{"variants": {Type: "strings", Required: true, MaxItems: 3, MaxLen: 400}}
	default: // summary
		return Schema{"summary": {Type: "string", Required: true, MaxLen: 2000}}
	}
}

func promptFor(kind string, in Input) (string, string) {
	switch kind {
	case "title":
		return TitlePrompt(in)
	case "tags":
		return TagsPrompt(in)
	case "presentation":
		return PresentationPrompt(in)
	case "variants":
		return VariantsPrompt(in)
	default:
		return SummaryPrompt(in)
	}
}

// JobPayload is the ai-variant job input.
type JobPayload struct {
	IdeaID   string `json:"idea_id"`
	Revision int    `json:"revision"`
	Kind     string `json:"kind"`
}

// Handler generates one AI result for the exact idea revision it was queued
// for. A newer revision makes the job a no-op instead of overwriting an edit.
func Handler(c *Client, st *store.Store) jobs.Handler {
	return func(ctx context.Context, j store.Job) error {
		var p JobPayload
		if err := json.Unmarshal([]byte(j.Payload), &p); err != nil {
			return fmt.Errorf("invalid ai-variant payload: %w", err)
		}
		if p.IdeaID == "" {
			return errors.New("ai-variant payload needs idea_id")
		}
		idea, err := st.GetIdea(ctx, j.OwnerID, p.IdeaID)
		if err != nil {
			return fmt.Errorf("ai-variant idea: %w", err)
		}
		current, err := st.IdeaRevision(ctx, j.OwnerID, p.IdeaID)
		if err != nil {
			return err
		}
		if p.Revision > 0 && current != p.Revision {
			return nil
		}
		kind := p.Kind
		if kind == "" {
			kind = "summary"
		}
		system, user := promptFor(kind, NewInput(idea))
		out, err := c.Complete(ctx, system, user, schemaFor(kind))
		if err != nil {
			return err
		}
		content, err := json.Marshal(out)
		if err != nil {
			return err
		}
		return st.SaveAIResultOnce(ctx, j.OwnerID, p.IdeaID, current, kind, string(content))
	}
}
