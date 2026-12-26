import {useCallAudio} from './audio-graph.js';

// One analyser per voice track. Neither screen audio nor speaker levels go
// through signaling. All level samples stay in the current tab.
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
function measure(m, now) {
  const {track, analyser, samples} = m;
  if (m.silent || !track.enabled || track.muted || track.readyState === 'ended') {
    reset(m);
    return;
  }
  analyser.getFloatTimeDomainData(samples);
  let power = 0;
  for (let i = 0; i < samples.length; i++) power += samples[i] * samples[i];
  const rms = Math.sqrt(power / samples.length);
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
  for (const m of meters.values()) {
    const was = m.on;
    measure(m, now);
    if (was !== m.on) changed = true;
  }
  if (changed) refreshSpeakers();
}
function schedule() {
  const doc = globalThis.document;
  if (timer) { clearInterval(timer); timer = null; }
  if (!meters.size) {
    doc?.removeEventListener('visibilitychange', schedule);
    return;
  }
  if (doc?.hidden) {
    for (const m of meters.values()) reset(m);
    refreshSpeakers();
    return;
  }
  timer = setInterval(sample, 40);
}
function dispose(m) {
  m.input?.disconnect();
  m.analyser?.disconnect();
  m.graph?.release();
}
export function forgetSpeaker(id) {
  const m = meters.get(id);
  if (!m) return;
  meters.delete(id);
  dispose(m);
  if (!meters.size) schedule();
  if (m.on) refreshSpeakers();
}
export function voiceTrack(id, track, silent) {
  if (!id) return;
  const prior = meters.get(id);
  if (!track || track.readyState === 'ended') { forgetSpeaker(id); return; }
  if (prior?.track === track) {
    prior.silent = !!silent;
    if (silent) {
      const was = prior.on;
      reset(prior);
      if (was) refreshSpeakers();
    }
    return;
  }
  const m = {track, silent: !!silent};
  reset(m);
  try {
    m.graph = useCallAudio();
    const {context} = m.graph;
    m.input = context.createMediaStreamSource(new MediaStream([track]));
    m.analyser = context.createAnalyser();
    m.analyser.fftSize = 2048;
    m.samples = new Float32Array(m.analyser.fftSize);
    m.input.connect(m.analyser);
  } catch {
    // A missing meter must never prevent the call or its audio.
    dispose(m);
    forgetSpeaker(id);
    return;
  }
  if (prior) dispose(prior);
  meters.set(id, m);
  if (prior?.on) refreshSpeakers();
  if (!prior && meters.size === 1) {
    globalThis.document?.addEventListener('visibilitychange', schedule);
    schedule();
  }
}
