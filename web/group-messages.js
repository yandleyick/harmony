import {b64,un64,validSize,cipherSize} from './privacy.js'
const encode=new TextEncoder(),decode=new TextDecoder()
const isId=x=>typeof x==='string'&&/^[0-9a-f]{32}$/.test(x)
export const isGroup=x=>typeof x==='string'&&/^g[0-9a-f]{32}$/.test(x)
const same=(a,b)=>Array.isArray(a)&&Array.isArray(b)&&a.length===b.length&&a.every((x,i)=>x===b[i])
const sortedSet=a=>Array.isArray(a)&&same(a,[...new Set(a)].sort())&&a.every(isId)
const unsafe=()=>Error('Group membership or a safety number changed. Check the member list before sending.')

// Every recipient gets a separate authenticated NaCl box, including the sender
// so history unlocks on other devices. Group identifiers, roster, recipients
// and file descriptor are inside each authenticated envelope. No reusable
// group key or plaintext filenames are handed to the service.
export function groupCodec(vault,me,user){
 function eligible(g){
  return g&&!me.directOnly&&!g.archived&&!g.changed&&!g.members.some(id=>user(id)?.directOnly)&&g.activeMembers.length>=2&&
   g.activeMembers.includes(me.id)&&g.activeMembers.every(id=>{
    const u=user(id)
    return u&&!u.directOnly&&!u.revoked&&!u.changed&&vault.pin(u)
   })
 }
 function sealGroup(g,text,file){
  if(!eligible(g))throw unsafe()
  function seal(f){
   const data={group:g.id,roster:g.members,recipients:g.activeMembers,text,file:f}
   const boxes={}
   for(const uid of g.activeMembers){
    const box=vault.seal(user(uid),'group-dm',data)
    if(box.length>34000)return ''
    boxes[uid]=box
   }
   const payload='g1.'+b64(encode.encode(JSON.stringify(boxes)))
   return payload.length<=190000?payload:''
  }
  let payload=seal(file)
  if(!payload&&file?.poster){const {poster,...small}=file;payload=seal(small)}
  if(!payload)throw Error('Message too large. Shorten it and try again.')
  return payload
 }
 function message(g,m){
  if(!g?.group)return vault.message(g,m)
  try{
   if(m.to!==g.id||!g.members.includes(m.from)||!m.text.startsWith('g1.')||m.text.length>190000)throw unsafe()
   const boxes=JSON.parse(decode.decode(un64(m.text.slice(3))))
   const ids=Object.keys(boxes).sort()
   if(!ids.includes(m.from)||!ids.includes(me.id)||ids.some(id=>!g.members.includes(id)))throw unsafe()
   const body=vault.open(user(m.from),'group-dm',m.from,boxes[me.id])
   if(body.group!==g.id||!same(body.roster,g.members)||!same(body.recipients,ids)||
      typeof body.text!=='string'||!!body.file!==!!m.file)throw unsafe()
   const f=body.file
   if(f&&(!isId(f.id)||f.id!==m.file.id||typeof f.name!=='string'||typeof f.type!=='string'||
       !validSize(f.size)||cipherSize(f.size)!==m.file.size||typeof f.key!=='string'||typeof f.prefix!=='string'||
       un64(f.key).length!==32||un64(f.prefix).length!==16))throw unsafe()
   return {...m,text:body.text,file:f||null}
  }catch{return {...m,text:'Unable to verify this encrypted group message.',file:null,failed:true}}
 }
 function sealSignal(to,g,call,body){
  if(!eligible(g)||!g.activeMembers.includes(to)||to===me.id||!isId(call))throw unsafe()
  return vault.seal(user(to),'signal',{kind:'group-call',group:g.id,roster:g.members,call,body})
 }
 function openSignal(from,g,call,box){
  if(!eligible(g)||!g.activeMembers.includes(from)||from===me.id||!isId(call))throw unsafe()
  const data=vault.open(user(from),'signal',from,box)
  if(data.kind!=='group-call'||data.group!==g.id||data.call!==call||!same(data.roster,g.members))throw unsafe()
  return data.body
 }
 return {...vault,message,sealGroup,sealSignal,openSignal}
}

export function describeGroup(data,me,user,previous){
 const {id,members,activeMembers}=data
 if(!isGroup(id)||!sortedSet(members)||members.length<3||members.length>4||
    me.directOnly||!members.includes(me.id)||members.some(uid=>!user(uid)||user(uid).directOnly)||!sortedSet(activeMembers)||
    !activeMembers.includes(me.id)||activeMembers.some(uid=>!members.includes(uid)))return
 const rosterChanged=!!previous&&(!same(previous.members,members)||previous.rosterChanged)
 const g={id,group:true,members,activeMembers,rosterChanged,unread:data.unread||0,
   uploadBy:activeMembers.includes(data.uploadBy)?data.uploadBy:'',call:previous?.call||null}
 return refreshGroup(g,me,user)
}
export function refreshGroup(g,me,user){
 const active=g.activeMembers.filter(id=>!user(id)?.revoked)
 const others=active.filter(id=>id!==me.id).map(user)
 g.activeMembers=active
 g.archived=active.length<2
 g.name=(others.length?others:g.members.filter(id=>id!==me.id).map(user)).map(u=>u.name).join(', ')
 g.online=others.some(u=>u.online)
 g.changed=g.rosterChanged||others.some(u=>!u||u.changed)
 return g
}
