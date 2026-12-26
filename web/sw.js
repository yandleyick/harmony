'use strict';
importScripts('/nacl-fast.min.js');

const CHUNK = 4 * 1024 ** 2;
const TAG = 16;
const FILE_LIMIT = 16 * 1024 ** 3; // Same plaintext limit as privacy.js
const BINARY = 'application/octet-stream';
const jobs = new Set();
const checked = new Map(); // Bounded, in-memory signature results only
const safeHeaders = {
  'Cache-Control': 'private, no-store',
  'Content-Security-Policy': "sandbox; default-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'",
  'Cross-Origin-Resource-Policy': 'same-origin',
  'X-Content-Type-Options': 'nosniff',
  'X-Frame-Options': 'DENY',
  'Referrer-Policy': 'no-referrer',
};

self.addEventListener('install', event => event.waitUntil(self.skipWaiting()));
self.addEventListener('activate', event => event.waitUntil(self.clients.claim()));
self.addEventListener('message', event => {
  if (event.data?.op !== 'harmony-clear' || !event.source?.id) return;
  for (const job of jobs) if (job.owner === event.source.id) job.stop();
  for (const [token, item] of checked) if (item.owner === event.source.id) checked.delete(token);
});

function error(status, headers = {}) {
  return new Response(null, { status, headers: { ...safeHeaders, ...headers } });
}

function ask(client, token, navigation) {
  return new Promise((resolve, reject) => {
    const { port1, port2 } = new MessageChannel();
    const timer = setTimeout(() => { port1.close(); reject(); }, 5000);
    port1.onmessage = ({ data }) => {
      clearTimeout(timer);
      port1.close();
      if (data) resolve({ client, file: data });
      else reject();
    };
    client.postMessage({ op: 'harmony-file', token, navigation }, [port2]);
  });
}

async function descriptor(event, token) {
  // For subresources the initiating tab must own the URL. Navigation requests
  // (including downloads) can arrive with no clientId. Only the window that
  // generated this random token can supply the descriptor after a worker wake.
  if (event.clientId) {
    const client = await self.clients.get(event.clientId);
    if (client) return ask(client, token, event.request.mode === 'navigate');
  }
  if (event.request.mode !== 'navigate') throw new Error();
  const tabs = await self.clients.matchAll({ type: 'window' });
  return Promise.any(tabs.map(client => ask(client, token, true)));
}

function rangeFor(value, size) {
  if (value === null) return [0, size - 1];
  const match = /^bytes=(\d*)-(\d*)$/i.exec(value.trim());
  if (!match || (!match[1] && !match[2])) return null;
  const first = match[1] ? Number(match[1]) : Math.max(0, size - Number(match[2]));
  const last = match[1] && match[2] ? Math.min(size - 1, Number(match[2])) : size - 1;
  if (!Number.isSafeInteger(first) || first > last) return null;
  return [first, last];
}

function asBytes(value, size) {
  const bytes = Uint8Array.from(atob(value.replaceAll('-', '+').replaceAll('_', '/')),
    c => c.charCodeAt(0));
  if (bytes.length !== size) throw new Error();
  return bytes;
}

