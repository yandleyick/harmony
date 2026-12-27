// Offer and answer on both call paths without a network, device or real clock.
import test from 'node:test';
import assert from 'node:assert/strict';
import {setImmediate as settle} from 'node:timers/promises';
import {groupMesh} from '../web/group-rtc.js';
import {callRoutes, createCalls} from '../web/calls.js';

function fixture(t, profile) {
  const tx = [], probes = [];
  const video = {kind: 'video', readyState: 'live', stop() {}};
  const sound = {kind: 'audio', readyState: 'live', stop() {}};
  const screen = {getVideoTracks: () => [video], getAudioTracks: () => [sound], getTracks: () => [video, sound]};
  const codecs = [
    {mimeType: 'video/VP8', clockRate: 90000, payloadType: 96},
    {mimeType: 'video/H264', clockRate: 90000, payloadType: 117,
      sdpFmtpLine: 'level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=' + profile},
  ];
  class Peer {
    signalingState = 'stable';
    slots = [];
    getTransceivers() { return this.slots; }
    addTransceiver(kind) {
      const params = {encodings: [{}], codecs: kind === 'video' ? codecs : []};
      const sender = {
        track: null, params,
        async replaceTrack(next) { this.track = next; },
        getParameters() { return structuredClone(this.params); },
        async setParameters(updated) { this.params = updated; },
      };
      this.slots.push({sender, receiver: {track: {kind}}});
      tx.push(sender);
    }
    async createOffer() { return {type: 'offer', sdp: 'local'}; }
    async createAnswer() { return {type: 'answer', sdp: 'local'}; }
    async setLocalDescription(d) {
      this.signalingState = d.type === 'offer' ? 'have-local-offer' : 'stable';
      this.localDescription = d;
    }
    async setRemoteDescription(d) {
      if (d.type === 'offer') for (const kind of ['audio', 'video', 'audio']) this.addTransceiver(kind);
      this.signalingState = d.type === 'offer' ? 'have-remote-offer' : 'stable';
      this.remoteDescription = d;
    }
    close() { this.signalingState = 'closed'; }
  }
  const navigator = {
    mediaDevices: {
      async getUserMedia() { throw Error('No device'); },
      async getDisplayMedia() { return screen; },
    },
    mediaCapabilities: {async encodingInfo(q) {
      probes.push(q.video);
      return {supported: true, smooth: true, powerEfficient: true};
    }},
  };
  for (const [name, value] of Object.entries({
    navigator, window: {isSecureContext: true, RTCPeerConnection: Peer},
    RTCPeerConnection: Peer, Audio: class { async play() {} pause() {} }, MediaStream: class {},
    setTimeout() {}, clearTimeout() {},
  })) {
    const previous = Object.getOwnPropertyDescriptor(globalThis, name);
    Object.defineProperty(globalThis, name, {value, configurable: true});
    t.after(() => previous ? Object.defineProperty(globalThis, name, previous) : delete globalThis[name]);
  }
  return {tx, probes, screen, video, sound, codecs};
}

for (const offerer of [true, false]) {
  for (const [group, profile, eligible] of [
    [true, '64001f', true], [true, '42e01f', false],
    [false, '640033', true], [false, '64001f', false],
  ]) {
    test([group ? 'Channel' : 'DM', offerer ? 'offer' : 'answer', profile].join(' '), async t => {
      const {tx, probes, screen, video, sound, codecs} = fixture(t, profile);
      const signals = [];
      const screenRx = profile + (group ? '/30/2400000' : '/60/10000000');
      const signal = (_, data) => signals.push(data);
      if (group) {
        const me = offerer ? 'a' : 'z';
        const room = {region: 'Primary', participants: [me, 'p'], sessions: {[me]: 'us', p: 'peer'}, presenter: me};
        const mesh = groupMesh({
          me, channel: true, relayOnly: true, iceServers: async () => [{urls:'turn:127.0.0.1'}],
          signal, local: () => ({screen, volume: 1, muted: true}), changed() {}, failed: assert.fail,
        });
        t.after(() => mesh.close());
        mesh.sync(room);
        await mesh.peers.get('p').work;
        assert.equal(probes.length, 0);
        mesh.receive('p', {src: 'peer', dst: 'us', sdp: 'remote', kind: offerer ? 'answer' : 'offer'});
        await mesh.peers.get('p').work;
        assert.equal(probes.length, 0);
        mesh.receive('p', {src: 'peer', dst: 'us', kind: 'state', screenRx});
      } else {
        const call = createCalls({selfId: 'me', routes: callRoutes({}), send: signal, onChange() {}});
        t.after(() => call.destroy());
        const remote = {id: 'd'.repeat(32), src: 'e'.repeat(32)};
        if (offerer) {
          await call.start('p');
          remote.id = signals.find(s => s.kind === 'invite').id;
          await call.receive('p', {...remote, kind: 'accept'});
        } else {
          await call.receive('p', {...remote, kind: 'invite'});
          call.accept();
        }
        await call.receive('p', {...remote, kind: offerer ? 'answer' : 'offer', sdp: 'remote'});
        assert.equal(probes.length, 0);
        await call.receive('p', {...remote, kind: 'state', screenRx});
        await call.toggleShare();
      }
      await settle();
      assert.equal(signals.find(s => s.kind === (offerer ? 'offer' : 'answer')).sdp, 'local');
      assert.equal(tx.length, 3);
      assert.equal(tx[1].track, video);
      assert.equal(tx[2].track, sound);
      assert.deepEqual(tx.map(s => s.params.encodings[0].maxBitrate),
        group ? [32000, 2400000, 192000] : [64000, 10000000, 192000]);
      assert.equal(tx[1].params.encodings[0].maxFramerate, group ? 30 : 60);
      assert.equal(tx[1].params.degradationPreference, 'maintain-resolution');
      assert.deepEqual(tx.map(s => s.params.encodings[0].codec), [undefined, eligible ? codecs[1] : undefined, undefined]);
      assert.equal(probes.length, eligible ? 1 : 0);
      assert.equal(signals.some(s => s.kind === 'state' && s.screenTx === screenRx), eligible);
    });
  }
}
