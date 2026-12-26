import { CHUNK, cipherSize, newFile, validSize } from './privacy.js';

const sideLimit = 4096;
const headerSize = 64 * 1024;
const blockSize = CHUNK + 16;
const types = ['image/png', 'image/jpeg', 'image/gif', 'image/webp', 'image/avif', 'video/webm'];
const isId = id => typeof id === 'string' && /^[0-9a-f]{32}$/.test(id);
const canceled = signal => signal?.reason || new DOMException('Canceled', 'AbortError');

function check(file, signal) {
  if (signal?.aborted) throw canceled(signal);
  if (!validSize(file?.size)) {
    throw Error('Choose a file between 1 byte and 16 GiB.');
  }
}

function dimensions(width, height) {
  if (!Number.isInteger(width) || !Number.isInteger(height) || width < 1 || height < 1) {
    throw Error('Choose a readable image or a WebM with a video track.');
  }
  if (width > sideLimit || height > sideLimit) throw Error('Use media up to 4096 pixels on each side.');
}

// Video and image decoding, canvas compression and worker replies are native
// asynchronous operations. Let cancellation release the source immediately.
function abortable(task, signal) {
  if (!signal) return task;
  return new Promise((resolve, reject) => {
    const stop = () => reject(canceled(signal));
    if (signal.aborted) stop();
    else signal.addEventListener('abort', stop, { once: true });
    task.then(resolve, reject).finally(() => signal.removeEventListener('abort', stop));
  });
}

async function read(file, start, signal) {
  check(file, signal);
  return new Uint8Array(await abortable(file.slice(start, start + headerSize).arrayBuffer(), signal));
}

// Skip the GIF's palettes, extensions and length-prefixed data blocks. An
// image separator inside compressed pixels does not count as another frame.
async function animatedGif(file, bytes, signal) {
  const palette = flags => (flags & 128) ? 6 << (flags & 7) : 0;
  let at = 13 + palette(bytes[10]), base = 0, blocks = false, frames = 0;
  while (at < file.size) {
    if (at + 10 > base + bytes.length && base + bytes.length < file.size) {
      bytes = await read(file, at, signal);
      base = at;
    }
    const tag = bytes[at++ - base];
    if (blocks) {
      at += tag;
      blocks = !!tag;
    } else if (tag === 0x21) {
      at++; // Extension label
      blocks = true;
    } else if (tag === 0x2c) {
      if (++frames > 1) return true;
      at += 10 + palette(bytes[at + 8 - base]); // Descriptor and LZW code size
      blocks = true;
    } else if (tag !== 0) break;
  }
  return false;
}

async function identify(file, signal) {
  const bytes = await read(file, 0, signal);
  const header = String.fromCharCode(...bytes.subarray(0, 64));
  const view = new DataView(bytes.buffer);
  if (header.startsWith('\x89PNG\r\n\x1a\n') && header.startsWith('IHDR', 12) && bytes.length >= 24) {
    dimensions(view.getUint32(16), view.getUint32(20));
    let motion = false;
    for (let at = 8; at + 12 <= bytes.length; at += view.getUint32(at) + 12) {
      const name = view.getUint32(at + 4);
      if (name === 0x49444154) break; // IDAT
      if (name === 0x6163544c) { motion = view.getUint32(at + 8) > 1; break; } // acTL
    }
    return { type: 'image/png', motion };
  }
  if (header.startsWith('\xff\xd8\xff')) return { type: 'image/jpeg', motion: false };
  if (/^GIF8[79]a/.test(header) && bytes.length >= 13) {
    dimensions(view.getUint16(6, true), view.getUint16(8, true));
    return { type: 'image/gif', motion: await animatedGif(file, bytes, signal) };
  }
  if (header.startsWith('RIFF') && header.startsWith('WEBP', 8)) {
    return { type: 'image/webp', motion: header.startsWith('VP8X', 12) && !!(bytes[20] & 2) };
  }
  if (header.startsWith('ftyp', 4) && /avi[fs]/.test(header.slice(8))) {
    return { type: 'image/avif', motion: header.slice(8).includes('avis') };
  }
  if (header.startsWith('\x1a\x45\xdf\xa3') && header.includes('webm')) {
    return { type: 'video/webm', motion: true };
  }
  throw Error('Choose a PNG, JPEG, GIF, WebP, AVIF or WebM file.');
}

