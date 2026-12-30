// Run with node --test tests/call-visibility.mjs. No devices, network or real timers.
import test from 'node:test';
import assert from 'node:assert/strict';
import { setImmediate as settle } from 'node:timers/promises';

function sandbox(t) {
  const timers = new Set(), nodes = new Map(), peers = [], signals = [], commands = [];
  const track = { enabled: true, stop() { this.stopped = true; } };
  const document = new EventTarget();
  const $ = query => {
    if (!nodes.has(query)) nodes.set(query, Object.assign(new EventTarget(), {
      querySelector: $, querySelectorAll: () => [], replaceChildren() {}, setAttribute() {},
      classList: { add() {}, remove() {}, toggle() {} }, async play() {},
    }));
    return nodes.get(query);
  };
  Object.assign(document, { hidden: false, querySelector: $, body: $('body') });
  class Peer {
    constructor() { peers.push(this); }
    slots = [];
    signalingState = 'stable';
    connectionState = 'connected';
    samples = 0;
    addTransceiver(kind) {
      this.slots.push({ receiver: { track: { kind } }, sender: { async replaceTrack(t) { this.track = t; } } });
    }
    getTransceivers() { return this.slots; }
    async createOffer() { return { sdp: 'local test' }; }
    async setLocalDescription(desc) { this.localDescription = desc; }
    async getStats() {
      this.samples++;
      return new Map([['pair', { type: 'candidate-pair', state: 'succeeded',
        nominated: true, currentRoundTripTime: this.samples / 1000 }]]);
    }
    close() { this.closed = true; }
  }
  const devices = { async getUserMedia() { return { getAudioTracks: () => [track] }; } };
  for (const [name, value] of Object.entries({
    document, window: { isSecureContext: true, RTCPeerConnection: Peer }, navigator: { mediaDevices: devices },
    RTCPeerConnection: Peer, MediaStream: class {}, Audio: class { async play() {} pause() {} },
    setInterval(f) { timers.add(f); return f; }, clearInterval(f) { timers.delete(f); },
    setTimeout() {}, clearTimeout() {},
  })) {
    const before = Object.getOwnPropertyDescriptor(globalThis, name);
    Object.defineProperty(globalThis, name, { value, configurable: true });
    t.after(() => before ? Object.defineProperty(globalThis, name, before) : delete globalThis[name]);
  }
  const users = { me: { id: 'me', name: 'Me' }, peer: { id: 'peer', name: 'Peer' },
    g: { id: 'g', name: 'Group', group: true, activeMembers: ['me', 'peer'] } };
  const options = {
    config: { me: users.me, relays: [], relayOnly: false }, region: () => 'Direct',
    connected: () => true, busy: () => false, user: id => users[id], select() {},
    send: (_, body) => signals.push(body), signal: (_, id, call, body) => signals.push(body),
    command: (_, action) => commands.push(action),
  };
  return {
    $, options, users, timers, peers, signals, commands, track,
    tick() { for (const f of timers) f(); },
    hide(hidden) { document.hidden = hidden; document.dispatchEvent(new Event('visibilitychange')); },
  };
}

test('DM call keeps audio and signaling active while the clock and statistics sleep', async t => {
  const { $, options, hide, timers, tick, peers, signals, track } = sandbox(t);
  const { mountCalls } = await import('../web/stage.js');
  const call = mountCalls(options);
  try {
    await call.start('peer');
    const id = signals[0].id, src = 'a'.repeat(32);
    await call.receive('peer', { kind: 'accept', id, src });
    const [pc] = peers;
    pc.onconnectionstatechange();
    await settle();
    assert.equal($('#route small').textContent, '1 ms RTT');
    tick(); tick(); // Hide with the second stats promise still pending.
    hide(true);
    await settle();
    assert.equal(timers.size, 0);
    call.sample();
    call.receive('peer', { kind: 'state', id, src, deafened: true });
    call.toggleMic();
    assert.equal(track.enabled, false);
    assert.equal(signals.at(-1).muted, true);
    assert.equal(pc.samples, 2);
    assert.equal($('#route small').textContent, '1 ms RTT');
    hide(false);
    await settle();
    assert.equal(timers.size, 1);
    assert.match($('#duration').textContent, /Deafened/);
    assert.equal($('#route small').textContent, '3 ms RTT');
    hide(true);
    call.hangup();
    assert.ok(pc.closed && track.stopped);
    assert.equal(timers.size, 0);
  } finally { call.destroy(); }
});

