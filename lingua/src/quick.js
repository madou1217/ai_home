/* Revision-based popup state; no selected text or credentials persisted. */
(()=>{
 const invoke=(cmd,args={})=>window.__TAURI__.core.invoke(cmd,args),$=id=>document.getElementById(id),surface=$('surface');
 const reduced=matchMedia('(prefers-reduced-motion: reduce)'),dark=matchMedia('(prefers-color-scheme: dark)');
 const labels={'zh-Hans':'简体中文','zh-Hant':'繁體中文',en:'English',ja:'日本語',ko:'한국어',fr:'Français',de:'Deutsch',es:'Español',ru:'Русский'};
 let state=null,timer=0,fetching=false,pending=false,closing=0,copyTimer=0;
 function appearance(){if(!state)return;document.documentElement.classList.toggle('dark',state.theme==='dark'||state.theme==='system'&&dark.matches);document.documentElement.dataset.motion=state.motion==='system'?(reduced.matches?'reduced':'full'):state.motion;}
 reduced.addEventListener('change',appearance);dark.addEventListener('change',appearance);
 function put(el,value){if(el.textContent!==value)el.textContent=value;}
 function apply(s){
  const changed=state?.revision!==s.revision;state=s;appearance();clearTimeout(timer);
  if(!s.visible){closing=0;surface.className='';return;}
  if(changed){closing=0;clearTimeout(copyTimer);put($('copy'),'复制');surface.className='steady';surface.style.removeProperty('opacity');}
  if(closing===s.revision)return;
  put($('target'),'自动检测 → '+(labels[s.target]||s.target));
  $('original').hidden=!s.original||!s.source;put($('original'),s.source||'');
  const active=['loading','streaming'].includes(s.status),result=$('result');
  result.style.fontSize=Math.max(12,Math.min(20,s.font||14))+'px';
  const nearBottom=result.scrollHeight-result.scrollTop-result.clientHeight<24;
  put(result,s.output||(active?'正在翻译…':s.status==='error'?'暂未取得译文':s.status==='cancelled'?'已停止':''));
  result.classList.toggle('empty',!s.output);if(nearBottom)result.scrollTop=result.scrollHeight;
  put($('message'),s.message||'');put($('status'),({loading:'正在连接',streaming:'正在翻译',done:'已完成',error:'请求失败',cancelled:'已停止'})[s.status]||'');
  $('dot').className=active?'busy':s.status;$('stop').hidden=!active;$('retry').hidden=active||!s.source||!['error','cancelled'].includes(s.status);
  $('copy').disabled=!s.output;$('workbench').disabled=!s.source;
  if(changed){const revision=s.revision;let shown=false;const present=()=>{if(shown||state?.revision!==revision||closing===revision)return;shown=true;invoke('quick_present',{revision}).then(()=>{if(state?.revision===revision&&closing!==revision){surface.className='enter';}}).catch(report);};requestAnimationFrame(present);setTimeout(present,160);}
  if(active)timer=setTimeout(refresh,65);
 }
 function report(e){put($('message'),String(e?.message||e));}
 async function refresh(){
  if(fetching){pending=true;return;}fetching=true;
  try{apply(await invoke('quick_snapshot'));}catch(e){report(e);}
  finally{fetching=false;if(pending){pending=false;queueMicrotask(refresh);}}
 }
 async function close(){if(!state?.visible||closing===state.revision)return;const revision=state.revision;closing=revision;clearTimeout(timer);
  // Cancel immediately; the visual exit is independent of network teardown.
  void invoke('quick_cancel',{revision}).catch(()=>{});
  const delay=document.documentElement.dataset.motion==='off'?0:document.documentElement.dataset.motion==='reduced'?80:120;
  surface.className='exit';if(delay)await new Promise(r=>setTimeout(r,delay));
  if(state?.revision===revision){try{await invoke('quick_hide',{revision});}catch(e){report(e);closing=0;surface.className='steady';}}
 }
 $('close').onclick=close;document.addEventListener('keydown',e=>{if(e.key==='Escape'){e.preventDefault();void close();}});
 $('stop').onclick=()=>invoke('quick_cancel',{revision:state.revision}).then(refresh).catch(report);
 $('retry').onclick=()=>invoke('quick_retry',{revision:state.revision}).catch(report);
 $('workbench').onclick=()=>invoke('quick_workbench',{revision:state.revision}).catch(report);
 $('copy').onclick=async()=>{const revision=state.revision;try{await invoke('clipboard_write',{text:state.output});if(state.revision!==revision)return;put($('copy'),'已复制');clearTimeout(copyTimer);copyTimer=setTimeout(()=>put($('copy'),'复制'),1000);}catch(e){report(e);}};
 window.LinguaQuick={refresh};void refresh();
})();
