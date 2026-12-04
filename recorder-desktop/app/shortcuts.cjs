const fs = require('node:fs/promises');
const path = require('node:path');
const { spawnSync } = require('node:child_process');
const { app, globalShortcut } = require('electron');

const commands = {
  capture: ['截屏工具', 'CommandOrControl+Alt+Shift+S'],
  record: ['录屏 / 停止', 'CommandOrControl+Alt+Shift+R'],
  audio: ['录音 / 停止', 'CommandOrControl+Alt+Shift+A'],
  color: ['取色', 'CommandOrControl+Alt+Shift+P']
};
const aliases = { cmd:'Command', command:'Command', meta:process.platform==='darwin'?'Command':'Super', ctrl:'Control', control:'Control', alt:'Alt', option:'Alt', shift:'Shift', win:'Super', super:'Super', commandorcontrol:process.platform==='darwin'?'Command':'Control' };
const order=['Control','Command','Super','Alt','Shift'];
function parse(value) {
  if (!value) return '';
  if (typeof value !== 'string') throw new Error('无效快捷键');
  const parts=value.toLowerCase().split('+').map(v=>v.trim());
  const key=parts.pop();
  const mods=parts.map(mod=>aliases[mod]);
  if ((!/^[a-z0-9]$|^f(?:[1-9]|1[0-9]|2[0-4])$|^space$/.test(key)) ||
      mods.some(m=>!m) || !mods.length || new Set(mods).size!==mods.length) throw new Error('请输入修饰键和字母、数字、空格或功能键');
  return [...order.filter(mod=>mods.includes(mod)),key==='space'?'Space':key.toUpperCase()].join('+');
}
async function configureShortcuts(win, handle) {
  const file=path.join(app.getPath('userData'),'shortcuts.json');
  let saved={};
  try { saved=JSON.parse(await fs.readFile(file,'utf8'))||{}; } catch {}
  const active=new Map(), failed=new Map();
  let writing=Promise.resolve();
  function activate(id, binding) {
    if (!binding) return;
    for (const [other,chord] of active) {
      if (other!==id && chord===binding) throw new Error('已用于「'+commands[other][0]+'」');
    }
    if (process.platform === 'darwin') {
      const probe = app.isPackaged ? path.join(process.resourcesPath,'shortcut-probe') : path.join(__dirname,'../out/dev/shortcut-probe');
      const result = spawnSync(probe,[binding],{timeout:3000});
      if (result.status === 1) throw new Error('系统或其他应用已占用此快捷键');
      if (result.status !== 0) throw new Error('当前系统无法验证此快捷键');
    }
    if (!globalShortcut.register(binding,()=>{
      if (win.isDestroyed()) return;
      if (win.isMinimized()) win.restore();
      win.show();win.focus();
      // The renderer needs a user gesture for a screen picker or eyedropper.
      void win.webContents.executeJavaScript('window.recorderShortcut('+JSON.stringify(id)+')',true).catch(()=>{});
    })) throw new Error('系统或其他应用已占用，或当前桌面不支持该组合键');
  }
  for (const [id,[,defaultValue]] of Object.entries(commands)) {
    try {
      const binding=parse(saved[id]??defaultValue);
      activate(id,binding);active.set(id,binding);
    } catch(error) { failed.set(id,error.message); }
  }
  function list() {
    return Object.entries(commands).map(([id,[label,def]])=>({
      id,label,key:saved[id]??parse(def),active:active.get(id)||'',error:failed.get(id)||''
    }));
  }
  async function change(id,value) {
    if (!Object.hasOwn(commands,id)) throw new Error('无效操作');
    const binding=parse(value),previous=active.get(id);
    if (binding!==previous) activate(id,binding);
    const next={...saved,[id]:binding};
    try {
      await fs.writeFile(file+'.tmp',JSON.stringify(next),{mode:0o600});
      await fs.rename(file+'.tmp',file);
    } catch(error) {
      if(binding && binding!==previous) globalShortcut.unregister(binding);
      throw error;
    }
    if(previous && previous!==binding)globalShortcut.unregister(previous);
    active.set(id,binding);saved=next;failed.delete(id);
    return list();
  }
  handle('shortcut-list',list);
  handle('shortcut-save',(id,value)=>{
    const result=writing.then(()=>change(id,value));
    writing=result.catch(()=>{});return result;
  });
  app.once('will-quit',()=>globalShortcut.unregisterAll());
}
module.exports={ configureShortcuts };
