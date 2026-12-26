import {$,avatar,bytes,cleanupDialog,dialog,esc,ib,icon,modal,notice,setAvatarImage} from './ui.js'
import {download} from './attachments.js'
import {urlFor} from './playback.js'
import {profileStore} from './profile-store.js'
import {canAutoplay,kind,playMotion,posterURL,slots,still,stopMotion,titles} from './profile-art.js'

export function mountProfiles({me,people,user,keys,select,verify}){
 const thumbs=new Map()
 let hover,hoverTimer,activeCard,closed=false
 const store=profileStore({me,people,user,keys,updated})
 function thumbnail(uid){
  const thumb=thumbs.get(uid)
  if(!thumb)return ''
  return `<span class="profile-thumb">${still(thumb.file,'avatar',thumb.url)}</span>`
 }
 setAvatarImage(thumbnail)
 function updated(uid,record){
  const previous=thumbs.get(uid)
  if(previous)URL.revokeObjectURL(previous.url)
  thumbs.delete(uid)
  if(record?.avatar){
   const file=record.avatar
   thumbs.set(uid,{file,url:posterURL(file.poster)})
  }
  for(const el of document.querySelectorAll(`.avatar[data-person="${CSS.escape(uid)}"]`)){
   const old=el.querySelector('.profile-thumb')
   if(old){stopMotion(old);old.remove()}
   if(record?.avatar)el.insertAdjacentHTML('beforeend',thumbnail(uid))
  }
  if(closed)return
  if(activeCard===uid&&$('#profile-card')&&modal.open)showCard(user(uid),record||{})
  if($('#profile-original')?.dataset.owner===uid)modal.close()
 }
 function stopHover(){
  clearTimeout(hoverTimer)
  stopMotion(hover)
  hover=null
 }
 // A contact list uses only the small poster. Animate just the one icon
 // under the pointer after a short dwell, never every message in a thread.
 function over(e){
  if(e.pointerType!=='mouse'||document.hidden||modal.open)return
  const el=e.target.closest('.avatar[data-person]')
  if(!el||el.contains(e.relatedTarget))return
  const file=thumbs.get(el.dataset.person)?.file
  if(!canAutoplay(file)||file.size>16*1024**2)return
  stopHover()
  hover=el
  hoverTimer=setTimeout(()=>{
   if(el.isConnected&&!document.hidden&&!modal.open&&el.matches(':hover')){
    playMotion(el.querySelector('.profile-thumb'),file,'avatar')
   }
  },440)
 }
 document.addEventListener('pointerover',over)
 document.addEventListener('pointerout',e=>{if(hover?.contains(e.target)&&!hover.contains(e.relatedTarget))stopHover()})
 document.addEventListener('visibilitychange',()=>{
  if(document.hidden)stopHover()
  if(!$('#profile-card'))return
  for(const el of $('#profile-card').querySelectorAll('video')){
   if(document.hidden)el.pause()
   else el.play().catch(()=>{})
  }
 })
 async function beginEdit(){
  stopHover()
  const marker=$('#edit-profile')||$('#card-edit')
  try{
   const {editProfile}=await import('./profile-editor.js')
   if(!closed&&marker?.isConnected&&modal.open)await editProfile({me,store})
  }catch{if(!closed)notice('Could not load the profile editor. Refresh and try again.')}
 }
 function original(u,slot,f){
  const url=urlFor(f)
  const media=f.type==='video/webm'?`<video autoplay muted loop playsinline controls controlslist="nodownload" src="${url}" poster="${f.poster}"></video>`:
          `<img draggable="false" src="${url}" alt="${esc(u.name)}’s ${titles[slot].toLowerCase()}">`
  dialog(titles[slot],`<div id="profile-original" data-owner="${u.id}" tabindex="0">${media}</div>
   <div class="original-actions">
    <button class="secondary-btn" id="back-card">${icon('arrow-left',16)} Profile</button>
    <span>${esc(kind(f))} · ${f.width} × ${f.height} · ${bytes(f.size)}</span>
    ${ib('native','zoom-in','View actual pixels')}
    ${download(f)}
   </div>`,'original-dialog')
  const panel=$('#profile-original'),el=panel.firstElementChild
  el.onerror=()=>{panel.textContent='Could not open this original. It may have been replaced.'}
  $('#back-card').onclick=()=>open(u.id)
  $('#native').onclick=()=>{
   const large=panel.classList.toggle('actual')
   $('#native').innerHTML=icon(large?'zoom-out':'zoom-in')
   $('#native').title=$('#native').ariaLabel=large?'Fit in window':'View actual pixels'
   if(large){
    panel.scrollLeft=(panel.scrollWidth-panel.clientWidth)/2
    panel.scrollTop=(panel.scrollHeight-panel.clientHeight)/2
   }
  }
  if(el.tagName==='IMG')el.onclick=()=>$('#native').click()
  cleanupDialog(()=>{if(el.tagName==='VIDEO')el.pause();el.onerror=null;el.removeAttribute('src')})
 }
 function showCard(u,record){
  if(!u||closed)return
  const self=u.id===me.id
  const controls=self?`<button id="card-edit" class="primary">${icon('pencil',17)} Edit profile</button>`:
   `<button id="card-message" class="primary" ${u.revoked?'disabled':''}>${icon('message-circle',17)} Message</button>
    ${ib('card-verify','shield-check','Verify encryption')}`
  function frame(slot){
   const f=record[slot]
   if(!f)return `<div class="profile-${slot} vacant">${slot==='avatar'?avatar(u,96,false):''}</div>`
   return `<button class="profile-${slot} crop-frame" id="profile-${slot}" title="Open original ${titles[slot].toLowerCase()}" aria-label="View original ${titles[slot].toLowerCase()}">
    ${still(f,slot)}<span class="expand-art">${icon('expand',16)}</span></button>`
  }
  const moving=slots.some(slot=>record[slot]?.motion)
  dialog('Member profile',`<section id="profile-card">
   ${frame('banner')}
   <div class="card-row">${frame('avatar')}
    <div><h2 dir="auto">${esc(u.name)}</h2><small><i class="status-dot ${u.online||self?'here':''}"></i>${u.revoked?'Access removed':u.online||self?'Online':'Offline'}${u.owner?' · Server owner':''}</small></div>
    ${moving?ib('card-motion','play','Play animation'):''}
   </div>
   <div class="card-actions">${controls}</div>
   <div class="card-caption">${icon('lock-keyhole',13)} ${u.directOnly?'Shared only with the owner':'Shared with Harmony members'}</div>
  </section>`,'member-card')
  activeCard=u.id
  const root=$('#profile-card')
  function motion(on,auto=false){
   let playing=false
   for(const slot of slots){
    const f=record[slot],frame=$('#profile-'+slot)
    if(!f?.motion)continue
    if(on&&(!auto||canAutoplay(f))){playMotion(frame,f,slot);playing=true}
    else stopMotion(frame)
   }
   const btn=$('#card-motion')
   if(!btn)return
   btn.title=btn.ariaLabel=playing?'Pause animation':'Play animation'
   btn.innerHTML=icon(playing?'pause':'play',17)
   btn.onclick=()=>motion(!playing)
  }
  for(const slot of slots){
   if(record[slot])$('#profile-'+slot).onclick=()=>original(u,slot,record[slot])
  }
  motion(true,true)
  if(self)$('#card-edit').onclick=beginEdit
  else{
   $('#card-message').onclick=()=>{modal.close();select(u.id)}
   $('#card-verify').onclick=()=>verify(u)
  }
  cleanupDialog(()=>{activeCard=null;stopMotion(root)})
 }
 async function open(uid){
  const u=user(uid)
  if(!u)return
  stopHover()
  const prior=store.get(uid)
  if((prior&&prior.revision===u.profile)||!u.profile||u.revoked)return showCard(u,prior||{})
  dialog('Member profile','<p id="opening-profile">Opening encrypted profile…</p>')
  const marker=$('#opening-profile')
  try{
   const record=await store.load(uid)
   if(marker.isConnected&&modal.open)showCard(u,record)
  }catch(e){if(marker.isConnected)marker.textContent=e.message}
 }
 $('#self').onclick=()=>open(me.id)
 function destroy(){
  closed=true;stopHover()
  if(modal.open)modal.close()
  store.destroy()
  setAvatarImage(()=>'')
 }
 return {...store,edit:beginEdit,open,destroy}
}
