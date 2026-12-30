// Real local WebRTC and Web Audio. Only the capture devices and accounts are synthetic.
const { withServer, assert, invite, chat, unlock, wait, path } = require('./fixture.cjs')
const { args, primeMedia, connected, verifyScreenStereo } = require('./media.cjs')

const each = (pages, fn) => Promise.all(pages.map(fn))
const shots = process.env.HARMONY_TEST_NOISE_SHOTS
const switchState = (p, status, place = 'call') => p.waitForSelector(
  '#noise-' + place + '[role=switch][aria-checked="' + (status !== 'off') + '"][data-status="' + status + '"]')

async function snapshot(p, name) {
  assert(path.isAbsolute(shots) && !/^[\\/]{2}/.test(shots), 'Use a local capture directory')
  await p.waitForSelector('#toast', { state: 'hidden' })
  await p.mouse.move(0, 0)
  await wait(350)
  assert.equal(await p.locator('#signin:visible,#toast:visible,#password:visible,#link:visible').count(), 0)
  await p.screenshot({ path: path.join(shots, name + '.png') })
}

async function singleSpeaker(pages, mode) {
  const level = (p, value) => p.evaluate(value => {
    const q = window.qa
    q.tones.get(q.mics.at(-1)).gain.gain.value = value
  }, value)
  const others = pages.filter((_, i) => i !== 1)
  await each(others, p => level(p, 0))
  try {
    await pages[0].waitForFunction(() => {
      const rows = document.querySelectorAll('.gc-member.speaking')
      return rows.length === 1 && rows[0] !== document.querySelector('.gc-member')
    })
    await snapshot(pages[0], mode + '-active')
  } finally {
    await each(others, p => level(p, 0.12))
  }
}

// Hold references for teardown assertions, including a processor that is replaced
// before we see its output on a sender. Never substitute a fake audio processor.
function watchAudio() {
  const audit = window.audioAudit = { contexts: [], outputs: [], worklets: [], meters: new Map(), errors: 0 }
  window.AudioContext = class extends AudioContext {
    constructor(...options) {
      super(...options)
      audit.contexts.push(this)
    }
    createMediaStreamDestination() {
      const dest = super.createMediaStreamDestination()
      if (this !== window.qa?.generator) audit.outputs.push(...dest.stream.getTracks())
      return dest
    }
    createMediaStreamSource(stream) {
      const source = super.createMediaStreamSource(stream)
      if (this === window.qa?.generator) return source
      const connect = source.connect.bind(source), disconnect = source.disconnect.bind(source)
      source.connect = (node, ...ports) => {
        const result = connect(node, ...ports)
        if (node instanceof AnalyserNode) audit.meters.set(source, stream.getAudioTracks()[0])
        return result
      }
      source.disconnect = (...ports) => {
        audit.meters.delete(source)
        return disconnect(...ports)
      }
      return source
    }
  }
  window.AudioWorkletNode = class extends AudioWorkletNode {
    constructor(...options) {
      super(...options)
      audit.worklets.push(this)
      this.addEventListener('processorerror', () => { audit.errors++ })
    }
  }
}

async function settings(p, status, changeTo) {
  await p.click('#settings')
  await switchState(p, status, 'settings')
  if (shots && status === 'active') await snapshot(p, 'settings')
  if (changeTo) {
    await p.click('#noise-settings')
    await switchState(p, changeTo, 'settings')
  }
  await p.click('#close')
}

async function rememberCall(p, peers) {
  await p.waitForFunction(n => window.qa.pcs.filter(pc => pc.connectionState === 'connected').length === n &&
    window.qa.mics.at(-1)?.readyState === 'live', peers, { timeout: 30000 })
  await p.evaluate(() => {
    const q = window.qa
    q.call = { raw: q.mics.at(-1), pcs: q.pcs.filter(pc => pc.connectionState === 'connected') }
  })
}

