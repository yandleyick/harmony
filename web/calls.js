import { manageMicrophone } from './noise.js';
import { captureShare, captureAudioOnly, microphoneRate, shareAudioRate, setShareDescription } from './share-audio.js';
import { shareVideo, checkShareCodec } from './share-video.js';
import { voiceTrack, forgetSpeaker } from './speaking.js';
// One active call per tab. A tab ID keeps the first answer in control even
// when signaling is delivered to several devices signed in to the same user.
const token = () => Array.from(crypto.getRandomValues(new Uint8Array(16)),
  b => b.toString(16).padStart(2, '0')).join('');
const validId = id => typeof id === 'string' && /^[a-f0-9]{32}$/.test(id);
const stop = stream => stream?.getTracks().forEach(track => track.stop());
const kinds = ['audio', 'video', 'audio']; // Voice, screen, optional screen sound
const hasTurn = list => Array.isArray(list) &&
  list.some(s => [s.urls].flat().some(url => /^turns?:/i.test(url)));

function relayRows(config) {
  // An explicit empty list means that no relay is currently available.
  // Only older servers omit the list entirely.
  const rows = Array.isArray(config.relays) ? config.relays : [
    { name: 'Primary', iceServers: config.iceServers },
    { name: 'Secondary', iceServers: config.secondaryIceServers },
  ];
  return rows.filter(r => typeof r?.name === 'string' && r.name && hasTurn(r.iceServers));
}

export const relayNames = config => relayRows(config).map(r => r.name);

// A call keeps its chosen route and last credentials if a later health check
// removes it from the picker. A new call always consults the live directory.
export function callRoutes(config, refresh) {
  let ice = config, published = config.relays, refreshed = Date.now(), pending;
  function names() {
    const list = relayNames(config);
    return list.length || config.relayOnly ? list : ['Direct'];
  }
  function select(name) {
    const list = names();
    return list.includes(name) ? name : list[0];
  }
  function incoming(name) {
    const list = names();
    if (name === undefined || (name === 'Primary' && list[0] === 'Direct')) return list[0];
    return list.includes(name) ? name : undefined;
  }
  function capture(name) {
    const resolve = data => name === 'Direct' && !data.relayOnly
      ? (data.iceServers || []).filter(s => [s.urls].flat().every(u => /^stuns?:/i.test(u)))
      : relayRows(data).find(r => r.name === name)?.iceServers;
    let saved = resolve(config);
    return async () => {
      if (published !== config.relays) {
        published = config.relays;
        ice = config;
        refreshed = Date.now();
      }
      if (Date.now() - refreshed > 3600000) {
        const previous = published;
        pending ||= refresh().then(data => {
          if (previous === config.relays) { ice = data; refreshed = Date.now(); }
        }).catch(() => {}).finally(() => { pending = null; });
        await pending;
      }
      saved = resolve(ice) || saved;
      return saved || [];
    };
  }
  return { select, incoming, capture };
}

const idle = {
  phase: 'idle', peerId: '', region: '', muted: false, deafened: false, sharing: false,
  remoteMuted: false, remoteDeafened: false, sharingAudio: false, remoteSharingAudio: false,
  localScreen: null, remoteScreen: null, startedAt: 0, rtt: null, relay: null,
  picking: false, micPending: false, width: null, height: null, fps: null,
};

