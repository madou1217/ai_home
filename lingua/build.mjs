import {mkdir,copyFile,readdir,readFile,writeFile,stat} from 'node:fs/promises';
import {resolve,dirname,join} from 'node:path';
import {fileURLToPath} from 'node:url';
import {execFileSync} from 'node:child_process';
const root=dirname(fileURLToPath(import.meta.url));
const repo=resolve(root,'..');
const shared=['index.html','studio.css','controls.css','workspace.css','interaction.css','typography.css','font-ready.js','fonts/Inter.woff2','fonts/NotoSansSC.woff2','fonts/Inter-OFL.txt','fonts/NotoSansSC-OFL.txt','studio.js','actions.js','inference.js','transport.js','runtime.js','workspace.js','select.js','icon.png'];
const publish=process.argv.includes('--publish-web');
async function copy(dir,files,source){
  await mkdir(dir,{recursive:true});
  for(const name of files){if(name.endsWith('.js'))execFileSync(process.execPath,['--check',join(source,name)],{stdio:'inherit'});await mkdir(dirname(join(dir,name)),{recursive:true});await copyFile(join(source,name),join(dir,name));}
}
for(const target of ['web','desktop','extension','firefox'])await copy(join(root,'dist',target),shared,join(root,'src'));
// The real desktop title bar is OS-owned; never render simulated caption buttons in the WebView.
const desktopIndex=join(root,'dist/desktop/index.html');
await copy(join(root,'dist','desktop'),['quick.html','quick.css','quick.js'],join(root,'src'));
await writeFile(desktopIndex,(await readFile(desktopIndex,'utf8')).replace('<html lang="zh-CN">','<html lang="zh-CN" data-native="true">'));
const extension=(await readdir(join(root,'extension'))).filter(n=>/\.(html|css|js|json|svg|png)$/.test(n));
for(const target of ['extension','firefox'])await copy(join(root,'dist',target),extension,join(root,'extension'));
const ffManifest=JSON.parse(await readFile(join(root,'dist/firefox/manifest.json'),'utf8'));
ffManifest.background={scripts:['inference.js','background.js']};
ffManifest.browser_specific_settings={gecko:{id:'lingua@aihome.local',strict_min_version:'128.0'}};
await writeFile(join(root,'dist/firefox/manifest.json'),JSON.stringify(ffManifest,null,2)+'\n');
if(publish){
  await copy(join(repo,'web/public/lingua'),shared,join(root,'src'));
  if(await stat(join(repo,'web/dist')).then(s=>s.isDirectory()).catch(()=>false))await copy(join(repo,'web/dist/lingua'),shared,join(root,'src'));
}
console.log('Lingua bundles: dist/web, dist/desktop, dist/extension, dist/firefox'+(publish?' · Web resources published':''));
