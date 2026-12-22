# MCP and quick capture

This document describes the F08 slice in the tree: a bounded read-only MCP
surface, a browser extension and a native share helper. It is part of the
0.2.0 scope; the read-only MCP access is implemented, the extension and the
share helper live next to the web shell.

## MCP (read-only)

The endpoint is `POST /mcp`, JSON-RPC 2.0 over HTTP. The implementation lives
in `backend/internal/mcp`; `backend/internal/api/mcp.go` wires it to the
router.

### Authentication

MCP reuses the existing session mechanism of the app: the `ideas_session`
cookie and the `X-CSRF-Token` header (the token comes from `GET /api/me`). The
endpoint is guarded by the same `require` middleware as every other API
mutation. There is **no** separate MCP token, OAuth flow or API key yet; an MCP
client has to use a browser session of the account.

### Contract

Supported methods:

| Method | Answer |
| --- | --- |
| `initialize` | protocol version `2025-06-18`, `tools` capability only, server info |
| `ping` | empty result |
| `tools/list` | the two read tools below |
| `tools/call` | result of one read tool |

Notifications (messages without an `id`, for example
`notifications/initialized`) are accepted with HTTP 202 and no body. Unknown
methods answer `-32601`, malformed JSON `-32700`, unknown tools `-32602`.
JSON-RPC batches, `resources`, `prompts`, `logging`, `completions`, sampling
and elicitation are not implemented.

### Tools

- `ideas_list` – lists the caller's own ideas, newest change first, with the
  optional filters `query`, `status`, `tag`, `limit` (1–100, default 50) and
  `offset`.
- `ideas_get` – reads one idea by `id`.

Both tools carry `readOnlyHint: true`. There is no create, update, delete,
upload, grant or tag tool.

### Field allowlist

An MCP answer contains exactly these fields of an idea:

`id`, `title`, `body`, `status`, `tags`, `created_at`, `updated_at`,
`revision`.

It never contains `owner_id`, media or asset ids, stored file names, content
hashes, person links, comments, grants, sources, link candidates or AI
results.

### Access scope

Every lookup is owner-scoped: `store.GetIdea` and `store.ListIdeas` filter on
the authenticated account. A foreign idea and a missing idea answer the same
way: `content: []` with `isError: true`, so the surface is no existence
oracle. Ideas shared through a read grant are readable in the app but are
deliberately not exposed over MCP in this slice.

## Quick capture

`GET /capture` renders a German form prefilled from `title`, `text` and `url`;
`POST /capture` creates the idea with the signed-in session. The form carries
its CSRF token in the body and checks the same Origin rule as other browser
mutations. It accepts no files: no private media is transferred.

- `extension/` – Manifest V3 browser extension (Chrome/Edge). It has only the
  `contextMenus` and `storage` permissions, no host permission, and opens the
  capture page for a selection, a link or the current page. It carries no
  credentials: account separation comes from the browser session the capture
  page runs in. The captured text is part of the opened URL and therefore
  visible in the browser history of that profile.
- `scripts/ideas-share.mjs` – desktop share helper for platforms without a
  Web Share Target. It opens the same capture page and accepts only text, a
  title and a link; `--file` is refused.
- `web/` – the existing PWA share target remains the path on Android.

## Not implemented

- MCP OAuth / bearer tokens and per-client consent.
- MCP resources, prompts, sampling, elicitation, logging and SSE streaming.
- MCP access to shared ideas, media, comments or AI results.
- A packaged extension for a browser store; the folder is loaded unpacked.
- Native share extensions for iOS/iPadOS/macOS; the desktop helper opens the
  capture page in the browser instead.
- Uploading media from the extension or the helper.

## Checks

```sh
cd backend && go test -tags sqlite_fts5 ./internal/api -run 'MCP|Capture'
node --test extension/lib.test.mjs scripts/ideas-share.test.mjs
```
