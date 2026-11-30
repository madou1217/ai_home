/* Production bindings for the shared Lingua V2 visual surface. */
(() => {
  const transport=window.LinguaTransport;
  let activeController=null, catalog=[], providers=[], ready=false, refreshing=null, saveTimerId, quickTimer, quickStatus=null;
  const quickTargets={'简体中文':'zh-Hans','繁體中文':'zh-Hant',English:'en','日本語':'ja','한국어':'ko','Français':'fr',Deutsch:'de','Español':'es'};
  async function syncQuick(){
    if(!transport.native)return null;
    const c=S.config,target=c.selectionTarget==='跟随默认语言'?c.target:c.selectionTarget;
    try{quickStatus=await transport.configureQuick({enabled:c.selection&&c.nativeSelection, target:quickTargets[target]||'zh-Hans',original:c.selectionOriginal,font:Number(c.selectionFont),motion:motionChoice,theme:S.theme,max:Math.min(Number(c.selectionMax)||5000,Number(c.maxChars)||12000),timeout:Number(c.timeout)||60,copy:c.selectionCopy,position:c.selectionPosition,models:catalog.map(p=>({model:p.model,provider:p.provider,label:p.label})),routes:actualRoutes(),glossary:S.glossary.filter(t=>t.on).map(t=>({source:t.src,target:t.out,targetCode:t.lang==='所有语言'?'all':quickTargets[t.lang?.split(' → ').at(-1)]||'unknown'}))});}
    catch(e){quickStatus={registered:false,shortcutError:String(e.message||e)};}
    if(page==='selection')window.LinguaWorkspace?.updateNativeStatus(quickStatus);return quickStatus;
  }
  async function receiveQuick(){const data=await transport.invoke('quick_take_workbench');if(!data)return;if(busy)cancel(false);src=String(data.source||'');out=String(data.output||'');resultNote=out?'划词译文':'等待翻译';if(page==='translate')render();else go('translate');}
  const languageCode=value=>({'zh-CN':'zh-Hans','zh-TW':'zh-Hant'})[value]||value;
  const displayCode=value=>({'zh-Hans':'zh-CN','zh-Hant':'zh-TW'})[value]||value;
  const selectedModel=()=>catalog.find(p=>p.name===S.model);
  const actualRoutes=()=>S.routes.map(name=>catalog.find(p=>p.name===name)).filter(Boolean).map((p,i)=>({id:'lingua-'+i,provider:'aih-gateway',model:p.model,modelProvider:p.provider,enabled:true,priority:i,operations:['selection','batch','page','replace']}));
  const connectionState=(label,online)=>{
    ready=online;const slot=document.querySelector('.service-mini');
    slot.innerHTML='<i class="dot '+(online?'':'gray')+'"></i><button class="textlink" data-lingua-click="openConnection()">'+esc(label)+'</button>';
  };
  function openConnection(){
    const isWeb=!transport.native&&!transport.extension;
    modal('连接 AIH Server','<label>服务地址</label><input id="serverAddress" class="field" type="url" value="'+esc(transport.endpoint())+'" '+(isWeb?'readonly':'')+'><label>管理密钥</label><input id="serverKey" type="password" class="field" autocomplete="new-password" placeholder="'+(transport.hasKey()?'已配置 · 留空保留':'输入服务管理密钥')+'"><p class="muted small">凭据仅用于当前服务，不包含在配置导出中。'+(transport.extension?'扩展密钥存于本机，不会同步。':'网页及桌面手动输入的密钥仅保留在当前会话。')+'</p><p class="muted small" id="connectionStatus" role="status"></p>',button('连接','saveConnection()','plug','primary'));
  }
  async function saveConnection(){
    const status=$('connectionStatus');
    try{
      const endpoint=$('serverAddress').value, key=$('serverKey').value;
      if(key||endpoint!==transport.endpoint()||!transport.hasKey()){if(busy)cancel(false);await transport.connect(endpoint,key);connectionState('正在连接…',false);}
      if(transport.native)await syncQuick();
      await refresh(true);
      if(ready){closeModal();toast('AIH Server 已连接');}
      else if(status)status.textContent='连接失败，请检查地址或密钥。';
    }catch(e){if(status)status.textContent=e.message;toast(e.message);}
  }
  async function refresh(show=false){
    const revision=transport.connectionRevision(), current=()=>revision===transport.connectionRevision();
    if(refreshing?.revision===revision){await refreshing.promise;if(show&&current()&&ready)toast('已读取 '+catalog.length+' 个模型');return;}
    if(!ready)connectionState('正在连接…',false);
    const task=(async()=>{
      try{
        const [models,serviceSettings,serviceProviders]=await Promise.all([transport.request('models'),transport.request('settings'),transport.request('providers')]);
        if(!current())return;
        catalog=(Array.isArray(models.models)?models.models:[]).filter(m=>m.id).map(m=>({
          name:JSON.stringify([m.id,m.provider||'']), label:m.providerLabel||m.provider||'AIH Gateway', model:m.id, provider:m.provider||'',type:'AIH Gateway',url:transport.endpoint(),on:true,
        }));
        providers=Array.isArray(serviceProviders.providers)?serviceProviders.providers:[];
        S.providers=catalog;
        if(!catalog.some(p=>p.name===S.model))S.model='auto';
        S.routes=S.routes.filter(n=>catalog.some(p=>p.name===n));
        if(!S.routes.length&&Array.isArray(serviceSettings.settings?.routes)){
          S.routes=serviceSettings.settings.routes.filter(r=>r.enabled!==false&&r.provider==='aih-gateway').sort((a,b)=>a.priority-b.priority).map(r=>catalog.find(p=>p.model===r.model&&(!r.modelProvider||r.modelProvider===p.provider))?.name).filter(Boolean);
        }
        connectionState('AIH Server 已连接',true);if(transport.native)void syncQuick();if(['translate','providers','extension','selection'].includes(page))render();
        if(show)toast('已读取 '+catalog.length+' 个模型');
      }catch(error){if(!current())return;connectionState('连接失败 · 点击配置',false);if(show)toast('连接失败：'+String(error?.message||error));if(['providers','extension','selection'].includes(page))render();}
    })();
    const job={revision,promise:task};refreshing=job;
    try{await task;}finally{if(refreshing===job)refreshing=null;}
  }
  function renderOutput(){
    const output=$('output');
    if(page!=='translate'||!output)return;
    output.textContent=out?(S.format==='双语对照'?src+'\n\n'+out:out):'';
    output.classList.toggle('streaming',busy);
    if($('resultNote'))$('resultNote').textContent=resultNote;
  }
  function cancel(refreshUI=true){
    translationId++;activeController?.abort();activeController=null;busy=false;resultNote='已取消翻译';
    if(refreshUI&&page==='translate'){render();toast('已停止，保留已生成译文');}
  }
  async function translate(){
    if(page!=='translate')return go('translate');
    if(busy)return cancel();
    const input=src.trim();
    if(!input)return toast('请输入需要翻译的内容');
    if(Array.from(input).length>40000)return toast('单次最多 40,000 字符，请拆分文档');
    if(!ready){openConnection();return;}
    const id=++translationId, controller=new AbortController();
    activeController=controller;busy=true;out='';resultNote='正在准备…';render();
    const from=S.source,to=S.target, model=selectedModel(), routes=actualRoutes();
    const glossary=S.glossary.filter(t=>t.on&&(t.lang==='所有语言'||t.lang===lname(from)+' → '+lname(to)||from==='auto'&&t.lang.endsWith(' → '+lname(to)))).map(t=>({source:t.src,target:t.out}));
    const req={text:src,source:languageCode(from),target:languageCode(to),targetPolicy:'explicit',operation:'selection',glossary,...(S.style==='商务正式'?{formality:'formal'}:{}),...(model?{model:model.model,provider:model.provider}:routes.length?{routes}:{} )};
    let completed=false,actualFrom=from,actualTo=to,frame=0,streamError=null;
    const repaint=()=>{if(frame)return;frame=requestAnimationFrame(()=>{frame=0;if(id===translationId)renderOutput();});};
    try{
      await transport.stream(req,controller.signal,event=>{
        if(id!==translationId||controller.signal.aborted)return;
        if(event.type==='start'){actualFrom=displayCode(event.from);actualTo=displayCode(event.to);resultNote='正在生成…';repaint();}
        else if(event.type==='delta'){out+=String(event.content||'');repaint();}
        else if(event.type==='done'){completed=true;out=String(event.text||out);resultNote='翻译完成';}
        else if(event.type==='error'){out=String(event.partialText||out);streamError=event.message||'翻译失败';}
      });
      if(id!==translationId)return;
      if(streamError)throw new Error(streamError);if(!completed)throw new Error('流式连接提前结束');
      if(S.config.history&&out.trim()){
        const now=Date.now();
        S.history=S.history.filter(h=>h.star||!h.timestamp||now-h.timestamp<=Number(S.config.historyDays||30)*86400000);
        S.history.unshift({src:req.text,out,from:lname(actualFrom),to:lname(actualTo),time:new Date(now).toLocaleString('zh-CN',{hour12:false}),timestamp:now,star:false});
        S.history=S.history.slice(0,1000);persist();
      }
      toast('翻译完成');
    }catch(error){
      if(id!==translationId)return;
      resultNote=controller.signal.aborted?'已停止':'翻译失败';
      if(!controller.signal.aborted)toast('翻译失败：'+String(error?.message||error));
    }finally{
      if(frame)cancelAnimationFrame(frame);
      if(id===translationId){busy=false;activeController=null;render();animateOnce($('resultNote'),'pop-feedback');}
    }
  }
  function routeLabel(name){const m=catalog.find(p=>p.name===name);return m?m.model+' · '+m.label:name;}
  originalViews.translate=()=>{
    const view=translateView().replace('p.name', 'p.name');
    return view.replace(/<select class="modelselect" aria-label="翻译模型"[^>]*>[\s\S]*?<\/select>/, '<select class="modelselect" aria-label="翻译模型" data-lingua-change="set(\'model\',this.value)">'+options([['auto','智能路由 · 自动选择'],...catalog.map(p=>[p.name,p.model+' · '+p.label])],S.model)+'</select>').replace('</div><span class="small muted">'+(out?out.length+' 字符':'')+'</span></div></div></div>','</div><span class="small muted">'+(out?out.length+' 字符':'')+'</span></div></div></div>');
  };
  originalViews.providers=()=>head('INTEGRATION / MODELS','模型服务','管理 AIH 翻译引擎、模型选择与优先级路由。','<div class="flex">'+button('刷新模型','refreshCatalog()','refresh')+button('连接服务','openConnection()','plug','primary')+'</div>')+
    '<p class="muted small" role="status">'+(ready?'已连接 · '+catalog.length+' 个可选模型':'尚未连接 AIH Server')+'</p>'+
    '<div class="provider-grid">'+(providers.map((p,i)=>'<div class="card provider"><div class="flex"><div class="providericon">'+esc(p.label?.[0]||'A')+'</div><div class="grow"><h3>'+esc(p.label||p.id)+'</h3><div class="small muted" style="margin-top:5px">'+esc(p.metadata?.accessLabel||p.id)+'</div></div><span class="tag '+(p.configured?'green':'neutral')+'">'+(p.configured?'已配置':'未配置')+'</span></div><p>'+esc(p.metadata?.accessDescription||'通过 AIH Server 管理此翻译服务。')+'</p><div class="foot"><span class="small muted">'+(p.executable?'支持执行':'不可执行')+'</span>'+button('配置服务','editServerProvider('+i+')','edit')+'</div></div>').join('')||'<div class="card empty">连接服务后加载实际翻译引擎。</div>')+'</div>'+
    '<div class="sectionhead"><h2>智能路由 · translate</h2><span class="tag neutral">本客户端优先级</span></div><div class="card rulelist">'+
    S.routes.map((n,i)=>'<div class="rule"><span class="tag neutral">'+String(i+1).padStart(2,'0')+'</span><div class="grow"><b>'+esc(routeLabel(n))+'</b></div><button class="iconbtn" title="上移" data-lingua-click="moveRoute('+i+',-1)" '+(i===0?'disabled':'')+'>↑</button><button class="iconbtn" title="下移" data-lingua-click="moveRoute('+i+',1)" '+(i===S.routes.length-1?'disabled':'')+'>↓</button>'+ib('trash','S.routes.splice('+i+',1);persist();render()','移除路由')+'</div>').join('')+
    '<div class="rule"><select class="field grow" id="routeAdd">'+options([['','选择模型…'],...catalog.filter(p=>!S.routes.includes(p.name)).map(p=>[p.name,p.model+' · '+p.label])])+'</select>'+button('加入路由','addRoute()','plus')+'</div></div><p class="muted small">未配置本地路由时使用 AIH Server 的默认路由。单独选择模型时优先使用所选模型。</p>';
  function editServerProvider(i){
    const p=providers[i];if(!p)return;
    const fields=(p.config?.fields||[]).map((name,j)=>{const def=p.config.fieldDefinitions?.[name]||{},secret=def.secret===true;return '<label>'+esc(def.label||name)+'</label><input class="field" id="serverProviderField'+j+'" type="'+(secret?'password':def.format==='url'?'url':'text')+'" value="'+esc(secret?'':p.values?.[name]||'')+'" placeholder="'+esc(secret&&p.secretConfigured?.[name]?'已设置，留空保留':def.placeholder||def.defaultValue||'')+'" autocomplete="off">';}).join('');
    modal('配置 '+(p.label||p.id),fields||'<p class="muted">该服务使用 AIH Server 的账号和模型路由，无需单独设置。</p>',button('保存','saveServerProvider('+i+')','check','primary'));
  }
  async function saveServerProvider(i){
    const p=providers[i];if(!p)return;
    const config={};(p.config?.fields||[]).forEach((name,j)=>{const val=$('serverProviderField'+j)?.value||'';if(val.trim())config[name]=val.trim();});
    try{const data=await transport.request('providers',{provider:p.id,config});providers=data.providers||providers;closeModal();render();toast('服务配置已保存');await refresh();}catch(e){toast('保存失败：'+e.message);}
  }
  function configChanged(){if(transport.native){clearTimeout(quickTimer);quickTimer=setTimeout(syncQuick,120);}if(transport.extension){clearTimeout(saveTimerId);saveTimerId=setTimeout(()=>chrome.storage.local.set({linguaPreferences:{config:S.config,rules:S.rules,glossary:S.glossary,theme:S.theme,motion:motionChoice}}).catch(()=>toast('保存扩展设置失败')),100);}}
  function openExtension(){go('extension');S.extTab='general';render();}
  function clearCache(){if(transport.extension)return chrome.runtime.sendMessage({type:'lingua:clear-cache'}).then(r=>{if(!r?.ok)throw new Error(r?.error||'清除失败');toast('译文缓存已清除')}).catch(e=>toast(e.message));toast('工作台不保存独立的请求缓存');}
  function downloadResult(){if(!out)return toast('暂无译文');const link=document.createElement('a'),url=URL.createObjectURL(new Blob([S.format==='双语对照'?src+'\n\n'+out:out],{type:'text/plain;charset=utf-8'}));link.href=url;link.download='lingua-translation.txt';link.click();setTimeout(()=>URL.revokeObjectURL(url),1500);}
  connectExtension=openExtension;
  const prevSettings=originalViews.settings;
  originalViews.settings=()=>prevSettings()+sc('服务连接','真实翻译请求通过 AIH Server。',row('服务状态',ready?'已连接':'未连接',button('连接服务','openConnection()','plug')));
  const oldView=originalViews.translate;
  originalViews.translate=()=>oldView().replace('<span class="key">Ctrl Enter</span>',button('导出译文','downloadResult()','download')+'<span class="key">Ctrl Enter</span>');
  const oldShowFile=showFile;
  showFile=async function(file){
    const isOCR=page==='ocr';
    if(!isOCR||!transport.native)return oldShowFile(file);
    if(!file||!file.type.startsWith('image/')||file.size>20*1024*1024)return toast('请选择 20 MB 内的图片');
    selectedFile=file;const target=$('filePreview'),url=URL.createObjectURL(file);
    target.innerHTML='<div class="card" style="padding:15px"><b>'+esc(file.name)+'</b><img alt="图片预览" style="display:block;max-width:100%;max-height:300px;margin:15px auto;border-radius:8px" src="'+url+'"><p class="muted small" id="ocrStatus">正在进行本地 OCR…</p><textarea id="manualOCR" class="field" style="width:100%;min-height:95px" placeholder="识别结果"></textarea><div style="margin-top:9px">'+button('送入工作台',"transferText($('manualOCR').value)",'arrow','primary')+'</div></div>';
    target.querySelector('img').addEventListener('load',()=>URL.revokeObjectURL(url),{once:true});
    try{const text=await transport.invoke('ocr_image',{bytes:Array.from(new Uint8Array(await file.arrayBuffer())),language:S.config.ocrLang||'自动检测'});if($('filePreview')!==target||selectedFile!==file)return;$('manualOCR').value=text;$('ocrStatus').textContent=text?'本地识别完成':'未识别到文本';}
    catch(error){if($('filePreview')===target&&selectedFile===file)$('ocrStatus').textContent='识别失败：'+String(error.message||error);}
  };
  const browserCopy=copy;
  copy=async function(text){if(!text)return toast('暂无可复制的文本');if(!transport.native)return browserCopy(text);try{await transport.invoke('clipboard_write',{text});toast('已复制');}catch(error){toast('复制失败：'+String(error.message||error));}};
  const oldRender=render;
  render=function(){
    oldRender();
    if(page==='extension'){
      const unsupported=new Set(['engine','source','dictionary','selectionPanel','inputTrigger','subtitleBatch','subtitleDelay','batch','contextAware','bridgeMode','bridge','proxy','logging','incognito']);
      document.querySelectorAll('.settingrow').forEach(row=>{
        const control=row.querySelector('[data-lingua-change],[data-lingua-click]');
        const match=control?.getAttribute('data-lingua-change')?.match(/cfg\('(\w+)'/)||control?.getAttribute('data-lingua-click')?.match(/cfg\('(\w+)'/);
        if(match&&unsupported.has(match[1])){control.disabled=true;if(!row.querySelector('small')?.textContent.includes('此版本暂未启用'))row.querySelector('small')?.append(' · 此版本暂未启用');}
      });
    }
    if(page==='settings')document.querySelectorAll('.settingrow').forEach(row=>{
      const control=row.querySelector('[data-lingua-click]');if(/cfg\('(autostart|tray)'/.test(control?.getAttribute('data-lingua-click')||'')){control.disabled=true;row.querySelector('small')?.append(' · 尚未实现系统注册');}
    });
  };
  if(transport.native){
    document.documentElement.dataset.native='true';
    platformChoice='auto';
    // Browser-only preview controls must not intercept any native window events.
    document.querySelector('.windowbar').hidden=true;
    $('windowRecovery').hidden=true;
    windowAction=()=>{};
  }
  let upgradeInProgress=false;
  async function prepareUpgrade(){
    if(!transport.native||upgradeInProgress)return;
    upgradeInProgress=true;
    try{
      // Keep drafts and completed/partial output; credentials are session-only.
      const draft={source:src,output:out,page,note:busy?'更新前已停止翻译':resultNote};
      localStorage.setItem('lingua-studio-v1',JSON.stringify(S));
      if(busy)cancel(false);
      await transport.invoke('finish_upgrade',{draft});
    }catch(error){upgradeInProgress=false;toast('更新交接失败：'+String(error?.message||error));}
  }
  async function boot(){
    try{await transport.init();if(transport.extension){const saved=await chrome.storage.local.get('linguaPreferences');const prefs=saved.linguaPreferences;if(prefs){S.config={...defaults.config,...prefs.config};S.rules=Array.isArray(prefs.rules)?prefs.rules:[];S.glossary=Array.isArray(prefs.glossary)?prefs.glossary:[];S.theme=prefs.theme||S.theme;motionChoice=prefs.motion||motionChoice;}}}catch(e){toast('初始化失败：'+e.message);}
    let firstPage=transport.extension?(location.hash==='#selection'?'selection':'extension'):'translate';
    if(transport.native){
      try{const draft=await transport.invoke('take_upgrade_draft');if(draft){
        src=typeof draft.source==='string'?draft.source:'';
        out=typeof draft.output==='string'?draft.output:'';
        resultNote=typeof draft.note==='string'?draft.note:'等待翻译';
        if(Object.hasOwn(names,draft.page))firstPage=draft.page;
      }}catch(e){toast('恢复工作区失败：'+String(e?.message||e));}
    }
    applyMotion();applyPlatform();applyTheme();go(firstPage);connectionState('正在连接…',false);
    if(transport.native){
      // Wait for the first actual layout and paint before presenting the window.
      let shown=false;const show=()=>{if(shown)return;shown=true;void transport.invoke('window_ready').catch(()=>{});};requestAnimationFrame(show);
      // Hidden WebViews may throttle requestAnimationFrame.
      setTimeout(show,250);
    }
    if(transport.native)void syncQuick();
    await refresh();
  }
  window.LinguaRuntime={translate,cancel,openConnection,saveConnection,refresh,editServerProvider,saveServerProvider,configChanged,openExtension,clearCache,downloadResult,persist:configChanged,prepareUpgrade,quickUnavailable:()=>toast("浮窗渲染超时，请重新触发或使用工作台"),syncQuick,quickStatus:()=>quickStatus,receiveQuick,isReady:()=>ready};
  if(transport.extension)chrome.storage.onChanged.addListener((changes,area)=>{if(area==='local'&&changes.linguaPreferences?.newValue){const p=changes.linguaPreferences.newValue;S.config={...defaults.config,...p.config};S.rules=Array.isArray(p.rules)?p.rules:[];S.glossary=Array.isArray(p.glossary)?p.glossary:[];if(['selection','extension'].includes(page))render();}});
  window.addEventListener('online',()=>{if(!ready)void refresh();});
  window.addEventListener('focus',()=>{if(!ready&&!refreshing)void refresh();});
  boot();
})();
