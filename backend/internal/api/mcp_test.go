package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/reisinger-pictures/ideas/backend/internal/mcp"
)

func mcpCall(t *testing.T, a *testApp, u *testUser, id int, method string, params any) map[string]any {
	t.Helper()
	payload := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		payload["params"] = params
	}
	resp := a.jsonRequest(u, http.MethodPost, "/mcp", payload)
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("%s status = %d", method, resp.StatusCode)
	}
	return decode(t, resp)
}

func mcpTool(t *testing.T, a *testApp, u *testUser, id int, name string, args any) map[string]any {
	t.Helper()
	out := mcpCall(t, a, u, id, "tools/call", map[string]any{"name": name, "arguments": args})
	result, ok := out["result"].(map[string]any)
	if !ok {
		t.Fatalf("no tool result for %s: %+v", name, out)
	}
	return result
}

func mcpText(t *testing.T, result map[string]any) string {
	t.Helper()
	items, _ := result["content"].([]any)
	if len(items) == 0 {
		return ""
	}
	first, _ := items[0].(map[string]any)
	text, _ := first["text"].(string)
	return text
}

// TestMCPContractIsReadOnlyAndOwnerScoped is the contract proof of F08: the
// MCP surface answers only reads of the caller's own ideas, exposes an
// explicit field allowlist and returns no content for a foreign idea.
func TestMCPContractIsReadOnlyAndOwnerScoped(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	bob := a.login("bob@example.test")

	idea := a.createIdea(alice, "Geheime Idee")
	ideaID := idea["id"].(string)

	// Private material around the idea that MCP must never return.
	resp := a.jsonRequest(alice, http.MethodPost, "/api/ideas/"+ideaID+"/person-links", map[string]string{"note": "Person Vertraulich"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("person link = %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = a.jsonRequest(alice, http.MethodPost, "/api/ideas/"+ideaID+"/tags", map[string]any{"tags": []string{"strand"}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("tags = %d", resp.StatusCode)
	}
	resp.Body.Close()
	up := a.upload(alice, ideaID, "privat.jpg", testJPEG(t))
	if up.StatusCode != http.StatusCreated {
		t.Fatalf("upload = %d", up.StatusCode)
	}
	assetID := decode(t, up)["asset"].(map[string]any)["id"].(string)
	resp = a.jsonRequest(alice, http.MethodPost, "/api/ideas/"+ideaID+"/assets/"+assetID+"/comment",
		map[string]string{"raw": "Kommentar Vertraulich", "take": "ja"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("comment = %d", resp.StatusCode)
	}
	resp.Body.Close()

	// Anonymous callers get no MCP at all.
	anon := a.do(a.newClient(), http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`), nil, "application/json")
	if anon.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous mcp = %d", anon.StatusCode)
	}
	anon.Body.Close()

	// Malformed JSON is a JSON-RPC parse error, not an HTML error page.
	bad := a.do(alice.client, http.MethodPost, "/mcp", strings.NewReader("{"), alice, "application/json")
	if bad.StatusCode != http.StatusOK {
		t.Fatalf("malformed mcp status = %d", bad.StatusCode)
	}
	badError := decode(t, bad)["error"].(map[string]any)
	if badError["code"] != float64(-32700) {
		t.Fatalf("parse error code = %v", badError["code"])
	}

	// initialize: tools only, no write or resource capability.
	init := mcpCall(t, a, alice, 1, "initialize", map[string]any{
		"protocolVersion": mcp.ProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "contract-test", "version": "1"},
	})
	initResult := init["result"].(map[string]any)
	if initResult["protocolVersion"] != mcp.ProtocolVersion {
		t.Fatalf("protocol version = %v", initResult["protocolVersion"])
	}
	caps := initResult["capabilities"].(map[string]any)
	if _, ok := caps["tools"]; !ok {
		t.Fatalf("missing tools capability: %+v", caps)
	}
	for _, forbidden := range []string{"resources", "prompts", "logging", "completions"} {
		if _, ok := caps[forbidden]; ok {
			t.Fatalf("unexpected capability %q: %+v", forbidden, caps)
		}
	}

	// notifications get no body.
	note := a.jsonRequest(alice, http.MethodPost, "/mcp", map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	if note.StatusCode != http.StatusAccepted {
		t.Fatalf("notification status = %d", note.StatusCode)
	}
	if raw := body(t, note); raw != "" {
		t.Fatalf("notification body = %q", raw)
	}

	// tools/list: two read tools, no write verb.
	listed := mcpCall(t, a, alice, 2, "tools/list", nil)["result"].(map[string]any)["tools"].([]any)
	names := map[string]bool{}
	for _, item := range listed {
		tool := item.(map[string]any)
		name := tool["name"].(string)
		names[name] = true
		annotations, _ := tool["annotations"].(map[string]any)
		if annotations["readOnlyHint"] != true {
			t.Fatalf("%s is not marked read-only: %+v", name, tool)
		}
		for _, verb := range []string{"create", "update", "delete", "add", "set", "upload", "grant", "revoke"} {
			if strings.Contains(name, verb) {
				t.Fatalf("write-looking tool %q in %+v", name, names)
			}
		}
	}
	if len(names) != 2 || !names["ideas_list"] || !names["ideas_get"] {
		t.Fatalf("tools = %+v", names)
	}
	write := mcpCall(t, a, alice, 3, "tools/call", map[string]any{"name": "ideas_create", "arguments": map[string]any{"title": "x"}})
	if _, ok := write["error"]; !ok {
		t.Fatalf("a write tool must not exist: %+v", write)
	}
	unknown := mcpCall(t, a, alice, 4, "resources/write", nil)
	if _, ok := unknown["error"]; !ok {
		t.Fatalf("unknown method must fail: %+v", unknown)
	}

	// Own idea: only the allowlisted fields, no private material.
	own := mcpTool(t, a, alice, 5, "ideas_get", map[string]any{"id": ideaID})
	text := mcpText(t, own)
	var view map[string]any
	if err := json.Unmarshal([]byte(text), &view); err != nil {
		t.Fatalf("idea view is not JSON: %v (%q)", err, text)
	}
	allowed := map[string]bool{
		"id": true, "title": true, "body": true, "status": true,
		"tags": true, "created_at": true, "updated_at": true, "revision": true,
	}
	for key := range view {
		if !allowed[key] {
			t.Fatalf("MCP leaked field %q: %+v", key, view)
		}
	}
	if view["title"] != "Geheime Idee" || view["body"] != "Geheimer Text" {
		t.Fatalf("own idea = %+v", view)
	}
	if tags, _ := view["tags"].([]any); len(tags) != 1 || tags[0] != "strand" {
		t.Fatalf("own tags = %+v", view["tags"])
	}
	for _, secret := range []string{"Person Vertraulich", "Kommentar Vertraulich", assetID, "owner_id", "cover_asset_id", "image_asset_ids", bob.email} {
		if strings.Contains(text, secret) {
			t.Fatalf("MCP leaked %q: %s", secret, text)
		}
	}

	// Search must not become an oracle for private fields: this term exists
	// only in a comment, which the app search indexes but MCP must not match.
	appSearch := decode(t, a.jsonRequest(alice, http.MethodGet, "/api/ideas?q=Vertraulich", nil))["ideas"].([]any)
	if len(appSearch) != 1 {
		t.Fatalf("test setup: comment not in the app search index: %+v", appSearch)
	}
	var mcpSearch struct {
		Ideas []map[string]any `json:"ideas"`
	}
	if err := json.Unmarshal([]byte(mcpText(t, mcpTool(t, a, alice, 11, "ideas_list", map[string]any{"query": "Vertraulich"}))), &mcpSearch); err != nil {
		t.Fatalf("MCP search answer: %v", err)
	}
	if len(mcpSearch.Ideas) != 0 {
		t.Fatalf("MCP search matched a private comment: %+v", mcpSearch.Ideas)
	}

	// A foreign idea returns no content at all.
	foreign := mcpTool(t, a, bob, 6, "ideas_get", map[string]any{"id": ideaID})
	if items, _ := foreign["content"].([]any); len(items) != 0 {
		t.Fatalf("foreign idea returned content: %+v", foreign)
	}
	if foreign["isError"] != true {
		t.Fatalf("foreign idea must be an error: %+v", foreign)
	}
	if raw, _ := json.Marshal(foreign); strings.Contains(string(raw), "Geheime Idee") || strings.Contains(string(raw), "Geheimer Text") {
		t.Fatalf("foreign idea response leaks content: %s", raw)
	}

	// A missing id answers exactly like a foreign one: no existence oracle.
	missing := mcpTool(t, a, bob, 7, "ideas_get", map[string]any{"id": "idea_gibt_es_nicht"})
	if items, _ := missing["content"].([]any); len(items) != 0 || missing["isError"] != true {
		t.Fatalf("missing idea = %+v", missing)
	}

	// A grant opens the app reader view but not the agent surface: MCP stays
	// owner-scoped.
	resp = a.jsonRequest(alice, http.MethodPost, "/api/ideas/"+ideaID+"/grants", map[string]string{"email": bob.email})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("grant = %d", resp.StatusCode)
	}
	resp.Body.Close()
	if reader := decode(t, a.jsonRequest(bob, http.MethodGet, "/api/ideas/"+ideaID, nil)); reader["role"] != "reader" {
		t.Fatalf("granted app role = %v", reader["role"])
	}
	granted := mcpTool(t, a, bob, 8, "ideas_get", map[string]any{"id": ideaID})
	if items, _ := granted["content"].([]any); len(items) != 0 {
		t.Fatalf("MCP must stay owner-scoped despite a grant: %+v", granted)
	}

	// List answers are owner-scoped too.
	bobList := mcpText(t, mcpTool(t, a, bob, 9, "ideas_list", map[string]any{}))
	if strings.Contains(bobList, "Geheime Idee") {
		t.Fatalf("foreign idea in list: %s", bobList)
	}
	aliceList := mcpText(t, mcpTool(t, a, alice, 10, "ideas_list", map[string]any{"query": "Geheime"}))
	if !strings.Contains(aliceList, "Geheime Idee") {
		t.Fatalf("own idea missing from list: %s", aliceList)
	}
}
