// Change our sender only, after the peers agree on codecs. Leave the SDP,
// retransmission formats and the peer's choice of encoder intact.
const trials = new WeakMap();
const vp8 = codec => codec?.mimeType?.toLowerCase() === 'video/vp8';

function highProfile(codec, fps) {
  if (codec.mimeType.toLowerCase() !== 'video/h264' || codec.clockRate !== 90000) return;
  const fields = new Map();
  for (const param of (codec.sdpFmtpLine || '').toLowerCase().split(';')) {
    const [key, value] = param.trim().split('=');
    if (fields.has(key)) return;
    fields.set(key, value);
  }
  const id = fields.get('profile-level-id');
  if (fields.get('packetization-mode') !== '1' || !/^6400(?:1f|28|29|2a|32|33|34)$/.test(id)) return;
  // 1920x1080 requires 120 x 68 macroblocks. Respect explicit peer limits.
  if (fields.has('max-fs') && !(Number(fields.get('max-fs')) >= 8160)) return;
  if (fields.has('max-mbps') && !(Number(fields.get('max-mbps')) >= 8160 * fps)) return;
  // Chromium commonly negotiates High 3.1 with level asymmetry at 30 fps.
  // For 60 fps keep VP8 unless the negotiated level itself permits 1080p60.
  if (id === '64001f' && fields.get('level-asymmetry-allowed') !== '1') return;
  if (fps === 60 && parseInt(id.slice(4), 16) < 42) return;
  return id;
}

function candidate(params, receiving) {
  const encoding = params.encodings?.[0];
  if (params.encodings?.length !== 1 || encoding.active === false) return;
  if (!receiving && (!vp8(params.codecs?.[0]) || encoding.codec)) return;
  const {maxFramerate: fps, maxBitrate: bitrate} = encoding;
  if (![30, 60].includes(fps) || !(bitrate > 0)) return;
  for (const codec of receiving ? receiving.getParameters().codecs : params.codecs) {
    const id = highProfile(codec, fps);
    if (id) return {codec, id, fps, bitrate, key: [id, fps, bitrate].join('/')};
  }
}

async function capable({id, fps, bitrate}, decoding = false) {
  const capabilities = globalThis.navigator?.mediaCapabilities;
  const method = decoding ? 'decodingInfo' : 'encodingInfo';
  if (!capabilities?.[method]) return false;
  const contentType = 'video/H264;profile-level-id=' + id + ';packetization-mode=1';
  let timer;
  try {
    const info = await Promise.race([
      capabilities[method]({type: 'webrtc',
        video: {contentType, width: 1920, height: 1080, framerate: fps, bitrate}}),
      new Promise(resolve => { timer = setTimeout(() => resolve(null), 250); }),
    ]);
    return info?.supported === true && info.smooth === true && (decoding || info.powerEfficient === true);
  } finally { clearTimeout(timer); }
}

// Called after either negotiation or replaceTrack, whichever finishes last.
// Don't delay the share or the call while waiting for an optional browser API.
export async function preferShareCodec(sender, key, currentPeer = () => true) {
  try {
    const track = sender.track;
    if (!key || track?.kind !== 'video' || track.readyState !== 'live' || trials.has(sender)) return;
    const proposed = candidate(sender.getParameters());
    if (proposed?.key !== key) return;
    const trial = {bad: 0};
    trials.set(sender, trial);
    if (!await capable(proposed) || !currentPeer() || sender.track !== track || track.readyState !== 'live') return;
    // RTP transaction IDs and negotiated formats can change during the probe.
    const params = sender.getParameters();
    const current = candidate(params);
    if (current?.key !== key) return;
    params.encodings[0].codec = current.codec;
    await sender.setParameters(params);
    trial.fps = current.fps;
    return true;
  } catch { /* Unsupported selection leaves the existing encoder in place. */ }
}

