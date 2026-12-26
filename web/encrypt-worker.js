// This dedicated worker exists only for the duration of a file transfer.
import './nacl-fast.min.js'
import {encryptPart} from './privacy.js'
onmessage=async ({data})=>{
 try{
  const part=await encryptPart(data.file,data.meta,data.offset)
  postMessage(part,[part.buffer])
 }catch{postMessage(null)}
}
