// Browser bridge for the Ideas Rune app: the parts that only a browser can do.
//
// The service worker (web/sw.js) writes shared content into IndexedDB; this module
// reads and deletes those entries, opens the hidden file input for media capture and
// supplies a UUID for idempotent idea creation. Bundled by wasm-bindgen.

const DB_NAME = 'ideas';
const DB_VERSION = 1;
const SHARE_STORE = 'ideas-pending-shares';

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

function transaction(db, mode, run) {
  return new Promise((resolve, reject) => {
    const tx = db.transaction(SHARE_STORE, mode);
    const store = tx.objectStore(SHARE_STORE);
    let result;
    try {
      result = run(store);
    } catch (error) {
      reject(error);
      return;
    }
    tx.oncomplete = () => resolve(result);
    tx.onerror = () => reject(tx.error);
    tx.onabort = () => reject(tx.error);
  });
}

function asText(value) {
  return typeof value === 'string' ? value : '';
}

function summarize(entry) {
  const files = Array.isArray(entry.files) ? entry.files : [];
  return {
    id: Number(entry.id),
    title: asText(entry.title),
    text: asText(entry.text),
    url: asText(entry.url),
    fileCount: files.length,
  };
}

/// Every queued share, newest last, without the file blobs.
export function pendingShares() {
  return openDb()
    .then((db) => {
      const entries = transaction(db, 'readonly', (store) => {
        const collected = [];
        store.openCursor().onsuccess = (event) => {
          const cursor = event.target.result;
          if (cursor) {
            collected.push(cursor.value);
            cursor.continue();
          }
        };
        return collected;
      });
      return entries.finally(() => db.close());
    })
    .then((entries) => entries.map(summarize));
}

/// One queued share with its files, or null when it is gone.
export function readShare(id) {
  return openDb()
    .then((db) => {
      const entry = transaction(db, 'readonly', (store) => {
        const request = store.get(id);
        const box = {};
        request.onsuccess = () => {
          box.value = request.result;
        };
        return box;
      });
      return entry.finally(() => db.close());
    })
    .then((box) => {
      if (!box.value) return null;
      const files = (Array.isArray(box.value.files) ? box.value.files : [])
        .map((file) => (file && file.file ? file.file : null))
        .filter(Boolean);
      return { ...summarize(box.value), files };
    });
}

/// Drops one queued share after it was saved or discarded.
export function deleteShare(id) {
  return openDb()
    .then((db) => {
      const done = transaction(db, 'readwrite', (store) => {
        store.delete(id);
      });
      return done.finally(() => db.close());
    })
    .then(() => true);
}

/// Opens the hidden file input and resolves with the picked File or null.
export function pickFile(accept) {
  return new Promise((resolve) => {
    const input = document.createElement('input');
    input.type = 'file';
    input.accept = accept;
    input.hidden = true;
    document.body.appendChild(input);
    const finish = (file) => {
      input.remove();
      resolve(file);
    };
    input.addEventListener('change', () => finish(input.files && input.files[0] ? input.files[0] : null), {
      once: true,
    });
    input.addEventListener('cancel', () => finish(null), { once: true });
    input.click();
  });
}

/// A UUID for the idempotent create request.
export function randomUuid() {
  if (globalThis.crypto && typeof crypto.randomUUID === 'function') {
    return crypto.randomUUID();
  }
  const bytes = new Uint8Array(16);
  crypto.getRandomValues(bytes);
  bytes[6] = (bytes[6] & 0x0f) | 0x40;
  bytes[8] = (bytes[8] & 0x3f) | 0x80;
  const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}
