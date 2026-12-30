// Only synthetic test tones and a canvas enter this loopback WebRTC test.
// The browser's real display picker is never called.
const { assert, withServer, invite, chat, call } = require('./fixture.cjs')
const { args, primeMedia, connected, verifyScreenStereo } = require('./media.cjs')

function tabPicker() {
  const qa = window.qa
  const synthetic = navigator.mediaDevices.getDisplayMedia
  qa.source = 'browser'
  qa.captures = []
  qa.videoSent = false
  qa.playback = []
  window.Audio = new Proxy(window.Audio, {
    construct(Target, args) {
      const element = new Target(...args)
      qa.playback.push(element)
      return element
    }
  })
  const replace = RTCRtpSender.prototype.replaceTrack
  RTCRtpSender.prototype.replaceTrack = function (track) {
    if (track?.kind === 'video') qa.videoSent = true
    return replace.call(this, track)
  }
  navigator.mediaDevices.getDisplayMedia = async options => {
    // Reuse the existing stereo fixture, which normally checks screen mode.
    const stream = await synthetic({
      video: { width: {ideal:1920}, height: {ideal:1080}, frameRate: {ideal:qa.shareRate} },
      audio: true, systemAudio: 'include'
    })
    const video = stream.getVideoTracks()[0], sound = stream.getAudioTracks()[0]
    const displaySurface = qa.source
    const settings = video.getSettings.bind(video)
    video.getSettings = () => ({ ...settings(), displaySurface })
    if (displaySurface === 'window') {
      const audioSettings = sound.getSettings.bind(sound)
      sound.getSettings = () => ({ ...audioSettings(), displaySurface:'window' })
    }
    qa.captures.push({ video, sound, options })
    return stream
  }
}

async function ready(page) {
  await page.waitForSelector('#share-audio-only:enabled')
  await page.waitForFunction(() => window.qa.pcs.some(pc => pc.connectionState === 'connected'))
}

