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
    this.reset(muted);
    this.port.onmessage = ({data}) => {
      if (data === 'stop') {
        this.reset(true);
        library.free(this.ptr);
        this.stopped = true;
        this.port.close();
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
    this.denoiser = muted ? 0 : this.lib.rnnoise_create(0);
    if (!muted && !this.denoiser) throw new Error('RNNoise could not start');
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
        this.lib.rnnoise_process_frame(this.denoiser, this.ptr, this.ptr);
        j = 0;
      }
    }
    this.index = j;
    return true;
  }
}
registerProcessor('harmony-rnnoise', HarmonyDenoiser);
