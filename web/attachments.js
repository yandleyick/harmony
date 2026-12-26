import {urlFor,forgetFile} from './playback.js'
import {esc,icon,bytes,fileIcon,modal} from './ui.js'
const links=new Map()
export const fileURL = f => urlFor(f)
export function download(f) {
 const href=urlFor(f,true)
 if(href.endsWith('/save')&&!links.has(href))links.set(href,{id:f.id})
 return `<a class="ib" href="${href}" title="Download" aria-label="Download ${esc(f.name)}">${icon('download',18)}</a>`
}
// Download links and inline media can share one descriptor. A profile card
// may keep playing the original even after its download link disappears.
export function releaseAttachments(){
 if(!links.size)return
 const visible=new Set(Array.from(document.querySelectorAll('a[href^="/_media/"]'),a=>a.getAttribute('href')))
 for(const media of document.querySelectorAll('[src^="/_media/"]')){
  visible.add(media.getAttribute('src').replace(/\/view$/,'/save'))
 }
 for(const [url,file] of links){
  if(file.pending||visible.has(url))continue
  forgetFile(file.id)
  links.delete(url)
 }
}
modal.addEventListener('close',releaseAttachments)
document.addEventListener('click',e=>{
 if(!links.size)return
 const file=links.get(e.target.closest?.('a')?.getAttribute('href'))
 if(!file)return
 // Leave playback.js its full 30-second grant to wake the worker.
 clearTimeout(file.pending)
 file.pending=setTimeout(()=>{file.pending=0;releaseAttachments()},31000)
},true)
export function fileRow(f) {
 return `<div class="file-row"><div class="tile">${icon(fileIcon(f),22)}</div><div><b dir="auto" title="${esc(f.name)}">${esc(f.name)}</b><small>${bytes(f.size)}</small></div>${download(f)}</div>`
}
