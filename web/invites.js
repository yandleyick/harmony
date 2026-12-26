import {api,cleanupDialog,esc,icon} from './ui.js'

const publicLink=location.origin+'/#join'
const privateLink=token=>location.origin+'/#invite='+token
const reference=id=>id.slice(0,6).toUpperCase()
const expiry=new Intl.DateTimeFormat([], {month:'short',day:'numeric',hour:'numeric',minute:'2-digit'})

function supportsShare(){
 try{return !!navigator.share&&(!navigator.canShare||navigator.canShare({url:location.origin}))}
 catch{return false}
}

// Start the clipboard operation during the original click. Some browsers
// require user activation even when the link must be created asynchronously.
function prepareCopy(request,current){
 if(!window.ClipboardItem||!navigator.clipboard?.write)return
 const data=request.then(result=>{
  if(!current())throw Error('Dialog closed')
  return new Blob([privateLink(result.invites[0])],{type:'text/plain'})
 })
 // An implementation may reject the item before reading its contents.
 data.catch(()=>{})
 try{
  return navigator.clipboard.write([new ClipboardItem({'text/plain':data})]).then(()=>true,()=>false)
 }catch{}
}

const privatePanel=`<div id="invite-main">
 <div id="invite-status">
  <span><b id="invite-remaining"></b>Available</span><span><b id="invite-pending"></b>Pending</span><span><b id="invite-accepted"></b>Used</span>
 </div>
 <p id="invite-role"></p>
 <div id="invite-actions">
  <button class="primary" id="create-invite">${icon('link',18)}Create &amp; copy one link</button>
  <div id="invite-batch">
   <label for="invite-quantity">Batch size</label>
   <select id="invite-quantity"></select>
   <button class="invite-secondary" id="create-remaining"></button>
  </div>
 </div>
 <p id="invite-spent">All your invitations have been used.</p>
 <section id="invite-pending-list" aria-labelledby="invite-heading">
  <div class="invite-line">
   <b id="invite-heading">Pending links</b>
   <button id="copy-all" class="link">${icon('copy',16)}Copy all (<span id="invite-copy-count"></span>)</button>
  </div>
  <button id="copy-next" class="invite-secondary">${icon('copy',17)}Copy next link<span id="next-left"></span></button>
  <textarea id="invite-manual" autocomplete="off" spellcheck="false" aria-label="Copy selected invite links" readonly hidden></textarea>
  <div id="invite-links" role="list" aria-label="Pending invitations"></div>
  <p id="invite-save">Copy links before locking or reloading. Only this unlocked tab can display them.</p>
  <p id="invite-lost">Some links were created in another tab or before locking. Cancel an unused link to free its spot.</p>
 </section>
 <div class="group-caption">${icon('lock-keyhole',16)}<span><strong>Send one link privately per person.</strong> Each works once for 24 hours. Anyone with a link can join, see member profiles and read new lobby posts.</span></div>
 <p class="fine">Expired and canceled links free up spots. Removing a member doesn’t restore a used spot.</p>
</div>
<div id="invite-prompt" hidden>
 <h3></h3><p>This link will stop working immediately and its spot will become available again.</p>
 <button class="primary danger" id="confirm-invite-cancel">Cancel link</button><button class="invite-secondary" id="keep-invite">Keep link</button>
</div>`

const publicPanel=`<div id="public-invites">
 <div id="public-summary">
  <div class="invite-line"><b id="public-state"></b><span id="public-count"><b id="public-remaining"></b> of <span id="public-limit"></span> spots left</span></div>
  <progress id="public-progress" aria-label="Public spots used"></progress>
 </div>
 <p id="public-help"></p>
 <div id="public-actions">
  <label for="public-invite-link">Public signup link</label>
  <input id="public-invite-link" autocomplete="off" spellcheck="false" readonly>
  <div class="invite-line">
   <button class="primary" id="copy-public">${icon('copy',17)}Copy signup link</button>
   <button class="invite-secondary" id="share-public">${icon('upload',17)}Share</button>
  </div>
 </div>
 <div class="invite-line" id="enrollment-control">
  <small>Existing members can still sign in while signups are paused.</small>
  <button id="toggle-enrollment" class="invite-secondary"></button>
 </div>
</div>`

