// The service stores encrypted media and one sealed profile key per member.
// A new publication uses a fresh key even if it only changes the crop.
import {api} from './ui.js'
import {b64,un64,validSize} from './privacy.js'
import {forgetFile} from './playback.js'

const encode=new TextEncoder(),decode=new TextDecoder()
const slots=['avatar','banner']
const supported=new Set(['image/jpeg','image/png','image/gif','image/avif','image/webp','video/webm'])
const id=value=>typeof value==='string'&&/^[a-f0-9]{32}$/.test(value)
const empty=revision=>({revision:revision||'',avatar:null,banner:null})
const keyRE=/^[a-zA-Z0-9_-]{43}$/
const invalid=()=>new Error('Could not verify this profile. Check your connection and safety number.')

function validate(file,expected){
 if(!file&&!expected)return null
 if(!file||!id(file.id)||expected!==file.id||!supported.has(file.type)||
   typeof file.name!=='string'||!file.name||file.name.length>255||
   !validSize(file.size)||
   ![file.width,file.height].every(n=>Number.isInteger(n)&&n>=1&&n<=4096)||
   typeof file.key!=='string'||!keyRE.test(file.key)||
   typeof file.prefix!=='string'||!/^[a-zA-Z0-9_-]{22}$/.test(file.prefix)||
   typeof file.poster!=='string'||file.poster.length>60000||
   !/^data:image\/webp;base64,[a-zA-Z0-9+/]+={0,2}$/.test(file.poster)||
   typeof file.motion!=='boolean'||!file.crop||
   ![file.crop.x,file.crop.y].every(n=>Number.isFinite(n)&&n>=0&&n<=1)||
   !Number.isFinite(file.crop.zoom)||file.crop.zoom<1||file.crop.zoom>4||typeof file.crop.fit!=='boolean')throw invalid()
 return file
}
function sealManifest(owner,files){
 const key=nacl.randomBytes(32),nonce=nacl.randomBytes(24)
 const json=encode.encode(JSON.stringify({owner,avatar:files.avatar,banner:files.banner}))
 const sealed=nacl.secretbox(json,nonce,key)
 const bytes=new Uint8Array(24+sealed.length)
 bytes.set(nonce);bytes.set(sealed,24)
 const access={owner,key:b64(key),digest:b64(nacl.hash(bytes))}
 key.fill(0)
 return {box:'p1.'+b64(bytes),access}
}
function readManifest(owner,response,keys){
 const {revision,avatar,banner,box,wrap}=response
 if(!box&&!wrap&&!avatar&&!banner)return empty(revision)
 if(!id(revision)||typeof box!=='string'||box.length>262144||!box.startsWith('p1.')||!wrap)throw invalid()
 const access=keys.open(owner,'profile-access',owner.id,wrap)
 const bytes=un64(box.slice(3))
 if(access?.owner!==owner.id||!keyRE.test(access.key)||access.digest!==b64(nacl.hash(bytes)))throw invalid()
 const key=un64(access.key)
 const clear=nacl.secretbox.open(bytes.subarray(24),bytes.subarray(0,24),key)
 key.fill(0)
 if(!clear)throw invalid()
 const data=JSON.parse(decode.decode(clear))
 if(data.owner!==owner.id)throw invalid()
 return {revision,avatar:validate(data.avatar,avatar),banner:validate(data.banner,banner),access}
}

