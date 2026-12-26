import {$,api,avatar,bytes,cleanupDialog,dialog,esc,ib,icon,modal,notice} from './ui.js'
import {canAutoplay,centered,clamp,geometry,kind,playMotion,positionAll,slots,still,stopMotion,titles} from './profile-art.js'
import {inspectMedia,uploadProfile} from './profile-media.js'
const accept='image/png,image/jpeg,image/webp,image/avif,image/gif,video/webm,.png,.jpg,.jpeg,.avif,.webp,.gif,.webm,.apng'
const supported='PNG, JPEG, WebP, AVIF, GIF or WebM'

export async function editProfile({me,store}){
 let saved=store.get(me.id)
 if(!saved||saved.revision!==me.profile){
  dialog('Edit profile','<p id="opening-editor">Opening your profile…</p>')
  const marker=$('#opening-editor')
  try{saved=await store.load(me.id,true)}
  catch(e){marker.textContent=e.message;return}
  if(!marker.isConnected||!modal.open)return
 }
 const draft={},reads={},uploads=new Set(),sources={},controller=new AbortController()
 for(const slot of slots){
  const old=saved[slot]
  draft[slot]=old?{info:old,crop:{...old.crop}}:null
 }
 let active='avatar',busy=false,complete=false,drag=null
 const initial=avatar({...me,id:''},94,false)
 dialog('Edit profile',`<form id="profile-editor">
  <div class="profile-stage">
   <div id="edit-banner" tabindex="0" role="button" aria-label="Choose or reposition banner" class="profile-banner crop-frame"></div>
   <button type="button" class="banner-pick" id="pick-banner">${icon('image',16)} <span>Choose banner</span></button>
   <div class="card-row">
    <div class="avatar-wrap"><div id="edit-avatar" role="button" tabindex="0" aria-label="Choose or reposition profile picture" class="profile-avatar crop-frame"></div>
     ${ib('pick-avatar','camera','Change profile picture')}</div>
    <div class="identity"><h2 dir="auto">${esc(me.name)}</h2><small>${me.owner?'Server owner':'Member'}</small></div>
   </div>
  </div>
  <div class="edit-tools">
   <div class="slot-tabs">${slots.map(slot=>`<button type="button" id="tab-${slot}">${icon(slot==='avatar'?'circle-user-round':'panel-top',17)} ${titles[slot]}</button>`).join('')}</div>
   ${slots.map(slot=>`<input id="${slot}-file" type="file" accept="${accept}" aria-label="Choose ${titles[slot].toLowerCase()}" hidden>`).join('')}
   <div class="profile-controls">
    <div class="file-select">
     <button type="button" class="secondary-btn" id="pick-media">${icon('upload',16)} <span>Choose file</span></button>
     <div class="info-label"><b id="art-title"></b><small id="art-details"></small></div>
     ${ib('remove-media','trash-2','Remove media','red')}
    </div>
    <div class="framing" hidden>
     <div class="zoom-controls">
      ${icon('zoom-in',17)}<input id="crop-zoom" type="range" min="100" max="400" step="1" aria-label="Zoom">
      <output for="crop-zoom" id="crop-level">100%</output>
      <button type="button" id="fit" class="secondary-btn">Fit</button>
      ${ib('reset-crop','rotate-ccw','Reset framing')}
     </div>
     <small id="move-help"></small>
    </div>
   </div>
   <div class="profile-error" role="alert" hidden></div>
   <div id="profile-status" hidden>
    <small aria-live="polite"></small>
    <progress value="0" max="1"></progress>
   </div>
  <div class="profile-note">${icon('lock-keyhole',15)}<span>${me.directOnly?'The owner':'Members'} can open the full original, including cropped areas, metadata and any audio. Videos play muted.</span></div>
  </div>
  <div class="save-row"><button type="button" class="secondary-btn" id="cancel-profile">Cancel</button><button class="primary" type="submit" id="save-profile" disabled>Save changes ${icon('check',17)}</button></div>
 </form>`,'editor-dialog')
 const form=$('#profile-editor'),save=$('#save-profile'),error=$('.profile-error'),status=$('#profile-status')
 const frame=s=>$('#edit-'+s)
 const input=s=>$('#'+s+'-file')
 const current=()=>modal.open&&form.isConnected&&!controller.signal.aborted
 const dirty=()=>slots.some(slot=>draft[slot]?.file||!!draft[slot]!==!!saved[slot]||
  JSON.stringify(draft[slot]?.crop)!==JSON.stringify(saved[slot]?.crop))
 const leave=e=>{if(busy){e.preventDefault();e.returnValue=true}}
 window.addEventListener('beforeunload',leave)
 const discard=id=>controller.signal.reason!=='directory-reset'&&api('uploads/'+id,undefined,'DELETE').catch(()=>{})
 cleanupDialog(reason=>{
  controller.abort(reason)
  window.removeEventListener('beforeunload',leave)
  for(const slot of slots){
   reads[slot]?.abort()
   if(sources[slot])URL.revokeObjectURL(sources[slot])
  }
  stopMotion(form)
  if(!complete)for(const id of uploads)discard(id)
 })
 const problem=msg=>{error.textContent=msg;error.hidden=!msg}
 function showFrame(slot){
  const box=frame(slot),item=draft[slot]
  stopMotion(box)
  box.classList.toggle('vacant',!item)
  if(!item){
   box.innerHTML=slot==='avatar'?initial:''
   return
  }
  const f={...item.info,crop:item.crop}
  box.innerHTML=still(f,slot)
  if(canAutoplay(f))playMotion(box,f,slot,sources[slot])
 }
 function controls(){
  if(!current())return
  for(const slot of slots){
   const selected=slot===active
   $('#tab-'+slot).setAttribute('aria-pressed',String(selected))
   frame(slot).classList.toggle('current',selected)
   frame(slot).classList.toggle('movable',!!draft[slot]&&!draft[slot].crop.fit)
   frame(slot).ariaBusy=String(!!reads[slot])
  }
  $('#pick-banner span').textContent=draft.banner?'Change banner':'Choose banner'
  const item=draft[active],loading=!!reads[active]
  const f=item?.info
  $('#pick-media span').textContent=item?'Replace':'Choose file'
  $('#art-title').textContent=loading?'Preparing preview…':f?f.name:supported
  $('#art-title').title=f?.name||''
  $('#art-details').textContent=f?`${kind(f)} · ${f.width} × ${f.height} · ${bytes(f.size)}`:'Up to 4096 × 4096 · Drop a file here'
  $('#remove-media').hidden=!item&&!loading
  $('.framing').hidden=!item
  if(item){
   const c=item.crop
   $('#fit').setAttribute('aria-pressed',String(c.fit))
   $('#fit').title=c.fit?'Fill the frame':'Fit the entire original inside the frame'
   $('#fit').textContent=c.fit?'Fill':'Fit'
   $('#crop-zoom').disabled=c.fit||busy
   $('#crop-zoom').value=Math.round((c.fit?1:c.zoom)*100)
   $('#crop-level').textContent=$('#crop-zoom').value+'%'
   $('#move-help').textContent=c.fit?'The full original fits inside the frame.':`Drag the ${titles[active].toLowerCase()} to reposition, or use the arrow keys.`
   positionAll(frame(active),{...f,crop:c},active)
  }
  save.disabled=busy||slots.some(s=>reads[s])||!dirty()
 }
 function focus(slot){
  if(busy)return
  active=slot;controls()
 }
 function choose(slot){
  if(busy)return
  focus(slot);input(slot).click()
 }
 async function readFile(slot,file){
  if(!file||busy)return
  problem('')
  active=slot
  reads[slot]?.abort()
  const task=reads[slot]=new AbortController()
  controls()
  try{
   const info=await inspectMedia(file,task.signal)
   if(!current()||task.signal.aborted)return
   if(sources[slot])URL.revokeObjectURL(sources[slot])
   sources[slot]=info.motion?URL.createObjectURL(file.slice(0,file.size,info.type)):null
   draft[slot]={file,info:{...info,name:file.name,size:file.size},crop:centered()}
   showFrame(slot)
  }catch(e){
   if(current()&&!task.signal.aborted)problem(e.message||'Could not load this media.')
  }finally{
   if(reads[slot]===task){delete reads[slot];controls()}
  }
 }
 function shift(slot,x,y){
  const item=draft[slot]
  if(!item||item.crop.fit||busy)return
  item.crop.x=clamp(x);item.crop.y=clamp(y)
  controls()
 }
 for(const slot of slots){
  const box=frame(slot)
  showFrame(slot)
  input(slot).onchange=()=>{
   const file=input(slot).files[0]
   input(slot).value=''
   readFile(slot,file)
  }
  $('#pick-'+slot).onclick=()=>choose(slot)
  $('#tab-'+slot).onclick=()=>focus(slot)
  box.onclick=()=>{focus(slot);if(!draft[slot])choose(slot)}
  box.onpointerdown=e=>{
   if(busy||e.button!==0||!draft[slot])return
   focus(slot)
   const item=draft[slot]
   if(item.crop.fit)return
   const {w,h}=geometry({...item.info,crop:item.crop},slot)
   drag={slot,id:e.pointerId,left:e.clientX,top:e.clientY,x:item.crop.x,y:item.crop.y,
    dx:box.clientWidth*(w-1),dy:box.clientHeight*(h-1)}
   box.setPointerCapture(e.pointerId)
  }
  box.onpointermove=e=>{
   if(!drag||drag.id!==e.pointerId||drag.slot!==slot)return
   const {x,y,left,top,dx,dy}=drag
   shift(slot,dx>0?x-(e.clientX-left)/dx:x,dy>0?y-(e.clientY-top)/dy:y)
  }
  box.onpointerup=box.onpointercancel=box.onlostpointercapture=()=>{drag=null}
  box.onkeydown=e=>{
   if(busy)return
   if(e.key==='Enter'||e.key===' '){e.preventDefault();choose(slot);return}
   const c=draft[slot]?.crop
   if(!c||!e.key.startsWith('Arrow'))return
   e.preventDefault();focus(slot)
   const step=e.shiftKey?.1:.025
   shift(slot,c.x+(e.key==='ArrowRight'?-step:e.key==='ArrowLeft'?step:0),c.y+(e.key==='ArrowDown'?-step:e.key==='ArrowUp'?step:0))
  }
 }
 form.ondragover=e=>{if(!busy&&e.dataTransfer.types.includes('Files')){e.preventDefault();e.dataTransfer.dropEffect='copy'}}
 form.ondrop=e=>{
  e.preventDefault();e.stopPropagation()
  const slot=e.target.closest('#edit-banner,#pick-banner')?'banner':e.target.closest('.avatar-wrap')?'avatar':active
  readFile(slot,e.dataTransfer.files[0])
 }
 form.onpaste=e=>{if(e.clipboardData?.files.length){e.preventDefault();readFile(active,e.clipboardData.files[0])}}
 $('#pick-media').onclick=()=>choose(active)
 $('#remove-media').onclick=()=>{
  if(busy)return
  problem('')
  reads[active]?.abort();delete reads[active]
  if(sources[active])URL.revokeObjectURL(sources[active])
  sources[active]=null;draft[active]=null
  showFrame(active);controls()
 }
 $('#crop-zoom').oninput=e=>{draft[active].crop.zoom=+e.target.value/100;controls()}
 $('#fit').onclick=()=>{const c=draft[active].crop;c.fit=!c.fit;controls()}
 $('#reset-crop').onclick=()=>{draft[active].crop=centered();controls()}
 $('#cancel-profile').onclick=()=>modal.close()
 function lock(state){
  busy=state
  for(const el of form.querySelectorAll('button,input'))if(el.id!=='cancel-profile')el.disabled=state
  status.hidden=!state
  $('#cancel-profile').textContent=state?'Cancel upload':'Cancel'
  save.textContent=state?'Saving…':'Save changes'
  controls()
 }
 form.onsubmit=async e=>{
  e.preventDefault()
  if(busy||save.disabled)return
  problem('');lock(true)
  const total=slots.reduce((n,s)=>n+(draft[s]?.file?.size||0),0)
  const result={avatar:null,banner:null}
  let done=0
  try{
   for(const slot of slots){
    const item=draft[slot]
    if(!item)continue
    let info=item.info
    if(item.file){
     info=await uploadProfile(item.file,slot,info,controller.signal,n=>{
      status.querySelector('small').textContent=`Encrypting and uploading · ${bytes(done+n)} of ${bytes(total)}`
      status.querySelector('progress').value=(done+n)/total
     })
     if(!current()){await discard(info.id);return}
     uploads.add(info.id);done+=item.file.size
    }
    result[slot]={...info,crop:{...item.crop}}
   }
   if(!current())return
   status.querySelector('small').textContent='Saving your profile…'
   status.querySelector('progress').value=1
   $('#cancel-profile').disabled=true
   await store.publish(saved.revision,result)
   complete=true;uploads.clear()
   if(current()){modal.close();notice('Profile updated')}
  }catch(e){
   await Promise.all([...uploads].map(discard))
   uploads.clear()
   if(!current())return
   $('#cancel-profile').disabled=false
   lock(false)
   problem(e.status===409?'Your profile or member list changed. Reopen the editor to try again.':e.message)
  }
 }
 controls()
}
