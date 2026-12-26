// Five synthetic accounts on one isolated, loopback-only service.
const {withServer,assert,wait,path,sha,call,get,invite,chat,say,unlock}=require('./fixture.cjs')
const crypto=require('node:crypto')
const notes=['An empty stage before sunrise','First draft is on its way','The quiet take is ready','Try the earlier ending']
const first='Orchid [a+b] Café 🎤 at midnight'
const filename='Evening session 私用.zip'
const file=crypto.randomBytes(4*1024**2+7349)
const upload={size:1024,name:'encrypted.bin',type:'application/octet-stream'}
const reserve=(p,peer)=>call(p,'uploads','POST',{peer,...upload})
const cancel=(p,id)=>call(p,'uploads/'+id,'DELETE')
const chatUrl=id=>'messages?peer='+id
const deleteUrl=(id,mid)=>'messages/'+mid+'?peer='+id
const byId=id=>'#people [data-id="'+id+'"]'
const picker=id=>'#group-picker [data-pick="'+id+'"]'
const groupList=async p=>(await get(p,'me')).groups
const history=async(p,id)=>(await get(p,chatUrl(id))).messages
const info=async(p,id)=>(await groupList(p)).find(g=>g.id===id)
const text=(p,s)=>p.locator('article .text',{hasText:s})
const groupSearch=async(p,q,n)=>{
  await p.fill('#message-query',q)
  await p.waitForFunction(count=>document.querySelector('#search-status')?.innerText===count+(count===1?' result':' results'),n)
}
function envelopes(m,ids){
  assert(m.text.startsWith('g1.'))
  const boxes=JSON.parse(Buffer.from(m.text.slice(3),'base64url'))
  assert.deepEqual(Object.keys(boxes).sort(),[...ids].sort())
  assert(Object.values(boxes).every(box=>box.startsWith('h1.')))
  assert.equal(new Set(Object.values(boxes)).size,ids.length)
}
async function pending(p,on) {
  await p.waitForFunction(on=>{
    const badge=document.querySelector('#group-upload-note')
    return badge && !!badge.innerText===on && badge.hidden===!on && document.querySelector('#attach').disabled===on
  },on)
}
async function seed(device,gid){
  return device.p.evaluate(async ({gid,pw,first})=>{
    const {api}=await import('/ui.js')
    const {unlock}=await import('/privacy.js')
    const {groupCodec,describeGroup}=await import('/group-messages.js')
    const cfg=await api('me')
    const members=new Map([cfg.me,...cfg.users].map(x=>[x.id,x]))
    const user=uid=>members.get(uid)
    const g=describeGroup(cfg.groups.find(x=>x.id===gid),cfg.me,user)
    const codec=groupCodec(await unlock(cfg,pw),cfg.me,user)
    const ids=[]
    for(let i=0;i<62;i++){
      const text=i?'Group recording take '+i:first
      ids.push((await api('messages',{peer:gid,text:codec.sealGroup(g,text)})).id)
    }
    codec.lock()
    return ids
  },{gid,pw:device.pw,first})
}
async function download(p) {
  const row=p.locator('article .file-row').filter({hasText:filename})
  await row.waitFor()
  const done=p.waitForEvent('download')
  await row.locator('a').click()
  const d=await done
  assert.equal(d.suggestedFilename(),filename)
  assert.equal(await d.failure(),null)
  assert.equal(sha(require('node:fs').readFileSync(await d.path())),sha(file))
  await d.delete()
}

