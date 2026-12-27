import {useCallAudio} from './audio-graph.js';

// Reuse incoming RTP voice levels where available. Local microphones and
// receivers without levels use the existing Web Audio meter. No screen audio,
// change to playout or signaling, or transmission of samples from this tab.
const meters = new Map();
let timer;
export function refreshSpeakers() {
  for (const el of globalThis.document?.querySelectorAll?.('[data-speaker]') || []) {
    el.classList.toggle('speaking', !!meters.get(el.dataset.speaker)?.on);
  }
}

function reset(m) {
  m.on = false;
  m.hold = m.rise = 0;
  m.floor = .001;
}
function dispose(m) {
  m.input?.disconnect();
  m.analyser?.disconnect();
  m.graph?.release();
  m.input = m.analyser = m.graph = m.samples = null;
}
function attach(m) {
  if (m.graph) return;
  m.graph = useCallAudio();
  const {context} = m.graph;
  m.input = context.createMediaStreamSource(new MediaStream([m.track]));
  m.analyser = context.createAnalyser();
  m.analyser.fftSize = 2048;
  m.samples = new Float32Array(m.analyser.fftSize);
  m.input.connect(m.analyser);
}
function level(m, now) {
  if (m.probe) {
    let latest, timestamp = -Infinity;
    try {
      for (const s of m.receiver.getSynchronizationSources()) {
        // Some receivers report epoch milliseconds, others use the page
        // clock. Compare and deduplicate on the page clock in both cases.
        // Never treat an old source as new just because it was polled again.
        const raw = s.timestamp;
        if (!Number.isFinite(raw)) continue;
        const time = raw > now + 5 ? raw - performance.timeOrigin : raw;
        if (time >= 0 && time >= now - 160 && time <= now + 5 && time > timestamp) {
          latest = s;
          timestamp = time;
        }
      }
    } catch { m.probe = false; }
    if (latest) {
      const {audioLevel} = latest;
      if (Number.isFinite(audioLevel) && audioLevel >= 0 && audioLevel <= 1) {
        // A 60 ms Opus packet may be seen twice by the 40 ms polling loop.
        // One packet must not satisfy both attack samples or extend a hold.
        if (timestamp <= m.lastPacket) return null;
        if (m.graph) dispose(m);
        m.lastPacket = timestamp;
        return audioLevel;
      }
      // The receiver supplies packets but no usable audio-level extension.
      // Choose the analyser once for this track instead of switching per poll.
      m.probe = false;
    }
    // Empty or stale after live levels normally means Opus silence. Avoid
    // opening a new audio graph between words. At startup allow a short
    // interval for the first packet, then meter even if no source is reported.
    if (m.probe && (Number.isFinite(m.lastPacket) || now < m.probeUntil)) return null;
  }
  attach(m);
  const {samples} = m;
  m.analyser.getFloatTimeDomainData(samples);
  let power = 0;
  for (let i = 0; i < samples.length; i++) power += samples[i] * samples[i];
  return Math.sqrt(power / samples.length);
}
function measure(m, now) {
  if (!m.track.enabled || m.track.muted) {
    reset(m);
    return;
  }
  const rms = level(m, now);
  if (rms === null) {
    if (now - m.lastPacket > 160) m.rise = 0;
    if (now > m.hold) m.on = false;
    return;
  }
  // A short attack rejects clicks, hysteresis and a short hold bridge syllables.
  // Track the quiet background slowly without chasing normal speech.
  const start = Math.max(.006, m.floor * 3.1);
  if (rms < (m.on ? start * .55 : start)) {
    m.rise = 0;
    if (now > m.hold) m.on = false;
    if (!m.on) m.floor += (Math.min(.012, rms) - m.floor) * (rms < m.floor ? .22 : .035);
  } else if (m.on || ++m.rise >= 2) {
    m.on = true;
    m.hold = now + 210;
  }
}
function sample() {
  let changed = false;
  const now = performance.now();
  for (const [id, m] of meters) {
    if (m.track.readyState === 'ended') { forgetSpeaker(id); continue; }
    if (m.silent) continue;
    const was = m.on;
    try { measure(m, now); }
    catch { forgetSpeaker(id); continue; } // Meter errors must never prevent calls.
    if (was !== m.on) changed = true;
  }
  if (changed) refreshSpeakers();
}
function schedule() {
  const doc = globalThis.document;
  let awake = false, changed = false;
  for (const [id, m] of meters) {
    if (!doc?.hidden && !m.silent) {
      try {
        // Keep local AudioContext creation in the user gesture when possible.
        if (!m.probe) attach(m);
        awake = true;
        continue;
      } catch { meters.delete(id); }
    }
    changed ||= m.on;
    reset(m);
    // Only release the meter's reference. The optional microphone filter
    // has its own reference to the shared graph and continues to run.
    dispose(m);
  }
  if (awake && timer == null) timer = setInterval(sample, 40);
  if (!awake && timer != null) { clearInterval(timer); timer = null; }
  if (!meters.size) doc?.removeEventListener('visibilitychange', schedule);
  if (changed) refreshSpeakers();
}
export function forgetSpeaker(id) {
  const m = meters.get(id);
  if (!m) return;
  meters.delete(id);
  dispose(m);
  schedule();
  if (m.on) refreshSpeakers();
}
export function voiceTrack(id, track, silent, receiver) {
  if (!id) return;
  const prior = meters.get(id);
  if (!track || track.readyState === 'ended') { forgetSpeaker(id); return; }
  if (prior?.track === track && prior.receiver === receiver) {
    if (prior.silent === !!silent) return;
    prior.silent = !!silent;
    schedule();
    return;
  }
  const probe = receiver?.track === track && typeof receiver.getSynchronizationSources === 'function';
  const m = {track, silent: !!silent, receiver, probe,
    lastPacket: -Infinity, probeUntil: performance.now() + 120};
  reset(m);
  meters.set(id, m);
  if (!prior && meters.size === 1) {
    globalThis.document?.addEventListener('visibilitychange', schedule);
  }
  schedule();
  if (prior) dispose(prior);
  if (prior?.on) refreshSpeakers();
}
