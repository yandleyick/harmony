import {esc} from './ui.js'
import {urlFor} from './playback.js'

export const slots=['avatar','banner']
export const titles={avatar:'Profile picture',banner:'Banner'}
export const centered=()=>({x:.5,y:.5,zoom:1,fit:false})
export const ratio=slot=>slot==='avatar'?1:3
export const clamp=(x,lo=0,hi=1)=>Math.min(hi,Math.max(lo,x))
export const animate=()=>!matchMedia('(prefers-reduced-motion: reduce)').matches&&!navigator.connection?.saveData
export const kind=file=>file.type.split('/')[1].toUpperCase()

// Crop coordinates describe the source relative to the viewport, never a
// resampled copy. This also keeps a 36px icon aligned with a large preview.
export function geometry(file,slot){
 const aspect=file.width/file.height/ratio(slot),{fit,zoom,x,y}=file.crop
 const scale=fit?Math.min:Math.max
 const w=scale(1,aspect)*(fit?1:zoom),h=scale(1,1/aspect)*(fit?1:zoom)
 return {w,h,left:(1-w)*(fit?.5:x),top:(1-h)*(fit?.5:y)}
}
export function position(file,slot){
 const {w,h,left,top}=geometry(file,slot)
 return `width:${w*100}%;height:${h*100}%;left:${left*100}%;top:${top*100}%`
}
export function positionAll(frame,file,slot){
 for(const el of frame.querySelectorAll('.crop-layer'))el.style.cssText=position(file,slot)
}
export function posterURL(data){
 const raw=atob(data.split(',')[1])
 const content=Uint8Array.from(raw,c=>c.charCodeAt(0))
 return URL.createObjectURL(new Blob([content],{type:'image/webp'}))
}
export function still(file,slot,src=file.poster){
 return `<img alt="" draggable="false" class="crop-layer" src="${esc(src)}" style="${position(file,slot)}">`
}
export function stopMotion(frame){
 for(const el of frame?.querySelectorAll('.moving-layer')||[]){
  el.remove()
  if(el.tagName==='VIDEO'){
   el.pause();el.removeAttribute('src');el.load()
  }else el.removeAttribute('src')
 }
}
export function playMotion(frame,file,slot,source=null){
 if(!frame||!file.motion)return
 stopMotion(frame)
 const isVideo=file.type==='video/webm'
 const el=document.createElement(isVideo?'video':'img')
 el.className='crop-layer moving-layer'
 el.style.cssText=position(file,slot)
 el.draggable=false
 if(isVideo){
  el.autoplay=true;el.loop=true;el.playsInline=true;el.muted=true;el.defaultMuted=true
  el.disablePictureInPicture=true
 }else el.alt=''
 el.onerror=()=>el.remove()
 el.src=source||urlFor(file)
 frame.append(el)
 if(isVideo)el.play().catch(()=>el.remove())
}
export function canAutoplay(file){
 return file?.motion&&animate()&&(file.type==='video/webm'||file.size<=96*1024**2)
}
