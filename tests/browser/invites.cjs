// Explicit creation, one-use links and lifetime limits on a fresh server.
const { withServer, assert, call, get, unlock } = require('./fixture.cjs')
const { randomBytes } = require('node:crypto')
const { tmpdir } = require('node:os')
const mobile = { viewport: { width: 375, height: 812 }, isMobile: true, hasTouch: true }
const row = id => '[data-invite-id="' + id + '"]'
const request = (p, method) => p.waitForResponse(r =>
  r.url().endsWith('/api/invites') && r.request().method() === method)

async function counts(p, limit, used, pending) {
  const state = await get(p, 'invites')
  const me = await get(p, 'me')
  assert(me.users.every(u => !('invites' in u || 'invitedBy' in u)))
  for (const snapshot of [state, me.invites]) {
    assert.equal(Object.keys(snapshot).sort().join(), 'accepted,limit,links,pending,remaining')
    assert.deepEqual([snapshot.limit, snapshot.accepted, snapshot.pending, snapshot.remaining],
      [limit, used, pending, limit - used - pending])
    assert.equal(snapshot.links.length, pending)
    assert.equal(new Set(snapshot.links.map(l => l.id)).size, pending)
    for (const link of snapshot.links) {
      assert.equal(Object.keys(link).sort().join(), 'expiresAt,id')
      assert(/^[a-f0-9]{32}$/.test(link.id) && link.expiresAt > Date.now())
    }
  }
}

async function panel(p, limit, used, pending, retained) {
  await p.waitForFunction(({ limit, used, pending, retained }) => {
    const number = id => document.querySelector('#invite-' + id)?.textContent
    return number('remaining') === String(limit - used - pending) &&
      number('pending') === String(pending) && number('accepted') === String(used) &&
      document.querySelectorAll('[data-invite-id]').length === pending &&
      document.querySelectorAll('[data-invite-link]').length === retained &&
      !document.querySelector('[data-invite-cancel]')?.disabled &&
      (limit === used + pending || document.querySelector('#create-invite')?.disabled === false)
  }, { limit, used, pending, retained })
  assert.equal(await p.isVisible('#create-invite'), limit > used + pending)
  assert.equal(await p.isVisible('#create-remaining'), limit - used - pending > 1)
  assert.equal(await p.isVisible('#copy-all'), retained > 1)
  assert.equal(await p.isVisible('#invite-spent'), limit === used)
  await fits(p)
}

async function fits(p) {
  assert(await p.locator('#modal').evaluate(el => {
    const r = el.getBoundingClientRect()
    return r.left >= -1 && r.right <= innerWidth + 1 && r.top >= -1 &&
      r.bottom <= innerHeight + 1 && el.scrollWidth <= el.clientWidth + 1 &&
      [...el.querySelectorAll('button:not([hidden])')].every(b => b.scrollWidth <= b.clientWidth + 1)
  }), 'Invitation dialog overflows the viewport')
}

async function open(p, ...expected) {
  const [r] = await Promise.all([request(p, 'GET'), p.click('#invite')])
  assert(r.ok())
  await panel(p, ...expected)
}

async function create(p, count, ...expected) {
  const before = Date.now()
  const [r] = await Promise.all([request(p, 'POST'), p.click(count === 1 ? '#create-invite' : '#create-remaining')])
  assert(r.ok())
  const result = await r.json()
  assert.equal(new Set(result.invites).size, count)
  assert.equal(result.ids.length, count)
  assert(count === 1 ? result.invite === result.invites[0] : !Object.hasOwn(result, 'invite'))
  assert(result.expiresAt >= before + 86400000 - 1000 && result.expiresAt <= Date.now() + 86400000)
  await panel(p, ...expected)
  const rows = await p.locator('[data-invite-link]').evaluateAll(inputs => inputs.map(el => ({
    id: el.closest('[data-invite-id]').dataset.inviteId, url: el.value, readOnly: el.readOnly
  })))
  for (const [i, item] of rows.entries()) {
    assert(item.readOnly && item.id === result.ids[i] && /^[a-f0-9]{64}$/.test(result.invites[i]))
    assert(item.url === new URL(p.url()).origin + '/#invite=' + result.invites[i])
    assert(result.status.links.some(link => link.id === item.id && link.expiresAt === result.expiresAt))
  }
  return rows
}

