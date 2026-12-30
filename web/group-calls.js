import { manageMicrophone } from './noise.js';
import { captureAudioOnly, captureShare } from './share-audio.js';
import { voiceTrack, forgetSpeaker } from './speaking.js';
import { $, api, avatar, esc, ib, icon, incomingCall, notice, tone } from './ui.js';
import { groupMesh } from './group-rtc.js';
import { noiseControl, wireNoiseControl } from './noise-controls.js';
import { refreshSpeakers } from './speaking.js';
import { callRoutes } from './calls.js';

const stop = stream => stream?.getTracks().forEach(track => track.stop());
const soundOnly = stream => !!stream && stream.getVideoTracks().length === 0;
const valid = id => typeof id === 'string' && /^[0-9a-f]{32}$/.test(id);
const muted = c => !c.mic || c.micMuted || c.deafened || c.serverMuted;

export function mountGroupCalls({ config, user, select, connected, region, command, signal, busy, update, directory = () => api('me') }) {
  const me = config.me.id;
  const stage = $('#stage');
  const rooms = new Map();
  const routes = callRoutes(config, directory);
  let active = null, destroyed = false;

  const publicChannel = id => !!user(id)?.channel;
  // A room snapshot can arrive before the directory refresh, and vice
  // versa. Both must allow contact before this pair can exchange media.
  function unavailable(room, id) {
    const u = user(id);
    return !!(u?.unavailable || u?.blocked || room?.unavailable?.includes(id));
  }
  function syncMesh(c) {
    const excluded = c.room.participants.filter(id => id !== me && unavailable(c.room, id));
    c.excluded = new Set(excluded);
    c.mesh.sync({ ...c.room, unavailable: excluded });
  }
  function otherShare(c) {
    if (!c || !publicChannel(c.id)) return '';
    for (const [id,room] of rooms) {
      if (id !== c.id && publicChannel(id) && room.presenter) return user(id).name;
    }
    return '';
  }
  function trusted(g) {
    return g?.group && !g.archived && !g.changed && (g.channel || (g.activeMembers.length >= 2 && g.activeMembers.includes(me))) &&
      g.activeMembers.length <= 4 &&
      g.activeMembers.every(id => {
        const u = user(id);
        return u && !u.changed && !u.revoked && !u.directOnly;
      });
  }

  function remember(group, room) {
    if (room) rooms.set(group, room);
    else rooms.delete(group);
    const g = user(group);
    if (g?.group) g.call = room;
    update?.(group);
    if (active && active.id !== group && publicChannel(group) && publicChannel(active.id)) display(active);
  }

  function send(c, action) {
    return active === c && command(c.id, action, c.room?.call || '', c.room?.region || routes.select(region()),
      action === 'share' && soundOnly(c.pending));
  }

  function leave(c, message, tell = true) {
    if (!c || active !== c) return;
    active = null;
    if (c.phase === 'incoming') incomingCall();
    clearInterval(c.ring);
    clearInterval(c.tick);
    clearTimeout(c.deadline);
    clearTimeout(c.grantTimer);
    if (tell && c.joinSent && connected()) command(c.id, 'leave', c.room?.call || '');
    c.mesh?.close();
    forgetSpeaker(me);
    c.input?.stop();
    stop(c.pending);
    stop(c.screen);
    if (document.fullscreenElement === stage) document.exitFullscreen().catch(() => {});
    const picture = stage.querySelector('video');
    if (picture) picture.srcObject = null;
    stage.hidden = true;
    stage.classList.remove('group-call');
    stage.setAttribute('aria-label', 'Voice call');
    stage.replaceChildren();
    document.body.classList.remove('calling');
    update?.(c.id);
    if (message) notice(message);
  }

  function media(c) {
    if (active !== c) return;
    c.input?.setMuted(muted(c));
    voiceTrack(me, c.mic, muted(c));
    c.mesh?.media();
    display(c);
  }

  async function microphone(c) {
    if (active !== c || !c.session || c.asking || c.serverMuted) return;
    const request = c.asking = {};
    display(c);
    try {
      const stream = await navigator.mediaDevices.getUserMedia({
        audio: { channelCount: 1, sampleRate: 48000, echoCancellation: true,
          noiseSuppression: true, autoGainControl: true, latency: { ideal: 0.01 } },
        video: false,
      });
      if (active !== c || c.asking !== request || c.serverMuted) { stop(stream); return; }
      const mic = c.mic = stream.getAudioTracks()[0];
      c.input = manageMicrophone(mic, muted(c), track => {
        if (active !== c) return;
        c.mic = track;
        media(c);
      }, () => {
        if (active !== c) return;
        c.input = c.mic = null;
        media(c);
        notice('Microphone disconnected. Unmute to try again.');
      });
    } catch {
      if (active === c && c.asking === request) notice('No microphone access. You can listen and unmute to try again.');
    } finally {
      if (c.asking === request) {
        c.asking = false;
        media(c);
      }
    }
  }

  function discardShare(c) {
    clearTimeout(c.grantTimer);
    c.pick++;
    c.picking = false;
    stop(c.pending);
    stop(c.screen);
    c.pending = c.screen = null;
  }

  function release(c) {
    if (active !== c) return;
    discardShare(c);
    media(c);
    if (c.session) send(c, 'release');
  }

  function grant(c) {
    if (!c.pending || c.room.presenter !== me) return;
    if (soundOnly(c.pending) !== !!c.room.audioOnly) {
      release(c);
      notice('The sharing mode changed. Start sharing again.');
      return;
    }
    clearTimeout(c.grantTimer);
    stop(c.screen);
    c.screen = c.pending;
    c.pending = null;
  }

  function requestGrant(c) {
    if (!c.pending || active !== c || !c.session) return;
    c.grantTimer = setTimeout(() => {
      if (active !== c || !c.pending) return;
      release(c);
      notice('The sharing request timed out.');
    }, 12000);
    if (!send(c, 'share')) {
      discardShare(c);
      display(c);
      notice('Could not start sharing.');
    }
  }

  // Open the picker in the gesture that requested it, including when
  // starting a call. Keep the track private until the room grants it.
  async function chooseScreen(c, audioOnly = false) {
    if (active !== c || c.picking || c.pending || c.serverMuted) return false;
    if ((audioOnly && !c.session) || (c.screen && soundOnly(c.screen) !== audioOnly)) return false;
    if (otherShare(c)) { notice('Someone is already sharing in ' + otherShare(c) + '.'); return false; }
    if (c.room?.presenter && (c.room.presenter !== me || !c.screen)) {
      notice('Someone is already sharing.');
      return false;
    }
    if (!audioOnly && !navigator.mediaDevices?.getDisplayMedia) {
      notice('This browser cannot share a screen.');
      return false;
    }
    const token = ++c.pick;
    c.picking = true;
    display(c);
    try {
      const stream = await (audioOnly ? captureAudioOnly() : captureShare(30));
      const track = audioOnly ? stream.getAudioTracks()[0] : stream.getVideoTracks()[0];
      if (active !== c || token !== c.pick || track?.readyState !== 'live' ||
          (audioOnly && (!soundOnly(stream) || stream.getAudioTracks().length !== 1))) {
        stop(stream);
        return false;
      }
      if (otherShare(c) || (c.room?.presenter && c.room.presenter !== me)) {
        stop(stream);
        notice('Someone is already sharing.');
        return false;
      }
      if (!audioOnly && 'contentHint' in track) track.contentHint = 'detail';
      track.onended = () => {
        if (stream === c.pending || stream === c.screen) release(c);
      };
      const sound = stream.getAudioTracks()[0];
      if (!audioOnly && sound) sound.onended = () => { if (stream === c.screen) media(c); };
      c.pending = stream;
      if (c.session && c.room.presenter === me) {
        grant(c);
        media(c);
      } else if (c.session) requestGrant(c);
      return true;
    } catch (error) {
      if (active === c && token === c.pick && !['AbortError','NotAllowedError'].includes(error.name)) {
        notice(audioOnly ? error.message || 'Could not share audio.' : 'Could not share this screen. Try another window or tab.');
      }
      return false;
    } finally {
      if (token === c.pick) c.picking = false;
      display(c);
    }
  }

  function begin(id, room, phase) {
    const c = active = {
      id, room, phase, pick: 0, volume: 1, mini: false, micMuted: false, deafened: false,
      serverMuted: publicChannel(id) && !!config.me.serverMuted, excluded: new Set(),
      screen: null, pending: null, mic: null, controls: '', members: '',
    };
    setup(c);
    display(c);
    let seconds = 0;
    c.tick = setInterval(() => {
      if (active !== c) return;
      // Membership and safety-number checks continue in the background.
      refresh();
      if (active !== c || document.hidden) return;
      duration(c);
      if (++seconds % 2 === 0) c.mesh?.sample();
    }, 1000);
    if (phase === 'incoming') {
      tone('ring');
      c.ring = setInterval(() => tone('ring'), 2600);
      c.deadline = setTimeout(() => leave(c, '', false), 40000);
    }
    update?.(id);
    return c;
  }

  async function start(id, screen = false) {
    if (destroyed) return;
    if (!connected()) return notice('Reconnect to Harmony before joining a call.');
    if (!window.isSecureContext || !window.RTCPeerConnection) return notice('Calls require a WebRTC browser on HTTPS or localhost.');
    const switching = active && active.id !== id && publicChannel(id) && publicChannel(active.id);
    if (busy() || (active && active.id !== id && !switching)) return notice('Leave the current call first.');
    if (!trusted(user(id))) return notice('Check the group members and safety numbers before joining.');
    if (publicChannel(id) && config.me.serverDeafened) return notice('A server admin has deafened you. Voice channels are unavailable.');
    const current = rooms.get(id);
    if (!(current ? routes.incoming(current.region) : routes.select(region()))) {
      return notice('This call relay is currently unavailable.');
    }
    if (current?.participants.includes(me) && !current.self) return notice('This call is active on another device.');
    if (publicChannel(id) && current?.participants.length >= 4 && !current.self) return notice('This voice channel is full.');
    const previous = switching ? { muted: muted(active), deafened: active.deafened } : null;
    if (switching) {
      if ((active.screen || active.pending) && !confirm('Stop sharing and move to ' + user(id).name + '?')) return;
      leave(active);
    }
    if (active && active.phase !== 'incoming') {
      if (publicChannel(id)) select(id);
      if (active.session && screen && !active.screen) return chooseScreen(active);
      return;
    }
    const c = active || begin(id, current, 'joining');
    if (previous) { c.micMuted = previous.muted; c.deafened = previous.deafened; }
    clearInterval(c.ring);
    clearTimeout(c.deadline);
    if (c.phase === 'incoming') incomingCall();
    c.phase = 'joining';
    if (screen && !await chooseScreen(c)) { leave(c, '', false); return; }
    if (active !== c) return;
    if (!trusted(user(id)) || !connected()) { leave(c, 'This group call is unavailable.', false); return; }
    select(id);
    c.joinSent = true;
    c.deadline = setTimeout(() => leave(c, 'Could not join the group call.'), 25000);
    display(c);
    if (!send(c, 'join')) leave(c, 'Could not join the group call.', false);
  }

  function joined(c, room) {
    const first = !c.session;
    if (!first && (room.sessions[me] !== c.session || room.region !== c.room.region)) {
      leave(c, 'The group call changed. Rejoin to continue.');
      return;
    }
    c.room = room;
    const wasMuted = c.serverMuted;
    c.serverMuted = publicChannel(c.id) && !!room.serverMuted?.includes(me);
    if (c.serverMuted && (first || !wasMuted)) {
      // Cancel in-flight device prompts as well as live capture. Removing
      // the restriction never grants permission to reopen a microphone.
      c.asking = false;
      c.micMuted = true;
      c.input?.stop();
      c.input = c.mic = null;
      forgetSpeaker(me);
      discardShare(c);
      notice('Server muted. You can listen, but cannot speak or share.');
    } else if (!first && !c.serverMuted && wasMuted) {
      notice('Server mute lifted. Unmute when you are ready to speak.');
    }
    if (first) {
      clearTimeout(c.deadline);
      c.session = room.sessions[me];
      c.phase = 'joined';
      c.mesh = groupMesh({
        me, channel: publicChannel(c.id), relayOnly: config.relayOnly, iceServers: routes.capture(room.region),
        signal: (to, body) => {
          if (active !== c || !trusted(user(c.id))) return false;
          try { return signal(to, c.id, c.room.call, body); }
          catch { leave(c, 'Could not verify this group call.'); return false; }
        },
        fallbackMic: track => active === c && c.input?.fallback(track),
        soundUnavailable: () => notice('A listener could not receive screen sound. Try switching the shared source.'),
        local: () => ({ mic: c.mic, muted: muted(c), deafened: c.deafened, screen: c.screen, volume: c.volume }),
        changed: () => display(c),
        failed: message => leave(c, message),
      });
    }
    if (room.presenter === me) {
      if (c.pending) grant(c);
      else if (!c.screen) send(c, 'release');
    } else if (c.screen || (c.pending && (room.presenter || room.error))) {
      discardShare(c);
      if (first && room.presenter) notice('Someone is already sharing.');
    }
    syncMesh(c);
    if (first) {
      if (c.pending) requestGrant(c);
      microphone(c);
    }
    display(c);
  }

  function event(e) {
    if (destroyed || !e?.group) return;
    const id = e.group, g = user(id);
    const c = active?.id === id ? active : null;
    const previous = rooms.get(id);
    if (e.error && c) {
      notice(String(e.error));
      // A quota pause can remove the route while the join is in flight.
      if (!e.self && c.phase === 'joining') leave(c, '', false);
    }
    if (g?.channel && !e.self && (!c || active !== c)) {
      // Observers receive a public roster, never the peer session IDs or a ring.
      remember(id, e.call && e.participants?.length ? e : null);
      return;
    }
    if (!trusted(g) || !e.call || !Array.isArray(e.participants) || !e.participants.length) {
      remember(id, null);
      if (c && !(c.phase === 'joining' && e.action === 'state' && !e.error)) {
        leave(c, '', !trusted(g));
      }
      return;
    }
    const selected = c?.session && c.room.call === e.call && c.room.region === e.region
      ? e.region : routes.incoming(e.region);
    if (!valid(e.call) || !selected || !e.region ||
        e.participants.length > 4 || new Set(e.participants).size !== e.participants.length ||
        e.participants.some(uid => !g.activeMembers.includes(uid) || ((!g.channel || e.self) && !valid(e.sessions?.[uid]))) ||
        (e.presenter && !e.participants.includes(e.presenter)) || (e.self && !e.participants.includes(me))) return;
    if (selected !== e.region) e = { ...e, region: selected };
    remember(id, e);
    if (!g.channel && unavailable(e, e.initiator) && c?.phase === 'incoming') {
      leave(c, '', false);
      return;
    }
    if (c && active === c) {
      if (c.room?.call && c.room.call !== e.call) { leave(c, 'This call has ended.', false); return; }
      if (e.self) {
        if (c.joinSent) joined(c, e);
        return;
      }
      if (c.session || e.error || e.participants.includes(me)) { leave(c, '', false); return; }
      c.room = e;
      display(c);
    } else if (!e.error && !g.channel && !active && !busy() && !e.self && e.action === 'join' &&
        previous?.call !== e.call && e.initiator !== me && !unavailable(e, e.initiator) && !e.participants.includes(me)) {
      begin(id, e, 'incoming');
    }
  }

  function refresh() {
    const c = active;
    if (!c) return;
    const g = user(c.id);
    if (c.phase === 'incoming' && unavailable(c.room, c.room.initiator)) {
      leave(c, '', false);
      return;
    }
    if (!trusted(g)) {
      remember(c.id, null);
      leave(c, 'Group access or a safety number changed.');
      return;
    }
    if (c.session && c.room.participants.some(uid => !g.activeMembers.includes(uid))) {
      const participants = c.room.participants.filter(uid => g.activeMembers.includes(uid));
      const presenter = participants.includes(c.room.presenter) ? c.room.presenter : '';
      const pruned = { ...c.room, participants, presenter };
      joined(c, pruned);
      remember(c.id, pruned);
    } else if (c.session && c.room.participants.some(id =>
      id !== me && c.excluded.has(id) !== unavailable(c.room, id))) {
      syncMesh(c);
      display(c);
    }
  }

  function receive(from, id, call, body) {
    const c = active;
    if (!c?.session || c.id !== id || c.room.call !== call || !trusted(user(id))) return;
    c.mesh.receive(from, body);
  }

  function disconnected() {
    if (active) leave(active, 'Group call disconnected.', false);
    for (const id of rooms.keys()) remember(id, null);
  }

  function setup(c) {
    if (c.phase === 'incoming') incomingCall('Group call from ' + (user(c.room.initiator)?.name || 'a member'));
    $('#home').classList.remove('list-mode');
    document.body.classList.add('calling');
    stage.classList.add('group-call');
    stage.setAttribute('aria-label', publicChannel(c.id) ? 'Server voice channel' : 'Group voice call');
    stage.innerHTML =
      '<div id="screen" hidden><video id="picture" muted autoplay playsinline></video>' +
      '<div class="live"><b>LIVE</b><span id="displayinfo"></span></div>' +
      '<div class="screen-actions"><label id="volume" hidden>' + icon('volume-2',17) +
      '<input type="range" aria-label="Share volume" min="0" max="1" step=".05" value="1"></label>' +
      ib('full','maximize-2','Full screen') + '</div></div>' +
      '<div class="call-row"><button class="call-who" aria-label="Open group conversation">' +
      '<span class="gc-symbol">' + icon('audio-lines',21) + '</span>' +
      '<span class="summary"><b id="who" dir="auto"></b><small id="duration"></small></span></button>' +
      '<div id="callbuttons"></div><div id="route"><span></span><small></small></div></div>' +
      '<div id="gc-members" aria-label="Participants" hidden></div>' +
      '<button id="gc-listen" class="link" hidden>Enable call audio</button>';
    stage.hidden = false;
    if (publicChannel(c.id)) stage.querySelector('.call-who').setAttribute('aria-label', 'Open the server lobby');
    stage.querySelector('.call-who').onclick = () => { select(c.id); c.mini = false; display(c); };
    $('#volume input').oninput = e => { c.volume = Number(e.target.value); c.mesh?.updatePlayback(); };
    $('#gc-listen').onclick = () => { c.mesh?.resumeAudio(); display(c); };
    $('#full').onclick = async () => {
      try {
        if (document.fullscreenElement === stage) await document.exitFullscreen();
        else await stage.requestFullscreen();
      } catch { notice('Full screen is unavailable in this browser.'); }
    };
    $('#picture').ondblclick = () => $('#full').click();
  }

  function label(el, text) {
    if (el.textContent !== text) el.textContent = text;
  }

  function duration(c) {
    const el = $('#duration');
    if (!el) return;
    if (c.phase === 'incoming') {
      label(el, (user(c.room.initiator)?.name || 'A member') + ' started a call');
    } else if (c.phase === 'joining') {
      label(el, c.picking ? 'Choosing screen…' : publicChannel(c.id) ? 'Joining channel…' : 'Joining group call…');
    } else {
      const seconds = Math.max(0, Math.floor((Date.now() - c.room.startedAt) / 1000));
      const clock = String(Math.floor(seconds / 60)).padStart(2, '0') + ':' + String(seconds % 60).padStart(2, '0');
      const n = c.room.participants.length;
      label(el, clock + ' · ' + (n > 1 ? n + ' in call' : 'Waiting for others'));
    }
  }

  function members(c) {
    const list = $('#gc-members');
    list.hidden = !c.session;
    if (!c.session) return;
    const ids = [me, ...c.room.participants.filter(uid => uid !== me)];
    const layout = [], details = [];
    const html = ids.map(uid => {
      const self = uid === me;
      const p = c.mesh.peers.get(uid);
      const u = user(uid);
      const live = self || p?.status === 'Connected';
      const excluded = c.excluded.has(uid);
      const silenced = publicChannel(c.id) && c.room.serverMuted?.includes(uid);
      const presenting = !excluded && c.room.presenter === uid;
      const silent = self ? muted(c) : silenced || p?.muted;
      const deaf = self ? c.deafened : p?.deafened;
      const detail = excluded ? (u.blocked ? 'Blocked' : 'Unavailable') : silenced ? 'Server muted' :
        self ? (c.asking ? 'Mic access…' : deaf ? 'Deafened' : silent ? 'Muted' : 'Connected') :
        live && p.rtt != null ? p.rtt + ' ms RTT' : p?.status || 'Connecting';
      const badge = deaf ? 'headphone-off' : silent ? 'mic-off' : '';
      layout.push([uid, u.name, live, presenting, !!c.room.audioOnly, badge]);
      details.push(detail);
      return '<div data-uid="' + esc(uid) + '" data-speaker="' + esc(uid) + '" class="gc-member' + (live ? ' connected' : '') +
        (presenting ? ' presenting' : '') + '">' + avatar(u, 31, false) +
        '<span class="summary"><b dir="auto">' + esc(self ? 'You' : u.name) +
        '</b><small><i></i><span>' + esc(detail) + '</span></small></span>' +
        (presenting ? '<span class="gc-cast" title="' + (c.room.audioOnly ? 'Sharing audio only' : 'Sharing screen') +
          '">' + icon(c.room.audioOnly ? 'volume-2' : 'monitor', 15) + '</span>' : '') +
        (badge ? '<span class="gc-muted" title="' + (deaf ? 'Deafened' : 'Muted') + '">' + icon(badge, 15) + '</span>' : '') + '</div>';
    }).join('');
    if (c.members === html) return;
    c.members = html;
    const key = JSON.stringify(layout);
    const rows = list.querySelectorAll('.gc-member');
    // Periodic latency samples should not remount portraits or restart motion.
    if (c.memberLayout === key && rows.length === ids.length) {
      rows.forEach((row, i) => {
        const label = row.querySelector('small span');
        if (label.textContent !== details[i]) label.textContent = details[i];
      });
      return;
    }
    c.memberLayout = key;
    const known = new Set(Array.from(rows, row => row.dataset.uid));
    list.innerHTML = html;
    for (const row of list.querySelectorAll('.gc-member')) {
      if (!known.has(row.dataset.uid)) row.classList.add('member-arrived');
    }
    refreshSpeakers();
  }

  function display(c) {
    if (active !== c) return;
    const presenter = c.room?.presenter;
    const remote = c.mesh?.peers.get(presenter);
    const audioOnly = !!(c.room?.audioOnly && (presenter === me ? c.screen : remote));
    const picture = c.room?.audioOnly ? null : presenter === me ? c.screen : remote?.video;
    if (!picture) c.mini = false;
    if ((!picture || c.mini) && document.fullscreenElement === stage) document.exitFullscreen().catch(() => {});
    $('#screen').hidden = !audioOnly && (!picture || c.mini);
    $('#screen').classList.toggle('audio-only', audioOnly);
    $('#full').hidden = audioOnly;
    const video = $('#picture');
    video.hidden = audioOnly;
    // A minimized window or collapsed preview doesn't need a compositor.
    // The live track is still owned by the call, not this display element.
    const preview = c.mini || document.hidden ? null : picture || null;
    if (video.srcObject !== preview) {
      video.muted = true;
      video.srcObject = preview;
      if (preview) video.play().catch(() => {});
    }
    if (document.hidden) return;
    const peers = [...(c.mesh?.peers.values() || [])];
    const stats = remote || peers.find(p => p.height);
    const height = video.videoHeight || stats?.height;
    label($('#displayinfo'), audioOnly ? (remote ? 'Audio only · ' + user(remote.id).name : 'Sharing audio only') :
      (remote ? user(remote.id).name : 'Your screen') +
      (height ? ' · ' + height + 'p' : '') + (stats?.fps && innerWidth > 480 ? ' · ' + Math.round(stats.fps) + ' fps' : ''));
    $('#volume').hidden = !remote?.hasSound;
    label($('#who'), user(c.id)?.name || 'Group call');
    $('#gc-listen').hidden = !peers.some(p => p.blocked);
    const relayed = config.relayOnly || peers.some(p => p.relay);
    const route = relayed ? (c.room?.region || region()) + ' relay' : 'Direct';
    if (route !== c.route) {
      $('#route span').innerHTML = icon('signal',16) + esc(route);
      c.route = route;
    }
    const status = c.session ?
      1 + peers.filter(p => p.status === 'Connected').length + ' connected' : 'Group call';
    if (status !== c.statusLabel) {
      $('#route small').textContent = status;
      c.statusLabel = status;
    }
    duration(c);
    members(c);

    const key = JSON.stringify([c.phase, muted(c), c.serverMuted, c.deafened, !!c.asking, c.picking, !!c.pending,
      !!c.screen, !!picture, audioOnly, presenter, c.mini, otherShare(c)]);
    if (key === c.controls) return;
    c.controls = key;
    stage.setAttribute('data-call-phase', c.phase);
    const box = $('#callbuttons');
    if (c.phase === 'incoming') {
      box.innerHTML = '<button class="answer" id="answer">' + icon('phone',17) + 'Join</button>' +
        ib('decline','phone-off','Decline group call','danger');
      $('#answer').onclick = () => start(c.id);
      $('#decline').onclick = () => leave(c, '', false);
      return;
    }
    const sendingAudio = audioOnly && presenter === me;
    const occupied = otherShare(c) ? 'Someone is sharing in ' + otherShare(c) : presenter ? 'Someone is sharing' : '';
    const shareLock = c.serverMuted ? 'Sharing disabled while server muted' : occupied;
    box.innerHTML = (c.session ?
      ib('mic', muted(c) ? 'mic-off' : 'mic', c.serverMuted ? 'Server muted' : muted(c) ? 'Unmute microphone' : 'Mute microphone', muted(c) ? 'off' : '') +
      noiseControl('call') +
      ib('deafen', c.deafened ? 'headphone-off' : 'headphones', c.deafened ? 'Undeafen' : 'Deafen', c.deafened ? 'off' : '') +
      ib('share', c.screen ? 'monitor-off' : 'monitor-up', sendingAudio ? 'Stop sharing audio' :
        c.screen ? 'Stop sharing' : shareLock || 'Share screen', c.screen ? 'selected' : '') +
      (!c.screen ? ib('share-audio-only', 'volume-2', shareLock || 'Share audio only') :
        ib('switch','refresh-cw',sendingAudio ? 'Switch audio source' : 'Switch screen')) +
      (picture ? ib('shrink', c.mini ? 'maximize-2' : 'minimize-2', c.mini ? 'Show screen' : 'Hide screen') : '') : '') +
      ib('end','phone-off',c.session ? 'Leave call' : 'Cancel call','danger');
    $('#end').onclick = () => leave(c);
    if (!c.session) return;
    wireNoiseControl('call');
    $('#mic').disabled = c.serverMuted || !!c.asking;
    $('#mic').onclick = () => {
      if (c.serverMuted) return;
      c.micMuted = !muted(c);
      c.deafened = false;
      if (!c.mic) microphone(c);
      else media(c);
    };
    $('#deafen').onclick = () => { c.deafened = !c.deafened; media(c); };
    $('#share').disabled = !c.screen && !!(shareLock || c.pending || c.picking);
    $('#share').onclick = () => c.screen ? release(c) : chooseScreen(c);
    if (!c.screen) {
      const audioButton = $('#share-audio-only');
      audioButton.disabled = $('#share').disabled;
      audioButton.onclick = () => chooseScreen(c, true);
    } else {
      $('#switch').disabled = !!c.picking;
      $('#switch').onclick = () => chooseScreen(c, sendingAudio);
    }
    if (picture) $('#shrink').onclick = () => { c.mini = !c.mini; display(c); };
  }

  function visibility() {
    if (!active) return;
    if (document.hidden) { display(active); return; }
    refresh();
    if (!active) return;
    display(active);
    active.mesh?.sample();
  }
  document.addEventListener('visibilitychange', visibility);

  return {
    start, event, receive, refresh, disconnected,
    active: () => !!active,
    inGroup: id => active?.id === id,
    leaveChannel(id) { if (active?.id === id && publicChannel(id)) leave(active); },
    info: id => rooms.get(id) || null,
    destroy() {
      destroyed = true;
      document.removeEventListener('visibilitychange', visibility);
      leave(active);
      rooms.clear();
    },
  };
}