async function exercise(mode, sender, listeners, peerId, outside) {
  const pages = [sender, ...listeners]
  await Promise.all(pages.map(ready))
  await sender.click('#share-audio-only')
  await sender.waitForFunction(n => {
    const qa = window.qa, capture = qa.captures.at(-1)
    const live = qa.pcs.filter(pc => pc.connectionState === 'connected')
    return capture?.video.readyState === 'ended' && capture.sound.readyState === 'live' &&
      live.length === n && live.every(pc => {
        const [mic, video, audio] = pc.getTransceivers()
        return mic.sender.track?.readyState === 'live' && !video.sender.track &&
          audio.sender.track === capture.sound
      })
  }, listeners.length)
  const options = await sender.evaluate(() => window.qa.captures.at(-1).options)
  assert.equal(options.systemAudio, 'exclude')
  assert.equal(options.windowAudio, 'window')
  assert.equal(options.surfaceSwitching, 'exclude')
  assert.equal(options.selfBrowserSurface, 'exclude')
  assert.equal(options.audio.channelCount.ideal, 2)
  await sender.waitForSelector('#switch')
  await Promise.all(pages.map(async p => {
    await p.waitForSelector('#screen.audio-only')
    assert.match(await p.textContent('#displayinfo'), /audio/i)
    assert(await p.evaluate(() => {
      const picture = document.querySelector('#picture')
      return picture.hidden && !picture.srcObject && !window.qa.videoSent
    }))
    if (p === sender) return
    await p.waitForSelector('#volume input')
    if (mode !== 'direct') {
      assert(await p.isDisabled('#share'))
      assert(await p.isDisabled('#share-audio-only'))
    }
    await verifyScreenStereo(p)
    assert(await p.evaluate(() => {
      const slider = document.querySelector('#volume input')
      slider.value = '0.35'
      slider.dispatchEvent(new Event('input'))
      return window.qa.pcs.some(pc => {
        if (pc.connectionState !== 'connected') return false
        const sound = pc.getTransceivers()[2].receiver.track
        return window.qa.playback.some(el => el.srcObject?.getAudioTracks()[0] === sound &&
          !el.muted && el.volume === .35)
      })
    }))
  }))
  // Switching from a tab to an isolated app window must also discard the
  // picture and release the prior audio track without touching the mic.
  const before = await sender.evaluate(() => {
    window.qa.source = 'window'
    return window.qa.captures.length
  })
  await sender.click('#switch')
  await sender.waitForFunction(count => {
    const qa = window.qa, capture = qa.captures.at(-1)
    return qa.captures.length === count + 1 && qa.captures.at(-2)?.sound.readyState === 'ended' &&
      capture.video.readyState === 'ended' &&
      capture.sound.readyState === 'live' && !qa.videoSent && qa.pcs.filter(pc =>
        pc.connectionState === 'connected').every(pc => pc.getTransceivers()[2].sender.track === capture.sound)
  }, before)
  await sender.evaluate(() => { window.qa.source = 'browser' })
  if (outside) {
    await outside.waitForSelector('#share-audio-only:disabled')
    assert(await outside.isDisabled('#share'))
    assert(!await outside.isVisible('#screen'))
  }
  if (peerId) {
    // A block tears down the pair in both directions, including the current
    // share. The third group member must keep receiving the same source.
    const [other, third] = listeners
    const block = async blocked => {
      const result = await call(sender, 'block', 'POST', {id:peerId, blocked})
      assert.equal(result.status, 200)
    }
    await block(true)
    await Promise.all([sender, other].map(p => p.waitForFunction(n =>
      window.qa.pcs.filter(pc => pc.connectionState !== 'closed').length === n,
      listeners.length - 1)))
    await other.waitForSelector('#screen', {state:'hidden'})
    assert(await sender.isVisible('#screen.audio-only'))
    if (third) await verifyScreenStereo(third)
    await block(false)
    await connected(pages)
    await other.waitForSelector('#screen.audio-only')
    await verifyScreenStereo(other)
    console.log('PASS', mode, 'live block disconnects only that pair, unblock restores media')
  }
  if (mode === 'group') {
    await sender.evaluate(() => {
      const track = window.qa.captures.at(-1).sound
      track.stop()
      track.dispatchEvent(new Event('ended'))
    })
  } else await sender.click('#share')
  await Promise.all(pages.map(async p => {
    await p.waitForSelector('#screen', { state: 'hidden' })
    await p.waitForSelector('#share-audio-only:enabled')
    await p.waitForFunction(() => !window.qa.videoSent && window.qa.pcs
      .filter(pc => pc.connectionState === 'connected').every(pc => {
        const [mic, video, audio] = pc.getTransceivers()
        return mic.sender.track?.readyState === 'live' && !video.sender.track && !audio.sender.track
      }))
  }))
  assert(await sender.evaluate(() => window.qa.captures.every(c =>
    c.video.readyState === 'ended' && c.sound.readyState === 'ended')))
  if (outside) await outside.waitForSelector('#share-audio-only:enabled')
  await sender.click('#end')
  if (mode !== 'direct') for (const p of listeners) await p.click('#end')
  if (outside) await outside.click('#end')
  await Promise.all(pages.map(p => p.waitForSelector('#stage', {state:'hidden'})))
  console.log('PASS', mode, 'audio-only stereo, no video sender or preview, volume and cleanup')
}

withServer(async ({ join }) => {
  const a = (await join('Reed')).p
  const second = await join('Nina', await invite(a)), b = second.p
  const c = (await join('Miles', await invite(a))).p
  const pages = [a, b, c]
  await Promise.all(pages.map(async (p, i) => {
    await primeMedia(p, i)
    await p.evaluate(tabPicker)
  }))
  await chat(a, second.id)
  await a.click('#phone')
  await b.click('#answer')
  await ready(a)
  await a.evaluate(() => { window.qa.source = 'monitor' })
  await a.click('#share-audio-only')
  await a.waitForFunction(() => {
    const capture = window.qa.captures.at(-1)
    return capture?.video.readyState === 'ended' && capture.sound.readyState === 'ended'
  })
  assert(!await a.isVisible('#screen'))
  await a.evaluate(() => { window.qa.source = 'browser' })
  await exercise('direct', a, [b])

  await a.click('#new-group-shortcut')
  for (const row of await a.locator('[data-pick]').all()) await row.click()
  await a.click('#create-group')
  await Promise.all(pages.map(p => p.click('.group-person')))
  await a.click('#phone')
  await Promise.all([b, c].map(p => p.click('#answer')))
  await connected(pages)
  await exercise('group', a, [b, c], second.id)

  for (const p of pages) {
    const room = '#voice-rooms [data-voice="voice-' + (p === c ? 2 : 1) + '"]'
    if (!await p.isVisible(room)) await p.click('#server-tab')
    await p.click(room)
    await p.waitForSelector('#mic:enabled')
  }
  await connected([a, b])
  await exercise('channel', a, [b], second.id, c)
}, { args }).catch(error => { console.error(error.message); process.exitCode = 1 })
