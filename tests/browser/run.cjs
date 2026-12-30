// Separate Node processes give each test its own browser, service and temp tree.
const {spawnSync}=require('node:child_process')
const {parseArgs}=require('node:util')
const path=require('node:path')
const tests=['setup','invites','enrollment','search','groups','calls','channels','noise','audio-only','lobby','visibility','moderation']
const {values,positionals}=parseArgs({options:{server:{type:'string'}},allowPositionals:true})
if(positionals.length>1||positionals.length&&!tests.includes(positionals[0])){
  throw Error('Usage: node run.cjs ['+tests.join('|')+'] [--server ABSOLUTE_PATH]')
}
const args=values.server===undefined?[]:['--server',values.server]
for(const name of positionals.length?positionals:tests){
  console.log('\n--- '+name+' ---')
  const result=spawnSync(process.execPath,[path.join(__dirname,name+'.cjs'),...args],{
    stdio:'inherit',windowsHide:true
  })
  if(result.error)throw result.error
  if(result.status!==0){
    process.exitCode=result.status||1
    break
  }
}
