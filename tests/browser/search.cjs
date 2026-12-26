const {withServer,assert,wait,path,call,get,invite,chat,say,unlock}=require('./fixture.cjs')
const seed='Café 🚀 Straße [a+b]? <mark>hello</mark>'
const filename='Session_カフェ [take 03].zip'
const needle='New arrival 🌺'
const query='#message-query'
async function rows(p,value,count){
  await p.fill(query,value)
  await p.waitForFunction(n=>document.querySelector('#search-status')?.textContent===n+(n===1?' result':' results'),count)
}
async function finish(p){
  await p.waitForFunction(()=>document.querySelector('#search-progress')?.textContent.includes('indexed in this tab'))
}
async function seedThread({p,pw},uid){
  return p.evaluate(async ({uid,pw,seed})=>{
    const {unlock}=await import('/privacy.js')
    const {api}=await import('/ui.js')
    const cfg=await api('me')
    const keys=await unlock(cfg,pw)
    const recipient=cfg.users.find(x=>x.id===uid)
    const ids=[]
    for(let i=0;i<125;i++){
      const text=i===0?seed:i===1?'Before İZMİR café':i===65?'Other STRASSE 🚀':i===111?'[cover] final.wav':'Studio notes, take '+String(i+1).padStart(3,'0')
      ids.push((await api('messages',{peer:uid,text:keys.seal(recipient,'dm',{text})})).id)
    }
    keys.lock()
    return ids
  },{uid,pw,seed})
}

