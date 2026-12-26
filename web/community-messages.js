import {b64,un64} from './privacy.js'

const utf8=new TextEncoder(),decode=new TextDecoder('utf-8',{fatal:true})
const postID=value=>typeof value==='string'&&/^[0-9a-f]{32}$/.test(value)
const max=4000
// Seal the body once. Each independent NaCl box authenticates the key
// and the exact encrypted body for one recipient, including the sender.
// People joining later never get a key for earlier posts.
export function sealLobby(text,recipients,keys){
 if(!text.trim()||[...text].length>max)throw Error('A lobby post can have up to 4,000 characters.')
 if(!recipients.length||recipients.some(p=>!p||p.directOnly||p.revoked||p.changed||!keys.pin(p)))
  throw Error('Check the member list and changed safety numbers before posting.')
 const {nacl}=globalThis
 const key=nacl.randomBytes(nacl.secretbox.keyLength),nonce=nacl.randomBytes(nacl.secretbox.nonceLength)
 try{
  const sealed=nacl.secretbox(utf8.encode(text),nonce,key)
  const body=new Uint8Array(nonce.length+sealed.length)
  body.set(nonce);body.set(sealed,nonce.length)
  const capsule={key:b64(key),hash:b64(nacl.hash(body))}
  const wrapped={}
  for(const member of recipients)wrapped[member.id]=keys.seal(member,'community-lobby-v1',capsule)
  return {body:'h1.'+b64(body),keys:wrapped}
 }finally{key.fill(0)}
}

export function openLobby(post,user,keys){
 const {nacl}=globalThis
 if(!postID(post?.id)||!postID(post.from)||!Number.isSafeInteger(post.at))return null
 const base={id:post.id,from:post.from,at:post.at}
 let key,clear
 try{
  const peer=user(post.from)
  if(peer?.directOnly)return null
  if(!peer||peer.changed||!post.body.startsWith('h1.')||post.body.length>24000||post.key.length>1024)throw Error()
  const capsule=keys.open(peer,'community-lobby-v1',post.from,post.key)
  const body=un64(post.body.slice(3))
  if(capsule.hash!==b64(nacl.hash(body)))throw Error()
  key=un64(capsule.key)
  const offset=nacl.secretbox.nonceLength
  clear=nacl.secretbox.open(body.subarray(offset),body.subarray(0,offset),key)
  if(!clear)throw Error()
  const text=decode.decode(clear)
  if(!text.trim()||[...text].length>max)throw Error()
  return {...base,text}
 }catch{return {...base,failed:true,text:'Could not verify this encrypted post.'}}
 finally{key?.fill(0);if(clear)clear.fill(0)}
}
