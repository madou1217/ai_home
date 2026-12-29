'use strict';
const fs = require('node:fs');
const path = require('node:path');
const {spawnSync} = require('node:child_process');
const crypto = require('node:crypto');
const {normalizeTarget,targetKey}=require('./targets');
function run(bin,args,opts={}) {
 const r=spawnSync(bin,args,{stdio:'inherit',...opts});
 if(r.error||r.status!==0)throw r.error||new Error(bin+' failed: '+r.status);
 return r.stdout;
}
function collectSources(root,dir,extensions) {
 const result=[];
 function visit(relative) {
  for(const entry of fs.readdirSync(path.join(root,relative),{withFileTypes:true})) {
   if(entry.isDirectory()) {
    if(!['bin','obj','.git','node_modules'].includes(entry.name.toLowerCase()))visit(relative+'/'+entry.name);
   } else if(entry.isFile()&&extensions.some(ext=>entry.name.toLowerCase().endsWith(ext)))result.push(relative+'/'+entry.name);
  }
 }
 visit(dir);return result.sort();
}
function files(root,target) {
 const assets=['index.html','fonts/Inter.ttf','fonts/NotoSansSC.ttf','fonts/Inter-OFL.txt','fonts/NotoSansSC-OFL.txt'].map(f=>'assets/launcher/porcelain/'+f);
 const common=['scripts/package/launcher-native.js','scripts/package/targets.js',...assets];
 if(target.goos==='darwin'){
  const collect=(dir,extensions)=>collectSources(root,dir,extensions);
  const swift=['native/translation','native/chat','native/clipboard','native/launcher','native/desktop'].flatMap(dir=>collect(dir,['.swift']));
  const quick=['quick.html','quick.js','quick.css','design-tokens.css','typography.css','font-ready.js','fonts/Inter.woff2','fonts/NotoSansSC.woff2','fonts/Inter-OFL.txt','fonts/NotoSansSC-OFL.txt'].map(f=>'lingua/src/'+f);
  return [...swift,...collect('internal/runtime/desktopbuild',['.go','.tmpl']),...collect('internal/runtime/desktopversion',['.go']),'scripts/package/mac-desktop-build/main.go','native/translation/inherit-launcher.c','native/aihome-app/main.swift','native/aihome-app/Info.plist','scripts/build-aihome-app.sh','native/desktop/icons/AIHome.icns','assets/brand/ai-home-app-icon.png','package.json',...common,...quick];
 }
 if(target.goos==='linux')return ['internal/runtime/launcherd/ui/main.c','internal/runtime/launcherd/ui/porcelain.inc','internal/runtime/launcherd/ui/tray.inc',...common];
 const win='native/translation/windows/';
 return [...['AihTranslation.csproj','app.manifest'].map(f=>win+f),'native/desktop/icons/AIHome.ico',...collectSources(root,'native/translation/windows',['.cs','.xaml']),...collectSources(root,'native/clipboard/windows',['.cs','.xaml']),...common];
}
function fingerprint(root,target) {
 const h=crypto.createHash('sha256');h.update(targetKey(target));
 for(const f of files(root,target)){h.update('\0'+f+'\0');h.update(fs.readFileSync(path.join(root,f)));}
 return h.digest('hex');
}
function digest(file){return crypto.createHash('sha256').update(fs.readFileSync(file)).digest('hex')}
function filename(target){return target.goos==='darwin'?'mac-desktop':target.goos==='linux'?'aih-launch-ui':'aih-translation.exe'}
function fileManifest(root) {
 const result={};
 function visit(dir,rel='') {
  for(const item of fs.readdirSync(dir,{withFileTypes:true}).sort((a,b)=>a.name<b.name?-1:a.name>b.name?1:0)){
   const name=rel?rel+'/'+item.name:item.name;
   const absolute=path.join(dir,item.name);
   if(item.isDirectory())visit(absolute,name);
   else if(item.isFile())result[name]=digest(absolute);
   else throw new Error('unsupported macOS desktop file: '+name);
  }
 }
 visit(root);return result;
}
function verify(root,target){
 const file=path.join(root,'bin','native',targetKey(target),filename(target));
 const stamp=JSON.parse(fs.readFileSync(file+'.launcher.json','utf8'));
 if(stamp.source!==fingerprint(root,target)||stamp.target!==targetKey(target))throw new Error('launcher native artifact is stale: '+targetKey(target));
 if(target.goos==='darwin'){
  const files=fileManifest(file);
  if(JSON.stringify(files)!==JSON.stringify(stamp.files))throw new Error('macOS desktop bundle checksum mismatch');
  if(!files['aih-inherit']||!files['AIH Translation.app/Contents/MacOS/aih-translation'])throw new Error('macOS desktop component missing');
  if(!files['AI Home.app/Contents/MacOS/ai-home']||!files['AI Home.app/Contents/Info.plist'])throw new Error('macOS AI Home TCC app missing');
  return {file,files};
 }
 if(stamp.sha256!==digest(file))throw new Error('launcher native artifact checksum mismatch: '+targetKey(target));
 return {file,sha256:stamp.sha256};
}
function build(root,target){
 const buildSource=fingerprint(root,target);
 const requireUnchangedSource=()=>{
  if(fingerprint(root,target)!==buildSource)throw new Error('launcher native source changed during build: '+targetKey(target));
 };
 const dir=path.join(root,'bin','native',targetKey(target));fs.mkdirSync(dir,{recursive:true});
 const file=path.join(dir,filename(target));
 if(target.goos==='darwin'){
  if(process.platform!=='darwin')throw new Error('macOS desktop requires a macOS native build runner: '+targetKey(target));
  const tmp=fs.mkdtempSync(path.join(require('node:os').tmpdir(),'aih-mac-desktop-'));
  try{
   const stdout=run('go',['run','./scripts/package/mac-desktop-build','-repo',root,'-home',tmp,'-arch',target.arch],{cwd:root,encoding:'utf8',stdio:['ignore','pipe','inherit']});
   const spec=JSON.parse(stdout.trim());
   const stage=path.join(tmp,'artifact');fs.mkdirSync(stage);
   fs.cpSync(path.dirname(path.dirname(path.dirname(spec.Executable))),path.join(stage,'AIH Translation.app'),{recursive:true});
   fs.copyFileSync(spec.Wrapper,path.join(stage,'aih-inherit'));
   fs.chmodSync(path.join(stage,'aih-inherit'),0o755);
   run('/usr/bin/codesign',['--verify','--strict',path.join(stage,'AIH Translation.app')]);
   run('/bin/bash',[path.join(root,'scripts','build-aihome-app.sh'),path.join(stage,'AI Home.app')],{cwd:root});
   requireUnchangedSource();
   fs.rmSync(file,{recursive:true,force:true});fs.cpSync(stage,file,{recursive:true});
   requireUnchangedSource();
   fs.writeFileSync(file+'.launcher.json',JSON.stringify({target:targetKey(target),source:buildSource,files:fileManifest(file)},null,2)+'\n');
   return verify(root,target);
  }finally{fs.rmSync(tmp,{recursive:true,force:true});}
 }else if(target.goos==='linux'){
  if(process.platform!=='linux'||process.arch!==target.arch)throw new Error('Linux launcher requires a matching native build runner: '+targetKey(target));
  const pkgs=['gtk4','gio-2.0','webkitgtk-6.0','json-glib-1.0','gdk-pixbuf-2.0','x11'];
  const flags=run('pkg-config',['--cflags','--libs',...pkgs],{encoding:'utf8',stdio:['ignore','pipe','inherit']}).trim().split(/\s+/);
  run('gcc',['-O2','-Wall','-Wextra','-DHAVE_X11',path.join(root,'internal/runtime/launcherd/ui/main.c'),'-o',file,...flags,'-lm']);
 }else{
  const tmp=fs.mkdtempSync(path.join(require('node:os').tmpdir(),'aih-launcher-'));
  try{
   for(const f of files(root,target)){const dest=path.join(tmp,f);fs.mkdirSync(path.dirname(dest),{recursive:true});fs.copyFileSync(path.join(root,f),dest)}
   const out=path.join(tmp,'publish');
   run('dotnet',['publish',path.join(tmp,'native/translation/windows/AihTranslation.csproj'),'-c','Release','-r','win-'+target.arch,'--self-contained','true','-p:PublishSingleFile=true','-p:IncludeNativeLibrariesForSelfExtract=true','-p:EnableCompressionInSingleFile=true','-o',out]);
   fs.copyFileSync(path.join(out,filename(target)),file);
  }finally{fs.rmSync(tmp,{recursive:true,force:true})}
 }
 requireUnchangedSource();
 fs.writeFileSync(file+'.launcher.json',JSON.stringify({target:targetKey(target),source:buildSource,sha256:digest(file)},null,2)+'\n');
 return verify(root,target);
}
if(require.main===module){
 const target=normalizeTarget(process.argv[2]);if(!target)throw new Error('usage: node scripts/package/launcher-native.js <target>');
 const root=path.resolve(__dirname,'../..');console.log(build(root,target));
}
module.exports={build,verify,filename};