async function mockSharing(p) {
  // The synthetic owner never writes a real clipboard or opens a share sheet.
  await p.evaluate(() => {
    window.copied = []
    window.shared = []
    Object.defineProperty(navigator, 'clipboard', { configurable:true, value: {
      async write([item]) {
        window.startedInClick = navigator.userActivation.isActive
        const text = await (await item.getType('text/plain')).text()
        return this.writeText(text)
      },
      async writeText(text) {
        if (window.denyCopy) throw new DOMException('Blocked', 'NotAllowedError')
        if (window.delayCopy) await new Promise(done => { window.finishCopy = done })
        window.copied.push(text)
      }
    } })
    Object.defineProperty(navigator, 'canShare', { configurable:true, value: () => true })
    Object.defineProperty(navigator, 'share', { configurable:true, value: async ({url}) => {
      if (window.cancelShare) throw new DOMException('Canceled', 'AbortError')
      window.shared.push(url)
    } })
  })
}

async function checkCopy(p, rows) {
  await p.click('#copyInvite')
  assert(await p.evaluate(url => window.copied.at(-1) === url, rows[0].url))
  if (rows.length === 1) return
  const all = rows.map(l => l.url).join('\n')
  await p.click(row(rows[1].id) + ' [data-invite-copy]')
  assert(await p.evaluate(url => window.copied.at(-1) === url, rows[1].url))
  await p.click('#copy-all')
  assert(await p.evaluate(text => window.copied.at(-1) === text, all))
  await p.evaluate(() => { window.denyCopy = true })
  await p.click('#copy-all')
  await p.waitForSelector('#invite-manual')
  assert(await p.locator('#invite-manual').evaluate((el, text) =>
    el.value === text && el.selectionStart === 0 && el.selectionEnd === text.length, all))
  await p.evaluate(() => { window.denyCopy = false })
}

async function quickLinks(p) {
  const clear = async rows => {
    for (const {id} of rows) assert.equal((await call(p, 'invites/'+id, 'DELETE')).status, 200)
    await panel(p, 20, 0, 0, 0)
  }
  await p.setViewportSize({width:320,height:568})
  await p.selectOption('#invite-quantity', '3')
  const rows = await create(p, 3, 20, 0, 3, 3)
  assert(await p.evaluate(() => !window.copied.length && !window.shared.length))
  await p.evaluate(() => { window.delayCopy = true })
  await p.click('#copy-next')
  await p.waitForFunction(() => !!window.finishCopy)
  await p.evaluate(() => {
    document.querySelector('#copy-next').click()
    window.delayCopy = false
    window.finishCopy()
  })
  assert(await p.evaluate(url => window.copied.length === 1 && window.copied[0] === url, rows[0].url))
  await p.evaluate(() => { window.cancelShare = true })
  await p.click(row(rows[1].id)+' [data-invite-share]')
  assert.equal(await p.innerText('#next-left'), '2 left')
  await p.evaluate(() => { window.cancelShare = false })
  await p.click(row(rows[1].id)+' [data-invite-share]')
  assert(await p.evaluate(url => window.shared.length === 1 && window.shared[0] === url, rows[1].url))
  await p.evaluate(() => { window.denyCopy = true })
  await p.click('#copy-next')
  assert(await p.locator(row(rows[2].id)+' input').evaluate(input => document.activeElement===input &&
    input.selectionStart===0 && input.selectionEnd===input.value.length))
  assert.equal(await p.innerText('#next-left'), '1 left')
  await p.evaluate(() => { window.denyCopy = false })
  await p.click('#close')
  await open(p, 20, 0, 3, 3)
  await p.click('#copy-next')
  assert(await p.evaluate(url => window.copied.length === 2 && window.copied.at(-1) === url, rows[2].url))
  assert(!await p.isVisible('#copy-next'))
  await clear(rows)
  const one = await create(p, 1, 20, 0, 1, 1)
  assert(await p.evaluate(url => window.startedInClick && window.copied.at(-1) === url, one[0].url))
  assert(!await p.isVisible('#copy-next'))
  await clear(one)
  await p.evaluate(() => { window.denyCopy = true })
  const fallback = await create(p, 1, 20, 0, 1, 1)
  assert(await p.locator('#link').evaluate(el => document.activeElement===el &&
    el.selectionStart===0 && el.selectionEnd===el.value.length))
  assert(await p.isVisible('#copy-next'))
  await p.evaluate(() => { window.denyCopy = false })
  await clear(fallback)
  await p.setViewportSize({width:1410,height:870})
  await p.selectOption('#invite-quantity', '20')
  console.log('PASS custom batch, one-click copy, retry without duplicates, canceled share and denied clipboard')
}