export function createCalls({ selfId, routes, relayOnly = false, send, onChange, onNotice }) {
  const tab = token();
  let call = null, closed = false, shareVolume = 1;
  const notify = text => onNotice?.(text);
  const publish = () => onChange({ ...(call?.state || idle), shareVolume });

  function begin(peerId, id, region, caller, otherTab = null) {
    call = {
      peerId, id, caller, otherTab, ice: routes.capture(region),
      state: { ...idle, peerId, region, phase: caller ? 'outgoing' : 'incoming', remoteMuted: true },
      ops: Promise.resolve(), candidates: [], pick: 0, lastRestart: 0,
    };
    return call;
  }

  function signal(c, kind, data = {}, dst = c.otherTab) {
    const failed = () => {
      if (c === call) end(c, 'Call signaling unavailable.', false);
    };
    try {
      const result = send(c.peerId, { kind, id: c.id, src: tab, ...(dst ? { dst } : {}), ...data });
      if (result === false) failed();
      else if (result?.then) result.then(ok => { if (ok === false) failed(); }, failed);
    } catch { failed(); }
  }

  function end(c, message, tellPeer = true) {
    if (!c || call !== c) return;
    call = null;
    clearTimeout(c.deadline);
    clearTimeout(c.busy);
    clearTimeout(c.recover);
    if (tellPeer && (c.invited || !c.caller)) {
      signal(c, c.state.phase === 'incoming' ? 'reject' : 'hangup', {}, c.caller ? null : c.otherTab);
    }
    c.codec?.close();
    c.pc?.close();
    forgetSpeaker(selfId);
    forgetSpeaker(c.peerId);
    c.input?.stop();
    stop(c.state.localScreen);
    for (const audio of [c.voice, c.sound]) {
      if (audio) {
        audio.pause();
        audio.srcObject = null;
      }
    }
    c.cancelRetry?.();
    publish();
    if (message) notify(message);
  }

  function deadline(c, seconds, message, tellPeer = true) {
    clearTimeout(c.deadline);
    c.deadline = setTimeout(() => end(c, message, tellPeer), seconds * 1000);
  }

  // Serialize descriptions, trickled candidates and sender changes. A late
  // permission response or network event must never attach to a newer call.
  function enqueue(c, job) {
    c.ops = c.ops.then(() => {
      if (c === call) return job();
    }).catch(() => end(c, 'Could not establish the media connection.'));
    return c.ops;
  }

  function play(c, audio) {
    audio.play().catch(error => {
      if (call !== c || c.cancelRetry || error.name !== 'NotAllowedError') return;
      const retry = () => {
        c.cancelRetry();
        play(c, c.voice);
        play(c, c.sound);
      };
      c.cancelRetry = () => {
        document.removeEventListener('click', retry);
        document.removeEventListener('keydown', retry);
        c.cancelRetry = null;
      };
      document.addEventListener('click', retry);
      document.addEventListener('keydown', retry);
      notify('Click or tap anywhere to hear the call.');
    });
  }

  function updatePlayback(c) {
    if (!c.voice) return;
    c.voice.muted = c.state.deafened || c.state.remoteMuted;
    const receiver = c.slots?.[0].receiver;
    voiceTrack(c.peerId, receiver?.track, c.voice.muted || c.state.remoteDeafened, receiver);
    c.sound.muted = c.state.deafened || !c.state.remoteSharingAudio;
    c.sound.volume = shareVolume;
  }

  function remoteState(c, data) {
    const s = c.state;
    s.remoteMuted = data.muted !== false;
    s.remoteDeafened = data.deafened === true;
    c.remoteSharing = data.sharing === true;
    c.codec?.update(c.remoteSharing);
    c.codec?.receive(data);
    s.remoteSharingAudio = (c.remoteSharing || data.audioOnly === true) && data.sharingAudio === true;
    s.remoteAudioOnly = !c.remoteSharing && s.remoteSharingAudio;
    s.remoteScreen = c.remoteSharing ? c.remoteVideo || null : null;
    resetSize(c);
    updatePlayback(c);
    publish();
  }

  function resetSize(c) {
    const s = c.state;
    const shown = s.remoteScreen || s.localScreen;
    if (shown === c.shown) return;
    c.shown = shown;
    s.width = s.height = s.fps = null;
  }

  function sendState(c) {
    const { muted, deafened, sharing, sharingAudio } = c.state;
    signal(c, 'state', { muted, deafened, sharing, sharingAudio, audioOnly: sharingAudio && !sharing, ...c.codec?.fields() });
  }

  function mediaTracks(c) {
    const stream = c.state.localScreen;
    const sound = stream?.getAudioTracks()[0];
    return [c.mic || null, stream?.getVideoTracks()[0] || null,
      sound?.readyState === 'live' ? sound : null];
  }

  async function replaceTracks(c) {
    if (!c.slots) return;
    await Promise.all(mediaTracks(c).map(async (track, i) => {
      const sender = c.slots[i].sender;
      if (sender.track === track) return;
      try {
        await sender.replaceTrack(track);
        if (i === 1) c.codec.update();
      } catch {
        if (call !== c || track !== mediaTracks(c)[i]) return;
        if (!track) return; // Already stopped locally
        if (i === 0) {
          if (c.input?.fallback(track)) return;
          c.input?.stop();
          c.input = c.mic = null;
        }
        if (i === 1) { stop(c.state.localScreen); c.state.localScreen = null; }
        if (i === 2) {
          track.stop();
          if (!c.state.localScreen?.getVideoTracks().length) c.state.localScreen = null;
        }
        notify(['Microphone unavailable.', 'Screen sharing unavailable.', 'Screen sound unavailable.'][i]);
        mediaChanged(c);
      }
    }));
  }

  function mediaChanged(c) {
    if (call !== c) return;
    const s = c.state;
    const [mic, video, sound] = mediaTracks(c);
    s.muted = !!(s.deafened || c.micMuted || (!mic && !s.micPending));
    c.input?.setMuted(s.muted);
    voiceTrack(selfId, c.mic, s.muted);
    s.sharing = !!video;
    s.sharingAudio = !!sound;
    s.audioOnly = !!sound && !video;
    resetSize(c);
    updatePlayback(c);
    if (c.slots) enqueue(c, () => replaceTracks(c));
    if (c.otherTab && s.phase !== 'incoming') sendState(c);
    publish();
  }

  async function microphone(c) {
    if (c.state.micPending || call !== c) return;
    c.state.micPending = true;
    mediaChanged(c);
    try {
      const stream = await navigator.mediaDevices.getUserMedia({
        audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true,
          autoGainControl: true, sampleRate: 48000, latency: { ideal: 0.01 } },
        video: false,
      });
      if (call !== c) { stop(stream); return; }
      const mic = c.mic = stream.getAudioTracks()[0];
      c.input = manageMicrophone(mic, c.micMuted || c.state.deafened, track => {
        if (call !== c) return;
        c.mic = track;
        mediaChanged(c);
      }, () => {
        if (call !== c) return;
        c.input = c.mic = null;
        mediaChanged(c);
        notify('Microphone disconnected. Unmute to try again.');
      });
    } catch {
      if (call === c) notify('No microphone access. You can listen and unmute to try again.');
    } finally {
      c.state.micPending = false;
      mediaChanged(c);
    }
  }

  function stopShare(c) {
    ++c.pick;
    c.state.picking = false;
    stop(c.state.localScreen);
    c.state.localScreen = null;
    mediaChanged(c);
  }

  // Keep getDisplayMedia in the original click handler. Switching sources
  // keeps the old share running if the picker is canceled.
  async function pickScreen(c, audioOnly = false) {
    const s = c.state;
    if (s.picking || s.phase === 'incoming') return false;
    const pick = ++c.pick;
    s.picking = true;
    publish();
    try {
      if (!navigator.mediaDevices?.getDisplayMedia) {
        notify('This browser does not support screen sharing.');
        return false;
      }
      const stream = audioOnly ? await captureAudioOnly() : await captureShare(60);
      const video = stream.getVideoTracks()[0];
      if (call !== c || c.pick !== pick || (audioOnly ? stream.getAudioTracks()[0] : video)?.readyState !== 'live') {
        stop(stream);
        return false;
      }
      if (video && 'contentHint' in video) video.contentHint = 'detail';
      if (video) video.onended = () => { if (call === c && s.localScreen === stream) stopShare(c); };
      const sound = stream.getAudioTracks()[0];
      if (sound) sound.onended = () => { if (call === c && s.localScreen === stream) audioOnly ? stopShare(c) : mediaChanged(c); };
      stop(s.localScreen);
      s.localScreen = stream;
      return true;
    } catch (error) {
      if (call === c && error.name !== 'NotAllowedError' && error.name !== 'AbortError') {
        notify(audioOnly ? 'Choose a tab with audio on or an app with isolated window audio. Whole-screen audio is excluded.' : 'Could not share this screen. Try another window or tab.');
      }
      return false;
    } finally {
      if (c.pick === pick) {
        s.picking = false;
        mediaChanged(c);
      }
    }
  }

  async function sample(c) {
    if (call !== c || c.sampling || globalThis.document?.hidden) return;
    c.sampling = true;
    try {
      const reports = await c.pc.getStats();
      if (call !== c || globalThis.document?.hidden) return;
      const s = c.state;
      const rows = [...reports.values()];
      const pair = reports.get(rows.find(r => r.type === 'transport')?.selectedCandidatePairId)
        || rows.find(r => r.type === 'candidate-pair' && r.state === 'succeeded' && r.nominated);
      const local = reports.get(pair?.localCandidateId);
      const remote = reports.get(pair?.remoteCandidateId);
      const { relay, rtt, width, height, fps } = s;
      s.rtt = Number.isFinite(pair?.currentRoundTripTime) ? Math.round(pair.currentRoundTripTime * 1000) : null;
      s.relay = local?.candidateType === 'relay' || remote?.candidateType === 'relay' ? true :
        local?.candidateType && remote?.candidateType ? false : null;
      const type = s.remoteScreen ? 'inbound-rtp' : 'outbound-rtp';
      const video = (s.remoteScreen || s.sharing) && rows.find(r => r.type === type && r.kind === 'video');
      if (s.sharing) void checkShareCodec(c.slots?.[1].sender, reports,
        rows.find(r => r.type === 'outbound-rtp' && r.kind === 'video'));
      s.width = video?.frameWidth ?? null;
      s.height = video?.frameHeight ?? null;
      s.fps = video?.framesPerSecond ?? null;
      if (s.relay !== relay || s.rtt !== rtt || s.width !== width || s.height !== height || s.fps !== fps) publish();
    } catch { /* Stats are optional. */ }
    finally { c.sampling = false; }
  }

  function connectionChanged(c) {
    if (c !== call) return;
    const status = c.pc.connectionState;
    const s = c.state;
    if (status === 'connected') {
      clearTimeout(c.deadline);
      clearTimeout(c.recover);
      c.recover = null;
      s.phase = 'connected';
      s.startedAt ||= Date.now();
      sendState(c);
      publish();
      sample(c);
    } else if (status === 'disconnected' || status === 'failed') {
      if (s.startedAt && s.phase !== 'reconnecting') {
        s.phase = 'reconnecting';
        s.rtt = null;
        publish();
        deadline(c, 25, 'Call disconnected.');
      }
      c.recover ||= setTimeout(() => {
        c.recover = null;
        if (call !== c || c.pc.connectionState === 'connected') return;
        if (c.caller) enqueue(c, () => offer(c, true));
        else signal(c, 'restart');
      }, status === 'failed' ? 100 : 2500);
    }
  }

  // The invite carries only a region label. Each side resolves the label with
  // its own signed-in account. Peer-supplied ICE servers are never accepted.
  async function configure(c) {
    const list = await c.ice();
    if (call !== c) return;
    if ((relayOnly || c.state.region !== 'Direct') && !hasTurn(list)) {
      end(c, 'The ' + c.state.region + ' relay is unavailable.');
      return;
    }
    const config = {
      iceServers: list,
      iceTransportPolicy: relayOnly ? 'relay' : 'all',
      bundlePolicy: 'max-bundle',
    };
    if (c.pc) {
      c.pc.setConfiguration(config);
      return c.pc;
    }
    const pc = c.pc = new RTCPeerConnection(config);
    pc.onicecandidate = ({ candidate }) => {
      if (candidate && call === c) signal(c, 'ice', { candidate: candidate.toJSON() });
    };
    pc.onconnectionstatechange = () => connectionChanged(c);
    return pc;
  }

  // Both peers keep exactly three full-duplex slots, even with no microphone
  // or active share. Adding or dropping a track never needs a fresh offer.
  async function bindSlots(c) {
    const slots = c.pc.getTransceivers();
    if (slots.length !== kinds.length || slots.some((t, i) => t.receiver.track.kind !== kinds[i])) {
      throw new Error('Incompatible media layout');
    }
    c.slots = slots;
    c.codec = shareVideo(slots[1], () => { if (call === c) sendState(c); });
    for (const slot of slots) {
      slot.direction = 'sendrecv';
      if (slot === slots[2]) continue; // Allow adaptive buffering for music.
      const receiver = slot.receiver;
      try {
        if ('jitterBufferTarget' in receiver) receiver.jitterBufferTarget = 0;
        else if ('playoutDelayHint' in receiver) receiver.playoutDelayHint = 0;
      } catch { /* Browser manages its own playout buffer. */ }
    }
    c.remoteVideo = new MediaStream([slots[1].receiver.track]);
    c.state.remoteScreen = c.remoteSharing ? c.remoteVideo : null;
    resetSize(c);
    c.voice = new Audio();
    c.sound = new Audio();
    updatePlayback(c);
    c.voice.srcObject = new MediaStream([slots[0].receiver.track]);
    c.sound.srcObject = new MediaStream([slots[2].receiver.track]);
    play(c, c.voice);
    play(c, c.sound);
    publish();
    await replaceTracks(c);
  }

  async function tune(c) {
    const rates = [microphoneRate, 10000000, shareAudioRate];
    await Promise.all(c.slots.map(async ({ sender }, i) => {
      try {
        const p = sender.getParameters();
        if (!p.encodings?.length) return;
        const encoding = p.encodings[0];
        encoding.maxBitrate = rates[i];
        if (i === 0) encoding.priority = 'high';
        if (i === 1) {
          encoding.maxFramerate = 60;
          p.degradationPreference = 'maintain-resolution';
        }
        await sender.setParameters(p);
        if (i === 1) c.codec.update(c.remoteSharing);
      } catch { /* The browser can retain its adaptive defaults. */ }
    }));
  }

  // Only the original caller creates offers, including ICE restarts.
  async function offer(c, restart = false) {
    if (c.pc && c.pc.signalingState !== 'stable') return;
    if (restart) {
      if (Date.now() - c.lastRestart < 4000) return;
      c.lastRestart = Date.now();
    }
    const pc = await configure(c);
    if (!pc || call !== c) return;
    if (!restart) {
      kinds.forEach(kind => pc.addTransceiver(kind, { direction: 'sendrecv' }));
      await bindSlots(c);
    }
    await setShareDescription(pc, await pc.createOffer({ iceRestart: restart }));
    if (call === c) signal(c, 'offer', { sdp: pc.localDescription.sdp });
  }

  async function description(c, data) {
    if (typeof data.sdp !== 'string' || data.sdp.length > 120000) return;
    const pc = c.caller ? c.pc : await configure(c);
    if (!pc || call !== c || pc.signalingState !== (c.caller ? 'have-local-offer' : 'stable')) return;
    await pc.setRemoteDescription({ type: data.kind, sdp: data.sdp });
    if (c !== call) return;
    if (!c.slots) await bindSlots(c);
    if (!c.caller) {
      await setShareDescription(pc, await pc.createAnswer());
      if (call === c) signal(c, 'answer', { sdp: pc.localDescription.sdp });
    }
    for (const candidate of c.candidates.splice(0)) await addCandidate(c, candidate);
    if (call === c) await tune(c);
  }

  async function addCandidate(c, candidate) {
    if (!c.pc?.remoteDescription) {
      if (c.candidates.length < 96) c.candidates.push(candidate);
      return;
    }
    try { await c.pc.addIceCandidate(candidate); }
    catch { /* Late candidates from a previous ICE generation are harmless. */ }
  }

  function connecting(c) {
    clearTimeout(c.busy);
    c.state.phase = 'connecting';
    deadline(c, 30, 'Could not connect. Check the network or relay settings.');
    publish();
  }

  async function start(peerId, { screen = false, region } = {}) {
    if (closed || !peerId || peerId === selfId) return;
    if (call) { notify('End the current call first.'); return; }
    region = routes.select(region);
    if (!region) { notify('No call relay is currently available.'); return; }
    if (!window.isSecureContext || !window.RTCPeerConnection) {
      notify('Calls require a WebRTC browser on HTTPS or localhost.');
      return;
    }
    const c = begin(peerId, token(), region, true);
    if (screen && !await pickScreen(c)) { end(c, null, false); return; }
    if (call !== c) return;
    // The picker may have been open while a relay went offline. Resolve
    // once more before signaling, then pin this route for the entire call.
    if (screen) {
      region = routes.select(region);
      if (!region) { end(c, 'No call relay is currently available.', false); return; }
      c.state.region = region;
      c.ice = routes.capture(region);
    }
    c.invited = true;
    deadline(c, 40, 'No answer.');
    signal(c, 'invite', region === 'Direct' ? {} : { region });
    microphone(c);
  }

  function invite(peerId, data) {
    const region = routes.incoming(data.region);
    if (!region) return;
    if (call) {
      if (call.id === data.id) return;
      // Simultaneous calls settle on the lower ID. Even then, the incoming
      // call waits for an explicit Accept click before media is exchanged.
      if (call.peerId === peerId && call.state.phase === 'outgoing') {
        if (call.id < data.id && call.invited) return;
        end(call);
      } else {
        signal({ peerId, id: data.id, otherTab: data.src }, 'busy');
        return;
      }
    }
    const c = begin(peerId, data.id, region, false, data.src);
    deadline(c, 45, 'Missed call.', false);
    signal(c, 'ringing');
    publish();
  }

  function receive(peerId, data) {
    if (closed || !peerId || peerId === selfId || !validId(data?.id) || !validId(data.src)
        || (data.dst !== undefined && data.dst !== tab)) return;
    if (data.kind === 'invite') { invite(peerId, data); return; }
    const c = call;
    if (!c || c.peerId !== peerId || c.id !== data.id || (c.otherTab && c.otherTab !== data.src)) return;
    if (data.kind === 'hangup' || data.kind === 'reject') {
      end(c, data.kind === 'reject' ? 'Call declined.' : 'Call ended.', c.caller);
      return;
    }
    if (c.caller && !c.otherTab && c.invited) {
      if (data.kind === 'ringing') {
        c.ringing = true;
        clearTimeout(c.busy);
      } else if (data.kind === 'busy' && !c.ringing) {
        // Other tabs on the same account may still be free to take the call.
        c.busy ||= setTimeout(() => end(c, 'Already in a call.'), 1200);
      } else if (data.kind === 'accept') {
        c.otherTab = data.src;
        connecting(c);
        signal(c, 'taken', { selected: c.otherTab }, null);
        sendState(c);
        return enqueue(c, () => offer(c));
      }
      return;
    }
    if (data.kind === 'taken' && !c.caller && data.selected !== tab) {
      end(c, null, false);
      return;
    }
    if (c.state.phase === 'incoming' || c.state.phase === 'outgoing') return;
    if (data.kind === 'state') remoteState(c, data);
    if (data.kind === 'ice' && typeof data.candidate?.candidate === 'string') {
      return enqueue(c, () => addCandidate(c, data.candidate));
    }
    if (data.kind === (c.caller ? 'answer' : 'offer')) return enqueue(c, () => description(c, data));
    if (data.kind === 'restart' && c.caller) return enqueue(c, () => offer(c, true));
  }

  return {
    start, receive,
    sample() { if (call?.pc?.connectionState === 'connected') sample(call); },
    accept() {
      const c = call;
      if (c?.state.phase !== 'incoming') return;
      if (!window.isSecureContext || !window.RTCPeerConnection) {
        end(c, 'Calls require a WebRTC browser on HTTPS or localhost.');
        return;
      }
      connecting(c);
      signal(c, 'accept');
      microphone(c);
    },
    reject() { if (call?.state.phase === 'incoming') end(call); },
    hangup() { end(call); },
    toggleMic() {
      const c = call;
      if (!c || c.state.phase === 'incoming') return;
      c.micMuted = !c.state.muted;
      c.state.deafened = false;
      if (!c.mic && !c.state.micPending && !c.micMuted) return microphone(c);
      mediaChanged(c);
    },
    toggleDeafen() {
      if (!call || call.state.phase === 'incoming') return;
      call.state.deafened = !call.state.deafened;
      mediaChanged(call);
    },
    toggleShare() {
      if (!call || call.state.phase === 'incoming') return;
      if (call.state.localScreen) stopShare(call);
      else return pickScreen(call);
    },
    shareAudioOnly() { if (call && !call.state.localScreen) return pickScreen(call, true); },
    switchShare() { if (call?.state.localScreen) return pickScreen(call, call.state.audioOnly); },
    setShareVolume(value) {
      if (!Number.isFinite(value)) return;
      shareVolume = Math.min(1, Math.max(0, value));
      if (call) updatePlayback(call);
      publish();
    },
    peerUnavailable(peerId) { if (call?.peerId === peerId) end(call, null, false); },
    peerOffline(peerId) { if (call?.peerId === peerId) end(call, 'This person is offline.', false); },
    disconnected() { end(call, 'Call ended. Signaling disconnected.', false); },
    destroy() {
      closed = true;
      if (call) end(call, null, call.state.phase !== 'incoming');
    },
  };
}
