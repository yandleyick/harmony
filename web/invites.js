import {api,cleanupDialog,esc,icon} from './ui.js'

// Only this unlocked tab holds the reusable parts of the links. The server
// returns opaque references on refresh so lost links can still be canceled.
export function mountInvites(initial){
 let state=initial,local=new Map(),panel,confirmId='',listKey=''
 let stopped=false,writing=false,again=false,fresh=false,revision=0,timer
 const find=s=>panel.querySelector(s)
 const reference=id=>id.slice(0,6).toUpperCase()
 const expiry=new Intl.DateTimeFormat([], {month:'short',day:'numeric',hour:'numeric',minute:'2-digit'})
 function feedback(message='',error=false){
  if(!panel)return
  const el=find('#invite-feedback')
  el.textContent=message
  el.classList.toggle('error',error)
 }
 function clearSelection(){
  const box=find('#invite-manual')
  box.hidden=true
  box.value=''
 }
 function draw(){
  if(!panel)return
  const {limit,accepted,pending,remaining,links}=state
  const busy=!fresh||writing
  find('#invite-remaining').textContent=remaining
  find('#invite-pending').textContent=pending
  find('#invite-accepted').textContent=accepted
  find('#invite-role').textContent=limit>1?`You can invite ${limit} people. Each can invite one more person. Their guests can’t send invites.`:
   limit===1?'You can invite one person. Your guest can’t send invites.':'This account can’t send invites.'
  find('#invite-actions').hidden=!remaining
  const one=find('#create-invite'),all=find('#create-remaining')
  one.disabled=busy||!remaining
  one.classList.toggle('primary',remaining<=1)
  all.hidden=remaining<2
  all.disabled=busy||remaining<2
  all.textContent='Create '+remaining+' links'
  find('#invite-spent').hidden=!!(remaining||pending||!limit)
  find('#invite-main').hidden=!!confirmId
  find('#invite-prompt').hidden=!confirmId
  find('#confirm-invite-cancel').disabled=busy
  find('#keep-invite').disabled=writing
  find('#invite-pending-list').hidden=!pending
  find('#invite-lost').hidden=pending<=local.size
  find('#invite-save').hidden=!local.size
  const copyAll=find('#copy-all')
  copyAll.hidden=local.size<2
  copyAll.disabled=busy
  find('#invite-copy-count').textContent=local.size
  const list=find('#invite-links')
  // Keep the new batch first and in the same order as Copy all. The server
  // may return the other references in a different order on each refresh.
  const byID=new Map(links.map(item=>[item.id,item]))
  const ordered=[...local.keys()].map(id=>byID.get(id)).concat(
   links.filter(item=>!local.has(item.id)).sort((a,b)=>b.expiresAt-a.expiresAt||a.id.localeCompare(b.id)))
  const key=ordered.map(l=>(local.has(l.id)?'+':'-')+l.id).join('')
  if(key!==listKey){
   clearSelection()
   listKey=key
   list.innerHTML=ordered.map(({id,expiresAt},i)=>{
    const label=esc(reference(id)),saved=local.get(id)
    const copy='Copy invite link '+label,cancel='Cancel link '+label
    return `<div data-invite-id="${esc(id)}">
      <div>${saved?`<input ${i===0?'id="link"':''} data-invite-link aria-label="Invite link ${label}" autocomplete="off" spellcheck="false" readonly>`:'<span>Link unavailable here</span>'}
      <small><b>${label}</b> · Expires ${esc(expiry.format(expiresAt))}</small></div>
      ${saved?`<button class="ib" ${i===0?'id="copyInvite"':''} data-invite-copy title="${copy}" aria-label="${copy}">${icon('copy',18)}</button>`:''}
      <button class="ib" data-invite-cancel title="${cancel}" aria-label="${cancel}">${icon('trash-2',17)}</button>
     </div>`
   }).join('')
   for(const row of list.children){
    const id=row.dataset.inviteId,saved=local.get(id)
    if(!saved)continue
    const input=row.querySelector('input')
    input.value=saved.url
    input.onclick=()=>input.select()
    if(saved.copied)markCopied(row.querySelector('[data-invite-copy]'))
   }
  }
  for(const button of list.querySelectorAll('button'))button.disabled=busy
 }
 function apply(status){
  const links=status.links
  const ids=new Set(links.map(item=>item.id))
  for(const id of local.keys())if(!ids.has(id))local.delete(id)
  if(confirmId&&!ids.has(confirmId)){
   confirmId=''
   if(!writing)feedback('This link is no longer pending.')
  }
  state=status
  fresh=true
  clearTimeout(timer)
  if(links.length){
   const left=Math.min(...links.map(l=>l.expiresAt))-Date.now()
   // A clock ahead of the server must not cause a rapid refresh loop.
   timer=setTimeout(()=>{fresh=false;draw();refresh()},left>0?left+100:30000)
  }
  if(panel)find('#retry-invites').hidden=true
  draw()
 }
 async function refresh(){
  if(stopped)return
  if(writing){again=true;return}
  if(!panel&&!local.size)return
  const version=++revision
  try{
   const status=await api('invites')
   if(!stopped&&version===revision)apply(status)
  }catch{
   if(stopped||version!==revision)return
   fresh=false
   draw()
   if(panel){
    find('#retry-invites').hidden=false
    feedback('Couldn’t check pending links. Check your connection.',true)
   }
  }
 }
 async function change(count,id=''){
  if(stopped||writing||!fresh||!panel)return
  if(id?confirmId!==id:!count||count>state.remaining)return
  writing=true
  ++revision
  clearSelection()
  feedback(id?'Canceling link…':'Creating links…')
  draw()
  try{
   if(id){
    const status=await api('invites/'+id,undefined,'DELETE')
    if(stopped)return
    apply(status)
    feedback('Link canceled. Its slot is available again.')
   }else{
    const result=await api('invites',{count})
    if(stopped)return
    const batch=result.ids.map((key,i)=>[key,{url:location.origin+'/#invite='+result.invites[i]}])
    local=new Map([...batch,...local])
    apply(result.status)
    if(panel)find('#invite-links').scrollTop=0
    feedback()
   }
  }catch(e){
   if(stopped)return
   again=true
   fresh=false
   feedback(e.status===409?'Your invite count changed. Check the available slots and try again.':
    e.status===404?'That link was already used, canceled or expired.':e.message,true)
  }finally{
   writing=false
   confirmId=''
   if(!stopped){
    draw()
    // A notification can arrive before the POST response. Never let its
    // earlier snapshot erase links just returned by a successful request.
    if(again){again=false;refresh()}
   }
  }
 }
 function markCopied(button){
  button.innerHTML=icon('check',19)
  button.classList.add('copied')
 }
 async function copy(id){
  if(!fresh||writing||stopped||!panel)return
  const rows=id?[local.get(id)]:Array.from(local.values())
  if(!rows.length||!rows[0])return
  const text=rows.map(l=>l.url).join('\n'),view=panel,version=listKey
  clearSelection()
  try{
   await navigator.clipboard.writeText(text)
   if(stopped||view!==panel||version!==listKey)return
   if(id){
    local.get(id).copied=true
    markCopied(find(`[data-invite-id="${id}"] [data-invite-copy]`))
   }
   feedback(id?'Link '+reference(id)+' copied.':rows.length+' links copied. Send one line per person.')
  }catch{
   if(stopped||view!==panel||version!==listKey)return
   const field=id?find(`[data-invite-id="${id}"] input`):find('#invite-manual')
   field.value=text
   field.hidden=false
   field.focus()
   field.select()
   feedback('Use Copy on the selected text.',true)
  }
 }
 function open(root){
  if(stopped)return
  panel=root
  confirmId=listKey=''
  fresh=false
  panel.innerHTML=`<div id="invite-main">
    <div id="invite-status">
     <span><b id="invite-remaining"></b>Available</span><span><b id="invite-pending"></b>Pending</span><span><b id="invite-accepted"></b>Used</span>
    </div>
    <p id="invite-role"></p>
    <div class="group-caption">${icon('lock-keyhole',16)}<span><strong>Send one link privately per person.</strong> Anyone with a link can join, see member profiles and read new lobby posts.</span></div>
    <div id="invite-actions"><button class="primary" id="create-remaining"></button><button id="create-invite">Create one link</button></div>
    <p id="invite-spent">All your invitations have been used.</p>
    <section id="invite-pending-list">
     <div><b>Pending links</b><button id="copy-all" class="link">${icon('copy',16)} Copy all <span id="invite-copy-count"></span></button></div>
     <div id="invite-links"></div>
     <textarea id="invite-manual" autocomplete="off" spellcheck="false" aria-label="Copy selected invite links" readonly hidden></textarea>
     <p id="invite-save">Copy links before locking or reloading. Only this unlocked tab can display them.</p>
     <p id="invite-lost">Links from another session can’t be shown here. You can cancel an unused link to replace it.</p>
    </section>
    <p class="fine">Each link works once for 24 hours. Unused links free a slot when they expire or you cancel them. Removing a member doesn’t restore a used slot.</p>
    ${location.protocol==='http:'?'<p class="warning">Local links only work on this computer. Join in a separate browser profile.</p>':''}
   </div>
   <div id="invite-prompt" hidden>
    <h3></h3><p>This link will stop working immediately and its slot will become available again.</p>
    <button class="primary danger" id="confirm-invite-cancel">Cancel link</button><button id="keep-invite">Keep link</button>
   </div>
   <div id="invite-feedback" role="status"></div><button class="link" id="retry-invites" hidden>Try again</button>`
  cleanupDialog(()=>{
   panel.replaceChildren()
   panel=null
   confirmId=listKey=''
  })
  find('#create-invite').onclick=()=>change(1)
  find('#create-remaining').onclick=()=>change(state.remaining)
  find('#copy-all').onclick=()=>copy()
  find('#retry-invites').onclick=()=>{feedback();refresh()}
  find('#invite-links').onclick=e=>{
   const button=e.target.closest('button')
   if(!button||button.disabled)return
   const id=button.parentNode.dataset.inviteId
   if(button.hasAttribute('data-invite-copy'))return copy(id)
   confirmId=id
   feedback()
   find('#invite-prompt h3').textContent='Cancel link '+reference(id)+'?'
   draw()
   find('#keep-invite').focus()
  }
  find('#keep-invite').onclick=()=>{
   const id=confirmId
   confirmId=''
   draw()
   find(`[data-invite-id="${id}"] [data-invite-cancel]`)?.focus()
  }
  find('#confirm-invite-cancel').onclick=()=>change(0,confirmId)
  draw()
  refresh()
 }
 function destroy(){
  stopped=true
  clearTimeout(timer)
  local.clear()
  panel?.replaceChildren()
 }
 return {open,refresh,destroy}
}
