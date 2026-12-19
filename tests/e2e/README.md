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
  on loopback/private addresses.

## Run

```sh
cd tests/e2e
npm install
npx playwright install chromium      # once per machine
E2E_BASE_URL=http://127.0.0.1:8081 npm test
```

The config default is `http://localhost:8081`, but the compose test profile
advertises itself as `http://127.0.0.1:8081`. Prefer that origin for UI-driven
runs: the backend rejects browser mutations whose `Origin` does not match
`IDEAS_PUBLIC_URL`.

Interactive mode with the Playwright UI:

```sh
npm run test:ui
```

The app is started outside the runner (compose), so the config has no
`webServer` entry.

## Environment variables

| Variable       | Default                 | Meaning                                              |
| -------------- | ----------------------- | ---------------------------------------------------- |
| `E2E_BASE_URL` | `http://localhost:8081`  | Origin of the running app (the compose test profile). |
| `CI`           | unset                   | Enables retries (1), a single worker and the GitHub reporter. |

No secrets are needed: test-login creates identities locally.

## How the tests see the canvas UI

The app renders on `canvas[data-rune-canvas]` and mirrors its semantics into
`[data-rune-a11y]`. Before the wasm boots, the specs set
`globalThis.RUNE_AUTOMATION = true` via `addInitScript`; in that mode mirrored
controls accept ordinary Playwright clicks, fills and value assertions (see
Rune's `WEB.md`, section "Driving the mirror from Playwright").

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
| `99-no-gpu.spec.ts` | Chromium without GPU/rasterizer: German explanation, share draft can still be saved (else `fixme`, issue I15). |

State flows inside a spec are serial; identities are unique per run
(`crypto.randomUUID`) so retries never collide.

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
