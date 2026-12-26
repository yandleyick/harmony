// All private keys live in the unlocked page. The stored bundle holds only a
// random salt and a password-encrypted NaCl secret. The unlock password itself
// never goes into a fetch, WebSocket, localStorage, URL or service worker.
import './nacl-fast.min.js'
const {nacl}=globalThis
const encode=new TextEncoder(), decode=new TextDecoder()
export const b64=b=>{
 let data=''
 for(let p=0;p<b.length;p+=8192)data+=String.fromCharCode(...b.subarray(p,p+8192))
 return btoa(data).replaceAll('+','-').replaceAll('/','_').replaceAll('=','')
}
export const un64=s=>Uint8Array.from(atob(s.replaceAll('-','+').replaceAll('_','/')),ch=>ch.charCodeAt(0))
function concat(...bytes){
 const all=new Uint8Array(bytes.reduce((n,b)=>n+b.length,0))
 let i=0
 for(const b of bytes){all.set(b,i);i+=b.length}
 return all
}
async function derive(password,salt){
 const pass=await crypto.subtle.importKey('raw',encode.encode(password),'PBKDF2',false,['deriveBits'])
 return new Uint8Array(await crypto.subtle.deriveBits({name:'PBKDF2',hash:'SHA-256',salt,iterations:600000},pass,256))
}
export async function credentials(name,pass,invite,authSalt,publicSignup=false){
 if(!authSalt)throw Error('Sign-in settings unavailable. Please reload Harmony.')
 if(invite&&publicSignup)throw Error('Choose either a private invitation or public signup.')
 const password=b64(await derive(pass,encode.encode('harmony/auth/v1/'+authSalt+'/'+name.trim().toLowerCase())))
 if(!invite&&!publicSignup)return {name,password}
 if([...pass].length<12)throw Error('Choose at least 12 characters. A unique passphrase works well.')
 const pair=nacl.box.keyPair(),salt=nacl.randomBytes(16),nonce=nacl.randomBytes(24)
 const wrap=await derive(pass,salt)
 const backup=b64(concat(salt,nonce,nacl.secretbox(pair.secretKey,nonce,wrap)))
 pair.secretKey.fill(0);wrap.fill(0)
 return {name,password,...(publicSignup?{public:true}:{invite}),publicKey:b64(pair.publicKey),backup}
}

export async function unlock({backup,me},password){
 const data=un64(backup)
 const wrap=await derive(password,data.subarray(0,16))
 const secret=nacl.secretbox.open(data.subarray(40),data.subarray(16,40),wrap)
 wrap.fill(0)
 if(!secret||b64(nacl.box.keyPair.fromSecretKey(secret).publicKey)!==me.publicKey)throw Error('Could not unlock your keys. Check your password.')
 const shared=new Map()
 const pinKey=u=>'contact/'+me.id+'/'+u.id
 function pin(u){
  if(!u.publicKey)return false
  const key=pinKey(u)
  const previous=localStorage.getItem(key)
  if(!previous)localStorage.setItem(key,u.publicKey)
  const ok=!previous||previous===u.publicKey
  if(!ok)shared.delete(u.id)
  return ok
 }
 function session(peer){
  if(!pin(peer))throw Error('Safety number changed. Verify this person before chatting.')
  if(!shared.has(peer.id)){
   const pk=un64(peer.publicKey)
   if(pk.length!==32||!nacl.scalarMult(secret,pk).some(Boolean))throw Error('Invalid contact key.')
   shared.set(peer.id,nacl.box.before(pk,secret))
  }
  return shared.get(peer.id)
 }
 function seal(peer,kind,body){
  const nonce=nacl.randomBytes(24)
  const clear=encode.encode(JSON.stringify({kind,from:me.id,to:peer.id,body,created:Date.now()}))
  const box=nacl.box.after(clear,nonce,session(peer))
  return 'h1.'+b64(concat(nonce,box))
 }
 function open(peer,kind,from,s){
  if(!s.startsWith('h1.'))throw Error('Invalid encrypted message.')
  const bytes=un64(s.slice(3))
  const clear=nacl.box.open.after(bytes.subarray(24),bytes.subarray(0,24),session(peer))
  if(!clear)throw Error('This message could not be authenticated.')
  const env=JSON.parse(decode.decode(clear))
  if(env.kind!==kind||env.from!==from||env.to!==(from===peer.id?me.id:peer.id))throw Error('Message context does not match.')
  if(kind==='signal'&&Math.abs(Date.now()-env.created)>180000)throw Error('Call invite expired. Check your device clock.')
  return env.body
 }
 function message(peer,m){
  try{
   const body=open(peer,'dm',m.from,m.text)
   const file=body.file
   if(typeof body.text!=='string'||!!file!==!!m.file)throw Error()
   if(file&&(typeof file.name!=='string'||typeof file.type!=='string'||file.id!==m.file.id||!validSize(file.size)||cipherSize(file.size)!==m.file.size||un64(file.key).length!==32||un64(file.prefix).length!==16))throw Error()
   return {...m,text:body.text,file}
  }catch{return {...m,text:'Unable to verify this encrypted message.',file:null,failed:true}}
 }
 function number(peer){
  const pair=[peer.publicKey,me.publicKey].sort().join('.')
  return [...nacl.hash(encode.encode('Harmony v1 '+pair)).slice(0,20)].map(x=>x.toString(16).padStart(2,'0')).join('').toUpperCase().match(/.{4}/g).join(' ')
 }
 return {pin,seal,open,message,number,lock(){secret.fill(0);for(const k of shared.values())k.fill(0);shared.clear()}}
}

// Keep byte arithmetic in safe integers. Even a single 16 GiB file has
// offsets above 32 bits. Its 4096 authentication tags add 64 KiB on disk.
export const FILE_LIMIT=16*1024**3
export const validSize=size=>Number.isSafeInteger(size)&&size>0&&size<=FILE_LIMIT
export const CHUNK=4*1024**2
export const cipherSize=size=>size+Math.ceil(size/CHUNK)*16
export const newFile=file=>({key:b64(nacl.randomBytes(32)),prefix:b64(nacl.randomBytes(16)),name:file.name.slice(0,255),type:file.type.slice(0,120),size:file.size})
export async function encryptPart(file,meta,offset){
 const index=offset/(CHUNK+16)
 if(!validSize(file.size)||!Number.isSafeInteger(offset)||offset<0||!Number.isInteger(index)||index*CHUNK>=file.size)throw Error('Invalid upload offset. Reattach the file.')
 const start=index*CHUNK
 const nonce=new Uint8Array(24)
 nonce.set(un64(meta.prefix))
 new DataView(nonce.buffer).setBigUint64(16,BigInt(index),true)
 const plain=new Uint8Array(await file.slice(start,start+CHUNK).arrayBuffer())
 if(plain.length!==Math.min(CHUNK,file.size-start))throw Error('File read interrupted. Reattach the file.')
 return nacl.secretbox(plain,nonce,un64(meta.key))
}
