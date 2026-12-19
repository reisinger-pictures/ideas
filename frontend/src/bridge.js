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