// The sender slots are fixed in both calls.js and group-rtc.js. Test identity of
// the actual tracks, not just the visible labels, across every outgoing connection.
async function tracks(p, active, muted = false) {
  await switchState(p, active ? 'active' : 'off')
  await p.waitForFunction(({ active, muted }) => {
    const q = window.qa, { raw, pcs, share } = q.call
    if (raw !== q.mics.at(-1) || raw.readyState !== 'live' || raw.enabled === muted) return false
    const voice = pcs[0].getTransceivers()[0]?.sender.track
    if (!voice || voice.kind !== 'audio' || voice.readyState !== 'live' || voice.enabled === muted ||
        (voice !== raw) !== active) return false
    const audit = window.audioAudit
    const outputs = audit.outputs.filter(t => t.readyState === 'live')
    if (active ? outputs.length !== 1 || outputs[0] !== voice : outputs.length) return false
    const meters = [...audit.meters.values()]
    const inputs = [raw, voice, ...pcs.map(pc => pc.getTransceivers()[0].receiver.track)]
    if (new Set(meters).size !== meters.length || !meters.every(t => inputs.includes(t))) return false
    if (meters.filter(t => t === raw || t === voice).length > 1) return false
    if (new Set([...audit.meters.keys()].map(source => source.context)).size > 1) return false
    if (share && (q.screens.at(-1) !== share || share.getTracks().some(t => !t.enabled || t.readyState !== 'live'))) return false
    return pcs.every(pc => {
      const [mic, video, sound] = pc.getTransceivers().map(t => t.sender.track)
      return pc.connectionState === 'connected' && mic === voice &&
        (!share || (video === share.getVideoTracks()[0] && sound === share.getAudioTracks()[0] && sound !== mic))
    })
  }, { active, muted })
}

async function speaking(pages, id, mode, on) {
  await each(pages, async (p, i) => {
    const selectors = mode === 'direct' ? [i ? '#peericon' : '#selficon'] :
      mode === 'channel' ? ['.gc-member', '.channel-users button'] : ['.gc-member']
    await p.waitForFunction(({ id, selectors, on }) => selectors.every(selector => {
      const el = document.querySelector(selector + '[data-speaker="' + id + '"]')
      const avatar = el?.querySelector('.avatar')
      if (!avatar || el.classList.contains('speaking') !== on) return false
      const ring = getComputedStyle(avatar, '::after')
      return on ? ring.opacity === '1' && ring.borderTopColor === 'rgb(210, 119, 255)' && ring.boxShadow !== 'none'
        : ring.opacity === '0'
    }), { id, selectors, on })
  })
}

// Read the raw and actual WebRTC sender tracks with the synthetic source's own
// audio clock. The sweep avoids treating a correctly suppressed steady tone as
// a dead output. This is a signal-flow check, not a perceptual quality score.
async function processedSignal(p) {
  const levels = await p.evaluate(async () => {
    const q = window.qa, { raw, pcs } = q.call, ctx = q.generator
    const processed = pcs[0].getTransceivers()[0].sender.track
    const taps = [raw, processed].map(track => {
      const source = ctx.createMediaStreamSource(new MediaStream([track]))
      const meter = ctx.createAnalyser()
      source.connect(meter)
      const data = new Float32Array(meter.fftSize)
      return {
        read() {
          meter.getFloatTimeDomainData(data)
          return Math.sqrt(data.reduce((sum, x) => sum + x * x, 0) / data.length)
        },
        close() { source.disconnect(); meter.disconnect() }
      }
    })
    const { wave } = q.tones.get(raw)
    const start = ctx.currentTime, original = wave.frequency.value
    const result = { input: 0, output: 0, difference: 0 }
    try {
      wave.type = 'sawtooth'
      wave.frequency.setValueAtTime(original, start)
      wave.frequency.linearRampToValueAtTime(243, start + 0.4)
      wave.frequency.linearRampToValueAtTime(128, start + 0.9)
      for (let i = 0; i < 36; i++) {
        await new Promise(resolve => setTimeout(resolve, 30))
        const [input, output] = taps.map(tap => tap.read())
        result.input = Math.max(result.input, input)
        result.output = Math.max(result.output, output)
        if (i > 6) result.difference = Math.max(result.difference, Math.abs(input - output))
      }
    } finally {
      wave.frequency.cancelScheduledValues(start)
      wave.frequency.value = original
      wave.type = 'sine'
      taps.forEach(tap => tap.close())
    }
    return result
  })
  assert(levels.input > 0.01 && levels.output > 1e-7 && levels.difference > 0.001,
    'Expected a live processed signal distinct from the raw input: ' + JSON.stringify(levels))
  console.log('PASS synthetic sweep through RNNoise, peak input/output RMS', levels.input, levels.output)
}

async function screenProgress(viewer) {
  await viewer.waitForSelector('#volume input')
  await viewer.waitForFunction(async () => {
    const q = window.qa
    const video = document.querySelector('#picture')
    if (!video?.videoWidth) return false
    for (const pc of q.pcs.filter(pc => pc.connectionState === 'connected')) {
      const [, screen, sound] = pc.getTransceivers()
      const rows = [...(await pc.getStats()).values()].filter(s => s.type === 'inbound-rtp')
      const frames = rows.find(s => s.mid === screen.mid)?.framesDecoded
      const bytes = rows.find(s => s.mid === sound.mid)?.bytesReceived
      if (!frames || !bytes) continue
      const last = q.progress
      if (!last || last.pc !== pc) q.progress = { pc, frames, bytes }
      else if (frames > last.frames && bytes > last.bytes) {
        q.progress = { pc, frames, bytes }
        return true
      }
    }
    return false
  }, null, { timeout: 25000, polling: 200 })
}

