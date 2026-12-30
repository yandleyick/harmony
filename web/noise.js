import { useCallAudio } from './audio-graph.js';

// One local microphone per tab, shared by all peers in the current call.
// The preference is per device. No audio leaves the existing WebRTC voice slot.
const key = 'harmony.rnnoise.v1';
const strengthKey = 'harmony.rnnoise.strength.v1';
const strengths = ['standard', 'strong', 'maximum'];
let strength = 'standard';
try {
  const value = globalThis.window?.localStorage?.getItem(strengthKey);
  if (strengths.includes(value)) strength = value;
} catch {}
const subscribers = new Set();
const worklets = new WeakMap();
let enabled = false, current, compiled;
try { enabled = globalThis.window?.localStorage?.getItem(key) === 'on'; } catch {}

export function noiseState() {
  return { enabled, strength, status: enabled ? (current?.status || 'ready') : 'off' };
}
export function subscribeNoise(listener) {
  subscribers.add(listener);
  listener(noiseState());
  return () => subscribers.delete(listener);
}
function notify() {
  const state = noiseState();
  for (const listener of subscribers) listener(state);
}
export function setNoiseEnabled(value) {
  value = !!value;
  if (value === enabled && current?.status !== 'unavailable') return;
  enabled = value;
  try { globalThis.window?.localStorage?.setItem(key, value ? 'on' : 'off'); } catch {}
  if (current) current.reconfigure();
  else notify();
}

export function setNoiseStrength(value) {
  if (!strengths.includes(value)) return;
  strength = value;
  try { globalThis.window?.localStorage?.setItem(strengthKey, value); } catch {}
  // Adjust the already running processor. No track swap or raw mic gap.
  current?.strength(strength);
  notify();
}

async function loadModel() {
  const response = await fetch(new URL('./rnnoise.wasm', import.meta.url), {
    credentials: 'omit', mode: 'same-origin', redirect: 'error', signal: AbortSignal.timeout(12000),
  });
  if (!response.ok) throw new Error('RNNoise unavailable');
  const bytes = await response.arrayBuffer();
  if (bytes.byteLength !== 152656) throw new Error('Incomplete RNNoise model');
  const hash = new Uint8Array(await crypto.subtle.digest('SHA-256', bytes));
  if (Array.from(hash, n => n.toString(16).padStart(2, '0')).join('') !==
      '8b60a2ab88fdae2d1a9f940249d0eb072f28ba8e796f7304347b4e07839c8853') {
    throw new Error('RNNoise integrity check failed');
  }
  return WebAssembly.compile(bytes);
}
function model() {
  if (!compiled) compiled = loadModel().catch(error => { compiled = null; throw error; });
  return compiled;
}
function register(context) {
  if (!worklets.has(context)) {
    worklets.set(context, context.audioWorklet.addModule(new URL('./rnnoise-worklet.js', import.meta.url),
      { credentials: 'omit' }).catch(error => { worklets.delete(context); throw error; }));
  }
  return worklets.get(context);
}

function discard(pipe) {
  if (!pipe || pipe.closed) return;
  pipe.closed = true;
  clearTimeout(pipe.deadline);
  if (pipe.output) {
    pipe.output.onended = null;
    pipe.output.enabled = false;
    pipe.output.stop();
  }
  if (pipe.node) {
    pipe.node.onprocessorerror = null;
    pipe.node.port.onmessage = null;
    pipe.node.port.postMessage('stop');
    pipe.node.port.close();
    pipe.node.disconnect();
  }
  pipe.source?.disconnect();
  pipe.sink?.disconnect();
  pipe.graph?.release();
}

// Start with the browser's audio. Change the sender only after RNNoise has
// initialized. A rejected module, interrupted audio device or stale callback
// never reopens the microphone and never ends the call.
export function manageMicrophone(raw, initialMute, changed, ended) {
  let muted = !!initialMute, closed = false, pipe = null, output = raw;
  let constraints = Promise.resolve();
  raw.enabled = !muted;
  const session = {
    status: 'ready',
    reconfigure,
    strength(value) { pipe?.node?.port.postMessage({strength: value}); },
    setMuted(next) {
      const toggled = muted !== !!next;
      muted = !!next;
      raw.enabled = !muted;
      if (pipe?.output) pipe.output.enabled = !muted;
      if (toggled) pipe?.node?.port.postMessage(muted ? 'mute' : 'unmute');
    },
    fallback(track) {
      if (!pipe || pipe.output !== track) return false;
      fallback(pipe);
      return true;
    },
    stop() {
      if (closed) return;
      closed = true;
      raw.onended = null;
      raw.enabled = false;
      raw.stop();
      discard(pipe);
      pipe = null;
      if (current === session) { current = null; notify(); }
    }
  };

  function restoreBrowserProcessing(useBrowser) {
    // Echo cancellation and gain control stay enabled. Switch only the built-in
    // suppressor, where supported. Serialize device reconfiguration on fast taps.
    if (!raw.applyConstraints || !raw.getConstraints) return;
    constraints = constraints.then(async () => {
      if (closed || (output === raw) !== useBrowser) return;
      if (raw.getSettings?.().noiseSuppression === useBrowser) return;
      await raw.applyConstraints({...raw.getConstraints(), noiseSuppression: useBrowser});
    }).catch(() => {});
  }

  function select(track) {
    if (closed || track === output) return;
    output = track;
    track.enabled = !muted;
    restoreBrowserProcessing(track === raw);
    changed(track);
  }

  function fallback(candidate) {
    if (closed || candidate !== pipe) return;
    pipe = null;
    session.status = 'unavailable';
    select(raw);
    discard(candidate);
    notify();
  }

  async function start(candidate) {
    const graph = candidate.graph = useCallAudio();
    const {context} = graph;
    if (!context.audioWorklet || context.sampleRate !== 48000) throw new Error('Unsupported audio device');
    candidate.deadline = setTimeout(() => fallback(candidate), 14000);
    const [module] = await Promise.all([model(), register(context), context.resume()]);
    if (closed || candidate !== pipe) return;
    candidate.source = context.createMediaStreamSource(new MediaStream([raw]));
    const node = candidate.node = new AudioWorkletNode(context, 'harmony-rnnoise', {
      numberOfInputs: 1, numberOfOutputs: 1, channelCount: 1, channelCountMode: 'explicit',
      outputChannelCount: [1], processorOptions: {module, muted, strength},
    });
    candidate.sink = context.createMediaStreamDestination();
    candidate.sink.channelCount = 1;
    const filtered = candidate.output = candidate.sink.stream.getAudioTracks()[0];
    filtered.enabled = !muted;
    node.onprocessorerror = filtered.onended = () => fallback(candidate);
    node.port.onmessage = event => {
      if (closed || candidate !== pipe || event.data !== 'ready') return;
      clearTimeout(candidate.deadline);
      session.status = 'active';
      select(filtered);
      notify();
    };
    candidate.source.connect(node).connect(candidate.sink);
  }

  function reconfigure() {
    if (closed) return;
    const old = pipe;
    pipe = null;
    select(raw);
    discard(old);
    if (enabled) {
      session.status = 'loading';
      const candidate = pipe = {};
      start(candidate).catch(() => fallback(candidate));
    } else session.status = 'ready';
    notify();
  }
  raw.onended = () => {
    if (closed) return;
    session.stop();
    ended();
  };
  current = session;
  reconfigure();
  return session;
}
