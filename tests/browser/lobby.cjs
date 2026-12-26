// Disposable loopback accounts. The optional maximum roster uses four tabs.
const {withServer,assert,get,call,chat,say,unlock,wait}=require('./fixture.cjs')
const before='Earlier lantern 🌱'
const shared='Clearing for take two 夕方'
const hidden='Solo track for my private duet'
const held='Remove this before the response arrives'
const newer='The next post stays'
const missed='Published during the connection gap'
const history=async p=>(await get(p,'lobby')).messages
const lines=p=>p.locator('#lobby-posts article .text')
const row=(p,id)=>p.locator('#lobby-posts [data-post="'+id+'"]')
const atLobby=async p=>{
  await p.click('#server-tab')
  await p.locator('#lobby-intro h2,#lobby-earlier').first().waitFor()
  await p.locator('#lobby-draft').waitFor()
}
const same=async(p,expected)=>assert.deepEqual(await lines(p).allTextContents(),expected)
const send=async(p,text)=>{
  await p.fill('#lobby-draft',text)
  await p.click('#lobby-send')
  await lines(p).filter({hasText:text}).waitFor()
}
async function post(p,text,devices){
  const ack=p.waitForResponse(r=>new URL(r.url()).pathname==='/api/lobby'&&r.request().method()==='POST')
  await send(p,text)
  const response=await ack
  assert.equal(response.status(),200)
  const payload=response.request().postDataJSON()
  assert.deepEqual(Object.keys(payload).sort(),['body','keys'])
  assert.deepEqual(Object.keys(payload.keys).sort(),devices.map(d=>d.id).sort())
  assert.match(payload.body,/^h1\.[A-Za-z0-9_-]+$/)
  assert(Object.values(payload.keys).every(k=>/^h1\.[A-Za-z0-9_-]+$/.test(k)))
  assert.equal(new Set(Object.values(payload.keys)).size,devices.length)
  const result=await response.json()
  for(const d of devices){
    await row(d.p,result.id).waitFor()
    const m=(await history(d.p)).find(m=>m.id===result.id)
    assert(m)
    assert.deepEqual(Object.keys(m).sort(),['at','body','from','id','key'])
    assert.equal(m.body,payload.body)
    assert.equal(m.key,payload.keys[d.id])
    assert.equal(await row(d.p,m.id).locator('.text').innerText(),text)
  }
  return result
}

