import test from 'node:test';
import assert from 'node:assert/strict';
import { captureAudioOnly, captureShare, setShareDescription, shareAudioRate, shareDescription } from '../web/share-audio.js';
import { groupMesh } from '../web/group-rtc.js';

const prefix = [
  'v=0', 'a=group:BUNDLE 0 1 2', 'm=audio 9 UDP/TLS/RTP/SAVPF 111',
  'a=mid:0', 'a=rtpmap:111 opus/48000/2', 'a=fmtp:111 minptime=10;useinbandfec=1',
  'm=video 9 UDP/TLS/RTP/SAVPF 96', 'a=mid:1', 'a=rtpmap:96 VP8/90000', '',
].join('\r\n');
const voicePrefix=prefix.replace('useinbandfec=1','useinbandfec=1;maxaveragebitrate=96000;maxplaybackrate=48000')
const sound = [
  'm=audio 9 UDP/TLS/RTP/SAVPF 105 106', 'a=mid:2', 'a=rtpmap:105 opus/48000/2',
  'a=fmtp:105 minptime=10;useinbandfec=1;stereo=0;usedtx=1;MAXAVERAGEBITRATE=96000',
  'a=rtpmap:106 telephone-event/8000', 'a=fmtp:106 0-15', 'a=sendrecv', '',
].join('\r\n');
const original = prefix + sound;
const expected = original.replace('stereo=0;usedtx=1;MAXAVERAGEBITRATE=96000',
  'stereo=1;sprop-stereo=1;maxaveragebitrate=256000;usedtx=0');

test('only screen Opus changes, with dynamic payload IDs, FEC and the microphone intact', () => {
  assert.equal(shareAudioRate, 256000);
  assert.equal(shareDescription(original), expected);
  assert.equal(shareDescription(expected), expected, 'restart duplicated codec options');
  assert.equal(shareDescription(original.replaceAll('\r', '')), expected.replaceAll('\r', ''));
  const bare = original.replace(/^a=fmtp:105 .*\r\n/m, '');
  assert.equal(shareDescription(bare), expected.replace('fmtp:105 minptime=10;useinbandfec=1;', 'fmtp:105 '));
  const bundled = original.replace('m=audio 9 UDP/TLS/RTP/SAVPF 105', 'm=audio 0 UDP/TLS/RTP/SAVPF 105')
    .replace('a=mid:2', 'a=mid:2\r\na=bundle-only');
  assert.match(shareDescription(bundled), /;stereo=1;/);
});

test('non-Opus, rejected, incomplete and unexpected layouts pass through unchanged', () => {
  for (const description of [
    '', prefix, prefix + sound.replace('opus/48000/2', 'ISAC/16000'),
    prefix + sound.replace('m=audio 9', 'm=audio 0'), original.replace('m=video', 'm=audio'),
    prefix + sound.replace('SAVPF 105 106', 'SAVPF 106'), original + 'm=application 9 UDP/DTLS/SCTP webrtc-datachannel\r\n',
  ]) assert.equal(shareDescription(description), description);
});

test('both roles use stereo where accepted or retry the original offer or answer once', async () => {
  for (const type of ['offer', 'answer']) {
    const generated = Object.freeze({type, sdp: original});
    const attempts = [];
    const pc = {
      signalingState: type === 'offer' ? 'stable' : 'have-remote-offer',
      async setLocalDescription(d) { attempts.push(d); if (d !== generated) throw Error('strict SDP'); },
    };
    await setShareDescription(pc, generated);
    assert.deepEqual(attempts, [{type, sdp: expected.replace(prefix,voicePrefix)}, generated]);
    assert.equal(attempts[1], generated);
    attempts.length = 0;
    pc.setLocalDescription = async d => { attempts.push(d); };
    await setShareDescription(pc, generated);
    assert.deepEqual(attempts, [{type, sdp: expected.replace(prefix,voicePrefix)}]);
    pc.setLocalDescription = async () => { pc.signalingState = 'closed'; throw Error('gone'); };
    await assert.rejects(setShareDescription(pc, generated), /gone/);
  }
});

function globals(t, values) {
  for (const [key, value] of Object.entries(values)) {
    const old = Object.getOwnPropertyDescriptor(globalThis, key);
    Object.defineProperty(globalThis, key, {value, configurable: true});
    t.after(() => old ? Object.defineProperty(globalThis, key, old) : delete globalThis[key]);
  }
}

test('sound-only drops the picture and refuses whole-system or ambiguous window audio', async t => {
  let input;
  const devices = {async getDisplayMedia(options) {
    assert.equal(options.systemAudio, 'exclude');
    assert.equal(options.windowAudio, 'window');
    return input;
  }};
  globals(t, {navigator: {mediaDevices: devices}, MediaStream: class {constructor(tracks) {this.tracks = tracks;}}});
  for (const [surface, origin, label, accept] of [
    ['browser', undefined, 'Tab audio', true], ['window', 'window', 'Player', true],
    ['window', undefined, 'Application audio', true], ['window', undefined, 'Player', false],
    ['browser', 'monitor', 'Tab audio', false], ['window', 'window', 'System audio', false],
    ['monitor', 'monitor', 'Audio', false], ['browser', undefined, '', false],
  ]) {
    const track = displaySurface => ({readyState: 'live', label, getSettings: () => ({displaySurface}),
      stop() {this.readyState = 'ended';}});
    const video = track(surface), audio = track(origin);
    input = {getAudioTracks: () => label ? [audio] : [], getVideoTracks: () => [video],
      getTracks: () => [video, ...input.getAudioTracks()]};
    if (accept) {
      assert.deepEqual((await captureAudioOnly()).tracks, [audio]);
      assert.equal(audio.readyState, 'live');
    } else {
      await assert.rejects(captureAudioOnly(), /Choose a browser tab/);
      if (label) assert.equal(audio.readyState, 'ended');
    }
    assert.equal(video.readyState, 'ended');
  }
});

