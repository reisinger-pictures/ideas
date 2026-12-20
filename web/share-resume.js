// Imports a server-side share stash into the same IndexedDB queue the service
// worker uses (see web/sw.js). Runs on the resume page after a share-target
// POST that the service worker could not intercept.
const DB_NAME = 'ideas';
// Keep in sync with frontend/src/bridge.js and web/sw.js.
const DB_VERSION = 2;
const SHARE_STORE = 'ideas-pending-shares';
const META_STORE = 'ideas-meta';

const id = location.pathname.split('/').filter(Boolean).pop();
const status = document.getElementById('status');

// Content identity of a share. Mirrored by frontend/src/shares.rs; keep the
// field order and encoding identical to web/sw.js.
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

function readAccount(db) {
  return new Promise((resolve) => {
    const request = db.transaction(META_STORE, 'readonly').objectStore(META_STORE).get('account');
    request.onsuccess = () => resolve(request.result?.value ?? '');
    request.onerror = () => resolve('');
  });
}

/// Adds the entry unless its content is already queued; binds an existing
/// unowned copy to the owner instead.
async function importShare(db, entry) {
  await new Promise((resolve, reject) => {
    const tx = db.transaction(SHARE_STORE, 'readwrite');
    const store = tx.objectStore(SHARE_STORE);
    const existing = store.index('fingerprint').get(entry.fingerprint);
    existing.onsuccess = () => {
      const found = existing.result;
      if (!found) {
        store.add(entry);
      } else if (!found.owner && entry.owner) {
        found.owner = entry.owner;
        store.put(found);
      } else if (found.owner && entry.owner && found.owner !== entry.owner) {
        // Same content, another account: each account keeps its own copy.
        store.add(entry);
      }
    };
    tx.oncomplete = () => resolve();
    tx.onerror = () => reject(tx.error);
    tx.onabort = () => reject(tx.error);
  });
}

async function run() {
  if (!id) throw new Error('keine Kennung');
  const metaRes = await fetch(`/share/pending/${id}/meta`, { cache: 'no-store' });
  if (!metaRes.ok) throw new Error('Die geteilten Inhalte sind abgelaufen.');
  const meta = await metaRes.json();

  const files = [];
  for (const [index, file] of (meta.files ?? []).entries()) {
    const res = await fetch(`/share/pending/${id}/files/${index}`, { cache: 'no-store' });
    if (!res.ok) throw new Error('Eine geteilte Datei fehlt.');
    const blob = await res.blob();
    files.push({
      name: file.name ?? 'Datei',
      type: file.type ?? blob.type,
      size: blob.size,
      file: new File([blob], file.name || 'Datei', { type: file.type || blob.type }),
    });
  }

  const db = await openDb();
  try {
    // The server records the account of the posting session; after an
    // expired session the last confirmed account of this device is used.
    const owner = meta.owner_id || (await readAccount(db));
    const share = {
      title: meta.title ?? '',
      text: meta.text ?? '',
      url: meta.url ?? '',
      files,
    };
    await importShare(db, {
      ...share,
      fingerprint: shareFingerprintOf(share),
      owner,
      receivedAt: Date.now(),
    });
  } finally {
    db.close();
  }
  // The content is imported; a failed cleanup only leaves it for the TTL.
  await fetch(`/share/pending/${id}`, { method: 'DELETE' }).catch(() => {});
  location.replace('/?share=pending');
}

run().catch((error) => {
  status.textContent = 'Teilen konnte nicht übernommen werden: ' + error.message;
  console.error(error);
});
