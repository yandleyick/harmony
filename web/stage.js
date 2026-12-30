import { $, esc, icon, ib, avatar, tone, notice, incomingCall, api } from './ui.js'
import {createCalls,callRoutes} from './calls.js'
import {noiseControl,wireNoiseControl} from './noise-controls.js'
import {refreshSpeakers} from './speaking.js'

export function mountCalls({config,user,select,send,connected,region,busy,startGroup,update,directory=()=>api('me')}){
 let state={phase:'idle'},ring,tick,mini=false,ctrlKey='',routeLabel=''
 const wrap=$('#stage')
 const engine=createCalls({
  selfId:config.me.id, relayOnly:config.relayOnly, send,
  routes:callRoutes(config,directory),
  onChange:display, onNotice:notice
 })
 function start(screen){
  const who=user()
  if(!connected())return notice('Reconnecting to Harmony. Try again in a moment.')
  if(who?.group){
   if(state.phase!=='idle')return notice('End your current call first.')
   return startGroup(who.id,screen)
  }
  if(busy?.())return notice('Leave your group call first.')
  if(!who?.online)return notice('Calls are available when both people are online.')
  engine.start(who.id,{screen,region:region()})
 }
 $('#phone').onclick=()=>start(false)
 $('#cast').onclick=()=>start(true)
 function closeView(){
  clearInterval(ring);clearInterval(tick)
  wrap.hidden=true;mini=false
  if(document.fullscreenElement===wrap)document.exitFullscreen().catch(()=>{})
  wrap.querySelectorAll('video').forEach(v=>v.srcObject=null)
  wrap.replaceChildren()
  ctrlKey=''
  routeLabel=''
  document.body.classList.remove('calling')
 }
 function setup(peerId){
  const peer=user(peerId)||{name:'Member',id:peerId}
  wrap.innerHTML=`<div id="screen" hidden>
   <video autoplay playsinline muted id="picture"></video>
   <video autoplay playsinline muted id="inset" hidden></video>
   <div class="live"><b>LIVE</b><span id="displayinfo"></span></div>
   <div class="screen-actions">
    <label id="volume" hidden>${icon('volume-2',17)}<input type="range" min="0" max="1" step=".05" aria-label="Share volume"></label>
    ${ib('full','maximize-2','Full screen')}
   </div>
  </div>
  <div class="call-row">
   <button class="call-who" aria-label="Open call conversation">
    <span class="call-faces">
     <span id="peericon" data-speaker="${esc(peerId)}" title="${esc(peer.name)}">${avatar(peer,38,false)}</span>
     <span id="selficon" data-speaker="${esc(config.me.id)}" title="You">${avatar(config.me,25,false)}</span>
    </span>
    <span><b id="who"></b><small id="duration"></small></span>
   </button>
   <div id="callbuttons"></div>
   <div id="route"><span></span><small></small></div>
  </div>`
  $('.call-who').onclick=()=>{select(state.peerId);if(mini){mini=false;display(state)}}
  $('#volume input').oninput=e=>engine.setShareVolume(+e.target.value)
  $('#full').onclick=async()=>{
   try{if(document.fullscreenElement)await document.exitFullscreen();else await wrap.requestFullscreen()}
   catch{notice('Full screen is unavailable in this browser.')}
  }
  $('#picture').ondblclick=()=>$('#full').click()
  refreshSpeakers()
  watchClock()
 }
 // The elapsed time derives from startedAt. Only an on-screen call needs
 // a rendering clock or periodic connection statistics.
 function watchClock(){
  clearInterval(tick)
  if(document.hidden||state.phase==='idle')return
  let seconds=0
  tick=setInterval(()=>{
   if(document.hidden||state.phase==='idle')return
   duration()
   if(++seconds%2===0)engine.sample()
  },1000)
 }
 function visibility(){
  watchClock()
  if(state.phase!=='idle'){
   display(state)
   if(!document.hidden)engine.sample()
  }
 }
 document.addEventListener('visibilitychange',visibility)
 function label(el,text){
  if(el.textContent!==text)el.textContent=text
 }
 function duration(){
  const el=$('#duration')
  if(!el)return
  const s=Math.floor((Date.now()-(state.startedAt||Date.now()))/1000)
  const elapsed=String(Math.floor(s/60)).padStart(2,'0')+':'+String(Math.max(0,s%60)).padStart(2,'0')
  label(el,({outgoing:state.picking?'Choosing screen…':'Calling…',incoming:'Incoming call',connecting:'Connecting…',reconnecting:'Reconnecting…',connected:elapsed+(state.remoteDeafened?' · Deafened':state.remoteMuted?' · Muted':'')})[state.phase])
 }
 function display(next){
  const prev=state
  state=next
  if(prev.peerId!==next.peerId||prev.phase==='idle'||next.phase==='idle')update?.()
  if(prev.phase==='incoming'&&next.phase!=='incoming')incomingCall()
  if(next.phase==='idle')return closeView()
  if(prev.phase!==next.phase)wrap.setAttribute('data-call-phase',next.phase)
  if(prev.phase==='idle')setup(next.peerId)
  if(prev.phase==='incoming'&&next.phase!=='incoming')clearInterval(ring)
  if(next.phase==='incoming'&&prev.phase!==next.phase){
   incomingCall('Call from '+(user(next.peerId)?.name||'a member'))
   tone('ring')
   ring=setInterval(()=>tone('ring'),2600)
   if(!user())select(next.peerId)
   $('#home').classList.remove('list-mode')
  }
  document.body.classList.add('calling')
  const p=user(next.peerId)||{name:'Member'}
  const localVideo=next.sharing?next.localScreen:null
  const picture=next.remoteScreen||localVideo, both=!!(next.remoteScreen&&localVideo)
  const audioOnly=!picture&&(next.audioOnly||next.remoteAudioOnly)
  const presenting=next.sharing||next.audioOnly
  if(!picture){
   mini=false
   if(document.fullscreenElement===wrap)document.exitFullscreen().catch(()=>{})
  }
  wrap.hidden=false
  $('#screen').hidden=(!picture&&!audioOnly)||mini
  $('#screen').classList.toggle('audio-only',!!audioOnly)
  $('#picture').hidden=!!audioOnly
  $('#full').hidden=!!audioOnly
  // Release only the compositor's copy. Audio and outgoing video continue.
  const visible=!document.hidden&&!mini
  for(const [el,stream] of [[$('#picture'),visible?picture||null:null],[$('#inset'),visible&&both?next.localScreen:null]]){
   if(el.srcObject!==stream){el.muted=true;el.srcObject=stream;if(stream)el.play().catch(()=>{})}
  }
  $('#inset').hidden=!both
  if(document.hidden)return
  const audioLabel=next.remoteAudioOnly?(next.audioOnly?'Both sharing audio':p.name+' · Audio only'):'Your audio only'
  label($('#displayinfo'),audioOnly?audioLabel:(next.remoteScreen?p.name:'Your screen')+(next.height?' · '+next.height+'p':'')+(next.fps&&innerWidth>480?' · '+Math.round(next.fps)+' fps':''))
  $('#volume').hidden=!next.remoteSharingAudio
  $('#volume input').value=next.shareVolume
  label($('#who'),p.name)
  duration()
  const route=next.relay===true?next.region+' relay':next.relay===false?'Direct':config.relayOnly?next.region:config.region
  if(route!==routeLabel){$('#route span').innerHTML=icon('signal',16)+esc(route);routeLabel=route}
  label($('#route small'),next.rtt==null?'Voice call':Math.round(next.rtt)+' ms RTT')
  const key=JSON.stringify([next.phase,next.muted,next.deafened,next.sharing,next.audioOnly,next.remoteAudioOnly,next.micPending,next.picking,!!picture,mini])
  if(ctrlKey===key)return
  ctrlKey=key
  const c=$('#callbuttons')
  if(next.phase==='incoming'){
   c.innerHTML=`<button class="answer" id="answer">${icon('phone',17)}Accept</button>${ib('decline','phone-off','Decline call','danger')}`
   $('#answer').onclick=()=>{select(next.peerId);engine.accept()}
   $('#decline').onclick=engine.reject
   return
  }
  c.innerHTML=ib('mic',next.muted?'mic-off':'mic',next.muted?'Unmute microphone':'Mute microphone',next.muted?'off':'')+
   noiseControl('call')+
   ib('deafen',next.deafened?'headphone-off':'headphones',next.deafened?'Undeafen':'Deafen',next.deafened?'off':'')+
   ib('share',presenting?'monitor-off':'monitor-up',presenting?'Stop sharing':'Share screen',presenting?'selected':'')+
   (presenting?ib('switch','refresh-cw',next.audioOnly?'Switch audio source':'Switch screen'):ib('share-audio-only','volume-2','Share audio only'))+
   (picture?ib('shrink',mini?'maximize-2':'minimize-2',mini?'Show screen':'Hide screen'):'')+
   ib('end','phone-off','End call','danger')
  $('#mic').disabled=next.micPending
  wireNoiseControl('call')
  $('#mic').onclick=engine.toggleMic
  $('#deafen').onclick=engine.toggleDeafen
  $('#share').disabled=next.picking
  $('#share').onclick=engine.toggleShare
  const audioButton=$('#share-audio-only')
  if(audioButton){
   audioButton.disabled=next.picking
   audioButton.onclick=engine.shareAudioOnly
  }
  if($('#switch'))$('#switch').onclick=engine.switchShare
  if($('#shrink'))$('#shrink').onclick=()=>{
   mini=!mini
   if(mini&&document.fullscreenElement===wrap)document.exitFullscreen().catch(()=>{})
   display(state)
  }
  $('#end').onclick=engine.hangup
 }
 return {...engine,active:()=>state.phase!=='idle',activeRegion:id=>state.phase!=='idle'&&id===state.peerId?state.region:'',
  destroy(){
   document.removeEventListener('visibilitychange',visibility)
   clearInterval(tick)
   engine.destroy()
  }
 }
}
