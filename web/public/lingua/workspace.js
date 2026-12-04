/* One home for selection behavior and browser setup. No duplicated controls. */
(()=>{
 const t=window.LinguaTransport;
 const languages=['跟随默认语言','简体中文','繁體中文','English','日本語','한국어','Français','Deutsch','Español'];
 const targetCodes={'简体中文':'zh-Hans','繁體中文':'zh-Hant',English:'en','日本語':'ja','한국어':'ko','Français':'fr',Deutsch:'de','Español':'es'};
 let previewText='',previewResult='',previewStatus='选中下方示例文字，体验当前触发方式。',controller=null,previewEpoch=0,previewTimer=0;
 let advancedOpen=false,inventoryLoaded=false,browsers=[],setupStatus='',packagePath='',profileStatus='';
 const sample='Good design makes a complex experience feel simple.';
 const nativeStatus=()=>window.LinguaRuntime?.quickStatus()||{};
 function statusText(s){
   if(s.windowError)return s.windowError;
   if(s.shortcutError)return s.shortcutError;
   if(s.permission==='required')return (s.registered?'快捷键已注册 · ':'')+'需要辅助功能权限；剪贴板翻译仍可使用。';
   if(s.permission==='wayland')return 'Wayland 暂不支持全局选区；使用剪贴板翻译。';
   return s.registered?'系统快捷键已注册 · 选区读取仅在主动触发时执行。':'快捷键尚未注册或已停用。';
 }
 function updateNativeStatus(s){const el=$('nativeSelectionStatus');if(el)el.textContent=statusText(s);const button=document.querySelector('[data-workspace="permission"]');if(button)button.hidden=s.permission!=='required';}
 function nativePanel(){
   const s=nativeStatus();return '<section class="card settingcard native-selection-card"><div class="settingtitle"><h3>系统级划词</h3><p>其他应用中选中文字后，使用全局快捷键打开独立翻译浮窗。</p></div>'+
   tog('启用系统划词','关闭后注销系统快捷键，并停止浮窗请求。','nativeSelection')+
   row('全局快捷键','独立于浏览器快捷键。',button(S.shortcuts['划词翻译']||'设置快捷键',"go('shortcuts')",'edit'))+
   '<div class="native-permission"><p id="nativeSelectionStatus" class="muted small" role="status">'+esc(statusText(s))+'</p><div class="flex wrap"><button class="btn" data-workspace="permission" '+(s.permission==='required'?'':'hidden')+'>授权辅助功能</button><button class="btn" data-workspace="native-refresh">'+I('refresh',14)+' 检查状态</button><button class="btn primary" data-workspace="clipboard">'+I('copy',14)+' 翻译剪贴板</button></div></div></section>';
 }
 const selectedTarget=()=>S.config.selectionTarget==='跟随默认语言'?(S.config.target||'简体中文'):S.config.selectionTarget;
 function selectionView(){
   const c=S.config;
   const triggers=[['选中文字后显示按钮','mouse','划词后显示按钮','选中内容后，点击翻译按钮。'],['选中后自动翻译','spark','选中即翻译','在延迟结束后自动发送选区。'],['快捷键触发','keyboard','仅快捷键','不显示浮动按钮，按浏览器快捷键。']];
   return head('WORKSPACE / SELECTION','划词翻译','统一管理选区触发、翻译结果浮层与安全规则。',button('浏览器连接', "go('extension')",'plug'))+
   '<div class="card selection-summary"><div class="selection-icon">'+I('mouse',23)+'</div><div class="grow"><b>划词翻译</b><p class="muted small">'+(t.extension?'设置立即保存到当前扩展。':(t.native?'统一管理系统与浏览器划词偏好。':'通过浏览器扩展应用本机配置。'))+'</p></div>'+toggle('selection',c.selection)+'</div>'+
   '<div class="selection-layout"><div class="selection-settings">'+(t.native?nativePanel():'')+
   '<section class="card settingcard"><div class="settingtitle"><h3>浏览器触发方式</h3><p>只需要选择一种主要交互方式。</p></div><div class="trigger-list">'+triggers.map(([value,icon,title,desc],i)=>'<button class="trigger-choice '+(c.selectionTrigger===value?'selected':'')+'" data-workspace="trigger" data-index="'+i+'" aria-pressed="'+(c.selectionTrigger===value)+'">'+I(icon,18)+'<span class="grow"><b>'+title+'</b><small>'+desc+'</small></span><span class="trigger-dot"></span></button>').join('')+'</div>'+
   row('段落快捷翻译','按住 Ctrl 并左键点击正文段落，直接翻译鼠标命中的完整段落。','<span class="key">Ctrl + 左键</span>')+
   row('浏览器快捷键','默认 Ctrl + Shift + Y；可在浏览器快捷键管理中修改。', '<span class="key">Ctrl Shift Y</span>')+
   tog('右键翻译选区','独立于主要触发方式，右键菜单仍可使用。','selectionContext')+'</section>'+
   sc('翻译与浮层','语言及结果显示方式统一在这里设置。',sel('目标语言','仅影响划词，不改变网页整页翻译。','selectionTarget',languages)+sel('浮层位置','在选区附近避让屏幕边缘。','selectionPosition',['自动避让','优先上方','优先下方'])+tog('显示原文','在翻译卡片内保留原文。','selectionOriginal')+num('译文字号 (px)','只影响划词翻译浮层。','selectionFont',12,20)+tog('自动复制译文','默认关闭，启用后完成时尝试复制。','selectionCopy'))+
   '<details class="card selection-advanced" '+(advancedOpen?'open':'')+'><summary>'+I('settings',16)+'<b>高级设置</b><span class="muted small">延迟、长度、隐私</span>'+I('chevron',14)+'</summary><div class="advanced-body">'+num('触发延迟 (ms)','仅用于鼠标触发，减少拖动选区误触。','selectionDelay',0,2000,50)+num('最大选区字符数','超长选区明确提示，不自动发送。','selectionMax',100,20000,100)+row('隐私与网站排除','与网页翻译共用站点规则和敏感页面保护。','<button class="btn" data-workspace="rules">管理规则 '+I('arrow',13)+'</button>')+'</div></details>'+
   '</div><aside class="card selection-preview"><div class="selection-preview-head"><b>交互体验</b><span class="tag neutral">实际服务</span></div><div class="selection-paper"><span class="small muted">选中文字试试</span><p id="selectionSample" tabindex="0">'+sample+'</p><button class="btn" data-workspace="sample">'+I('translate',15)+' '+(controller?'取消翻译':'翻译示例')+'</button></div><div class="selection-result" aria-live="polite"><div class="selection-result-head"><span class="modelmark">'+I('translate',15)+'</span><b>划词翻译</b><span class="small muted">'+esc(selectedTarget())+'</span></div>'+(c.selectionOriginal&&previewText?'<div class="selection-original">'+esc(previewText)+'</div>':'')+'<div class="selection-output" style="font-size:'+Math.max(12,Math.min(20,Number(c.selectionFont)||14))+'px">'+esc(previewResult||previewStatus)+'</div><div class="selection-result-foot"><button class="btn" data-workspace="copy" '+(previewResult?'':'disabled')+'>复制</button><button class="btn" data-workspace="workbench" '+(previewText?'':'disabled')+'>工作台 '+I('arrow',13)+'</button></div></div><p class="muted small selection-note">体验区使用当前 API Key 与模型。未连接时请先配置。</p>'+
   (t.native?'<div class="selection-native"><b>独立原生浮窗</b><p class="muted small">使用全局快捷键或剪贴板翻译，不切换主工作台。</p><button class="btn" data-workspace="native-preview">'+I('layers',15)+' 体验原生浮窗</button></div>':'')+'</aside></div>';
 }
 const supportedGeneral=()=>sc('默认行为','所有网页共用的基础配置。',tog('启用扩展','关闭后停止网页和划词翻译。','enabled')+sel('默认目标语言','划词可在独立页面覆盖此设置。','target',languages.slice(1))+sel('网页翻译模式','仅影响整页翻译。','mode',['双语对照','仅译文','仅原文'])+tog('自动翻译网页','依据站点规则自动处理。','auto')+tog('悬浮网页按钮','在页面右下角显示整页翻译入口。','floating')+tog('网页右键菜单','整页翻译右键入口。','context'));
 const advanced=()=>sc('请求与性能','统一网络与缓存策略，AIH Server 负责持久化译文。',num('最大并发数','同时执行的请求上限。','concurrency',1,20)+num('请求超时 (s)','超时后停止。','timeout',5,300)+num('失败重试次数','仅重试可重试错误。','retries',0,5)+num('最大请求字符数','请求上限；划词同时受独立长度限制。','maxChars',500,40000,500)+tog('启用译文缓存','关闭后不读取或写入缓存。','cache')+num('缓存保留天数','本客户端上限；Server 可进一步缩短。','cacheDays',1,365))+sc('隐私','隐私窗口、密码和敏感页面默认受保护。',tog('敏感页面保护','排除登录、支付等页面。','privacy')+row('清除缓存','清除当前授权的 Server 缓存及本地请求缓存。',button('清除','clearCache()','trash')));
 function installPanel(){
  if(t.extension)return '<section class="card setup-card"><div class="setup-top"><div class="selection-icon">'+I('check',22)+'</div><div class="grow"><h3>扩展已加载</h3><p class="muted small">当前浏览器 · '+esc(chrome.runtime.getManifest().version)+'</p></div><button class="btn" data-workspace="connect">配置 API Key</button></div><div class="setup-line"><span>API Base URL</span><b>'+esc(t.endpoint()+'/v1')+'</b></div><div class="setup-line"><span>服务状态</span><b>'+ (window.LinguaRuntime?.isReady()?'已验证连接':'尚未验证')+'</b></div><div class="setup-import"><label for="pairingCode">从桌面导入配置</label><textarea id="pairingCode" class="field" placeholder="粘贴桌面复制的 Lingua 配置码"></textarea><div class="flex between"><span class="muted small" id="profileStatus" role="status">'+esc(profileStatus||'仅导入偏好和服务地址，不包含密钥。')+'</span><div class="flex wrap"><button class="btn" data-workspace="paste">从剪贴板应用</button><button class="btn primary" data-workspace="import">应用配置</button></div></div></div></section>';
  return '<section class="card setup-card"><div class="setup-top"><div class="selection-icon">'+I('globe',23)+'</div><div class="grow"><h3>安装浏览器扩展</h3><p class="muted small">Chrome / Edge / Firefox</p></div><button class="btn" data-workspace="detect" '+(t.native?'':'disabled')+'>'+I('refresh',14)+' 检测浏览器</button></div>'+
  (t.native?'<div class="browser-list">'+['chrome','edge','firefox'].map(id=>{const b=browsers.find(x=>x.id===id);return '<div class="browser-item"><div class="browser-symbol '+id+'">'+({chrome:'C',edge:'E',firefox:'F'})[id]+'</div><div class="grow"><b>'+({chrome:'Google Chrome',edge:'Microsoft Edge',firefox:'Firefox'})[id]+'</b><small>'+(b?(b.installed?'浏览器已检测到':'未检测到浏览器'):'尚未检测')+'</small></div><button class="btn" data-workspace="install" data-browser="'+id+'" '+(b&&!b.installed?'disabled':'')+'>准备安装</button></div>';}).join('')+'</div>':'<p class="muted small">请在桌面应用中准备扩展安装包，或使用项目构建产物。</p>')+
  '<p class="muted small" id="setupStatus" role="status">'+esc(setupStatus||'安装需要浏览器确认；不会修改浏览器安全策略或静默安装。')+'</p>'+(packagePath?'<div class="setup-path">'+esc(packagePath)+'</div>':'')+
  '<div class="setup-steps"><div><b>1</b><span>准备扩展并打开管理页</span></div><div><b>2</b><span>浏览器确认加载</span></div><div><b>3</b><span>粘贴配置码并连接</span></div></div><div class="setup-import"><div class="flex between"><div><b>应用当前配置</b><p class="muted small">一次导入语言、划词、站点规则和外观。</p></div><button class="btn primary" data-workspace="export">'+I('copy',14)+' 复制配置码</button></div><p class="muted small" id="profileStatus" role="status">'+esc(profileStatus||'在扩展的安装与连接页粘贴；API Key 需在扩展内单独配置。')+'</p></div></section>';
 }
 function extensionWorkspace(){
  if(S.extTab==='selection')S.extTab='general';
  return head('INTEGRATION / BROWSER','浏览器扩展','集中管理安装、服务连接与网页翻译配置。',button('划词设置',"go('selection')",'mouse'))+
   '<div class="tabs">'+extTabs.map(([id,l])=>'<button class="tab '+(S.extTab===id?'active':'')+'" data-lingua-click="set(\'extTab\',\''+id+'\');render()">'+l+'</button>').join('')+'</div>'+
   (S.extTab==='general'?'<div class="extension-setup-layout"><div>'+installPanel()+supportedGeneral()+'</div><aside class="card setup-aside"><b>配置中心</b><p class="muted small">划词行为仅在「划词翻译」中设置，网页翻译、输入框、字幕和站点规则在本页管理。</p><button class="btn" data-lingua-click="go(\'selection\')">'+I('mouse',15)+' 划词翻译 '+I('chevron',13)+'</button><div class="setup-line"><span>配置范围</span><b>'+(t.extension?'当前扩展':'待应用的配置')+'</b></div><p class="muted small">桌面与浏览器配置不会在后台悄悄互相覆盖。</p></aside></div>':
    '<div class="settings-grid"><div>'+(S.extTab==='advanced'?advanced():extBody().replace('原型不访问网页输入框。','敏感表单不会被自动发送。').replace('当前仅演示配置和视觉状态。','当前仅支持可访问的 HTML5 文本轨道。'))+'</div><aside class="card browser-preview"><div class="previewlabel"><b>网页效果预览</b><span class="tag neutral">示意</span></div><div id="preview"></div></aside></div>');
 }
 originalViews.selection=selectionView;originalViews.extension=extensionWorkspace;
 // Avoid duplicate editable selection controls in preview.
 const priorGo=go;
 go=function(p){if(page==='selection'&&p!=='selection'){clearTimeout(previewTimer);controller?.abort();}return priorGo(p);};
 const previousPreview=updatePreview;
 updatePreview=function(){previousPreview();const p=$('preview');if(p)p.querySelector('.popup-preview')?.remove();};
 // cfg is a const; changes are observed at event delegation instead.
 function updateSelection(){if(page==='selection')render();}
 function setStatus(id,message){const el=$(id);if(el)el.textContent=message;}
 async function preview(text){
  text=String(text||'').trim();if(!S.config.selection)return toast('请先启用划词翻译');
  if(!text)return toast('请选择文字');
  if(Array.from(text).length>Math.min(Number(S.config.selectionMax)||5000,Number(S.config.maxChars)||12000))return toast('选区过长，请使用文本翻译');
  controller?.abort();const c=new AbortController(),epoch=++previewEpoch;controller=c;
  previewText=text;previewResult='';previewStatus='正在翻译…';updateSelection();
  if(!window.LinguaRuntime?.isReady()){previewStatus='尚未连接翻译 API，请配置 API Key';controller=null;updateSelection();return;}
  let complete=false;
  try{
   await t.stream({text,source:'auto',target:targetCodes[selectedTarget()]||'zh-Hans',targetPolicy:'explicit',operation:'selection',cache:S.config.cache===true,cacheDays:Number(S.config.cacheDays)||7},c.signal,event=>{
    if(epoch!==previewEpoch||c.signal.aborted)return;
    if(event.type==='delta')previewResult+=String(event.content||'');
    if(event.type==='done'){previewResult=String(event.text||previewResult);complete=true;}
    if(event.type==='error')throw new Error(event.message||'翻译失败');
    const el=document.querySelector('.selection-output');if(el)el.textContent=previewResult||previewStatus;
   });
   if(!complete&&!c.signal.aborted)throw new Error('响应提前结束');if(c.signal.aborted)previewStatus='已取消';
   if(!c.signal.aborted&&epoch===previewEpoch&&S.config.selectionCopy&&previewResult)await copy(previewResult);
  }catch(e){if(epoch===previewEpoch){previewStatus=c.signal.aborted?'已取消':String(e.message||e);if(!previewResult)previewResult='';}}
  finally{if(epoch===previewEpoch){controller=null;updateSelection();}}
 }
 const fields=['enabled','auto','mode','target','floating','context','selection','selectionTrigger','selectionDelay','selectionMax','selectionTarget','selectionOriginal','selectionFont','selectionPosition','selectionContext','selectionCopy','input','inputTarget','inputConfirm','subtitle','subtitleMode','subtitleSize','position','style','color','fontSize','viewport','dynamic','skipCode','skipInput','skipSelectors','concurrency','timeout','retries','cache','cacheDays','maxChars','privacy'];
 function profile(){
  return {kind:'lingua-profile',version:1,endpoint:t.endpoint(),config:Object.fromEntries(fields.map(k=>[k,S.config[k]])),rules:S.rules,glossary:S.glossary,theme:S.theme,motion:motionChoice};
 }
 function parseProfile(raw){
  if(raw.length>200000)throw new Error('配置码过大');
  const v=JSON.parse(raw);if(v?.kind!=='lingua-profile'||v.version!==1||!v.config||typeof v.config!=='object')throw new Error('无效配置码');
  const endpoint=LinguaInference.normalize(v.endpoint);
  const config={...defaults.config};for(const k of fields){if(typeof v.config[k]===typeof defaults.config[k])config[k]=v.config[k];}
  const records=(key,keys)=>Array.isArray(v[key])?v[key].slice(0,500).filter(r=>r&&keys.every(k=>typeof r[k]===(k==='on'?'boolean':'string'))).map(r=>Object.fromEntries(keys.map(k=>[k,r[k]]))):[];
  return {endpoint,config,rules:records('rules',['site','action','mode','on']),glossary:records('glossary',['src','out','lang','on']),theme:['light','dark','system'].includes(v.theme)?v.theme:'light',motion:['system','full','reduced','off'].includes(v.motion)?v.motion:'system'};
 }
 async function action(e){
  const b=e.target.closest('[data-workspace]');if(!b||b.disabled)return;
  const key=b.dataset.workspace;try{
   if(key==='trigger'){cfg('selectionTrigger',['选中文字后显示按钮','选中后自动翻译','快捷键触发'][Number(b.dataset.index)]);render();}
   if(key==='sample'){if(controller){controller.abort();return;}await preview(previewText||sample);}
   if(key==='copy')await copy(previewResult);
   if(key==='workbench'){if(!previewText)return;src=previewText;out=previewResult;resultNote=previewResult?'划词译文':'等待翻译';go('translate');}
   if(key==='clipboard'){await window.LinguaRuntime.syncQuick();await t.invoke('quick_start');}
   if(key==='native-preview'){await window.LinguaRuntime.syncQuick();await t.invoke('quick_preview',{text:previewText||sample});}
   if(key==='permission'){await t.invoke('quick_permission');updateNativeStatus(await t.invoke('quick_capabilities'));}
   if(key==='native-refresh'){const result=await window.LinguaRuntime.syncQuick();if(result)updateNativeStatus(result);}
   if(key==='detect'){b.disabled=true;browsers=await t.invoke('browser_inventory');inventoryLoaded=true;setupStatus='检测完成。请选择浏览器准备安装。';render();}
   if(key==='install'){b.disabled=true;const result=await t.invoke('prepare_browser_extension',{browser:b.dataset.browser});packagePath=result.path;setupStatus=result.message;render();}
   if(key==='connect')window.LinguaRuntime.openConnection();
   if(key==='rules'){S.extTab='rules';go('extension');render();}
   if(key==='export'){const raw=JSON.stringify(profile());if(t.native)await t.invoke('clipboard_write',{text:raw});else await navigator.clipboard.writeText(raw);profileStatus='配置码已复制，请在扩展安装与连接页粘贴。';setStatus('profileStatus',profileStatus);}
   if((key==='import'||key==='paste')&&t.extension){
    if(key==='paste'){try{$('pairingCode').value=await navigator.clipboard.readText();}catch{throw new Error('浏览器未允许读取剪贴板，请手动粘贴配置码');}}
    const v=parseProfile($('pairingCode').value.trim());const old=await chrome.storage.local.get('linguaApiConnection');const same=old.linguaApiConnection?.endpoint===v.endpoint;
    if(!same)await t.connect(v.endpoint,'');else if(t.endpoint()!==v.endpoint)await t.init();
    S.config=v.config;S.rules=v.rules;S.glossary=v.glossary;S.theme=v.theme;motionChoice=v.motion;
    await chrome.storage.local.set({linguaPreferences:{config:S.config,rules:S.rules,glossary:S.glossary,theme:S.theme,motion:motionChoice}});
    persist();applyTheme();applyMotion();profileStatus='配置已应用'+(same?'，当前 API Key 保留。':'，请配置新的 API Key。');render();await window.LinguaRuntime.refresh(true);
   }
  }catch(err){toast(String(err.message||err));setupStatus=String(err.message||err);setStatus('setupStatus',setupStatus);setStatus('profileStatus',setupStatus);}
  finally{if(b.isConnected)b.disabled=false;}
 }
 document.addEventListener('click',action);
 document.addEventListener('toggle',e=>{if(e.target.matches?.('.selection-advanced'))advancedOpen=e.target.open;},true);
 document.addEventListener('click',e=>{if(page==='selection'&&e.target.closest('.selection-settings .switch,.selection-summary .switch')){if(!S.config.selection)controller?.abort();requestAnimationFrame(updateSelection);}});
 document.addEventListener('change',e=>{if(page==='selection'&&e.target.closest('.selection-settings'))requestAnimationFrame(updateSelection);});
 document.addEventListener('pointerup',e=>{
  if(page!=='selection'||!e.target.closest('#selectionSample'))return;
  clearTimeout(previewTimer);const text=String(getSelection()||'').trim();if(!text)return;
  if(S.config.selection&&S.config.selectionTrigger==='选中后自动翻译')previewTimer=setTimeout(()=>{if(page==='selection')void preview(text);},Math.max(0,Math.min(2000,Number(S.config.selectionDelay)||0)));
  else{previewText=text;previewStatus='已选中文字，点击翻译示例或使用浏览器快捷键。';const el=document.querySelector('.selection-output');if(el)el.textContent=previewStatus;}
 });
 document.addEventListener('keydown',e=>{if(page!=='selection')return;if(e.key==='Escape'&&controller){controller.abort();return;}if(e.ctrlKey&&e.shiftKey&&e.key.toLowerCase()==='y'&&!e.repeat){const text=String(getSelection()||'').trim();if(text&&e.target.closest('#selectionSample')){e.preventDefault();void preview(text);}}});
 if(t.native){
  window.addEventListener('focus',()=>{if(page==='selection')void t.invoke('quick_capabilities').then(updateNativeStatus).catch(()=>{});});
  const inventoryObserver=new MutationObserver(()=>{
    if(!inventoryLoaded&&page==='extension'&&S.extTab==='general'){
      inventoryLoaded=true;
      void t.invoke('browser_inventory').then(list=>{browsers=list;if(page==='extension'&&S.extTab==='general')render();}).catch(e=>{setupStatus=String(e.message||e);setStatus('setupStatus',setupStatus);});
    }
  });
  inventoryObserver.observe($('content'),{childList:true,subtree:true});
 }
 window.LinguaWorkspace={parseProfile,profile,updateNativeStatus};
})();
