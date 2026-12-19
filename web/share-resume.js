// Imports a server-side share stash into the same IndexedDB queue the service
// worker uses (see web/sw.js). Runs on the resume page after a share-target
// POST that the service worker could not intercept.
const DB_NAME = 'ideas';
const DB_VERSION = 1;
const SHARE_STORE = 'ideas-pending-shares';

const id = location.pathname.split('/').filter(Boolean).pop();
const status = document.getElementById('status');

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
    await new Promise((resolve, reject) => {
      const tx = db.transaction(SHARE_STORE, 'readwrite');
      tx.objectStore(SHARE_STORE).add({
        title: meta.title ?? '',
        text: meta.text ?? '',
        url: meta.url ?? '',
        files,
        receivedAt: Date.now(),
      });
      tx.oncomplete = () => resolve();
      tx.onerror = () => reject(tx.error);
      tx.onabort = () => reject(tx.error);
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
