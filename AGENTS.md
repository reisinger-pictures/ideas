# ideas — reisinger-pictures/ideas

Fotoideen erfassen, organisieren und als Moodboard teilen. Rune-PWA (Rust/WASM) mit Go-Backend, SQLite und einer einzigen compose.yaml.

## Build and run

- Everything builds and runs in Docker: `docker compose up -d --build`. No Go, Rust, Node or wasm tooling is required on the host.
- Tests run inside the images, not on the host: `scripts/check.sh` is the local gate entry.
- The public guest pages are plain server-rendered HTML; the logged-in app is Rune in the browser.

## Gates

- `ratchet check` with the rules in `ratchet.config.jsonc` (baseline in `ratchet.baseline.json`).
- Go: `gofmt -l`, `go vet ./...`, `go test ./...` (all with `-tags sqlite_fts5`, FTS5 is required).
- Rust/WASM: `cargo fmt --check`, `cargo clippy -- -D warnings`, `cargo test` of the frontend crate.
- Browser: Playwright end-to-end tests against the built app.
- CI runs the same gates on every pull request and on main.

## Conventions

- Branch `<type>/<slug>`; never commit directly to main. PR with `Closes #N` in the body, squash merge.
- Conventional Commits, one commit per task, explicit paths only.
- Every commit carries a `Verify:` footer with the commands that ran and their result.
- UI and user help are German; code, comments, tests and repository docs are English.
- Never use real customer data, private originals or real accounts in tests, screenshots or issues. Synthetic fixtures only.
- Image rules: originals live outside the webroot; red marks (name `-Rot` or red XMP label) block sharing, AI, export and third-party previews; yellow requires an anonymized preview before sharing.
- Secrets never land in the repository, image, logs, issues or chat.
- The release is a GitHub Release, not a production deployment. TLS ends at the existing reverse proxy.