async function ordinary({join,base,devices}){
  const add=async(by,name)=>{
    const created=await call(by,'invites','POST',{})
    assert.equal(created.status,200)
    return join(name,base+'/#invite='+created.data.invite)
  }
  const owner=await join('Avery')
  const a=owner.p,second=await add(a,'Blair'),b=second.p
  await Promise.all([a,b].map(atLobby))
  const original=await post(a,before,[owner,second])
  const last=await add(b,'Casey'),c=last.p
  const all=[a,b,c],each=fn=>Promise.all(all.map(fn))
  await atLobby(c)
  await each(p=>p.waitForFunction(()=>document.querySelector('#community-members span')?.textContent==='3'))
  assert.deepEqual(await history(c),[])
  await same(c,[])
  const message=await post(b,shared,devices)
  assert.deepEqual((await history(c)).map(x=>x.id),[message.id])
  assert(!last.socket.join('').includes(original.id))
  await same(a,[before,shared])
  await same(c,[shared])
  console.log('PASS encrypted lobby posts, per-member keys, one-hop invite and no history before joining')

  await a.click('#dm-tab')
  await chat(a,second.id)
  await say(a,hidden)
  const privateMessage=(await get(a,'messages?peer='+second.id)).messages.at(-1)
  assert.match(privateMessage.text,/^h1\./)
  assert.equal((await get(b,'messages?peer='+owner.id)).messages.at(-1).id,privateMessage.id)
  assert.deepEqual((await get(c,'messages?peer='+owner.id)).messages,[])
  assert(!last.socket.join('').includes(privateMessage.id))
  await atLobby(a)
  await same(a,[before,shared])
  await same(b,[before,shared])
  await same(c,[shared])
  console.log('PASS direct messages remain separate from lobby history and unrelated member sockets')

  // Commit a post, but withhold its HTTP acknowledgment until a later post
  // and a deletion have both been delivered through the real WebSockets.
  const target=base+'/api/lobby'
  let release,delayed,routeError
  const hold=new Promise(resolve=>{release=resolve})
  const delay=route=>{
    if(route.request().method()!=='POST')return route.continue()
    delayed=(async()=>{
      const response=await route.fetch()
      await hold
      await route.fulfill({response})
    })().catch(error=>{routeError=error})
    return delayed
  }
  await a.route(target,delay)
  try{
    await send(a,held)
    assert(await a.locator('#lobby-draft').evaluate(el=>el.readOnly))
    const id=await lines(a).filter({hasText:held}).evaluate(el=>el.closest('article').dataset.post)
    await each(p=>row(p,id).waitFor())
    assert.equal((await call(c,'lobby/'+id,'DELETE')).status,404)
    assert.equal(await row(c,id).locator('[data-lobby-delete]').count(),0)
    await post(c,newer,devices)
    await row(a,id).hover()
    await row(a,id).locator('[data-lobby-delete]').click()
    await a.click('#remove-post')
    await each(p=>row(p,id).waitFor({state:'detached'}))
    assert.equal((await call(a,'lobby/'+id,'DELETE')).status,404)
  }finally{
    release()
    await delayed
    await a.unroute(target,delay)
  }
  if(routeError)throw routeError
  await a.waitForFunction(()=>!document.querySelector('#lobby-draft').readOnly)
  await same(a,[before,shared,newer])
  await same(b,[before,shared,newer])
  await same(c,[shared,newer])
  assert.deepEqual((await history(a)).map(m=>m.id).slice(0,2),[original.id,message.id])
  console.log('PASS author-only deletion, live removal and delayed POST response cannot reinsert a deleted post')

  // Re-open an unlocked tab with a controllable, forwarded local WebSocket.
  // Delay the directory refresh during reconnect to make the gap deterministic.
  let socket
  await c.routeWebSocket(url=>url.origin===base.replace('http:','ws:')&&url.pathname==='/ws',ws=>{
    socket=ws
    ws.connectToServer()
  })
  await c.reload()
  await unlock(c,last.pw)
  await atLobby(c)
  await same(c,[shared,newer])
  const first=socket
  assert(first)
  let resume
  const gate=new Promise(resolve=>{resume=resolve})
  const pause=async route=>{await gate;await route.continue()}
  await c.route(base+'/api/me',pause)
  try{
    await first.close({code:1000,reason:'Synthetic reconnect'})
    await c.locator('#connection').waitFor()
    await send(a,missed)
    await lines(b).filter({hasText:missed}).waitFor()
    await same(c,[shared,newer])
  }finally{resume()}
  await c.locator('#connection').waitFor({state:'hidden'})
  await lines(c).filter({hasText:missed}).waitFor()
  await c.unroute(base+'/api/me',pause)
  assert.notEqual(socket,first)
  await same(c,[shared,newer,missed])
  for(const d of devices){
    const wire=[...d.posts,...d.frames,...d.socket,...d.urls].join('\n')
    for(const phrase of [before,shared,hidden,held,newer,missed])assert(!wire.includes(phrase),'Plaintext appeared in transport')
  }
  console.log('PASS socket reconnect recovers missed posts, excludes deleted and earlier history, no plaintext on the wire')
}

