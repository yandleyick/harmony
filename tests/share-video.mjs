import test from 'node:test';
import assert from 'node:assert/strict';
import {setImmediate as settle} from 'node:timers/promises';
import { preferShareCodec, checkShareCodec, shareVideo } from '../web/share-video.js';

const vp8 = {mimeType: 'video/VP8', payloadType: 96, clockRate: 90000};
const rtx = {mimeType: 'video/rtx', payloadType: 97, clockRate: 90000, sdpFmtpLine: 'apt=96'};
const h264 = (id, mode = 1) => ({
  mimeType: 'video/H264', payloadType: 118, clockRate: 90000,
  sdpFmtpLine: 'level-asymmetry-allowed=1;packetization-mode=' + mode + ';profile-level-id=' + id,
});
const key = '64001f/30/2400000';
const good = {supported: true, smooth: true, powerEfficient: true};

function capabilities(t, probe) {
  const old = Object.getOwnPropertyDescriptor(globalThis, 'navigator');
  Object.defineProperty(globalThis, 'navigator', {
    value: probe ? {mediaCapabilities: {encodingInfo: probe}} : {}, configurable: true,
  });
  t.after(() => old ? Object.defineProperty(globalThis, 'navigator', old) : delete globalThis.navigator);
}

function sender(codecs = [vp8, rtx, h264('42e01f'), h264('64001f')]) {
  return {
    track: {kind: 'video', readyState: 'live'},
    attempts: [],
    params: {
      transactionId: 'original', degradationPreference: 'maintain-resolution',
      encodings: [{active: true, maxFramerate: 30, maxBitrate: 2400000}],
      codecs, rtcp: {reducedSize: true}, headerExtensions: [],
    },
    getParameters() { return structuredClone(this.params); },
    async setParameters(next) { this.attempts.push(next); this.params = next; },
  };
}

test('use only the negotiated high-profile payload and leave every other parameter alone', async t => {
  const probes = [];
  capabilities(t, async query => { probes.push(query); return good; });
  for (const level of ['64001f', '640033']) {
    const tx = sender([vp8, rtx, h264('42e01f'), h264(level)]);
    const expected = tx.getParameters();
    expected.encodings[0].codec = h264(level);
    await preferShareCodec(tx, level + '/30/2400000');
    await preferShareCodec(tx, level + '/30/2400000');
    assert.deepEqual(tx.attempts, [expected]);
  }
  assert.equal(probes.length, 2);
  for (const query of probes) {
    assert.equal(query.type, 'webrtc');
    assert.deepEqual([query.video.width, query.video.height, query.video.framerate, query.video.bitrate],
      [1920, 1080, 30, 2400000]);
    assert.match(query.video.contentType, /^video\/H264;.*packetization-mode=1$/);
  }
  assert.equal(probes[0].video.contentType, 'video/H264;profile-level-id=64001f;packetization-mode=1');
  assert.equal(probes[1].video.contentType, 'video/H264;profile-level-id=640033;packetization-mode=1');
});

test('direct calls keep 60 fps and 10 Mbps and query the actual higher level', async t => {
  let query;
  capabilities(t, async q => { query = q; return good; });
  const tx = sender([vp8, rtx, h264('640029'), h264('64002a')]);
  tx.params.encodings[0] = {active: true, maxFramerate: 60, maxBitrate: 10000000};
  await preferShareCodec(tx, '64002a/60/10000000');
  assert.deepEqual(query.video, {
    contentType: 'video/H264;profile-level-id=64002a;packetization-mode=1',
    width: 1920, height: 1080, framerate: 60, bitrate: 10000000,
  });
  assert.deepEqual(tx.params.encodings[0], {
    active: true, maxFramerate: 60, maxBitrate: 10000000, codec: h264('64002a'),
  });
  const report = new Map([['codec', h264('64002a')], ['source', {framesPerSecond: 60}]]);
  const video = {mediaSourceId: 'source', codecId: 'codec', framesPerSecond: 30};
  await checkShareCodec(tx, report, video);
  await checkShareCodec(tx, report, video);
  assert.deepEqual(tx.params.encodings[0].codec, vp8);
  assert.equal(tx.params.encodings[0].maxFramerate, 60);
});

