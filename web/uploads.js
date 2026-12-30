import {CHUNK,cipherSize,newFile,validSize} from './privacy.js'
import {$,api,bytes,esc,icon,fileIcon,ib,notice} from './ui.js'

const chunk=CHUNK+16
const wait=ms=>new Promise(resolve=>setTimeout(resolve,ms))

// A small local poster ships inside the encrypted message, so scrolling
// through a chat never starts fetching every video in it.
async function poster(file){
 if(!/^video\/(mp4|webm|ogg|quicktime)$/.test(file.type))return ''
 const v=document.createElement('video'),url=URL.createObjectURL(file)
 v.muted=true;v.preload='auto';v.playsInline=true
 let timer
 try{
  await new Promise((ok,fail)=>{
   timer=setTimeout(fail,3800)
   v.onloadedmetadata=()=>{v.currentTime=Number.isFinite(v.duration)?Math.min(.75,v.duration*.12):.1}
   v.onseeked=ok;v.onerror=fail;v.src=url
  })
  if(!v.videoWidth||!v.videoHeight)return ''
  const c=document.createElement('canvas')
  const scale=Math.min(1,480/v.videoWidth,288/v.videoHeight)
  c.width=Math.max(1,Math.round(v.videoWidth*scale));c.height=Math.max(1,Math.round(v.videoHeight*scale))
  c.getContext('2d').drawImage(v,0,0,c.width,c.height)
  for(const quality of [.76,.55,.31]){
   const data=c.toDataURL('image/webp',quality)
   if(data.length<14500)return data
  }
 }catch{}finally{
  clearTimeout(timer);v.onerror=null;v.removeAttribute('src');v.load();URL.revokeObjectURL(url)
 }
 return ''
}

// Only one slice is sent at a time. The server's offset is authoritative,
// including when the response to a successful PATCH went missing.
function patch(job,end,bytes,update){
 return new Promise((ok,fail)=>{
  const xhr=job.xhr=new XMLHttpRequest()
  const lost=()=>fail(Object.assign(new Error('Upload interrupted.'),{status:0}))
  xhr.open('PATCH','/api/uploads/'+job.id)
  xhr.responseType='json'
  xhr.timeout=300000
  xhr.setRequestHeader('Upload-Offset',String(job.offset))
  xhr.setRequestHeader('Content-Type','application/octet-stream')
  xhr.upload.onprogress=e=>{job.sent=job.offset+e.loaded;update()}
  xhr.onerror=xhr.ontimeout=xhr.onabort=lost
  xhr.onload=()=>{
   if(xhr.status>=200&&xhr.status<300&&xhr.response?.offset===end)ok(end)
   else fail(Object.assign(new Error(xhr.response?.error||'Could not save this chunk.'),{status:xhr.status>=200&&xhr.status<300?409:xhr.status}))
  }
  // Keep the body blob-backed. With a controlling service worker, Chromium
  // can retain an extra copy of every typed-array request until a later GC.
  xhr.send(new Blob([bytes]))
 })
}

function validOffset(job,n){
 if(!Number.isSafeInteger(n)||n<0||n>job.total||(n!==job.total&&n%chunk!==0))
  throw Error('Invalid upload offset. Reattach this file.')
 return n
}

