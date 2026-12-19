#!/usr/bin/env bash
# Local gate entry for Ideas. CI runs the same steps.
# Host toolchains are not required for the full run; this script uses what the
# repository provides and skips a step loudly when its toolchain is missing.
set -euo pipefail
cd "$(dirname "$0")/.."

step() { printf '\n== %s ==\n' "$*"; }
skip() { printf 'SKIP: %s\n' "$*"; }

step "ratchet"
if command -v ratchet >/dev/null; then
  ratchet check
else
  skip "ratchet not on PATH (CI installs the pinned release)"
fi

step "go"
if command -v go >/dev/null && [ -d backend ]; then
  (cd backend && gofmt -l . | tee /tmp/ideas-gofmt.txt && [ ! -s /tmp/ideas-gofmt.txt ] && go vet -tags sqlite_fts5 ./... && go test -tags sqlite_fts5 ./...)
else
  skip "go not on PATH or backend/ absent (run in the container image)"
fi

step "rust"
if command -v cargo >/dev/null && [ -d frontend ]; then
  cargo fmt --check && cargo clippy --all-targets -- -D warnings && cargo test
else
  skip "cargo not on PATH or frontend/ absent (run in the container image)"
fi