// Reuse the normal call stats. Only judge frame rate when the source is
// moving. Two poor observations return this peer to VP8 without renegotiation.
export async function checkShareCodec(sender, report, video) {
  const trial = trials.get(sender);
  if (!trial?.fps || trial.restoring || !sender.track || !video) return;
  try {
    if (report.get(video.codecId)?.mimeType?.toLowerCase() !== 'video/h264') return;
    const source = report.get(video.mediaSourceId);
    const size = source?.width ? source : sender.track.getSettings?.();
    const scaled = size?.width === 1920 && size.height === 1080 && video.frameHeight > 0 &&
      (video.frameWidth < size.width || video.frameHeight < size.height);
    const desired = Math.min(trial.fps, source?.framesPerSecond);
    const slow = desired >= 24 && (video.framesPerSecond < desired * .93 ||
      (video.framesEncoded != null && video.framesEncoded === trial.frames));
    trial.frames = video.framesEncoded;
    trial.bad = scaled || slow || video.powerEfficientEncoder === false ? trial.bad + 1 : 0;
    if (trial.bad >= 2) await restore(sender);
  } catch { /* Stats are optional. */ }
}

async function restore(sender) {
  const trial = trials.get(sender);
  if (!trial?.fps || trial.restoring) return;
  trial.restoring = true;
  try {
    const params = sender.getParameters();
    const prior = params.codecs.find(vp8);
    if (!prior || params.encodings.length !== 1) return;
    params.encodings[0].codec = prior;
    await sender.setParameters(params);
    trial.fps = 0;
  } catch { /* A later sample can retry after a concurrent negotiation. */ }
  finally { trial.restoring = false; }
}

// Optional fields on the existing encrypted call state. screenRx advertises
// smooth decoding of one negotiated profile/fps/bitrate. screenTx requests
// proof of progress and screenAck confirms it. A legacy viewer stays on VP8.
export function shareVideo({sender, receiver}, notify) {
  let closed = false, watching = false, checked = false, observed = false;
  let allowed, ready, ack = false, pending, deadline, observation;

  async function advertise() {
    try {
      const format = candidate(sender.getParameters(), receiver);
      if (!format || checked) return;
      checked = true;
      if (!await capable(format, true) || closed || !watching) return;
      ready = format.key;
      notify();
    } catch { /* Keep the default if the receiver cannot be checked. */ }
  }

  // At most four reads in this peer session. The decoder must advance after
  // changing codecs. A positive counter alone may include earlier VP8 frames.
  async function observe(left = 4, previous) {
    if (closed || !watching || ack) return;
    try {
      const report = await receiver.getStats();
      if (closed || !watching) return;
      const row = [...report.values()].find(r => r.type === 'inbound-rtp' && r.kind === 'video');
      if (row && report.get(row.codecId)?.mimeType?.toLowerCase() === 'video/h264') {
        if (row.framesDecoded > previous) {
          ack = true;
          notify();
          return;
        }
        previous = row.framesDecoded;
      }
    } catch { /* A missing acknowledgement restores the original codec. */ }
    if (left > 1 && !closed && watching) observation = setTimeout(() => observe(left - 1, previous), 700);
  }

  function finish(revert) {
    if (!pending) return;
    clearTimeout(deadline);
    pending = undefined;
    if (revert) void restore(sender);
  }

  async function start(track, key) {
    if (!await preferShareCodec(sender, key, () => !closed && key === allowed) || closed) return;
    if (track !== sender.track || track.readyState !== 'live' || key !== allowed) {
      await restore(sender);
      return;
    }
    pending = {track, key};
    deadline = setTimeout(() => {
      if (!closed && pending?.track === track) finish(true);
    }, 6000);
    notify();
  }

  function update(receiving = watching) {
    watching = receiving;
    if (closed) return;
    if (watching && !checked) void advertise();
    if (pending && (pending.track !== sender.track || pending.track.readyState !== 'live')) finish(true);
    if (allowed && sender.track && !trials.has(sender)) void start(sender.track, allowed);
  }

  return {
    update,
    fields() {
      const fields = {};
      if (watching && ready) fields.screenRx = ready;
      if (watching && ack) fields.screenAck = ready;
      if (pending) fields.screenTx = pending.key;
      return fields;
    },
    receive(state) {
      if (closed) return;
      allowed = typeof state.screenRx === 'string' && state.screenRx.length <= 32 ? state.screenRx : undefined;
      if (pending && state.screenAck === pending.key && allowed === pending.key) finish(false);
      if (watching && ready && !observed && state.screenTx === ready) {
        observed = true;
        void observe();
      }
      update();
    },
    close() {
      closed = true;
      clearTimeout(observation);
      finish(false);
    },
  };
}
