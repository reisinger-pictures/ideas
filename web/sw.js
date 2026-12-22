// Ideas service worker.
//
// The app-shell cache holds only public shell files: the page, the manifest, the icons
// and Rune's loader/wasm/js bundles. Private media must never enter it: an idea can
// point at a private original, and a Cache entry is shared, persistent storage that
// outlives the page and every tab. API answers, media bytes, private pages and shared
// moodboards therefore stay network-only, and navigations are never written to a cache.

// Bumped by the image build: the Dockerfile replaces __BUILD_ID__ with a hash
// of the wasm bundle, so a new build installs a fresh shell cache instead of
// serving the old one from cache-first.
const VERSION = 'ideas-shell-__BUILD_ID__';
const SHELL_CACHE = `${VERSION}-shell`;
const RUNTIME_CACHE = `${VERSION}-runtime`;

const SHELL = [
  './',
  './index.html',
  './offline.html',
  './manifest.webmanifest',
  './assets.json',
  './icons/icon.svg',
  './icons/icon-192.png',
  './icons/icon-512.png',
  './loader.js',
  './boot.js',
  './register-sw.js',
  './app.js',
  './app_bg.wasm',
  './app-webgl.js',
  './app-webgl_bg.wasm',
];

// Paths that carry user content and must never be cached by the shell.
// Matched as whole segments: '/api' covers '/api' and '/api/...'.
const PRIVATE_PREFIXES = ['/api', '/media', '/p', '/s', '/i', '/share', '/auth'];

// Runtime caching is limited to static asset types: an HTML answer may be a shared
// moodboard or a private page, and the extension check keeps those out of the cache.
const CACHEABLE_EXTENSIONS = new Set([
  '.js',
  '.mjs',
  '.wasm',
  '.css',
  '.json',
  '.webmanifest',
  '.svg',
  '.png',
  '.ico',
  '.ttf',
  '.otf',
  '.woff2',
]);

function isStaticAsset(url) {
  return CACHEABLE_EXTENSIONS.has(url.pathname.slice(url.pathname.lastIndexOf('.')));
}

const DB_NAME = 'ideas';
// Keep in sync with frontend/src/bridge.js and web/share-resume.js.
const DB_VERSION = 2;
const SHARE_STORE = 'ideas-pending-shares';
const META_STORE = 'ideas-meta';
const SHARE_REDIRECT = '/?share=pending';

// Content identity of a share: fields joined with the unit separator, then
// FNV-1a (64 bit) over the UTF-8 bytes. Mirrored by frontend/src/shares.rs;
// the app drops repeated deliveries with it and the server makes the create
// request idempotent with it.
function shareFingerprint(fields) {
  const bytes = new TextEncoder().encode(fields.join('\u001f'));
  let hash = 0xcbf29ce484222325n;
  for (const byte of bytes) {
    hash ^= BigInt(byte);
    hash = (hash * 0x100000001b3n) & 0xffffffffffffffffn;
  }
  return hash.toString(16).padStart(16, '0');
}

function shareFingerprintOf(share) {
  const files = (share.files ?? []).map((file) => `${file.name}:${file.size}`);
  return shareFingerprint([share.title, share.text, share.url, ...files]);
}

function isPrivate(url) {
  return (
    PRIVATE_PREFIXES.some(
      (prefix) => url.pathname === prefix || url.pathname.startsWith(`${prefix}/`),
    ) || url.searchParams.has('share')
  );
}

self.addEventListener('install', (event) => {
  event.waitUntil(
    caches
      .open(SHELL_CACHE)
      .then((cache) => cache.addAll(SHELL))
      .then(() => self.skipWaiting()),
  );
});

self.addEventListener('activate', (event) => {
  event.waitUntil(
    (async () => {
      const keys = await caches.keys();
      await Promise.all(
        keys.map(async (key) => {
          if (!key.startsWith(VERSION)) {
            await caches.delete(key);
            return;
          }
          // Defense in depth: if an earlier shell ever stored a private URL,
          // it is dropped before this cache is used again.
          const cache = await caches.open(key);
          const requests = await cache.keys();
          await Promise.all(
            requests
              .filter((request) => isPrivate(new URL(request.url)))
              .map((request) => cache.delete(request)),
          );
        }),
      );
      await self.clients.claim();
    })(),
  );
});