test('unsupported mobile profiles, inactive encodings, audio and explicit choices pass through', async t => {
  let requests = 0;
  capabilities(t, async () => { requests++; return good; });
  const cases = [
    sender([vp8, rtx, h264('42e01f')]), sender([vp8, h264('64001f', 0)]),
    sender([vp8, h264('f4001f')]), sender([h264('640033'), vp8]), sender([]),
  ];
  for (const attr of ['max-fs=3600', 'max-mbps=108000', 'max-fs=0', 'profile-level-id=640033']) {
    const limited = h264('64001f');
    limited.sdpFmtpLine += ';' + attr;
    cases.push(sender([vp8, limited]));
  }
  const symmetric = h264('64001f');
  symmetric.sdpFmtpLine = symmetric.sdpFmtpLine.replace('allowed=1', 'allowed=0');
  cases.push(sender([vp8, symmetric]));
  for (const change of [
    s => s.track = null, s => s.track.kind = 'audio', s => s.track.readyState = 'ended',
    s => s.params.encodings[0].maxFramerate = 60, s => s.params.encodings[0].active = false,
    s => s.params.encodings[0].codec = vp8, s => s.params.encodings.push({}),
  ]) {
    const tx = sender();
    change(tx);
    cases.push(tx);
  }
  for (const tx of cases) {
    await preferShareCodec(tx, key);
    assert.deepEqual(tx.attempts, []);
  }
  assert.equal(requests, 0);
});

test('no selection without affirmative support, smoothness and efficiency', async t => {
  for (const probe of [undefined, () => { throw Error('unavailable'); },
      async () => null, ...Object.keys(good).map(key => async () => ({...good, [key]: false}))]) {
    capabilities(t, probe);
    const tx = sender();
    await preferShareCodec(tx, key);
    assert.deepEqual(tx.attempts, []);
  }
});

test('late probes cannot change a replacement track or resurrect a retired payload', async t => {
  let tx;
  let change;
  capabilities(t, async () => { change(tx); return good; });
  for (change of [s => s.track = {...s.track}, s => s.track.readyState = 'ended',
      s => s.params.codecs = [vp8, h264('640033')], s => s.params.encodings[0].maxBitrate = 8000000,
      s => s.params.codecs = [vp8, rtx], s => s.params.encodings[0].codec = vp8]) {
    tx = sender();
    await preferShareCodec(tx, key);
    assert.deepEqual(tx.attempts, []);
  }
  tx = sender();
  change = s => { s.params.transactionId = 'new'; };
  await preferShareCodec(tx, key);
  assert.equal(tx.attempts[0].transactionId, 'new');
  tx = sender();
  tx.setParameters = async () => { throw Error('codec choice unsupported'); };
  await preferShareCodec(tx, key);
  assert.equal(tx.params.encodings[0].codec, undefined);
});

test('revert once after sustained motion loss, without punishing static slides or transient dips', async t => {
  capabilities(t, async () => good);
  const tx = sender();
  await preferShareCodec(tx, key);
  const source = {width: 1920, height: 1080, framesPerSecond: 30};
  const report = new Map([['high', h264('64001f')], ['source', source]]);
  const sample = (fps, input = 30) => {
    source.framesPerSecond = input;
    return checkShareCodec(tx, report, {
      codecId: 'high', mediaSourceId: 'source', framesPerSecond: fps, frameWidth: 1920, frameHeight: 1080,
    });
  };
  await sample(3, 3);
  await sample(5, 5);
  await sample(18);
  await sample(30);
  await sample(19);
  assert.equal(tx.attempts.length, 1);
  await sample(20);
  await sample(22);
  await preferShareCodec(tx, key);
  assert.equal(tx.attempts.length, 2);
  assert.deepEqual(tx.params.encodings[0].codec, vp8);
  assert.equal(tx.params.encodings[0].maxFramerate, 30);
  assert.equal(tx.params.degradationPreference, 'maintain-resolution');
});

test('a second peer with no compatible high profile stays independent of the first', async t => {
  capabilities(t, async () => good);
  const first = sender(), second = sender([vp8, rtx, h264('42e01f')]);
  await Promise.all([preferShareCodec(first, key), preferShareCodec(second, key)]);
  const report = new Map([['codec', h264('64001f')], ['source', {width: 1920, height: 1080}]]);
  const video = {mediaSourceId: 'source', codecId: 'codec', frameWidth: 1280, frameHeight: 720};
  for (let i = 0; i < 3; i++) await Promise.all([first, second].map(tx => checkShareCodec(tx, report, video)));
  assert.equal(first.attempts.length, 2);
  assert.deepEqual(first.params.encodings[0].codec, vp8);
  assert.equal(second.attempts.length, 0);
});

