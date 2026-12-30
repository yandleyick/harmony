import {$,api,avatar,dialog,esc,icon,modal,notice} from './ui.js'

// Server responses are authoritative. Display names never determine roles
// and never appear in an action request.
export function mountModeration({me,user,people,refresh,invite}){
 const admin=()=>!!(me.owner||me.admin)
 const canManage=p=>admin()&&p&&p.id!==me.id&&!p.owner&&!p.admin&&(!p.revoked||p.banned)
 const canBlock=p=>p&&p.id!==me.id&&(!p.revoked||p.blocked)
 const list=()=>[...people.values()].sort((a,b)=>Number(!!b.banned)-Number(!!a.banned)||a.name.localeCompare(b.name))
 const status=p=>{
  const tags=[]
  if(p.banned)tags.push('Banned')
  else if(p.revoked)tags.push('Access removed')
  else{
   if(p.owner)tags.push('Server owner')
   else if(p.admin)tags.push('Admin')
   if(p.serverMuted)tags.push('Muted')
   if(p.serverDeafened)tags.push('Deafened')
   if(p.directOnly)tags.push('Only visible to you')
  }
  if(p.blocked)tags.push('Blocked by you')
  return tags.join(' · ')||(p.online?'Online':'Offline')
 }
 const back=(label)=>`<button class="link policy-back">${icon('arrow-left',16)} ${label}</button>`
 const member=p=>`${avatar(p,37,!p.revoked)}<span class="summary"><b dir="auto">${esc(p.name)}</b><small>${status(p)}</small></span>`
 const error='<p class="warning" id="policy-error" role="alert" hidden></p>'
 function listDialog(blocks=false,filter=''){
  if(!blocks&&!admin())return modal.close()
  const entries=list().filter(p=>!blocks||p.blocked)
  const title=blocks?'Blocked accounts':'Manage members'
  const help=blocks?'Blocking applies to this account on this server. Unblocking lets you exchange DMs and calls again if both accounts allow it.':
   'Select a member to manage voice access or a server ban.'
  dialog(title,`<div id="policy-list" data-kind="${blocks?'blocked':'members'}">
   <p>${help}</p>
   ${entries.length?`<label class="search">${icon('search',16)}<input id="policy-filter" type="search" placeholder="Find a member" autocomplete="off" aria-label="Find a member"></label>`:''}
   <div class="choices">${entries.map(p=>`<button class="choice policy-row" data-account="${esc(p.id)}" ${blocks||canManage(p)?'':'disabled'}>
    ${member(p)}${blocks?'<span class="link">Unblock</span>':canManage(p)?icon('arrow-right',16):''}
   </button>`).join('')}</div>
   <p class="fine" id="policy-empty">${entries.length?'No matches.':blocks?'You haven’t blocked anyone.':'No other members yet.'}</p>
   ${!blocks&&invite?`<button class="primary" id="more">${icon('user-round-plus',17)} ${esc(invite.label)}</button>`:''}
  </div>`,'policy-dialog')
  if(!blocks&&invite)$('#more').onclick=invite.open
  const search=$('#policy-filter'),rows=modal.querySelectorAll('[data-account]')
  if(!search)return
  search.value=filter
  search.oninput=()=>{
   let shown=0
   const query=search.value.trim().toLowerCase()
   for(const row of rows){
    row.hidden=!user(row.dataset.account)?.name.toLowerCase().includes(query)
    if(!row.hidden)shown++
   }
   $('#policy-empty').hidden=shown>0
  }
  search.oninput()
  for(const row of rows)row.onclick=()=>{
   const id=row.dataset.account
   if(blocks)block(id,true)
   else manage(id,search.value)
  }
 }
 function action(name,glyph,label,hint,danger=false){
  return `<button class="choice policy-row ${danger?'red':''}" data-action="${name}">
   ${icon(glyph)}<span class="summary"><b>${label}</b><small>${hint}</small></span>
  </button>`
 }
 function manage(id,filter=''){
  const p=user(id)
  if(!canManage(p))return listDialog()
  dialog('Manage member',`<div id="policy-member" data-user-id="${esc(id)}">
   ${back('All members')}
   <div class="profile">${member(p)}</div>
   ${p.banned?action('unban','user-round-plus','Unban account','Allow this account to sign in again.'):
   `${!p.directOnly?`<h3>Server voice channels</h3>
    ${p.serverMuted?action('unmute','mic','Unmute','Allow speaking and sharing when connected.'):
     action('mute','mic-off','Mute','Allow listening only. Stop their microphone and screen share.')}
    ${p.serverDeafened?action('undeafen','headphones','Undeafen',p.serverMuted?'Allow rejoining as a listener. Mute stays on.':'Allow rejoining a voice channel.'):
     action('deafen','headphone-off','Deafen','Disconnect them and prevent rejoining until undeafened.')}
    <p class="fine">These controls leave private calls unchanged.</p>`:''}
    <h3>Server access</h3>
    ${action('ban','lock-keyhole','Ban account','Sign them out on every device. You can undo this.',true)}
    ${me.owner?`<button class="link red" data-revoke="${esc(id)}">Permanently remove access</button>`:''}`}
    ${error}
  </div>`,'policy-dialog')
  $('.policy-back').onclick=()=>listDialog(false,filter)
  for(const button of modal.querySelectorAll('[data-action]'))button.onclick=()=>{
   const action=button.dataset.action
   if(action==='ban')return confirmAccess(id,false,filter)
   submit(id,action,()=>manage(id,filter))
  }
  if($('[data-revoke]'))$('[data-revoke]').onclick=()=>confirmAccess(id,true,filter)
 }
 function confirmAccess(id,permanent,filter){
  const p=user(id)
  if(!canManage(p)||permanent&&!me.owner)return listDialog()
  const title=(permanent?'Remove ':'Ban ')+p.name+'?'
  const hint=permanent?'This permanently disables the account and signs it out. To allow a future return, use Ban account instead.':
   'This signs the account out everywhere and stops future sign-ins on this server until an admin lifts the ban.'
  dialog(title,`<p>${hint} Existing messages and files remain.</p>
    ${error}<div class="policy-confirm">
    <button class="secondary-btn" id="cancel-policy">Cancel</button>
    <button class="primary danger" id="${permanent?'disable':'confirm-ban'}">${permanent?'Remove access':'Ban account'}</button></div>`,'policy-dialog')
  $('#cancel-policy').onclick=()=>manage(id,filter)
  $('.policy-confirm .primary').onclick=()=>submit(id,permanent?'remove':'ban',()=>listDialog(false,filter))
 }
 function block(id,fromList=false){
  const p=user(id)
  if(!canBlock(p))return
  const blocked=!!p.blocked
  const hint=blocked?'Their shared posts will be visible again. Direct messages and calls resume if both accounts allow them.':
   'This ends direct calls and stops new DMs, files and private calls. You cannot join new group DMs together or hear or see each other in calls. Their posts in shared chats are hidden from you. They can still read your posts there. Existing history stays on this server.'
  dialog((blocked?'Unblock ':'Block ')+p.name+'?',`<p>${hint}</p>
   ${error}<div class="policy-confirm">
   <button class="secondary-btn" id="cancel-policy">Cancel</button>
   <button class="primary ${blocked?'':'danger'}" id="confirm-block">${blocked?'Unblock':'Block account'}</button></div>`,'policy-dialog')
  $('#cancel-policy').onclick=()=>fromList?listDialog(true):modal.close()
  $('#confirm-block').onclick=()=>submit(id,blocked?'unblock':'block',()=>{
   if(fromList)listDialog(true)
   else{modal.close();notice(blocked?'Account unblocked.':'Account blocked.')}
  })
 }
 async function submit(id,action,done){
  const marker=$('#policy-error')
  if(!marker||marker.dataset.pending)return
  marker.dataset.pending=action
  marker.hidden=true
  const controls=modal.querySelectorAll('button:not(#close):not(#dismiss-call)')
  for(const btn of controls)btn.disabled=true
  try{
   if(action==='block'||action==='unblock')await api('block',{id,blocked:action==='block'})
   else if(action==='remove')await api('users/'+id,undefined,'DELETE')
   else await api('moderate',{id,action})
   if(!await refresh())throw Error('Saved. Retrying the connection to refresh your member list.')
   if(marker.isConnected&&modal.open)done()
  }catch(e){
   if(!marker.isConnected)return
   for(const btn of controls)btn.disabled=false
   delete marker.dataset.pending
   marker.hidden=false
   marker.textContent=e.message
  }
 }
 function sync(){
  if(!modal.open||$('#policy-error')?.dataset.pending)return
  const panel=$('#policy-list'),target=$('#policy-member')
  if(panel)listDialog(panel.dataset.kind==='blocked',$('#policy-filter')?.value)
  if(target)manage(target.dataset.userId)
 }
 return {canManage,canBlock,manage,block,members:()=>listDialog(),blocked:()=>listDialog(true),sync}
}
