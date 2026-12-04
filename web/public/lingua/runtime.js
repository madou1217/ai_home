/* Production bindings for the shared Lingua V2 visual surface. */
(() => {
  const transport=window.LinguaTransport;
  let activeController=null, catalog=[], ready=false, serverSettings=null, refreshing=null, saveTimerId, quickTimer, quickStatus=null;
  const quickTargets={'简体中文':'zh-Hans','繁體中文':'zh-Hant',English:'en','日本語':'ja','한국어':'ko','Français':'fr',Deutsch:'de','Español':'es'};
  async function syncQuick(override){
    if(!transport.native)return null;
    const c=S.config,target=c.selectionTarget==='跟随默认语言'?c.target:c.selectionTarget;
    try{quickStatus=await transport.configureQuick({shortcut:typeof override==='string'?override:(S.shortcuts['划词翻译']??'Ctrl+Alt+Y'),enabled:c.selection&&c.nativeSelection, target:quickTargets[target]||'zh-Hans',original:c.selectionOriginal,font:Number(c.selectionFont),motion:motionChoice,theme:S.theme,max:Math.min(Number(c.selectionMax)||5000,Number(c.maxChars)||12000),timeout:Number(c.timeout)||60,copy:c.selectionCopy,position:c.selectionPosition,models:catalog.map(p=>({model:p.model,provider:p.provider,label:p.label})),routes:actualRoutes(),model:selectedModel()?.model||"",cache:c.cache===true,cacheDays:Number(c.cacheDays)||7,glossary:S.glossary.filter(t=>t.on).map(t=>({source:t.src,target:t.out,targetCode:t.lang==='所有语言'?'all':quickTargets[t.lang?.split(' → ').at(-1)]||'unknown'}))});}
    catch(e){quickStatus={registered:false,shortcutError:String(e.message||e)};}
    window.LinguaKeys?.updateSelection(quickStatus);if(page==='selection')window.LinguaWorkspace?.updateNativeStatus(quickStatus);return quickStatus;
  }
  const languageCode=value=>({'zh-CN':'zh-Hans','zh-TW':'zh-Hant'})[value]||value;
  const displayCode=value=>({'zh-Hans':'zh-CN','zh-Hant':'zh-TW'})[value]||value;
  const selectedModel=()=>catalog.find(p=>p.name===S.model);
  const defaultModel=()=>selectedModel()||S.routes.map(name=>catalog.find(p=>p.name===name)).find(Boolean)||catalog[0];
  const actualRoutes=()=>{if(transport.serverRouted())return [];const p=defaultModel();return p?[{model:p.model}]:[];};
  const connectionState=(label,online)=>{
    ready=online;const slot=document.querySelector('.service-mini');
    slot.innerHTML='<i class="dot '+(online?'':'gray')+'"></i><button class="textlink" data-lingua-click="openConnection()">'+esc(label)+'</button>';
  };
  function openConnection(){
    if(transport.managed()){
      modal('WebUI 授权连接','<div class="connection-form"><p>已复用当前管理中心授权，无需重复输入 API Key。</p><p class="muted small">自动模型使用 Server 已保存的翻译路由；推理凭据留在服务端。授权失效时请返回管理中心处理。</p><a class="btn" href="/ui/studio/translation">管理模型与 Provider</a><p id="connectionStatus" role="status" class="muted small"></p></div>',button('重新验证','refreshCatalog()','refresh','primary'));return;
    }
    const isWeb=!transport.native&&!transport.extension&&/^https?:$/.test(location.protocol);
    modal('连接翻译 API','<div class="connection-form"><label for="serverAddress">API Base URL</label><input id="serverAddress" class="field" type="url" value="'+esc(transport.endpoint()+'/v1')+'" '+(isWeb?'readonly':'')+'><label for="serverKey">API Key</label><input id="serverKey" type="password" class="field" autocomplete="off" placeholder="'+(transport.hasKey()?'已配置 · 留空保留':'输入普通 API Key')+'"><p class="muted small">使用普通推理 API Key，按其模型权限与额度调用。'+(transport.extension?'密钥仅保存在当前浏览器扩展本地。':isWeb?'密钥保留在当前浏览器标签页会话，刷新无需重填。':'密钥仅保留在当前会话。')+'</p><label for="routeMode">翻译路由</label><select class="field" id="routeMode">'+options([['auto','自动识别 AIH Server'],['direct','仅直连兼容 API']],transport.routeMode())+'</select><p class="muted small" id="connectionStatus" role="status"></p></div>',button('验证连接','saveConnection()','plug','primary'));
  }
  async function saveConnection(){
    const status=$('connectionStatus'),buttonEl=document.querySelector('#overlay [data-lingua-click="saveConnection()"]');
    if(buttonEl?.disabled)return;
    try{
      if(buttonEl){buttonEl.disabled=true;buttonEl.classList.add('is-loading');}
      const endpoint=LinguaInference.normalize($('serverAddress').value),key=$('serverKey').value.trim();
      if(!key&&(!transport.hasKey()||endpoint!==transport.endpoint()))throw Error('请输入当前服务的普通 API Key');
      const mode=$('routeMode')?.value||transport.routeMode();if(key||endpoint!==transport.endpoint()||mode!==transport.routeMode()){if(busy)cancel(false);await transport.connect(endpoint,key||undefined,mode);catalog=[];connectionState('正在连接…',false);}
      if(status)status.textContent='正在读取可用模型…';
      if(transport.native)await syncQuick();
      await refresh(true);
      if(ready){closeModal();toast('API 连接成功');}
      else if(status&&!status.textContent.startsWith('连接失败'))status.textContent='连接失败，请检查 API 地址或 API Key。';
    }catch(e){if(status)status.textContent=e.message;toast(e.message);}
    finally{if(buttonEl?.isConnected){buttonEl.disabled=false;buttonEl.classList.remove('is-loading');}}
  }
  async function refresh(show=false){
    const revision=transport.connectionRevision(), current=()=>revision===transport.connectionRevision();
    if(!transport.hasKey()){catalog=[];S.providers=[];connectionState('配置 API Key',false);if(transport.native)void syncQuick();if(['translate','providers','extension','selection'].includes(page))render();return;}
    if(refreshing?.revision===revision){await refreshing.promise;if(show&&current()&&ready)toast('已读取 '+catalog.length+' 个模型');return;}
    if(!ready)connectionState('正在连接…',false);
    const task=(async()=>{
      try{
        const models=await transport.request('models');
        if(!current())return;
        serverSettings=models.settings||null;
        catalog=(models.models||[]).map(m=>({name:JSON.stringify([m.id,m.provider||'']),label:m.providerLabel||'API',model:m.id,provider:m.provider||'',type:transport.managed()?'AIH Server':'OpenAI-compatible API',url:transport.endpoint(),on:true}));
        S.providers=catalog;
        // Migrate older provider-qualified model names by ID, not provider credentials.
        const remap=name=>{if(name==='auto')return 'auto';if(catalog.some(p=>p.name===name))return name;try{const id=JSON.parse(name)[0];return catalog.find(p=>p.model===id)?.name||'';}catch{return '';}};
        S.model=remap(S.model)||'auto';S.routes=[...new Set(S.routes.map(remap).filter(Boolean))];
        if(!catalog.length&&!transport.serverRouted())throw Error('API Key 没有可用的文本对话模型');
        await transport.setModel(transport.serverRouted()?(selectedModel()?.model||''):(defaultModel()?.model||''));
        if(!current())return;
        connectionState(transport.managed()?'WebUI 已授权':transport.serverRouted()?'AIH 路由已连接':'API 已连接',true);if(transport.native)void syncQuick();if(['translate','providers','extension','selection'].includes(page))render();
        if(show)toast('已读取 '+catalog.length+' 个可用模型');
      }catch(error){if(!current())return;catalog=[];S.providers=[];connectionState('连接失败 · 点击配置',false);if(transport.native)void syncQuick();const message='连接失败：'+String(error?.message||error);if($('connectionStatus'))$('connectionStatus').textContent=message;if(show)toast(message);if(['translate','providers','extension','selection'].includes(page))render();}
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
    const req={text:src,source:languageCode(from),target:languageCode(to),targetPolicy:'explicit',cache:S.config.cache===true,cacheDays:Number(S.config.cacheDays)||7,operation:transport.externalBatch()&&S.managedMode==='batch'?'batch':'selection',glossary,...(S.style==='商务正式'?{formality:'formal'}:{}),...(model?{model:model.model,provider:model.provider}:routes.length?{routes}:{} )};
    let completed=false,actualFrom=from,actualTo=to,frame=0,streamError=null;
    const repaint=()=>{if(frame)return;frame=requestAnimationFrame(()=>{frame=0;if(id===translationId)renderOutput();});};
    try{
      await transport.stream(req,controller.signal,event=>{
        if(id!==translationId||controller.signal.aborted)return;
        if(event.type==='start'){actualFrom=displayCode(event.from);actualTo=displayCode(event.to);resultNote=req.operation==='batch'?'正在等待完整译文…':'正在生成…';repaint();}
        else if(event.type==='delta'){out+=String(event.content||'');repaint();}
        else if(event.type==='done'){completed=true;out=String(event.text||out);resultNote=event.cached?'缓存命中':'翻译完成';}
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
      toast(resultNote);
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
    const modeControl=transport.externalBatch()?'<select class="field" aria-label="翻译方式" data-lingua-change="set(&#39;managedMode&#39;,this.value)">'+options([['stream','实时流式'],['batch','完整结果']],S.managedMode||'stream')+'</select>':'';

    return view.replace(/<select class="modelselect" aria-label="翻译模型"[^>]*>[\s\S]*?<\/select>/, '<select class="modelselect" aria-label="翻译模型" data-lingua-change="set(\'model\',this.value)">'+options([['auto',transport.serverRouted()?'Server 自动路由':defaultModel()?'默认 · '+defaultModel().model:'连接 API 后选择模型'],...catalog.map(p=>[p.name,p.model+' · '+p.label])],S.model)+'</select>'+modeControl).replace('</div><span class="small muted">'+(out?out.length+' 字符':'')+'</span></div></div></div>','</div><span class="small muted">'+(out?out.length+' 字符':'')+'</span></div></div></div>');
  };
  originalViews.providers=()=>transport.managed()?head('INTEGRATION / MODELS','模型与路由','复用当前 WebUI 授权，Provider 密钥留在 Server。','<a class="btn primary" href="/ui/studio/translation">管理服务商与路由</a>')+
    '<section class="card settingcard">'+row('连接','使用当前 WebUI 的授权会话，无需普通 API Key。','<span class="tag neutral">'+(ready?'已授权':'等待验证')+'</span>')+
    row('翻译方式','流式 Provider 实时显示增量；非流式 Provider 返回完整译文。完整结果模式不要求增量输出。','<select class="field" aria-label="翻译方式" data-lingua-change="set(&#39;managedMode&#39;,this.value)">'+options([['stream','实时流式'],['batch','完整结果']],S.managedMode||'stream')+'</select>')+
    row('服务端路由','自动模型使用已保存的路由；手动选择模型会覆盖自动路由。','<span class="muted">'+esc(String(serverSettings?.routes?.filter(r=>r.enabled).length||0))+' 条已启用</span>')+'</section>':
    head('INTEGRATION / MODELS','模型服务','使用普通 API Key 访问模型；服务商与账号配置由服务端管理。','<div class="flex">'+button('刷新模型','refreshCatalog()','refresh')+button('连接 API','openConnection()','plug','primary')+'</div>')+
    '<section class="card settingcard api-overview"><div class="settingtitle"><h3>推理连接</h3><p>OpenAI 兼容协议 · /v1/models · /v1/chat/completions</p></div>'+
    row('服务地址','当前 API Base URL','<span class="api-endpoint">'+esc(transport.endpoint()+'/v1')+'</span>')+
    row('认证状态',ready?'API Key 已验证 · '+catalog.length+' 个文本模型':transport.hasKey()?'尚未通过验证':'尚未配置 API Key',button(ready?'修改连接':'配置 API Key','openConnection()','plug'))+
    row('路由方式',transport.serverRouted()?'使用服务端保存的翻译路由，普通 API Key 权限仍生效。':'直连 OpenAI 兼容 API。','<span class="tag neutral">'+(transport.serverRouted()?'Server 路由':'直连')+'</span>')+
    row('默认翻译模型','当前客户端的文本与划词共用；浏览器扩展在自身配置中选择。','<select class="field" aria-label="默认翻译模型" data-lingua-change="set(\'model\',this.value)" '+(!ready?'disabled':'')+'>'+options([['auto',transport.serverRouted()?'Server 自动路由':defaultModel()?'默认 · '+defaultModel().model:'请先连接 API'],...catalog.map(p=>[p.name,p.model])],S.model)+'</select>')+'</section>'+
    '<div class="sectionhead"><h2>可用模型</h2><span class="tag neutral">'+catalog.length+' 项</span></div><div class="card rulelist model-catalog">'+
    (catalog.length?catalog.map(p=>'<div class="rule"><div class="grow"><b>'+esc(p.model)+'</b><small class="muted">'+esc(p.label)+'</small></div>'+(defaultModel()?.name===p.name?'<span class="tag neutral">当前模型</span>':'')+'</div>').join(''):'<div class="empty">连接 API 后显示当前密钥有权访问的模型。</div>')+'</div>';
  function configChanged(){window.LinguaKeys?.syncPreferences();if(ready)void transport.setModel(transport.serverRouted()?(selectedModel()?.model||''):(defaultModel()?.model||'')).catch(()=>toast('保存模型选择失败'));if(transport.native){clearTimeout(quickTimer);quickTimer=setTimeout(syncQuick,120);}if(transport.extension){clearTimeout(saveTimerId);saveTimerId=setTimeout(()=>chrome.storage.local.set({linguaPreferences:{config:S.config,rules:S.rules,glossary:S.glossary,theme:S.theme,motion:motionChoice}}).catch(()=>toast('保存扩展设置失败')),100);}}
  function openExtension(){go('extension');S.extTab='general';render();}
  async function clearCache(){
    try{
      if(transport.extension){const r=await chrome.runtime.sendMessage({type:'lingua:clear-cache'});if(!r?.ok)throw Error(r?.error||'清除失败');toast(r.serverCleared?'当前授权的 Server 缓存及本地缓存已清除':'扩展本地缓存已清除');return;}
      if(!transport.cacheSupported()){toast('当前服务没有统一持久化缓存');return;}
      await transport.serverCache(true);toast('当前授权的 Server 译文缓存已清除');
    }catch(e){toast('清除失败：'+String(e?.message||e));}
  }
  function downloadResult(){if(!out)return toast('暂无译文');const link=document.createElement('a'),url=URL.createObjectURL(new Blob([S.format==='双语对照'?src+'\n\n'+out:out],{type:'text/plain;charset=utf-8'}));link.href=url;link.download='lingua-translation.txt';link.click();setTimeout(()=>URL.revokeObjectURL(url),1500);}
  connectExtension=openExtension;
  const prevSettings=originalViews.settings;
  originalViews.settings=()=>prevSettings()+sc('服务连接',transport.managed()?'复用 WebUI 已授权服务。':'使用普通 API Key 调用标准推理接口。',row('服务连接',ready?'已连接':'未连接',button(transport.managed()?'查看授权':'配置 API Key','openConnection()','plug')))+sc('统一译文缓存',transport.cacheSupported()?'使用当前授权的 Server 持久化缓存，与同授权客户端共享。':'服务端缓存仅适用于支持 AIH 翻译协议的 Server。',tog('复用译文缓存','关闭后本客户端不读取或写入译文缓存。','cache')+num('缓存保留天数','本客户端上限，Server 可进一步缩短。','cacheDays',1,365)+row('清除缓存','清除当前授权的 Server 缓存；扩展同时清除本地缓存。',button('清除','clearCache()','trash')));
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
    try {
      const policy=S.config.ocrPolicy;
      const mode=({'自动选择':'auto','多引擎校对':'verify'})[policy]||policy||'auto';
      const report=await transport.invoke('ocr_report',{bytes:Array.from(new Uint8Array(await file.arrayBuffer())),language:S.config.ocrLang||'自动检测',mode});
      if($('filePreview')!==target||selectedFile!==file)return;
      const field=$('manualOCR'), status=$('ocrStatus');
      field.value=report.text;
      const agreement={agree:'各引擎逐字一致',review:'识别结果有分歧，请核对原图',single:'单引擎结果'};
      status.textContent=report.provider+' · '+agreement[report.agreement];
      for(const candidate of report.candidates){
        if(report.agreement!=='review')break;
        const details=document.createElement('details'),summary=document.createElement('summary'),pre=document.createElement('pre');
        summary.textContent=candidate.provider;pre.textContent=candidate.text;pre.style.whiteSpace='pre-wrap';
        const choose=document.createElement('button');choose.className='btn';choose.textContent='采用此结果';
        choose.onclick=()=>{field.value=candidate.text;status.textContent='已选择 '+candidate.provider;};
        details.append(summary,pre,choose);field.before(details);
      }
      if(report.unavailable.length){
        const details=document.createElement('details'),summary=document.createElement('summary');
        summary.textContent='其他引擎状态';details.append(summary,document.createTextNode(report.unavailable.join('；')));field.before(details);
      }
    }
    catch(error){if($('filePreview')===target&&selectedFile===file)$('ocrStatus').textContent='识别失败：'+String(error.message||error);}
  };
  document.addEventListener('paste',event=>{
    if(page!=='ocr'||event.defaultPrevented)return;
    const image=Array.from(event.clipboardData?.files||[]).find(file=>file.type.startsWith('image/'));
    if(image){event.preventDefault();void showFile(image);}
  });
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
  if(!transport.native){document.documentElement.dataset.browser='true';}
  if(transport.native){
    document.documentElement.dataset.native='true';
    platformChoice='auto';
    // Browser-only preview controls must not intercept any native window events.
    document.querySelector('.windowbar')?.remove();
    $('windowRecovery')?.remove();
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
    if(transport.managed()){S.model='auto';S.routes=[];}
    let firstPage=transport.extension?(location.hash==='#selection'?'selection':location.hash==='#translate'?'translate':'extension'):location.hash==='#extension'?'extension':'translate';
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
      let shown=false;const show=()=>{if(shown)return;shown=true;void transport.invoke('window_ready').then(()=>window.LinguaImages?.check()).catch(()=>{});};await (window.LinguaFontsReady?.()||Promise.resolve());requestAnimationFrame(show);
      // Hidden WebViews may throttle requestAnimationFrame.
      setTimeout(show,250);
    }
    if(transport.native)void syncQuick();
    await refresh();
  }
  if(transport.web){window.addEventListener('storage',e=>{if(['aih:control-plane-profiles:v1','aih:active-control-plane-profile:v1'].includes(e.key)){if(busy)cancel(false);void transport.init().then(()=>{catalog=[];S.model='auto';connectionState('正在连接…',false);return refresh();});}});}
  window.LinguaRuntime={translate,cancel,openConnection,saveConnection,refresh,configChanged,openExtension,clearCache,downloadResult,persist:configChanged,prepareUpgrade,quickUnavailable:()=>toast("浮窗渲染超时，请重新触发或使用工作台"),syncQuick,quickStatus:()=>quickStatus,isReady:()=>ready};
  if(transport.extension)chrome.storage.onChanged.addListener((changes,area)=>{if(area==='local'&&changes.linguaPreferences?.newValue){const p=changes.linguaPreferences.newValue;S.config={...defaults.config,...p.config};S.rules=Array.isArray(p.rules)?p.rules:[];S.glossary=Array.isArray(p.glossary)?p.glossary:[];if(['selection','extension'].includes(page))render();}});
  window.addEventListener('online',()=>{if(!ready)void refresh();});
  window.addEventListener('focus',()=>{if(!ready&&!refreshing)void refresh();});
  boot();
})();