async function idle(p) {
  await p.waitForSelector('#stage', { state: 'hidden' })
  await p.waitForFunction(() => {
    const q = window.qa, audit = window.audioAudit
    return q.pcs.every(pc => pc.connectionState === 'closed') &&
      q.mics.concat(audit.outputs).every(t => t.readyState === 'ended') &&
      q.screens.every(s => !s.active) && audit.contexts.every(c => c === q.generator || c.state === 'closed') &&
      !audit.meters.size && !document.querySelector('[data-speaker].speaking')
  })
  assert.equal(await p.evaluate(() => window.audioAudit.errors), 0, 'An audio worklet threw an error')
  assert(await p.evaluate(async () => {
    for (const { wave, other } of window.qa.tones.values()) { wave.stop(); other?.stop() }
    window.qa.tones.clear()
    await window.qa.generator?.close()
    return window.audioAudit.contexts.every(c => c.state === 'closed')
  }), 'An audio context remained open after the synthetic generator closed')
}

async function interruptedLoad(p, fail) {
  // Delay a single model fetch inside the test page. All other requests,
  // including WebRTC signaling, continue to the unmodified loopback server.
  await p.evaluate(fail => {
    const q = window.qa, fetch = window.fetch
    window.fetch = async (url, options) => {
      if (!String(url).endsWith('/rnnoise.wasm')) return fetch(url, options)
      window.fetch = fetch
      q.modelCredentials = options?.credentials
      if (fail) return new Response('Synthetic unavailable model', { status: 503 })
      await new Promise(resolve => { q.resumeModel = resolve })
      return fetch(url, options)
    }
    q.restoreFetch = () => { window.fetch = fetch; q.resumeModel?.() }
  }, fail)
  try {
    await p.click('#noise-call')
    await switchState(p, fail ? 'unavailable' : 'loading')
    assert.equal(await p.evaluate(() => window.qa.modelCredentials), 'omit')
    assert(await p.evaluate(() => window.qa.call.pcs.every(pc => {
      const track = pc.getTransceivers()[0].sender.track
      return track === window.qa.call.raw && !track.enabled && track.readyState === 'live'
    })), 'A pending or failed model must keep the current muted microphone')
    await p.click('#noise-call')
    await tracks(p, false, true)
  } finally {
    await p.evaluate(() => window.qa.restoreFetch())
  }
}

