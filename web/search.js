import {$,api,esc,icon,ib,fmtTime,dateLabel,modal,notice} from './ui.js'

// A block indexes 32 messages. Each bit records a message containing a
// character pair. Hash collisions only admit extra candidates, and includes()
// always verifies the complete literal phrase. No file descriptors are kept.
const fold=s=>s.normalize('NFC').toLowerCase().replaceAll('ς','σ').replaceAll('ß','ss')
const pair=(s,i)=>(s.charCodeAt(i-1)*131+s.charCodeAt(i))&1023
class LocalIndex{
 constructor(){
  this.blocks=[]
  this.byId=new Map()
  this.deleted=new Set()
 }
 add(m,before='',sender=''){
  if(m.failed||this.deleted.has(m.id)||this.byId.has(m.id))return
  let block=this.blocks.at(-1)
  if(!block||block.rows.length===32){
   block={rows:[],bits:new Uint32Array(1024)}
   this.blocks.push(block)
  }
  const text=m.text.normalize('NFC'),file=(m.file?.name||'').normalize('NFC')
  const row={id:m.id,from:m.from,at:m.at,text,file,body:fold(text),filename:fold(file),sender:fold(sender),before}
  const slot=block.rows.length,flag=1<<slot
  for(const s of [row.body,row.filename,row.sender]){
   for(let i=1;i<s.length;i++)block.bits[pair(s,i)]|=flag
  }
  block.rows.push(row)
  this.byId.set(m.id,{block,slot})
  return row
 }
 remove(id){
  // A history request sent before the delete may still be in flight.
  this.deleted.add(id)
  const entry=this.byId.get(id)
  if(!entry)return
  const {block,slot}=entry
  block.rows[slot]=null
  for(let i=0;i<block.bits.length;i++)block.bits[i]&=~(1<<slot)
  this.byId.delete(id)
 }
 matches(q,from,files,oldest){
  const out=[]
  const parts=new Set()
  for(let i=1;i<q.length;i++)parts.add(pair(q,i))
  for(const {bits,rows} of this.blocks){
   let mask=-1
   for(const n of parts)if(!(mask&=bits[n]))break
   while(mask){
    const m=rows[31-Math.clz32(mask&-mask)]
    mask&=mask-1
    if(!m||from&&m.from!==from||files&&!m.file)continue
    if(m.body.includes(q)||m.filename.includes(q)||m.sender.includes(q))out.push(m)
   }
  }
  // IDs begin with the conversation sequence, including simultaneous sends.
  return out.sort((a,b)=>(a.id<b.id?-1:1)*(oldest?1:-1))
 }
}

// Map the folded match back to the displayed spelling. Uppercase dotted I
// and sharp S can expand to two characters, and emoji use surrogate pairs.
function preview(text,folded,q){
 const start=q?folded.indexOf(q):-1
 if(start<0){
  const chars=Array.from(text)
  return esc(chars.slice(0,104).join(''))+(chars.length>104?'…':'')
 }
 let a=start,b=start+q.length
 if(text.length!==folded.length){
  let raw=0,normalized=0
  for(const ch of text){
   const n=normalized+fold(ch).length
   if(normalized<=start&&n>start)a=raw
   raw+=ch.length
   if(n>=start+q.length){b=raw;break}
   normalized=n
  }
 }
 const left=Array.from(text.slice(0,a)),right=Array.from(text.slice(b))
 return (left.length>32?'…':'')+esc(left.slice(-32).join(''))+
  '<mark>'+esc(text.slice(a,b))+'</mark>'+esc(right.slice(0,68).join(''))+(right.length>68?'…':'')
}

