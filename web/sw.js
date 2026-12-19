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
const PRIVATE_PREFIXES = ['/api/', '/media/', '/p/', '/s/', '/share'];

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
const DB_VERSION = 1;
const SHARE_STORE = 'ideas-pending-shares';
const SHARE_REDIRECT = '/?share=pending';

function isPrivate(url) {
  return (
    PRIVATE_PREFIXES.some((prefix) => url.pathname.startsWith(prefix)) ||
    url.searchParams.has('share')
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
        keys.filter((key) => !key.startsWith(VERSION)).map((key) => caches.delete(key)),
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

async function cacheFirst(request) {
  const cached = await caches.match(request, { ignoreSearch: true });
  if (cached) {
    return cached;
  }
  const response = await fetch(request);
  if (response.ok && response.type === 'basic') {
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
    await putPendingShare({
      title: form.get('title') ?? '',
      text: form.get('text') ?? '',
      url: form.get('url') ?? '',
      files,
      receivedAt: Date.now(),
    });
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
      if (!db.objectStoreNames.contains(SHARE_STORE)) {
        db.createObjectStore(SHARE_STORE, { keyPath: 'id', autoIncrement: true });
      }
    };
    request.onsuccess = () => resolve(request.result);
    request.onerror = () => reject(request.error);
  });
}

async function putPendingShare(entry) {
  const db = await openDb();
  try {
    await new Promise((resolve, reject) => {
      const tx = db.transaction(SHARE_STORE, 'readwrite');
      tx.objectStore(SHARE_STORE).add(entry);
      tx.oncomplete = () => resolve();
      tx.onerror = () => reject(tx.error);
      tx.onabort = () => reject(tx.error);
    });
  } finally {
    db.close();
  }
}
