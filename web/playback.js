import { validSize } from './privacy.js';

// Only the signed-in page holds the attachment descriptors. The worker can
// restart between seeks and request one descriptor through a private port.
const byId = new Map();
const byToken = new Map();
const downloads = new Map();
let enabled = false;
let notice;
let generation = 0;
let transferPause = '';

export function setPlaybackPause(message) {
  transferPause = message || '';
}

// A navigation has no reliable initiating clientId in some browsers. Grant
// only a recent click from this page, never a copied URL in another tab.
function prepareDownload(event) {
  const link = event.target.closest?.('a[href^="/_media/"]');
  if (!link) return;
  if (transferPause) {
    event.preventDefault();
    notice?.(transferPause);
    return;
  }
  const token = /^\/_media\/([a-f0-9]{32})\/save$/.exec(link.pathname)?.[1];
  if (!enabled || !byToken.has(token) || !navigator.serviceWorker?.controller) {
    event.preventDefault();
    notice?.('This attachment is unavailable. Reload Harmony and try again.');
    return;
  }
  downloads.set(token, Date.now() + 30000);
}

function provide(event) {
  if (event.source !== navigator.serviceWorker.controller) return;
  const { op, token, navigation } = event.data || {};
  if (op === 'harmony-file-error' && enabled && byToken.has(token)) {
    notice?.(transferPause || 'Could not verify or download the attachment. Check the connection and try again.');
    return;
  }
  const port = event.ports[0];
  if (!port || op !== 'harmony-file') return;
  const allowed = enabled && (!navigation || downloads.get(token) >= Date.now());
  if (navigation) downloads.delete(token);
  port.postMessage(allowed ? byToken.get(token) || null : null);
  port.close();
}

export async function setupPlayback(onNotice) {
  const run = ++generation;
  notice = onNotice;
  document.addEventListener('click', prepareDownload, true);
  const sw = navigator.serviceWorker;
  if (!window.isSecureContext || !sw) {
    throw new Error('Attachments require service workers on HTTPS or localhost.');
  }
  sw.addEventListener('message', provide);
  await sw.register('/sw.js', { scope: '/', updateViaCache: 'none' });
  // On first install, ready can resolve a little before clients.claim().
  await new Promise((resolve, reject) => {
    function done() {
      clearTimeout(timeout);
      sw.removeEventListener('controllerchange', check);
    }
    function check() {
      if (sw.controller?.scriptURL === new URL('/sw.js', location.href).href) {
        done();
        resolve();
      }
    }
    const timeout = setTimeout(() => {
      done();
      reject(new Error('Attachment playback could not start. Reload and try again.'));
    }, 12000);
    sw.addEventListener('controllerchange', check);
    check();
  });
  if (run === generation) enabled = true;
}

export function registerFile(file) {
  if (!enabled || !file) return false;
  const { id, name, size, type, key, prefix } = file;
  if (typeof id !== 'string' || !/^[a-f0-9]{32}$/.test(id) ||
      typeof name !== 'string' || !name || name.length > 1024 ||
      !validSize(size) ||
      typeof type !== 'string' || type.length > 255 ||
      typeof key !== 'string' || !/^[A-Za-z0-9_-]{43}$/.test(key) ||
      typeof prefix !== 'string' || !/^[A-Za-z0-9_-]{22}$/.test(prefix)) return false;
  const old = byId.get(id);
  if (old) {
    const prev = byToken.get(old);
    // Do not let a second message change an existing URL's contents.
    return prev.name === name && prev.size === size && prev.type === type &&
      prev.key === key && prev.prefix === prefix;
  }
  const token = Array.from(crypto.getRandomValues(new Uint8Array(16)),
    b => b.toString(16).padStart(2, '0')).join('');
  byId.set(id, token);
  byToken.set(token, { id, name, size, type, key, prefix });
  return true;
}

export function urlFor(file, download = false) {
  if (!registerFile(file)) return '/_media/expired';
  return '/_media/' + byId.get(file.id) + (download ? '/save' : '/view');
}

export function forgetFile(id) {
  const token = byId.get(id);
  if (!token) return;
  downloads.delete(token);
  byToken.delete(token);
  byId.delete(id);
}

export function clearPlayback() {
  ++generation;
  transferPause = '';
  enabled = false;
  downloads.clear();
  byId.clear();
  byToken.clear();
  navigator.serviceWorker?.controller?.postMessage({ op: 'harmony-clear' });
}
