// Run with node --test windows/tests/drafts.mjs. All data is synthetic.
import {test} from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {runInNewContext} from 'node:vm';
const source = readFileSync(new URL('../updates.js',import.meta.url),'utf8');
const first = source.indexOf('function watchDrafts()');
const last = source.indexOf('watchDrafts();',first)+'watchDrafts();'.length;
assert(first>0 && last>first);

function setup(hash='') {
  const draft = Object.assign(new EventTarget(),{value:''});
  const form = new EventTarget();
  const gate = {visible:!!hash};
  const chat = {dataset:{id:'a'}};
  const document = Object.assign(new EventTarget(),{
    getElementById(id){return ({draft,compose:form})[id];},
    querySelector(selector){
      if (selector==='#people .person.active[data-id]') return chat.dataset.id?chat:null;
      if (selector==='#gate:not([hidden])') return gate.visible?gate:null;
      return null;
    }
  });
  let operation;
  const window = Object.assign(new EventTarget(),{
    fetch(){return operation=Promise.withResolvers(),operation.promise;}
  });
  runInNewContext(source.slice(first,last),{window,document,location:{hash}});
  document.dispatchEvent(new Event('DOMContentLoaded'));
  return {
    gate,
    peer(id){chat.dataset.id=id;draft.value='';},
    write(value){draft.value=value;draft.dispatchEvent(new Event('input'));},
    submitted(){
      draft.value='';
      // Run the bubbling submit listener with the form as target.
      const event=new Event('submit');
      Object.defineProperty(event,'target',{value:form});
      document.dispatchEvent(event);
    },
    send(path='/api/messages'){
      const options={method:'POST',get body(){throw Error('Message contents must stay opaque');}};
      const result=window.fetch(path,options);
      assert.equal(result,operation.promise);
      return operation;
    },
    busy(){return !window.dispatchEvent(new Event('harmony-check-drafts',{cancelable:true}));}
  };
}

test('leaving a DM and returning to clear its draft',()=>{
  const f=setup();
  assert.equal(f.busy(),false);
  f.write('text');f.peer('b');
  assert.equal(f.busy(),true);
  f.write('second draft');f.peer('a');f.write('');
  assert.equal(f.busy(),true);
  f.peer('b');f.write('');
  assert.equal(f.busy(),false);
});
test('pending send, background failure and successful retry',async()=>{
  const f=setup();
  f.write('draft');const send=f.send();f.submitted();
  assert.equal(f.busy(),true);
  f.peer('b');send.resolve({ok:false});await send.promise;
  assert.equal(f.busy(),true);
  f.peer('a');f.write('retry');const retry=f.send();f.submitted();
  retry.resolve({ok:true});await retry.promise;
  assert.equal(f.busy(),false);
});
test('leaving a pending invitation without entering a name',()=>{
  const f=setup('#invite='+'a'.repeat(64));
  assert.equal(f.busy(),true);
  f.gate.visible=false;
  assert.equal(f.busy(),false);
  assert.equal(setup('#join').busy(),false);
});
test('unrelated requests do not lock a server switch',async()=>{
  const f=setup();
  const other=f.send('/api/other');
  assert.equal(f.busy(),false);
  other.resolve({ok:true});await other.promise;
});
test('filtered list errs on the side of keeping work',()=>{
  const f=setup();
  f.peer('');f.write('draft');f.peer('b');
  assert.equal(f.busy(),true);
});