// Exercise the largest invite tree using the release client for real password
// derivation, key creation, encryption and opening the per-recipient records.
// Only three connected peers need a full UI. A fourth tab runs the same JS
// modules for the remaining users, each with its own HTTP-only cookie jar.
async function maximum({join,base,devices,browser}){
  const {request}=require('playwright')
  const {randomBytes}=require('node:crypto')
  assert(/^http:\/\/127\.0\.0\.1:\d+$/.test(base))
  const owner=await join('Avery')
  const firstRegistration=Date.now()
  const batch=await call(owner.p,'invites','POST',{count:20})
  assert.equal(batch.status,200)
  assert.equal(batch.data.invites.length,20)
  const joinLink=(name,token)=>join(name,base+'/#invite='+token)
  const direct=await joinLink('Blair',batch.data.invites[0])
  const onward=await call(direct.p,'invites','POST',{})
  assert.equal(onward.status,200)
  const guest=await joinLink('Casey',onward.data.invite)
  const {authSalt}=await get(owner.p,'setup')
  const worker=await browser.newContext()
  const page=await worker.newPage()
  const sessions=[],offline=[]
  async function api(session,route,data){
    const response=await session.fetch('/api/'+route,{method:data?'POST':'GET',data,maxRedirects:0})
    try{
      assert.equal(response.status(),200,'Local '+route+' failed with HTTP '+response.status())
      return await response.json()
    }finally{await response.dispose()}
  }
  async function register(name,invite,limit){
    if(devices.length+offline.length===30){
      // Respect the original IP's normal 30 registrations per minute.
      const remaining=61000-(Date.now()-firstRegistration)
      if(remaining>0){
        console.log('Waiting for the normal registration window to reset')
        await wait(remaining)
      }
    }
    const session=await request.newContext({baseURL:base,extraHTTPHeaders:{Origin:base}})
    sessions.push(session)
    const pw=randomBytes(24).toString('hex')
    const form=await page.evaluate(async({name,pw,invite,authSalt})=>{
      const {credentials}=await import('/privacy.js')
      return credentials(name,pw,invite,authSalt)
    },{name,pw,invite,authSalt})
    await api(session,'register',form)
    const current=await api(session,'me')
    assert.equal(current.me.name,name)
    assert.equal(current.invites.remaining,limit)
    offline.push({session,pw,id:current.me.id})
    return session
  }
  try{
    await page.goto(base)
    for(let i=1;i<20;i++){
      const issuer=await register('Member '+i,batch.data.invites[i],1)
      const invitation=await api(issuer,'invites',{})
      await register('Guest '+i,invitation.invite,0)
    }
    const ids=[...devices,...offline].map(d=>d.id).sort()
    assert.equal(new Set(ids).size,41)
    assert.equal((await get(owner.p,'invites')).accepted,20)
    await Promise.all(devices.map(async d=>{
      await atLobby(d.p)
      await d.p.waitForFunction(()=>document.querySelector('#community-members span')?.textContent==='41')
    }))
    console.log('PASS 41 legitimate synthetic accounts, owner plus 20 direct and 20 onward')

    const texts=['🌙','🌊','🐧'].map(symbol=>symbol.repeat(4000))
    const sent=[]
    for(const [i,sender] of [owner,guest,direct].entries()){
      const p=sender.p,text=texts[i]
      assert.equal([...text].length,4000)
      assert.equal(Buffer.byteLength(text,'utf8'),16000)
      await p.fill('#lobby-draft',text)
      assert(await p.locator('#lobby-draft').evaluate((el,value)=>el.value===value,text))
      const [response]=await Promise.all([
        p.waitForResponse(r=>r.url()===base+'/api/lobby'&&r.request().method()==='POST'),
        p.click('#lobby-send')
      ])
      const size=response.request().postDataBuffer().length
      assert.equal(response.status(),200,'Maximum lobby send failed at '+size+' bytes')
      const payload=response.request().postDataJSON(),result=await response.json()
      assert.deepEqual(Object.keys(payload).sort(),['body','keys'])
      assert.deepEqual(Object.keys(payload.keys).sort(),ids)
      assert.equal(new Set(Object.values(payload.keys)).size,41)
      assert(/^h1\.[A-Za-z0-9_-]+$/.test(payload.body))
      assert.equal(Buffer.from(payload.body.slice(3),'base64url').length,16000+24+16)
      assert(Object.values(payload.keys).every(k=>/^h1\.[A-Za-z0-9_-]{45,}$/.test(k)))
      assert(!response.request().postData().includes(text))
      assert.equal(result.from,sender.id)
      assert(result.key===payload.keys[sender.id]&&result.body===payload.body)
      sent.push({payload,id:result.id,from:sender.id})
      await Promise.all(devices.map(async d=>{
        await row(d.p,result.id).waitFor()
        assert(await row(d.p,result.id).locator('.text').evaluate((el,s)=>el.textContent===s,text))
      }))
      console.log('PASS 4000 emoji,',size,'JSON bytes, 41 distinct envelopes, HTTP 200')
    }
    function verify(messages,id){
      assert.deepEqual(messages.map(m=>m.id),sent.map(m=>m.id),'Missing or out-of-order posts')
      for(const [i,m] of messages.entries()){
        const {payload,from}=sent[i]
        assert.deepEqual(Object.keys(m).sort(),['at','body','from','id','key'])
        assert(m.body===payload.body&&m.from===from&&m.key===payload.keys[id],'Wrong recipient envelope')
      }
    }
    for(const d of devices){
      verify(await history(d.p),d.id)
      verify(d.socket.map(s=>JSON.parse(s)).filter(e=>e.type==='lobby').map(e=>e.post),d.id)
      assert.deepEqual(await lines(d.p).allTextContents(),texts)
    }
    for(const {session,pw,id} of offline){
      const cfg=await api(session,'me')
      assert.equal(cfg.me.id,id)
      assert.equal(cfg.users.length,40)
      const {messages}=await api(session,'lobby')
      verify(messages,id)
      const correct=await page.evaluate(async({cfg,pw,messages,texts})=>{
        const {unlock}=await import('/privacy.js')
        const {openLobby}=await import('/community-messages.js')
        const keys=await unlock(cfg,pw)
        const roster=new Map([cfg.me,...cfg.users].map(person=>[person.id,person]))
        try{
          return messages.every((message,i)=>{
            const opened=openLobby(message,id=>roster.get(id),keys)
            return !!opened&&!opened.failed&&opened.text===texts[i]
          })
        }finally{keys.lock()}
      },{cfg,pw,messages,texts})
      assert(correct,'Recipient could not authenticate and decrypt its ordered history')
    }
    console.log('PASS 123 recipient decryptions in order, three live tabs and 38 independent history readers')
  }finally{
    await Promise.all(sessions.map(session=>session.dispose()))
    await worker.close()
  }
}

withServer(process.env.HARMONY_TEST_MAX_ROSTER==='1'?maximum:ordinary)
  .catch(error=>{console.error(error.stack);process.exitCode=1})