// Retain only one encrypted chunk while retrying it. On a lost response the
// server may already have committed the block, including a short final one.
async function sendPart(job,part,update){
 const end=job.offset+part.length
 if(end!==Math.min(job.total,job.offset+chunk))throw Error('Incomplete encrypted chunk.')
 for(let attempt=0;job.phase==='sending';attempt++){
  try{
   if(attempt){
    if(job.row?.isConnected)job.row.querySelector('small').textContent='Reconnecting…'
    await wait(500*2**(attempt-1))
    if(job.phase!=='sending')break
    const cursor=validOffset(job,(await api('uploads/'+job.id)).offset)
    if(cursor===end)return end
    if(cursor!==job.offset)throw Error('Unexpected upload offset. Reattach this file.')
    if(job.phase!=='sending')break
   }
   return await patch(job,end,part,update)
  }catch(err){
   if(job.phase!=='sending')break
   const retry=err instanceof TypeError||[0,408,409,429,500,502,503,504].includes(err.status)||
     (err.status===400&&/interrupted/i.test(err.message))
   if(!retry||attempt>=4)throw err
  }
 }
 return job.offset
}
export function createUploads({peer,changed,delivered,encode,group}){
 const jobs=[]
 let active
 const selected=()=>jobs.filter(j=>j.peer===peer())
 const staged=()=>selected().filter(j=>j.phase==='staged')
 function add(files){
  if(!peer()||!files.length)return
  const room=group?.(peer())
  if(room){
   if(room.uploadBy)return notice('A group file is already uploading. Wait for it to finish.')
   if(selected().length)return notice('Send or remove the current group file first.')
   if(files.length>1)return notice('Choose one file at a time for a group.')
  }
  for (const file of files){
   if(!validSize(file.size)){notice(file.name+' must be between 1 byte and 16 GiB.');continue}
   jobs.push({file,total:cipherSize(file.size),meta:newFile(file),peer:peer(),key:crypto.randomUUID(),phase:'staged',offset:0,sent:0})
  }
  render()
 }
 function render(){
  const el=$('#transfers')
  el.replaceChildren()
  for(const job of selected()){
   const {file,phase,key}=job
   const row=document.createElement('div')
   row.className='transfer'
   const canPause=['queued','sending'].includes(phase)
   const canResume=['paused','error'].includes(phase)
   row.innerHTML=`<div class="tile">${icon(fileIcon(file),21)}</div>
      <div><b dir="auto">${esc(file.name)}</b><small></small><progress max="${job.total}"></progress></div>
      ${canPause?ib('pause'+key,'pause','Pause upload'):canResume?ib('play'+key,'play','Resume upload'):''}
      ${phase==='posting'?'':ib('cancel'+key,'x',phase==='staged'?'Remove attachment':'Cancel upload')}`
   job.row=row
   el.append(row)
   if(canPause)$('#pause'+key).onclick=()=>{job.phase='paused';job.xhr?.abort();render()}
   if(canResume)$('#play'+key).onclick=()=>{job.phase='queued';render();pump()}
   if(phase!=='posting')$('#cancel'+key).onclick=()=>cancel(job)
   update(job)
  }
  changed()
 }
 function update(j){
  if(!j.row?.isConnected)return
  const bar=j.row.querySelector('progress'), line=j.row.querySelector('small')
  bar.hidden=j.phase==='staged'
  bar.value=j.sent
  const pct=Math.floor(100*j.sent/j.total)
  line.textContent=({staged:bytes(j.file.size),queued:'Queued',paused:`Paused · ${pct}%`,posting:'Sending message…',error:j.error,sending:`${bytes(Math.round(j.sent/j.total*j.file.size))} of ${bytes(j.file.size)} · ${pct}%`})[j.phase]
  line.title=line.textContent
 }
 const abortRemote=j=>{if(j.id)api('uploads/'+j.id,undefined,'DELETE').catch(()=>{})}
 function remove(j){
  const n=jobs.indexOf(j)
  if(n!==-1) jobs.splice(n,1)
  render()
 }
 function cancel(j){
  j.phase='canceled'
  j.xhr?.abort()
  abortRemote(j)
  remove(j)
 }
 // Directory changes invalidate this page, not the server's reservations.
 function detach(){
  for(const j of jobs.splice(0)){
   j.phase='paused'
   j.xhr?.abort()
  }
 }
 async function pump(){
  if(active)return
  const j=active=jobs.find(job=>job.phase==='queued')
  if(!j)return
  const {file,peer}=j
  const preview=poster(file)
  let worker
  const partFor=()=>new Promise((ok,fail)=>{
   const failed=()=>fail(new Error('Could not read or encrypt this file. Reattach it and try again.'))
   worker.onmessage=ev=>ev.data instanceof Uint8Array?ok(ev.data):failed()
   worker.onerror=worker.onmessageerror=failed
   worker.postMessage({file,meta:j.meta,offset:j.offset})
  })
  j.phase='sending'
  render()
  try{
   worker=new Worker('/encrypt-worker.js',{type:'module'})
   if(!j.id){
    const info=await api('uploads',{peer,name:'encrypted.bin',size:j.total,type:'application/octet-stream'})
    if(!/^[a-f0-9]{32}$/.test(info.id))throw Error('Could not start the upload.')
    j.id=info.id
    if(info.offset!==0)throw Error('Unexpected upload offset. Reattach this file.')
   }else{
    j.offset=validOffset(j,(await api('uploads/'+j.id)).offset)
   }
   if(j.phase==='canceled')return abortRemote(j)
   j.sent=j.offset
   update(j)
   while(j.offset<j.total&&j.phase==='sending'){
    const part=await partFor()
    if(j.phase!=='sending')return
    j.offset=await sendPart(j,part,()=>update(j))
    j.sent=j.offset
   }
   if(j.phase!=='sending')return
   const thumbnail=await preview
   if(j.phase!=='sending')return
   if(thumbnail)j.meta.poster=thumbnail
   j.phase='posting';render()
   const msg=await api('messages',{peer,text:encode(peer,j.text,{...j.meta,id:j.id}),file:j.id})
   delivered(msg);remove(j)
  }catch(err){
   if(['sending','posting'].includes(j.phase)){
    j.phase='error';j.error=err.message
    if(err.status===404){j.id=null;j.meta=newFile(file);j.sent=j.offset=0}
    render();notice('Upload paused. '+err.message)
   }
  }finally{worker?.terminate();j.xhr=null;active=null;pump()}
 }
 function submit(text){
  staged().forEach((j,i)=>{j.phase='queued';j.text=i?'':text})
  render();pump()
 }
 window.addEventListener('beforeunload',e=>{
  if(jobs.length){e.preventDefault();e.returnValue=true}
 })
 return {add,render,submit,detach,cancelFor:id=>jobs.filter(j=>j.peer===id).forEach(cancel),
  has:()=>staged().length>0,pending:()=>jobs.length>0,running:id=>jobs.some(j=>j.id===id),clear:()=>[...jobs].forEach(cancel)}
}
