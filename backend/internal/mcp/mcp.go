// Package mcp implements the minimal read-only Model Context Protocol
// surface of Ideas: JSON-RPC 2.0 over HTTP with two read tools and no write
// methods. Media, person links, comments, grants and sources are never part
// of an answer.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

// ProtocolVersion is the MCP revision this server answers with.
const ProtocolVersion = "2025-06-18"

// MaxRequestBytes bounds one JSON-RPC request body.
const MaxRequestBytes = 1 << 20

// JSON-RPC error codes (the subset this server can produce).
const (
	codeParse          = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
)

// Reader is the owner-scoped read surface the MCP server needs. Both methods
// take the authenticated account and filter on it.
type Reader interface {
	ListIdeas(ctx context.Context, f store.ListFilter) ([]store.Idea, error)
	GetIdea(ctx context.Context, ownerID, id string) (store.Idea, error)
}

// Handler answers MCP requests for one authenticated account at a time.
type Handler struct {
	reader Reader
}

// New wires the handler to an owner-scoped reader.
func New(reader Reader) *Handler { return &Handler{reader: reader} }

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type toolResult struct {
	Content []toolContent `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

// ideaView is the explicit allowlist of idea fields the MCP surface exposes.
// It deliberately has no owner id, no media asset ids, no person links, no
// comments, no grants and no sources.
type ideaView struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Body      string   `json:"body"`
	Status    string   `json:"status"`
	Tags      []string `json:"tags"`
	CreatedAt string   `json:"created_at"`
	UpdatedAt string   `json:"updated_at"`
	Revision  int      `json:"revision"`
}

func viewOf(i store.Idea) ideaView {
	tags := i.Tags
	if tags == nil {
		tags = []string{}
	}
	return ideaView{
		ID:        i.ID,
		Title:     i.Title,
		Body:      i.Body,
		Status:    i.Status,
		Tags:      tags,
		CreatedAt: i.CreatedAt,
		UpdatedAt: i.UpdatedAt,
		Revision:  i.Revision,
	}
}

// Handle processes one JSON-RPC message for userID. The second return value
// is false for a notification: MCP notifications get no response body.
func (h *Handler) Handle(ctx context.Context, userID string, raw []byte) ([]byte, bool) {
	if trimmed := strings.TrimSpace(string(raw)); strings.HasPrefix(trimmed, "[") {
		// Batches are not part of the MCP revision implemented here.
		return marshal(response{JSONRPC: "2.0", Error: &rpcError{Code: codeInvalidRequest, Message: "invalid request"}}), true
	}
	var req request
	if err := json.Unmarshal(raw, &req); err != nil {
		return marshal(response{JSONRPC: "2.0", Error: &rpcError{Code: codeParse, Message: "parse error"}}), true
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		return marshal(response{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: codeInvalidRequest, Message: "invalid request"}}), true
	}
	if len(req.ID) == 0 {
		// notifications/initialized and other notifications have no answer.
		return nil, false
	}
	switch req.Method {
	case "initialize":
		return marshal(response{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{
			"protocolVersion": ProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "ideas", "version": "0.1.0"},
			"instructions": "Read-only access to your own Ideas entries. " +
				"Media, person notes, comments, grants and sources are never exposed.",
		}}), true
	case "ping":
		return marshal(response{JSONRPC: "2.0", ID: req.ID, Result: struct{}{}}), true
	case "tools/list":
		return marshal(response{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"tools": tools()}}), true
	case "tools/call":
		return h.callTool(ctx, userID, req), true
	default:
		return marshal(response{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: codeMethodNotFound, Message: "method not found"}}), true
	}
}

func (h *Handler) callTool(ctx context.Context, userID string, req request) []byte {
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil || params.Name == "" {
		return marshal(response{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: codeInvalidParams, Message: "invalid params"}})
	}
	var result toolResult
	switch params.Name {
	case "ideas_list":
		result = h.list(ctx, userID, params.Arguments)
	case "ideas_get":
		result = h.get(ctx, userID, params.Arguments)
	default:
		// Unknown names include every write verb: this server has no write tools.
		return marshal(response{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: codeInvalidParams, Message: "unknown tool"}})
	}
	return marshal(response{JSONRPC: "2.0", ID: req.ID, Result: result})
}

func (h *Handler) list(ctx context.Context, userID string, raw json.RawMessage) toolResult {
	var args struct {
		Query  string `json:"query"`
		Status string `json:"status"`
		Tag    string `json:"tag"`
		Limit  int    `json:"limit"`
		Offset int    `json:"offset"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &args); err != nil {
			return toolError("arguments must be an object")
		}
	}
	if args.Limit <= 0 || args.Limit > 100 {
		args.Limit = 50
	}
	if args.Offset < 0 {
		args.Offset = 0
	}
	ideas, err := h.reader.ListIdeas(ctx, store.ListFilter{
		OwnerID: userID,
		Query:   strings.TrimSpace(args.Query),
		Status:  strings.TrimSpace(args.Status),
		Tag:     strings.TrimSpace(args.Tag),
		Limit:   args.Limit,
		Offset:  args.Offset,
		// Search only over the fields this surface may return.
		TextOnly: true,
	})
	if err != nil {
		return toolError("could not read ideas")
	}
	views := make([]ideaView, 0, len(ideas))
	for _, idea := range ideas {
		views = append(views, viewOf(idea))
	}
	return toolJSON(map[string]any{"ideas": views})
}

