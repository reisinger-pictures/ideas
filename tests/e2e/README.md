# End-to-end tests

Playwright tests that drive the real Ideas app: the Rune PWA (canvas UI with an
accessibility mirror) and the Go backend behind it. The UI is German; the test
code and this document are English, the test titles are German.

No real customer data, private images or real accounts are used. Every identity
is a loopback test identity and every image is generated synthetically.

## Prerequisites

- Node.js 20+ and npm (only for the test runner; nothing is built on the host).
- Python 3 (standard library only) for the synthetic fixtures.
- The app running in the compose **test profile** with `IDEAS_TEST_MODE=1`:

  ```sh
  docker compose --profile test up -d --build test
  ```

  It is published on `127.0.0.1:8081` and sets
  `IDEAS_PUBLIC_URL=http://127.0.0.1:8081`. Test identities are only accepted
  on loopback; private container addresses only with
  `IDEAS_TEST_ALLOW_PRIVATE=1`, which the test profile sets.

## Run

```sh
cd tests/e2e
npm ci
npx playwright install chromium      # once per machine
E2E_BASE_URL=http://127.0.0.1:8081 npm test
```

The config default is `http://127.0.0.1:8081` (not `localhost`): the compose
test profile advertises itself under that origin, and the backend rejects
browser mutations whose `Origin` does not match `IDEAS_PUBLIC_URL`.

Interactive mode with the Playwright UI:

```sh
npm run test:ui
```

The app is started outside the runner (compose), so the config has no
`webServer` entry.

## Environment variables

| Variable       | Default                 | Meaning                                              |
| -------------- | ----------------------- | ---------------------------------------------------- |
| `E2E_BASE_URL` | `http://127.0.0.1:8081` | Origin of the running app (the compose test profile). |
| `CI`           | unset                   | Enables retries (1), a single worker and the GitHub reporter. |

No secrets are needed: test-login creates identities locally.

## How the tests see the canvas UI

The app renders on `canvas[data-rune-canvas]` and mirrors its semantics into
`[data-rune-a11y]`. Before the wasm boots, the specs set
`globalThis.RUNE_AUTOMATION = true` via `addInitScript`; in that mode mirrored
controls accept ordinary Playwright clicks, fills and value assertions (see
Rune's `WEB.md`, section "Driving the mirror from Playwright").

UI specs also set `globalThis.RUNE_CPU_FIRST = 'only'`: CI runners and this
development host have no GPU, and Chromium's SwiftShader WebGPU adapter fails
Rune's swapchain probe (`Instance dropped in popErrorScope`). CPU-first runs the
real Rune UI deterministically; the GPU handover itself is not exercised by
the browser suite. `99-no-gpu.spec.ts` deliberately leaves the setting alone and
checks the automatic degradation path.

Where a control is not mirrored yet, the spec falls back to the API (or is
marked `fixme` with a reference). UI assertions are therefore resilient: they
read text from the mirror, not pixels.

## What is covered

| Spec              | Covers |
| ----------------- | ------ |
| `01-auth.spec.ts` | Test-login with two accounts, inbox canvas, `/api/me` identity, logout. |
| `02-capture.spec.ts` | Capturing a text idea (UI if mirrored, else API), list rendering, `GET /api/ideas`. |
| `03-isolation.spec.ts` | User B cannot reach A's idea or asset by list, guessed id, search or media URL. |
| `04-share.spec.ts` | Publishing a board, guest URL `/p/{token}` without login, revoke → 404, password flow. |
| `05-privacy.spec.ts` | A red image stays out of the published stand and public media; owner preview works. |
| `06-pdf.spec.ts` | The publication PDF starts with `%PDF` and is not empty. |
| `07-reader-grant.spec.ts` | An owner grants an idea to a second account: the reader gets a read-only detail and the preview, cannot edit, and loses both after the revocation. |
| `08-yellow-approval.spec.ts` | A yellow image stays hidden from readers and blocks publishing until the owner approves it; then reader preview and guest media work. Red stays blocked. |
| `09-board-editor.spec.ts` | Board editor through the canvas UI: create from an idea, rename, change template, add text blocks, reorder, save, reload, verify; unsaved changes ask before leaving; moodboard from a multi-selection. |
| `10-notes.spec.ts` | The per-asset notes card is editable, saves all four fields and survives a reload; the back action asks before an unsaved note is dropped; the dictation card is only checked in its idle state. |
| `99-no-gpu.spec.ts` | Chromium without GPU/rasterizer: the app degrades in German and a share draft can still be saved (else `fixme`, issue I15). |

State flows inside a spec are serial; identities are unique per run
(`crypto.randomUUID`) so retries never collide.

## Flows without browser coverage

Some delivered flows have no mirrored UI key yet. They are either covered at
the HTTP level (the same contract the UI uses) or left out, never worked
around by changing the app:

- **Reader grants** (`07`): the owner-side grant management and the reader's
  entry into a shared idea are not mirrored. `detail_editor` renders
  "Geteilte Idee – nur lesbar", but the inbox only lists owned ideas, so the
  spec drives the grant API and asserts detail, assets and preview links.
- **Yellow approval** (`08`): there is no approval control and the frontend
  asset model does not expose `yellow_approved`; the spec calls
  `POST /api/assets/{id}/yellow-approval` directly and checks reader and guest
  views.
- **Link import**: no UI exists for candidate images, selecting one, importing
  or retrying a failed import. Additionally the SSRF guard only dials public
  addresses, so a local fixture page cannot be imported by the compose test
  profile. Left out.
- **AI variants**: the request route `POST /api/ideas/{id}/ai` exists, but
  there is no E2E test for it: no mirrored variants or not-configured state,
  and no real provider is called. Left out.
- **Dictation**: recording needs a real microphone. The target is chosen
  implicitly (`dictation_note_target`: first image, else the first non-audio
  asset) and there are no target chips to switch between idea and asset. `10`
  covers the notes card and the idle dictation card instead.

## Fixtures

`tests/fixtures/gen.py` writes deterministic synthetic files into
`tests/fixtures/generated/` (ignored by git):

- `normal.png` – 800x600 gradient,
- `synthetic-Rot.png`, `synthetic-Gelb.png` – red/yellow marked images,
- `broken.png` – truncated PNG for rejection tests,
- `big.txt` – long German text for a capture.

The specs call `ensureFixtures()` in `beforeAll`, which runs `python3 gen.py`
when a file is missing. The generator is committed, the binaries are not.

## Known adjustments once the real UI/API exists

- `support/api.ts` is the only place that knows endpoint paths, the multipart
  field name and the publish response shape. Adjust that table when the HTTP
  handlers land; the specs stay unchanged.
- German control names (`speichern`, `abmelden`, ...) in `support/ui.ts` are
  best-effort matches. Add the real mirrored labels or test ids there.
- The no-GPU wording regex and the share-draft steps in `99-no-gpu.spec.ts`
  need the final German copy; the draft part is `fixme` until it is mirrored
  (issue I15).
- The GPU rendering path needs a machine with a real GPU; the browser suite
  covers the CPU-first UI and the no-GPU degradation instead.
