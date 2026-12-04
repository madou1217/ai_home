'use strict';

(() => {
  const transport = window.LinguaTransport;
  const actions = [
    ['workbench', '打开翻译工作台'], ['selection', '划词翻译'], ['image', '图片翻译'],
    ['clipboard', '剪贴板翻译'], ['toggle', '显示 / 隐藏窗口']
  ];
  const states = new Map();
  const attempted = new Map();
  let syncing = Promise.resolve();
  let browserCommands = [];
  const extension = globalThis.browser || globalThis.chrome;
  const oldDefaults = { '打开翻译工作台':'Ctrl+Shift+T', '划词翻译':'Alt+T', '图片翻译':'Alt+S', '剪贴板翻译':'Alt+V', '显示 / 隐藏窗口':'Ctrl+Shift+Space' };
  // Older versions stored example bindings which were never registered with the OS.
  if (!S.shortcutSchema) {
    const current = S.shortcuts || {};
    S.shortcuts = Object.fromEntries(actions.map(([, label]) => [label,
      current[label] && current[label] !== oldDefaults[label] ? current[label] : defaults.shortcuts[label]
    ]));
    S.shortcutSchema = 1;
    persist();
  }
  const aliases = {control:'Ctrl',ctrl:'Ctrl',alt:'Alt',option:'Alt',shift:'Shift',meta:'Super',cmd:'Super',command:'Super',super:'Super',win:'Super'};
  function canonical(value) {
    if (!value.trim()) return '';
    const parts = value.toLowerCase().split('+').map(p => p.trim());
    const key = parts.pop();
    const modifiers = parts.map(p => aliases[p]);
    if (!/^(?:[a-z0-9]|space|f(?:[1-9]|1[0-9]|2[0-4]))$/.test(key) || !modifiers.length ||
      modifiers.some(m => !m) || new Set(modifiers).size !== modifiers.length) throw Error('请输入修饰键和字母、数字、空格或功能键');
    return [...['Ctrl','Super','Alt','Shift'].filter(k => modifiers.includes(k)),key === 'space' ? 'Space' : key.toUpperCase()].join('+');
  }
  async function bind(id, chord) {
    if (id === 'selection') {
      if (S.config.selection && S.config.nativeSelection) {
        const result = await window.LinguaRuntime.syncQuick(chord);
        if (!result || result.shortcutError) throw Error(result?.shortcutError || '系统快捷键服务不可用');
      }
    } else {
      await transport.invoke('configure_workbench_key', {action:id,value:chord});
    }
    states.delete(id);
  }
  function draw() { if (page === 'shortcuts') render(); }
  function view() {
    const globalRows = actions.map(([id,label], i) => {
      const error = states.get(id);
      const selectionOff = id === 'selection' && !(S.config.selection && S.config.nativeSelection);
      const status = error || (selectionOff ? '系统划词已停用' : S.shortcuts[label] ? '系统全局' : '未设置');
      return row(esc(label),esc(status),'<div class="flex"><span class="key">'+esc(S.shortcuts[label]||'—')+'</span>'+ib('edit','editShortcut('+i+')','编辑快捷键')+'</div>');
    }).join('');
    const nativeRows = transport.native ? sc('全局快捷键','保存时会向系统注册组合键。',globalRows) : '';
    const extRows = browserCommands.map(c => row(esc(c.description || c.name), '浏览器扩展命令', '<span class="key">'+esc(c.shortcut || '未分配或有冲突')+'</span>')).join('');
    const browser = transport.extension ? sc('浏览器快捷键','在浏览器的扩展快捷键管理中更改。',extRows) : '';
    return head('INTEGRATION / SHORTCUTS','快捷键','')+nativeRows+browser+sc('工作台内快捷键','',row('快速操作','','<span class="key">Ctrl / ⌘ + K</span>')+row('开始翻译','','<span class="key">Ctrl / ⌘ + Enter</span>'));
  }
  window.editShortcut = i => {
    const [,label] = actions[i];
    modal('编辑快捷键','<label>'+esc(label)+'</label><input class="field" id="shortcutVal" value="'+esc(S.shortcuts[label]||'')+'" placeholder="Ctrl+Alt+Y"><p class="muted small" id="shortcutFeedback" role="status">按下组合键，留空可解除绑定。</p>',button('保存','saveShortcut('+i+')','check','primary'));
    const input = $('shortcutVal');input.focus();input.select();
    input.onkeydown = e => {
      if (['Escape','Tab','Backspace','Delete','Control','Shift','Alt','Meta'].includes(e.key)) return;
      if (!(e.altKey || e.shiftKey || e.ctrlKey || e.metaKey)) return;
      e.preventDefault(); e.stopPropagation();
      input.value = [e.ctrlKey && 'Ctrl',e.metaKey && 'Super',e.altKey && 'Alt',e.shiftKey && 'Shift',e.key===' '?'Space':e.key.toUpperCase()].filter(Boolean).join('+');
    };
  };
  window.saveShortcut = async i => {
    const [id,label] = actions[i], field = $('shortcutVal');
    if (!field || field.disabled) return;
    field.disabled=true;
    try {
      const chord=canonical(field.value);
      if (chord && actions.some(([other,name]) => other!==id && canonical(S.shortcuts[name] || '')===chord)) throw Error('此组合键已用于其他操作');
      await bind(id,chord);
      attempted.set(id,chord);
      S.shortcuts[label]=chord;
      persist();closeModal();draw();
    } catch (error) {
      const hint=$('shortcutFeedback'); if(hint) hint.textContent=String(error.message || error);
      field.disabled=false;field.focus();
    }
  };
  async function init() {
    if (transport.extension && extension?.commands?.getAll) {
      try { browserCommands = await extension.commands.getAll(); } catch {}
    }
    await syncPreferences();
    draw();
  }
  async function applyPreferences() {
    let changed = false;
    if (transport.native) {
      for (const [id,label] of actions) {
        if(id==='selection')continue;
        const value = S.shortcuts[label] || '';
        if (attempted.get(id) === value) continue;
        attempted.set(id,value);
        changed = true;
        try { await bind(id,canonical(value)); }
        catch(error) { states.set(id,String(error.message || error)); }
      }
    }
    if (changed) draw();
  }
  function syncPreferences() {
    syncing=syncing.then(applyPreferences,applyPreferences);
    return syncing;
  }
  window.LinguaKeys = {view, syncPreferences, updateSelection(status) {
    if (status?.shortcutError) states.set('selection',status.shortcutError);
    else states.delete('selection');
    draw();
  }};
  window.addEventListener('DOMContentLoaded',init,{once:true});
})();