const compact=matchMedia('(max-width: 1030px)')
const batchSize=36
export function messageSearch({user,me,keys,reveal}){
 const toggle=$('#find-message'),thread=$('#thread')
 let current
 toggle.setAttribute('aria-expanded','false')
 toggle.setAttribute('aria-keyshortcuts','Control+f Meta+f')
 toggle.onclick=()=>current?close(true):open()
 document.addEventListener('keydown',shortcut)
 function shortcut(e){
  if(modal.open||e.isComposing||e.altKey||e.shiftKey)return
  if(current&&e.key==='Escape'){
   e.preventDefault();close(true);return
  }
  if((e.ctrlKey||e.metaKey)&&e.key.toLowerCase()==='f'&&user()&&
     !toggle.disabled&&!$('#home').classList.contains('list-mode')){
   e.preventDefault()
   if(current){current.input.focus();current.input.select()}
   else open()
  }
 }
 function close(focus=false){
  if(!current)return
  const state=current
  current=undefined
  state.controller.abort()
  clearTimeout(state.timer)
  state.input.value=''
  state.panel.replaceChildren()
  state.panel.remove()
  thread.classList.remove('searching')
  toggle.setAttribute('aria-expanded','false')
  if(focus)toggle.focus({preventScroll:true})
 }
 function open(){
  const contact=user()
  if(current||!contact||contact.changed)return
  if(!$('#connection').hidden)return notice('Reconnect to search this conversation.')
  const panel=document.createElement('aside')
  panel.id='message-search'
  panel.setAttribute('aria-label','Search this conversation')
  const sender=id=>user(id)?.name?.normalize('NFC')||'Former member'
  const senderFilter=contact.group?
   `<select id="search-sender" aria-label="Sent by"><option value="">Everyone</option>
    ${contact.members.filter(id=>!user(id)?.blocked).map(id=>`<option value="${esc(id)}">${esc(id===me.id?'You':sender(id))}</option>`).join('')}
   </select>`:
   `<button data-sender="all" aria-pressed="true">All</button>
    <button data-sender="me" aria-pressed="false">You</button>
    <button data-sender="peer" aria-pressed="false"><bdi>${esc(contact.name)}</bdi></button>`
  panel.innerHTML=`
   <header><h2>Search messages</h2>${ib('close-search','x','Close search')}</header>
   <label class="search">${icon('search',18)}
    <input id="message-query" type="search" placeholder="${contact.group?'Text, sender or filename':'Text or filename'}" aria-label="Search messages and files"
      autocomplete="off" autocorrect="off" autocapitalize="off" spellcheck="false" enterkeyhint="search"
      aria-controls="message-results" aria-autocomplete="list" role="combobox" aria-expanded="true">
   </label>
   <div class="search-filters" aria-label="Filter results">
    ${senderFilter}
    <button id="only-files" aria-pressed="false">${icon('file',14)} Files</button>
   </div>
   <div class="search-summary">
    <span id="search-status" role="status"></span>
    <button id="search-order" title="Show oldest first">Newest ${icon('arrow-down',14)}</button>
   </div>
   <div id="search-list">
    <div id="message-results" role="listbox" aria-label="Matching messages"></div>
    <button class="link" id="more-results" hidden>Show more results</button>
    <div id="search-empty" hidden>${icon('search',26)}<b>No matches</b><span>Try another phrase or filter.</span></div>
   </div>
   <div class="search-footer">
    ${icon('lock-keyhole',14)}<span id="search-progress">Searching on this device…</span>
    <button class="link" id="retry-search" hidden>Retry</button>
   </div>`
  thread.append(panel)
  thread.classList.add('searching')
  toggle.setAttribute('aria-expanded','true')
  const input=$('#message-query'),list=$('#search-list'),results=$('#message-results')
  const status=$('#search-status'),progress=$('#search-progress'),retry=$('#retry-search')
  const more=$('#more-results'),order=$('#search-order'),files=$('#only-files')
  const index=new LocalIndex(),controller=new AbortController()
  const state=current={panel,input,controller}
  const following=[]
  let filter='',onlyFiles=false,oldest=false,hits=[],selected=-1,limit=batchSize
  let loading=true,failed=false,cursor='',jump=0,skipped=0,latest
  const alive=()=>current===state&&!controller.signal.aborted&&user()?.id===contact.id
  const page=before=>api('messages?peer='+contact.id+(before?'&before='+before:''),undefined,'GET',controller.signal)

  function row(m,i,q){
   const own=m.from===me.id
   const name=q&&m.sender.includes(q)?preview(sender(m.from),m.sender,q):esc(own?'You':sender(m.from))
   const snippet=m.text&&(!m.file||m.body.includes(q)||m.sender.includes(q))?preview(m.text,m.body,q):''
   return `<button type="button" class="search-hit" id="match-${i}" data-position="${i}" role="option"
    aria-selected="${selected===i}" tabindex="-1">
    <span class="search-line"><bdi class="${own?'mine':''}">${name}</bdi>
     <time>${esc(dateLabel(m.at))} · ${esc(fmtTime(m.at))}</time></span>
    ${snippet?'<span dir="auto" class="search-copy">'+snippet+'</span>':''}
    ${m.file?'<span class="search-file">'+icon('file',14)+'<bdi>'+preview(m.file,m.filename,q)+'</bdi></span>':''}
   </button>`
  }
  function render(reset=false){
   clearTimeout(state.timer);state.timer=0
   if(!alive())return
   const q=fold(input.value),old=hits[selected]?.id
   if(reset){limit=batchSize;list.scrollTop=0}
   hits=index.matches(q,filter,onlyFiles,oldest)
   selected=reset?-1:hits.findIndex(m=>m.id===old)
   if(selected!==-1)limit=Math.max(limit,selected+1)
   status.textContent=hits.length.toLocaleString()+(hits.length===1?' result':' results')
   progress.textContent=failed?'Couldn’t load older messages.':
    loading?'Searching on this device… '+index.byId.size.toLocaleString():
    skipped?skipped+' unverifiable messages skipped':
    index.byId.size.toLocaleString()+(index.byId.size===1?' message':' messages')+' indexed in this tab'
   panel.classList.toggle('indexing',loading)
   retry.hidden=!failed
   more.hidden=hits.length<=limit
   $('#search-empty').hidden=!!hits.length||loading||failed
   const scroll=list.scrollTop
   results.innerHTML=hits.slice(0,limit).map((m,i)=>row(m,i,q)).join('')
   list.scrollTop=scroll
   if(selected<0)input.removeAttribute('aria-activedescendant')
   else input.setAttribute('aria-activedescendant','match-'+selected)
  }
  function refresh(){
   if(alive()&&!state.timer)state.timer=setTimeout(()=>render(),85)
  }
  function reset(){
   ++jump
   render(true)
  }
  function choose(i){
   if(!hits.length)return
   const next=Math.max(0,Math.min(i,hits.length-1))
   if(next>=limit){limit+=batchSize;render()}
   results.children[selected]?.setAttribute('aria-selected','false')
   selected=next
   const hit=results.children[selected]
   hit.setAttribute('aria-selected','true')
   hit.scrollIntoView({block:'nearest'})
   input.setAttribute('aria-activedescendant',hit.id)
  }
  async function visit(i){
   const m=hits[i]
   if(!m||!alive()||index.deleted.has(m.id))return
   const step=++jump
   choose(i)
   try{
    if(!reveal(m.id)){
     const before=m.before===latest?.id?'':m.before
     const data=await page(before)
     if(!alive()||jump!==step||index.deleted.has(m.id))return
     const pageRows=data.messages.filter(x=>!index.deleted.has(x.id)&&!user(x.from)?.blocked).map(x=>keys.message(user(),x))
     if(!pageRows.some(x=>x.id===m.id&&!x.failed)){
      index.remove(m.id);render();notice('That message is no longer available.');return
     }
     reveal(m.id,pageRows,!!before)
    }
    if(compact.matches){close();$('#history').focus({preventScroll:true})}
   }catch(e){if(alive()&&jump===step)notice('Couldn’t open that message. Try again.')}
  }
  async function scan(){
   loading=true;failed=false;render()
   try{
    do{
     const {messages}=await page(cursor)
     if(!alive())return
     let start=performance.now()
     for(let i=messages.length-1;i>=0;i--){
      if(user(messages[i].from)?.blocked)continue
      const m=keys.message(user(),messages[i])
      if(m.failed)skipped++
      // Keep 19 newer messages in view, even at a page boundary. Retain
      // only their IDs so this window never holds file keys or captions.
      const before=following[0]||cursor
      following.push(m.id)
      if(following.length>20)following.shift()
      const item=index.add(m,before,contact.group?sender(m.from):'')
      if(item&&!before)latest=item
      if(performance.now()-start>10){
       await new Promise(resolve=>setTimeout(resolve,0))
       if(!alive())return
       start=performance.now()
      }
     }
     if(messages.length<50)break
     if(messages[0].id===cursor)throw Error('History did not advance.')
     cursor=messages[0].id
     refresh()
    }while(alive())
   }catch(e){if(alive())failed=true}
   finally{loading=false;render()}
  }
  state.add=m=>{
   const item=index.add(m,'',contact.group?sender(m.from):'')
   if(item){
    if(latest&&latest.id<m.id)latest.before=m.id
    latest=item
    refresh()
   }
  }
  state.remove=id=>{if(latest?.id===id)latest=null;index.remove(id);render()}
  input.oninput=reset
  input.onkeydown=e=>{
   if(e.isComposing)return
   if(e.key==='Enter'){e.preventDefault();visit(Math.max(selected,0))}
   if(e.key==='ArrowDown'||e.key==='ArrowUp'){
    e.preventDefault()
    choose(selected+(e.key==='ArrowDown'?1:-1))
   }
  }
  results.onclick=e=>{
   const hit=e.target.closest('[data-position]')
   if(hit)visit(Number(hit.dataset.position))
  }
  const senders=panel.querySelectorAll('[data-sender]')
  const from=panel.querySelector('#search-sender')
  if(from)from.onchange=()=>{
   filter=from.value
   from.classList.toggle('filtered',!!filter)
   reset()
  }
  for(const btn of senders)btn.onclick=()=>{
   filter=btn.dataset.sender==='all'?'':btn.dataset.sender==='me'?me.id:contact.id
   for(const item of senders)item.setAttribute('aria-pressed',String(btn===item))
   reset()
  }
  files.onclick=()=>{onlyFiles=!onlyFiles;files.setAttribute('aria-pressed',String(onlyFiles));reset()}
  order.onclick=()=>{
   oldest=!oldest
   order.title=oldest?'Show newest first':'Show oldest first'
   order.innerHTML=(oldest?'Oldest ':'Newest ')+icon('arrow-down',14)
   order.classList.toggle('oldest',oldest)
   reset()
  }
  more.onclick=()=>{limit+=batchSize;render()}
  retry.onclick=scan
  $('#close-search').onclick=()=>close(true)
  input.focus()
  scan()
 }
 return {
  get active(){return !!current},
  add:m=>current?.add(m),
  remove:id=>current?.remove(id),
  close,
  destroy(){close();toggle.onclick=null;document.removeEventListener('keydown',shortcut)}
 }
}
