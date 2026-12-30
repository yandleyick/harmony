import {$,icon,esc,avatar,dialog,modal,notice} from './ui.js'
import {mountLobby} from './community-lobby.js'
import {refreshSpeakers} from './speaking.js'

const validId=id=>typeof id==='string'&&/^[a-f0-9]{32}$/.test(id)
export function mountCommunity({me,people,keys,user,phone,config,profile,verify,refresh,openDM,enter,controller,online,sendLive,seen,title}){
 const rooms=new Map()
 for(let i=1;i<=5;i++){
  const id='voice-'+i
  rooms.set(id,{id,name:'Voice '+i,group:true,channel:true,activeMembers:[],members:[],call:null})
 }
 let selected=false,live=true,unread=0,listPage=false
 const roster=()=>[me,...Array.from(people.values()).filter(p=>!p.revoked&&!p.directOnly)]
 const present=()=>Array.from(rooms.values()).find(v=>v.call?.presenter)
 const joined=()=>Array.from(rooms.values()).find(v=>v.call?.self)
 const elsewhere=()=>Array.from(rooms.values()).find(v=>!v.call?.self&&v.call?.participants.includes(me.id))
 const inChat=()=>selected&&!$('#home').classList.contains('list-mode')
 $('#sidebar .side-top').insertAdjacentHTML('afterend',`
  <nav id="switch-view" aria-label="Workspace">
   <button id="dm-tab" aria-pressed="true">${icon('messages-square',16)} Messages<i hidden></i></button>
   <button id="server-tab" aria-pressed="false">${icon('radio',17)} Server<i hidden></i></button>
  </nav>
  <nav id="server-directory" hidden aria-label="Harmony server">
   <section class="server-banner"><strong>Harmony</strong><small id="community-presence"></small></section>
   <button type="button" id="lobby-open"><span aria-hidden="true">#</span> Lobby ${icon('lock-keyhole',14)}<i hidden></i></button>
   <div id="voice-label">Voice channels <span id="voice-total"></span></div>
   <div id="voice-rooms"></div>
   <small id="screen-rule"></small>
   <button id="community-members">${icon('users-round',16)} Members <span></span></button>
  </nav>`)
 const tabs=$('#switch-view'),tree=$('#voice-rooms')
 const lobby=mountLobby({me,user,members:roster,keys,profile,refresh,visible:inChat,notify(n){
  unread=n
  title()
  for(const el of tabs.parentElement.querySelectorAll('#server-tab i,#lobby-open i')){
   el.hidden=!n;el.textContent=n>99?'99+':n
  }
 }})
 function status(remaining){
  const badge=$('#dm-tab i')
  badge.hidden=remaining<1;badge.textContent=remaining>99?'99+':remaining
 }
 function showMembers(){
  const users=roster().sort((a,b)=>Number(b.online||b.id===me.id)-Number(a.online||a.id===me.id)||a.name.localeCompare(b.name))
  const status=u=>[
   u.owner?'Owner':u.admin?'Admin':'',
   u.changed?'Key changed':u.blocked?'Blocked':u.unavailable?'Unavailable':u.online||u.id===me.id?'Online':'Offline',
   u.serverDeafened?'Server deafened':u.serverMuted?'Server muted':''
  ].filter(Boolean).join(' · ')
  dialog('Server members',`<p>Everyone here can read new lobby posts. Select a member to open their profile.</p>
   <div class="choices community-roster">${users.map(u=>`<div class="member-row">
     <button data-member="${u.id}">${avatar({...u,online:u.id===me.id||u.online},34)}
      <span class="summary"><b dir="auto">${esc(u.name)}${u.id===me.id?' (you)':''}</b><small>${status(u)}</small></span>
     </button>${u.id!==me.id?`<button class="verify-one" data-check="${u.id}">${icon('shield-check',16)} Verify</button>`:''}
   </div>`).join('')}</div>`,'group-dialog')
  for(const b of modal.querySelectorAll('[data-member]'))b.onclick=()=>profile(b.dataset.member)
  for(const b of modal.querySelectorAll('[data-check]'))b.onclick=()=>verify(user(b.dataset.check))
 }
 function bar(){
  if(!selected)return
  $('#actions').hidden=true
  $('#bar').classList.remove('empty')
  $('#group-live').hidden=true
  const all=roster()
  const existing=$('#lobby-members')
  if(existing?.dataset.count===String(all.length))return
  $('#recipient').innerHTML=`<span class="lobby-title"><span class="hash">#</span> Lobby ${icon('lock-keyhole',15)}</span>
    <button id="lobby-members" data-count="${all.length}" title="View server members">${icon('users-round',17)} ${all.length} <span>${all.length===1?'member':'members'}</span></button>`
  $('#lobby-members').onclick=showMembers
 }
 function draw(){
  if(!live)return
  const active=joined(),shown=present()
  const voiceCount=Array.from(rooms.values()).reduce((n,g)=>n+(g.call?.participants.length||0),0)
  const btn=$('#server-tab')
  btn.classList.toggle('voice-active',!!active)
  btn.title=active?'Connected to '+active.name:voiceCount?voiceCount+' in voice':'Open the Harmony server'
  btn.setAttribute('aria-pressed',String(selected))
  $('#dm-tab').setAttribute('aria-pressed',String(!selected))
  if(!selected)return
  const all=roster()
  const n=all.filter(p=>p.online||p.id===me.id&&online()).length
  $('#community-presence').textContent=online()?n+' online · '+all.length+(all.length===1?' member':' members'):'Reconnecting…'
  $('#voice-total').textContent=voiceCount+' / 20'
  $('#community-members span').textContent=String(all.length)
  let str=''
  const paused=config.transferPause
  for(const g of rooms.values()){
   const c=g.call,ids=c?.participants||[],here=c?.self
   const foreign=!here&&ids.includes(me.id)
   const full=ids.length>=4
   const blocked=ids.some(id=>!user(id)||user(id).changed||user(id).revoked)
   const unavailable=!here&&(me.serverDeafened||!!paused||!online()||!!elsewhere()||blocked||full)
   const reason=here?'Return to '+g.name:me.serverDeafened?'Server deafened':foreign||elsewhere()?'Active on another device':blocked?'Verify members before joining':full?'Channel is full':paused||(!online()?'Waiting for server':active?'Move to '+g.name:'Join '+g.name)
   str+=`<div class="voice-node${here?' current':''}">
    <div class="voice-row">
     <button class="voice-join" type="button" data-voice="${g.id}" aria-label="${esc(reason)}" title="${esc(reason)}" ${unavailable?'disabled':''}>
      ${icon(here?'audio-lines':'volume-2',18)}<span>${g.name}</span>
      ${c?.presenter?'<em>LIVE</em>':''}
      <small class="${full?'full':''}">${ids.length}/4</small>
     </button>
     ${here?`<button data-voice-leave="${g.id}" class="voice-leave" title="Disconnect" aria-label="Leave ${g.name}">${icon('phone-off',15)}</button>`:''}
    </div>
    ${ids.length?`<div class="channel-users">${ids.map(id=>{
     const u=user(id)||{name:'Member',id}
     const status=u.blocked?'Blocked':u.unavailable?'Unavailable':c.serverMuted?.includes(id)?'Server muted':
      c.presenter===id?(c.audioOnly?'Sharing audio only':'Sharing screen'):''
     const badge=u.blocked||u.unavailable?'headphone-off':c.serverMuted?.includes(id)?'mic-off':
      c.presenter===id?(c.audioOnly?'volume-2':'monitor-up'):u.changed?'circle-alert':''
     return `<button data-participant="${id}" ${here?`data-speaker="${esc(id)}"`:''} title="${esc(u.name)}${status?' · '+status:''}">${avatar(u,21,false)}<span dir="auto">${esc(u.name)}${id===me.id?' (you)':''}</span>${badge?icon(badge,14):''}</button>`
    }).join('')}</div>`:''}
   </div>`
  }
  if(str!==tree.signature){
   const focus=tree.contains(document.activeElement)?document.activeElement.dataset.voice:null
   const known=new Set(Array.from(tree.querySelectorAll('[data-speaker]'),el=>el.dataset.speaker))
   tree.signature=str
   tree.innerHTML=str
   for(const row of tree.querySelectorAll('[data-speaker]')){
    if(!known.has(row.dataset.speaker))row.classList.add('member-arrived')
   }
   refreshSpeakers()
   if(focus)tree.querySelector('[data-voice="'+focus+'"]')?.focus({preventScroll:true})
  }
  const note=$('#screen-rule')
  const restricted=me.serverDeafened?'Server deafened. You cannot join a voice channel.':
   me.serverMuted?'Server muted. You can listen, but cannot speak or share.':''
  note.textContent=restricted||paused||(shown?(shown.call.audioOnly?'Audio only in ':'Live in ')+shown.name+' · Only people in that channel can join the stream.':'One screen or audio share across all five channels. Only your channel receives it.')
  note.classList.toggle('warning',!!(restricted||paused))
 }
 function open(chat=false){
  if(!live)return
  if(!selected){
   enter()
   selected=true
   $('#home').classList.add('server-view')
   $('#server-directory').hidden=false
  }
  $('#home').classList.toggle('list-mode',phone.matches&&!chat)
  draw();bar()
  if(inChat())lobby.show()
 }
 function close(){
  if(!selected)return
  selected=false
  $('#home').classList.remove('server-view')
  $('#server-directory').hidden=true
  lobby.hide()
  draw()
 }
 $('#server-tab').onclick=()=>open(false)
 $('#dm-tab').onclick=()=>{if(selected){close();openDM()}}
 $('#lobby-open').onclick=()=>open(true)
 $('#community-members').onclick=showMembers
 tree.onclick=e=>{
  const row=e.target.closest('button')
  if(!row||row.disabled)return
  if(row.dataset.participant)return profile(row.dataset.participant)
  if(row.dataset.voiceLeave)return controller().leaveChannel(row.dataset.voiceLeave)
  const id=row.dataset.voice
  if(rooms.has(id))controller().start(id)
 }
 function validPeer(g,id,call){
  const u=user(id)
  return !!(u&&id!==me.id&&!u.changed&&!u.revoked&&!u.directOnly&&!u.blocked&&!u.unavailable&&g?.call?.self&&g.call.call===call&&
    g.call.participants.includes(id)&&g.call.participants.includes(me.id)&&keys.pin(u))
 }
 function signal(to,g,call,body){
  if(!validPeer(g,to,call))return false
  const box=keys.seal(user(to),'signal',{kind:'voice-channel',group:g.id,call,body})
  return sendLive({type:'group-signal',group:g.id,call,to,data:{box}})
 }
 function event(e){
  const g=rooms.get(e.group)
  if(!g||!live)return
  if(e.type==='group-signal'){
   const box=e.data?.box
   if(!validPeer(g,e.from,e.call)||seen(box))return
   try{
    const msg=keys.open(user(e.from),'signal',e.from,box)
    if(msg.kind==='voice-channel'&&msg.group===g.id&&msg.call===g.call.call)controller().receive(e.from,g.id,e.call,msg.body)
   }catch{notice('Could not verify a channel connection. Check safety numbers and device clocks.')}
   return
  }
  if(e.type!=='group-call')return
  const ids=e.participants
  if(!Array.isArray(ids)||ids.length>4||ids.some(id=>!validId(id)||user(id)?.directOnly)||new Set(ids).size!==ids.length||
     (ids.length&&!validId(e.call))||(e.presenter&&!ids.includes(e.presenter))||
     (e.self&&(!ids.includes(me.id)||ids.some(id=>!validId(e.sessions?.[id])))))return
  g.members=g.activeMembers=ids
  controller().event(e)
  draw()
 }
 return {
  room:id=>rooms.get(id),event,signal,open,close,bar,draw,status,
  selected:()=>selected,unread:()=>unread,
  lobbyEvent:e=>lobby.event(e),
  policyChanged:()=>lobby.policyChanged(),
  resized(){if(selected)open(!$('#home').classList.contains('list-mode'))},
  online(){draw();lobby.reconnect()},
  offline(){for(const g of rooms.values()){g.call=null;g.activeMembers=g.members=[]}draw()},
  destroy(){live=false;rooms.clear();lobby.destroy()}
 }
}