// Only the unlocked tab holds one-use tokens. A refresh returns opaque IDs,
// allowing cancellation from another device without disclosing the links.
export function mountInvites(initial,owner=false,enrollment){
 const publicMode=!!owner&&!!enrollment
 const shareable=supportsShare()
 let state=initial,local=new Map(),panel,confirmId='',listKey=''
 let stopped=false,writing=false,sending=false,again=false,fresh=false,revision=0,timer
 const find=s=>panel.querySelector(s)
 const busy=()=>!fresh||writing||sending||stopped
 const unshared=()=>[...local].filter(([,entry])=>!entry.done).map(([id])=>id)

 function feedback(message='',error=false){
  if(!panel)return
  const el=find('#invite-feedback')
  el.textContent=message
  el.classList.toggle('error',error)
 }
 function clearSelection(){
  const box=find('#invite-manual')
  if(!box)return
  box.hidden=true
  box.value=''
  box.oncopy=null
 }
 function drawPublic(){
  const {limit,remaining,paused}=enrollment
  const available=limit>0&&remaining>0&&!paused
  const status=!limit?'Disabled':paused?'Paused':!remaining?'Full':'Open'
  find('#public-state').textContent=status==='Full'?'Server full':'Signups '+status.toLowerCase()
  find('#public-summary').classList.toggle('open',available)
  find('#public-count').hidden=!limit
  find('#public-remaining').textContent=remaining
  find('#public-limit').textContent=limit
  const meter=find('#public-progress')
  meter.hidden=!limit
  meter.max=limit||1
  meter.value=limit-remaining
  find('#public-help').textContent=!limit?'Public signups are disabled in the server configuration.':
   paused?'Resume signups to use the same link again.':
   !remaining?'All public signup spots have been taken.':
   'Share this one link with everyone. Anyone with it can join while spots are available.'
  find('#public-actions').hidden=!available
  find('#copy-public').disabled=find('#share-public').disabled=busy()
  find('#enrollment-control').hidden=!limit
  const toggle=find('#toggle-enrollment')
  toggle.textContent=paused?'Resume signups':'Pause signups'
  toggle.disabled=busy()||!limit
 }

 function draw(){
  if(!panel)return
  if(publicMode)return drawPublic()
  const {limit,accepted,pending,remaining,links}=state
  const locked=busy()
  find('#invite-remaining').textContent=remaining
  find('#invite-pending').textContent=pending
  find('#invite-accepted').textContent=accepted
  find('#invite-role').textContent=limit>1?`You can invite ${limit} people. Each can invite one more person.`:
   limit===1?'You can invite one person. Your guest can’t send invites.':'This account can’t send invites.'
  find('#invite-actions').hidden=!remaining
  find('#create-invite').disabled=locked||!remaining
  find('#invite-batch').hidden=remaining<2
  const quantity=find('#invite-quantity')
  if(quantity.options.length!==Math.max(0,remaining-1)){
   const prior=Number(quantity.value)
   quantity.replaceChildren(...Array.from({length:remaining-1},(_,i)=>new Option(String(i+2))))
   quantity.value=String(Math.min(prior||remaining,remaining))
  }
  quantity.disabled=locked
  const batch=find('#create-remaining')
  batch.disabled=locked||remaining<2
  batch.textContent='Create '+quantity.value+' links'
  find('#invite-spent').hidden=!!(remaining||pending||!limit)
  find('#invite-main').hidden=!!confirmId
  find('#invite-prompt').hidden=!confirmId
  find('#confirm-invite-cancel').disabled=locked
  find('#keep-invite').disabled=writing
  find('#invite-pending-list').hidden=!pending
  find('#invite-lost').hidden=pending<=local.size
  find('#invite-save').hidden=!local.size
  find('#copy-all').hidden=local.size<2
  find('#copy-all').disabled=locked
  find('#invite-copy-count').textContent=local.size
  const left=unshared().length
  find('#copy-next').hidden=!left
  find('#copy-next').disabled=locked||!left
  find('#next-left').textContent=left+' left'
  const list=find('#invite-links')
  // The newest batch comes first in the list and in both copy actions.
  const byID=new Map(links.map(item=>[item.id,item]))
  const ordered=[...local.keys()].map(id=>byID.get(id)).concat(
   links.filter(item=>!local.has(item.id)).sort((a,b)=>b.expiresAt-a.expiresAt||a.id.localeCompare(b.id)))
  const key=ordered.map(l=>(local.has(l.id)?'+':'-')+l.id+':'+l.expiresAt).join(',')
  if(key!==listKey){
   clearSelection()
   listKey=key
   list.innerHTML=ordered.map(({id,expiresAt},i)=>{
    const label=esc(reference(id)),saved=local.has(id)
    const copy='Copy invite link '+label,cancel='Cancel link '+label,share='Share invite link '+label
    return `<div role="listitem" data-invite-id="${esc(id)}">
      <div>${saved?`<input ${i===0?'id="link"':''} data-invite-link aria-label="Invite link ${label}" autocomplete="off" spellcheck="false" readonly>`:'<span>Link unavailable here</span>'}
      <small><b>${label}</b> <span data-invite-state></span><time datetime="${new Date(expiresAt).toISOString()}">Expires ${esc(expiry.format(expiresAt))}</time></small></div>
      ${saved?`<button class="ib" ${i===0?'id="copyInvite"':''} data-invite-copy title="${copy}" aria-label="${copy}">${icon('copy',18)}</button>`:''}
      ${saved&&shareable?`<button class="ib" data-invite-share title="${share}" aria-label="${share}">${icon('upload',18)}</button>`:''}
      <button class="ib" data-invite-cancel title="${cancel}" aria-label="${cancel}">${icon('trash-2',17)}</button>
     </div>`
   }).join('')
   for(const row of list.children){
    const id=row.dataset.inviteId,saved=local.get(id)
    if(!saved)continue
    const input=row.querySelector('input')
    input.value=saved.url
    input.onclick=()=>input.select()
    input.oncopy=event=>manualCopy(event,[id])
   }
  }
  for(const row of list.children){
   const done=local.get(row.dataset.inviteId)?.done
   const status=row.querySelector('[data-invite-state]')
   if(done&&status.textContent!==done){
    status.textContent=done
    const button=row.querySelector('[data-invite-copy]')
    button.innerHTML=icon('check',19)
    button.classList.add('copied')
   }
   for(const button of row.querySelectorAll('button'))button.disabled=locked
  }
 }

 function apply(status){
  if(publicMode){
   if(!status.enrollment)throw Error('Couldn’t check public signups.')
   enrollment=status.enrollment
  }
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
    feedback('Couldn’t check invitations. Check your connection.',true)
   }
  }
 }

 function mark(ids,shared=false){
  for(const id of ids){
   const saved=local.get(id)
   if(saved)saved.done=shared?'Shared':saved.done||'Copied'
  }
  draw()
 }
 function manualCopy(event,ids){
  const field=event.currentTarget,view=panel
  if(field.selectionStart!==0||field.selectionEnd!==field.value.length)return
  queueMicrotask(()=>{
   if(stopped||panel!==view||event.defaultPrevented||!field.isConnected)return
   mark(ids)
   feedback('Selection copied.')
  })
 }

 // A single operation owns the clipboard or share sheet until it settles.
 // Advancing only on success keeps Copy next from skipping a canceled share.
 async function deliver(ids=[],share=false,prepared){
  const view=panel
  const rows=ids.map(id=>local.get(id))
  if(!view||stopped||sending||rows.some(row=>!row)||(!publicMode&&!rows.length))return
  const text=publicMode?publicLink:rows.map(l=>l.url).join('\n')
  const current=()=>!stopped&&panel===view&&ids.every((id,i)=>local.get(id)===rows[i])
  sending=true
  clearSelection()
  draw()
  try{
   if(share)await navigator.share({title:'Join me on Harmony',url:text})
   else if(!prepared||!await prepared){
    if(!current())return
    await navigator.clipboard.writeText(text)
   }
   if(stopped)return
   mark(ids,share)
   if(!current())return
   feedback(share?'Share sheet completed.':publicMode?'Signup link copied.':
    ids.length===1?'Link '+reference(ids[0])+' copied. Send it to one person.':
    ids.length+' links copied. Send one line per person.')
  }catch(e){
   if(!current())return
   if(share&&e.name==='AbortError'){feedback('Sharing canceled.');return}
   const field=publicMode?find('#public-invite-link'):ids.length===1?
    find(`[data-invite-id="${ids[0]}"] input`):find('#invite-manual')
   if(!field)return
   field.value=text
   field.hidden=false
   if(ids.length>1)field.oncopy=event=>manualCopy(event,ids)
   field.focus()
   field.select()
   feedback('Use Copy on the selected text.',true)
  }finally{
   sending=false
   draw()
  }
 }
 async function change(count,id=''){
  if(!panel||busy())return
  if(!publicMode&&(id?confirmId!==id:!Number.isInteger(count)||count<1||count>state.remaining))return
  const view=panel
  writing=true
  ++revision
  clearSelection()
  feedback(publicMode?'Updating signups…':id?'Canceling link…':count===1?'Creating link…':'Creating links…')
  draw()
  try{
   if(publicMode){
    const updated=await api('enrollment',{paused:!enrollment.paused},'PUT')
    if(stopped)return
    apply({...state,enrollment:updated})
    feedback(updated.paused?'Public signups paused.':'Public signups resumed.')
   }else if(id){
    const status=await api('invites/'+id,undefined,'DELETE')
    if(stopped)return
    apply(status)
    feedback('Link canceled. Its spot is available again.')
   }else{
    const request=api('invites',{count})
    const prepared=count===1&&prepareCopy(request,()=>!stopped&&panel===view)
    const result=await request
    if(stopped)return
    const batch=result.ids.map((key,i)=>[key,{url:privateLink(result.invites[i])}])
    local=new Map([...batch,...local])
    apply(result.status)
    if(panel)find('#invite-links').scrollTop=0
    if(panel===view&&count===1)await deliver(result.ids,false,prepared)
   else feedback(count===1?'Link ready to copy.':count+' links ready. Copy one per person.')
   }
  }catch(e){
   if(stopped)return
   again=true
   fresh=false
   feedback(e.status===409?'Your invite count changed. Check the available spots and try again.':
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

 function wirePrivate(){
  find('#create-invite').onclick=()=>change(1)
  find('#invite-quantity').onchange=draw
  find('#create-remaining').onclick=()=>change(Number(find('#invite-quantity').value))
  find('#copy-all').onclick=()=>deliver([...local.keys()])
  find('#copy-next').onclick=()=>deliver(unshared().slice(0,1))
  find('#invite-links').onclick=e=>{
   const button=e.target.closest('button')
   if(!button||busy())return
   const id=button.parentNode.dataset.inviteId
   if(button.hasAttribute('data-invite-copy'))return deliver([id])
   if(button.hasAttribute('data-invite-share'))return deliver([id],true)
   confirmId=id
   clearSelection()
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
 }
 function wirePublic(){
  const field=find('#public-invite-link')
  field.value=publicLink
  field.onclick=()=>field.select()
  find('#copy-public').onclick=()=>deliver()
  find('#share-public').hidden=!shareable
  find('#share-public').onclick=()=>deliver([],true)
  find('#toggle-enrollment').onclick=()=>change()
 }

 function open(root){
  if(stopped)return
  panel=root
  confirmId=listKey=''
  fresh=false
  panel.innerHTML=`<div id="invite-body">${publicMode?publicPanel:privatePanel}
   ${location.protocol==='http:'?'<p class="warning">Local links only work on this computer. Join in a separate browser profile.</p>':''}</div>
   <div id="invite-feedback" role="status" aria-live="polite" aria-atomic="true"></div>
   <button class="link" id="retry-invites" hidden>Try again</button>`
  cleanupDialog(()=>{
   root.replaceChildren()
   panel=null
   confirmId=listKey=''
  })
  if(publicMode)wirePublic()
  else wirePrivate()
  find('#retry-invites').onclick=()=>{feedback();refresh()}
  draw()
  refresh()
 }
 function destroy(){
  stopped=true
  clearTimeout(timer)
  local.clear()
  panel?.replaceChildren()
  panel=null
 }
 return {open,refresh,destroy}
}
