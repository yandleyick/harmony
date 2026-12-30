// Self-hosted Xiph RNNoise. The Web Audio render quantum is not necessarily
// 480 samples. Reuse each output slot for the next input to avoid allocations,
// an extra queue and any dependency on the browser's quantum size.
class HarmonyDenoiser extends AudioWorkletProcessor {
  constructor(options) {
    super();
    if (sampleRate !== 48000) throw new Error('RNNoise requires a 48 kHz audio graph');
    const {module, muted} = options.processorOptions;
    let library;
    const env = {
      emscripten_resize_heap: () => 0, // Preallocated module, fixed working set
      emscripten_memcpy_big(dst, src, size) {
        new Uint8Array(library.memory.buffer).copyWithin(dst, src, src + size);
        return dst;
      },
      __assert_fail() { throw new Error('RNNoise processing error'); }
    };
    library = new WebAssembly.Instance(module, {env}).exports;
    library.__wasm_call_ctors();
    const n = library.rnnoise_get_frame_size();
    if (n !== 480) throw new Error('Unexpected RNNoise frame size');
    this.lib = library;
    this.ptr = library.malloc(n * 4);
    if (!this.ptr) throw new Error('RNNoise memory unavailable');
    this.frame = new Float32Array(library.memory.buffer, this.ptr, n);
    this.strength = options.processorOptions.strength || 'standard';
    this.reset(muted);
    this.port.onmessage = ({data}) => {
      if (data === 'stop') {
        this.reset(true);
        library.free(this.ptr);
        this.stopped = true;
        this.port.close();
      } else if (['standard','strong','maximum'].includes(data?.strength)) {
        this.strength = data.strength;
      } else if (data === 'mute' || data === 'unmute') {
        this.reset(data === 'mute');
      }
    };
    this.port.postMessage('ready');
  }
  reset(muted) {
    // A fast mute/unmute must not emit a buffered fragment from before mute.
    if (this.denoiser) this.lib.rnnoise_destroy(this.denoiser);
    this.muted = muted;
    this.frame.fill(0);
    this.index = 0;
    this.gain = 1;
    this.hold = 0;
    this.denoiser = muted ? 0 : this.lib.rnnoise_create(0);
    if (!muted && !this.denoiser) throw new Error('RNNoise could not start');
  }
  // RNNoise returns a per-frame voice probability with the denoised PCM.
  // Apply a gentle downward expander only when confidence stays low. Fast
  // reopening, hang time and ramps protect consonants without a second model
  // or lookahead buffer. The default remains the unmodified RNNoise output.
  expand(probability) {
    if (this.strength === 'standard' && this.gain === 1) { this.hold = 0; return; }
    const max = this.strength === 'maximum';
    const speech = this.strength === 'standard' || !Number.isFinite(probability)
      || probability >= (max ? .70 : .60);
    if (speech) this.hold = max ? 14 : 18;
    const floor = max ? .0631 : .2512;
    const mix = Math.max(0, (probability - (max ? .30 : .20)) / .40);
    const target = speech || this.hold > 0 ? 1 : floor + (1 - floor) * Math.min(1, mix * mix);
    if (this.hold > 0) --this.hold;
    const start = this.gain;
    const next = this.gain = target >= start ? target : start + (target - start) * (max ? .22 : .16);
    if (next === 1 && start === 1) return;
    const ramp = next > start ? 48 : 480;
    const slope = (next - start) / ramp;
    for (let k = 0; k < ramp; k++) this.frame[k] *= start + (k + 1) * slope;
    if (next !== 1) for (let k = ramp; k < 480; k++) this.frame[k] *= next;
  }
  process(inputs, outputs) {
    if (this.stopped) return false;
    const input = inputs[0][0], output = outputs[0][0];
    if (this.muted || !input) { output.fill(0); return true; }
    const frame = this.frame;
    let j = this.index;
    for (let i = 0; i < output.length; i++) {
      output[i] = Math.max(-1, Math.min(1, frame[j] / 32768));
      frame[j++] = Math.max(-32768, Math.min(32767, input[i] * 32768));
      if (j === 480) {
        this.expand(this.lib.rnnoise_process_frame(this.denoiser, this.ptr, this.ptr));
        j = 0;
      }
    }
    this.index = j;
    return true;
  }
}
registerProcessor('harmony-rnnoise', HarmonyDenoiser);
