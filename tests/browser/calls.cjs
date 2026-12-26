// Optional local Chrome test. Only the microphones and screen pickers are
// synthetic. Chrome negotiates, sends and decodes the actual WebRTC streams.
const { assert, withServer, invite, unlock, say, call, get, wait, fs, sha } = require('./fixture.cjs')
const { randomBytes } = require('node:crypto')

const names = ['Cass', 'Milo', 'Ivy', 'Orbit']

const { args, primeMedia, connected, verifyScreenStereo } = require('./media.cjs')

function checkSignals(device) {
  const sent = device.frames.map(frame => JSON.parse(frame)).filter(m => m.type === 'group-signal')
  assert(sent.length > 0, 'Each participant must send group signals')
  const id = /^[0-9a-f]{32}$/
  for (const m of sent) {
    assert.equal(Object.keys(m).sort().join(), 'call,data,group,to,type')
    assert(id.test(m.call) && id.test(m.to) && /^g[0-9a-f]{32}$/.test(m.group))
    assert.equal(Object.keys(m.data || {}).join(), 'box')
    assert(/^h1\.[A-Za-z0-9_-]{45,}$/.test(m.data.box))
    const bytes = Buffer.from(m.data.box.slice(3), 'base64url').toString('latin1')
    assert(!/a=ice-|candidate:|a=fingerprint|a=sendrecv|v=0\r?\n|"sdp":|"usernameFragment"/.test(bytes),
      'Unexpected cleartext media description')
  }
  return sent.length
}


async function presenting(pages, sender) {
  await Promise.all(pages.map(async p => {
    await p.waitForFunction(self => {
      const live = window.qa.pcs.filter(pc => pc.connectionState === 'connected')
      const track = window.qa.screens.at(-1)?.getVideoTracks()[0]
      const sending = live.flatMap(pc => pc.getSenders()).filter(s =>
        s.track?.kind === 'video' && s.track.readyState === 'live')
      return live.length === 3 && sending.length === (self ? 3 : 0) &&
        sending.every(s => s.track === track) &&
        window.qa.screens.filter(s => s.active).length === Number(self)
    }, p === sender)
    if (p === sender) return p.waitForSelector('#switch')
    await p.waitForFunction(() => {
      const v = document.querySelector('#picture')
      return v?.videoWidth === 1920 && v.videoHeight === 1080 && v.currentTime > 0.15
    }, null, { timeout: 30000 })
    assert(await p.isDisabled('#share'))
    assert(await p.isDisabled('#cast'))
    await p.waitForSelector('#volume input')
  }))
}

// Hold the second chunk so that the server has both a presenter and a
// partially written file while the other participants use the conversation.
async function transferDuringCall(pages, sender) {
  const uploader = pages[3]
  const gid = (await get(uploader, 'me')).groups[0].id
  const data = randomBytes(8 * 1024 ** 2 + 173)
  const filename = 'during-call.bin'
  const route = '**/api/uploads/*'
  let resume, started, chunks = 0
  const paused = new Promise(resolve => { started = resolve })
  const hold = new Promise(resolve => { resume = resolve })
  const all = fn => Promise.all(pages.map(fn))
  await uploader.route(route, async request => {
    if (request.request().method() === 'PATCH' && ++chunks === 2) {
      started()
      await hold
    }
    await request.continue()
  })
  try {
    await uploader.setInputFiles('#files', { name: filename, mimeType: 'application/octet-stream', buffer: data })
    await uploader.click('#send')
    assert(await Promise.race([paused.then(() => true), wait(18000, false, { ref: false })]),
      'Upload did not reach its second chunk')
    await all(p => p.waitForFunction(() => document.querySelector('#attach').disabled &&
      document.querySelectorAll('.gc-member.presenting').length === 1))
    const attempts = await Promise.all(pages.slice(0, 3).map(p =>
      call(p, 'uploads', 'POST', { peer: gid, name: 'encrypted.bin', type: 'application/octet-stream', size: 1024 })))
    assert.deepEqual(attempts.map(r => r.status), [409, 409, 409])
    await say(pages[2], 'I can see the screen and the upload')
    await all(p => p.locator('article .text', { hasText: 'I can see the screen' }).waitFor())
    await presenting(pages, sender)
    // Require actual packet and frame progress while both slots are taken.
    await all(p => p.waitForFunction(async self => {
      const pcs = window.qa.pcs.filter(pc => pc.connectionState === 'connected')
      if (pcs.length !== 3) return false
      const seen = window.qa.mediaSamples ||= new Map()
      let audio = 0, video = 0
      for (const pc of pcs) {
        const rows = [...(await pc.getStats()).values()].filter(r => r.type === 'inbound-rtp')
        const first = seen.get(pc)
        if (!first) { seen.set(pc, rows); continue }
        const moving = (kind, field) => rows.some(r => r.kind === kind &&
          r[field] > (first.find(t => t.id === r.id)?.[field] ?? 0))
        if (moving('audio', 'bytesReceived')) audio++
        if (moving('video', 'framesDecoded')) video++
      }
      return audio === 3 && video === (self ? 0 : 1)
    }, p === sender, { timeout: 15000, polling: 250 }))
  } finally {
    resume()
  }
  await all(p => p.locator('article .file-row', { hasText: filename }).waitFor())
  await uploader.unroute(route)
  assert.equal(chunks, 3)
  await all(p => p.waitForFunction(() => !document.querySelector('#attach').disabled))
  await Promise.all(pages.slice(0, 3).map(async p => {
    const pending = p.waitForEvent('download')
    await p.locator('article .file-row', { hasText: filename }).locator('a').click()
    const download = await pending
    assert.equal(await download.failure(), null)
    assert.equal(sha(fs.readFileSync(await download.path())), sha(data))
    await download.delete()
  }))
  await presenting(pages, sender)
  console.log('PASS simultaneous screen share, voice, chat and file delivery, all three competing uploads refused')
}