async function exercise(pages, ownerId, mode) {
  const [a, b] = pages
  await rememberCall(a, pages.length - 1)
  if (mode === 'group') {
    await tracks(a, true) // Restored setting should apply to the next microphone.
    if (shots) await singleSpeaker(pages, mode)
    await settings(a, 'active', 'off')
  }
  await tracks(a, false)
  if (mode === 'direct') {
    assert(await a.evaluate(() => !window.audioAudit.worklets.length &&
      !performance.getEntriesByType('resource').some(r => /[.]wasm($|[?])/.test(r.name))),
    'RNNoise loaded before opt-in')
  }
  await speaking(pages, ownerId, mode, true)
  if (shots) await snapshot(b, mode)
  if (mode !== 'channel') {
    await a.click('#share')
    await a.waitForSelector('#switch')
    await a.evaluate(() => { window.qa.call.share = window.qa.screens.at(-1) })
    await screenProgress(b)
    if (shots && mode === 'group') {
      const size = b.viewportSize()
      await b.setViewportSize({ width: 390, height: 800 })
      await snapshot(b, 'group-mobile')
      await b.setViewportSize(size)
    }
    // Leave the mic enabled but silent. The live system sound and the other
    // members' voices must not keep this member's speaking indicator lit.
    await a.evaluate(() => { window.qa.tones.get(window.qa.call.raw).gain.gain.value = 0 })
    await speaking(pages, ownerId, mode, false)
    await screenProgress(b)
    await a.evaluate(() => { window.qa.tones.get(window.qa.call.raw).gain.gain.value = 0.12 })
    await speaking(pages, ownerId, mode, true)
  }
  await a.click('#mic')
  await tracks(a, false, true)
  await speaking(pages, ownerId, mode, false)
  if (mode !== 'group') await interruptedLoad(a, mode === 'channel')
  await a.click('#noise-call')
  await tracks(a, true, true)
  if (mode !== 'channel') {
    await screenProgress(b)
    await verifyScreenStereo(b)
  }
  await wait(450)
  await speaking(pages, ownerId, mode, false)
  await a.click('#noise-call')
  await tracks(a, false, true)
  await a.click('#mic')
  await tracks(a, false)
  await speaking(pages, ownerId, mode, true)
  await a.click('#noise-call')
  await tracks(a, true)
  if (mode === 'direct') {
    await a.click('#settings')
    await switchState(a, 'active', 'settings')
    const live = await a.evaluateHandle(() => window.qa.call.pcs[0].getSenders()[0].track)
    for (const value of ['strong', 'maximum', 'standard']) {
      await a.selectOption('#noise-strength', value)
      await a.click('#close')
      await tracks(a, true)
      await a.click('#settings')
      assert.equal(await a.inputValue('#noise-strength'), value)
      assert.equal(await a.evaluate(old => window.qa.call.pcs[0].getSenders()[0].track === old, live), true)
    }
    await live.dispose()
    await a.click('#close')
  }
  await a.click('#deafen')
  await tracks(a, true, true)
  await a.click('#deafen')
  await tracks(a, true)
  if (shots && mode === 'channel') await singleSpeaker(pages, mode)
  if (mode !== 'channel') await screenProgress(b)
  if (mode === 'direct') {
    await processedSignal(a)
    await a.evaluate(() => {
      const raw = window.qa.call.raw
      raw.stop()
      // Track.stop() alone does not dispatch the device-removal event.
      raw.dispatchEvent(new Event('ended'))
    })
    await a.waitForFunction(() => window.audioAudit.outputs.every(t => t.readyState === 'ended') &&
      window.qa.call.pcs.every(pc => !pc.getTransceivers()[0].sender.track))
    await a.click('#mic')
    await a.waitForFunction(() => window.qa.mics.length === 2)
    await a.evaluate(() => { window.qa.call.raw = window.qa.mics.at(-1) })
    await tracks(a, true)
  }
  assert(await a.evaluate(() => window.audioAudit.worklets.length > 0))
  await a.click('#end')
  if (mode !== 'direct') {
    for (const p of pages.slice(1)) await p.click('#end')
  }
  await each(pages, idle)
  console.log('PASS', mode, 'speaking indicators, filtered and raw senders, mute, deafen and resource cleanup')
}

withServer(async ({ join }) => {
  const owner = await join('Reed'), a = owner.p
  const other = await join('Nina', await invite(a)), b = other.p
  const third = await join('Miles', await invite(a)), c = third.p
  const pages = [a, b, c]
  await each(pages, async (p, i) => {
    await primeMedia(p, i)
    await p.addInitScript(watchAudio)
    await p.evaluate(watchAudio)
  })
  await settings(a, 'off')
  await chat(a, other.id)
  await a.evaluate(() => { window.qa.shareRate = 60 })
  await a.click('#phone')
  await b.waitForSelector('#answer')
  const animation = () => b.evaluate(() => getComputedStyle(document.querySelector('#peericon'), '::before').animationName)
  assert.equal(await animation(), 'harmony-call-pulse')
  await b.emulateMedia({ reducedMotion: 'reduce' })
  assert.equal(await animation(), 'none')
  await b.emulateMedia({ reducedMotion: 'no-preference' })
  await b.click('#answer')
  await exercise([a, b], owner.id, 'direct')
  await a.reload()
  await unlock(a, owner.pw)
  await settings(a, 'ready')
  assert.equal(await a.evaluate(() => window.qa.mics.length), 0)
  await settings(b, 'off')
  await a.click('#new-group-shortcut')
  for (const row of await a.locator('[data-pick]').all()) await row.click()
  await a.click('#create-group')
  await each(pages, p => p.click('.group-person'))
  await a.click('#phone')
  await each([b, c], p => p.click('#answer'))
  await connected(pages)
  await exercise(pages, owner.id, 'group')
  await settings(a, 'ready', 'off')
  await a.reload()
  await unlock(a, owner.pw)
  await settings(a, 'off')
  await each([a, b], async p => {
    const room = '#voice-rooms [data-voice="voice-1"]'
    if (!await p.isVisible(room)) await p.click('#server-tab')
    await p.click(room)
    await p.waitForSelector('#mic:enabled')
  })
  await connected([a, b])
  await exercise([a, b], owner.id, 'channel')
  console.log('PASS saved preference, separate profiles, screen and system audio continuity and microphone recovery')
}, { args }).catch(error => { console.error(error.message); process.exitCode = 1 })
