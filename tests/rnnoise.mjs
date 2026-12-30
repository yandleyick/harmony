// Offline regression tests run the shipped WebAssembly and processor, with
// deterministic synthetic samples and no access to microphone devices.
import {test} from 'node:test';
import assert from 'node:assert/strict';
import {readFile} from 'node:fs/promises';
import {createHash} from 'node:crypto';
let Processor;
globalThis.sampleRate = 48000;
globalThis.AudioWorkletProcessor = class {
  constructor() {
    this.port = { postMessage: msg => {this.message = msg;}, close() {} };
  }
};
globalThis.registerProcessor = (id, type) => {
  assert.equal(id, 'harmony-rnnoise');
  Processor = type;
};
await import('../web/rnnoise-worklet.js');
const binary = await readFile(new URL('../web/rnnoise.wasm',import.meta.url));
const module = await WebAssembly.compile(binary);

function start(muted=false) {
  const p=new Processor({processorOptions:{module,muted}});
  assert.equal(p.message,'ready');
  return p;
}
function run(p, input, block=128) {
  const out = new Float32Array(input.length);
  for(let i=0; i<input.length; i+=block) {
    const src = input.subarray(i,i+block), dest=out.subarray(i,i+block);
    assert.equal(p.process([[src]], [[dest]]), true);
  }
  return out;
}
const send = (p, data) => p.port.onmessage({data});
function noise(n) {
  let x=103;
  return Float32Array.from({length:n}, () => { x=(Math.imul(x,1664525)+1013904223)>>>0; return (x/2**32-.5)*.1; });
}
const rms = samples => Math.sqrt(samples.reduce((sum,n) => sum+n*n,0) / samples.length);
test('same-origin RNNoise binary matches the pinned runtime hash',async () => {
  const source = await readFile(new URL('../web/noise.js',import.meta.url),'utf8');
  assert.ok(source.includes(createHash('sha256').update(binary).digest('hex')));
  assert.ok(source.includes('bytes.byteLength !== '+binary.length));
});
test('real RNNoise suppresses sustained background noise and survives different render blocks', () => {
  const input=noise(48000*3);
  const p=start(), q=start();
  const a=run(p,input,128), b=run(q,input,203);
  assert.deepEqual(a,b);
  assert.ok(a.every(n=>Number.isFinite(n)&&Math.abs(n)<=1));
  assert.ok(a.some(x=>Math.abs(x)>.00001),'processor must not simply zero all samples');
  const attenuation=20*Math.log10(rms(input.subarray(48000))/rms(a.subarray(48000)));
  assert.ok(attenuation>10,'Less than 10 dB of steady white noise suppression');
  send(p,'stop');send(q,'stop');
});
test('muting clears partial frames and buffered audio, then release retires the processor',()=>{
  const p=start();
  run(p,noise(48000+223));
  send(p,'mute');
  assert.ok(run(p,noise(2003)).every(v=>v===0));
  send(p,'unmute');
  assert.ok(run(p,new Float32Array(4800)).every(v=>v===0));
  send(p,'stop');
  assert.equal(p.process([],[]),false);
});
test('an initially muted processor never transmits audio while awaiting unmute',()=>{
  const p=start(true);
  assert.ok(run(p,noise(2400)).every(v=>v===0));
  send(p,'unmute');
  assert.ok(run(p,noise(2400)).some(v=>v!==0));
  send(p,'stop');
});

test('live strength uses the same model, raises suppression and preserves speech onset',()=>{
 const input=noise(48000*10),levels=[];
 for(const strength of ['standard','strong','maximum']){
  const p=start(),model=p.denoiser;
  send(p,{strength});
  const out=run(p,input,203);
  levels.push(rms(out.subarray(48000)));
  assert.ok(out.every(n=>Number.isFinite(n)&&Math.abs(n)<=1));
  assert.equal(p.denoiser,model);
  p.frame.fill(1); p.expand(.98);
  assert.equal(p.gain,1); assert.equal(p.frame[48],1);
  for(let i=0;i<10;i++)p.expand(0);
  assert.equal(p.gain,1,'hang time lost between words');
  send(p,'mute');
  send(p,{strength:'standard'});
  assert.ok(run(p,input.subarray(0,1700)).every(x=>x===0));
  send(p,'stop');
 }
 assert.ok(levels[1]<levels[0]*.75 && levels[2]<levels[1]*.75,JSON.stringify(levels));
 console.log('Synthetic steady noise RMS relative to Standard (dB)',levels.map(r=>Number((20*Math.log10(r/levels[0])).toFixed(2))));
});
