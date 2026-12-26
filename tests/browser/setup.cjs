const { withServer, assert, fs, path, unlock, invite } = require('./fixture.cjs')
const { randomBytes } = require('node:crypto')

// Exercise the setup path an administrator sees when they open the server
// address directly. The other suites follow the setup link itself.
withServer(async ({ root, base, browser }) => {
  const file = path.join(root, 'data', 'owner-link.txt')
  const link = fs.readFileSync(file, 'utf8').trim()
  const profile = await browser.newContext({ viewport: { width: 360, height: 740 } })
  const p = await profile.newPage()
  const pastes = []
  p.on('request', req => {
    if (req.url().includes('invite=') || req.url().includes(link.split('=')[1])) pastes.push(true)
  })
  await p.goto(base)
  await p.getByRole('heading', { name: 'Start your server' }).waitFor()
  assert.equal(await p.getAttribute('#link','type'), 'password')
  assert((await p.textContent('#welcome')).includes('owner-link.txt'))
  assert(await p.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
  const submit = async value => {
    await p.fill('#link', value)
    await p.click('#signin .primary')
  }
  await submit(link.replace(base, 'https://other.invalid'))
  await p.locator('#signin .error:not([hidden])').waitFor()
  assert.equal(await p.locator('#password').count(), 0)
  await submit(link)
  await p.getByRole('heading', { name: 'Set up Harmony' }).waitFor()
  await p.fill('#name', 'Morgan')
  await unlock(p, randomBytes(24).toString('hex'))
  assert(!fs.existsSync(file), 'Setup file must disappear after registration')
  const next = await invite(p)
  assert.equal(new URL(next).origin, base)
  assert.equal(pastes.length, 0)
  const other = await (await browser.newContext()).newPage()
  await other.goto(base)
  await other.getByRole('heading', { name: 'Welcome back' }).waitFor()
  await other.click('#join')
  await other.fill('#link', next)
  await other.click('#signin .primary')
  await other.getByRole('heading', { name: 'Create your account' }).waitFor()
  console.log('PASS fresh server, wrong-host refusal, one-time owner setup and member invite')
}).catch(e => { console.error(e.message); process.exitCode = 1 })