async function expiryRefresh(p) {
  // Shorten a single status response without changing the machine clock or
  // storing an actual token. The next refresh sees the real empty server.
  await p.click('#close')
  await p.route('**/api/invites',route=>route.fulfill({json:{
    limit:20,accepted:0,pending:1,remaining:19,
    links:[{id:'1'.repeat(32),expiresAt:Date.now()+1000}]
  }}),{times:1})
  await open(p,20,0,1,0)
  await panel(p,20,0,0,0)
  assert(!await p.isVisible('#invite-lost'))
  console.log('PASS expiring pending reference refreshes available spots without a user action')
}

async function denied(browser, url) {
  const ctx = await browser.newContext()
  try {
    const page = await ctx.newPage()
    await page.goto(url)
    await page.fill('#name', 'Replay')
    await page.fill('#password', randomBytes(20).toString('hex'))
    const [response] = await Promise.all([page.waitForResponse(r => r.url().endsWith('/api/register')),
      page.click('#signin .primary')])
    assert.equal(response.status(), 403)
    await page.waitForSelector('#signin .error:not([hidden])')
  } finally { await ctx.close() }
}

async function privateInvites({ browser, base, join }) {
  const owner = await join('Elena'), a = owner.p
  await mockSharing(a)
  const other = await owner.ctx.newPage()
  await other.goto(base)
  await unlock(other, owner.pw)
  for (const count of [0, 21, 1.5, '1', null]) {
    assert.equal((await call(a, 'invites', 'POST', { count })).status, 400)
  }
  await Promise.all([a, other].map(p => open(p, 20, 0, 0, 0)))
  await counts(a, 20, 0, 0)
  await expiryRefresh(a)
  await quickLinks(a)
  const batch = await create(a, 20, 20, 0, 20, 20)
  await checkCopy(a, batch)
  assert(!await a.isVisible('#copy-next'))
  await panel(other, 20, 0, 20, 0)
  assert.equal((await call(a, 'invites', 'POST', {})).status, 409)
  await a.click('#close')
  await a.setViewportSize(mobile.viewport)
  await open(a, 20, 0, 20, 20)
  console.log('PASS explicit owner batch, 20 unique one-day links, copy controls and clipboard-denial fallback')

  const last = batch.at(-1)
  await other.click(row(last.id) + ' [data-invite-cancel]')
  await other.click('#keep-invite')
  await counts(other, 20, 0, 20)
  await other.click(row(last.id) + ' [data-invite-cancel]')
  await other.click('#confirm-invite-cancel')
  await panel(a, 20, 0, 19, 19)
  await denied(browser, last.url)
  assert.equal((await call(a, 'invites/' + last.id, 'DELETE')).status, 404)
  assert.equal((await call(a, 'invites', 'POST', { count: 2 })).status, 409)
  const race = await Promise.all([a, other].map(p => call(p, 'invites', 'POST', {})))
  assert.deepEqual(race.map(r => r.status).sort(), [200, 409])
  await panel(other, 20, 0, 20, 0)
  await panel(a, 20, 0, 20, 19)
  console.log('PASS second-tab cancellation, canceled URL rejected, atomic last-slot race and counter updates')

  const direct = await join('Rowan', batch[0].url, mobile), b = direct.p
  await mockSharing(b)
  await panel(a, 20, 1, 19, 18)
  await panel(other, 20, 1, 19, 0)
  await denied(browser, batch[0].url)
  await counts(b, 1, 0, 0)
  assert.equal((await call(b, 'users/' + owner.id, 'DELETE')).status, 403)
  assert.equal((await call(b, 'invites/' + batch[1].id, 'DELETE')).status, 404)
  assert.equal((await call(b, 'invites', 'POST', { count: 2 })).status, 409)
  await open(b, 1, 0, 0, 0)
  const onward = await create(b, 1, 1, 0, 1, 1)
  await checkCopy(b, onward)
  assert.equal((await call(a, 'invites/' + onward[0].id, 'DELETE')).status, 404)
  const guest = await join('Mina', onward[0].url, mobile), c = guest.p
  await counts(c, 0, 0, 0)
  assert.equal((await call(c, 'invites', 'POST', { count: 1 })).status, 403)
  for (const view of [mobile.viewport, { width: 1440, height: 900 }]) {
    await c.setViewportSize(view)
    assert(!await c.isVisible('#invite'))
    await c.click('#settings')
    assert(!await c.isVisible('#members'))
    await c.click('#close')
    await c.click('#new')
    assert(!await c.isVisible('#more'))
    await c.click('#new-group')
    assert(!await c.isVisible('#invite-group'))
    await c.click('#close')
  }
  await panel(b, 1, 1, 0, 0)
  await counts(b, 1, 1, 0)
  assert.equal((await call(b, 'invites', 'POST', {})).status, 409)
  await counts(a, 20, 1, 19)
  console.log('PASS direct member can issue one, downstream guests have no controls and no API privilege')

  const removable = await join('Kai', batch[1].url)
  await open(removable.p, 1, 0, 0, 0)
  const [unused] = await create(removable.p, 1, 1, 0, 1, 1)
  assert.equal((await call(a, 'users/' + removable.id, 'DELETE')).status, 200)
  await denied(browser, unused.url)
  await counts(a, 20, 2, 18)
  await panel(other, 20, 2, 18, 0)
  await a.click('#close')
  await a.click('#settings')
  await a.click('#lock')
  await unlock(a, owner.pw)
  await open(a, 20, 2, 18, 0)
  assert(await a.isVisible('#invite-lost'))
  assert(await a.evaluate(() => [localStorage, sessionStorage].every(store =>
    Object.keys(store).every(key => !/#invite=|[a-f\d]{64}/i.test(key + store[key])))))
  console.log('PASS removing an issuer invalidates unused links, accepted slots stay used and locking clears links')
}

async function publicInvites({ browser, base, join }) {
  const {p,ctx,pw} = await join('Admin',undefined,mobile)
  await mockSharing(p)
  const second = await ctx.newPage()
  await second.goto(base)
  await unlock(second,pw)
  for (const view of [p,second]) {
    await view.click('#invite')
    await view.waitForSelector('#copy-public:enabled')
    assert.equal(await view.locator('#create-invite,#create-remaining').count(),0)
    assert.equal(await view.inputValue('#public-invite-link'),base+'/#join')
    assert.equal(await view.innerText('#public-remaining'),'1')
    await fits(view)
  }
  await p.click('#copy-public')
  await p.click('#share-public')
  assert(await p.evaluate(url=>window.copied[0]===url && window.shared[0]===url,base+'/#join'))
  await p.evaluate(()=>{window.denyCopy=true})
  await p.click('#copy-public')
  assert(await p.locator('#public-invite-link').evaluate(el => document.activeElement===el &&
    el.selectionStart===0 && el.selectionEnd===el.value.length))
  await p.click('#toggle-enrollment')
  await second.waitForSelector('#public-actions[hidden]',{state:'attached'})
  assert.equal((await get(second,'invites')).enrollment.paused,true)
  assert.equal(await second.innerText('#toggle-enrollment'),'Resume signups')
  await second.click('#toggle-enrollment')
  await p.waitForSelector('#copy-public:enabled')
  assert.equal((await get(p,'invites')).enrollment.paused,false)
  const stranger = await browser.newContext()
  try {
    const guest = await stranger.newPage()
    await guest.goto(base)
    const key=()=>randomBytes(32).toString('base64url')
    assert.equal((await call(guest,'register','POST',{public:true,name:'Lina',password:key(),
      publicKey:key(),backup:key()})).status,200)
    assert.equal((await call(guest,'enrollment','PUT',{paused:true})).status,403)
    for(const view of [p,second]) {
      await view.waitForFunction(()=>document.querySelector('#public-remaining').textContent==='0')
      assert(!await view.isVisible('#copy-public'))
      await fits(view)
    }
  } finally { await stranger.close() }
  // A public installation can be restarted with its signup flag disabled.
  // Show the reason and leave all publishing and pause controls unavailable.
  await p.click('#close')
  await p.route('**/api/invites',route=>route.fulfill({json:{
    limit:0,pending:0,accepted:0,remaining:0,links:[],
    enrollment:{limit:0,remaining:0,paused:true}
  }}))
  await p.click('#invite')
  await p.waitForFunction(()=>document.querySelector('#public-state')?.textContent==='Signups disabled')
  assert(!await p.isVisible('#toggle-enrollment') && !await p.isVisible('#copy-public'))
  console.log('PASS public owner reusable URL, copy/share fallback, pause and resume across tabs, full capacity')
}

async function main() {
  const temp=tmpdir()
  await withServer(privateInvites)
  process.env.TEMP=process.env.TMP=process.env.TMPDIR=temp
  await withServer(publicInvites,{publicLimit:1})
}
main().catch(error => { console.error(error.message); process.exitCode = 1 })
