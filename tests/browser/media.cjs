const args = [
  '--use-fake-device-for-media-stream', '--use-fake-ui-for-media-stream',
  '--autoplay-policy=no-user-gesture-required', '--disable-backgrounding-occluded-windows'
]

// This function runs in each browser context, including after a reload.
function syntheticMedia({ index, contest }) {
  const qa = window.qa = { pcs: [], mics: [], screens: [], rang: false, shareRate: 30, tones: new Map() }
  new MutationObserver(records => {
    for (const record of records) for (const node of record.addedNodes) {
      const buttons = '#answer, #decline, #dialog-call'
      if (node.nodeType === 1 && (node.matches(buttons) || node.querySelector(buttons))) qa.rang = true
    }
  }).observe(document, { childList: true, subtree: true })
  const Peer = window.RTCPeerConnection
  window.RTCPeerConnection = class extends Peer {
    constructor(config) {
      if (config?.iceServers?.length || config?.iceTransportPolicy === 'relay') throw Error('Expected a local direct call')
      super(config)
      qa.pcs.push(this)
    }
  }
  let audio
  function tone(hz, right = 0) {
    if (!audio || audio.state === 'closed') audio = new AudioContext({ sampleRate: 48000 })
    qa.generator = audio
    audio.resume()
    const wave = audio.createOscillator(), gain = audio.createGain()
    const dest = audio.createMediaStreamDestination()
    wave.frequency.value = hz
    gain.gain.value = 0.12
    let other
    if (right) {
      const stereo = audio.createChannelMerger(2)
      other = audio.createOscillator()
      other.frequency.value = right
      wave.connect(stereo, 0, 0)
      other.connect(stereo, 0, 1)
      stereo.connect(gain).connect(dest)
      other.start()
    } else wave.connect(gain).connect(dest)
    wave.start()
    const track = dest.stream.getAudioTracks()[0]
    qa.tones.set(track, { wave, other, gain })
    return track
  }
  navigator.mediaDevices.getUserMedia = async options => {
    if (options.video) throw Error('Unexpected camera capture')
    const mic = tone(160 + index * 90)
    qa.mics.push(mic)
    return new MediaStream([mic])
  }
  navigator.mediaDevices.getDisplayMedia = async options => {
    const video = options?.video
    if (video?.width?.ideal !== 1920 || video?.height?.ideal !== 1080 ||
        video?.frameRate?.ideal !== qa.shareRate || !options.audio || options.systemAudio !== 'include') {
      throw Error('Expected 1080p screen capture at ' + qa.shareRate + ' fps with system audio')
    }
    // Both users open the picker before either can win the presenter slot.
    if (contest && index < 2 && !qa.screens.length) await new Promise(resolve => { qa.pick = resolve })
    const canvas = document.createElement('canvas')
    canvas.width = 1920
    canvas.height = 1080
    const g = canvas.getContext('2d')
    const stream = canvas.captureStream(30)
    const draw = () => {
      g.fillStyle = ['#231444', '#542a53', '#0f3b41', '#333153'][index % 4]
      g.fillRect(0, 0, 1920, 1080)
      g.fillStyle = '#fff'
      g.fillRect(40 + (performance.now() / 10) % 1800, 510, 40, 60)
    }
    draw()
    const timer = setInterval(() => stream.active ? draw() : clearInterval(timer), 35)
    // Place the two test signals on separate 48 kHz FFT bins. This also
    // detects a browser that reports two channels but plays a mono mix.
    stream.addTrack(tone(750, 1500))
    qa.screens.push(stream)
    return stream
  }
}

async function primeMedia(page, index, contest = false) {
  const options = { index, contest }
  await page.addInitScript(syntheticMedia, options)
  await page.evaluate(syntheticMedia, options)
}

async function connected(pages) {
  await Promise.all(pages.map(p => p.waitForFunction(async n => {
    if (document.querySelectorAll('.gc-member.connected').length !== n) return false
    const live = window.qa.pcs.filter(pc => pc.connectionState !== 'closed')
    if (live.length !== n - 1) return false
    for (const pc of live) {
      if (pc.connectionState !== 'connected' || pc.getConfiguration().iceServers.length) return false
      const rows = [...(await pc.getStats()).values()]
      if (!rows.some(r => r.type === 'inbound-rtp' && r.kind === 'audio' && r.bytesReceived > 0)) return false
    }
    return true
  }, pages.length, { timeout: 31000, polling: 200 })))
}

async function verifyScreenStereo(p) {
  await p.waitForFunction(() => window.qa.pcs.some(pc => {
    if (pc.connectionState !== 'connected') return false
    const track = pc.getTransceivers()[2]?.receiver.track
    return track?.enabled && !track.muted
  }), null, {timeout:15000})
  await p.evaluate(async () => {
    const track = window.qa.pcs.filter(pc => pc.connectionState === 'connected')
      .map(pc => pc.getTransceivers()[2].receiver.track).find(t => t.enabled && !t.muted)
    const ctx = window.qa.generator
    const input = ctx.createMediaStreamSource(new MediaStream([track]))
    const splitter = ctx.createChannelSplitter(2)
    input.connect(splitter)
    const meters = [0, 1].map(i => {
      const node = ctx.createAnalyser()
      node.fftSize = 4096
      node.smoothingTimeConstant = 0
      splitter.connect(node, i)
      const bins = new Float32Array(node.frequencyBinCount)
      return () => {
        node.getFloatFrequencyData(bins)
        const wanted = bins[i ? 128 : 64], opposite = bins[i ? 64 : 128]
        return wanted > -48 && wanted - opposite > 18
      }
    })
    try {
      let hits = 0
      for (let i = 0; i < 45; i++) {
        await new Promise(resolve => setTimeout(resolve, 100))
        hits = meters.every(read => read()) ? hits + 1 : 0
        if (hits >= 3) return
      }
      throw Error('Screen-share audio was missing, mixed down or reversed')
    } finally {
      input.disconnect()
      splitter.disconnect()
    }
  })
}

module.exports = { args, primeMedia, connected, verifyScreenStereo }
