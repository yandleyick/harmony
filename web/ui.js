import {icons} from './icons.js'
export const $ = s => document.querySelector(s)
export const esc = s => String(s ?? '').replace(/[&<>"']/g, t => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[t]))
export const icon = (name,n=20) => `<svg aria-hidden="true" width="${n}" height="${n}" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" viewBox="0 0 24 24">${icons[name]||''}</svg>`
export const ib = (id, glyph, title, cls='') => `<button type="button" class="ib ${cls}" id="${id}" title="${esc(title)}" aria-label="${esc(title)}">${icon(glyph)}</button>`
let avatarImage=()=>''
export function setAvatarImage(fn){avatarImage=fn}
export function avatar(u,n=40,show=true) {
 const colors=[['#bba6ff','#33225b'],['#f7a9a2','#632c3d'],['#90d7c4','#164d46'],['#e0a9da','#562451'],['#9bbffd','#1c3866'],['#f0c696','#654022']]
 let hash=7
 for (const c of u.name) hash=(hash*33+c.codePointAt(0))>>>0
 const [bg,fg]=colors[hash%colors.length]
 const letters=u.name.split(/\s+/).slice(0,2).map(s=>[...s][0]).join('').toUpperCase()
 return `<span aria-hidden="true" data-person="${esc(u.id)}" class="avatar" style="--n:${n}px;--bg:${bg};--fg:${fg}">${esc(letters)}${avatarImage(u.id)}${show?`<i class="${u.online?'online':''}"></i>`:''}</span>`
}
const clockFormat=new Intl.DateTimeFormat([], {hour:'numeric',minute:'2-digit'})
const dateFormat=new Intl.DateTimeFormat([], {month:'short',day:'numeric',year:'numeric'})
export const fmtTime = at => clockFormat.format(new Date(at))
export const dayKey = at => new Date(at).toDateString()
export function dateLabel(at) {
 const d=new Date()
 if(dayKey(d)===dayKey(at))return 'Today'
 d.setDate(d.getDate()-1)
 if(dayKey(d)===dayKey(at))return 'Yesterday'
 return dateFormat.format(new Date(at))
}
export function bytes(n) {
 if(n<1024)return n+' B'
 let i=0
 while (n>=1024&&i<4){n/=1024;i++}
 return Number(n.toFixed(n>=100?0:1))+' '+['B','KiB','MiB','GiB','TiB'][i]
}
export function fileIcon(f){
 return ({image:'file-image',video:'file-video',audio:'file-audio',text:'file-text'})[f.type?.split('/')[0]]||(/\.(zip|rar|gz|7z|tar)$/i.test(f.name)?'file-archive':'file')
}
export const modal = $('#modal')
let onDialogEnd,incomingLabel=''
// Preserve unsaved forms and in-progress profile transfers when a call rings.
export function incomingCall(label=''){
 incomingLabel=label
 modal.querySelector('#dialog-call')?.remove()
 if(!modal.open||!label)return
 const note=document.createElement('div')
 note.id='dialog-call'
 note.setAttribute('role','status')
 note.innerHTML=icon('phone',16)+'<span>'+esc(label)+' · Close this panel to answer</span>'+ib('dismiss-call','phone-off','Decline call','danger')
 note.querySelector('button').onclick=()=>$('#decline')?.click()
 modal.querySelector('header')?.after(note)
}
export function cleanupDialog(fn){onDialogEnd=fn}
export function releaseDialog(reason){
 const fn=onDialogEnd
 onDialogEnd=undefined
 fn?.(reason)
}
export function dialog(title, content, cls=''){
 releaseDialog()
 if(modal.open)modal.close()
 modal.className=cls
 modal.innerHTML=`<header><h2 id="dialog-title">${esc(title)}</h2>${ib('close','x','Close')}</header>${content}`
 $('#close').onclick=()=>modal.close()
 modal.showModal()
 incomingCall(incomingLabel)
}
modal.addEventListener('click',e=>{
 if(e.target!==modal)return
 const r=modal.getBoundingClientRect()
 if(e.clientX<r.left||e.clientX>r.right||e.clientY<r.top||e.clientY>r.bottom)modal.close()
})
modal.addEventListener('close',()=>{if(!modal.open){releaseDialog();modal.replaceChildren()}})
let until
export function notice(s){
 $('#toast').textContent=s
 $('#toast').hidden=false
 clearTimeout(until)
 until=setTimeout(()=>{$('#toast').hidden=true},4800)
}
export async function copyText(s){
 try{await navigator.clipboard.writeText(s); notice('Copied to clipboard')}
 catch{notice('Select the text and press Ctrl+C to copy.')}
}
export async function api(path,data,method=data===undefined?'GET':'POST',signal){
 const headers=data===undefined?{}:{'Content-Type':'application/json'}
 if(path==='me')headers['X-Harmony-Directory']='2'
 const res=await fetch('/api/'+path,{method,signal,cache:'no-store',headers,body:JSON.stringify(data)})
 const obj=await res.json().catch(()=>({}))
 if(!res.ok){
   const err=new Error(obj.error||'Server returned '+res.status+'. Please try again.')
   err.status=res.status
   if(res.status===401&&!['login','register','me'].includes(path))window.dispatchEvent(new Event('expired'))
   throw err
 }
 return obj
}
export function linkify(text){
 return text.split(/(https?:\/\/[^\s<>"']+)/gi).map((s,i)=>i%2?`<a target="_blank" rel="noopener noreferrer" href="${esc(s)}">${esc(s)}</a>`:esc(s)).join('')
}
export function tone(kind){
 if(localStorage.getItem('quiet')==='1')return
 try{
   const ctx=new AudioContext(), oscillator=ctx.createOscillator(), volume=ctx.createGain()
   oscillator.connect(volume);volume.connect(ctx.destination)
   const t=ctx.currentTime
   oscillator.frequency.setValueAtTime(kind==='ring'?440:587,t)
   oscillator.frequency.setValueAtTime(kind==='ring'?659:784,t+.125)
   volume.gain.value=.0001
   volume.gain.exponentialRampToValueAtTime(.04,t+.012)
   volume.gain.exponentialRampToValueAtTime(.0001,t+.4)
   oscillator.start();oscillator.stop(t+.45)
   oscillator.onended=()=>ctx.close()
 }catch{}
}
