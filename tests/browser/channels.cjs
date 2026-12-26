// Exercise all five server channels with real local WebRTC connections.
const { withServer, assert, invite } = require('./fixture.cjs')
const { args, primeMedia, connected, verifyScreenStereo } = require('./media.cjs')

const phone = { isMobile: true, hasTouch: true, viewport: { width: 390, height: 800 } }
const channel = n => '#voice-rooms [data-voice="voice-' + n + '"]'
const each = (pages, fn) => Promise.all(pages.map(fn))

async function directory(p) {
  if (await p.isVisible(channel(1))) return
  if (!await p.isVisible('#server-tab') && await p.isVisible('#back')) await p.click('#back')
  if (!await p.isVisible(channel(1))) await p.click('#server-tab')
  await p.waitForSelector(channel(1))
}

async function enter(p, n) {
  await directory(p)
  await p.click(channel(n))
  await p.waitForFunction(id => !!document.querySelector('[data-voice-leave="voice-' + id + '"]') &&
    document.querySelector('#mic')?.disabled === false, n)
}

async function leave(p) {
  await p.click('#end')
  await p.waitForSelector('#stage', { state: 'hidden' })
  await p.waitForFunction(() => window.qa.pcs.every(pc => pc.connectionState === 'closed') &&
    window.qa.mics.every(track => track.readyState === 'ended') &&
    window.qa.screens.every(stream => stream.getTracks().every(track => track.readyState === 'ended')))
}

async function silent(p) {
  assert(await p.evaluate(() => !window.qa.rang && !window.qa.mics.length && !window.qa.pcs.length &&
    !window.qa.screens.length && document.querySelector('#stage').hidden))
}

async function watch(p) {
  await p.waitForFunction(async () => {
    const v = document.querySelector('#picture')
    if (!v || v.videoWidth !== 1920 || v.videoHeight !== 1080 || v.currentTime < 0.1) return false
    for (const pc of window.qa.pcs.filter(pc => pc.connectionState === 'connected')) {
      const stats = [...(await pc.getStats()).values()]
      if (stats.some(r => r.type === 'inbound-rtp' && r.kind === 'video' &&
        r.frameWidth === 1920 && r.frameHeight === 1080 && r.framesDecoded > 0)) return true
    }
    return false
  }, null, { timeout: 30000, polling: 200 })
  assert(await p.isDisabled('#share'))
}

async function noScreen(p) {
  await p.waitForFunction(() => document.querySelector('#screen')?.hidden &&
    !document.querySelector('#picture')?.srcObject)
}

function privateSignals(device, group, allowed) {
  for (const [frames, peer] of [[device.frames, 'to'], [device.socket, 'from']]) {
    const signals = frames.map(frame => JSON.parse(frame)).filter(m => m.type === 'group-signal')
    assert(signals.length > 0, 'Expected signaling in both directions')
    for (const event of signals) {
      assert.equal(event.group, group)
      assert(allowed.has(event[peer]) && event[peer] !== device.id)
      assert.equal(Object.keys(event.data || {}).join(), 'box')
      assert(/^h1\.[A-Za-z0-9_-]{45,}$/.test(event.data.box))
    }
  }
}