function pair(t, decoded, supported = true) {
  const timers = new Map();
  const tx = sender(), rx = sender(), updates = [];
  let reads = 0;
  const receiver = {
    getParameters: () => ({codecs: tx.params.codecs}),
    async getStats() {
      const result = decoded[reads++];
      return new Map([
        ['chosen', result === 'vp8' ? vp8 : h264('64001f')],
        ['incoming', {type: 'inbound-rtp', kind: 'video', codecId: 'chosen',
          framesDecoded: result === 'vp8' ? 150 : result}],
      ]);
    },
  };
  rx.track = null;
  capabilities(t, async () => good);
  navigator.mediaCapabilities.decodingInfo = async query => {
    updates.push(query.video);
    return {supported: true, smooth: supported, powerEfficient: false};
  };
  const before = {setTimeout, clearTimeout};
  globalThis.setTimeout = (fn, delay) => { timers.set(fn, delay); return fn; };
  globalThis.clearTimeout = fn => timers.delete(fn);
  const a = shareVideo({sender: tx}, () => b.receive(a.fields()));
  const b = shareVideo({sender: rx, receiver}, () => a.receive(b.fields()));
  t.after(() => { a.close(); b.close(); Object.assign(globalThis, before); });
  function find(delay) { return [...timers].find(([,ms]) => ms === delay)?.[0]; }
  return {
    a, b, tx, updates, find, timers, reads: () => reads,
    async run(delay) {
      const callback = find(delay);
      assert.ok(callback, 'expected a ' + delay + ' ms timer');
      timers.delete(callback);
      callback();
      await settle();
    },
  };
}

for (const senderFirst of [true, false]) {
  test((senderFirst ? 'sender' : 'viewer') + ' first, only advancing High frames finish the trial', async t => {
    const {a, b, tx, timers, updates, run, find, reads} = pair(t, ['vp8', 170, 177]);
    const track = tx.track;
    if (!senderFirst) tx.track = null;
    a.update(false);
    b.update(true);
    await settle();
    if (!senderFirst) {
      assert.equal(tx.attempts.length, 0);
      tx.track = track;
      a.update();
      await settle();
    }
    assert.deepEqual(updates, [{
      contentType: 'video/H264;profile-level-id=64001f;packetization-mode=1',
      width: 1920, height: 1080, framerate: 30, bitrate: 2400000,
    }]);
    assert.deepEqual(b.fields(), {screenRx: key});
    assert.deepEqual(a.fields(), {screenTx: key});
    const delayed = find(6000);
    assert.ok(delayed);
    await run(700);
    assert.equal(b.fields().screenAck, undefined);
    await run(700);
    assert.deepEqual(b.fields(), {screenRx: key, screenAck: key});
    assert.deepEqual(a.fields(), {});
    assert.equal(reads(), 3);
    assert.equal(timers.size, 0);
    delayed(); // Callback already queued before acknowledgement.
    assert.equal(tx.attempts.length, 1);
  });
}

test('a legacy viewer, wrong target or failed decode capability leaves VP8 untouched', async t => {
  const {a, b, tx, timers} = pair(t, [], false);
  a.update(false);
  for (const screenRx of [undefined, true, {}, '640033/30/2400000', '64001f/60/2400000',
    '64001f/30/8000000', '64001f/30/2400000 extra']) a.receive({screenRx});
  b.update(true);
  await settle();
  assert.deepEqual(b.fields(), {});
  assert.equal(tx.attempts.length, 0);
  assert.equal(timers.size, 0);
});

test('zero decoded frames, even with a stale or malformed ack, restore VP8 without normal stats', async t => {
  const {a, b, tx, timers, run, reads} = pair(t, [0, 0, 0, 0]);
  b.update(true);
  await settle();
  a.receive({screenRx: key, screenAck: true});
  a.receive({screenRx: key, screenAck: '640033/30/2400000'});
  for (let i = 0; i < 3; ++i) await run(700);
  assert.equal(reads(), 4);
  assert.equal(tx.attempts.length, 1);
  await run(6000);
  assert.equal(tx.attempts.length, 2);
  assert.deepEqual(tx.params.encodings[0].codec, vp8);
  a.receive({screenRx: key});
  b.receive({screenTx: key});
  assert.equal(timers.size, 0);
  assert.equal(reads(), 4);
});

test('replacing the source cancels a pending trial and a closed call ignores deferred timers', async t => {
  const {a, b, tx, timers, find} = pair(t, [70, 70]);
  b.update(true);
  await settle();
  const lateDeadline = find(6000), lateObservation = find(700);
  tx.track = {...tx.track};
  a.update();
  b.close();
  a.close();
  assert.equal(timers.size, 0);
  assert.deepEqual(tx.params.encodings[0].codec, vp8);
  lateDeadline();
  lateObservation();
  await settle();
  assert.equal(tx.attempts.length, 2);
  assert.equal(timers.size, 0);
});
