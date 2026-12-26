// One local audio clock per call, shared by level meters and the optional filter.
// No node feeds the device speakers. Remote playout stays in the existing audio elements.
let shared;

function createGraph() {
  const Audio = globalThis.AudioContext || globalThis.webkitAudioContext;
  if (!Audio) throw new Error('Web Audio unavailable');
  const context = new Audio({sampleRate: 48000, latencyHint: 'interactive'});
  // A call can arrive through signaling after the original Join gesture. Some
  // runtimes keep a new audio context suspended until the next interaction.
  const doc = globalThis.document;
  const resume = () => {
    if (context.state === 'suspended' || context.state === 'interrupted') {
      context.resume().catch(() => {});
    }
  };
  const unhook = () => {
    doc?.removeEventListener('pointerdown', resume, true);
    doc?.removeEventListener('keydown', resume, true);
  };
  const state = () => {
    unhook();
    if (context.state === 'running' || context.state === 'closed') return;
    doc?.addEventListener('pointerdown', resume, true);
    doc?.addEventListener('keydown', resume, true);
  };
  context.onstatechange = state;
  state();
  return {context, users: 0, resume, unhook};
}

export function useCallAudio() {
  if (!shared || shared.context.state === 'closed') {
    shared = createGraph();
  }
  const graph = shared;
  graph.users++;
  const {context} = graph;
  graph.resume();
  let closed = false;
  return {
    context,
    release() {
      if (closed) return;
      closed = true;
      if (--graph.users) return;
      if (shared === graph) shared = null;
      graph.unhook();
      context.onstatechange = null;
      context.close().catch(() => {});
    }
  };
}