withServer(async ({ join, devices }) => {
  const pages = []
  for (const [index, name] of ['Mina', 'Theo', 'Kai', 'Finn', 'Nia', 'June'].entries()) {
    const link = index === 0 ? undefined : await invite(pages[0])
    const { p } = await join(name, link, index === 3 ? phone : {})
    await primeMedia(p, index)
    pages.push(p)
  }
  const [a, b, c, d, e, f] = pages, main = [a, b, c, d], side = [e, f]
  await each(pages, async p => {
    await directory(p)
    assert.deepEqual(await p.locator('#voice-rooms [data-voice]').evaluateAll(nodes => nodes.map(n => n.dataset.voice)),
      ['voice-1', 'voice-2', 'voice-3', 'voice-4', 'voice-5'])
    await silent(p)
  })
  await each(pages.slice(0, 5), (p, i) => enter(p, i + 1))
  await f.waitForFunction(() => document.querySelector('#voice-total').textContent === '5 / 20' &&
    [...document.querySelectorAll('#voice-rooms .voice-join small')].every(el => el.textContent === '1/4'))
  await silent(f)
  console.log('PASS all five channels occupied at once, observer remains silent with no media access')

  for (const p of [b, c, d]) await enter(p, 1)
  await connected(main)
  await f.waitForSelector(channel(1) + ':disabled')
  await silent(f)
  await enter(e, 2)
  await enter(f, 2)
  await connected(side)
  await a.waitForFunction(() => document.querySelector('#voice-total').textContent === '6 / 20')
  for (const [index, device] of devices.entries()) {
    const room = index < 4 ? 'voice-1' : 'voice-2'
    const members = index < 4 ? devices.slice(0, 4) : devices.slice(4)
    privateSignals(device, room, new Set(members.map(d => d.id)))
  }
  console.log('PASS four-person limit, two simultaneous rooms, fourteen inbound audio paths and private signaling')

  const badge = '[data-uid="' + devices[2].id + '"] .gc-muted'
  await c.click('#mic')
  await b.waitForSelector(badge + '[title="Muted"]')
  await c.click('#deafen')
  await b.waitForSelector(badge + '[title="Deafened"]')
  await c.click('#deafen')
  await b.waitForSelector(badge + '[title="Muted"]')
  await c.waitForFunction(() => !window.qa.mics.at(-1).enabled)
  await a.click('#share')
  await each(main.slice(1), watch)
  await each(main.slice(1), verifyScreenStereo)
  await each(side, async p => {
    await noScreen(p)
    await p.waitForSelector('#share:disabled')
    assert(await p.evaluate(async () => {
      for (const pc of window.qa.pcs.filter(pc => pc.connectionState === 'connected')) {
        const rows = [...(await pc.getStats()).values()]
        if (rows.some(r => r.type === 'inbound-rtp' && r.kind === 'video' && r.framesDecoded > 0)) return false
      }
      return true
    }))
  })
  for (const p of [b, d]) {
    assert(await p.evaluate(() => ['#stage', '#callbuttons', '#gc-members'].every(selector => {
      const el = document.querySelector(selector), r = el.getBoundingClientRect()
      return el.scrollWidth <= el.clientWidth + 1 && r.left >= -1 && r.right <= innerWidth + 1
    })), 'Voice controls overflow the viewport')
  }
  await a.click('#share')
  await each(main, noScreen)
  await e.click('#share:enabled')
  await watch(f)
  await verifyScreenStereo(f)
  await each(main, noScreen)
  console.log('PASS one presenter across channels, 1080p and decoded stereo on three viewers, mobile controls and handoff')

  await leave(e)
  await connected([f])
  await noScreen(f)
  await enter(c, 2)
  await connected([c, f])
  await connected([a, b, d])
  await f.waitForSelector(badge + '[title="Muted"]')
  await enter(c, 1)
  await connected(main)
  await connected([f])
  await b.waitForSelector(badge + '[title="Muted"]')
  assert(await c.evaluate(() => window.qa.mics.slice(0, -1).every(t => t.readyState === 'ended') &&
    !window.qa.mics.at(-1).enabled && window.qa.mics.at(-1).readyState === 'live'))
  await leave(d)
  await connected([a, b, c])
  await enter(e, 1)
  await connected([a, b, c, e])
  await each([a, b, c, e, f], leave)
  await a.waitForFunction(() => document.querySelector('#voice-total').textContent === '0 / 20')
  for (const p of pages) assert(!await p.evaluate(() => window.qa.rang))
  console.log('PASS muted channel moves, presenter departure, seat reuse, media teardown and no ringing')
}, { args }).catch(error => { console.error(error.message); process.exitCode = 1 })
