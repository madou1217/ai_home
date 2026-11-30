/* Independent MV3 runtime. No historical extension code or shared credential injection. */
if(typeof importScripts==='function')importScripts('inference.js');
const inference=globalThis.LinguaInference;
const api=globalThis.chrome||globalThis.browser;
const defaults={enabled:true,auto:false,mode:'双语对照',target:'简体中文',floating:true,context:true,selection:true,selectionTrigger:'选中文字后显示按钮',selectionDelay:300,selectionMax:5000,selectionTarget:'跟随默认语言',selectionOriginal:true,selectionFont:17,selectionPosition:'自动避让',selectionContext:true,selectionCopy:false,input:false,inputTarget:'English',inputConfirm:true,subtitle:false,subtitleMode:'双语字幕',subtitleSize:'中',position:'段落下方',style:'左侧细线',color:'#465ce5',fontSize:100,viewport:true,dynamic:true,skipCode:true,skipInput:true,skipSelectors:'pre, code, [contenteditable], .notranslate',concurrency:3,timeout:60,retries:2,cache:true,cacheDays:7,maxChars:12000,privacy:true};
const lang={'简体中文':'zh-Hans','繁體中文':'zh-Hant','English':'en','日本語':'ja','한국어':'ko','Français':'fr','Deutsch':'de','Español':'es'};
const active=new Map(),queue=[],memory=new Map();let inFlight=0,cacheBytes=0;
const local=api.storage.local;
if(local.setAccessLevel) void local.setAccessLevel({accessLevel:'TRUSTED_CONTEXTS'}).catch(()=>{});
async function preferences(){const {linguaPreferences:p}=await local.get('linguaPreferences');return {theme:['light','dark','system'].includes(p?.theme)?p.theme:'system',motion:['system','full','reduced','off'].includes(p?.motion)?p.motion:'system',config:{...defaults,...p?.config},rules:Array.isArray(p?.rules)?p.rules:[],glossary:Array.isArray(p?.glossary)?p.glossary:[]};}
function matchingRule(rules,url){
  let host;try{host=new URL(url).hostname.toLowerCase();}catch{return null;}
  return rules.filter(r=>r.on&&typeof r.site==='string').sort((a,b)=>Number(b.action==='从不翻译')-Number(a.action==='从不翻译')||Number(!b.site.startsWith('*.'))-Number(!a.site.startsWith('*.'))).find(r=>r.site.startsWith('*.')?host.endsWith('.'+r.site.slice(2).toLowerCase()):host===r.site.toLowerCase())||null;
}
function protectedPage(url){
  try{const u=new URL(url);return !/^https?:$/.test(u.protocol)||/(^|[./_-])(bank|banking|payment|payments|checkout|signin|login|auth|oauth|password|wallet)([./_-]|$)/i.test(u.hostname+u.pathname);}
  catch{return true;}
}
function validateConnection(c){
  if(!c?.endpoint||!c.apiKey)throw new Error('请在 Lingua 设置中配置普通 API Key');
  return {endpoint:inference.normalize(c.endpoint),key:inference.credential(c.apiKey),model:String(c.model||''),routeMode:c.routeMode==='direct'?'direct':'auto'};
}
function schedule(limit,task,signal,priority=0){
  return new Promise((resolve,reject)=>{
    const job={limit,task,resolve,reject,signal,priority};
    if(signal.aborted){reject(Error('已取消'));return;}
    job.abort=()=>{const i=queue.indexOf(job);if(i>=0){queue.splice(i,1);reject(Error('已取消'));drain();}};
    signal.addEventListener('abort',job.abort,{once:true});
    const i=queue.findIndex(x=>x.priority<priority);
    if(i<0)queue.push(job);else queue.splice(i,0,job);drain();
  });
}
function drain(){
  while(queue.length){
    const job=queue[0];
    if(job.signal.aborted){queue.shift();job.signal.removeEventListener('abort',job.abort);job.reject(new Error('已取消'));continue;}
    if(inFlight>=job.limit)return;
    queue.shift();job.signal.removeEventListener('abort',job.abort);inFlight++;
    Promise.resolve().then(job.task).then(job.resolve,job.reject).finally(()=>{inFlight--;drain();});
  }
}
async function digest(s){const b=await crypto.subtle.digest('SHA-256',new TextEncoder().encode(s));return Array.from(new Uint8Array(b),v=>v.toString(16).padStart(2,'0')).join('');}
function putCache(key,text,days){const size=text.length*2;if(size>100000)return;if(memory.has(key))cacheBytes-=memory.get(key).text.length*2;memory.delete(key);memory.set(key,{text,expires:Date.now()+days*86400000});cacheBytes+=size;while(cacheBytes>2_000_000||memory.size>1000){const k=memory.keys().next().value;cacheBytes-=memory.get(k).text.length*2;memory.delete(k);}}
let routeProbe=null;
async function connectionCapabilities(conn){
 if(conn.routeMode==='direct')return null;
 const k=await digest(JSON.stringify([conn.endpoint,conn.key]));
 if(routeProbe?.key===k&&routeProbe.until>Date.now())return routeProbe.promise;
 const job={key:k,until:Date.now()+30000,promise:inference.capabilities(conn.endpoint,conn.key)};
 routeProbe=job;try{return await job.promise;}catch(e){if(routeProbe===job)routeProbe=null;throw e;}
}
async function cacheContext(p,stored){
 let configured=false,serverCache=false,allowed=p.config.cache===true,days=Math.min(365,Math.max(1,Number(p.config.cacheDays)||7)),generation=null;
 try{
  const c=validateConnection(stored),caps=await connectionCapabilities(c);configured=Boolean(c.model||caps);serverCache=caps?.cacheVersion===1;
  if(serverCache&&allowed){try{const info=await inference.serverCache(c.endpoint,c.key);generation=info.cache.generation;allowed=info.enabled===true;days=Math.min(days,Number(info.days)||7);}catch{allowed=false;}}
 }catch{configured=Boolean(stored?.apiKey&&stored?.model);allowed=false;}
 const context=await digest(JSON.stringify([stored||{},p.config.target,p.glossary,allowed,days,serverCache,generation]));
 return {configured,serverCache,cacheAllowed:allowed,cacheDaysEffective:days,cacheContext:context};
}
async function streamText(conn,body,signal,timeout,onEvent){
  return conn.caps?inference.serverStream(conn.endpoint,conn.key,{...body,...(conn.model?{model:conn.model}:{})},signal,onEvent,timeout):inference.stream(conn.endpoint,conn.key,body,conn.model,signal,onEvent,timeout);
}
async function translate(message,sender,onEvent=()=>{},externalSignal){
  const {config:c,rules,glossary}=await preferences();
  const url=sender.url||sender.tab?.url||'';
  const trusted=sender.id===api.runtime.id&&String(sender.url||'').startsWith(api.runtime.getURL(''));
  if(!c.enabled)throw new Error('Lingua 扩展已停用');
  if(!trusted&&(!sender.tab||sender.tab.incognito||matchingRule(rules,url)?.action==='从不翻译'||c.privacy&&protectedPage(url)))throw new Error('当前页面受隐私规则保护');
  const op=['selection','page','replace','batch'].includes(message.operation)?message.operation:'selection';
  if(!trusted&&op==='selection'&&!c.selection)throw new Error('划词翻译已停用');
  const text=typeof message.text==='string'?message.text:'';
  const limit=Math.min(40000,Math.max(500,Number(c.maxChars)||12000),op==='selection'?Math.max(100,Number(c.selectionMax)||5000):40000);
  if(!text.trim()||Array.from(text).length>limit)throw new Error('文本为空或超过允许的翻译长度');
  const selectedTarget=message.target||(op==='selection'&&lang[c.selectionTarget]?c.selectionTarget:c.target);
  const codes=new Set([...Object.values(lang),'ru','pt','it','ar','vi','th','id']);
  const target=codes.has(selectedTarget)?selectedTarget:lang[selectedTarget]||lang[c.target]||'zh-Hans';
  const source=codes.has(message.source)?message.source:'auto';
  const stored=await local.get(inference.connKey),conn=validateConnection(stored[inference.connKey]);
  if(op==='selection'&&typeof message.model==='string'&&message.model.length<=512&&message.model.trim())conn.model=message.model;
  conn.caps=await connectionCapabilities(conn);
  if(!conn.caps&&!conn.model)throw Error('请在模型服务中选择翻译模型');
  const body={text,source,target,targetPolicy:'explicit',operation:op,cache:c.cache===true,cacheDays:Math.min(365,Math.max(1,Number(c.cacheDays)||7)),glossary:glossary.filter(t=>t.on&&typeof t.src==='string'&&typeof t.out==='string'&&(t.lang==='所有语言'||t.lang?.endsWith(' → '+selectedTarget))).map(t=>({source:t.src,target:t.out})).slice(0,100)};
  const cacheKey=c.cache&&conn.caps?.cacheVersion!==1?await digest(JSON.stringify([conn.endpoint,conn.key,conn.model,!!conn.caps,body])):'';
  const hit=cacheKey&&memory.get(cacheKey);if(hit?.expires>Date.now())return {text:hit.text,cached:true,cacheExpiresAt:hit.expires};
  const prefix=sender.tab?String(sender.tab.id)+':': 'extension:';
  const id=prefix+String(message.id||crypto.randomUUID()).slice(0,80);
  const controller=new AbortController();const abort=()=>controller.abort();if(externalSignal?.aborted)abort();externalSignal?.addEventListener('abort',abort,{once:true});active.get(id)?.abort();active.set(id,controller);
  try{
    let cached=false,cacheExpiresAt=0;const value=await schedule(Math.max(1,Math.min(20,Number(c.concurrency)||3)),async()=>{
      const retries=Math.max(0,Math.min(5,Number(c.retries)||0));
      for(let n=0;;n++){
        if(controller.signal.aborted)throw new Error('已取消');
        let emitted=false;
        try{return await streamText(conn,body,controller.signal,Math.min(300,Math.max(5,Number(c.timeout)||60)),event=>{if(event.type==='delta')emitted=true;if(event.cached===true)cached=true;if(event.cacheExpiresAt>0)cacheExpiresAt=Number(event.cacheExpiresAt);onEvent(event);});}
        catch(e){if(emitted||controller.signal.aborted||n>=retries||!(e.status===429||e.status>=500))throw e;await new Promise(r=>setTimeout(r,Math.min(4000,500*2**n)));}
      }
    },controller.signal,op==='selection'||op==='replace'?1:0);
    if(cacheKey)putCache(cacheKey,value,Math.min(365,Math.max(1,Number(c.cacheDays)||7)));return {text:value,cached,cacheExpiresAt};
  }catch(error){
    if(op==='page'&&error.code==='translation_target_confirmation_required'&&error.reason==='same_language')return {text,skipped:true};
    throw error;
  }finally{externalSignal?.removeEventListener('abort',abort);if(active.get(id)===controller)active.delete(id);}
}
async function menus(){
  const {config}=await preferences();await api.contextMenus.removeAll();
  if(config.enabled&&config.selection&&config.selectionContext)api.contextMenus.create({id:'lingua-selection',title:'Lingua · 翻译选中文字',contexts:['selection']});
  if(config.enabled&&config.context)api.contextMenus.create({id:'lingua-page',title:'Lingua · 翻译 / 还原网页',contexts:['page']});
}
api.runtime.onInstalled.addListener(details=>{void (async()=>{const s=await local.get(['linguaConnection',inference.connKey]);if(s.linguaConnection){if(!s[inference.connKey])await local.set({[inference.connKey]:{endpoint:inference.normalize(s.linguaConnection.endpoint||'http://127.0.0.1:9527'),apiKey:'',model:''}});await local.remove('linguaConnection');}})().catch(()=>{});void menus().catch(()=>{});if(details.reason==='install')void api.runtime.openOptionsPage().catch(()=>{});});
api.runtime.onStartup?.addListener(()=>void menus().catch(()=>{}));
api.contextMenus.onClicked.addListener((info,tab)=>{if(!tab?.id)return;void api.tabs.sendMessage(tab.id,{type:info.menuItemId==='lingua-selection'?'lingua:select-command':'lingua:toggle-page',text:info.selectionText||''}).catch(()=>{});});
api.commands?.onCommand.addListener(async command=>{const [tab]=await api.tabs.query({active:true,currentWindow:true});if(tab?.id)void api.tabs.sendMessage(tab.id,{type:command==='translate-selection'?'lingua:select-command':'lingua:toggle-page'}).catch(()=>{});});
api.storage.onChanged.addListener((changes,area)=>{
  if(area!=='local')return;
  if(changes[inference.connKey]){routeProbe=null;for(const controller of active.values())controller.abort();memory.clear();cacheBytes=0;}
  if(changes.linguaPreferences||changes[inference.connKey]){memory.clear();cacheBytes=0;void menus().catch(()=>{});void api.tabs.query({}).then(tabs=>Promise.allSettled(tabs.filter(t=>t.id).map(t=>api.tabs.sendMessage(t.id,{type:'lingua:preferences-changed'}))));}
});
api.tabs.onRemoved.addListener(tabId=>{for(const [id,controller] of active)if(id.startsWith(tabId+':'))controller.abort();});
// A port binds a streaming request to the originating tab. Closing the
// floating surface or navigating away cancels the request, including queue wait.
api.runtime.onConnect.addListener(port=>{
  if(!['lingua:selection','lingua:page'].includes(port.name)||port.sender?.id!==api.runtime.id||!port.sender?.tab){return;}
  const controller=new AbortController();let started=false;
  const post=m=>{if(!controller.signal.aborted)try{port.postMessage(m);}catch{controller.abort();}};
  port.onDisconnect.addListener(()=>controller.abort());
  port.onMessage.addListener(m=>{
    if(started||controller.signal.aborted||m?.type!=='start')return;started=true;
    void translate({...m,operation:port.name==='lingua:page'?'page':'selection'},port.sender,event=>{
      if(event.type!=='done')post({type:'event',event});
    },controller.signal).then(result=>post({type:'done',text:result.text||'',cached:result.cached===true,cacheExpiresAt:result.cacheExpiresAt||0}),e=>post({type:'error',message:e.message||'翻译未完成'}));
  });
});
api.runtime.onMessage.addListener((m,sender,reply)=>{
  if(!m||sender.id!==api.runtime.id||!String(m.type).startsWith('lingua:'))return false;
  (async()=>{
    if(m.type==='lingua:preferences'||m.type==='lingua:cache-context'){
      const p=await preferences(),stored=(await local.get(inference.connKey))[inference.connKey],state=await cacheContext(p,stored);
      if(m.type==='lingua:cache-context')return state;
      return {...p,...state,theme:p.theme||'system',defaultModel:String(stored?.model||'Server 自动路由'),rule:matchingRule(p.rules,sender.url||sender.tab?.url||''),protected:p.config.privacy&&protectedPage(sender.url||sender.tab?.url||'')};
    }
    if(m.type==='lingua:translate')return translate(m,sender);
    if(m.type==='lingua:quick-catalog'){
      const p=await preferences(),url=sender.url||sender.tab?.url||'';
      if(!p.config.enabled||!p.config.selection||!sender.tab||sender.tab.incognito||matchingRule(p.rules,url)?.action==='从不翻译'||p.config.privacy&&protectedPage(url))throw Error('当前页面禁止翻译');
      const stored=await local.get(inference.connKey),c=validateConnection(stored[inference.connKey]);
      let models=[];try{models=await inference.models(c.endpoint,c.key);}catch{}
      return {defaultModel:c.model||'Server 自动路由',models:models.map(x=>({model:x.id,provider:'',label:x.providerLabel}))};
    }
    if(m.type==='lingua:open-settings'){
      if(!sender.tab||sender.tab.incognito)throw Error('当前页面禁止此操作');
      await api.tabs.create({url:api.runtime.getURL('index.html#selection')});return {};
    }
    if(m.type==='lingua:cancel'){active.get((sender.tab?sender.tab.id+':':'extension:')+String(m.id||''))?.abort();return {};}
    if(m.type==='lingua:clear-cache'&&String(sender.url||'').startsWith(api.runtime.getURL(''))){
      let serverCleared=false;const stored=(await local.get(inference.connKey))[inference.connKey];
      if(stored?.apiKey){const c=validateConnection(stored),caps=await connectionCapabilities(c);if(caps?.cacheVersion===1){await inference.serverCache(c.endpoint,c.key,true);serverCleared=true;}}
      memory.clear();cacheBytes=0;routeProbe=null;
      await api.tabs.query({}).then(tabs=>Promise.allSettled(tabs.filter(t=>t.id).map(t=>api.tabs.sendMessage(t.id,{type:'lingua:cache-cleared'}))));return {serverCleared};
    }
    throw new Error('未知或未授权的操作');
  })().then(value=>reply({ok:true,...value}),error=>reply({ok:false,error:error.message||'操作失败',status:error.status||0,code:error.code||''}));return true;
});
