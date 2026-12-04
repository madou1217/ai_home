import {mkdir,copyFile,readdir,readFile,writeFile,stat} from 'node:fs/promises';
import {resolve,dirname,join} from 'node:path';
import {fileURLToPath} from 'node:url';
import {createHash} from 'node:crypto';
import {execFileSync} from 'node:child_process';
const root=dirname(fileURLToPath(import.meta.url));
const repo=resolve(root,'..');
const shared=['index.html','studio.css','controls.css','workspace.css','interaction.css','design-tokens.css','typography.css','font-ready.js','fonts/Inter.woff2','fonts/NotoSansSC.woff2','fonts/Inter-OFL.txt','fonts/NotoSansSC-OFL.txt','studio.js','actions.js','sse-core.js','inference.js','transport.js','runtime.js','image-inbox.js','shortcuts.js','workspace.js','select.js','icon.png'];
const publish=process.argv.includes('--publish-web');
const sseCore=await readFile(join(root,'src/sse-core.js'),'utf8');
async function copy(dir,files,source){
  await mkdir(dir,{recursive:true});
  for(const name of files){if(name.endsWith('.js'))execFileSync(process.execPath,['--check',join(source,name)],{stdio:'inherit'});await mkdir(dirname(join(dir,name)),{recursive:true});if(name==='inference.js'&&source===join(root,'src'))await writeFile(join(dir,name),sseCore+'\n'+await readFile(join(source,name),'utf8'));else await copyFile(join(source,name),join(dir,name));}
}
for(const target of ['web','desktop','extension','firefox'])await copy(join(root,'dist',target),shared,join(root,'src'));
// The real desktop title bar is OS-owned; never render simulated caption buttons in the WebView.
const desktopIndex=join(root,'dist/desktop/index.html');
await copy(join(root,'dist','desktop'),['quick.html','quick.css','quick.js'],join(root,'src'));
await copyFile(join(repo,'native/desktop/release-control.js'),join(root,'dist/desktop/release-control.js'));
await writeFile(desktopIndex,(await readFile(desktopIndex,'utf8'))
  .replace('<div class="sidebar-bottom">','<div class="sidebar-bottom"><aih-release-control product="Lingua"></aih-release-control>')
  .replace('</body>','<script src="release-control.js"></script></body>').replace('<html lang="zh-CN">','<html lang="zh-CN" data-native="true">'));
const extension=(await readdir(join(root,'extension'))).filter(n=>/\.(html|css|js|json|svg|png)$/.test(n));
for(const target of ['extension','firefox'])await copy(join(root,'dist',target),extension,join(root,'extension'));
const quickHtml=await readFile(join(root,'src/quick.html'),'utf8');
const quickMarkup=quickHtml.match(/<main\b[\s\S]*?<\/main>/)?.[0];
if(!quickMarkup)throw Error('Missing quick surface markup');
const quickCss=await readFile(join(root,'src/quick.css'),'utf8');
const quickTypography=await readFile(join(root,'src/typography.css'),'utf8');
const sharedTokens=await readFile(join(root,'src/design-tokens.css'),'utf8');
const shadowCSS=(sharedTokens+'\n'+quickCss+'\n'+quickTypography.replace(/@font-face\{[^}]*\}/g,''))
 .replace(/:root(?:\.dark)?(?:\[data-motion=[^\]]+\])?/g,m=>m===':root'?':host':':host('+m.slice(5)+')')
 .replace(/html\[data-surface=quick\]/g,':host')
 .replace(/body\{/g,':host{')
 .replace(/"AIH Inter"/g,'"Lingua UI Latin"').replace(/"AIH CJK"/g,'"Lingua UI CJK"')
 +'\n:host{display:block;position:fixed;pointer-events:auto;box-sizing:border-box;padding:0;background:transparent;height:min(305px,calc(100vh - 24px));width:min(420px,calc(100vw - 24px));overflow:visible} :host(.expanded){height:min(365px,calc(100vh - 24px));width:min(480px,calc(100vw - 24px))} .floating{box-shadow:0 20px 54px #29244524,0 4px 12px #29244514} .popup-head{cursor:default}';
const sharedController=await readFile(join(root,'src/quick.js'),'utf8');
const selectionBundle='globalThis.LinguaSelectionAssets='+JSON.stringify({markup:quickMarkup,css:shadowCSS})+';\n'+sharedController;
for(const target of ['extension','firefox']){
  const path=join(root,'dist',target,'selection-ui.js');
  await writeFile(path,selectionBundle);execFileSync(process.execPath,['--check',path],{stdio:'inherit'});
}
const tokens=await readFile(join(root,'src/design-tokens.css'),'utf8');
for(const target of ['extension','firefox']){
  const path=join(root,'dist',target,'content.js');
  const source=await readFile(path,'utf8');
  if(!source.includes('/* LINGUA_DESIGN_TOKENS */'))throw new Error('Missing design-token injection point');
  await writeFile(path,source.replace('/* LINGUA_DESIGN_TOKENS */',tokens));
  execFileSync(process.execPath,['--check',path],{stdio:'inherit'});
}
const hash=createHash('sha256');
for(const name of [...shared,'quick.html','quick.css','quick.js'].sort()){hash.update(name);hash.update(await readFile(join(root,'src',name)));}
for(const name of extension.sort()){hash.update('extension/'+name);hash.update(await readFile(join(root,'extension',name)));}
const version=JSON.parse(await readFile(join(root,'package.json'),'utf8')).version;
const manifest=JSON.stringify({version,uiRevision:hash.digest('hex').slice(0,16)},null,2)+'\n';
for(const target of ['web','desktop','extension','firefox'])await writeFile(join(root,'dist',target,'build-info.json'),manifest);
const ffManifest=JSON.parse(await readFile(join(root,'dist/firefox/manifest.json'),'utf8'));
ffManifest.background={scripts:['inference.js','background.js']};
ffManifest.browser_specific_settings={gecko:{id:'lingua@aihome.local',strict_min_version:'128.0'}};
await writeFile(join(root,'dist/firefox/manifest.json'),JSON.stringify(ffManifest,null,2)+'\n');
if(publish){
  await copy(join(repo,'web/public/lingua'),shared,join(root,'src'));
  await writeFile(join(repo,'web/public/lingua/build-info.json'),manifest);
  if(await stat(join(repo,'web/dist')).then(s=>s.isDirectory()).catch(()=>false)){await copy(join(repo,'web/dist/lingua'),shared,join(root,'src'));await writeFile(join(repo,'web/dist/lingua/build-info.json'),manifest);}
}
console.log('Lingua bundles: dist/web, dist/desktop, dist/extension, dist/firefox'+(publish?' · Web resources published':''));
