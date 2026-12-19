# Ideas container image: Rune (Rust/WASM) web frontend plus the Go backend in
# one Debian runtime.
#
# Build with `docker compose build` (or `docker build -t ideas .`). The compose
# file publishes the port, mounts the data volume and owns the healthcheck.

# ---------------------------------------------------------------------------
# Stage 1: web - compile the Rune frontend into static files (web-dist/)
# ---------------------------------------------------------------------------
# Base image: rust:1.99-bookworm. A patch tag such as rust:1.99.1-bookworm is
# not guaranteed to be published for every patch release, so the exact
# toolchain is installed explicitly with rustup below and selected through
# RUSTUP_TOOLCHAIN. Keep RUST_VERSION in sync with rust-toolchain.toml if the
# repository adds one.
FROM rust:1.99-bookworm@sha256:e6f2cff35d0f309acf8433b4f05878ed77092602c5065cc81801177da0bb3a9c AS web

ARG RUST_VERSION=1.99.1
ARG WASM_BINDGEN_VERSION=0.2.129
# Rune is a large dependency graph; unbounded parallelism was OOM-killed on a
# 8 GB builder. Keep the number of concurrent rustc processes bounded.
ARG CARGO_BUILD_JOBS=1

# python3 (>= 3.11, web-build.sh reads Cargo.lock with tomllib), git for the Rune
# git dependency, curl for the wasm-bindgen download.
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      ca-certificates curl git pkg-config python3 \
 && rm -rf /var/lib/apt/lists/*

# Toolchain and wasm target for the frontend. web-build.sh invokes the
# toolchain's cargo directly, so both must be in RUSTUP_HOME.
RUN rustup toolchain install "${RUST_VERSION}" --profile minimal \
      --component rustfmt --component clippy \
 && rustup target add --toolchain "${RUST_VERSION}" wasm32-unknown-unknown
# web-build.sh asks rustup for the active toolchain; pin it here so the build
# uses exactly RUST_VERSION with or without a rust-toolchain.toml.
ENV RUSTUP_TOOLCHAIN=${RUST_VERSION}
ENV CARGO_BUILD_JOBS=${CARGO_BUILD_JOBS}
# Memory levers for the 8 GB builder: web-build.sh honours these overrides.
# More codegen units means smaller LLVM modules per rustc process, and no LTO
# removes the cross-crate link-time peak. Both trade a little wasm size for a
# build that fits into the available RAM.
ENV CARGO_PROFILE_RELEASE_CODEGEN_UNITS=16
ENV CARGO_PROFILE_RELEASE_LTO=false

# Prebuilt wasm-bindgen CLI, pinned to the version in Cargo.lock. The musl
# build is static, so no matching glibc or cargo install is needed.
RUN curl -fsSL -o /tmp/wasm-bindgen.tar.gz \
      "https://github.com/wasm-bindgen/wasm-bindgen/releases/download/${WASM_BINDGEN_VERSION}/wasm-bindgen-${WASM_BINDGEN_VERSION}-x86_64-unknown-linux-musl.tar.gz" \
 && tar -xzf /tmp/wasm-bindgen.tar.gz -C /tmp \
 && install -m 0755 \
      "/tmp/wasm-bindgen-${WASM_BINDGEN_VERSION}-x86_64-unknown-linux-musl/wasm-bindgen" \
      /usr/local/bin/wasm-bindgen \
 && rm -rf /tmp/wasm-bindgen*

# Large git dependencies (Rune) are fetched with the git CLI instead of
# libgit2, which is more robust for big repositories.
ENV CARGO_NET_GIT_FETCH_WITH_CLI=true

WORKDIR /src

# Dependency layer: manifests only, plus a placeholder target so cargo fetch
# can resolve the workspace. Cargo.lock must be committed for a reproducible
# build. If the workspace gains members, add their manifests and a placeholder
# target here too.
COPY Cargo.toml Cargo.lock ./
COPY frontend/Cargo.toml frontend/
RUN mkdir -p frontend/src \
 && printf '// placeholder so cargo fetch can resolve the workspace\npub fn placeholder() {}\n' > frontend/src/lib.rs \
 && cargo fetch

# Warm the dependency graph in its own layer: the placeholder pulls in Rune, so
# a later compile error in the app reuses these artifacts instead of rebuilding
# Rune from scratch (the legacy builder cannot mount a target cache).
RUN cargo build --release --target wasm32-unknown-unknown -p ideas-web

# Sources last, so editing the frontend only invalidates the compile step.
# Note: with BuildKit available, add `--mount=type=cache,target=/src/target` to
# the RUN below; Rune is a big git dependency and would otherwise be
# recompiled from scratch on every frontend change. The current host builder
# is the legacy one, which cannot run cache mounts.
COPY frontend frontend/
# The whole scripts/ folder: web-build.sh needs web-loader.mjs beside it for
# --dual-gpu (and web-chunk-loader.mjs for --split).
COPY scripts scripts/
RUN bash scripts/web-build.sh ideas-web --dual-gpu --out web-dist

# The shell is copied after the wasm build: editing HTML/JS/manifest never
# invalidates the expensive Rune compile layer.
COPY web web/
# sw.js carries a build id: the hash of loader.js and assets.json changes
# whenever the wasm bundle changes, so installed clients get the new shell.
RUN cp -a web/index.html web/manifest.webmanifest web/sw.js web/offline.html \
        web/boot.js web/register-sw.js web/share-resume.js web-dist/ \
 && cp -a web/icons web-dist/ \
 && build_id=$(cat web-dist/loader.js web-dist/assets.json | sha256sum | cut -c1-12) \
 && test -n "$build_id" \
 && sed -i "s/__BUILD_ID__/$build_id/" web-dist/sw.js \
 && ! grep -q __BUILD_ID__ web-dist/sw.js
# The shell from web/ is copied over the build output, so our index.html wins
# over the generated page. index.html imports the generated ./loader.js, which
# picks WebGPU or the WebGL2 fallback.

# ---------------------------------------------------------------------------
# Stage 2: backend - build the Go server (CGO for mattn/go-sqlite3)
# ---------------------------------------------------------------------------
FROM golang:1.25-bookworm@sha256:3b4a11519ad929d1e1d261a12cff056f0c85b735253d7d861346b9c6f8b36437 AS backend

WORKDIR /src
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend ./
RUN mkdir -p /out \
 && CGO_ENABLED=1 go build -tags sqlite_fts5 -trimpath -ldflags "-s -w" -o /out/ideas ./cmd/server

# ---------------------------------------------------------------------------
# Stage 3: runtime - minimal Debian with server, web assets and media tools
# ---------------------------------------------------------------------------
FROM debian:bookworm-slim@sha256:8fc23199a66929a35c183c2592c022cd5a99f07fd512fc0e1b9cee4b7329fe2c AS runtime

LABEL org.opencontainers.image.title="ideas" \
      org.opencontainers.image.source="https://github.com/reisinger-pictures/ideas" \
      org.opencontainers.image.description="Photo ideas, moodboards and sharing (Rune PWA + Go backend)"

# ffmpeg converts uploaded audio before transcription, ca-certificates serves
# OIDC and AI HTTPS calls, wget is the healthcheck client used by compose.yaml.
# tzdata is intentionally not installed: timestamps are stored in UTC.
#
# Transcription hook: there is no whisper.cpp CLI packaged in bookworm, so the
# image does not ship one. IDEAS_TRANSCRIBE_CMD must point to a binary on PATH
# (mount or extend the image) and IDEAS_WHISPER_MODEL to a model under
# /data/models. Without them the product runs with transcription disabled.
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates ffmpeg wget \
 && rm -rf /var/lib/apt/lists/*

# Unprivileged runtime user. /data is the only writable path; a fresh named
# volume inherits this ownership from the image directory on first use.
RUN groupadd --gid 10001 ideas \
 && useradd --uid 10001 --gid 10001 --home-dir /data --no-create-home \
      --shell /usr/sbin/nologin ideas \
 && mkdir -p /data /srv/web \
 && chown 10001:10001 /data

COPY --from=backend /out/ideas /usr/local/bin/ideas
COPY --from=web /src/web-dist /srv/web

# IDEAS_DATA_DIR holds the SQLite database plus media/ and models/ (see
# backend/internal/store); IDEAS_WEB_DIR is the static Rune output.
ENV IDEAS_DATA_DIR=/data \
    IDEAS_WEB_DIR=/srv/web

EXPOSE 8080
# No HEALTHCHECK here: compose.yaml owns it, so each service can tune it.

USER 10001:10001
WORKDIR /data
ENTRYPOINT ["/usr/local/bin/ideas"]
