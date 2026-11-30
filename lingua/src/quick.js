/* V4.1 interaction controller. The native request and window state remain authoritative. */
(()=>{
 function mount({root=document,appearanceRoot=document.documentElement,invoke,fontsReady=()=>window.LinguaFontsReady?.(),browser=false,onDispose=()=>{}}){
 const $=id=>root.getElementById(id),surface=$('surface'),life=new AbortController(),listen=(el,event,fn)=>el.addEventListener(event,fn,{signal:life.signal});
 let disposed=false;
 const reduced=matchMedia('(prefers-reduced-motion: reduce)'),dark=matchMedia('(prefers-color-scheme: dark)');
 const labels={auto:'自动检测','zh-Hans':'简体中文','zh-Hant':'繁體中文',en:'English',ja:'日本語',ko:'한국어',fr:'Français',de:'Deutsch',es:'Español',ru:'Русский'};
 const paths={chevron:'<path d="m6 9 6 6 6-6"/>',pin:'<path d="m9 3 6 0 0 5 3 4v2H6v-2l3-4zM12 14v7"/>',expand:'<path d="m8 4-4 0v4m12-4h4v4M4 16v4h4m12-4v4h-4"/>',collapse:'<path d="M4 8h4V4m12 4h-4V4M8 20v-4H4m12 4v-4h4"/>',close:'<path d="m6 6 12 12M18 6 6 18"/>',speak:'<path d="M3 9v6h4l5 4V5L7 9zm13-1a6 6 0 0 1 0 8m3-11a10 10 0 0 1 0 14"/>',check:'<path d="m5 12 4 4 10-10"/>',shield:'<path d="M12 3 4 6v6c0 5 8 9 8 9s8-4 8-9V6zM9 12l2 2 4-5"/>',settings:'<path d="M4 7h16M4 12h16M4 17h16M8 5v4m8 1v4m-5 1v4"/>',history:'<path d="M3 12a9 9 0 1 1 3 7M3 5v7h7m2-6v6l4 2"/>',network:'<path d="M3 9a15 15 0 0 1 18 0M6 12a10 10 0 0 1 12 0m-9 3a5 5 0 0 1 6 0M12 19h.01"/>'};
 const icon=name=>'<svg viewBox="0 0 24 24" aria-hidden="true">'+paths[name]+'</svg>';
 for(const name of ['pin','expand','close','speak','settings','history'])$(name).innerHTML=icon(name);
 let state=null,timer=0,fetching=false,pending=false,closing=-1,copyTimer=0,mode='both',menu=null,layoutBusy=false,opened=false;
 function appearance(){if(!state)return;appearanceRoot.classList.toggle('dark',state.theme==='dark'||state.theme==='system'&&dark.matches);appearanceRoot.dataset.motion=state.motion==='system'?(reduced.matches?'reduced':'full'):state.motion;}
 listen(reduced,'change',appearance);listen(dark,'change',appearance);
 function put(el,value){if(el.textContent!==value)el.textContent=value;}
 function label(el,value){if(el.dataset.label===value)return;el.dataset.label=value;el.replaceChildren(document.createTextNode(value));el.insertAdjacentHTML('beforeend',icon('chevron'));}
 function stopSpeech(){if('speechSynthesis'in window)speechSynthesis.cancel();}
 function render(){
  const s=state;if(!s?.visible)return;
  const busy=['loading','streaming'].includes(s.status),confirmation=s.status==='confirmation',failure=(s.status==='error'&&!s.output)||confirmation,permission=failure&&!s.source&&s.permission==='required';
  label($('from'),labels[s.from]||s.from||labels.auto);label($('to'),labels[s.target]||s.target);
  label($('model'),s.model||(s.defaultModel?'默认 · '+s.defaultModel:'请选择模型'));
  $('from').disabled=$('to').disabled=$('model').disabled=!s.source;
  surface.classList.toggle('expanded',!!s.expanded);$('advanced').inert=!s.expanded;
  $('expand').setAttribute('aria-expanded',String(!!s.expanded));$('expand').setAttribute('aria-label',s.expanded?'收起':'展开');$('expand').innerHTML=icon(s.expanded?'collapse':'expand');
  $('pin').classList.toggle('on',s.pinned);$('pin').setAttribute('aria-pressed',String(!!s.pinned));$('pin').title=s.pinned?'取消固定':'固定浮窗';
  $('original').hidden=!s.source||mode==='result';$('original').classList.toggle('only',mode==='source');put($('original'),s.source||'');
  const result=$('result'),content=$('content'),nearBottom=content.scrollHeight-content.scrollTop-content.clientHeight<24;
  result.hidden=mode==='source'||failure;result.style.fontSize=Math.max(12,Math.min(20,s.font||17))+'px';
  const display=s.output||(busy?(s.status==='loading'?'正在连接…':'等待首段译文…'):s.status==='cancelled'?'已停止':'');
  if(result.textContent!==display){
   if(s.output&&result.firstChild?.nodeType===3&&result.childNodes.length===1&&display.startsWith(result.textContent))result.firstChild.appendData(display.slice(result.textContent.length));
   else put(result,display);
  }
  result.classList.toggle('empty',!s.output);result.classList.toggle('streaming',busy&&!!s.output);if(nearBottom&&s.output)content.scrollTop=content.scrollHeight;
  $('error').hidden=!failure;
  if(failure){
   $('errorIcon').innerHTML=icon(permission?'shield':'network');put($('errorTitle'),confirmation?'确认目标语言':permission?'需要辅助功能权限':s.source?'暂时无法完成翻译':'无法读取选区');
   put($('errorBody'),s.message||'请重新触发翻译。');put($('recover'),confirmation?'仍然翻译':permission?'去授权':s.source?'重试':'翻译剪贴板');$('recover').hidden=confirmation&&!s.confirmOverride;put($('fallback'),confirmation?'保持原文':'翻译剪贴板');$('fallback').hidden=!permission&&!confirmation;
  }
  put($('message'),failure?'':s.message||'');
  put($('status'),({loading:'正在连接',streaming:'正在翻译',done:'已完成',error:'未完成',cancelled:'已停止',confirmation:'待确认'})[s.status]||'');
  $('dot').className='dot '+(busy?'busy':s.status);$('stop').hidden=!busy;$('retry').hidden=busy||!s.source||failure||!['error','cancelled'].includes(s.status);
  $('replace').hidden=!s.canReplace;$('replace').disabled=!s.output||busy;put($('replace'),s.replacementApplied?'撤回替换':'替换');$('settings').hidden=!s.canSettings;$('history').hidden=!s.canHistory;$('copy').disabled=busy||!s.output;$('speak').disabled=busy||!s.output||!('speechSynthesis'in window);
  root.querySelectorAll('[data-view]').forEach(b=>b.setAttribute('aria-pressed',String(b.dataset.view===mode)));
 }
 function apply(s){
  const changed=state?.revision!==s.revision,wasOpen=opened;state=s;appearance();clearTimeout(timer);
  if(!s.visible){opened=false;closing=-1;menuClose();stopSpeech();surface.className='floating';return;}
  if(changed){closing=-1;menuClose();stopSpeech();clearTimeout(copyTimer);put($('copy'),'复制译文');if(!wasOpen)mode=s.original?'both':'result';}
  if(closing===s.revision)return;
  opened=true;render();
  if(changed){const revision=s.revision;surface.classList.add('steady');{
    let shown=false;const present=()=>{if(disposed||shown||state?.revision!==revision||closing===revision)return;shown=true;invoke('quick_present',{revision}).then(()=>{if(state?.revision===revision&&closing!==revision&&!wasOpen){surface.classList.remove('steady','exit');surface.classList.add('enter');}}).catch(report);};void Promise.resolve(fontsReady()).then(()=>{requestAnimationFrame(present);setTimeout(present,160);});
  }surface.classList.remove('exit');}
  if(['loading','streaming'].includes(s.status))timer=setTimeout(refresh,50);
 }
 function report(e){if(!disposed)put($('message'),String(e?.message||e));}
 async function refresh(){
  if(disposed)return;if(fetching){pending=true;return;}fetching=true;
  try{const snapshot=await invoke('quick_snapshot');if(!disposed)apply(snapshot);}catch(e){report(e);if(opened)timer=setTimeout(refresh,300);}
  finally{fetching=false;if(pending){pending=false;queueMicrotask(refresh);}}
 }
 function command(cmd,args={}){if(disposed||!state)return Promise.resolve();return invoke(cmd,{revision:state.revision,...args}).then(refresh).catch(report);}
 async function close(){if(!state?.visible||closing===state.revision)return;const revision=state.revision;closing=revision;menuClose();stopSpeech();clearTimeout(timer);
  void invoke('quick_cancel',{revision}).catch(()=>{});
  const delay=appearanceRoot.dataset.motion==='off'?0:appearanceRoot.dataset.motion==='reduced'?80:120;
  surface.classList.remove('enter','steady');surface.classList.add('exit');if(delay)await new Promise(r=>setTimeout(r,delay));
  if(state?.revision===revision){try{await invoke('quick_hide',{revision});await refresh();}catch(e){report(e);closing=-1;surface.classList.remove('exit');surface.classList.add('steady');}}
 }
 function menuClose(focus=false){if(!menu)return;const {el,anchor}=menu;menu=null;el.remove();anchor.setAttribute('aria-expanded','false');anchor.removeAttribute('aria-controls');if(focus)anchor.focus({preventScroll:true});}
 function openMenu(anchor,options,current,onPick){
  if(menu?.anchor===anchor){menuClose(true);return;}menuClose();
  const el=document.createElement('div');el.className='menu';const input=document.createElement('input');input.placeholder=anchor===$('model')?'搜索模型…':'搜索语言…';input.setAttribute('aria-label','搜索选项');input.setAttribute('autocomplete','off');input.setAttribute('spellcheck','false');
  const list=document.createElement('div');list.className='menu-list';list.setAttribute('role','listbox');list.id='quick-options';el.append(input,list);
  function draw(){list.replaceChildren();for(const item of options.filter(x=>x.label.toLowerCase().includes(input.value.toLowerCase()))){const b=document.createElement('button');b.setAttribute('role','option');b.setAttribute('aria-selected',String(item.id===current));b.textContent=item.label;if(item.id===current)b.insertAdjacentHTML('beforeend',icon('check'));b.onclick=()=>{menuClose(true);onPick(item);};list.append(b);}if(!list.children.length){const p=document.createElement('div');p.className='menu-empty';p.textContent='没有匹配项';list.append(p);}}
  input.addEventListener('input',draw);draw();surface.append(el);
  const a=anchor.getBoundingClientRect(),p=surface.getBoundingClientRect(),below=p.bottom-a.bottom-8,above=a.top-p.top-8,up=below<130&&above>below;
  el.style.maxHeight=Math.max(72,up?above:below)+'px';el.style.width=Math.min(p.width-16,anchor===$('model')?320:216)+'px';el.style.left=Math.max(8,Math.min(p.width-el.offsetWidth-8,a.left-p.left))+'px';
  el.style.top=(up?Math.max(4,a.top-p.top-el.offsetHeight-4):a.bottom-p.top+4)+'px';menu={el,anchor};anchor.setAttribute('aria-expanded','true');anchor.setAttribute('aria-controls',list.id);input.focus();
  el.addEventListener('keydown',e=>{const all=[...list.querySelectorAll('button')],i=all.indexOf(root.activeElement);if(['ArrowDown','ArrowUp','Home','End'].includes(e.key)){e.preventDefault();all[e.key==='Home'?0:e.key==='End'?all.length-1:e.key==='ArrowDown'?Math.min(all.length-1,i+1):Math.max(0,i-1)]?.focus({preventScroll:false});}if(e.key==='Enter'&&root.activeElement===input){e.preventDefault();all[0]?.click();}if(e.key==='Tab')menuClose();});
 }
 const languageOptions=Object.entries(labels).map(([id,label])=>({id,label}));
 $('from').onclick=()=>openMenu($('from'),languageOptions,state.from,item=>command('quick_choose',{choice:{from:item.id}}));
 $('to').onclick=()=>openMenu($('to'),languageOptions.filter(x=>x.id!=='auto'),state.target,item=>command('quick_choose',{choice:{target:item.id}}));
 $('model').onclick=()=>{const options=[{id:'',label:state.defaultModel?'默认 · '+state.defaultModel:'默认模型',model:'',provider:''},...(state.models||[]).map(m=>({...m,id:JSON.stringify([m.model,m.provider]),label:m.model+(m.label?' · '+m.label:'')}))];openMenu($('model'),options,state.model?JSON.stringify([state.model,state.provider]):'',item=>command('quick_choose',{choice:{model:item.model,provider:item.provider}}));};
 $('pin').onclick=()=>command('quick_pin',{pinned:!state.pinned});
 $('expand').onclick=async()=>{if(layoutBusy||!state?.visible)return;layoutBusy=true;menuClose();const rev=state.revision,expanded=!state.expanded;try{if(!expanded){surface.classList.remove('expanded');$('advanced').inert=true;const ms=appearanceRoot.dataset.motion==='off'?0:appearanceRoot.dataset.motion==='reduced'?90:220;if(ms)await new Promise(r=>setTimeout(r,ms));}if(state.revision===rev)await command('quick_layout',{expanded});}finally{layoutBusy=false;}};
 if(!browser)listen($('drag'),'pointerdown',e=>{if(e.button===0&&!e.target.closest('button'))invoke('quick_drag').catch(report);});
 $('close').onclick=close;listen(browser?root:document,'keydown',e=>{if(e.key==='Escape'){e.preventDefault();e.stopPropagation();if(menu)menuClose(true);else void close();}});
 listen(root,'pointerdown',e=>{if(menu&&!menu.el.contains(e.target)&&!menu.anchor.contains(e.target))menuClose();});
 listen(window,'resize',()=>menuClose());
 listen(window,'blur',()=>menuClose());
 $('stop').onclick=()=>command('quick_cancel');$('retry').onclick=()=>command('quick_retry');
 $('recover').onclick=()=>{if(state.status==='confirmation')command('quick_override');else if(!state.source&&state.permission==='required')invoke('quick_authorize').catch(report);else if(state.source)command('quick_retry');else invoke('quick_clipboard').catch(report);};
 $('fallback').onclick=()=>{if(state.status==='confirmation')void close();else invoke('quick_clipboard').catch(report);};
 $('settings').onclick=()=>command('quick_settings');
 $('history').onclick=()=>openMenu($('history'),(state.history||[]).map((h,i)=>({id:String(i),label:h.label})),null,item=>command('quick_history',{index:Number(item.id)}));
 $('replace').onclick=()=>command('quick_replace');
 $('copy').onclick=async()=>{const revision=state.revision;try{await invoke('clipboard_write',{text:state.output});if(state.revision!==revision)return;put($('copy'),'已复制');clearTimeout(copyTimer);copyTimer=setTimeout(()=>put($('copy'),'复制译文'),1000);}catch(e){report(e);}};
 $('speak').onclick=()=>{try{stopSpeech();const u=new SpeechSynthesisUtterance(state.output);u.lang=({'zh-Hans':'zh-CN','zh-Hant':'zh-TW',ja:'ja-JP',en:'en-US',ko:'ko-KR'})[state.target]||state.target;u.onerror=()=>report('当前系统朗读服务不可用');speechSynthesis.speak(u);}catch(e){report(e);}};
 root.querySelectorAll('[data-view]').forEach(b=>b.onclick=()=>{mode=b.dataset.view;render();});
 function dispose(){if(disposed)return;disposed=true;life.abort();clearTimeout(timer);clearTimeout(copyTimer);menuClose();stopSpeech();onDispose();}
 void refresh();return {refresh,dispose,close};
 }
 globalThis.LinguaQuickSurface={mount};
 if(document.getElementById('surface')){const native=window.__TAURI__?.core||window.LinguaQuickNative;if(native)window.LinguaQuick=mount({invoke:(cmd,args={})=>native.invoke(cmd,args)});}
})();