async function poster(source, width, height, signal) {
  const canvas = document.createElement('canvas');
  const context = canvas.getContext('2d');
  const prefix = 'data:image/webp;base64,';
  let scale = Math.min(1, 800 / Math.max(width, height));
  // Only the preview is resized. Preserve the entire frame and its alpha.
  for (let attempt = 0; attempt < 6; attempt++) {
    canvas.width = Math.max(1, Math.round(width * scale));
    canvas.height = Math.max(1, Math.round(height * scale));
    context.imageSmoothingQuality = 'high';
    context.drawImage(source, 0, 0, canvas.width, canvas.height);
    const blob = await abortable(new Promise(resolve =>
      canvas.toBlob(resolve, 'image/webp', attempt ? 0.77 : 0.86)), signal);
    if (!blob || blob.type !== 'image/webp') break;
    if (prefix.length + 4 * Math.ceil(blob.size / 3) <= 60000) {
      const bytes = new Uint8Array(await abortable(blob.arrayBuffer(), signal));
      return prefix + btoa(String.fromCharCode(...bytes));
    }
    scale *= Math.min(0.84, Math.sqrt(40000 / blob.size));
  }
  throw Error('This browser could not create a WebP preview.');
}

export async function inspectMedia(file, signal) {
  check(file, signal);
  const { type, motion } = await identify(file, signal);
  check(file, signal);
  const video = type === 'video/webm';
  const source = document.createElement(video ? 'video' : 'img');
  // Give the decoder the verified container type even when the OS did not
  // recognize the extension. A blob URL leaves video reads to the demuxer.
  const url = URL.createObjectURL(file.slice(0, file.size, type));
  let timer;
  try {
    await abortable(new Promise((resolve, reject) => {
      const fail = () => reject(Error('This browser could not decode the selected media.'));
      timer = setTimeout(fail, 60000);
      source.onerror = fail;
      if (video) {
        source.defaultMuted = source.muted = source.playsInline = true;
        source.preload = 'metadata';
        source.onloadedmetadata = () => {
          try {
            dimensions(source.videoWidth, source.videoHeight);
            // Chromium may report loadeddata without decoding a paused
            // metadata-only source. Seek just inside the first frame.
            source.currentTime = Math.min(0.001, source.duration / 2 || 0.001);
          }
          catch (e) { reject(e); }
        };
        source.onseeked = resolve;
      } else {
        source.decoding = 'async';
        source.onload = resolve;
      }
      source.src = url;
    }), signal);
    const width = video ? source.videoWidth : source.naturalWidth;
    const height = video ? source.videoHeight : source.naturalHeight;
    dimensions(width, height);
    if (!video) await abortable(source.decode(), signal);
    return { width, height, type, motion, poster: await poster(source, width, height, signal) };
  } finally {
    clearTimeout(timer);
    source.onerror = source.onload = source.onloadedmetadata = source.onseeked = null;
    source.removeAttribute('src');
    if (video) source.load();
    URL.revokeObjectURL(url);
  }
}

function uploadError(status, data) {
  if (status === 401) window.dispatchEvent(new Event('expired'));
  return Object.assign(Error(data?.error || 'Profile upload interrupted. Please try again.'), { status });
}

async function request(method, id, body, signal) {
  const response = await fetch('/api/uploads' + (id ? '/' + id : ''), {
    method, signal, mode: 'same-origin', redirect: 'error', cache: 'no-store',
    keepalive: method === 'DELETE',
    headers: body ? { 'Content-Type': 'application/json' } : {},
    body: body ? JSON.stringify(body) : undefined,
  }).catch(() => { throw signal?.aborted ? canceled(signal) : uploadError(0); });
  const data = await response.json().catch(() => null);
  if (!response.ok) throw uploadError(response.status, data);
  return data;
}

function discard(id) {
  if (isId(id)) return request('DELETE', id, null, AbortSignal.timeout(8000)).catch(() => {});
}

function encrypt(worker, file, meta, offset, signal) {
  return abortable(new Promise((resolve, reject) => {
    const fail = () => reject(Error('Could not read or encrypt this file. Choose it again.'));
    worker.onerror = worker.onmessageerror = fail;
    worker.onmessage = ({ data }) => data instanceof Uint8Array ? resolve(data) : fail();
    worker.postMessage({ file, meta, offset });
  }), signal);
}