func (h *Handler) get(ctx context.Context, userID string, raw json.RawMessage) toolResult {
	var args struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &args); err != nil || strings.TrimSpace(args.ID) == "" {
		return toolError("id is required")
	}
	idea, err := h.reader.GetIdea(ctx, userID, strings.TrimSpace(args.ID))
	if errors.Is(err, store.ErrNotFound) {
		// A foreign idea and a missing one answer identically: no content and
		// no hint that the id belongs to another account.
		return toolResult{Content: []toolContent{}, IsError: true}
	}
	if err != nil {
		return toolError("could not read the idea")
	}
	return toolJSON(viewOf(idea))
}

func tools() []map[string]any {
	annotations := map[string]any{
		"readOnlyHint":    true,
		"destructiveHint": false,
		"idempotentHint":  true,
		"openWorldHint":   false,
	}
	return []map[string]any{
		{
			"name":        "ideas_list",
			"description": "List your own Ideas entries, newest change first. Returns text fields only.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query":  map[string]any{"type": "string", "description": "Full-text search over title, text and tags."},
					"status": map[string]any{"type": "string", "description": "Optional status filter (inbox, developed, planned, done, paused, dropped)."},
					"tag":    map[string]any{"type": "string", "description": "Only ideas with this tag."},
					"limit":  map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "default": 50},
					"offset": map[string]any{"type": "integer", "minimum": 0, "default": 0},
				},
				"additionalProperties": false,
			},
			"annotations": annotations,
		},
		{
			"name":        "ideas_get",
			"description": "Read one of your own Ideas entries by id. Returns text fields only.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id": map[string]any{"type": "string", "description": "The idea id."},
				},
				"required":             []string{"id"},
				"additionalProperties": false,
			},
			"annotations": annotations,
		},
	}
}

func toolJSON(v any) toolResult {
	raw, err := json.Marshal(v)
	if err != nil {
		return toolError("could not encode the answer")
	}
	return toolResult{Content: []toolContent{{Type: "text", Text: string(raw)}}}
}

func toolError(message string) toolResult {
	return toolResult{Content: []toolContent{{Type: "text", Text: message}}, IsError: true}
}

func marshal(v any) []byte {
	raw, err := json.Marshal(v)
	if err != nil {
		return []byte(`{"jsonrpc":"2.0","error":{"code":-32603,"message":"internal error"}}`)
	}
	return raw
}
