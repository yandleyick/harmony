import {$,api,avatar,esc,icon,dialog,modal} from './ui.js'

export function groupIcon(g,user,me,size){
 const peers=g.members.filter(id=>id!==me.id).map(user)
 const selected=[...peers.filter(p=>!p.revoked),...peers.filter(p=>p.revoked)].slice(0,2)
 return `<span class="group-icon" style="--size:${size}px" aria-hidden="true">${selected.map(p=>avatar(p,Math.round(size*.69),false)).join('')}${g.call?'<i></i>':''}</span>`
}

export function groupPicker({me,people,created,invite}){
 if(me.directOnly)return
 const selected=new Set()
 const eligible=u=>u&&!u.revoked&&!u.directOnly&&!u.unavailable&&!u.blocked
 const list=Array.from(people.values()).filter(eligible).sort((a,b)=>a.name.localeCompare(b.name))
 dialog('New group DM',`<div id="group-picker">
  <div class="group-summary"><p>Choose two or three people.</p><span id="chosen-count" aria-live="polite">1 / 4</span></div>
  <div id="chosen" class="roster-strip"></div>
  <label class="search">${icon('search',17)}<input type="search" placeholder="Find a member" id="filter-members" aria-label="Find a group member" autocomplete="off"></label>
  <div class="choices">${list.map(p=>`<button data-pick="${p.id}" aria-pressed="false" class="choice" ${p.changed?'disabled':''}>
    ${avatar(p,35)}<span class="summary"><b dir="auto">${esc(p.name)}</b><small>${p.changed?'Key changed':p.online?'Online':'Offline'}</small></span>
    <span class="picked">${icon('check',14)}</span></button>`).join('')}</div>
  <p id="empty-group-list" class="fine" hidden>No matching members.</p>
  <div class="group-caption">${icon('lock-keyhole',15)}<span>Only these members can open this chat. Start a new group to change who’s included.</span></div>
  ${list.filter(p=>!p.changed).length<2?`<p class="fine">You need at least two other members. ${invite?'<button class="link" id="invite-group">Invite a friend</button>':'Ask a member with an available invite to add someone.'}</p>`:''}
  <p role="alert" class="group-error" hidden></p>
  <button id="create-group" class="primary" disabled>${icon('users-round',18)} Create group DM</button>
 </div>`,'group-dialog')
 const form=$('#group-picker'),filter=$('#filter-members'),submit=$('#create-group')
 const rows=[...form.querySelectorAll('[data-pick]')]
 let busy=false
 function redraw(){
  for(const id of selected)if(!eligible(people.get(id)))selected.delete(id)
  const n=selected.size+1
  $('#chosen-count').textContent=n+' / 4'
  $('#chosen').innerHTML=avatar(me,36,false)+Array.from(selected).map(id=>avatar(people.get(id),36,false)).join('')+
    Array.from({length:4-n},()=>`<span class="open-seat">${icon('plus',15)}</span>`).join('')
  let shown=0
  for(const el of rows){
   const id=el.dataset.pick,p=people.get(id),chosen=selected.has(id)
   el.hidden=!eligible(p)||!p.name.toLowerCase().includes(filter.value.trim().toLowerCase())
   if(!el.hidden)shown++
   el.disabled=busy||!eligible(p)||p.changed||(!chosen&&n===4)
   el.setAttribute('aria-pressed',String(chosen))
  }
  $('#empty-group-list').hidden=shown>0||!filter.value.trim()
  submit.disabled=busy||n<3||n>4
 }
 redraw()
 filter.oninput=redraw
 for(const el of rows)el.onclick=()=>{
  const id=el.dataset.pick
  if(selected.has(id))selected.delete(id)
  else if(selected.size<3)selected.add(id)
  redraw()
 }
 if($('#invite-group'))$('#invite-group').onclick=invite
 submit.onclick=async()=>{
  redraw()
  if(submit.disabled)return
  busy=true;redraw()
  try{
   const group=await api('groups',{members:[...selected]})
   if(!form.isConnected||!modal.open)return
   created(group)
  }catch(e){
   if(!form.isConnected||!modal.open)return
   busy=false;redraw()
   const error=form.querySelector('.group-error')
   error.textContent=e.message;error.hidden=false
  }
 }
}
export function roster(g,{me,user,open,verify}){
 if(!g?.group)return
 const members=g.members.map(user)
 dialog('Group members',`<div class="group-roster">
   <div class="roster-heading">${groupIcon(g,user,me,58)}<div><h3 dir="auto">${esc(g.name)}</h3><small>${g.archived?'Archived':g.activeMembers.length+' members'} · End-to-end encrypted</small></div></div>
   <div class="choices">${members.map(u=>`<div class="member-row">
    <button data-profile="${u.id}" title="Open profile">${avatar(u.id===me.id?{...u,online:true}:u,37)}<span class="summary">
     <b dir="auto">${esc(u.name)}${u.id===me.id?' (you)':''}</b><small>${u.revoked?'Access removed':u.blocked?'Blocked':u.changed?'Key changed':g.call?.participants.includes(u.id)?'In the call':u.online||u.id===me.id?'Online':'Offline'}</small>
    </span></button>
    ${u.id!==me.id&&!u.revoked?`<button class="verify-one" data-verify="${u.id}" aria-label="Verify ${esc(u.name)}">${icon('shield-check',16)} Verify</button>`:''}
   </div>`).join('')}</div>
   <div class="group-caption">${icon('lock-keyhole',15)}<span>Compare safety numbers individually. This group allows one screen share and one file upload at a time.</span></div>
 </div>`,'group-dialog')
 for(const item of modal.querySelectorAll('[data-profile]'))item.onclick=()=>open(item.dataset.profile)
 for(const item of modal.querySelectorAll('[data-verify]'))item.onclick=()=>verify(user(item.dataset.verify))
}

export function groupActivity(g,me,user,start,onStage,transferPause=''){
 const note=$('#group-upload-note'),join=$('#group-live')
 const by=g?.group&&g.uploadBy
 note.hidden=!by
 note.textContent=''
 if(by){
  const label=by===me.id?'Your upload is in progress.':(user(by)?.name||'A member')+' is uploading.'
  note.textContent=label+' One file at a time in this group.'
 }
 const disabled=!!by||!!g?.archived
 $('#attach').disabled=disabled
 $('#attach').title=by?'An upload is in progress':g?.group?'One file at a time · up to 16 GiB':'Attach files up to 16 GiB each'
 $('#drop p').textContent=by?'An upload is in progress':g?.group?'One file at a time · up to 16 GiB':'Up to 16 GiB per file'
 if(transferPause){
  $('#attach').title=transferPause
  $('#drop p').textContent=transferPause
 }
 const call=g?.call
 join.hidden=!call||call.self||onStage||g.changed||g.archived
 join.replaceChildren()
 if(!join.hidden){
  const another=call.participants.includes(me.id)
  join.innerHTML=`<span>${icon('audio-lines',17)} ${call.participants.length} in call · ${esc(call.region)}</span>${another?'<small>Active on another device</small>':'<button type="button" class="join-now">Join call</button>'}`
  if(!another){
   const button=join.querySelector('button')
   if(transferPause){
    button.disabled=true
    button.textContent='Joining paused'
    button.title=transferPause
   }else button.onclick=()=>start(g.id,false)
  }
 }
}
