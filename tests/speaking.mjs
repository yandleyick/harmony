// Run with node --test tests/speaking.mjs. No devices, real audio, network or wall-clock timers.
import test from 'node:test';
import assert from 'node:assert/strict';
import { voiceTrack, forgetSpeaker, refreshSpeakers } from '../web/speaking.js';
import { useCallAudio } from '../web/audio-graph.js';

function sandbox(t) {
  let now = 10000, audio = .05;
  const flags = {}, contexts = [], timers = new Map();
  const counters = { analysers: 0, reads: 0, closed: 0, disconnected: 0 };
  const document = new EventTarget();
  document.hidden = false;
  document.querySelectorAll = () => ['me', 'peer', 'other'].map(id => ({
    dataset: { speaker: id },
    classList: { toggle(name, value) { assert.equal(name, 'speaking'); flags[id] = value; } },
  }));
  class AudioContext {
    state = 'running';
    constructor(opts) {
      assert.equal(opts.sampleRate, 48000);
      contexts.push(this);
    }
    createMediaStreamSource(stream) {
      assert.equal(stream.tracks.length, 1);
      if (stream.tracks[0].broken) throw Error('simulated unavailable source');
      return { connect() {}, disconnect() { counters.disconnected++; } };
    }
    createAnalyser() {
      counters.analysers++;
      return {
        disconnect() {},
        getFloatTimeDomainData(samples) {
          assert.equal(samples.length, 2048);
          counters.reads++;
          samples.fill(audio);
        },
      };
    }
    async close() { this.state = 'closed'; counters.closed++; }
  }
  class MediaStream { constructor(tracks) { this.tracks = tracks; } }
  for (const [key, value] of Object.entries({
    document, AudioContext, MediaStream, performance: { now: () => now, timeOrigin: 1798256455898.5 },
    setInterval(fn, ms) { assert.equal(ms, 40); timers.set(fn, fn); return fn; },
    clearInterval(fn) { timers.delete(fn); },
  })) {
    const before = Object.getOwnPropertyDescriptor(globalThis, key);
    Object.defineProperty(globalThis, key, { value, configurable: true });
    t.after(() => before ? Object.defineProperty(globalThis, key, before) : delete globalThis[key]);
  }
  const track = { enabled: true, muted: false, readyState: 'live' };
  let packets = [];
  const receiver = { track, getSynchronizationSources: () => packets };
  const tick = (n = 1) => {
    for (let i = 0; i < n; i++) {
      now += 40;
      assert.ok(timers.size <= 1);
      for (const cb of timers.values()) cb();
    }
  };
  return {
    track, receiver, flags, contexts, timers, counters, tick,
    setAudio(v) { audio = v; },
    hide(v) { document.hidden = v; document.dispatchEvent(new Event('visibilitychange')); },
    packet(audioLevel, age = 0) { return { timestamp: now - age, audioLevel }; },
    epoch(audioLevel, age = 0) { return { timestamp: performance.timeOrigin + now - age, audioLevel }; },
    write(...values) { packets = values; tick(); },
  };
}

function check(name, run) {
  test(name, t => {
    const ctx = sandbox(t);
    try { run(ctx); }
    finally {
      for (const id of ['me','peer','other']) forgetSpeaker(id);
      assert.equal(ctx.timers.size, 0);
      assert.equal(ctx.counters.closed, ctx.contexts.length);
    }
  });
}

check('RTP levels need two distinct fresh samples and expire through Opus silence', s => {
  voiceTrack('peer', s.track, false, s.receiver);
  s.write(s.packet(.2));
  s.tick(); // Same packet a second time.
  assert.ok(!s.flags.peer);
  s.write(s.packet(.2));
  assert.equal(s.flags.peer, true);
  s.tick(5);
  assert.equal(s.flags.peer, true);
  s.tick();
  assert.equal(s.flags.peer, false);
  for (let i = 0; i < 20; ++i) {
    s.write(s.packet(.2, 8000));
    s.write();
    s.write(s.packet(.2), s.packet(0, 85));
    s.write(s.packet(0, 85), s.packet(.2));
    assert.equal(s.flags.peer, true);
    s.tick(25);
    assert.equal(s.flags.peer, false);
  }
  assert.equal(s.contexts.length, 0);
});

check('RTP silence, mic mute and UI refresh never change playout or create an analyser', s => {
  voiceTrack('peer', s.track, false, s.receiver);
  s.write(s.packet(0)); s.write(s.packet(0));
  s.write(s.packet(.3)); s.write(s.packet(.2));
  assert.equal(s.flags.peer, true);
  voiceTrack('peer', s.track, true, s.receiver);
  assert.equal(s.flags.peer, false);
  assert.equal(s.timers.size, 0);
  assert.equal(s.track.enabled, true);
  voiceTrack('peer', s.track, false, s.receiver);
  s.write(s.packet(.3)); s.write(s.packet(.3));
  s.hide(true);
  assert.equal(s.timers.size, 0);
  assert.equal(s.flags.peer, false);
  s.tick(200); s.hide(false); s.tick(2);
  assert.equal(s.flags.peer, false);
  s.write(s.packet(.1)); s.write(s.packet(.15));
  refreshSpeakers();
  assert.equal(s.flags.peer, true);
  assert.equal(s.counters.analysers, 0);
});

