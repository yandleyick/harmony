import {$,icon,dialog,modal,notice} from './ui.js'

// The browser decides whether native installation is available. The manifest
// always launches at /, never at a private invite or a chat-specific URL.
let ready,installed=false
const standalone=()=>installed||matchMedia('(display-mode: standalone)').matches||navigator.standalone===true
window.addEventListener('beforeinstallprompt',e=>{
 e.preventDefault()
 ready=e
 const b=$('#install-confirm')
 if(b)b.hidden=false
})
window.addEventListener('appinstalled',()=>{
 installed=true;ready=null
 if($('#install-instructions')&&modal.open)modal.close()
 for(const b of document.querySelectorAll('#install-app,#install-entry'))b.hidden=true
 notice('Harmony installed.')
})
function explain(){
 const android=/Android/i.test(navigator.userAgent)
 const ios=/iPad|iPhone|iPod/.test(navigator.userAgent)||(navigator.platform==='MacIntel'&&navigator.maxTouchPoints>1)
 const tips=ios?'In Safari, choose Share, then Add to Home Screen.':android?
  'Open Harmony in Chrome and choose Install app or Add to Home screen from the menu.':
  'In Chrome, open the menu, choose Cast, save, and share, then Install page as app. In Edge, use the install icon in the address bar or the Apps menu.'
 dialog('Install Harmony',`<div id="install-instructions"><div class="install-brand"><img src="/mark.svg" width="46" height="46" alt=""><div><b>Harmony</b><small>Private messages and calls</small></div></div>
  <p>Harmony opens in its own window using your browser. Sign in with your existing account. An internet connection is required.</p>
  <p>${tips}</p>
  <p class="fine">If you opened Harmony through the Windows launcher, <a id="open-web" href="/" target="_blank" rel="noopener">open it in a browser tab</a> to install it. If it’s already installed, launch it from your apps.</p>
  <button class="primary" id="install-confirm" ${ready?'':'hidden'}>${icon('download',18)} Install app</button></div>`)
 $('#install-confirm').onclick=ask
}
async function ask(){
 if(!ready)return explain()
 const prompt=ready;ready=null
 try{
  await prompt.prompt()
  const {outcome}=await prompt.userChoice
  if(outcome==='accepted'&&modal.open&&($('#install-instructions')||$('#install-app')))modal.close()
  if(outcome!=='accepted'&&$('#install-confirm'))$('#install-confirm').hidden=true
 }catch{explain()}
}
export function installOption(){
 return standalone()?'':`<button class="choice" id="install-app">${icon('monitor')} Install Harmony</button>`
}
export function wireInstall(){
 const b=$('#install-app')
 if(b)b.onclick=ask
}
const entry=$('#install-entry')
if(entry){
 entry.hidden=standalone()
 entry.onclick=ask
}
