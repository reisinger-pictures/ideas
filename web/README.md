# Web shell

`web/` is the hand-written page around the Rune app. `web-dist/` is the deployable
folder and stays out of git; it is assembled at build time:

```sh
# From the repository root, with the pinned toolchain and wasm-bindgen CLI installed:
scripts/web-build.sh ideas-web --dual-gpu --out web-dist
cp web/index.html web/manifest.webmanifest web/sw.js web/offline.html web-dist/
cp -R web/icons web-dist/
```

`scripts/web-build.sh` compiles `frontend` to `wasm32-unknown-unknown` and writes the
Rune output into `web-dist/`: `app.js` + `app_bg.wasm` (WebGPU), `app-webgl.js` +
`app-webgl_bg.wasm` (WebGL2 fallback), `loader.js` (picks a variant at runtime),
`assets.json`, the Inter faces and any `snippets/` folders. It only writes its own
`index.html` when none exists, so the page copied from `web/` replaces it. Add `--dev`
for fast local iteration instead of a size-optimized release build.

`scripts/web-build.sh` and `scripts/web-loader.mjs` are vendored from
[anomalyco/rune](https://github.com/anomalyco/rune) at commit
`594fa750d1bba3fdd0071c08f6d51f43c3ac8901`; the loader is required by `--dual-gpu`.
The icon PNGs come from `python3 scripts/gen-icons.py` (standard library only), which
draws the same artwork as `web/icons/icon.svg`; the PNGs keep square corners so they
also work as maskable icons.

## Files

- `index.html` - the app shell. It imports `./loader.js`, keeps the
  `viewport-fit=cover` viewport Rune expects, and registers the service worker only in
  secure contexts.
- `manifest.webmanifest` - the German PWA manifest, including the share target.
- `sw.js` - the service worker (app-shell precache, navigation fallback, share target).
- `offline.html` - the German fallback when a navigation fails and no shell is cached.
- `icons/` - `icon.svg` plus the generated 192 px and 512 px PNGs.

These files other than `index.html` are the PWA-specific part of the shell; the rest
of `web-dist/` is Rune build output.

## Service worker and shares

The shell cache is versioned (`ideas-shell-v1`) and holds only public files: the page,
manifest, icons and Rune's loader/wasm/js bundles. API answers, media bytes, private
pages (`/api/`, `/media/`, `/p/`) and shared moodboards (`/s/`, `/share`) are never
cached: private media must not outlive the page in shared cache storage. Navigations
are network-first and fall back to the cached shell, then to `offline.html`; runtime
caching is limited to static asset types so a server-rendered HTML answer never lands
in a cache.

The manifest's `share_target` posts multipart form data to `/share`. The service
worker reads it, stores it in IndexedDB (`ideas` database, `ideas-pending-shares`
store, one record per share with `title`, `text`, `url`, `files` and `receivedAt`)
and answers with a `303` redirect to `/?share=pending`. The app reads and clears
those records after it starts; the record shape is the contract between `sw.js` and
the frontend.