function patch(id, offset, block, signal, progress) {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    const stop = () => xhr.abort();
    xhr.open('PATCH', '/api/uploads/' + id);
    xhr.responseType = 'json';
    xhr.timeout = 300000;
    xhr.setRequestHeader('Upload-Offset', String(offset));
    xhr.setRequestHeader('Content-Type', 'application/octet-stream');
    xhr.upload.onprogress = event => progress(Math.max(0, event.loaded - 16));
    xhr.onabort = () => reject(canceled(signal));
    xhr.onerror = xhr.ontimeout = () => reject(uploadError(0));
    xhr.onloadend = () => signal?.removeEventListener('abort', stop);
    xhr.onload = () => {
      if (xhr.status < 200 || xhr.status >= 300) reject(uploadError(xhr.status, xhr.response));
      else if (xhr.response?.offset !== offset + block.length) reject(uploadError(409));
      else resolve();
    };
    if (signal?.aborted) { reject(canceled(signal)); return; }
    signal?.addEventListener('abort', stop, { once: true });
    // Use the same bounded-memory request body as chat attachments.
    xhr.send(new Blob([block]));
  });
}

// A missing PATCH response can mean either side of a commit. Reuse exactly
// the same encrypted block and consult the server's durable cursor first.
async function transfer(id, offset, block, signal, progress) {
  for (let retry = 0; ; retry++) {
    try {
      if (retry) {
        await abortable(new Promise(resolve => setTimeout(resolve, 400 * 2 ** (retry - 1))), signal);
        const status = await request('GET', id, null, signal);
        if (status?.offset === offset + block.length) return;
        if (status?.offset !== offset) throw Error('Unexpected upload offset. Choose the file again.');
      }
      await patch(id, offset, block, signal, progress);
      return;
    } catch (e) {
      if (signal?.aborted) throw canceled(signal);
      if (retry >= 4 || !([0, 408, 409, 429, 500, 502, 503, 504].includes(e.status) ||
          (e.status === 400 && /interrupted/i.test(e.message)))) throw e;
    }
  }
}

export async function uploadProfile(file, slot, info, signal, onProgress) {
  check(file, signal);
  if (!['avatar', 'banner'].includes(slot) || !types.includes(info?.type) ||
      typeof info.motion !== 'boolean' || typeof info.poster !== 'string' ||
      !info.poster.startsWith('data:image/webp;base64,') || info.poster.length > 60000) {
    throw Error('Choose a valid profile image or video.');
  }
  dimensions(info.width, info.height);
  const meta = newFile(file);
  const total = cipherSize(file.size);
  let id, worker, sent = -1;
  function progress(bytes) {
    if (bytes > sent && !signal?.aborted) {
      sent = bytes;
      onProgress?.(bytes);
    }
  }
  progress(0);
  check(file, signal);
  // If cancellation races the reservation, still collect the ID to free it.
  const pending = request('POST', '', { profile: slot, size: total }, AbortSignal.timeout(60000));
  try {
    const created = await abortable(pending, signal);
    if (!isId(created?.id)) throw Error('Could not start the profile upload.');
    id = created.id;
    if (created.offset !== 0) throw Error('Unexpected upload offset.');
    check(file, signal);
    worker = new Worker('/encrypt-worker.js', { type: 'module' });
    for (let offset = 0, plain = 0; offset < total; offset += blockSize, plain += CHUNK) {
      const block = await encrypt(worker, file, meta, offset, signal);
      if (block.length !== Math.min(blockSize, total - offset)) throw Error('Incomplete file block.');
      await transfer(id, offset, block, signal,
        n => progress(Math.min(file.size - 1, plain + n)));
      progress(Math.min(file.size, plain + CHUNK));
      check(file, signal);
    }
    const { type, width, height, motion, poster } = info;
    return { ...meta, id, type, width, height, motion, poster };
  } catch (e) {
    if (signal?.reason === 'directory-reset') throw e;
    if (id) await discard(id);
    else if (signal?.aborted) pending.then(entry => discard(entry?.id)).catch(() => {});
    throw e;
  } finally {
    worker?.terminate();
  }
}