test('one picker gesture, optional sound, music hint and safe cancellation', async t => {
  const captures = [];
  const music = {contentHint: ''};
  let sound = music;
  const devices = { async getDisplayMedia(options) {
    captures.push(options);
    if (sound instanceof Error) throw sound;
    return { getAudioTracks: () => sound ? [sound] : [] };
  }};
  globals(t, {navigator: {mediaDevices: devices}});
  const starting = captureShare(60);
  assert.equal(captures.length, 1);
  await starting;
  assert.equal(music.contentHint, 'music');
  assert.equal(captures[0].audio.channelCount.ideal, 2);
  assert.equal(captures[0].audio.sampleRate.ideal, 48000);
  assert.equal(captures[0].video.frameRate.max, 60);
  assert.equal(captures[0].selfBrowserSurface, 'exclude');
  sound = null;
  assert.deepEqual((await captureShare(30)).getAudioTracks(), []);
  assert.equal(captures[1].video.frameRate.max, 30);
  sound = {set contentHint(value) { throw Error('unsupported'); }};
  assert.equal((await captureShare(30)).getAudioTracks()[0], sound);
  sound = Error('cancelled');
  await assert.rejects(captureShare(30), /cancelled/);
  assert.equal(captures.length, 4);
});

test('hosted room keeps 60 ms speech independently and isolates a rejected sound track to one listener', async t => {
  const peers = [], events = [];
  let errors = 0;
  class Peer {
    constructor() { this.index = peers.push(this) - 1; }
    signalingState = 'stable';
    slots = [];
    addTransceiver(kind) {
      const fail = this.index === 0 && this.slots.length === 2;
      this.slots.push({
        receiver: {track: {kind}, jitterBufferTarget: null},
        sender: {
          track: null,
          async replaceTrack(track) {
            if (fail && track?.unsupported) throw Error('channel count');
            this.track = track;
          },
          getParameters() { return {encodings:[{}]}; },
          async setParameters(params) { this.encoding = params.encodings[0]; },
        },
      });
    }
    getTransceivers() { return this.slots; }
    async createOffer() { return {type:'offer', sdp:original}; }
    async setLocalDescription(d) { this.localDescription = d; this.signalingState = 'have-local-offer'; }
    async setRemoteDescription() { this.signalingState = 'stable'; }
    close() { this.signalingState = 'closed'; }
  }
  globals(t, { RTCPeerConnection: Peer, Audio: class { async play() {} pause() {} }, MediaStream: class {} });
  let audio = {readyState:'live', unsupported:true};
  const video = {kind:'video'}, mic = {kind:'audio'};
  const screen = {getAudioTracks: () => [audio], getVideoTracks: () => [video]};
  const room = {region:'Local', presenter:'a', participants:['a','b','c'], sessions:{a:'1',b:'2',c:'3'}};
  const mesh = groupMesh({
    me:'a', channel:true, relayOnly:true, iceServers:async () => [{urls:'turn:127.0.0.1'}],
    signal:(id, msg) => events.push({id, ...msg}), local:() => ({mic,screen,volume:1}),
    changed() {}, failed:assert.fail, soundUnavailable:() => errors++,
  });
  t.after(() => mesh.close());
  const settle = () => Promise.all([...mesh.peers.values()].map(p => p.work));
  const state = id => events.findLast(e => e.kind === 'state' && e.id === id);
  mesh.sync(room);
  await settle();
  const offers = events.filter(e => e.kind === 'offer');
  assert.equal(offers.length, 2);
  for (const offer of offers) {
    assert.match(offer.sdp, /a=fmtp:111 minptime=10;useinbandfec=1;maxaveragebitrate=96000;maxplaybackrate=48000;usedtx=1\r\na=ptime:60/);
    assert.ok(offer.sdp.endsWith(expected.slice(prefix.length)));
    mesh.receive(offer.id, {kind:'answer',src:offer.dst,dst:offer.src,sdp:expected});
  }
  await settle();
  for (const peer of peers) {
    assert.equal(peer.slots[0].sender.track, mic);
    assert.equal(peer.slots[1].sender.track, video);
    assert.deepEqual(peer.slots.map(s => s.sender.encoding.maxBitrate), [48000,2400000,256000]);
    assert.deepEqual(peer.slots.map(s => s.receiver.jitterBufferTarget), [0,0,null]);
  }
  assert.equal(state('b').sound, false);
  assert.equal(state('c').sound, true);
  assert.equal(peers[1].slots[2].sender.track, audio);
  mesh.media();
  await settle();
  assert.equal(errors, 1);
  audio = {readyState:'live'};
  mesh.media();
  await settle();
  assert.equal(state('b').sound, true);
  assert.ok(peers.every(pc => pc.slots[2].sender.track === audio));
  audio.readyState = 'ended';
  mesh.media();
  await settle();
  assert.ok(peers.every(pc => pc.slots[2].sender.track === null));
  assert.equal(state('b').sound, false);
  assert.equal(state('c').sound, false);
});
