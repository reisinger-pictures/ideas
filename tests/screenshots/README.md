# UI-review screenshot harness

Playwright adapter of the ui-review skill: captures the app's page matrix as
viewport-height section PNGs plus a `.json` coverage record per screenshot.

## Run

The app must be running (compose test profile, `127.0.0.1:8081`):

```sh
cd tests/e2e
npm run test:screenshots        # capture
npm run test:screenshots:list   # list the test matrix only
```

`E2E_BASE_URL` overrides the origin (default `http://127.0.0.1:8081`).

Dependencies resolve from `tests/e2e/node_modules`. For a local run without a
second install, symlink it here (gitignored):

```sh
ln -s ../../e2e/node_modules tests/screenshots/node_modules
```

## Layout

| File | Purpose |
| ---- | ------- |
| `playwright.screenshots.config.ts` | Separate config: own output dir, desktop + mobile projects, no traces/videos. |
| `ui-review.config.ts` | Typed route/state manifest; seeds create data through the API and resolve ids at runtime. |
| `ui-screenshots.spec.ts` | Generic manifest-driven spec (`@screenshot`): section sampling, coverage JSON, title guard. |

Output lands in `tests/screenshots/test-results/ui-screenshots/` (gitignored),
grouped by state and viewport.

The Rune app keeps routes in memory, so idea detail and board views are reached
by clicking mirrored controls; only the guest publication is a direct URL.
