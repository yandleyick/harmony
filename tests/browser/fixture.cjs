const assert=require('node:assert/strict')
const {randomBytes,createHash}=require('node:crypto')
const fs=require('node:fs')
const os=require('node:os')
const path=require('node:path')
const {spawn,spawnSync}=require('node:child_process')
const {once}=require('node:events')
const {setTimeout:wait}=require('node:timers/promises')
const {parseArgs}=require('node:util')
const net=require('node:net')

const sha=b=>createHash('sha256').update(b).digest('hex')
const pass=()=>randomBytes(24).toString('hex')
const redact=text=>String(text).replace(/#invite=[^\s"'<>]+/gi,'#invite=[redacted]')
  .replace(/[A-Za-z0-9_-]{40,}/g,'[redacted]')
async function call(page,route,method='GET',body){
  return page.evaluate(async ({route,method,body})=>{
    const headers=body?{'Content-Type':'application/json'}:{}
    if(route==='me')headers['X-Harmony-Directory']='2'
    const r=await fetch('/api/'+route,{method,headers,body:JSON.stringify(body)})
    return {status:r.status,data:await r.json().catch(()=>null)}
  },{route,method,body})
}
async function get(page,route){
  const r=await call(page,route)
  assert.equal(r.status,200)
  return r.data
}
async function unlock(page,password){
  await page.fill('#password',password)
  await page.click('#signin .primary')
  await page.waitForFunction(()=>document.querySelector('#self small')?.textContent==='Online'||document.querySelector('#signin .error:not([hidden])'))
  if(!(await page.isVisible('#home')))throw Error('Login failed. '+await page.textContent('#signin .error'))
}
async function invite(page){
  await page.click('#invite')
  const [response]=await Promise.all([
    page.waitForResponse(r=>r.url().endsWith('/api/invites')&&r.request().method()==='POST'),
    page.click('#create-invite')
  ])
  assert.equal(response.status(),200)
  const {invite}=await response.json()
  assert(/^[0-9a-f]{64}$/.test(invite),'Invalid fixture invitation')
  const link=new URL(page.url()).origin+'/#invite='+invite
  await page.waitForFunction(value=>document.querySelector('#link')?.value===value,link)
  await page.click('#close')
  return link
}
async function chat(page,id){
  await page.locator('#people [data-id="'+id+'"]').click()
  await page.locator('#draft').waitFor()
  await page.waitForSelector('#intro,#older')
}
async function say(page,text){
  await page.fill('#draft',text)
  await page.click('#send')
  await page.locator('article .text').filter({hasText:text}).last().waitFor()
}
function serverPath(){
  const {values}=parseArgs({options:{server:{type:'string'}}})
  const file=values.server??process.env.HARMONY_TEST_SERVER??
    path.resolve(__dirname,'../../bin',process.platform==='win32'?'harmony-server.exe':'harmony')
  if(!path.isAbsolute(file)||/^[\\/]{2}/.test(file)||
     (process.platform==='win32'&&!/^[a-z]:[\\/]/i.test(file))){
    throw Error('--server must be an absolute local executable path.')
  }
  if(!fs.existsSync(file)||!fs.statSync(file).isFile()){
    throw Error('Missing Harmony server. Build it first or provide --server with an absolute executable path.')
  }
  fs.accessSync(file,fs.constants.X_OK)
  // Catch an accidental selection of the desktop launcher before executing
  // anything. Only run trusted server builds, this is not signature validation.
  const build=fs.readFileSync(file)
  if(!build.includes('Harmony listening at ')||!build.includes('owner-link.txt')){
    throw Error('Expected the Harmony server binary. The desktop launcher cannot host these tests.')
  }
  console.log('Fixture build',sha(build).slice(0,12))
  return file
}

async function localAddress(){
  const probe=net.createServer()
  probe.listen(0,'127.0.0.1')
  await once(probe,'listening')
  const addr='127.0.0.1:'+probe.address().port
  await new Promise(resolve=>probe.close(resolve))
  return addr
}

// No inherited service configuration, account credentials or proxy variables.
function localEnvironment(root){
  const env={HOME:root,TEMP:root,TMP:root,TMPDIR:root,USERPROFILE:root}
  for(const key of ['PATH','SystemRoot','WINDIR','PATHEXT','SystemDrive','LANG','LC_ALL','ProgramFiles','ProgramFiles(x86)','ProgramData']){
    if(process.env[key])env[key]=process.env[key]
  }
  if(process.platform==='win32'){
    env.HOMEDRIVE=root.slice(0,2)
    env.HOMEPATH=root.slice(2)
    env.LOCALAPPDATA=path.join(root,'AppData','Local')
    env.APPDATA=path.join(root,'AppData','Roaming')
    for(const folder of [env.LOCALAPPDATA,env.APPDATA])fs.mkdirSync(folder,{recursive:true})
  }
  return env
}

async function withServer(run,{args=[],publicLimit=0}={}){
  assert(Number.isInteger(publicLimit)&&publicLimit>=0&&publicLimit<=40)
  const executable=serverPath()
  const addr=await localAddress(),base='http://'+addr
  const temp=fs.realpathSync(os.tmpdir())
  const relative=path.relative(fs.realpathSync(path.resolve(__dirname,'../..')),temp)
  if(!path.isAbsolute(relative)&&relative!=='..'&&!relative.startsWith('..'+path.sep)){
    throw Error('Choose a temporary directory outside the Harmony source tree.')
  }
  const root=fs.mkdtempSync(path.join(temp,'harmony-browser-'))
  const env=localEnvironment(root)
  const errors=[],devices=[]
  let chrome,server
  try{
    // Playwright creates Chrome profiles and download scratch files via os.tmpdir().
    process.env.TMPDIR=process.env.TMP=process.env.TEMP=root
    delete process.env.SELENIUM_REMOTE_URL
    delete process.env.PW_TEST_CONNECT_WS_ENDPOINT
    delete process.env.PWDEBUG
    delete process.env.DEBUG
    const {chromium}=require('playwright')
    const service={...env,HARMONY_ADDR:addr,HARMONY_DATA:path.join(root,'data'),HARMONY_STORAGE_GIB:'18'}
    if(publicLimit)service.HARMONY_PUBLIC_LIMIT=String(publicLimit)
    server=spawn(executable,[],{cwd:root,env:service,windowsHide:true,stdio:['ignore','ignore','pipe']})
    let logs='',startupError
    server.once('error',err=>{startupError=err})
    server.stderr.on('data',s=>{logs+=String(s)})
    const setup=path.join(root,'data','owner-link.txt')
    const ready=()=>logs.includes('Harmony listening at '+base)&&fs.existsSync(setup)
    for(let n=0;n<150&&!ready()&&!startupError&&server.exitCode===null;n++)await wait(100)
    if(startupError)throw startupError
    if(!ready())throw Error('Local fixture startup failed. '+redact(logs.slice(-350)))
    // Windows Chrome uses the normal profile root for its default-directory
    // check. Playwright still creates a new --user-data-dir under root.
    const chromeEnv=process.platform==='win32'?{...env,USERPROFILE:process.env.USERPROFILE}:env
    chrome=await chromium.launch({headless:true,channel:'chrome',downloadsPath:root,env:chromeEnv,
      args:['--disable-background-networking','--disable-sync','--mute-audio','--no-proxy-server',
        '--disable-background-timer-throttling','--disable-renderer-backgrounding',
        '--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1',...args]})
    const browser={async newContext(options){
      const ctx=await chrome.newContext({locale:'en-US',...options})
      // Synthetic invitations never touch the host clipboard or system share sheet.
      await ctx.addInitScript(()=>{
        if(!Object.hasOwn(navigator,'clipboard'))Object.defineProperty(navigator,'clipboard',
          {configurable:true,value:{writeText:async()=>{}}})
        if(!Object.hasOwn(navigator,'share'))Object.defineProperty(navigator,'share',
          {configurable:true,value:undefined})
      })
      ctx.on('page',p=>{
        p.setDefaultTimeout(15000)
        p.on('pageerror',e=>errors.push(redact(e.message)))
      })
      await ctx.route(url=>/^https?:$/.test(url.protocol)&&url.origin!==base,route=>{
        errors.push('Blocked a non-fixture HTTP request')
        return route.abort()
      })
      await ctx.routeWebSocket(url=>url.origin!=='ws://'+addr,ws=>{
        errors.push('Blocked a non-fixture WebSocket')
        return ws.close()
      })
      return ctx
    }}
    async function join(name,link,options={}){
      const ctx=await browser.newContext({viewport:{width:1410,height:870},...options})
      const p=await ctx.newPage()
      const pw=pass()
      const d={p,ctx,name,pw,posts:[],frames:[],urls:[],socket:[]}
      devices.push(d)
      p.on('request',r=>{
        if(!/^https?:/.test(r.url()))return
        const url=new URL(r.url())
        if(url.origin!==base)errors.push('Unexpected external request')
        if(/[0-9a-f]{64}/i.test(url.pathname+url.search))errors.push('Unexpected token in a request URL')
        if(url.pathname.startsWith('/api/')){
          d.urls.push(r.method()+' '+url.pathname+url.search)
          if(r.headers()['content-type']==='application/json')d.posts.push(r.postData())
        }
      })
      p.on('websocket',ws=>{
        ws.on('framesent',f=>d.frames.push(String(f.payload)))
        ws.on('framereceived',f=>d.socket.push(String(f.payload)))
      })
      const url=link||fs.readFileSync(setup,'utf8').trim()
      assert.equal(new URL(url).origin,base)
      await p.goto(url)
      await p.fill('#name',name)
      assert(!new URL(p.url()).hash,'Registration left the invitation fragment in the address bar')
      await unlock(p,pw)
      d.id=(await get(p,'me')).me.id
      return d
    }
    // Change only this fixture's temporary, stopped database. All tabs
    // remain open so the test exercises the real reconnect and unlock paths.
    async function changeMember(name,args){
      const done=once(server,'exit')
      server.kill()
      await done
      const action=spawnSync(executable,[...args,'-data',service.HARMONY_DATA],
        {cwd:root,env:service,windowsHide:true,timeout:10000,encoding:'utf8',input:name})
      assert.equal(action.status,0,action.stderr)
      const report=JSON.parse(action.stdout)
      server=spawn(executable,[],{cwd:root,env:service,windowsHide:true,stdio:['ignore','ignore','pipe']})
      logs=''
      server.stderr.on('data',s=>{logs+=String(s)})
      for(let i=0;i<120&&!logs.includes('Harmony listening at '+base)&&server.exitCode===null;i++)await wait(50)
      assert(logs.includes('Harmony listening at '+base),'Fixture did not restart')
      return report
    }
    async function ownerOnly(name){
      const report=await changeMember(name,['member-visibility','-mode','owner-only'])
      assert(report.ownerAccess&&report.ownerOnly&&!report.shared&&!report.otherViewers&&!report.otherContacts)
    }
    async function grantAdmin({name,id}){
      const report=await changeMember(name,['member-admin','-mode','grant','-expect',sha(id)])
      assert(report.admin&&report.fingerprint===sha(id))
    }
    await run({root,base,browser,join,errors,devices,ownerOnly,grantAdmin})
    assert.deepEqual(errors,[])
    console.log('PASS no browser errors or non-local requests')
  }catch(e){
    if(errors.length)console.error('Browser errors',errors.map(redact))
    const shots=devices.length?fs.mkdtempSync(path.join(temp,'harmony-failure-')):null
    if(shots)console.error('Failure screenshots',shots)
    for(const {p,name} of devices){
      if(p.isClosed())continue
      console.error(name,redact(JSON.stringify(await p.evaluate(()=>({
        notice:document.querySelector('#toast')?.innerText,
        dialog:document.querySelector('#dialog-title')?.innerText,
        count:document.querySelector('#search-status')?.innerText,
        progress:document.querySelector('#search-progress')?.innerText,
        messages:document.querySelectorAll('article').length
      })).catch(()=>null))))
      await p.screenshot({path:path.join(shots,name+'-fail.png'),
        mask:[p.locator('#password,#link,#invite-manual,[data-invite-link]')]}).catch(()=>{})
    }
    throw Error(redact(e.stack||e))
  }finally{
    try{
      if(chrome)await chrome.close()
    }finally{
      if(server?.pid&&server.exitCode===null&&server.signalCode===null){
        const done=once(server,'exit')
        server.kill()
        await done
      }
      if(path.dirname(root)===temp&&path.basename(root).startsWith('harmony-browser-')&&
         fs.realpathSync(root)===root){
        fs.rmSync(root,{recursive:true,force:true,maxRetries:4,retryDelay:250})
      }
    }
  }
}
module.exports={withServer,assert,wait,fs,path,sha,call,get,invite,chat,say,unlock}
