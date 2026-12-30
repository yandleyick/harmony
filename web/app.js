import {groupCodec,describeGroup,refreshGroup,isGroup} from './group-messages.js'
import {groupIcon,groupPicker,roster,groupActivity} from './groups.js'
import {mountGroupCalls} from './group-calls.js'
import {mountCommunity} from './community.js'
import {mountModeration} from './moderation.js'
import {mountProfiles} from './profiles.js'
import {installOption,wireInstall} from './install.js'
import {noiseControl,wireNoiseControl} from './noise-controls.js'
import {messageSearch} from './search.js'
import {$,api,esc,icon,ib,avatar,fmtTime,dayKey,dateLabel,notice,dialog,modal,releaseDialog,copyText,linkify,tone,bytes} from './ui.js'
import {fileRow,download,fileURL,releaseAttachments} from './attachments.js'
import {mountCalls} from './stage.js'
import {relayNames as configuredRelays} from './calls.js'
import {createUploads} from './uploads.js'
import {clearPlayback,setPlaybackPause} from './playback.js'
for (const el of document.querySelectorAll('#home [data-icon]'))el.innerHTML=icon(el.dataset.icon)
const phone=matchMedia('(max-width: 740px)')
const draft=$('#draft'),log=$('#history'), stream=$('#stream'), side=$('#people')
const people=new Map(), groups=new Map(), drafts=new Map(),recentSignals=new Set()
let config,keys,me,profiles,peer='',messages=[],calls,uploads,socket,exiting=false,retry=400,request=0,loadingOlder=false
let keepBottom=true,reading='',reconnectId,region=''
let finder,groupCalls,viewingPast=false,jumpTimer,refreshing,refreshAgain=false
let community,previousDM=''
let invites,policy,policyTimer
const publicHost=()=>!!(me?.owner&&config?.enrollment)
const canInvite=()=>!me?.directOnly&&(config?.invites?.limit>0||publicHost())
const inviteLabel=()=>publicHost()?'Manage signups':'Invite a friend'
const visibleContact=u=>u.id!==me.id&&(me.directOnly?!!u.owner:!u.directOnly||me.owner)
const pendingRooms=new Map()
const conversations=()=>[...groups.values(),...people.values()].filter(p=>!p.blocked)
const canContact=p=>!!p&&!p.revoked&&!p.blocked&&!p.unavailable
const canGroup=p=>canContact(p)&&!p.directOnly
const user=(id=peer)=>id===me.id?me:people.get(id)||groups.get(id)
const portrait=(p,n)=>p.group?groupIcon(p,user,me,n):avatar(p,n,n!==58)
const groupLabel=p=>p.archived?'Archived group':p.call?`${p.call.participants.length} in call`:`${p.activeMembers.length} members`
function groupDetails(g){
 roster(g,{me,user,open:id=>profiles.open(id),verify})
}
function ingestGroup(raw){
 if(me.directOnly)return
 const g=describeGroup(raw,me,user,groups.get(raw.id))
 if(!g)return
 if(raw.last&&!user(raw.last.from)?.blocked)g.last=keys.message(g,raw.last)
 groups.set(g.id,g)
 return g
}
function newGroup(){
 if(me.directOnly)return
 groupPicker({me,people,invite:canInvite()?inviteFriend:null,created:raw=>{
  const g=ingestGroup(raw)
  if(!g)throw Error('Could not open the group. Refresh and try again.')
  modal.close();$('#search').value='';renderList();select(g.id)
 }})
}
function encode(id,text,file){
 const other=user(id)
 if(!canContact(other))throw Error('This member is unavailable.')
 if(other.group)return keys.sealGroup(other,text,file)
 let box=keys.seal(other,'dm',{text,file})
 if(box.length>32000&&file?.poster){
  const {poster,...rest}=file
  box=keys.seal(other,'dm',{text,file:rest})
 }
 if(box.length>32000)throw Error('The message is too long to encrypt. Please shorten it.')
 return box
}
const fail=e=>notice(e.message)
function ingest(u){
 if(!visibleContact(u))return
 const p={...u,changed:!keys.pin(u)}
 if(u.blocked){delete p.last;p.unread=0}
 else if(u.last)p.last=keys.message(p,u.last)
 people.set(p.id,p)
}
// Compare only rows already known when the request started. A new contact or
// group may have arrived on the socket while this snapshot was in flight.
async function directory(){
 const contacts=[...people.values()],rooms=[...groups.keys()]
 const data=await api('me')
 if(exiting)return data
 const users=new Map(data.users.map(u=>[u.id,u]))
 const groupIDs=new Set((data.groups||[]).map(g=>g.id))
 const changed=(a,b)=>!b||a.id!==b.id||!!a.directOnly!==!!b.directOnly||!!a.owner!==!!b.owner
 if(changed(me,data.me)||contacts.some(u=>changed(u,users.get(u.id)))||rooms.some(id=>!groupIDs.has(id))){
  resetDirectory()
  throw Error('Access changed. Unlock Harmony again.')
 }
 return data
}
function syncPolicies(data){
 let changed=false,blocked=false
 for(const key of ['admin','serverMuted','serverDeafened']){
  if(!!me[key]!==!!data.me[key])changed=true
  me[key]=!!data.me[key]
 }
 for(const next of data.users){
  const old=people.get(next.id)
  if(!old)continue
  if(!!old.blocked!==!!next.blocked)blocked=true
  if(['blocked','unavailable','admin','serverMuted','serverDeafened','banned','revoked'].some(k=>!!next[k]!==!!old[k]))changed=true
  if(canContact(old)&&!canContact(next)){
   // Match the actual call, including while the screen picker is open.
   calls?.peerUnavailable(next.id)
   uploads?.cancelFor(next.id)
  }
 }
 return {changed,blocked}
}
function applyPolicies({changed,blocked}){
 if(!changed)return
 policy?.sync()
 profiles?.policyChanged()
 if(modal.open&&$('#storage'))settings()
 if(modal.open&&$('#group-picker'))$('#filter-members').dispatchEvent(new Event('input'))
 if(modal.open&&$('#new-group'))newMessage()
 if(!blocked)return
 // Existing shared rosters stay intact for encryption. Drop local decrypted
 // previews, attachments and search results before fetching visible history.
 community?.policyChanged()
 if(user(previousDM)?.blocked)previousDM=''
 if(!user()?.blocked&&!user()?.group)return
 finder?.close();viewingPast=false;loadingOlder=false;request++
 messages=[];keepBottom=true
 $('#history-top').replaceChildren();stream.replaceChildren()
 if(modal.open&&modal.matches('.lightbox,.shared-files'))modal.close()
 releaseAttachments()
 if(user()?.blocked){
  drafts.set(peer,draft.value)
  peer='';draft.value='';$('#emojis').hidden=true;$('#drop').hidden=true
  uploads?.render();blank()
  if(phone.matches)back()
 }else loadThread()
}
function refreshPeople(data){
 const changes=syncPolicies(data)
 config.invites=data.invites
 config.enrollment=data.enrollment
 $('#invite').hidden=!canInvite()
 if(publicHost())$('#invite').innerHTML=icon('user-round-plus')+'Manage signups'
 const previous=relayNames().join('\n')
 // The call controllers share this object. Replace the directory in place
 // so the next invitation sees the current routes without disrupting media.
 const oldPause=config.transferPause
 config.transferPause=data.transferPause||''
 setPlaybackPause(config.transferPause)
 config.relays=data.relays
 config.iceServers=data.iceServers
 config.secondaryIceServers=data.secondaryIceServers
 const available=relayNames()
 if(!available.includes(region))region=available[0]||''
 me.profile=data.me.profile
 for(const u of data.users)ingest(u)
 for(const g of data.groups||[])ingestGroup(g)
 profiles?.sync()
 applyPolicies(changes)
 groupCalls?.refresh?.()
 renderList()
 renderBar()
 if(!peer)blank()
 if(oldPause!==config.transferPause){
  if(config.transferPause)notice(config.transferPause)
  else if(oldPause)notice('Calls and file transfers are available again.')
  if(modal.open&&modal.querySelector('#storage'))settings()
  else if(modal.open&&modal.querySelector('#storage-info'))storage()
 }
 if(previous!==available.join('\n')&&modal.open&&modal.querySelector('[data-region]')){
  if(available.length>1&&!conversationRoute())pickRegion()
  else modal.close()
 }
}
function title(){
 const dms=conversations().reduce((v,p)=>v+(p.unread||0),0)
 community?.status(dms)
 const n=dms+(community?.unread()||0)
 document.title=(n?'('+n+') ':'')+'Harmony'
}
function renderList(){
 const q=$('#search').value.trim().toLowerCase()
 $('#new-group-shortcut').hidden=me.directOnly||Array.from(people.values()).filter(canGroup).length<2
 const list=conversations().filter(p=>p.name.toLowerCase().includes(q)&&(!p.revoked||p.last))
 list.sort((a,b)=>(b.last?.at||0)-(a.last?.at||0)||Number(b.online)-Number(a.online)||a.name.localeCompare(b.name))
 $('#count').textContent=me.directOnly?'':list.length||''
 side.innerHTML=list.map(p=>{
  const m=p.last,preview=m?(m.from===me.id?'You · ':p.group?(user(m.from)?.name||'Member')+' · ':'')+(m.text||m.file?.name||'Attachment'):p.group?groupLabel(p):p.online?'Online':'Offline'
  const date=m?dateLabel(m.at):''
  return `<button data-id="${p.id}" title="${p.group?'Group DM · ':''}${esc(p.name)}" class="person ${p.group?'group-person':''} ${peer===p.id?'active':''} ${p.unread?'unseen':''}">
    ${portrait(p,42)}<span class="summary"><b dir="auto">${esc(p.name)}</b><small dir="auto">${esc(p.revoked?'Access removed':p.changed?'Safety number changed':preview)}</small></span>
    <span class="timing"><time>${date==='Today'?fmtTime(m.at):date==='Yesterday'?'Yesterday':m?new Date(m.at).toLocaleDateString([],{month:'short',day:'numeric'}):''}</time>
    ${p.unread?`<em>${p.unread>99?'99+':p.unread}</em>`:''}</span></button>`
 }).join('')||`<p class="empty-list">${q?'No matches found.':canInvite()?'Invite someone to start a conversation.':'No conversations yet.'}</p>`
 $('#self').innerHTML=avatar({...me,online:socket?.readyState===1},36)+`<span class="summary"><b>${esc(me.name)}</b><small>${socket?.readyState===1?'Online':'Connecting…'}</small></span>`
 title()
}
function conversationRoute(p=user()){
 return p?.call?.region||calls?.activeRegion(p?.id)||''
}
function relayNames(){
 const names=configuredRelays(config)
 return names.length||config.relayOnly?names:['Direct']
}
function pickRegion(){
 const live=conversationRoute()
 if(live)return notice(config.relayOnly?'This call uses the '+live+' relay. The caller chooses the region.':'This call connects directly.')
 const names=relayNames()
 if(!names.length)return notice(config.transferPause||'No call relay is currently available.')
 if(names.length<2)return notice(config.relayOnly?'Calls use the '+names[0]+' relay.':'Local calls connect directly.')
 dialog('Call region',`<p>Choose where to route calls you start. Everyone in the call uses that relay until the call ends.</p>
  ${names.map(x=>`<button class="choice" data-region="${esc(x)}">${icon('signal')} ${esc(x)} ${region===x?icon('check'):''}</button>`).join('')}`)
 for(const el of modal.querySelectorAll('[data-region]'))el.onclick=()=>{
  if(!relayNames().includes(el.dataset.region))return modal.close()
  region=el.dataset.region;localStorage.setItem('region',region);modal.close();renderBar()
 }
}
function renderBar(){
 community?.draw()
 if(community?.selected())return community.bar()
 const p=user()
 $('#actions').hidden=!p
 $('#bar').classList.toggle('empty',!p)
 groupActivity(p,me,user,(id,screen)=>groupCalls.start(id,screen),p?.group&&groupCalls?.inGroup(p.id),config.transferPause)
 $('#recipient').innerHTML=p?`<button id="open-contact" title="${p.group?'Group members':'View profile'}" aria-label="${p.group?'View group members':'View '+esc(p.name)+'’s profile'}">
  ${portrait(p,38)}<span class="summary"><b>${esc(p.name)}</b>
   <small class="${p.changed?'warning':''}">${p.revoked?'Access removed':p.unavailable?'Unavailable':p.changed?'Key changed · Locked':p.group?groupLabel(p):p.online?'Online':'Offline'}</small></span></button>${ib('verify','lock-keyhole','Verify encryption')}`:
   `<span class="bar-title">${icon('messages-square')} Direct messages</span>`
 if(!p)return
 $('#find-message').disabled=!!p.changed
 if(p.changed)finder?.close()
 $('#open-contact').onclick=()=>p.group?groupDetails(p):profiles.open(p.id)
 $('#verify').onclick=()=>verify(p)
 const live=conversationRoute(p),route=config.relayOnly?(live||region||(config.transferPause?'Paused':'Unavailable')):'Direct'
 $('#region').innerHTML=icon('signal',16)+`<span>${esc(route)}</span>`+(!live&&relayNames().length>1?icon('chevron-down',14):'')
 $('#region').title=$('#region').ariaLabel=live?'Current call · '+route:config.transferPause||'Call region · '+route
 const noCall=!!(p.changed||!canContact(p)||p.archived||(!p.online&&!p.call)||(!live&&config.relayOnly&&!region))
 const directCall=!p.group&&!!live
 const joined=directCall||!!p.call?.participants.includes(me.id)
 $('#phone').disabled=noCall||joined||!!config.transferPause
 $('#phone').classList.toggle('in-progress',!!live)
 $('#phone').title=$('#phone').ariaLabel=p.group?(joined?(p.call.self?'In group call':'Active on another device'):p.call?'Join group call':'Start group call'):directCall?'Voice call in progress':'Start a voice call'
 const presenting=p.call?.presenter
 const elsewhere=joined&&!directCall&&!p.call.self
 $('#cast').disabled=noCall||!!presenting||elsewhere||directCall||!!config.transferPause
 $('#cast').title=$('#cast').ariaLabel=directCall?'Use the screen button in the call':elsewhere?'Active on another device':presenting===me.id?'Already sharing':presenting?'Someone is sharing':'Share your screen'
 $('#files').multiple=!p.group
 $('#compose').hidden=!!(!canContact(p)||p.changed||p.archived)
 draft.placeholder='Message '+p.name
}
function verify(p=user()){
 if(p.group)return groupDetails(p)
 dialog('Verify encryption',`<div class="verify-row">${avatar(me,52,false)}${icon('shield-check',24)}${avatar(p,52,false)}</div>
  <p>Compare this safety number with <strong>${esc(p.name)}</strong> in person or over a separate trusted channel. The numbers should match on both devices.</p>
  <code class="fingerprint">${keys.number(p)}</code>
  ${p.changed?'<p class="warning">The key on this server changed. Messages and calls are blocked. Contact the owner before reconnecting.</p>':''}
  <button class="primary" id="copyNumber">${icon('copy',17)} Copy safety number</button>`)
 $('#copyNumber').onclick=()=>copyText(keys.number(p))
}
function blank(){
 if(community?.selected())return
 $('#blank').hidden=!!peer
 $('.conversation').hidden=!peer
 if(peer)return
 const friends=Array.from(people.values()).some(canContact)
 $('#blank').innerHTML=`<div><div class="landscape"></div>
  <h1>${friends?'Start a conversation':'Welcome to Harmony'}</h1>
  <p>${friends?'Choose someone to message or call.':publicHost()?'Share the signup link with friends or open Server for the lobby and five voice channels.':canInvite()?'Invite a friend to chat privately, or open Server for the lobby and five voice channels.':'Your conversations will appear here.'}</p>
  ${friends||canInvite()?`<button class="primary" id="begin">${friends?icon('square-pen',17)+' New message':icon('user-round-plus',18)+' '+inviteLabel()}</button>`:''}
  <div class="secure">${icon('lock-keyhole',14)}End-to-end encrypted</div></div>`
 if($('#begin'))$('#begin').onclick=friends?newMessage:inviteFriend
}
function newMessage(){
 const list=Array.from(people.values()).filter(canContact)
 if(me.directOnly)return select(list.find(p=>p.owner)?.id)
 if(!list.length&&canInvite())return inviteFriend()
 dialog('New message',`<button id="new-group" class="choice">${icon('users-round',22)} <span>New group DM<small>3 or 4 people, including you</small></span>${icon('arrow-right',16)}</button><div class="choices">${list.map(p=>`<button class="choice" data-user="${p.id}">${avatar(p,34)} <b>${esc(p.name)}</b> ${icon('arrow-right',16)}</button>`).join('')}</div>${canInvite()?'<button class="primary" id="more">'+inviteLabel()+'</button>':''}`)
 $('#new-group').onclick=newGroup
 for (const el of modal.querySelectorAll('[data-user]'))el.onclick=()=>{modal.close();select(el.dataset.user)}
 if($('#more'))$('#more').onclick=inviteFriend
}
async function inviteFriend(){
 if(!canInvite()||exiting)return
 dialog(inviteLabel(),'<div id="invite-panel">Checking invitations…</div>','invite-dialog')
 const panel=$('#invite-panel')
 try{
  const {mountInvites}=await import('./invites.js')
  if(exiting||!panel.isConnected||!modal.open)return
  invites??=mountInvites(config.invites,me.owner,config.enrollment)
  invites.open(panel)
 }catch{if(panel.isConnected)panel.textContent='Could not open invitations. Close and try again.'}
}
function settings(){
 dialog('Settings',`<div class="profile">${avatar(me,48,false)}<div><b>${esc(me.name)}</b><small>${me.owner?'Server owner':me.admin?'Admin':'Member'} · ${esc(config.region)}</small></div></div>
 <button class="choice" id="edit-profile">${icon('circle-user-round')} Edit profile</button>
 <button class="choice" id="sounds"></button>
 ${noiseControl('settings')}
 ${me.owner||me.admin?`<button class="choice" id="members">${icon('users-round')} Manage members</button>`:''}
 <button class="choice" id="blocked-accounts">${icon('eye-off')} Blocked accounts</button>
 <button class="choice" id="storage">${icon('folder')} Attachment storage</button>
 ${config.transferPause?'<p class="fine" role="status">'+esc(config.transferPause)+'</p>':''}
 ${installOption()}
 <button class="choice" id="lock">${icon('lock-keyhole')} Lock Harmony</button>
 <button class="choice red" id="out">${icon('log-out')} Sign out</button>
 <p class="fine">Messages, uploads and calls are end-to-end encrypted. The host can see names, participants, times and transfer sizes. ${config.relayOnly?'Calls run through a relay.':'Direct calls can reveal your IP address to the other person.'}</p>`)
 $('#edit-profile').onclick=profiles.edit
 const sounds=()=>$('#sounds').innerHTML=localStorage.getItem('quiet')==='1'?icon('bell-off')+' Sounds off':icon('bell')+' Sounds on'
 sounds()
 $('#sounds').onclick=()=>{localStorage.setItem('quiet',localStorage.getItem('quiet')==='1'?'0':'1');sounds()}
 wireNoiseControl('settings')
 if(me.owner||me.admin)$('#members').onclick=policy.members
 $('#blocked-accounts').onclick=policy.blocked
 $('#storage').onclick=storage
 wireInstall()
 $('#lock').onclick=()=>lock()
 $('#out').onclick=()=>lock(true)
}
function capacityView({used,limit,reserved,maxPlaintext,drive,backup,shared}){
 if(!me.owner||!Number.isSafeInteger(used))return ''
 const full=16*1024**3
 // Round down so 15.999 GiB is never advertised as 16 GiB.
 const ceiling=n=>{
  const unit=n>=1024**3?3:n>=1024**2?2:n>=1024?1:0
  return Math.floor(n/1024**unit*100)/100+' '+['B','KiB','MiB','GiB'][unit]
 }
 const maximum=!Number.isSafeInteger(maxPlaintext)?'Space check unavailable':
   maxPlaintext<=0?'No room for another file':maxPlaintext>=full?'A 16 GiB file fits now':'Up to '+ceiling(maxPlaintext)+' for the next file'
 const meter=(label,n,cap)=>cap?`<progress max="${cap}" value="${Math.min(cap,n)}" aria-label="${label}"></progress>`:''
 const stamp=t=>esc(new Date(t*1000).toLocaleString([], {month:'short',day:'numeric',hour:'numeric',minute:'2-digit'}))
 const size=n=>n>=1e12?Number((n/1e12).toFixed(3))+' TB':n>=1e9?Number((n/1e9).toFixed(2))+' GB':bytes(n)
 const row=(label,n,cap)=>`<div class="storage-line"><span>${label}</span><b>${size(n)}${cap?' of '+size(cap):''}</b></div>${meter(label,n,cap)}`
 const status=drive?.ready?'Drive connected':drive?.checkedAt?'Sync paused':'Checking Drive…'
 const snapshot=backup?.failed?'Last backup failed':backup?.lastAt?'Last backup '+stamp(backup.lastAt):'Waiting for the first backup'
 const gib=n=>Number((n/1024**3).toFixed(2))+' GiB'
 const usage=!shared?'':!shared.available?'<small role="status">Checking the monthly transfer allowance. Calls and file transfers are paused.</small>':
  `<div class="storage-line"><span>Monthly traffic</span><b>${gib(shared.used)} of ${gib(shared.limit)}</b></div>
   ${meter('Monthly traffic',shared.used,shared.limit)}
   <small>Web, downloads and calls share this allowance. New calls and file transfers pause at ${gib(shared.limit*.9)}. The last ${gib(shared.reserve)} is reserved for web traffic.</small>
   <small>Resets ${stamp(shared.resetAt)} local time. This meter is separate from Cloud Billing.</small>`
 return `<section id="capacity">
   <div><span>Shared storage</span><button class="link" id="check-storage" aria-label="Refresh available space">${icon('refresh-cw',15)}Refresh</button></div>
   ${drive?`<h3>${status}</h3>
    <small>${drive.problem?esc(drive.problem):drive.pending?drive.pending+' pending changes':'Encrypted attachments and profiles'}</small>
    ${row('Messages',drive.chat,drive.chatLimit)}
    ${row('Profile media',drive.profiles,drive.profileLimit)}
    <div class="storage-line"><span>Temporary space</span><b>${bytes(drive.staged)}${drive.stageLimit?' of '+bytes(drive.stageLimit):''}</b></div>
    ${meter('Temporary space',drive.staged,drive.stageLimit)}
    <small>${size(drive.headroom)} reserved for your personal Drive files.</small>`:
    `<h3>${bytes(used)} used${limit?' of '+bytes(limit):''}</h3>${meter('Shared storage used',used,limit)}`}
   ${shared?.blocked?'':`<strong>${maximum}</strong>`}
   <small>Includes ${bytes(reserved||0)} in unfinished transfers. The estimate accounts for encryption and reserved disk space.</small>
   ${backup?`<div class="storage-line"><span>Encrypted local backups</span><b>${bytes(backup.used)} of ${bytes(backup.limit)}</b></div>
      <small>${snapshot} · Up to ${backup.days} daily snapshots. Media files are stored separately.</small>`:''}
   ${usage}
  </section>`
}
async function storage(){
 dialog('Attachment storage','<p id="loading-storage">Checking available space…</p>')
 const wait=$('#loading-storage')
 try{
  const info=await api('storage'),{pending}=info
  if(!modal.open||!wait.isConnected)return
  const older=pending.filter(x=>!uploads.running(x.id))
  dialog('Attachment storage',`
   ${capacityView(info)}
   ${config.transferPause&&info.shared?.available!==false?'<p class="fine" role="status">'+esc(config.transferPause)+'</p>':''}
   <p class="fine" id="storage-info">You can free space by removing your profile media or deleting your own messages with attachments. ${me.directOnly?'Unfinished uploads expire after seven days.':'Group uploads expire after 15 minutes of inactivity. Other unfinished uploads expire after seven days.'}</p>
   <div class="choices">${older.map(n=>`<div class="choice"><span>${bytes(n.offset)} of ${bytes(n.size)}</span><button class="link red" data-discard="${n.id}">Discard</button></div>`).join('')}</div>
   <p class="fine">${older.length?'These unfinished uploads are outside this tab. Discarding one will stop it on any other device.':'No unfinished uploads outside this tab.'}</p>`)
  if($('#check-storage'))$('#check-storage').onclick=storage
  for(const btn of modal.querySelectorAll('[data-discard]'))btn.onclick=async()=>{
   if(!confirm('Discard this unfinished transfer?'))return
   try{await api('uploads/'+btn.dataset.discard,undefined,'DELETE');storage()}catch(e){fail(e)}
  }
 }catch(e){if(wait.isConnected)wait.textContent=e.message}
}
function details(){
 const files=messages.filter(m=>m.file).reverse()
 dialog('Shared files',`<p>${files.length?'Attachments from the messages loaded in this chat.':'No attachments in the loaded messages.'}</p><div class="choices">${files.map(m=>fileRow(m.file)).join('')}</div>`,'shared-files')
}
function attachment(f){
 const url=fileURL(f)
 const preview=typeof f.poster==='string'&&/^data:image\/webp;base64,[A-Za-z0-9+/=]{1,14500}$/.test(f.poster)?f.poster:''
 let media=''
 if(f.size<=48*1024**2&&/^image\/(jpeg|png|gif|webp|avif)$/.test(f.type))media=`<button class="view-image" data-full="${f.id}"><img src="${url}" alt="${esc(f.name)}" loading="lazy"></button>`
 if(/^video\/(webm|mp4|ogg|quicktime)$/.test(f.type))media=`<video controls playsinline preload="none" ${preview?`poster="${preview}"`:''} src="${url}"></video>`
 if(/^audio\//.test(f.type))media=`<audio controls preload="none" src="${url}"></audio>`
 if(!media)return fileRow(f)
 return `<div class="media">${media}<div class="caption"><span dir="auto">${esc(f.name)}</span>${download(f)}</div></div>`
}
const dayLine=m=>`<div class="day"><span>${esc(dateLabel(m.at))}</span></div>`
const messageProfile=sender=>`<button type="button" class="message-profile" title="View profile" aria-label="View ${esc(sender.name)}’s profile">${avatar(sender,38,false)}</button>`
const byline=(sender,m)=>`<div class="byline"><b>${esc(sender.name)}</b><time title="${esc(new Date(m.at).toLocaleString())}">${fmtTime(m.at)}</time></div>`
function messageView(m,prev){
 const day=!prev||dayKey(m.at)!==dayKey(prev.at)
 const compact=!day&&m.from===prev.from&&m.at-prev.at<4*60000
 const sender=compact?null:user(m.from)
 return `${day?dayLine(m):''}
 <article class="${compact?'compact':''}" data-mid="${m.id}">
  ${compact?`<time>${fmtTime(m.at)}</time>`:messageProfile(sender)}
  <div class="body">${compact?'':byline(sender,m)}
   ${m.text?`<div class="text ${m.failed?'warning':''}" dir="auto">${linkify(m.text)}</div>`:''}
   ${m.file?attachment(m.file):''}</div>
  <div class="tools">${m.text&&!m.failed?`<button class="ib" aria-label="Copy message" title="Copy message" data-copy>${icon('copy',16)}</button>`:''}
   ${m.from===me.id?`<button class="ib red" aria-label="Delete message" title="Delete message" data-delete>${icon('trash-2',16)}</button>`:''}</div>
 </article>`
}
stream.onclick=e=>{
 const el=e.target.closest('article'),m=messages.find(x=>x.id===el?.dataset.mid)
 if(!m)return
 if(e.target.closest('.message-profile'))return profiles.open(m.from)
 if(e.target.closest('[data-copy]'))return copyText(m.text)
 if(e.target.closest('[data-full]')){
  dialog(m.file.name,`<img src="${fileURL(m.file)}" alt="${esc(m.file.name)}">${download(m.file)}`,'lightbox');return
 }
 if(e.target.closest('[data-delete]')){
  const id=peer
  dialog('Delete message?',`<p>This removes the message${m.file?' and its attachment':''} for ${user(id)?.group?'everyone in this group':'both people'}. Copies already saved on other devices will remain.</p><button class="primary danger" id="delete">${user(id)?.group?'Delete for everyone':'Delete for both'}</button>`)
  $('#delete').onclick=async()=>{
   try{await api('messages/'+m.id+'?peer='+id,undefined,'DELETE');modal.close();if(peer===id)removeMessage(m.id)}catch(err){fail(err)}
  }
 }
}
function removeMessage(mid){
 finder?.remove(mid)
 if(!messages.some(m=>m.id===mid))return
 messages=messages.filter(m=>m.id!==mid);redraw()
}
function redraw(){
 stream.innerHTML=messages.map((m,i)=>messageView(m,messages[i-1])).join('')
 releaseAttachments()
 if(keepBottom)bottom()
}
// While following a live chat, keep two to three pages. A reader browsing
// older pages keeps their place. Search owns a separate, on-demand index.
function trimHistory(){
 if(messages.length<=150||loadingOlder||viewingPast)return
 const cut=messages.length-100,first=messages[cut]
 const anchor=stream.querySelector('article[data-mid="'+CSS.escape(first.id)+'"]')
 if(!anchor)return
 // Never unmount a playing clip or re-create the players we are keeping.
 for(const player of stream.querySelectorAll('audio,video')){
  if((!player.paused||player===document.pictureInPictureElement)&&
     (anchor.compareDocumentPosition(player)&Node.DOCUMENT_POSITION_PRECEDING))return
 }
 const range=document.createRange()
 range.setStart(stream,0)
 range.setEndBefore(anchor)
 range.deleteContents()
 messages.splice(0,cut)
 anchor.insertAdjacentHTML('beforebegin',dayLine(first))
 if(anchor.classList.contains('compact')){
  const sender=user(first.from)
  anchor.classList.remove('compact')
  anchor.querySelector(':scope > time').outerHTML=messageProfile(sender)
  anchor.querySelector('.body').insertAdjacentHTML('afterbegin',byline(sender,first))
 }
 if(!$('#older'))intro(true)
 releaseAttachments()
}
stream.addEventListener('pause',()=>{if(keepBottom)trimHistory()},true)
function bottom(){
 trimHistory()
 log.scrollTop=log.scrollHeight;keepBottom=true;$('#latest').hidden=true
 markRead()
}
function markRead(){
 if(finder?.active||viewingPast||exiting)return
 const last=messages.at(-1)
 if(!last||!user()?.unread||reading===last.id||!keepBottom||document.hidden||$('#home').classList.contains('list-mode'))return
 reading=last.id
 api('read',{peer,id:last.id}).catch(()=>{}).finally(()=>{reading=''})
}
log.onscroll=()=>{
 keepBottom=!viewingPast&&log.scrollHeight-log.scrollTop-log.clientHeight<72
 $('#latest').hidden=keepBottom; if(keepBottom)markRead()
}
const followHistory=new ResizeObserver(()=>{if(keepBottom)log.scrollTop=log.scrollHeight})
followHistory.observe(stream)
followHistory.observe(log)
document.addEventListener('visibilitychange',markRead)
function latest(){
 if(!viewingPast)return bottom()
 messages=[];viewingPast=false;keepBottom=true
 loadThread()
}
$('#latest').onclick=latest
// A search jump replaces only the displayed history window. Do not attach
// live messages below an older page as if there were no gap between them.
function revealMatch(mid,page,past){
 if(page){
  ++request;loadingOlder=false;keepBottom=false;viewingPast=past
  messages=page
  intro(page.length===50);redraw()
 }
 const hit=stream.querySelector('article[data-mid="'+CSS.escape(mid)+'"]')
 if(!hit)return false
 clearTimeout(jumpTimer)
 stream.querySelector('.search-target')?.classList.remove('search-target')
 hit.classList.add('search-target')
 jumpTimer=setTimeout(()=>hit.classList.remove('search-target'),2500)
 log.scrollTop+=hit.getBoundingClientRect().top-log.getBoundingClientRect().top-
  Math.max(10,(log.clientHeight-hit.offsetHeight)/2)
 keepBottom=!viewingPast&&log.scrollHeight-log.scrollTop-log.clientHeight<72
 $('#latest').hidden=keepBottom
 return true
}
function intro(older){
 const p=user(),top=$('#history-top')
 top.innerHTML=older?'<button class="link" id="older">Load earlier messages</button>':
  `<div id="intro">${portrait(p,58)}<h2>${esc(p.name)}</h2>
   <button class="secure" id="compare">${icon('lock-keyhole',14)}End-to-end encrypted · Verify</button></div>`
 if(older)$('#older').onclick=()=>loadThread(true)
 else $('#compare').onclick=()=>verify()
}
async function loadThread(older=false){
 if(!peer||older&&loadingOlder)return
 const id=peer,n=++request,cursor=older?messages[0]?.id:''
 loadingOlder=older
 try{
  const data=await api('messages?peer='+id+(cursor?'&before='+cursor:''))
  if(id!==peer||n!==request)return
  const batch=data.messages.filter(m=>!user(m.from)?.blocked).map(m=>keys.message(user(),m))
  const h=log.scrollHeight,scroll=log.scrollTop
  const combined=older?[...batch,...messages]:[...batch,...messages.filter(m=>m.id>(batch.at(-1)?.id||''))]
  messages=Array.from(new Map(combined.map(m=>[m.id,m])).values())
  intro(batch.length===50)
  redraw()
  if(older)log.scrollTop=scroll+log.scrollHeight-h
  else bottom()
 }catch(e){if(n===request){$('#history-top').innerHTML='<button id="retry" class="link">Try loading messages again</button>';$('#retry').onclick=()=>loadThread(older);fail(e)}}
 finally{if(n===request)loadingOlder=false}
}
function enterCommunity(){
 if(peer){previousDM=peer;drafts.set(peer,draft.value)}
 finder?.close();viewingPast=false;loadingOlder=false;request++
 peer='';messages=[];keepBottom=true;draft.value=''
 $('#emojis').hidden=true;$('#drop').hidden=true
 $('#history-top').replaceChildren();stream.replaceChildren()
 releaseAttachments()
 renderList()
}
function openMessages(){
 if(previousDM&&user(previousDM)&&!user(previousDM).blocked)select(previousDM)
 else{blank();renderBar();renderList()}
 if(phone.matches)back()
}
function select(id){
 if(!people.has(id)&&!groups.has(id)||user(id)?.blocked)return
 community?.close()
 $('#home').classList.remove('list-mode')
 if(id===peer){markRead();return}
 finder?.close();viewingPast=false
 if(peer)drafts.set(peer,draft.value)
 peer=id;messages=[];keepBottom=true
 $('#history-top').replaceChildren();stream.replaceChildren()
 releaseAttachments()
 draft.value=drafts.get(id)||''
 $('#emojis').hidden=true
 blank();renderList();renderBar();uploads.render();sizeDraft()
 loadThread()
 if(!phone.matches)draft.focus()
}
function delivered(incoming){
 const id=isGroup(incoming.to)||incoming.from===me.id?incoming.to:incoming.from,p=user(id)
 if(!p)return reloadPeople()
 if((!p.group&&!canContact(p))||user(incoming.from)?.blocked)return
 const m=keys.message(p,incoming)
 if(!p.last||p.last.id<m.id){
  p.last=m
  if(m.from!==me.id){
   p.unread=(p.unread||0)+1
   if(document.hidden||peer!==id||$('#home').classList.contains('list-mode'))tone('message')
  }
  renderList()
 }
 if(id!==peer)return
 finder?.add(m)
 if(viewingPast){
  if(m.from===me.id)latest()
  return
 }
 if(messages.some(x=>x.id===m.id))return
 stream.insertAdjacentHTML('beforeend',messageView(m,messages.at(-1)))
 messages.push(m)
 if(m.from===me.id||keepBottom)bottom()
}
async function reloadPeople(){
 if(refreshing){refreshAgain=true;return refreshing}
 refreshing=(async()=>{
  let ok
  do{
   refreshAgain=ok=false
   try{
    const data=await directory()
    if(!exiting){
     refreshPeople(data)
     for(const [id,{event,ws}] of pendingRooms){
      if(!groups.has(id)&&!community?.room(id))continue
      pendingRooms.delete(id)
      if(ws===socket&&ws.readyState===1)groupEvent(event,ws)
     }
     ok=true
    }
   }
   catch(e){if(e.status===401)resetDirectory()}
  }while(refreshAgain&&!exiting)
  return ok
 })().finally(()=>refreshing=null)
 return refreshing
}
// A policy notification contains no account IDs. If a directory read fails
// temporarily, reconcile again even when no other socket event follows it.
async function refreshPolicy(){
 const ok=await reloadPeople()
 clearTimeout(policyTimer)
 if(!ok&&!exiting)policyTimer=setTimeout(refreshPolicy,2500)
 return ok
}
function sendLive(event){
 if(socket?.readyState!==1||exiting)return false
 try{socket.send(JSON.stringify(event));return true}catch{return false}
}
function groupCommand(group,action,call='',selectedRegion=region,audioOnly=false){
 return sendLive({type:'group-call',group,action,call,region:selectedRegion,voicePolicy:1,audioOnly})
}
function groupSignal(to,group,call,body){
 try{
  const channel=community?.room(group)
  if(channel)return community.signal(to,channel,call,body)
  const box=keys.sealSignal(to,groups.get(group),call,body)
  return sendLive({type:'group-signal',group,call,to,data:{box}})
 }catch{return false}
}
function seen(box){
 if(!box||recentSignals.has(box))return true
 recentSignals.add(box)
 if(recentSignals.size>512)recentSignals.delete(recentSignals.values().next().value)
 return false
}
let groupBarPending=false
function updateGroupBar(id){
 if(community?.room(id)){if(!exiting)community.draw();return}
 if(id!==peer||groupBarPending)return
 // A single room event can update membership and the local call stage.
 groupBarPending=true
 queueMicrotask(()=>{groupBarPending=false;if(!exiting&&id===peer)renderBar()})
}
function groupEvent(event,ws){
 if(me.directOnly)return
 if(community?.room(event.group)){
  if(event.from&&user(event.from)?.directOnly)return
  if(event.type==='group-call'&&Array.isArray(event.participants)&&event.participants.some(uid=>!user(uid))){
   if(!event.refreshed){
    pendingRooms.set(event.group,{event:{...event,refreshed:true},ws});reloadPeople()
   }
   return
  }
  if(event.type==='group-call')pendingRooms.delete(event.group)
  community.event(event)
  return
 }
 const g=groups.get(event.group)
 if(!g){
  // An immediate call may arrive while the new group's roster is in flight.
  // Keep only its latest server state. A leave cancels a now-empty room.
  if(event.type==='group-call'&&isGroup(event.group)){
   const previous=pendingRooms.get(event.group)?.event
   if(!event.call||!event.participants?.length)pendingRooms.delete(event.group)
   else{
    if(previous?.action==='join'&&previous.call===event.call)event.action='join'
    pendingRooms.set(event.group,{event,ws})
    if(!refreshing)reloadPeople()
   }
  }
  if(event.type==='group-upload')reloadPeople()
  return
 }
 if(event.type==='group-upload'){
  g.uploadBy=g.activeMembers.includes(event.by)?event.by:''
  if(g.id===peer)renderBar()
 }else if(event.type==='group-call'){
  if(!Array.isArray(event.participants)||event.participants.length>4||event.participants.some(id=>!g.activeMembers.includes(id)))return
  // The controller stores the validated room on g and schedules its header.
  groupCalls.event(event)
  renderList()
 }else if(event.type==='group-signal'){
  const box=event.data?.box
  if(seen(box))return
  try{
   const body=keys.openSignal(event.from,g,event.call,box)
   groupCalls.receive(event.from,g.id,event.call,body)
  }catch{notice('Could not verify the group call. Check safety numbers and device clocks.')}
 }
}
function connect(){
 if(exiting)return
 clearTimeout(reconnectId)
 const ws=socket=new WebSocket((location.protocol==='https:'?'wss://':'ws://')+location.host+'/ws?directory=2')
 ws.onopen=async()=>{
  if(exiting||socket!==ws)return
  retry=400
  const recovering=!$('#connection').hidden
  $('#connection').hidden=true
  await reloadPeople()
  if(exiting||socket!==ws||ws.readyState!==1)return
  if(recovering){invites?.refresh();community?.online()}
  renderList()
  if(recovering&&peer){viewingPast=false;messages=[];loadThread()}
 }
 ws.onmessage=e=>{
  if(exiting||socket!==ws)return
  const event=JSON.parse(e.data)
  // Reconcile a snapshot that crossed a newer notification on the wire.
  if(refreshing&&['profile','presence','message','read','group-upload'].includes(event.type))refreshAgain=true
  if(event.type==='policy'){refreshPolicy();return}
  if(event.type==='groups'||event.type==='relays'){reloadPeople();return}
  if(event.type==='invites'){invites?.refresh();return}
  if(event.type==='lobby'||event.type==='lobby-deleted'){community?.lobbyEvent(event);title();return}
  if(event.type.startsWith('group-')){groupEvent(event,ws);return}
  if(event.type==='profile')profiles.event(event)
  if(event.type==='message')delivered(event.message)
  if(event.type==='deleted'){
   if(event.peer===peer)removeMessage(event.id)
   reloadPeople()
  }
  if(event.type==='presence'){
   const u=event.user
   if(u.id===me.id)return
   const old=user(u.id)
   if(old&&!!old.directOnly!==!!u.directOnly)return resetDirectory()
   if(!visibleContact(u))return
   people.set(u.id,{...old,...u,changed:!keys.pin(u)})
   profiles.syncOne(people.get(u.id))
   if(!old&&!u.revoked)profiles.newReaders()
   if(!u.online||u.revoked)calls.peerOffline(u.id)
   if(u.revoked&&!old?.revoked)uploads?.cancelFor(u.id)
   for(const g of groups.values())if(g.members.includes(u.id))refreshGroup(g,me,user)
   if(u.revoked||user(u.id)?.changed)groupCalls?.refresh?.()
   renderList();renderBar();if(!peer)blank()
  }
  if(event.type==='read'){
   const p=user(event.peer)
   if(p&&event.id>=(p.last?.id||'')){p.unread=0;renderList()}
  }
  if(event.type==='signal'){
   const from=user(event.from),box=event.data?.box
   if(!canContact(from)||from.group||seen(box))return
   try{
    const data=keys.open(from,'signal',event.from,box)
    if(groupCalls?.active()){
     if(data.kind==='invite')sendSignal(event.from,{kind:'busy',src:crypto.randomUUID().replaceAll('-',''),id:data.id,dst:data.src})
     return
    }
    calls.receive(event.from,data)
   }catch{notice('Could not verify the call. Check safety numbers and device clocks.')}
  }
  if(event.type==='offline')calls.peerOffline(event.to)
 }
 ws.onclose=()=>{
  if(exiting||socket!==ws)return
  finder?.close()
  $('#connection').hidden=false
  pendingRooms.clear()
  for(const g of groups.values())g.call=null
  groupCalls?.disconnected();community?.offline();calls.disconnected();renderList();renderBar()
  reconnectId=setTimeout(async()=>{await reloadPeople();connect()},retry)
  retry=Math.min(8000,retry*2)
 }
}
function sendSignal(id,body){
 if(socket?.readyState!==1||!canContact(user(id)))return false
 const box=keys.seal(user(id),'signal',body)
 socket.send(JSON.stringify({type:'signal',to:id,data:{box}}))
 return true
}
function sizeDraft(){
 draft.style.height='auto'
 draft.style.height=Math.min(160,draft.scrollHeight)+'px'
 $('#send').disabled=!draft.value.trim()&&!uploads?.has()
}
draft.oninput=sizeDraft
draft.onkeydown=e=>{
 if(e.key==='Enter'&&!e.shiftKey&&!e.isComposing&&!phone.matches){
  e.preventDefault();$('#compose').requestSubmit()
 }
}
$('#compose').onsubmit=async e=>{
 e.preventDefault()
 const text=draft.value.trim(),p=peer
 if(!canContact(user(p))||(!text&&!uploads.has()))return
 if(uploads.has()&&config.transferPause)return notice(config.transferPause)
 if([...text].length>4000)return notice('Messages can be up to 4,000 characters.')
 draft.value='';sizeDraft();draft.focus()
 if(uploads.has())return uploads.submit(text)
 try{delivered(await api('messages',{peer:p,text:encode(p,text)}))}
 catch(err){
  if(peer===p){draft.value=text+(draft.value?'\n'+draft.value:'');sizeDraft()}
  else drafts.set(p,text)
  fail(err)
 }
}
function addFiles(files){if(!canContact(user()))return;if(config.transferPause)return notice(config.transferPause);uploads.add(files)}
$('#files').onchange=e=>{addFiles(e.target.files);e.target.value='';draft.focus()}
$('#attach').onclick=()=>config.transferPause?notice(config.transferPause):$('#files').click()
document.addEventListener('paste',e=>{
 if(peer&&!modal.open&&e.clipboardData?.files.length){e.preventDefault();addFiles(e.clipboardData.files)}
})
let drag=0
document.addEventListener('dragover',e=>{if(e.dataTransfer.types.includes('Files'))e.preventDefault()})
document.addEventListener('dragenter',e=>{if(canContact(user())&&!modal.open&&e.dataTransfer.types.includes('Files')){drag++;$('#drop').hidden=false}})
document.addEventListener('dragleave',()=>{drag=Math.max(0,drag-1);if(!drag)$('#drop').hidden=true})
document.addEventListener('drop',e=>{
 e.preventDefault();drag=0;$('#drop').hidden=true
 if(peer&&!modal.open)addFiles(e.dataTransfer.files)
})
$('#emojis').innerHTML='😂 🤣 🫠 😍 🥹 😭 😎 🥳 🤝 👀 🔥 ❤️ 💜 ✨ 👍 👎 🙌 👋 🫡 🫶 🙏 💯 🎧 🎮 🪐 🌙 ⭐ 🚀 ✅ 🎉 💀 🐈'.split(' ').map(x=>`<button type="button">${x}</button>`).join('')
$('#emojis').onclick=e=>{if(e.target.tagName==='BUTTON'){draft.setRangeText(e.target.textContent,draft.selectionStart,draft.selectionEnd,'end');draft.focus();sizeDraft()}}
$('#smile').onclick=()=>$('#emojis').hidden=!$('#emojis').hidden
document.addEventListener('click',e=>{if(!e.target.closest('#smile,#emojis'))$('#emojis').hidden=true})
document.addEventListener('keydown',e=>{
 if(e.key==='Escape')$('#emojis').hidden=true
 if((e.ctrlKey||e.metaKey)&&e.key==='k'&&me&&!modal.open){e.preventDefault();newMessage()}
})
function back(){finder?.close();$('#home').classList.add('list-mode')}
$('#back').onclick=back
phone.onchange=()=>{if(community?.selected())community.resized();else $('#home').classList.toggle('list-mode',phone.matches&&!peer)}
$('#region').onclick=pickRegion
side.onclick=e=>{const el=e.target.closest('[data-id]');if(el)select(el.dataset.id)}
$('#search').oninput=renderList
$('#search').onkeydown=e=>{if(e.key==='Enter'&&side.firstElementChild?.dataset.id)select(side.firstElementChild.dataset.id)}
$('#invite').onclick=inviteFriend
$('#new').onclick=newMessage
$('#new-group-shortcut').onclick=newGroup
$('#settings').onclick=settings
$('#details').onclick=details

// A changed directory must drop cached profiles, dialogs, calls, searches and
// decrypted history together. Keep the session, stored messages and uploads.
function resetDirectory(){
 if(exiting)return
 document.body.hidden=true
 uploads?.detach()
 releaseDialog('directory-reset')
 purge()
 location.replace('/')
}
function purge(){
 if(exiting)return
 exiting=true;clearTimeout(reconnectId);clearTimeout(policyTimer)
 finder?.destroy();invites?.destroy();clearTimeout(jumpTimer)
 groupCalls?.destroy();community?.destroy();calls?.destroy();socket?.close();profiles?.destroy();clearPlayback();keys?.lock()
 pendingRooms.clear();recentSignals.clear();drafts.clear();groups.clear();people.clear();messages=[]
 peer=previousDM='';request++
}
async function lock(logout=false){
 if(exiting||!me)return
 if(uploads?.pending()&&!confirm('Cancel pending uploads and lock Harmony?'))return
 uploads?.clear()
 purge()
 document.body.hidden=true
 if(logout)try{await api('logout',{})}catch(e){if(e.status!==401)alert('Could not sign out. Your session will lock.')}
 location.replace('/')
}
window.addEventListener('expired',()=>{if(me)resetDirectory()})
window.addEventListener('pagehide',()=>{if(me)purge()})
window.addEventListener('pageshow',e=>{if(e.persisted)location.reload()})
export function start(data,vault,{openLobby=false}={}){
 me=data.me;keys=groupCodec(vault,me,user);config=data
 const names=relayNames(),pref=localStorage.getItem('region')
 region=names.includes(pref)?pref:(names[0]||'')
 if(me.directOnly){
  $('#new').hidden=true
  $('#sidebar .search').hidden=true
 }
 $('#gate').hidden=true;$('#home').hidden=false
 policy=mountModeration({me,people,user,refresh:refreshPolicy,invite:canInvite()?{open:inviteFriend,label:inviteLabel()}:null})
 profiles=mountProfiles({me,people,user,keys,select,verify,policy})
 finder=messageSearch({me,user,keys,reveal:revealMatch})
 refreshPeople(data)
 const common={config,user,select,directory,connected:()=>socket?.readyState===1,region:()=>region}
 calls=mountCalls({...common,update:()=>{if(!exiting)renderBar()},send:sendSignal,busy:()=>groupCalls?.active(),startGroup:(id,screen)=>groupCalls.start(id,screen)})
 if(!me.directOnly){
  community=mountCommunity({me,people,user,keys,config,phone,seen,sendLive,title,profile:id=>profiles.open(id),verify,
   refresh:reloadPeople,online:common.connected,openDM:openMessages,enter:enterCommunity,controller:()=>groupCalls})
  groupCalls=mountGroupCalls({...common,user:id=>community.room(id)||user(id),
   select:id=>community.room(id)?community.open(true):select(id),
   command:groupCommand,signal:groupSignal,busy:()=>calls.active(),update:updateGroupBar})
 }
 uploads=createUploads({peer:()=>peer,changed:sizeDraft,delivered,encode,group:id=>groups.get(id)})
 blank()
 if(openLobby&&community)community.open(true)
 else if(phone.matches)back()
 else if(data.users.length)select(conversations().filter(p=>!p.revoked||p.last).sort((a,b)=>(b.last?.at||0)-(a.last?.at||0))[0]?.id)
 connect()
}
