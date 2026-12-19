// Boots the Rune app. Kept in its own file because the server sends a strict
// Content-Security-Policy (script-src 'self') - inline scripts never run.
import { bootRune } from '/loader.js';

const status = document.querySelector('#status');

// Without a GPU (or a software rasterizer) Rune cannot paint. Instead of a
// blank page, explain it in German inside the accessibility mirror, so the
// message stays readable for people and for the browser tests. Data-only work
// is unaffected.
function explain(error) {
  const message = String(error ?? '');
  const gpu = /gpu|webgpu|webgl|adapter|device|rasterizer/i.test(message);
  const text = gpu
    ? 'Die Grafikbeschleunigung (GPU) ist in diesem Browser nicht verfügbar. Die Oberfläche kann nicht gezeichnet werden; gespeicherte Ideen bleiben erhalten.'
    : 'Die App konnte nicht gestartet werden: ' + message;
  if (status) status.textContent = text;
  if (!document.querySelector('[data-rune-a11y]')) {
    const box = document.createElement('div');
    box.setAttribute('data-rune-a11y', '');
    box.setAttribute('role', 'alert');
    box.style.cssText = 'position:fixed;inset:16px;z-index:20;padding:16px;border-radius:12px;background:#23262d;color:#f2f3f5;font:14px/1.4 system-ui,sans-serif';
    box.textContent = text;
    document.body.append(box);
  }
  console.error(error);
}

try {
  await bootRune();
  status?.remove();
} catch (error) {
  explain(error);
}

// The loader can fail asynchronously (e.g. no WebGL2 context) without throwing
// here; surface an unhandled rejection the same way.
window.addEventListener('unhandledrejection', (event) => {
  if (!document.querySelector('[data-rune-a11y]')) explain(event.reason);
});
