// Browser bridge for the Ideas Rune app: the parts that only a browser can do.
//
// The service worker (web/sw.js) writes shared content into IndexedDB; this module
// reads and deletes those entries, opens the hidden file input for media capture and
// supplies a UUID for idempotent idea creation. Bundled by wasm-bindgen.

const DB_NAME = 'ideas';
// Keep in sync with web/sw.js and web/share-resume.js.
const DB_VERSION = 2;
const SHARE_STORE = 'ideas-pending-shares';
const META_STORE = 'ideas-meta';
const DRAFT_PREFIX = 'ideas-draft:';

// Content identity of a share; keep in sync with web/sw.js and shares.rs.
function shareFingerprint(fields) {
  const bytes = new TextEncoder().encode(fields.join('\u001f'));
  let hash = 0xcbf29ce484222325n;
  for (const byte of bytes) {
    hash ^= BigInt(byte);
    hash = (hash * 0x100000001b3n) & 0xffffffffffffffffn;
  }
  return hash.toString(16).padStart(16, '0');
}

function fingerprintOf(entry) {
  const files = (Array.isArray(entry.files) ? entry.files : []).map(
    (file) => `${file.name}:${file.size}`,
  );
  return shareFingerprint([asText(entry.title), asText(entry.text), asText(entry.url), ...files]);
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

function transaction(db, storeName, mode, run) {
  return new Promise((resolve, reject) => {
    const tx = db.transaction(storeName, mode);
    const store = tx.objectStore(storeName);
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
    owner: asText(entry.owner),
    fingerprint: asText(entry.fingerprint),
    receivedAt: Number(entry.receivedAt) || 0,
  };
}

/// The queued shares of one account, oldest first and without repeats.
///
/// Entries without an owner were queued before anyone signed in on this
/// device; they are bound to `owner` here, once. Entries of other accounts
/// stay untouched and invisible.
export function pendingShares(owner) {
  return openDb()
    .then((db) => {
      const entries = transaction(db, SHARE_STORE, 'readwrite', (store) => {
        const collected = [];
        const seen = new Set();
        store.openCursor().onsuccess = (event) => {
          const cursor = event.target.result;
          if (!cursor) return;
          const entry = cursor.value;
          // Entries of an older shell have no content identity yet.
          const hadFingerprint = Boolean(entry.fingerprint);
          if (!hadFingerprint) entry.fingerprint = fingerprintOf(entry);
          if (entry.owner === owner && entry.fingerprint && seen.has(entry.fingerprint)) {
            cursor.delete();
          } else {
            let changed = !hadFingerprint;
            if (!entry.owner && owner) {
              entry.owner = owner;
              changed = true;
            }
            if (changed) cursor.update(entry);
            if (entry.owner === owner) {
              if (entry.fingerprint) seen.add(entry.fingerprint);
              collected.push(entry);
            }
          }
          cursor.continue();
        };
        return collected;
      });
      return entries.finally(() => db.close());
    })
    .then((entries) => entries.map(summarize));
}

/// One queued share with its files, or null when it is gone or belongs to
/// another account.
export function readShare(id, owner) {
  return openDb()
    .then((db) => {
      const entry = transaction(db, SHARE_STORE, 'readonly', (store) => {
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
      if (!box.value || box.value.owner !== owner) return null;
      const files = (Array.isArray(box.value.files) ? box.value.files : [])
        .map((file) => (file && file.file ? file.file : null))
        .filter(Boolean);
      return { ...summarize(box.value), files };
    });
}

/// Drops one queued share after it was saved or discarded; only its owner
/// may delete it.
export function deleteShare(id, owner) {
  return openDb()
    .then((db) => {
      const done = transaction(db, SHARE_STORE, 'readwrite', (store) => {
        const request = store.get(id);
        request.onsuccess = () => {
          if (request.result && request.result.owner === owner) store.delete(id);
        };
      });
      return done.finally(() => db.close());
    })
    .then(() => true);
}

/// Remembers the signed-in account for shares that arrive later, including
/// after a logout: they are bound to this account, not to the next login.
export function rememberAccount(owner) {
  return openDb()
    .then((db) => {
      const done = transaction(db, META_STORE, 'readwrite', (store) => {
        store.put({ key: 'account', value: owner, updatedAt: Date.now() });
      });
      return done.finally(() => db.close());
    })
    .catch(() => {});
}

// --- offline draft ---------------------------------------------------------
//
// One draft per account in localStorage: small, synchronous and gone only
// when the account saves or deletes it. The TTL is enforced in Rust.

function draftKey(owner) {
  return DRAFT_PREFIX + owner;
}

/// The stored draft of one account, or null.
export function loadDraft(owner) {
  return Promise.resolve().then(() => {
    try {
      const raw = localStorage.getItem(draftKey(owner));
      if (!raw) return null;
      const parsed = JSON.parse(raw);
      if (!parsed || typeof parsed.title !== 'string' || typeof parsed.url !== 'string') return null;
      return {
        title: parsed.title,
        url: parsed.url,
        savedAt: Number(parsed.savedAt) || 0,
        // Drafts from older shells carry neither field: they stay autosaves.
        pending: parsed.pending === true,
        clientId: typeof parsed.clientId === 'string' ? parsed.clientId : '',
      };
    } catch (error) {
      return null;
    }
  });
}

export function saveDraft(owner, title, url, savedAt, pending, clientId) {
  try {
    localStorage.setItem(
      draftKey(owner),
      JSON.stringify({ title, url, savedAt, pending: pending === true, clientId: clientId || '' }),
    );
    return true;
  } catch (error) {
    // Storage may be full or blocked; the in-memory draft still works, but
    // the app must not claim it is stored.
    return false;
  }
}

/// Whether the browser currently reports a connection. The app trusts this at
/// boot, before the first network change event arrives.
export function isOnline() {
  return navigator.onLine !== false;
}

export function clearDraft(owner) {
  try {
    localStorage.removeItem(draftKey(owner));
  } catch (error) {
    // Nothing to do.
  }
}

/// The clock of the browser, for draft expiry.
export function nowMs() {
  return Date.now();
}

// --- dictation -------------------------------------------------------------

// The running MediaRecorder together with its microphone stream and chunks.
let recorder = null;

function stopStream(stream) {
  stream.getTracks().forEach((track) => track.stop());
}

function recordingMime() {
  if (typeof MediaRecorder === 'undefined' || !MediaRecorder.isTypeSupported) return '';
  const candidates = [
    'audio/webm;codecs=opus',
    'audio/ogg;codecs=opus',
    'audio/webm',
    'audio/mp4',
    'audio/ogg',
  ];
  return candidates.find((type) => MediaRecorder.isTypeSupported(type)) || '';
}

function extensionFor(mime) {
  if (mime.includes('ogg')) return 'ogg';
  if (mime.includes('mp4') || mime.includes('m4a') || mime.includes('aac')) return 'm4a';
  if (mime.includes('wav')) return 'wav';
  if (mime.includes('mpeg')) return 'mp3';
  return 'webm';
}

/// Resolves after `ms` milliseconds; used for the bounded transcript polling.
export function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

/// Asks for the microphone and starts recording.
/// Resolves `{ ok: true }` or `{ ok: false, reason }`; never rejects.
export async function startRecording() {
  if (recorder) return { ok: true };
  const media = globalThis.navigator && navigator.mediaDevices;
  if (!media || typeof media.getUserMedia !== 'function' || typeof MediaRecorder === 'undefined') {
    return { ok: false, reason: 'unsupported' };
  }
  let stream;
  try {
    stream = await media.getUserMedia({ audio: true });
  } catch (error) {
    const name = error && error.name;
    if (name === 'NotAllowedError' || name === 'SecurityError' || name === 'PermissionDeniedError') {
      return { ok: false, reason: 'denied' };
    }
    if (name === 'NotFoundError' || name === 'DevicesNotFoundError' || name === 'OverconstrainedError') {
      return { ok: false, reason: 'missing' };
    }
    return { ok: false, reason: 'error' };
  }
  let mediaRecorder;
  try {
    const mime = recordingMime();
    mediaRecorder = mime ? new MediaRecorder(stream, { mimeType: mime }) : new MediaRecorder(stream);
  } catch (error) {
    stopStream(stream);
    return { ok: false, reason: 'unsupported' };
  }
  const chunks = [];
  mediaRecorder.ondataavailable = (event) => {
    if (event.data && event.data.size > 0) chunks.push(event.data);
  };
  recorder = { mediaRecorder, stream, chunks };
  mediaRecorder.start();
  return { ok: true };
}

/// Stops the microphone and resolves the recording as a File, or null.
export function stopRecording() {
  return new Promise((resolve) => {
    const active = recorder;
    if (!active) {
      resolve(null);
      return;
    }
    const { mediaRecorder, stream, chunks } = active;
    mediaRecorder.onstop = () => {
      recorder = null;
      stopStream(stream);
      const mime = (mediaRecorder.mimeType || 'audio/webm').split(';')[0];
      const blob = new Blob(chunks, { type: mime });
      if (blob.size === 0) {
        resolve(null);
        return;
      }
      toWavFile(blob).then(resolve, () =>
        resolve(new File([blob], `diktat.${extensionFor(mime)}`, { type: mime })),
      );
    };
    try {
      mediaRecorder.stop();
    } catch (error) {
      recorder = null;
      stopStream(stream);
      resolve(null);
    }
  });
}

/// Stops and drops a running recording without producing a file.
export function cancelRecording() {
  const active = recorder;
  recorder = null;
  if (!active) return;
  active.mediaRecorder.onstop = null;
  active.mediaRecorder.ondataavailable = null;
  try {
    active.mediaRecorder.stop();
  } catch (error) {
    // Already stopped.
  }
  stopStream(active.stream);
}

// The backend recognises uploaded audio by content (WAV, Ogg, MP3). MediaRecorder
// usually produces WebM/Opus, so the clip is decoded and written as 16 kHz mono
// WAV before upload. A browser that cannot decode keeps its original file and
// the server answers with a clear error instead.
async function toWavFile(blob) {
  const AudioCtx = globalThis.AudioContext || globalThis.webkitAudioContext;
  if (!AudioCtx) throw new Error('no audio context');
  const context = new AudioCtx();
  try {
    const decoded = await context.decodeAudioData(await blob.arrayBuffer());
    const buffer = decoded.sampleRate === 16000 ? decoded : await resample(decoded, 16000);
    return new File([encodeWav(buffer)], 'diktat.wav', { type: 'audio/wav' });
  } finally {
    const closed = context.close();
    if (closed && typeof closed.catch === 'function') closed.catch(() => {});
  }
}

async function resample(buffer, rate) {
  const Offline = globalThis.OfflineAudioContext || globalThis.webkitOfflineAudioContext;
  if (!Offline) throw new Error('no offline audio context');
  const frames = Math.max(1, Math.ceil(buffer.duration * rate));
  const offline = new Offline(1, frames, rate);
  const source = offline.createBufferSource();
  source.buffer = buffer;
  source.connect(offline.destination);
  source.start();
  return offline.startRendering();
}

function encodeWav(buffer) {
  const samples = buffer.length;
  const view = new DataView(new ArrayBuffer(44 + samples * 2));
  const writeString = (offset, value) => {
    for (let i = 0; i < value.length; i += 1) view.setUint8(offset + i, value.charCodeAt(i));
  };
  writeString(0, 'RIFF');
  view.setUint32(4, 36 + samples * 2, true);
  writeString(8, 'WAVE');
  writeString(12, 'fmt ');
  view.setUint32(16, 16, true);
  view.setUint16(20, 1, true); // PCM
  view.setUint16(22, 1, true); // mono
  view.setUint32(24, buffer.sampleRate, true);
  view.setUint32(28, buffer.sampleRate * 2, true);
  view.setUint16(32, 2, true);
  view.setUint16(34, 16, true);
  writeString(36, 'data');
  view.setUint32(40, samples * 2, true);
  const left = buffer.getChannelData(0);
  const right = buffer.numberOfChannels > 1 ? buffer.getChannelData(1) : null;
  let offset = 44;
  for (let i = 0; i < samples; i += 1) {
    let sample = right ? (left[i] + right[i]) / 2 : left[i];
    sample = Math.max(-1, Math.min(1, sample));
    view.setInt16(offset, sample < 0 ? sample * 0x8000 : sample * 0x7fff, true);
    offset += 2;
  }
  return view.buffer;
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

// A drop never queues more than a gallery can hold.
const MAX_DROPPED_FILES = 4;

// Files dropped on the app, waiting for Rust (`takeDroppedFiles`).
const droppedFiles = [];
let droppedNotice = '';
let fileDropsInstalled = false;
let wakeApp = null;

/// Takes file drops for the app instead of letting the browser open them.
/// A focused text field keeps Rune's own drop-as-paste behaviour. `wake`
/// runs a frame so Rust drains the queue.
export function installFileDrops(wake) {
  wakeApp = typeof wake === 'function' ? wake : null;
  if (fileDropsInstalled) return;
  fileDropsInstalled = true;
  const editing = () => {
    const active = document.activeElement;
    return !!active && (active.tagName === 'TEXTAREA' || active.tagName === 'INPUT');
  };
  window.addEventListener(
    'dragover',
    (event) => {
      if (!event.dataTransfer?.types?.includes('Files')) return;
      event.preventDefault();
      if (!editing()) event.dataTransfer.dropEffect = 'copy';
    },
    { capture: true },
  );
  window.addEventListener(
    'drop',
    (event) => {
      const files = event.dataTransfer?.files;
      if (!files || files.length === 0) return;
      // A focused field takes a text drop as a paste (Rune's canvas listener),
      // but a dropped file always belongs to the app: a field cannot use it.
      event.preventDefault();
      for (const file of files) {
        if (file.type && !file.type.startsWith('image/')) {
          droppedNotice = 'Nur Bilddateien können eingefügt werden.';
          continue;
        }
        if (droppedFiles.length >= MAX_DROPPED_FILES) {
          droppedNotice =
            'Höchstens 4 Dateien auf einmal – die übrigen wurden nicht übernommen.';
          break;
        }
        droppedFiles.push(file);
      }
      if (wakeApp) wakeApp();
    },
    { capture: true },
  );
}

/// Hands the files dropped since the last call to Rust and clears the queue.
export function takeDroppedFiles() {
  return droppedFiles.splice(0, droppedFiles.length);
}

/// The last refused drop's German message for Rust, cleared on read.
export function takeDropNotice() {
  const notice = droppedNotice;
  droppedNotice = '';
  return notice;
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