withServer(async({join,root})=>{
  const one=await join('Eden')
  const a=one.p
  const two=await join('Sora',await invite(a))
  const b=two.p
  const third=await join('Meadow',await invite(a))
  await chat(a,two.id)
  await chat(b,one.id)
  const ids=await seedThread(two,one.id)
  await a.setInputFiles('#files',{name:filename,mimeType:'application/zip',buffer:Buffer.from('session media')})
  await a.click('#send')
  await b.locator('.file-row b',{hasText:filename}).waitFor()
  await a.reload()
  await unlock(a,one.pw)
  await chat(a,two.id)
  assert.equal(await a.locator('article').count(),50)
  assert.equal(await a.locator('article .text').filter({hasText:seed}).count(),0)
  await wait(180)
  one.posts.length=one.frames.length=one.urls.length=0
  await a.keyboard.press('Control+f')
  await finish(a)
  assert.equal(await a.textContent('#search-status'),'126 results')
  assert.equal(one.urls.filter(s=>s.startsWith('GET /api/messages?peer=')).length,3)
  assert.equal(await a.locator('.search-hit').count(),36)
  await a.click('#more-results')
  assert.equal(await a.locator('.search-hit').count(),72)
  const requests=one.urls.length
  await rows(a,'café',2)
  await rows(a,'[a+b]?',1)
  assert.equal(await a.textContent('.search-hit mark'),'[a+b]?')
  assert.equal(await a.locator('.search-hit mark').count(),1)
  assert((await a.textContent('.search-hit')).includes('<mark>hello</mark>'))
  await rows(a,'izmir',0)
  await rows(a,'i̇zmi̇r',1)
  await rows(a,'strasse',2)
  assert.deepEqual(await a.locator('.search-hit mark').allTextContents(),['STRASSE','Straße'])
  await a.click('#search-order')
  assert.deepEqual(await a.locator('.search-hit mark').allTextContents(),['Straße','STRASSE'])
  await a.click('[data-sender=me]')
  assert.equal(await a.textContent('#search-status'),'0 results')
  await a.click('[data-sender=all]')
  await rows(a,'カフェ',1)
  assert.equal(await a.textContent('.search-hit mark'),'カフェ')
  await a.click('#only-files')
  await rows(a,'',1)
  await a.click('#only-files')
  await rows(a,'🎶never search this remotely',0)
  assert.equal(await a.isVisible('#search-empty'),true)
  assert.equal(one.urls.length,requests)
  assert(!JSON.stringify(one.posts.concat(one.frames)).includes('never search this remotely'))
  assert.equal(await a.evaluate(()=>JSON.stringify([localStorage,sessionStorage]).includes('never search this remotely')),false)
  await rows(a,'🚀',2)
  await a.screenshot({path:path.join(root,'desktop.png')})
  console.log('PASS three encrypted pages, Unicode and punctuation, safe highlights, sender and filename filters, pagination and local-only queries')

  await say(b,needle)
  await rows(a,'🌺',1)
  assert.equal((await get(a,'me')).users.find(x=>x.id===two.id).unread,1)
  assert(!one.urls.some(s=>s.startsWith('POST /api/read')))
  await rows(a,'🚀',2)
  await a.press(query,'ArrowDown')
  await a.press(query,'Enter')
  await a.locator('article.search-target[data-mid="'+ids[0]+'"]').waitFor()
  assert.equal(await a.locator('article.search-target .text').innerText(),seed)
  assert(await a.isVisible('#latest'))
  assert(await a.locator('article.search-target').evaluate(el=>{
    const r=el.getBoundingClientRect(),h=document.querySelector('#history').getBoundingClientRect()
    return r.top>=h.top&&r.bottom<=h.bottom
  }))
  await say(b,'Live while viewing the past')
  await rows(a,'viewing the past',1)
  assert.equal(await a.locator('article .text').filter({hasText:'Live while viewing the past'}).count(),0)
  await a.click('#latest')
  await a.locator('article .text').filter({hasText:'Live while viewing the past'}).waitFor()
  assert(!one.urls.some(s=>s.startsWith('POST /api/read')))
  console.log('PASS live arrivals, no search read receipt, keyboard jump to oldest message and return to latest')

  await rows(a,'[a+b]?',1)
  assert.equal((await call(b,'messages/'+ids[0]+'?peer='+one.id,'DELETE')).status,200)
  await a.waitForFunction(()=>document.querySelector('#search-status')?.textContent==='0 results')
  assert.equal((await a.locator('.search-hit').count()),0)
  await chat(a,third.id)
  assert.equal(await a.locator('#message-search').count(),0)
  await a.click('#find-message')
  await finish(a)
  assert.equal(await a.inputValue(query),'')
  await rows(a,'Studio notes',0)
  await a.press(query,'Escape')
  assert.equal(await a.locator('#message-search').count(),0)
  console.log('PASS deleted historical row removed, switch clears index and query, other DM isolated')

  await chat(a,two.id)
  await a.click('#find-message')
  await finish(a)
  await rows(a,'Studio notes',121)
  await a.click('#settings')
  await a.click('#lock')
  await a.waitForSelector('#password')
  assert.equal(await a.locator('#message-search').count(),0)
  await unlock(a,one.pw)
  await chat(a,two.id)
  await a.setViewportSize({width:390,height:844})
  await a.click('#find-message')
  await finish(a)
  assert.equal(await a.inputValue(query),'')
  await rows(a,'Studio notes',121)
  assert(await a.evaluate(()=>document.querySelector('#message-search').scrollWidth<=innerWidth))
  await a.screenshot({path:path.join(root,'mobile.png')})
  await a.click('#search-order')
  await a.locator('.search-hit').first().click()
  await a.waitForSelector('article.search-target')
  assert.equal(await a.locator('#message-search').count(),0)
  assert.equal(await a.textContent('article.search-target .text'),'Studio notes, take 003')
  await a.click('#latest')
  await a.locator('article .text').filter({hasText:'Live while viewing the past'}).waitFor()
  console.log('PASS lock clears search, mobile rendering and tap-to-jump')

  // The first older page fails once. Hold an already-fetched final page
  // across a delete event, then return the stale ciphertext to the client.
  await a.setViewportSize({width:1360,height:860})
  let release,held
  const pause=new Promise(resolve=>{release=resolve})
  const captured=new Promise(resolve=>{held=resolve})
  const match=url=>url.pathname==='/api/messages'&&url.searchParams.get('peer')===two.id&&url.searchParams.has('before')
  let requestsForOlder=0
  await a.route(match,async route=>{
    if(++requestsForOlder===1)return route.fulfill({status:503,json:{error:'Synthetic interruption'}})
    if(requestsForOlder===2)return route.continue()
    const response=await route.fetch()
    held((await response.json()).messages.some(m=>m.id===ids[1]))
    await pause
    await route.fulfill({response})
  })
  try{
    await a.click('#find-message')
    await a.waitForSelector('#retry-search')
    assert.equal(await a.textContent('#search-status'),'50 results')
    await a.click('#retry-search')
    assert.equal(await Promise.race([captured,wait(10000,false,{ref:false})]),true)
    const updated=a.waitForResponse(r=>r.url().endsWith('/api/me'))
    assert.equal((await call(b,'messages/'+ids[1]+'?peer='+one.id,'DELETE')).status,200)
    await updated
    assert(one.socket.some(s=>s.includes('deleted')&&s.includes(ids[1])))
  }finally{release()}
  await finish(a)
  await a.unroute(match)
  assert.equal(requestsForOlder,3)
  await rows(a,'Before İZMİR',0)
  await rows(a,'Studio notes',121)
  console.log('PASS interrupted index resumes from its cursor and stale history cannot restore a deleted message')
}).catch(e=>{console.error(String(e.stack).slice(0,1100));process.exitCode=1})