self.addEventListener('fetch', (event) => {
  const request = event.request;
  const url = new URL(request.url);

  if (url.origin !== self.location.origin) {
    return;
  }

  // The Web Share Target posts a multipart form here; park it and send the user on.
  if (request.method === 'POST' && url.pathname === '/share') {
    event.respondWith(handleShare(request));
    return;
  }

  if (request.method !== 'GET' || isPrivate(url)) {
    return;
  }

  if (request.mode === 'navigate') {
    event.respondWith(networkFirstNavigation(request));
    return;
  }

  if (isStaticAsset(url)) {
    event.respondWith(cacheFirst(request));
  }
});

async function networkFirstNavigation(request) {
  try {
    return await fetch(request);
  } catch {
    const cache = await caches.open(SHELL_CACHE);
    return (
      (await cache.match('./index.html')) ||
      (await cache.match('./offline.html')) ||
      Response.error()
    );
  }
}

// Only a public, unpersonalized answer may become shared cache storage.
function cacheable(response) {
  if (!response.ok || response.type !== 'basic') {
    return false;
  }
  const control = response.headers.get('Cache-Control') ?? '';
  if (/no-store|private/i.test(control)) {
    return false;
  }
  return !response.headers.has('Set-Cookie');
}

async function cacheFirst(request) {
  const cached = await caches.match(request, { ignoreSearch: true });
  if (cached) {
    return cached;
  }
  const response = await fetch(request);
  if (cacheable(response)) {
    const cache = await caches.open(RUNTIME_CACHE);
    cache.put(request, response.clone()).catch(() => {});
  }
  return response;
}

async function handleShare(request) {
  try {
    const form = await request.formData();
    const files = form
      .getAll('media')
      .filter((value) => typeof value !== 'string')
      .map((file) => ({ name: file.name, type: file.type, size: file.size, file }));
    const share = {
      title: form.get('title') ?? '',
      text: form.get('text') ?? '',
      url: form.get('url') ?? '',
      files,
    };
    const db = await openDb();
    try {
      await putPendingShare(db, {
        ...share,
        fingerprint: shareFingerprintOf(share),
        // The last confirmed account of this device, if any. Without it the
        // entry stays unowned and the first login claims it.
        owner: await readAccount(db),
        receivedAt: Date.now(),
      });
    } finally {
      db.close();
    }
  } catch (error) {
    // The app still opens and can tell the user that the share did not arrive.
    console.error('Share konnte nicht zwischengespeichert werden:', error);
  }
  return new Response(null, { status: 303, headers: { Location: SHARE_REDIRECT } });
}

function openDb() {
  return new Promise((resolve, reject) => {
    const request = indexedDB.open(DB_NAME, DB_VERSION);
    request.onupgradeneeded = () => {
      const db = request.result;
      let shares;
      if (!db.objectStoreNames.contains(SHARE_STORE)) {
        shares = db.createObjectStore(SHARE_STORE, { keyPath: 'id', autoIncrement: true });
      } else {
        shares = request.transaction.objectStore(SHARE_STORE);
      }
      if (!shares.indexNames.contains('fingerprint')) {
        shares.createIndex('fingerprint', 'fingerprint', { unique: false });
      }
      if (!db.objectStoreNames.contains(META_STORE)) {
        db.createObjectStore(META_STORE, { keyPath: 'key' });
      }
    };
    request.onsuccess = () => resolve(request.result);
    request.onerror = () => reject(request.error);
  });
}

/// The account that signed in last on this device, or ''.
function readAccount(db) {
  return new Promise((resolve) => {
    const request = db.transaction(META_STORE, 'readonly').objectStore(META_STORE).get('account');
    request.onsuccess = () => resolve(request.result?.value ?? '');
    request.onerror = () => resolve('');
  });
}

/// Queues a share once per account: a second delivery with the same content
/// is dropped. The same content queued for another account stays separate.
async function putPendingShare(db, entry) {
  await new Promise((resolve, reject) => {
    const tx = db.transaction(SHARE_STORE, 'readwrite');
    const store = tx.objectStore(SHARE_STORE);
    const existing = store.index('fingerprint').get(entry.fingerprint);
    existing.onsuccess = () => {
      const found = existing.result;
      if (!found || (found.owner && entry.owner && found.owner !== entry.owner)) {
        store.add(entry);
      }
    };
    tx.oncomplete = () => resolve();
    tx.onerror = () => reject(tx.error);
    tx.onabort = () => reject(tx.error);
  });
}
