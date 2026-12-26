// Embedded in Harmony.exe and initialized once per trusted top-level document.
// No network traffic until the user presses the update button.
(() => {
  'use strict';
  if (window !== top || location.origin + '/' !== '__HARMONY_ORIGIN__') return;
  Object.defineProperty(navigator, 'standalone', {value: true});
  if (location.pathname !== '/' && location.pathname !== '/index.html') return;
  const installed = '__HARMONY_VERSION__';

  // Only a yes/no answer leaves this document. Keep presence flags, never
  // a second copy of a message, address book, password or invitation.
  function watchDrafts() {
    const pending = new Set();
    const active = () => document.querySelector('#people .person.active[data-id]')?.dataset.id;
    let sending = 0, uncertain = false, invite = /^#invite=[a-f0-9]{64}$/i.test(location.hash);
    function changed() {
      const id = active(), dirty = !!document.getElementById('draft')?.value;
      if (id) {
        if (dirty) pending.add(id);
        else pending.delete(id);
      } else if (dirty) {
        // A filtered contact list can hide the active conversation.
        uncertain = true;
      }
    }
    window.addEventListener('harmony-check-drafts', event => {
      if (pending.size || sending || uncertain ||
          (invite && document.querySelector('#gate:not([hidden])'))) event.preventDefault();
    });
    document.addEventListener('DOMContentLoaded', () => {
      const draft = document.getElementById('draft');
      const form = document.getElementById('compose');
      if (!draft || !form) return;
      draft.addEventListener('input',changed);
      document.addEventListener('click',event => {
        if (event.target.closest?.('#emojis button')) changed();
      });
      document.addEventListener('submit',event => {
        if (event.target.id === 'signin' && document.querySelector('#signin #link')) invite = true;
        if (event.target === form) changed();
      });
      // A DM submit clears the composer before the server acknowledges it.
      // Observe that request's completion without reading its body, headers
      // or response content. Return the original promise, even on failure.
      const send = window.fetch;
      window.fetch = function(...args) {
        const result = Reflect.apply(send,this,args);
        if (args[0] === '/api/messages' && args[1]?.method === 'POST') {
          const id = active();
          ++sending;
          const finished = ok => {
            --sending;
            if (!ok) {
              if (id) pending.add(id);
              else uncertain = true;
            }
          };
          result.then(response => finished(response.ok),() => finished(false));
        }
        return result;
      };
    },{once:true});
  }
  watchDrafts();

  const fetchFile = fetch.bind(window);
  const state = {busy: false, owner: null};
  const title = 'Check for updates';
  const names = {
    check: '<path d="M20 8V3m0 5h-5M4 16v5m0-5h5"/><path d="M4.6 9.2a8 8 0 0 1 13.1-3L20 8M4 16l2.3 1.8a8 8 0 0 0 13.1-3"/>',
    current: '<path d="m5 12 4.5 4.5L19 7"/>',
    warning: '<circle cx="12" cy="12" r="9"/><path d="M12 7v6m0 3v.1"/>',
    close: '<path d="m6 6 12 12M18 6 6 18"/>'
  };
  const icon = name => '<svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">' + names[name] + '</svg>';

  // Compare the versioned script path only. Never mount fetched HTML or run
  // code from the check. The user can choose to reload the normal page.
  async function checkInterface() {
    const current = document.querySelector('script[type="module"][src$="/auth.js"]')?.getAttribute('src');
    if (!/^\/static\/[0-9a-f]{24}\/auth\.js$/.test(current || '')) throw new Error('unknown-interface');
    const response = await fetchFile(location.origin + '/', {
      cache: 'no-store', redirect: 'error', mode: 'same-origin', credentials: 'omit',
      referrerPolicy: 'no-referrer', signal: AbortSignal.timeout(9000)
    });
    const type = (response.headers.get('content-type') || '').split(';')[0].trim().toLowerCase();
    if (response.status !== 200 || type !== 'text/html' || !response.body) throw new Error('unavailable');
    const output = new Uint8Array(32768);
    let offset = 0;
    const reader = response.body.getReader();
    try {
      while (true) {
        const {done,value} = await reader.read();
        if (done) break;
        if (offset + value.byteLength > output.length) {
          await reader.cancel();
          throw new Error('oversized');
        }
        output.set(value,offset);
        offset += value.byteLength;
      }
    } finally { reader.releaseLock(); }
    const html = new TextDecoder().decode(output.subarray(0,offset));
    const found = html.match(/<script\b[^>]*\bsrc=["'](\/static\/[0-9a-f]{24}\/auth\.js)["'][^>]*>/i);
    if (!found) throw new Error('unknown-interface');
    return current !== found[1];
  }

  // Use the existing switch so hotkeys and mouse input share a single
  // microphone path. Only a focused desktop window receives key events.
  function voiceShortcut(event) {
    if (!event.ctrlKey || !event.shiftKey || event.altKey || event.metaKey ||
        event.defaultPrevented || event.isComposing || event.key.toLowerCase() !== 'n') return;
    const modal = document.querySelector('dialog[open]');
    const control = modal ? modal.querySelector('#noise-settings') :
      document.querySelector('#stage:not([hidden]) #noise-call');
    if (!control || control.disabled || !control.getClientRects().length) return;
    event.preventDefault();
    if (!event.repeat) control.click();
  }
  function callMotion() {
    const modal = document.getElementById('modal');
    if (!modal) return;
    const key = 'harmony.windows.callMotion.v1';
    const modes = ['system','on','fade','off'];
    let mode = '__HARMONY_DEFAULT_MOTION__' === 'on' ? 'on' : 'system';
    try {
      const saved = localStorage.getItem(key);
      if (modes.includes(saved)) mode = saved;
    } catch {}
    const root = document.documentElement;
    root.dataset.huMotion = mode;
    // Settings is rebuilt when opened. Only observe its direct children,
    // never the message stream, member list or animated speaker indicators.
    function attach() {
      const mic = modal.querySelector('#noise-settings');
      if (!mic || modal.querySelector('#harmony-call-motion')) return;
      mic.setAttribute('aria-keyshortcuts','Control+Shift+N');
      const row = document.createElement('label');
      row.className = 'choice hu-motion';
      row.htmlFor = 'harmony-call-motion';
      row.innerHTML = '<svg aria-hidden="true" width="20" height="20" viewBox="0 0 24 24" fill="none" ' +
        'stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">' +
        '<path d="M3 8l4 4-4 4m6-11 7 7-7 7m8-14 5 7-5 7"/></svg>' +
        '<span>Call animations</span><select id="harmony-call-motion" aria-label="Call animations">' +
        '<option value="system">Follow Windows</option><option value="on">On</option>' +
        '<option value="fade">Subtle fades</option><option value="off">Off</option></select>';
      const pick = row.querySelector('select');
      pick.value = mode;
      pick.onchange = () => {
        if (!modes.includes(pick.value)) return;
        mode = pick.value;
        root.dataset.huMotion = mode;
        try { localStorage.setItem(key,mode); } catch {}
      };
      mic.after(row);
    }
    new MutationObserver(attach).observe(modal,{childList:true});
    attach();
  }
  function mount() {
    const gate = document.querySelector('#gate .auth-body');
    const bar = document.querySelector('#bar');
    const side = document.querySelector('#sidebar .side-top');
    if (!gate || !bar || !side || document.querySelector('#harmony-updates')) return;
    document.addEventListener('keydown',voiceShortcut);
    callMotion();
    const style = document.createElement('style');
    style.textContent = `
      .hu-trigger {
        flex:0 0 auto; display:inline-flex; align-items:center; justify-content:center; gap:8px;
        padding:0 12px; height:35px; color:#d6caff; background:#bca9ff13;
        border:1px solid #bca9ff2e; border-radius:10px; font:570 13px/1 DM,system-ui,sans-serif;
        white-space:nowrap; letter-spacing:-.12px; transition:background-color .14s,color .14s,border-color .14s;
      }
      .hu-trigger svg { color:var(--lav); width:17px; height:17px }
      .hu-trigger:hover,.hu-trigger[aria-expanded=true] { background:#bca9ff23; border-color:#bca9ff55; color:#f5f0ff }
      .hu-trigger:active { background:#bca9ff32 }
      #gate .hu-trigger { position:absolute;top:18px;right:21px;z-index:2 }
      #bar .hu-trigger { margin-left:5px }
      .side-top .hu-trigger { display:none }
      #harmony-updates {
        position:fixed; inset:auto; width:min(334px,calc(100vw - 24px)); max-height:calc(100dvh - 24px);
        margin:0; color:var(--ink); background:#22222c; border:1px solid #ffffff1c;
        box-shadow:0 14px 42px #07070b80,0 3px 8px #09090e35; border-radius:17px;
        padding:17px 18px 18px; overflow:auto; text-align:left; z-index:99;
        color-scheme:dark; font:450 14px/1.48 DM,system-ui,sans-serif;
      }
      #harmony-updates:popover-open { display:block }
      #harmony-updates .hu-line { display:flex;align-items:center;gap:10px;padding-right:21px }
      #harmony-updates .hu-mark {
        display:grid; place-items:center; flex:0 0 34px; height:34px; border-radius:11px;
        color:#cbbaff; background:#bca9ff19;
      }
      #harmony-updates [data-hu=current] { color:var(--green);background:#65deb018 }
      #harmony-updates [data-hu=warning] { color:#ffb099;background:#ff977719 }
      #harmony-updates .hu-small { font-size:12.5px; color:#b4b1c0; font-weight:500 }
      #harmony-updates .hu-title { display:block; font-size:16px; font-weight:670; line-height:1.3; letter-spacing:-.32px }
      #harmony-updates .hu-body { margin:12px 0 0; color:#c3c1ce; font-size:13.5px; overflow-wrap:anywhere }
      #harmony-updates .hu-close { position:absolute; right:10px; top:10px; height:28px;width:28px;color:#b4b1c1;border-radius:8px }
      #harmony-updates .hu-close:hover { color:white; background:#ffffff10 }
      #harmony-updates .hu-close svg { width:16px; height:16px }
      #harmony-updates .hu-app { margin:13px 0 0; font-size:13px; color:#ccc8db; line-height:1.5 }
      #harmony-updates .hu-refresh {
        display:flex; align-items:center; justify-content:center; gap:8px; margin-top:13px; width:100%; padding:11px 12px; border-radius:10px;
        background:var(--lav); color:#23173e; font:680 14px/1.2 DM,system-ui,sans-serif;
      }
      #harmony-updates .hu-refresh:hover {background:#d1c3ff}
      #noise-settings .noise-copy b::after {
        content:'Ctrl + Shift + N'; margin-left:10px; vertical-align:1px;
        color:#c5badc; font:530 11px/1.3 DM,system-ui,sans-serif; white-space:nowrap;
      }
      @media(max-width:400px){#noise-settings .noise-copy b::after {display:none}}
      #modal .hu-motion {padding-block:10px; gap:12px; flex-wrap:wrap; cursor:pointer}
      #modal .hu-motion span {flex:1 1 auto; color:var(--ink)}
      #harmony-call-motion {
        background:#302c40; border:1px solid #bca9ff38; color:#e6ddff; border-radius:8px;
        font:550 13px/1.4 DM,system-ui,sans-serif; padding:5px 6px; cursor:pointer;
      }
      #harmony-call-motion:focus-visible {outline:2px solid var(--lav); outline-offset:2px}
      /* Overrides are local to Harmony calls. Follow Windows leaves the hosted
         media queries untouched. Off still shows the active speaker's ring. */
      @keyframes hu-voice-fade {from{opacity:.2}}
      :root[data-hu-motion=on] #stage .call-row {animation:harmony-call-enter .22s cubic-bezier(.2,.8,.25,1)}
      :root[data-hu-motion=on] :is(#stage,#voice-rooms) .member-arrived {animation:harmony-member-enter .24s cubic-bezier(.2,.8,.25,1)}
      :root[data-hu-motion=on] #stage:is([data-call-phase=incoming],[data-call-phase=outgoing],[data-call-phase=joining],[data-call-phase=connecting],[data-call-phase=reconnecting]) :is(#peericon,.gc-symbol)::before {
        content:"";position:absolute;inset:-2px;border:2px solid #d277ff;border-radius:inherit;pointer-events:none;
        animation:harmony-call-pulse 1.6s ease-out infinite
      }
      :root[data-hu-motion=on] #callbuttons button {transition:transform .14s ease,background-color .14s ease,color .14s ease,opacity .14s ease!important}
      :root[data-hu-motion=on] #callbuttons button:not(:disabled):active {transform:scale(.91);transition-duration:.05s!important}
      :root:is([data-hu-motion=on],[data-hu-motion=fade]) [data-speaker]>.avatar::after {transition:opacity .22s ease-out!important}
      :root:is([data-hu-motion=on],[data-hu-motion=fade]) [data-speaker].speaking>.avatar::after {transition-duration:.075s!important}
      :root:is([data-hu-motion=on],[data-hu-motion=fade]) #stage .gc-member {transition:border-color .13s,background-color .13s,box-shadow .13s!important}
      :root:is([data-hu-motion=fade],[data-hu-motion=off]) #stage :is(#peericon,.gc-symbol)::before {animation:none!important;content:none!important}
      :root:is([data-hu-motion=fade],[data-hu-motion=off]) #callbuttons button {transform:none!important;transition:none!important}
      :root[data-hu-motion=fade] :is(#stage,#voice-rooms) :is(.call-row,.member-arrived) {animation:hu-voice-fade .14s ease-out}
      :root[data-hu-motion=off] :is(#stage,#voice-rooms) :is(.call-row,.member-arrived) {animation:none!important}
      :root[data-hu-motion=off] #stage .gc-member {transition:none!important}
      :root[data-hu-motion=off] [data-speaker]>.avatar::after {transition:none!important}
      @keyframes hu-rotate {to{transform:rotate(360deg)}}
      @media(prefers-reduced-motion:no-preference) {
        #harmony-updates [data-hu=check] svg,.hu-trigger[aria-busy=true] svg {animation:hu-rotate 1.1s linear infinite}
      }
      @media(min-width:741px) and (min-height:766px) {
        #gate .hu-trigger {position:fixed;top:16px;right:20px;background:#211f2f}
        #gate .hu-trigger:hover,#gate .hu-trigger[aria-expanded=true] {background:#302b43}
      }
      @media(max-width:1100px) {
        #bar:has(#actions:not([hidden])) .hu-trigger {width:35px;padding:0}
        #bar:has(#actions:not([hidden])) .hu-trigger span {display:none}
      }
      @media(max-width:740px) {
        #gate .hu-trigger { position:absolute;top:13px;right:15px; background:#201932ed; color:white; }
        #home.list-mode .side-top .hu-trigger {display:inline-flex;margin-left:6px}
        #bar .hu-trigger {margin-left:1px}
      }
      @media(max-width:500px) {
        #bar .hu-trigger,.side-top .hu-trigger {width:32px;height:32px;padding:0}
        #bar .hu-trigger span,.side-top .hu-trigger span {display:none}
        #home.list-mode .side-top {gap:2px}
        #home.list-mode .side-top .brand {margin-right:auto}
      }
      @media(max-width:400px) {
        #gate .hu-trigger {padding:0;height:33px;width:33px}
        #gate .hu-trigger span {display:none}
        #home.list-mode .side-top {padding-inline:12px}
        #bar .hu-trigger {width:30px;height:30px}
      }
    `;
    document.head.append(style);
    const panel = document.createElement('section');
    panel.id = 'harmony-updates';
    panel.popover = 'auto';
    panel.setAttribute('aria-label', 'Harmony web app updates');
    panel.innerHTML = '<button type="button" class="hu-close" aria-label="Close update status" title="Close">' + icon('close') + '</button>' +
      '<div role="status" aria-live="polite" aria-atomic="true"><div class="hu-line"><div class="hu-mark"></div>' +
      '<div><div class="hu-small">Harmony for Windows · v' + installed + '</div><strong class="hu-title"></strong></div></div>' +
      '<p class="hu-body"></p></div>' +
      '<p class="hu-app" role="status" hidden></p>' +
      '<button type="button" class="hu-refresh" hidden>' + icon('check') + 'Refresh Harmony</button>';
    document.body.append(panel);
    const mark = panel.querySelector('.hu-mark'), heading = panel.querySelector('.hu-title');
    const detail = panel.querySelector('.hu-body');
    const appNote = panel.querySelector('.hu-app'), refresh = panel.querySelector('.hu-refresh');
    const close = () => { if (panel.matches(':popover-open')) panel.hidePopover(); };
    const triggers = [gate,bar,side].map(parent => {
      const button = document.createElement('button');
      button.className='hu-trigger';
      button.type='button';
      button.setAttribute('aria-label',title);
      button.setAttribute('aria-expanded','false');
      button.setAttribute('aria-controls',panel.id);
      button.title=title;
      button.innerHTML=icon('check')+'<span>'+title+'</span>';
      button.addEventListener('click',() => {
        state.owner=button;
        if (!panel.matches(':popover-open')) panel.showPopover();
        triggers.forEach(b => b.setAttribute('aria-expanded',String(b === button)));
        if (!state.busy) run();
        position();
      });
      parent.append(button);
      return button;
    });
    function position() {
      if (!panel.matches(':popover-open') || !state.owner) return;
      const rect=state.owner.getBoundingClientRect();
      if (!rect.width || !rect.height || rect.bottom<0 || rect.top>innerHeight) { close(); return; }
      panel.style.left=Math.max(12,Math.min(rect.right-panel.offsetWidth,innerWidth-panel.offsetWidth-12))+'px';
      panel.style.top=Math.max(12,Math.min(rect.bottom+9,innerHeight-panel.offsetHeight-12))+'px';
    }
    panel.querySelector('.hu-close').onclick = () => { close(); state.owner?.focus({preventScroll:true}); };
    panel.addEventListener('beforetoggle',event => {
      if (event.newState==='closed') triggers.forEach(b=>b.setAttribute('aria-expanded','false'));
    });
    document.addEventListener('fullscreenchange',close);
    window.addEventListener('resize',position);
    document.getElementById('gate').addEventListener('scroll',position,{passive:true});
    const sizeObserver = new ResizeObserver(position);
    for (const button of triggers) sizeObserver.observe(button);
    function show(type, message, body) {
      mark.dataset.hu=type;
      mark.innerHTML=icon(type === 'check-ready' ? 'check' : type);
      heading.textContent=message;
      detail.textContent=body;
      position();
    }
    function note(text) {
      appNote.textContent = text;
      appNote.hidden = !text;
      position();
    }
    refresh.onclick = () => {
      if (state.busy || refresh.hidden) return;
      if (document.querySelector('#stage:not([hidden])'))
        return note('Finish the call before refreshing Harmony.');
      if (!window.dispatchEvent(new Event('harmony-check-drafts',{cancelable:true})) ||
          document.querySelector('#draft')?.value || document.querySelector('#lobby-draft')?.value)
        return note('Send or save your draft before refreshing Harmony.');
      if (document.querySelector('dialog[open], #gate:not([hidden]) #signin .hint, #gate:not([hidden]) input:not(:placeholder-shown)'))
        return note('Finish the open form before refreshing Harmony.');
      if (!window.dispatchEvent(new Event('beforeunload',{cancelable:true})))
        return note('Finish pending uploads before refreshing Harmony.');
      location.reload();
    };
    window.addEventListener('harmony-download-busy',() => {
      if (!refresh.hidden) note('Finish the download before refreshing Harmony.');
    });
    async function run() {
      if (state.busy) return;
      state.busy=true;
      for (const button of triggers) button.setAttribute('aria-busy','true');
      refresh.hidden=true;
      note('');
      try {
        show('check','Checking the web app…','Comparing this page with your Harmony server.');
        if (await checkInterface()) {
          refresh.hidden=false;
          show('check-ready','Web app update available','Save unsent drafts and finish calls and transfers before refreshing. You may need to unlock Harmony again.');
        } else {
          show('current','Web app is up to date','This page matches your server. For Windows releases, open Servers and choose Desktop releases on GitHub.');
        }
      } catch {
        show('warning','Couldn’t check the web app','Check your connection to your Harmony server and try again.');
      } finally {
        state.busy=false;
        for (const button of triggers) button.removeAttribute('aria-busy');
      }
    }
  }
  document.addEventListener('DOMContentLoaded',mount,{once:true});
})();
