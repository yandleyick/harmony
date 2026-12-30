import {$,api,esc,icon,avatar,fmtTime,dayKey,dateLabel,notice,dialog,modal,copyText,linkify} from './ui.js'
import {sealLobby,openLobby} from './community-messages.js'

export function mountLobby({me,user,members,keys,profile,refresh,visible,notify}){
 const panel=document.createElement('section')
 panel.id='lobby-pane'
 panel.setAttribute('aria-label','Encrypted text lobby')
 panel.hidden=true
 panel.innerHTML=`
  <div id="lobby-history" tabindex="0" aria-label="Lobby messages">
   <div id="lobby-intro"></div>
   <div id="lobby-posts" role="log" aria-live="polite"></div>
  </div>
  <button id="lobby-latest" hidden>New posts ${icon('arrow-down',15)}</button>
  <footer><form id="lobby-form">
   <textarea id="lobby-draft" rows="1" placeholder="Message everyone in Lobby" aria-label="Message everyone in Lobby"></textarea>
   <button id="lobby-send" aria-label="Send lobby message" title="Send to all current members" disabled>${icon('send-horizontal',18)}</button>
  </form></footer>`
 $('#thread').before(panel)
 const log=$('#lobby-history'),intro=$('#lobby-intro'),list=$('#lobby-posts'),form=$('#lobby-form'),draft=$('#lobby-draft'),send=$('#lobby-send'),latest=$('#lobby-latest')
 let items=[],gone=false,following=true,unread=0,more=false,serial=0,loading=false,sending=false,ready=false
 const deleted=new Set(),unreadByAuthor=new Map()
 let first=''
 const hidden=m=>user(m.from)?.blocked||user(m.from)?.directOnly
 function post(m,prev){
  const u=user(m.from)||{name:'Member',id:m.from}
  const day=!prev||dayKey(m.at)!==dayKey(prev.at)
  const compact=!day&&m.from===prev.from&&m.at-prev.at<240000
  const copy=m.failed?'':'<button class="ib" type="button" data-lobby-copy aria-label="Copy message" title="Copy message">'+icon('copy',16)+'</button>'
  const remove=m.from===me.id?'<button class="ib red" type="button" data-lobby-delete aria-label="Delete post" title="Delete for everyone">'+icon('trash-2',16)+'</button>':''
  return (day?'<div class="day"><span>'+esc(dateLabel(m.at))+'</span></div>':'')+
   `<article class="${compact?'compact':''}" data-post="${m.id}">
    ${compact?`<time>${fmtTime(m.at)}</time>`:`<button class="message-profile" type="button" aria-label="Open profile for ${esc(u.name)}" data-author>${avatar(u,38,false)}</button>`}
    <div class="body">${compact?'':`<div class="byline"><b dir="auto">${esc(u.name)}</b><time title="${esc(new Date(m.at).toLocaleString())}">${fmtTime(m.at)}</time></div>`}
    <div class="text${m.failed?' warning':''}" dir="auto">${linkify(m.text)}</div></div>
    <div class="tools">${copy}${remove}</div></article>`
 }
 function header(){
  if(more){
   intro.innerHTML='<button type="button" class="link" id="lobby-earlier">Load earlier posts</button>'
   $('#lobby-earlier').onclick=()=>sync(true)
   return
  }
  intro.innerHTML=`<div class="lobby-art"></div><h2>Welcome to the lobby</h2>
   <p>Everyone on this server can chat here. New members see posts from the time they join.</p>
   <small>${icon('lock-keyhole',14)} End-to-end encrypted</small>`
 }
 function atEnd(){
  if(gone||!visible()||document.hidden||!following)return
  if(unread){unread=0;unreadByAuthor.clear();notify(0)}
  latest.hidden=true
 }
 function bottom(){
  following=true
  log.scrollTop=log.scrollHeight
  atEnd()
 }
 function draw(){
  header()
  list.innerHTML=items.map((m,i)=>post(m,items[i-1])).join('')
  if(following)bottom()
 }
 function append(m){
  if(!m||hidden(m)||deleted.has(m.id)||items.some(s=>s.id===m.id))return
  const last=items.at(-1)
  items.push(m)
  if(m.from===me.id)following=true
  if(last&&last.id>m.id){
   items.sort((a,b)=>a.id.localeCompare(b.id))
   draw()
  }else if(items.length>150&&following){
   items=items.slice(-100);first=items[0].id;more=true;draw()
  }else list.insertAdjacentHTML('beforeend',post(m,last))
  if(following)bottom()
  else latest.hidden=false
 }
 function updateDraft(){
  draft.style.height='auto'
  draft.style.height=Math.min(142,draft.scrollHeight)+'px'
  send.disabled=sending||!draft.value.trim()
 }
 function remove(id){
  // An older POST or member lookup can finish after its deletion event.
  deleted.add(id)
  if(deleted.size>512)deleted.delete(deleted.values().next().value)
  if(items.some(m=>m.id===id)){items=items.filter(m=>m.id!==id);draw()}
 }
 async function sync(older=false){
  if(gone||panel.hidden||older&&loading)return
  const seq=++serial
  const boundary=older?first:''
  loading=true
  if(!ready)intro.textContent='Opening encrypted posts…'
  try{
   const {messages}=await api('lobby'+(boundary?'?before='+boundary:''))
   if(gone||seq!==serial)return
   if(messages.some(m=>!user(m.from)))await refresh()
   if(gone||seq!==serial)return
   const priorHeight=log.scrollHeight,priorScroll=log.scrollTop
   // Retain the server cursor even when every post in this page is hidden.
   first=messages.at(0)?.id||''
   const page=messages.filter(m=>!deleted.has(m.id)&&!hidden(m)).map(m=>openLobby(m,user,keys)).filter(Boolean)
   const kept=older?items:items.filter(m=>m.id>(messages.at(-1)?.id||''))
   items=Array.from(new Map([...page,...kept].map(m=>[m.id,m])).values())
   more=messages.length===50
   ready=true;following=!older
   draw()
   if(older)log.scrollTop=priorScroll+log.scrollHeight-priorHeight
  }catch(e){
   if(gone||seq!==serial)return
   intro.innerHTML='<button class="link">Try loading posts again</button>'
   intro.querySelector('button').onclick=()=>sync(older)
   notice(e.message)
  }finally{if(seq===serial)loading=false}
 }
 log.onscroll=()=>{following=log.scrollHeight-log.scrollTop-log.clientHeight<55;atEnd()}
 const observer=new ResizeObserver(()=>{if(following&&visible())bottom()})
 observer.observe(log)
 latest.onclick=bottom
 document.addEventListener('visibilitychange',atEnd)
 form.onsubmit=async e=>{
  e.preventDefault()
  const text=draft.value.trim()
  if(sending||!text||gone)return
  sending=true;draft.readOnly=true;updateDraft()
  try{
   const payload=sealLobby(text,members(),keys)
   const result=await api('lobby',payload)
   if(gone)return
   draft.value=''
   if(!panel.hidden)append(openLobby(result,user,keys))
  }catch(err){
   if(gone)return
   if(err.status===409)await refresh()
   notice(err.message)
  }finally{
   sending=false
   if(!gone){draft.readOnly=false;updateDraft();if(visible())draft.focus()}
  }
 }
 draft.oninput=updateDraft
 draft.onkeydown=e=>{
  if(e.key==='Enter'&&!e.shiftKey&&!e.isComposing&&!matchMedia('(max-width:740px)').matches){e.preventDefault();form.requestSubmit()}
 }
 list.onclick=e=>{
  const id=e.target.closest('article')?.dataset.post
  const m=items.find(x=>x.id===id)
  if(!m)return
  if(e.target.closest('[data-author]'))return profile(m.from)
  if(e.target.closest('[data-lobby-copy]')&&!m.failed)return copyText(m.text)
  if(e.target.closest('[data-lobby-delete]')&&m.from===me.id){
   dialog('Delete this lobby post?','<p>This removes it for everyone. People may have saved copies.</p><button class="primary danger" id="remove-post">Delete for everyone</button>')
   const button=$('#remove-post')
   button.onclick=async()=>{
    button.disabled=true
    try{await api('lobby/'+id,undefined,'DELETE');if(button.isConnected)modal.close();remove(id)}
    catch(err){button.disabled=false;notice(err.message)}
   }
  }
 }
 return {
  show(){if(gone)return;panel.hidden=false;if(!loading&&!ready)sync();else if(following)bottom();atEnd()},
  hide(){panel.hidden=true;serial++;loading=ready=false;items=[];list.replaceChildren();intro.replaceChildren();latest.hidden=true;following=true},
  reconnect(){if(!panel.hidden){items=[];list.replaceChildren();ready=false;sync()}},
  policyChanged(){
   for(const [id,n] of unreadByAuthor){
    if(!user(id)?.blocked)continue
    unreadByAuthor.delete(id)
    unread-=n
   }
   notify(unread)
   if(!unread)latest.hidden=true
   if(!panel.hidden){items=[];list.replaceChildren();ready=false;sync()}
  },
  event(e){
   if(gone)return
   if(e.type==='lobby-deleted')return remove(e.id)
   const entry=e.post
   if(!entry||deleted.has(entry.id)||hidden(entry))return
   if(entry.from!==me.id&&(!visible()||document.hidden||!following)){
    unreadByAuthor.set(entry.from,(unreadByAuthor.get(entry.from)||0)+1)
    unread++;notify(unread)
   }
   if(panel.hidden)return
   if(!user(entry.from)){refresh().then(()=>{if(!gone&&user(entry.from)&&!panel.hidden)append(openLobby(entry,user,keys))});return}
   append(openLobby(entry,user,keys))
  },
  destroy(){gone=true;serial++;items=[];deleted.clear();unreadByAuthor.clear();observer.disconnect();document.removeEventListener('visibilitychange',atEnd);draft.value='';panel.remove()}
 }
}