function attachment(name) {
  // Strip path separators, controls and bidirectional overrides. Keep the
  // extension visible if a long name needs to be shortened.
  const encoder = new TextEncoder();
  let clean = new TextDecoder().decode(encoder.encode(name))
    .replace(/[\x00-\x1f\x7f-\x9f/\\<>:"|?*\u061c\u200b-\u200f\u2028-\u202e\u2066-\u2069]/g, '_')
    .replace(/^[. ]+|[. ]+$/g, '') || 'attachment';
  if (/^(con|prn|aux|nul|com[1-9]|lpt[1-9])(\.|$)/i.test(clean)) clean = '_' + clean;
  if (encoder.encode(clean).length > 210) {
    const ext = clean.match(/\.[a-z0-9]{1,15}$/i)?.[0] || '';
    let base = '';
    for (const ch of clean) {
      if (encoder.encode(base + ch).length > 190) break;
      base += ch;
    }
    clean = base + ext;
  }
  const ascii = clean.replace(/[^\x20-\x7e]|%/g, '_');
  const utf8 = encodeURIComponent(clean).replace(/['()*]/g, c => '%' + c.charCodeAt(0).toString(16));
  return 'attachment; filename="' + ascii + '"; filename*=UTF-8\'\'' + utf8;
}

// A message's MIME string and filename are untrusted. Only passive media
// formats with matching signatures can be served inline.
function mediaType(bytes, declared) {
  const type = declared.toLowerCase().split(';', 1)[0].trim();
  const text = String.fromCharCode(...bytes.subarray(0, 64));
  const at = (prefix, i = 0) => text.startsWith(prefix, i);
  const [a, b, c] = bytes;
  switch (type) {
    case 'image/jpeg': case 'image/jpg':
      if (a === 255 && b === 216 && c === 255) return 'image/jpeg';
      break;
    case 'image/png': if (at('\x89PNG\r\n\x1a\n')) return type; break;
    case 'image/gif': if (at('GIF87a') || at('GIF89a')) return type; break;
    case 'image/webp': if (at('RIFF') && at('WEBP', 8)) return type; break;
    case 'image/avif': if (at('ftyp', 4) && /avi[fs]/.test(text.slice(8))) return type; break;
    case 'image/bmp': if (at('BM')) return type; break;
    case 'image/x-icon': case 'image/vnd.microsoft.icon':
      if (at('\x00\x00\x01\x00')) return 'image/x-icon';
      break;
    case 'audio/mp4': case 'audio/m4a': case 'audio/x-m4a':
      if (at('ftyp', 4)) return 'audio/mp4';
      break;
    case 'video/mp4': case 'video/quicktime': case 'video/x-m4v':
      if (at('ftyp', 4)) return type === 'video/x-m4v' ? 'video/mp4' : type;
      break;
    case 'audio/webm': case 'video/webm':
      if (at('\x1a\x45\xdf\xa3') && text.includes('webm')) return type;
      break;
    case 'audio/mpeg': case 'audio/mp3':
      if (at('ID3') || (a === 255 && (b & 0xe0) === 0xe0)) return 'audio/mpeg';
      break;
    case 'audio/ogg': case 'video/ogg': case 'audio/opus': case 'application/ogg':
      if (at('OggS')) return type === 'video/ogg' ? type : 'audio/ogg';
      break;
    case 'audio/wav': case 'audio/x-wav': case 'audio/wave':
      if ((at('RIFF') || at('RF64')) && at('WAVE', 8)) return 'audio/wav';
      break;
    case 'audio/flac': case 'audio/x-flac':
      if (at('fLaC')) return 'audio/flac';
      break;
    case 'audio/aiff': case 'audio/x-aiff':
      if (at('FORM') && (at('AIFF', 8) || at('AIFC', 8))) return 'audio/aiff';
      break;
    case 'audio/aac':
      if (a === 255 && (b & 0xf6) === 0xf0) return type;
      break;
  }
  return BINARY;
}

// Retry only interrupted requests and temporary server failures. Never skip
// an invalid range or a failed authentication check.
async function fetchRange({ file, signal }, start, end) {
  const total = file.size + Math.ceil(file.size / CHUNK) * TAG;
  for (let attempt = 0; attempt < 4; attempt++) {
    if (attempt) await new Promise(resolve => setTimeout(resolve, 400 * 2 ** (attempt - 1)));
    if (signal.aborted) throw new Error();
    let response;
    try {
      response = await fetch('/api/files/' + file.id, {
        mode: 'same-origin', credentials: 'same-origin', referrerPolicy: 'no-referrer',
        cache: 'no-store', redirect: 'error', signal,
        headers: { Range: 'bytes=' + start + '-' + end },
      });
    } catch { continue; }
    if ([408, 429, 500, 502, 503, 504].includes(response.status)) {
      await response.body?.cancel();
      continue;
    }
    if (response.status !== 206 ||
        response.headers.get('Content-Range') !== 'bytes ' + start + '-' + end + '/' + total ||
        Number(response.headers.get('Content-Length')) !== end - start + 1 ||
        (response.headers.get('Content-Encoding') || 'identity') !== 'identity') {
      await response.body?.cancel();
      throw new Error();
    }
    try { return new Uint8Array(await response.arrayBuffer()); }
    catch { /* The connection closed before the full chunk arrived. */ }
  }
  throw new Error();
}

async function chunk(job, index) {
  const { file, signal } = job;
  const start = index * (CHUNK + TAG);
  const plainLength = Math.min(CHUNK, file.size - index * CHUNK);
  const boxed = await fetchRange(job, start, start + plainLength + TAG - 1);
  if (signal.aborted || boxed.length !== plainLength + TAG) throw new Error();
  const nonce = new Uint8Array(24);
  nonce.set(job.prefix);
  new DataView(nonce.buffer).setBigUint64(16, BigInt(index), true);
  const opened = self.nacl.secretbox.open(boxed, nonce, job.key);
  if (!opened || opened.length !== plainLength) throw new Error();
  return opened;
}

async function serve(event, token, download, done) {
  const req = event.request;
  let streamStarted = false;
  let source;
  const abort = new AbortController();
  const job = { signal: abort.signal, stop };
  function warn() {
    if (download && source && !job.signal.aborted) {
      try { source.client.postMessage({ op: 'harmony-file-error', token }); }
      catch { /* The initiating tab has already closed. */ }
    }
  }
  function failure(status) {
    warn();
    // A failed navigation should leave the live chat in place.
    return error(req.mode === 'navigate' ? 204 : status);
  }
  function stop() {
    if (abort.signal.aborted) return;
    abort.abort();
    req.signal.removeEventListener('abort', stop);
    jobs.delete(job);
    job.key?.fill(0);
    done();
  }
  try {
    try { source = await descriptor(event, token); } catch { return failure(404); }
    const { client, file } = source;
    const owner = client.id;
    if (!/^[a-f0-9]{32}$/.test(file.id) || !Number.isSafeInteger(file.size) ||
        file.size < 1 || file.size > FILE_LIMIT || req.signal.aborted) return failure(404);
    const range = req.headers.get('Range');
    const bounds = rangeFor(range, file.size);
    if (!bounds) return error(416, { 'Content-Range': 'bytes */' + file.size });
    const [first, last] = bounds;
    job.owner = owner;
    job.file = { id: file.id, size: file.size };
    job.key = asBytes(file.key, 32);
    job.prefix = asBytes(file.prefix, 16);
    file.key = file.prefix = null;
    jobs.add(job);
    req.signal.addEventListener('abort', stop, { once: true });

    let index = Math.floor(first / CHUNK);
    let ready;
    let type = BINARY;
    if (!download && req.mode !== 'navigate') {
      const known = checked.get(token);
      if (known?.owner === owner) {
        type = known.type;
      } else {
        const initial = await chunk(job, 0);
        type = mediaType(initial, file.type);
        if (index === 0) ready = initial;
        if (checked.size >= 128) checked.delete(checked.keys().next().value);
        checked.set(token, { owner, type });
      }
    }
    const headers = {
      ...safeHeaders,
      'Content-Type': type,
      'Content-Disposition': type === BINARY ? attachment(file.name) : 'inline',
      'Accept-Ranges': 'bytes',
      'Content-Length': String(last - first + 1),
    };
    if (range !== null) headers['Content-Range'] = 'bytes ' + first + '-' + last + '/' + file.size;
    const init = { headers, status: range === null ? 200 : 206 };
    if (req.method === 'HEAD') return new Response(null, init);

    // Verify the first requested chunk before returning a successful status.
    // Subsequent reads are demand-driven. A seek or logout cancels the fetch.
    ready ||= await chunk(job, index);
    const body = new ReadableStream({
      async pull(controller) {
        try {
          const plain = ready || await chunk(job, index);
          ready = null;
          if (job.signal.aborted) throw new Error();
          const offset = index++ * CHUNK;
          const from = Math.max(0, first - offset);
          const to = Math.min(plain.length, last - offset + 1);
          controller.enqueue(plain.subarray(from, to));
          if (offset + to > last) {
            controller.close();
            stop();
          }
        } catch {
          warn();
          controller.error(new Error('Could not read the encrypted attachment.'));
          stop();
        }
      },
      cancel: stop,
    }, { highWaterMark: 0 });
    const response = new Response(body, init);
    streamStarted = true;
    return response;
  } catch { return failure(502); }
  finally { if (!streamStarted) stop(); }
}

self.addEventListener('fetch', event => {
  const req = event.request;
  const url = new URL(req.url);
  if (url.origin !== self.location.origin || !url.pathname.startsWith('/_media/')) return;
  const route = /^\/_media\/([a-f0-9]{32})\/(view|save)$/.exec(url.pathname);
  if (!route || url.search || !['GET', 'HEAD'].includes(req.method) ||
      !['', 'audio', 'video', 'image', 'document'].includes(req.destination) ||
      ['cross-site', 'same-site'].includes(req.headers.get('Sec-Fetch-Site'))) {
    event.respondWith(error(404));
    return;
  }
  let done;
  event.waitUntil(new Promise(resolve => { done = resolve; }));
  event.respondWith(serve(event, route[1], route[2] === 'save', done));
});