test('hidden group calls enforce share and membership rules but skip participant stats', async t => {
  const { $, options, hide, timers, tick, peers, users, signals, commands, track } = sandbox(t);
  const { mountGroupCalls } = await import('../web/group-calls.js');
  const call = mountGroupCalls(options);
  const room = { group: 'g', region: 'Direct', call: 'a'.repeat(32), participants: ['me', 'peer'],
    sessions: { me: '1'.repeat(32), peer: '2'.repeat(32) }, self: true, startedAt: Date.now() };
  try {
    await call.start('g');
    call.event(room);
    await settle();
    const [pc] = peers;
    pc.onconnectionstatechange();
    await settle();
    assert.match($('#gc-members').innerHTML, /1 ms RTT/);
    tick(); tick(); hide(true);
    await settle();
    const count = signals.length;
    call.event({ ...room, presenter: 'peer' });
    assert.ok(signals.length > count);
    assert.equal(pc.slots[1].receiver.track.enabled, true);
    tick(); tick();
    assert.equal(pc.samples, 2);
    assert.match($('#gc-members').innerHTML, /1 ms RTT/);
    assert.equal($('#picture').srcObject, null);
    hide(false);
    await settle();
    assert.match($('#gc-members').innerHTML, /3 ms RTT/);
    const stream = $('#picture').srcObject;
    assert.ok(stream);
    $('#shrink').onclick();
    assert.equal($('#picture').srcObject, null);
    assert.equal(pc.slots[1].receiver.track.enabled, true);
    $('#shrink').onclick();
    assert.equal($('#picture').srcObject, stream);
    assert.equal($('#share').disabled, true);
    hide(true);
    assert.equal($('#picture').srcObject, null);
    call.event(room);
    assert.equal(pc.slots[1].receiver.track.enabled, false);
    users.peer.changed = true;
    tick();
    assert.ok(pc.closed && track.stopped);
    assert.equal(commands.at(-1), 'leave');
    assert.equal(timers.size, 0);
  } finally { call.destroy(); }
});

test('channel policy overrides peer flags and closes only blocked connections while hidden', async t => {
  const { hide, peers } = sandbox(t);
  const { groupMesh } = await import('../web/group-rtc.js');
  const mic = {kind:'audio'}, video = {kind:'video'}, sound = {kind:'audio', readyState:'live'};
  const screen = {getAudioTracks: () => [sound], getVideoTracks: () => [video]};
  const room = {region:'Direct', participants:['me','peer','third'], sessions:{me:'a',peer:'b',third:'c'}};
  const mesh = groupMesh({
    me:'me', channel:true, relayOnly:false, iceServers:async () => [], signal() {},
    local:() => ({mic,screen,volume:.75,muted:false,deafened:false}), changed() {}, failed:assert.fail,
  });
  const announce = () => mesh.receive('peer', {kind:'state',src:'b',dst:'a',muted:false,sound:true});
  const senders = pc => pc.slots.map(slot => slot.sender.track);
  const receiving = pc => pc.slots.map(slot => slot.receiver.track.enabled);
  try {
    mesh.sync({...room, presenter:'peer'});
    await settle();
    const [one,two] = peers, peer = mesh.peers.get('peer');
    announce();
    assert.deepEqual(receiving(one), [true,true,true]);
    assert.equal(peer.sound.volume, .75);
    hide(true);
    mesh.sync({...room, presenter:'peer', audioOnly:true});
    announce();
    assert.deepEqual(receiving(one), [true,false,true]);
    mesh.sync({...room, serverMuted:['peer']});
    announce();
    assert.deepEqual(receiving(one), [false,false,false]);
    assert.ok(peer.voice.muted && peer.sound.muted && !peer.sound.srcObject);
    mesh.sync({...room, presenter:'me', audioOnly:true});
    await settle();
    assert.deepEqual(senders(one), [mic,null,sound]);
    assert.deepEqual(receiving(one), [true,false,false]);
    mesh.sync({...room, serverMuted:['me']});
    await settle();
    assert.deepEqual(senders(one), [null,null,null]);
    mesh.sync({...room, unavailable:['peer']});
    announce();
    await settle();
    assert.ok(one.closed && !two.closed && !peer.voice.srcObject && !peer.sound.srcObject);
    assert.deepEqual([...mesh.peers.keys()], ['third']);
    assert.deepEqual(senders(two), [mic,null,null]);
  } finally { mesh.close(); }
});

test('collapsing or hiding the DM preview leaves screen video and sound sending', async t => {
  const { $, options, hide, peers, signals } = sandbox(t);
  const video = { readyState: 'live', stop() { this.readyState = 'ended'; } };
  const sound = { ...video };
  const stream = { getVideoTracks: () => [video], getAudioTracks: () => [sound],
    getTracks: () => [video, sound] };
  navigator.mediaDevices.getDisplayMedia = async () => stream;
  const { mountCalls } = await import('../web/stage.js');
  const call = mountCalls(options);
  try {
    await call.start('peer');
    await call.receive('peer', { kind: 'accept', id: signals[0].id, src: 'a'.repeat(32) });
    const [pc] = peers;
    pc.onconnectionstatechange();
    await settle();
    await call.toggleShare();
    await settle();
    const playing = () => {
      assert.equal(pc.slots[1].sender.track, video);
      assert.equal(pc.slots[2].sender.track, sound);
      assert.equal(video.readyState, 'live');
      assert.equal(sound.readyState, 'live');
    };
    assert.equal($('#picture').srcObject, stream);
    $('#shrink').onclick();
    assert.equal($('#picture').srcObject, null);
    playing();
    hide(true); hide(false);
    assert.equal($('#picture').srcObject, null);
    $('#shrink').onclick();
    assert.equal($('#picture').srcObject, stream);
    hide(true);
    assert.equal($('#picture').srcObject, null);
    playing();
    hide(false);
    await settle();
    assert.equal($('#picture').srcObject, stream);
    playing();
    call.hangup();
    assert.equal(video.readyState, 'ended');
    assert.equal(sound.readyState, 'ended');
  } finally { call.destroy(); }
});
