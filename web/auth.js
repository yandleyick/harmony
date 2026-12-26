import { $,api,esc,icon,ib,notice } from './ui.js'
import './install.js'

const welcome=$('#welcome')
$('#install-entry [data-icon]').innerHTML=icon('download')
function stylesheet(name){
 return new Promise((resolve,reject)=>{
  const sheet=document.createElement('link')
  sheet.rel='stylesheet'
  sheet.href=new URL('./'+name+'.css',import.meta.url)
  sheet.onload=resolve
  sheet.onerror=()=>{sheet.remove();reject(Error('Could not load Harmony. Refresh and try again.'))}
  document.head.append(sheet)
 })
}
// Load the workspace only when it is needed. Keep the sign-in form usable if
// a connection fails partway through loading the heavier modules.
let workspace
function loadWorkspace(){
 return workspace??=Promise.all([import('./app.js'),import('./privacy.js'),import('./playback.js'),
    ...['profiles','search','groups','group-calls','community'].map(stylesheet)])
}
let invite=new URLSearchParams(location.hash.slice(1)).get('invite')||''
if(invite||location.hash==='#join')history.replaceState(null,'','/')
// Pasting a link in an existing sign-in tab can change only the URL fragment.
// Process it like a fresh navigation without interrupting an unlocked session.
window.addEventListener('hashchange',()=>{
 if(!$('#gate').hidden&&/^#(?:join|invite=[a-f0-9]{64})$/i.test(location.hash))location.reload()
})
async function gate(){
 let cfg,owner=false,enrollment
 if(!crypto.subtle||!window.isSecureContext){
  welcome.innerHTML='<h1>Use a secure connection</h1><p>Open Harmony using its HTTPS address or the local launcher.</p>';return
 }
 try{
  if(!invite){
   try{cfg=await api('me')}catch(e){if(e.status!==401)throw e}
  }
  if(!cfg){
   const setup=await api('setup')
   enrollment=setup.enrollment
   owner=setup.needed&&(!enrollment||!!invite)
  }
 }catch(e){
  if(e.status!==401){
   welcome.innerHTML=`<h1>Can’t reach Harmony</h1><p>Check your connection and try again.</p><button class="primary" id="again">Reconnect</button>`
   $('#again').onclick=()=>gate()
   return
  }
 }
 // Public membership is explicit and uses a different registration request.
 // The bootstrap link is the only way to claim the separate owner account.
 const available=()=>!!enrollment&&!enrollment.paused&&enrollment.remaining>0
 function render(mode){
  const community=mode==='community',join=community||mode==='join'
  const locked=mode==='unlock',paste=mode==='paste',first=paste&&owner
  const publicEntry=enrollment&&!invite&&!locked
  const closed=publicEntry&&!available()
  const title=first?'Start your server':locked?'Unlock Harmony':paste?'Use an invite':
   community?'Join Harmony':join?owner?'Set up Harmony':'Create your account':'Welcome back'
  const desc=first?'Paste the private setup link from <b>owner-link.txt</b> in your server’s data folder. Keep it private until you finish.':
   locked?`Enter your password to unlock ${esc(cfg.me.name)}’s messages.`:
   paste?'Paste the private link you received.':
   community?'Join the shared lobby and five voice channels. Everyone on this server can see your name and profile.':
   join?owner?'Create the owner account for this server.':'You’re invited to a private Harmony server.':
   closed?'Existing members can still sign in.':'Sign in to your private conversations.'
  const submit=locked?'Unlock':paste?'Continue':join?'Create account':'Sign in'
  const status=publicEntry?(enrollment.paused?'Signups paused':!enrollment.remaining?'Server full':
   `${enrollment.remaining} of ${enrollment.limit} ${enrollment.limit===1?'spot':'spots'} open`):''
  const switcher=owner?`Server <b dir="ltr" style="overflow-wrap:anywhere">${esc(location.host)}</b>`:
   locked?'<button class="link" id="other">Sign out of this device</button>':
   paste||join?'Already a member? <button class="link" id="login">Sign in</button>':
   closed?'<button class="link" id="check-places">Check availability</button>':
   `New to Harmony? <button class="link" id="join">${publicEntry?'Create an account':'Use an invite'}</button>`
  welcome.innerHTML=`${publicEntry?`<div class="community-entry"><span id="places" class="${closed?'closed':''}">${esc(status)}</span><span dir="ltr">${esc(location.host)}</span></div>`:''}
   <h1>${title}</h1><p class="desc">${desc}</p>
   <form id="signin">
    ${paste?`<label>${first?'Owner setup link':'Invite link'}<input id="link" type="password" autocomplete="off" spellcheck="false" required placeholder="Paste link or code"></label>`:
    `${locked?'':`<label>Display name<input id="name" required placeholder="${join?'Choose a name':'Your name'}" autocomplete="username" spellcheck="false" autocapitalize="off"></label>`}
    <label>Password<span class="password"><input id="password" type="password" autocomplete="${join?'new-password':'current-password'}" required placeholder="${join?'At least 12 characters':'Your password'}">${ib('eye','eye','Show password')}</span></label>
    ${join?'<p class="hint">Save this password. It protects your encryption key and can’t be reset.</p>':''}`}
    <p class="error" role="alert" hidden></p>
    <button class="primary" type="submit">${submit} ${icon('arrow-right',18)}</button>
   </form>
   <div class="secondary">${switcher}</div>
   <div class="secure">${icon('lock-keyhole',14)}End-to-end encrypted</div>`
  if($('#eye'))$('#eye').onclick=()=>{
   const show=$('#password').type==='password'
   $('#password').type=show?'text':'password'
   $('#eye').innerHTML=icon(show?'eye-off':'eye')
   $('#eye').ariaLabel=$('#eye').title=show?'Hide password':'Show password'
  }
  if($('#join'))$('#join').onclick=()=>render(invite?'join':publicEntry?'community':'paste')
  if($('#check-places'))$('#check-places').onclick=()=>gate()
  if($('#login'))$('#login').onclick=()=>render('login')
  if($('#other'))$('#other').onclick=async()=>{try{await api('logout',{})}catch(e){if(e.status!==401)return notice(e.message)} location.reload()}
  const form=$('#signin')
  form.onsubmit=async e=>{
   e.preventDefault()
   const err=$('.error'),button=form.querySelector('button.primary')
   if(button.disabled)return
   err.hidden=true
   if(paste){
    let val=$('#link').value.trim()
    if(val.includes('#invite=')){
     let url
     try{url=new URL(val)}catch{}
     if(!url||url.origin!==location.origin||url.username||url.password||url.pathname!=='/'||url.search){
      err.hidden=false;err.textContent='This link doesn’t match this server. Check the address with the person who sent it.'
      return
     }
     val=url.hash.slice('#invite='.length)
    }
    if(!/^[\da-f]{64}$/i.test(val)){err.hidden=false;err.textContent='Please check the invite link.';return}
    invite=val;return render('join')
   }
   const pass=$('#password').value,name=locked?cfg.me.name:$('#name').value.trim()
   button.disabled=true;button.textContent=locked?'Unlocking…':join?'Creating keys…':'Signing in…'
   try{
    const [{start},{credentials,unlock},{setupPlayback}]=await loadWorkspace()
    if(!form.isConnected)return
    if(!locked){
     const setup=await api('setup')
     if(community){
      enrollment=setup.enrollment
      if(!available())return render('login')
     }
     const body=await credentials(name,pass,join?invite:'',setup.authSalt,community)
     if(!form.isConnected)return
     await api(join?'register':'login',body)
    }
     // A locked tab may have held its original snapshot across a server restart.
     const current=await api('me')
     if(locked&&current.me.id!==cfg.me.id)return location.replace('/')
     cfg=current
    const keys=await unlock(cfg,pass)
    try{await setupPlayback(notice)}catch(e){notice(e.message)}
    invite=''
    await start(cfg,keys,{openLobby:community})
    welcome.replaceChildren()
   }catch(error){
    if(community&&(error.status===409||error.status===403)){
     // A different signup may have won the last place during key creation.
     try{
      enrollment=(await api('setup')).enrollment
      if(form.isConnected&&!available())return render('login')
     }catch{}
    }
    err.textContent=error.message;err.hidden=false
    button.disabled=false;button.textContent=submit
   }
  }
 }
 render(invite?'join':cfg?'unlock':owner?'paste':available()?'community':'login')
}
gate()