withServer(async({join,devices,root:testRoot})=>{
  const owner=await join('Elena')
  const a=owner.p
  for(const name of ['Rowan','Mina','Kai','Remy'])await join(name,await invite(a))
  const [,second,third,fourth,outsider]=devices
  const members=devices.slice(0,4),ids=members.map(x=>x.id)
  const pages=members.map(x=>x.p)
  const [,b,c,d]=pages,e=outsider.p
  const all=fn=>Promise.all(pages.map(fn))
  assert.equal((await get(e,'invites')).limit,1)
  assert.equal((await call(e,'invites','POST',{count:2})).status,409)
  assert.equal((await call(e,'users/'+owner.id,'DELETE')).status,403)
  const prior=outsider.posts.map(s=>JSON.parse(s)).find(o=>o.invite&&o.publicKey)
  assert(prior)
  assert.equal((await call(e,'register','POST',prior)).status,403)
  await a.click('#new')
  await a.click('#new-group')
  assert(await a.isDisabled('#create-group'))
  await a.click(picker(second.id))
  assert(await a.isDisabled('#create-group'))
  await a.click(picker(third.id))
  assert(await a.isEnabled('#create-group'))
  await a.click(picker(fourth.id))
  assert(await a.isDisabled(picker(outsider.id)))
  assert.equal((await a.textContent('#chosen-count')).trim(),'4 / 4')
  await a.screenshot({path:path.join(testRoot,'group-picker.png')})
  const groupResponse=a.waitForResponse(r=>r.url().endsWith('/api/groups')&&r.request().method()==='POST')
  await a.click('#create-group')
  const initial=await (await groupResponse).json(),gid=initial.id
  assert.match(gid,/^g[0-9a-f]{32}$/)
  assert.deepEqual(initial.members,[...ids].sort())
  await all(p=>p.locator(byId(gid)).waitFor())
  await all(p=>chat(p,gid))
  await a.click('#open-contact')
  assert.equal(await a.locator('.group-roster .member-row').count(),4)
  assert.equal(await a.locator('.group-roster [data-verify]').count(),3)
  assert(!(await a.innerText('.group-roster')).includes(outsider.name))
  await a.click('#close')
  await b.setViewportSize({width:375,height:812})
  await b.click('#open-contact')
  assert.equal(await b.locator('.group-roster .member-row').count(),4)
  assert(await b.locator('.group-roster').evaluate(el=>el.scrollWidth<=el.clientWidth))
  await b.screenshot({path:path.join(testRoot,'group-mobile-roster.png')})
  await b.click('#close')
  await b.setViewportSize({width:1410,height:870})
  const repeats=await Promise.all(members.map(person=>call(person.p,'groups','POST',{
    members:ids.filter(uid=>uid!==person.id).reverse()
  })))
  assert(repeats.every(response=>response.status===200&&response.data.id===gid))
  assert.equal((await groupList(a)).length,1)
  assert.equal((await call(a,'groups','POST',{members:[...ids.slice(1),outsider.id]})).status,400)
  assert.equal((await call(a,'groups','POST',{members:[second.id]})).status,400)
  assert.equal((await call(a,'groups','POST',{members:[second.id,second.id]})).status,400)
  assert.deepEqual(await groupList(e),[])
  assert(!await e.isVisible(byId(gid)))
  console.log('PASS four one-use owner invites, UI roster, participant limits, repeated creation and unrelated fifth account')

  await all((p,i)=>say(p,notes[i]))
  await all(p=>Promise.all(notes.map(s=>text(p,s).waitFor())))
  const initialHistory=await history(a,gid)
  assert.equal(initialHistory.length,4)
  assert.equal(new Set(initialHistory.map(m=>m.id)).size,4)
  for(const m of initialHistory)envelopes(m,ids)
  const ownMessage=initialHistory.find(m=>m.from===owner.id)
  assert.equal((await call(e,chatUrl(gid))).status,404)
  assert.equal((await call(e,'messages','POST',{peer:gid,text:ownMessage.text})).status,404)
  assert.equal((await call(e,'read','POST',{peer:gid,id:ownMessage.id})).status,404)
  assert.equal((await call(e,deleteUrl(gid,ownMessage.id),'DELETE')).status,404)
  assert.equal((await call(c,deleteUrl(gid,ownMessage.id),'DELETE')).status,403)
  assert.equal((await reserve(e,gid)).status,404)
  assert.equal((await history(a,second.id)).length,0)
  console.log('PASS simultaneous encrypted sends, four independent recipient boxes, DM isolation, member and outsider authorization')

  const seeded=await seed(second,gid)
  await d.reload()
  await unlock(d,fourth.pw)
  await chat(d,gid)
  assert.equal(await d.locator('article').count(),50)
  await d.click('#find-message')
  await d.waitForFunction(()=>document.querySelector('#search-progress')?.textContent.includes('indexed in this tab'))
  assert.equal(await d.locator('#search-sender option').count(),5)
  await groupSearch(d,'rowan',63)
  await groupSearch(d,'recording take',61)
  await d.selectOption('#search-sender',third.id)
  await groupSearch(d,'recording take',0)
  await d.selectOption('#search-sender',second.id)
  await groupSearch(d,'[a+b] café',1)
  assert.equal(await d.textContent('.search-line bdi'),second.name)
  await d.locator('.search-hit').click()
  await d.locator('article.search-target[data-mid="'+seeded[0]+'"]').waitFor()
  assert(await d.locator('article.search-target').evaluate(el=>
    el.getBoundingClientRect().bottom<=document.querySelector('#latest').getBoundingClientRect().top))
  await d.screenshot({path:path.join(testRoot,'group-index.png')})
  assert.equal((await call(b,deleteUrl(gid,seeded[0]),'DELETE')).status,200)
  await d.waitForFunction(()=>document.querySelector('#search-status')?.textContent==='0 results')
  await all(p=>text(p,first).waitFor({state:'detached'}))
  await d.click('#latest')
  await text(d,'Group recording take 61').waitFor()
  await d.click('#close-search')
  console.log('PASS multipage group sender name and Unicode search, participant filter, historical jump, deleted hit disappears')

  const otherGroup=await call(b,'groups','POST',{members:[third.id,fourth.id]})
  assert.equal(otherGroup.status,200)
  assert.equal(otherGroup.data.members.length,3)
  const three=otherGroup.data.id
  const race=await all(p=>reserve(p,gid))
  assert.deepEqual(race.map(r=>r.status).sort(),[200,409,409,409])
  const winner=race.findIndex(r=>r.status===200),live=race[winner].data.id
  await all(p=>pending(p,true))
  assert.equal((await info(a,gid)).uploadBy,ids[winner])
  assert.equal((await cancel(pages[(winner+1)%4],live)).status,404)
  const separate=await reserve(b,three)
  assert.equal(separate.status,200)
  const dm=await reserve(a,second.id)
  assert.equal(dm.status,200)
  assert.equal((await cancel(b,separate.data.id)).status,200)
  assert.equal((await cancel(a,dm.data.id)).status,200)
  assert.equal((await cancel(pages[winner],live)).status,200)
  await all(p=>pending(p,false))
  console.log('PASS four-way upload race has one winner, two separate conversations upload independently, cancellation releases slot')

  const staged={name:filename,mimeType:'application/zip',buffer:file}
  assert.equal(await b.locator('#files').evaluate(el=>el.multiple),false)
  await b.evaluate(()=>{
    const dataTransfer=new DataTransfer()
    for(const name of ['one.zip','two.zip'])dataTransfer.items.add(new File(['test'],name))
    document.dispatchEvent(new DragEvent('drop',{dataTransfer,bubbles:true,cancelable:true}))
  })
  assert.match(await b.textContent('#toast'),/one file at a time/i)
  assert.equal(await b.locator('#transfers .transfer').count(),0)
  const pathMatch='**/api/uploads/*'
  let release,locked
  const hold=new Promise(resolve=>{release=resolve})
  const gotPatch=new Promise(resolve=>{locked=resolve})
  let firstPatch=true
  await b.route(pathMatch,async route=>{
    if(firstPatch&&route.request().method()==='PATCH'){
      firstPatch=false
      locked()
      await hold
    }
    await route.continue()
  })
  try{
    await b.setInputFiles('#files',staged)
    await b.fill('#draft','Encrypted session files')
    await b.click('#send')
    const ready=await Promise.race([gotPatch.then(()=>true),wait(12000, false,{ref:false})])
    assert(ready,'Upload request did not begin')
    await all(p=>pending(p,true))
    await a.screenshot({path:path.join(testRoot,'group-upload.png')})
    assert.equal((await reserve(d,gid)).status,409)
    await say(c,'Text still works during transfers')
    await text(a,'Text still works during transfers').waitFor()
  }finally{release()}
  await all(p=>p.locator('article .file-row b',{hasText:filename}).waitFor())
  await b.unroute(pathMatch)
  await all(p=>pending(p,false))
  const posted=(await history(a,gid)).find(m=>m.file)
  assert(posted.file.name==='encrypted.bin'&&posted.file.size===file.length+32)
  envelopes(posted,ids)
  assert.equal((await call(e,'files/'+posted.file.id)).status,404)
  await Promise.all([a,c,d].map(download))
  await a.keyboard.press('Control+f')
  await groupSearch(a,'私用.zip',1)
  assert.equal(await a.textContent('.search-line bdi'),second.name)
  await a.click('#only-files')
  await groupSearch(a,'',1)
  const article=b.locator('article[data-mid="'+posted.id+'"]')
  await article.hover()
  await article.locator('[data-delete]').click()
  await b.click('#delete')
  await all(p=>p.locator('.file-row').waitFor({state:'detached'}))
  await a.waitForFunction(()=>document.querySelector('#search-status')?.textContent==='0 results')
  await a.click('#close-search')
  assert.equal((await call(a,'files/'+posted.file.id)).status,404)
  console.log('PASS UI upload held during inspection, text remains available, exact file on all recipients, deletion and search removal')

  const retained=await reserve(c,gid)
  assert.equal(retained.status,200)
  await all(p=>pending(p,true))
  assert.equal((await call(a,'users/'+fourth.id,'DELETE')).status,200)
  await d.waitForSelector('#password')
  await Promise.all([a,b,c].map(p=>pending(p,false)))
  assert.equal((await call(d,chatUrl(gid))).status,401)
  assert.equal((await call(c,'uploads/'+retained.data.id)).status,404)
  const changed=await info(a,gid)
  assert.deepEqual(changed.activeMembers,ids.slice(0,3).sort())
  const after='Only three recipients remain'
  await say(a,after)
  await text(b,after).waitFor()
  await text(c,after).waitFor()
  envelopes((await history(a,gid)).at(-1),ids.slice(0,3))
  await b.reload()
  await unlock(b,second.pw)
  await chat(b,gid)
  await text(b,after).waitFor()
  await b.click('#find-message')
  await groupSearch(b,notes[3],1)
  assert.equal(await b.textContent('.search-line bdi'),fourth.name)
  await b.click('#close-search')
  assert.deepEqual(await groupList(e),[])
  assert(!outsider.socket.some(s=>s.includes(gid)||s.includes(three)))
  for(const person of members){
    const traffic=[...person.posts,...person.frames,...person.socket].join(' ')
    for(const s of [...notes,first,filename,after,'Encrypted session files'])assert(!traffic.includes(s),'Plaintext in network transport')
  }
  console.log('PASS member removal cancels outstanding transfer, preserves history for survivors, encrypts only for remaining three, outsider has no group events')
}).catch(error=>{console.error(String(error.stack).slice(0,1300));process.exitCode=1})