export function profileStore({me,people,user,keys,updated}){
 const cache=new Map(),pending=new Map()
 let closed=false,shareTimer,sharing=false,requested=false
 const trusted=u=>u&&!u.revoked&&!u.changed&&keys.pin(u)
 function change(uid,record){
  const prior=cache.get(uid)
  if(prior?.revision===record?.revision&&prior?.avatar?.id===record?.avatar?.id&&prior?.banner?.id===record?.banner?.id&&!!prior===!!record)return
  for(const slot of slots){
   const old=prior?.[slot]
   if(old&&old.id!==record?.[slot]?.id)forgetFile(old.id)
  }
  if(record)cache.set(uid,record)
  else cache.delete(uid)
  updated(uid,record)
 }
 function wraps(access,recipients){
  const wrapped={}
  for(const u of recipients){
   if(!trusted(u))continue
   wrapped[u.id]=keys.seal(u,'profile-access',access)
  }
  return wrapped
 }
 async function shareMissing(rec,missing){
  if(!rec.access||!missing?.length||closed)return
  const envelopes=wraps(rec.access,missing.map(x=>user(x)))
  if(!Object.keys(envelopes).length)return
  await api('profile',{revision:rec.revision,keys:envelopes},'PATCH')
 }
 async function load(uid,force=false){
  if(closed)throw Error('Harmony is locked.')
  const owner=user(uid)
  if(owner?.blocked||!trusted(owner)){change(uid,null);return empty()}
  if(!owner.profile&&!force){change(uid,null);return empty()}
  const prior=cache.get(uid)
  if(!force&&prior?.revision===owner.profile)return prior
  const oldReq=pending.get(uid)
  if(!force&&oldReq?.revision===owner.profile)return oldReq.task
  const request={revision:owner.profile}
  pending.set(uid,request)
  request.task=(async()=>{
   const response=await api('profile/'+uid)
   if(closed||pending.get(uid)!==request)return cache.get(uid)||empty()
   const current=user(uid)
   if(current?.blocked||!trusted(current)||owner.publicKey!==current.publicKey){change(uid,null);return empty()}
   const rec=readManifest(current,response,keys)
   current.profile=rec.revision
   change(uid,rec)
   if(uid===me.id)await shareMissing(rec,response.missing).catch(()=>{})
   return rec
  })().finally(()=>{if(pending.get(uid)===request)pending.delete(uid)})
  return request.task
 }
 // Batch sign-ins. The account owner supplies new members with a key when
 // next unlocked. Existing wraps are never replaced by this operation.
 function newReaders(){
  if(!me.profile||closed)return
  requested=true
  if(sharing)return
  clearTimeout(shareTimer)
  shareTimer=setTimeout(async()=>{
   if(closed)return
   sharing=true;requested=false
   try{await load(me.id,true)}catch{}finally{
    sharing=false
    if(requested)newReaders()
   }
  },160)
 }
 const queue=new Set()
 let inflight=0
 function pump(){
  while(!closed&&inflight<3&&queue.size){
   const uid=queue.values().next().value
   queue.delete(uid);inflight++
   load(uid).catch(()=>{}).finally(()=>{inflight--;pump()})
  }
 }
 function syncOne(u){
  if(closed||!u)return
  const prev=cache.get(u.id)
  if(!u.profile||u.revoked||u.blocked||u.changed){
   pending.delete(u.id);change(u.id,null);return
  }
  if(prev?.revision!==u.profile){
   queue.add(u.id);pump()
  }
 }
 function sync(){
  syncOne(me)
  for(const u of people.values())syncOne(u)
  if(me.profile&&!pending.has(me.id))newReaders()
 }
 function event({id:uid,revision}){
  const u=user(uid)
  if(!u||closed||u.revoked)return
  u.profile=revision
  load(uid,true).catch(()=>{})
 }
 async function publish(base,files){
  if(closed)throw Error('Harmony is locked.')
  const payload={base,avatar:files.avatar?.id||'',banner:files.banner?.id||'',box:'',keys:{}}
  for(const slot of slots)validate(files[slot],payload[slot])
  if(payload.avatar||payload.banner){
   const {box,access}=sealManifest(me.id,files)
   payload.box=box
   payload.keys=wraps(access,[me,...people.values()])
   if(!payload.keys[me.id])throw invalid()
  }
  const response=await api('profile',payload,'PUT')
  if(closed)return
  // A websocket notice can arrive before this HTTP response.
  if(me.profile&&me.profile!==base&&me.profile!==response.revision){
   await load(me.id,true)
   return
  }
  pending.delete(me.id)
  const rec=readManifest(me,response,keys)
  me.profile=rec.revision
  change(me.id,rec)
  if(response.missing?.length)newReaders()
 }
 function destroy(){
  closed=true;clearTimeout(shareTimer);queue.clear();pending.clear()
  for(const uid of [...cache.keys()])change(uid,null)
 }
 return {load,sync,syncOne,event,newReaders,publish,destroy,get:uid=>cache.get(uid)}
}