async function run({ base, join, devices }) {
  assert(/^http:\/\/127\.0\.0\.1:\d+$/.test(base), 'This test requires a loopback server')
  const pages = []
  for (const [i, name] of names.entries()) {
    const { p } = await join(name, i ? await invite(pages[0]) : undefined)
    await primeMedia(p, i, true)
    pages.push(p)
  }
  const [a, b, c, d] = pages
  await a.waitForFunction(() => document.querySelectorAll('#people .person').length === 3)
  await a.click('#new-group-shortcut')
  for (const row of await a.locator('[data-pick]').all()) await row.click()
  await a.click('#create-group')
  await Promise.all(pages.map(p => p.click('.group-person')))
  await say(a, 'Ready for the call?')
  await Promise.all(pages.map(p => p.waitForSelector('article .text')))

  await d.click('#settings')
  await d.click('#edit-profile')
  await d.waitForSelector('#profile-editor')
  await a.click('#phone')
  await Promise.all([b, c, d].map(p => p.waitForSelector('#answer')))
  for (const p of [b, c, d]) assert.equal(await p.evaluate(() => window.qa.mics.length), 0)
  await Promise.all([b.click('#answer'), c.click('#answer'), d.click('#dismiss-call')])
  assert(await d.isVisible('#profile-editor'))
  assert(!await d.isVisible('#dialog-call'))
  await d.click('#close')
  await connected([a, b, c])
  assert.equal(await d.evaluate(() => window.qa.mics.length), 0)
  await d.click('#group-live .join-now')
  await connected(pages)
  for (const p of pages) assert(await p.isDisabled('#phone'))
  for (const [p, button] of [[a, '#mic'], [b, '#deafen']]) {
    await p.click(button)
    await p.waitForFunction(() => window.qa.mics.at(-1)?.enabled === false)
    await p.click(button)
    await p.waitForFunction(() => window.qa.mics.at(-1)?.enabled === true)
  }
  console.log('PASS consent, late join, 12 voice paths, mute and deafen')

  await Promise.all([a, b].map(async p => {
    await p.click('#share')
    await p.waitForFunction(() => !!window.qa.pick)
  }))
  await Promise.all([a, b].map(p => p.evaluate(() => window.qa.pick())))
  await Promise.all(pages.map(p => p.waitForFunction(() =>
    document.querySelectorAll('.gc-member.presenting').length === 1)))
  const winners = await Promise.all(pages.map(p => p.isVisible('#switch')))
  assert.equal(winners.filter(Boolean).length, 1)
  const winner = pages[winners.indexOf(true)]
  assert(winner === a || winner === b)
  await presenting(pages, winner)
  await Promise.all(pages.filter(p => p !== winner).map(verifyScreenStereo))
  await transferDuringCall(pages, winner)
  const size = d.viewportSize()
  await d.setViewportSize({ width: 390, height: 844 })
  await d.click('#shrink')
  assert(!await d.isVisible('#picture'))
  await d.click('#shrink')
  await d.waitForSelector('#picture')
  await d.setViewportSize(size)
  await winner.click('#switch')
  await winner.waitForFunction(() => window.qa.screens.length === 2 &&
    !window.qa.screens[0].active && window.qa.screens[1].active)
  await presenting(pages, winner)
  await Promise.all(pages.filter(p => p !== winner).map(verifyScreenStereo))
  await winner.click('#share')
  await Promise.all(pages.map(p => p.waitForFunction(() =>
    !document.querySelector('.gc-member.presenting') && !document.querySelector('#share').disabled)))
  await c.click('#share')
  await presenting(pages, c)
  await Promise.all([a, b, d].map(verifyScreenStereo))
  console.log('PASS single presenter, 1080p and decoded stereo on three viewers, switch and handoff')

  await c.reload()
  await connected([a, b, d])
  for (const p of [a, b, d]) assert(!await p.isDisabled('#share'))
  await unlock(c, devices[2].pw)
  await c.click('.group-person')
  await c.click('#group-live .join-now')
  await connected(pages)
  for (const p of [d, c, b, a]) {
    await p.click('#end')
    await p.waitForSelector('#stage', { state: 'hidden' })
    await p.waitForFunction(() => window.qa.pcs.every(pc => pc.connectionState === 'closed') &&
      window.qa.screens.every(s => !s.active) && window.qa.mics.every(t => t.readyState === 'ended'))
  }
  await Promise.all(pages.map(p => p.waitForSelector('#group-live', { state: 'hidden' })))
  const frames = devices.map(checkSignals).reduce((a, b) => a + b)
  assert(frames > 24, 'Expected group signaling from all four members')
  console.log('PASS presenter disconnect, rejoin, media cleanup and', frames, 'encrypted signals')
}

withServer(run, { args }).catch(error => {
  console.error(String(error.stack || error).replace(/#invite=[a-f0-9]+/gi, '#invite=[redacted]'))
  process.exitCode = 1
})
