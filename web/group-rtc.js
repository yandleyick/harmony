import { voiceTrack, forgetSpeaker } from './speaking.js';
import { channelMicrophoneRate, microphoneRate, shareAudioRate, setShareDescription } from './share-audio.js';
import { shareVideo, checkShareCodec } from './share-video.js';
// A distinct, authenticated connection per pair. The lower user ID is
// always the offerer, including after ICE restarts. Rejoining creates a
// new session ID and invalidates all descriptions from the previous one.
const kinds = ['audio', 'video', 'audio']; // Voice, screen, optional screen sound

// The hosted community can carry sixty simultaneous microphone streams.
// Ask for 60 ms Opus packets on its microphone only. Longer packets reduce
// packet pressure at the relay. DTX also avoids sending continuous silence.
// Leave private calls, shared audio, and platform-specific formats alone.
function channelAudio(sdp) {
  const sections = sdp.split(/(?=^m=)/m);
  const index = sections.findIndex(s => s.startsWith('m=audio '));
  if (index < 0) return sdp;
  const mic = sections[index];
  const opus = /^a=rtpmap:(\d+) opus\/48000\/2\r?$/im.exec(mic)?.[1];
  if (!opus || !mic.endsWith('\r\n') || /^a=(?:max)?ptime:/m.test(mic)) return sdp;
  const lines = mic.split('\r\n');
  const fmt = lines.findIndex(line => line.startsWith('a=fmtp:' + opus + ' '));
  if (fmt < 0) return sdp;
  if (!/\busedtx=/i.test(lines[fmt])) lines[fmt] += ';usedtx=1';
  lines.splice(fmt + 1, 0, 'a=ptime:60');
  sections[index] = lines.join('\r\n');
  return sections.join('');
}

