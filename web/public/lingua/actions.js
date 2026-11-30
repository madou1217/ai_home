/* CSP-safe event delegation. Only known operations are executable; no eval/Function. */
(() => {
  const direct = {newText,swapLang,translateNow,favoriteCurrent,command,toggleTheme,restoreWindow,closeModal,exportConfig,connectExtension,addRoute,clearHistory,resetAll};
  const indexed = {loadHistory,starHistory,editRule,saveRule,removeRule,editTerm,saveTerm,editShortcut,saveShortcut,editProvider,saveProvider,testProvider,removeProvider,deleteProvider};
  function dispatch(action, el, event) {
    let m;
    if ((m=/^(\w+)\(\)$/.exec(action)) && Object.hasOwn(direct,m[1])) return (window[m[1]]||direct[m[1]])();
    if ((m=/^(\w+)\((-?\d+)\)$/.exec(action)) && Object.hasOwn(indexed,m[1])) return (window[m[1]]||indexed[m[1]])(Number(m[2]));
    if ((m=/^go\('(\w+)'\)$/.exec(action))) return go(m[1]);
    if ((m=/^closeModal\(\);go\('(\w+)'\)$/.exec(action))) {closeModal();return go(m[1]);}
    if ((m=/^windowAction\('(min|max|close)'\)$/.exec(action))) return windowAction(m[1]);
    if ((m=/^(changePlatform|changeMotion)\(this.value\)$/.exec(action))) return (m[1]==='changePlatform'?changePlatform:changeMotion)(el.value);
    if ((m=/^set\('(format|extTab)','([^']+)'\);render\(\)$/.exec(action))) {set(m[1],m[2]);return render();}
    if ((m=/^set\('(style|source|target|model|prompt|theme)',this.value\)(;applyTheme\(\))?$/.exec(action))) {
      if (busy && ['source','target','model'].includes(m[1])) cancelTranslation(false);
      set(m[1],el.value);if(m[1]==='theme')applyTheme();if(['source','target','model'].includes(m[1]))render();return;
    }
    if (action.startsWith('src=this.value;')) {src=el.value;$('count').textContent=Array.from(src).length+' 字符';if(busy)cancelTranslation();return;}
    if (action==='searchHistory=this.value;renderHistoryList()'){searchHistory=el.value;return renderHistoryList();}
    if (action==='filterCommand(this.value)')return filterCommand(el.value);
    if ((m=/^historyFilter='(全部|已收藏)';render\(\)$/.exec(action))) {historyFilter=m[1];return render();}
    if ((m=/^if\(event.key==='Enter'\)loadHistory\((\d+)\)$/.exec(action))) {if(event.key==='Enter')return loadHistory(+m[1]);return;}
    if ((m=/^event.stopPropagation\(\);starHistory\((\d+)\)$/.exec(action))) {event.stopPropagation();return starHistory(+m[1]);}
    if ((m=/^cfg\('(\w+)',!S.config\['\w+'\]\);/.exec(action)) && Object.hasOwn(defaults.config,m[1])) {
      cfg(m[1],!S.config[m[1]]);el.classList.toggle('on',S.config[m[1]]);el.setAttribute('aria-checked',String(S.config[m[1]]));return window.LinguaRuntime?.configChanged();
    }
    if ((m=/^cfg\('(\w+)',this.value\)(;render\(\))?$/.exec(action)) && Object.hasOwn(defaults.config,m[1])) {cfg(m[1],el.value);if(m[2])render();return window.LinguaRuntime?.configChanged();}
    if ((m=/^this.value=Math.min\((\d+),Math.max\((\d+),Number\(this.value\)\|\|\d+\)\);cfg\('(\w+)',Number\(this.value\)\)$/.exec(action))&&Object.hasOwn(defaults.config,m[3])) {
      el.value=String(Math.min(+m[1],Math.max(+m[2],Number(el.value)||+m[2])));cfg(m[3],Number(el.value));return window.LinguaRuntime?.configChanged();
    }
    if (action==="cfg('mode',S.config.mode==='仅原文'?'双语对照':'仅原文');render()"){cfg('mode',S.config.mode==='仅原文'?'双语对照':'仅原文');render();return window.LinguaRuntime?.configChanged();}
    if ((m=/^S\.(rules|providers|glossary)\[(\d+)\]\.on=/.exec(action))) {const v=S[m[1]][+m[2]];if(v){v.on=!v.on;persist();render();window.LinguaRuntime?.configChanged();}return;}
    if ((m=/^S\.(rules|routes|glossary)\.splice\((\d+),1\);persist\(\);(closeModal\(\);)?render\(\)(;toast\('已删除'\))?$/.exec(action))) {S[m[1]].splice(+m[2],1);persist();if(m[3])closeModal();render();window.LinguaRuntime?.configChanged();if(m[4])toast('已删除');return;}
    if ((m=/^moveRoute\((\d+),(-?1)\)$/.exec(action)))return moveRoute(+m[1],+m[2]);
    if ((m=/^copy\((src|out)\)$/.exec(action)))return copy(m[1]==='src'?src:out);
    if ((m=/^speak\((src|out),S\.(source|target)\)$/.exec(action)))return speak(m[1]==='src'?src:out,S[m[2]]);
    if ((m=/^\$\('(uploadInput|importFile)'\)\.click\(\)$/.exec(action)))return $(m[1])?.click();
    if (action==="$('filePreview').innerHTML=''"){$('filePreview').replaceChildren();return;}
    if ((m=/^transferText\(\$\('(manualOCR|fileText)'\)\.value\)$/.exec(action)))return transferText($(m[1]).value);
    if (action==="confirmAction('清空所有历史记录？','clearHistory()')")return confirmAction('清空所有历史记录？','clearHistory()');
    if (action==="confirmAction('恢复所有默认配置？','resetAll()')")return confirmAction('恢复所有默认配置？','resetAll()');
    if (action==="set('shortcuts',clone(defaults.shortcuts));render();toast('已恢复默认')"){set('shortcuts',clone(defaults.shortcuts));render();return toast('已恢复默认');}
    if (action==="set('prompt',defaults.prompt);render();toast('已恢复默认')"){set('prompt',defaults.prompt);render();return toast('已恢复默认');}
    if (action==="modal('动效预览','<p class=muted>打开和关闭均有缓动过渡。</p>')")return modal('动效预览','<p class=muted>打开和关闭均有缓动过渡。</p>');
    if (action==="toast('操作成功 · 动效预览')")return toast('操作成功 · 动效预览');
    if (action==="animateOnce($('motionTarget'),'run')")return animateOnce($('motionTarget'),'run');
    if (action==='openConnection()')return window.LinguaRuntime.openConnection();
    if (action==='saveConnection()')return window.LinguaRuntime.saveConnection();
    if (action==='refreshCatalog()')return window.LinguaRuntime.refresh(true);
    if (action==='clearCache()')return window.LinguaRuntime.clearCache();
    if (action==='openExtension()')return window.LinguaRuntime.openExtension();
    if (action==='downloadResult()')return window.LinguaRuntime.downloadResult();
    if (action==='closeModal();render()'){closeModal();return render();}
    if ((m=/^saveServerProvider\((\d+)\)$/.exec(action)))return window.LinguaRuntime.saveServerProvider(+m[1]);
    if ((m=/^editServerProvider\((\d+)\)$/.exec(action)))return window.LinguaRuntime.editServerProvider(+m[1]);
    if (action==='saveRule(-1)'||action.startsWith('saveRule('))return;
    console.warn('Unbound Lingua action:',action);
  }
  for(const type of ['click','change','input','keydown']) document.addEventListener(type,event=>{
    const el=event.target.closest?.('[data-lingua-'+type+']');if(!el||el.disabled)return;
    const action=el.getAttribute('data-lingua-'+type);
    try {Promise.resolve(dispatch(action,el,event)).catch(error=>toast(error.message||'操作失败'));}
    catch(error){toast(error.message||'操作失败');}
  });
})();