check('epoch timestamps use fresh levels without constructing or polling a Web Audio graph', s => {
  voiceTrack('peer', s.track, false, s.receiver);
  const first = s.epoch(.2);
  s.write(first);
  s.write(first);
  assert.ok(!s.flags.peer, 'one packet cannot trigger speech');
  for (let i = 0; i < 50; i++) {
    s.write(s.epoch(.2));
    assert.ok(s.flags.peer);
  }
  s.tick(5);
  assert.ok(s.flags.peer);
  s.tick();
  assert.equal(s.flags.peer, false, 'a stale packet cannot prolong speech');
  s.write(s.epoch(.3)); s.write(s.epoch(.4));
  assert.ok(s.flags.peer);
  s.write(s.epoch(0)); s.tick(6);
  assert.equal(s.flags.peer, false);
  assert.equal(s.contexts.length, 0);
  assert.equal(s.counters.reads, 0);
});

check('freshness and source ordering are independent of timestamp representation', s => {
  voiceTrack('peer', s.track, false, s.receiver);
  s.write(s.epoch(.2, 9000), s.epoch(.2, -46), s.packet(0));
  s.write(s.epoch(.2, 121), s.packet(.2, -46), s.epoch(0));
  assert.ok(!s.flags.peer, 'reject timestamps older than 160 ms or over 5 ms ahead');
  s.write(s.epoch(0, 50), s.packet(.25));
  s.write(s.packet(.25), s.epoch(0, 50));
  assert.equal(s.flags.peer, true, 'newest wins even when older raw value is larger');
  s.write(s.epoch(.25, 120));
  s.tick(6);
  assert.equal(s.flags.peer, false);
  s.write(s.epoch(.2, -45)); s.write(s.epoch(.3, -45));
  assert.equal(s.flags.peer, true);
  assert.equal(s.contexts.length, 0);
});

check('unrecognized clocks fall back and a late valid epoch packet releases only the meter', s => {
  const filter = useCallAudio();
  try {
    voiceTrack('peer', s.track, false, s.receiver);
    for (let i = 0; i < 5; i++) {
      s.write({timestamp: 500000.25 + i * 40, audioLevel: 0}, {timestamp: NaN, audioLevel: .4});
    }
    assert.equal(s.flags.peer, true);
    assert.equal(s.counters.analysers, 1);
    const before = s.counters.reads;
    s.write(s.epoch(.2));
    assert.equal(s.counters.disconnected, 1);
    assert.equal(filter.context.state, 'running');
    s.tick(12);
    assert.equal(s.flags.peer, false);
    assert.equal(s.counters.reads, before);
    assert.equal(s.counters.analysers, 1);
  } finally { filter.release(); }
});

check('missing or invalid RTP levels use one stable fallback, even during silence', s => {
  voiceTrack('peer', s.track, false, s.receiver);
  s.write(s.packet(undefined));
  s.tick();
  assert.equal(s.flags.peer, true);
  s.setAudio(0);
  s.tick(6);
  assert.equal(s.flags.peer, false);
  for (let i = 0; i < 20; i++) {
    s.write(s.packet(.4));
    s.write();
    s.track.muted = true; s.tick(10);
    s.track.muted = false; s.tick(5);
  }
  assert.equal(s.flags.peer, false);
  assert.equal(s.counters.analysers, 1);
  assert.equal(s.contexts.length, 1);
});

check('empty startup falls back once, then releases the graph on first live levels', s => {
  voiceTrack('peer', s.track, false, s.receiver);
  s.tick(2);
  assert.equal(s.contexts.length, 0);
  s.tick(3);
  assert.equal(s.counters.analysers, 1);
  assert.equal(s.flags.peer, true);
  s.write(s.packet(.1));
  assert.equal(s.counters.closed, 1);
  s.write(); s.tick(50);
  assert.equal(s.counters.analysers, 1);
  assert.equal(s.flags.peer, false);
});

check('silent local mic and hidden page release meters while the filter keeps its audio graph', s => {
  voiceTrack('me', s.track, true);
  assert.equal(s.timers.size, 0);
  assert.equal(s.contexts.length, 0);
  const filter = useCallAudio();
  try {
    voiceTrack('me', s.track, false);
    s.tick(2);
    assert.equal(s.flags.me, true);
    s.hide(true);
    assert.equal(s.counters.disconnected, 1);
    assert.equal(s.flags.me, false);
    assert.equal(s.timers.size, 0);
    s.hide(false); s.tick(2);
    assert.equal(s.flags.me, true);
    voiceTrack('me', s.track, true);
    assert.equal(s.counters.disconnected, 2);
    assert.equal(s.timers.size, 0);
    assert.equal(filter.context.state, 'running');
    assert.equal(s.contexts.length, 1);
  } finally { filter.release(); }
});

check('receiver API errors, bad levels and unavailable microphone meters cannot block calls', s => {
  s.receiver.getSynchronizationSources = () => { throw Error('unsupported'); };
  voiceTrack('peer', s.track, false, s.receiver);
  s.tick(2);
  assert.equal(s.flags.peer, true);
  voiceTrack('me', { ...s.track, broken: true }, false);
  assert.equal(s.counters.closed, 0);
  const track = { ...s.track };
  voiceTrack('other', track, false, { track, getSynchronizationSources: () => [s.packet(NaN)] });
  s.tick(2);
  assert.equal(s.flags.other, true);
  assert.equal(s.counters.analysers, 2);
  track.readyState = 'ended'; s.tick();
  assert.equal(s.flags.other, false);
  s.track.readyState = 'ended'; s.tick();
  assert.equal(s.timers.size, 0);
});