export function groupMesh({ me, channel, relayOnly, iceServers, signal, local, changed, failed, fallbackMic, soundUnavailable }) {
  const peers = new Map();
  let room, closed = false;
  const current = p => !closed && peers.get(p.id) === p;
  const serverMuted = id => channel && room.serverMuted?.includes(id);

  function closePeer(p) {
    peers.delete(p.id);
    forgetSpeaker(p.id);
    p.codec?.close();
    clearTimeout(p.recover);
    p.pc?.close();
    for (const audio of [p.voice, p.sound]) {
      if (!audio) continue;
      audio.pause();
      audio.srcObject = null;
    }
  }

  function queue(p, task) {
    p.work = p.work.then(() => {
      if (current(p)) return task();
    }).catch(() => {
      if (!current(p)) return;
      p.status = 'Disconnected';
      changed();
      recover(p, 2500);
    });
    return p.work;
  }

  function send(p, kind, data = {}) {
    if (!current(p)) return;
    if (channel && relayOnly && data.sdp) data.sdp = channelAudio(data.sdp);
    signal(p.id, { kind, ...data, src: room.sessions[me], dst: p.session });
  }

  function flags(p) {
    const { muted, deafened, screen } = local();
    const track = screen?.getAudioTracks()[0];
    const sound = !serverMuted(me) && room.presenter === me && track?.readyState === 'live' && track !== p.rejectedSound;
    send(p, 'state', { muted, deafened, sound, ...p.codec?.fields() });
  }

  function play(p, element) {
    element.play().catch(error => {
      if (!current(p) || error.name !== 'NotAllowedError') return;
      p.blocked = true;
      changed();
    });
  }

  function playback(p) {
    if (!p.slots) return;
    const { deafened, volume } = local();
    // The encrypted peer state can describe a personal mute, but it cannot
    // override a restriction in the server's authenticated channel snapshot.
    const silenced = serverMuted(p.id);
    const presenting = !silenced && room.presenter === p.id;
    p.voice.muted = deafened || p.muted || !!silenced;
    const receiver = p.slots[0].receiver;
    receiver.track.enabled = !silenced;
    voiceTrack(p.id, receiver.track, p.voice.muted || p.deafened, receiver);
    // A mute or share flag from the peer alone cannot grant the screen.
    const video = presenting && !room.audioOnly;
    p.slots[1].receiver.track.enabled = video;
    p.codec.update(video);
    p.slots[2].receiver.track.enabled = presenting && p.hasSound;
    p.sound.muted = deafened || !presenting || !p.hasSound;
    p.sound.volume = volume;
    if (presenting && p.hasSound && !p.sound.srcObject) {
      p.sound.srcObject = new MediaStream([p.slots[2].receiver.track]);
      play(p, p.sound);
    } else if ((!presenting || !p.hasSound) && p.sound.srcObject) {
      p.sound.pause();
      p.sound.srcObject = null;
    }
  }

  function tracks() {
    if (serverMuted(me)) return [null, null, null];
    const { mic, screen } = local();
    const share = room.presenter === me ? screen : null;
    const sound = share?.getAudioTracks()[0];
    return [mic || null, room.audioOnly ? null : share?.getVideoTracks()[0] || null,
      sound?.readyState === 'live' ? sound : null];
  }

  async function replace(p) {
    await Promise.all(tracks().map(async (track, i) => {
      const sender = p.slots[i].sender;
      if (i === 2) {
        if (track && track === p.rejectedSound) return;
        p.rejectedSound = null;
      }
      if (sender.track === track) return;
      try {
        await sender.replaceTrack(track);
        if (i === 1) p.codec.update();
      } catch (error) {
        if (!current(p) || track !== tracks()[i]) return;
        if (i === 0 && track && fallbackMic?.(track)) return;
        if (i === 2 && track) {
          // A listener may reject a new source's channel count. Keep their
          // mic and video connected. Other listeners still use this track.
          p.rejectedSound = track;
          flags(p);
          soundUnavailable?.();
          return;
        }
        throw error;
      }
    }));
  }

  function media() {
    for (const p of peers.values()) {
      playback(p);
      if (p.slots) queue(p, () => replace(p));
      flags(p);
    }
  }

  async function bind(p) {
    const slots = p.pc.getTransceivers();
    if (slots.length !== kinds.length || slots.some((t, i) => t.receiver.track.kind !== kinds[i])) {
      throw Error('Unexpected media layout');
    }
    p.slots = slots;
    p.codec = shareVideo(slots[1], () => flags(p));
    for (const slot of slots) {
      slot.direction = 'sendrecv';
      if (slot === slots[2]) continue; // Allow adaptive buffering for music.
      try {
        const r = slot.receiver;
        if ('jitterBufferTarget' in r) r.jitterBufferTarget = 0;
        else if ('playoutDelayHint' in r) r.playoutDelayHint = 0;
      } catch { /* The browser manages playout. */ }
    }
    p.video = new MediaStream([slots[1].receiver.track]);
    p.voice = new Audio();
    p.sound = new Audio();
    p.voice.srcObject = new MediaStream([slots[0].receiver.track]);
    playback(p);
    play(p, p.voice);
    changed();
    await replace(p);
  }

  async function tune(p) {
    const rates = channel && relayOnly ? [channelMicrophoneRate, 2400000, shareAudioRate] :
      [microphoneRate, 8000000, shareAudioRate];
    await Promise.all(p.slots.map(async ({ sender }, i) => {
      try {
        const options = sender.getParameters();
        const encoding = options.encodings?.[0];
        if (!encoding) return;
        encoding.maxBitrate = rates[i];
        if (i === 0) encoding.priority = 'high';
        if (i === 1) {
          encoding.maxFramerate = 30;
          options.degradationPreference = 'maintain-resolution';
        }
        await sender.setParameters(options);
        if (i === 1) p.codec.update();
      } catch { /* Keep the platform's adaptive rate control. */ }
    }));
  }

  function recover(p, delay) {
    if (!current(p) || p.recover || p.status === 'Connected') return;
    if (p.attempts >= 3) {
      p.status = 'Disconnected';
      changed();
      return;
    }
    p.recover = setTimeout(() => {
      p.recover = null;
      if (!current(p) || p.status === 'Connected') return;
      p.attempts++;
      p.status = 'Reconnecting';
      changed();
      if (p.offerer) queue(p, () => offer(p));
      else send(p, 'restart');
      recover(p, 8500);
    }, delay);
  }

  function connectionChanged(p) {
    if (!current(p)) return;
    const status = p.pc.connectionState;
    if (status === 'connected') {
      clearTimeout(p.recover);
      p.recover = null;
      p.attempts = 0;
      p.status = 'Connected';
      flags(p);
      sample(p);
    } else if (status === 'disconnected' || status === 'failed') {
      p.status = 'Reconnecting';
      p.rtt = null;
      recover(p, status === 'failed' ? 100 : 2500);
    }
    changed();
  }

  async function configure(p) {
    const list = await iceServers(room.region);
    if (!current(p)) return;
    if ((relayOnly || room.region !== 'Direct') && !list.some(s => [s.urls].flat().some(url => /^turns?:/i.test(url)))) {
      failed('The ' + room.region + ' relay is unavailable.');
      return;
    }
    const config = { iceServers: list, iceTransportPolicy: relayOnly ? 'relay' : 'all', bundlePolicy: 'max-bundle' };
    if (p.pc) {
      p.pc.setConfiguration(config);
      return p.pc;
    }
    const pc = p.pc = new RTCPeerConnection(config);
    pc.onicecandidate = ({ candidate }) => {
      if (candidate) send(p, 'ice', { candidate: candidate.toJSON() });
    };
    pc.onconnectionstatechange = () => connectionChanged(p);
    return pc;
  }

  async function offer(p) {
    if (Date.now() - p.lastOffer < 3000) return;
    p.lastOffer = Date.now();
    if (p.pc?.signalingState === 'have-local-offer') {
      // The other session might have received its roster after the SDP.
      send(p, 'offer', { sdp: p.pc.localDescription.sdp });
      return;
    }
    const pc = await configure(p);
    if (!pc || !current(p) || pc.signalingState !== 'stable') return;
    const restart = !!p.slots;
    if (!restart) {
      kinds.forEach(kind => pc.addTransceiver(kind, { direction: 'sendrecv' }));
      await bind(p);
    }
    await setShareDescription(pc, await pc.createOffer({ iceRestart: restart }));
    send(p, 'offer', { sdp: pc.localDescription.sdp });
  }

  async function addCandidate(p, candidate) {
    if (!p.pc?.remoteDescription) {
      if (p.pending.length < 96) p.pending.push(candidate);
      return;
    }
    try { await p.pc.addIceCandidate(candidate); }
    catch { /* A previous ICE generation can still have candidates in flight. */ }
  }

  async function describe(p, message) {
    const pc = p.offerer ? p.pc : await configure(p);
    if (!pc || !current(p) || pc.signalingState !== (p.offerer ? 'have-local-offer' : 'stable')) return;
    await pc.setRemoteDescription({ type: message.kind, sdp: message.sdp });
    if (!current(p)) return;
    if (!p.slots) await bind(p);
    if (!p.offerer) {
      await setShareDescription(pc, await pc.createAnswer());
      send(p, 'answer', { sdp: pc.localDescription.sdp });
    }
    for (const candidate of p.pending.splice(0)) await addCandidate(p, candidate);
    if (current(p)) await tune(p);
  }

  function receive(from, body) {
    const p = peers.get(from);
    if (!p || !current(p) || body?.src !== p.session || body.dst !== room.sessions[me]) return;
    if (body.kind === 'state') {
      p.muted = body.muted !== false;
      p.deafened = body.deafened === true;
      p.hasSound = body.sound === true;
      playback(p);
      p.codec?.receive(body);
      changed();
    } else if (body.kind === 'ice' && typeof body.candidate?.candidate === 'string') {
      queue(p, () => addCandidate(p, body.candidate));
    } else if (body.kind === (p.offerer ? 'answer' : 'offer') &&
        typeof body.sdp === 'string' && body.sdp.length < 120000) {
      queue(p, () => describe(p, body));
    } else if (body.kind === 'restart' && p.offerer) {
      queue(p, () => offer(p));
    }
  }

  function sync(next) {
    if (closed) return;
    room = next;
    for (const p of peers.values()) {
      if (!room.participants.includes(p.id) || room.sessions[p.id] !== p.session ||
          room.unavailable?.includes(p.id)) closePeer(p);
    }
    for (const id of room.participants) {
      if (id === me || peers.has(id) || room.unavailable?.includes(id)) continue;
      const p = {
        id, session: room.sessions[id], offerer: me < id, muted: true, deafened: false, hasSound: false,
        status: 'Connecting', work: Promise.resolve(), pending: [], lastOffer: 0, attempts: 0,
      };
      peers.set(id, p);
      if (p.offerer) queue(p, () => offer(p));
      recover(p, 11000);
    }
    media();
  }

  async function sample(p) {
    if (globalThis.document?.hidden || !p.pc || p.sampling || p.status !== 'Connected') return;
    p.sampling = true;
    try {
      const report = await p.pc.getStats();
      if (!current(p) || globalThis.document?.hidden) return;
      const rows = [...report.values()];
      const pair = report.get(rows.find(r => r.type === 'transport')?.selectedCandidatePairId)
        || rows.find(r => r.type === 'candidate-pair' && r.state === 'succeeded' && r.nominated);
      const local = report.get(pair?.localCandidateId);
      const remote = report.get(pair?.remoteCandidateId);
      const { relay, rtt, height, fps } = p;
      p.relay = local?.candidateType === 'relay' || remote?.candidateType === 'relay';
      p.rtt = Number.isFinite(pair?.currentRoundTripTime) ? Math.round(pair.currentRoundTripTime * 1000) : null;
      const flow = room.presenter === me ? 'outbound-rtp' : 'inbound-rtp';
      const video = rows.find(r => r.kind === 'video' && r.type === flow);
      if (flow === 'outbound-rtp') void checkShareCodec(p.slots?.[1].sender, report, video);
      p.height = video?.frameHeight;
      p.fps = video?.framesPerSecond;
      // Media checks run on every sample. Only redraw tiles when their values change.
      if (p.relay !== relay || p.rtt !== rtt || p.height !== height || p.fps !== fps) changed();
    } catch { /* Stats are optional. */ }
    finally { p.sampling = false; }
  }

  return {
    peers, sync, media, receive,
    updatePlayback() { for (const p of peers.values()) playback(p); },
    sample() { for (const p of peers.values()) sample(p); },
    resumeAudio() {
      for (const p of peers.values()) {
        p.blocked = false;
        if (p.voice?.srcObject) play(p, p.voice);
        if (p.sound?.srcObject) play(p, p.sound);
      }
    },
    close() {
      closed = true;
      for (const p of peers.values()) closePeer(p);
    },
  };
}
