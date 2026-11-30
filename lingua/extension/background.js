/* Independent MV3 runtime. No historical extension code or shared credential injection. */
const api=globalThis.chrome||globalThis.browser;
const defaults={enabled:true,auto:false,mode:'双语对照',target:'简体中文',floating:true,context:true,selection:true,selectionTrigger:'选中文字后显示按钮',selectionDelay:300,selectionMax:5000,selectionTarget:'跟随默认语言',selectionOriginal:true,selectionFont:17,selectionPosition:'自动避让',selectionContext:true,selectionCopy:false,input:false,inputTarget:'English',inputConfirm:true,subtitle:false,subtitleMode:'双语字幕',subtitleSize:'中',position:'段落下方',style:'左侧细线',color:'#465ce5',fontSize:100,viewport:true,dynamic:true,skipCode:true,skipInput:true,skipSelectors:'pre, code, [contenteditable], .notranslate',concurrency:3,timeout:60,retries:2,cache:true,cacheDays:7,maxChars:12000,privacy:true};
const lang={'简体中文':'zh-Hans','繁體中文':'zh-Hant','English':'en','日本語':'ja','한국어':'ko','Français':'fr','Deutsch':'de','Español':'es'};
const active=new Map(),queue=[],memory=new Map();let inFlight=0,cacheBytes=0;
const local=api.storage.local;
if(local.setAccessLevel) void local.setAccessLevel({accessLevel:'TRUSTED_CONTEXTS'}).catch(()=>{});
async function preferences(){const {linguaPreferences:p}=await local.get('linguaPreferences');return {motion:['system','full','reduced','off'].includes(p?.motion)?p.motion:'system',config:{...defaults,...p?.config},rules:Array.isArray(p?.rules)?p.rules:[],glossary:Array.isArray(p?.glossary)?p.glossary:[]};}
function matchingRule(rules,url){
  let host;try{host=new URL(url).hostname.toLowerCase();}catch{return null;}
  return rules.filter(r=>r.on&&typeof r.site==='string').sort((a,b)=>Number(b.action==='从不翻译')-Number(a.action==='从不翻译')||Number(!b.site.startsWith('*.'))-Number(!a.site.startsWith('*.'))).find(r=>r.site.startsWith('*.')?host.endsWith('.'+r.site.slice(2).toLowerCase()):host===r.site.toLowerCase())||null;
}
function protectedPage(url){
  try{const u=new URL(url);return !/^https?:$/.test(u.protocol)||/(^|[./_-])(bank|banking|payment|payments|checkout|signin|login|auth|oauth|password|wallet)([./_-]|$)/i.test(u.hostname+u.pathname);}
  catch{return true;}
}
function validateConnection(c){
  if(!c?.endpoint)throw new Error('请先在 Lingua 设置中连接 AIH Server');
  const u=new URL(c.endpoint);if(u.username||u.password||u.search||u.hash||u.pathname!=='/'||!(u.protocol==='https:'||u.protocol==='http:'&&['localhost','127.0.0.1','[::1]'].includes(u.hostname)))throw new Error('服务地址无效');
  return {endpoint:u.origin,key:String(c.key||'')};
}
function schedule(limit,task,signal){
  return new Promise((resolve,reject)=>{
    queue.push({limit,task,resolve,reject,signal});drain();
  });
}
function drain(){
  while(queue.length){
    const job=queue[0];
    if(job.signal.aborted){queue.shift();job.reject(new Error('已取消'));continue;}
    if(inFlight>=job.limit)return;
    queue.shift();inFlight++;
    Promise.resolve().then(job.task).then(job.resolve,job.reject).finally(()=>{inFlight--;drain();});
  }
}
async function digest(s){const b=await crypto.subtle.digest('SHA-256',new TextEncoder().encode(s));return Array.from(new Uint8Array(b),v=>v.toString(16).padStart(2,'0')).join('');}
function putCache(key,text,days){const size=text.length*2;if(size>100000)return;if(memory.has(key))cacheBytes-=memory.get(key).text.length*2;memory.delete(key);memory.set(key,{text,expires:Date.now()+days*86400000});cacheBytes+=size;while(cacheBytes>2_000_000||memory.size>1000){const k=memory.keys().next().value;cacheBytes-=memory.get(k).text.length*2;memory.delete(k);}}
async function streamText(conn,body,signal,timeout){
  const child=new AbortController(),abort=()=>child.abort();signal.addEventListener('abort',abort,{once:true});if(signal.aborted)child.abort();
  const timer=setTimeout(()=>child.abort(),timeout*1000);
  try{
    const res=await fetch(conn.endpoint+'/v0/webui/translation/stream',{method:'POST',headers:{'Content-Type':'application/json',Accept:'text/event-stream',...(conn.key?{Authorization:'Bearer '+conn.key}:{})},body:JSON.stringify(body),signal:child.signal,redirect:'error',cache:'no-store'});
    if(!res.ok){const json=await res.json().catch(()=>({}));throw Object.assign(new Error(res.status===401||res.status===403?'AIH Server 未授权':json.detail||json.message||'HTTP '+res.status),{status:res.status,code:json.error,reason:json.reason});}
    if(!res.body)throw new Error('服务未返回流式响应');
    const reader=res.body.getReader(),decoder=new TextDecoder();let buffer='',result='',completed=false;
    function emit(block){const data=block.split(/\r?\n/).filter(l=>l.startsWith('data:')).map(l=>l.slice(5).trimStart()).join('\n');if(!data||data==='[DONE]')return;const e=JSON.parse(data);if(e.type==='delta')result+=String(e.content||'');if(e.type==='done'){result=String(e.text||result);completed=true;}if(e.type==='error')throw new Error(e.message||'翻译失败');}
    try{while(true){const {value,done}=await reader.read();buffer+=decoder.decode(value||new Uint8Array(),{stream:!done});let m;while((m=/\r?\n\r?\n/.exec(buffer))){emit(buffer.slice(0,m.index));buffer=buffer.slice(m.index+m[0].length);}if(buffer.length>2_000_000)throw new Error('响应过大');if(done)break;}if(buffer.trim())emit(buffer);}
    finally{reader.releaseLock();}
    if(!completed)throw new Error('翻译响应提前结束');return result;
  }finally{clearTimeout(timer);signal.removeEventListener('abort',abort);}
}
async function translate(message,sender){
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
  const selectedTarget=op==='selection'&&lang[c.selectionTarget]?c.selectionTarget:(message.target||c.target);
  const target=lang[selectedTarget]||lang[c.target]||'zh-Hans';
  const {linguaConnection}=await local.get('linguaConnection'),conn=validateConnection(linguaConnection);
  const body={text,source:'auto',target,targetPolicy:'explicit',operation:op,glossary:glossary.filter(t=>t.on&&typeof t.src==='string'&&typeof t.out==='string'&&(t.lang==='所有语言'||t.lang?.endsWith(' → '+selectedTarget))).map(t=>({source:t.src,target:t.out})).slice(0,100)};
  const cacheKey=c.cache?await digest(JSON.stringify([conn.endpoint,body])):'';
  const hit=cacheKey&&memory.get(cacheKey);if(hit?.expires>Date.now())return {text:hit.text,cached:true};
  const prefix=sender.tab?String(sender.tab.id)+':': 'extension:';
  const id=prefix+String(message.id||crypto.randomUUID()).slice(0,80);
  const controller=new AbortController();active.get(id)?.abort();active.set(id,controller);
  try{
    const value=await schedule(Math.max(1,Math.min(20,Number(c.concurrency)||3)),async()=>{
      const retries=Math.max(0,Math.min(5,Number(c.retries)||0));
      for(let n=0;;n++){
        if(controller.signal.aborted)throw new Error('已取消');
        try{return await streamText(conn,body,controller.signal,Math.min(300,Math.max(5,Number(c.timeout)||60)));}
        catch(e){if(controller.signal.aborted||n>=retries||!(e.status===429||e.status>=500))throw e;await new Promise(r=>setTimeout(r,Math.min(4000,500*2**n)));}
      }
    },controller.signal);
    if(cacheKey)putCache(cacheKey,value,Math.min(365,Math.max(1,Number(c.cacheDays)||7)));return {text:value,cached:false};
  }catch(error){
    if(op==='page'&&error.code==='translation_target_confirmation_required'&&error.reason==='same_language')return {text,skipped:true};
    throw error;
  }finally{if(active.get(id)===controller)active.delete(id);}
}
async function menus(){
  const {config}=await preferences();await api.contextMenus.removeAll();
  if(config.enabled&&config.selection&&config.selectionContext)api.contextMenus.create({id:'lingua-selection',title:'Lingua · 翻译选中文字',contexts:['selection']});
  if(config.enabled&&config.context)api.contextMenus.create({id:'lingua-page',title:'Lingua · 翻译 / 还原网页',contexts:['page']});
}
api.runtime.onInstalled.addListener(details=>{void menus().catch(()=>{});if(details.reason==='install')void api.runtime.openOptionsPage().catch(()=>{});});
api.runtime.onStartup?.addListener(()=>void menus().catch(()=>{}));
api.contextMenus.onClicked.addListener((info,tab)=>{if(!tab?.id)return;void api.tabs.sendMessage(tab.id,{type:info.menuItemId==='lingua-selection'?'lingua:select-command':'lingua:toggle-page',text:info.selectionText||''}).catch(()=>{});});
api.commands?.onCommand.addListener(async command=>{const [tab]=await api.tabs.query({active:true,currentWindow:true});if(tab?.id)void api.tabs.sendMessage(tab.id,{type:command==='translate-selection'?'lingua:select-command':'lingua:toggle-page'}).catch(()=>{});});
api.storage.onChanged.addListener((changes,area)=>{
  if(area!=='local')return;
  if(changes.linguaConnection){memory.clear();cacheBytes=0;}
  if(changes.linguaPreferences||changes.linguaConnection){memory.clear();cacheBytes=0;void menus().catch(()=>{});void api.tabs.query({}).then(tabs=>Promise.allSettled(tabs.filter(t=>t.id).map(t=>api.tabs.sendMessage(t.id,{type:'lingua:preferences-changed'}))));}
});
api.tabs.onRemoved.addListener(tabId=>{for(const [id,controller] of active)if(id.startsWith(tabId+':'))controller.abort();});
api.runtime.onMessage.addListener((m,sender,reply)=>{
  if(!m||sender.id!==api.runtime.id||!String(m.type).startsWith('lingua:'))return false;
  (async()=>{
    if(m.type==='lingua:preferences'){const p=await preferences();const {linguaConnection}=await local.get('linguaConnection');let configured=false;try{validateConnection(linguaConnection);configured=true;}catch{}return {...p,configured,rule:matchingRule(p.rules,sender.url||sender.tab?.url||''),protected:p.config.privacy&&protectedPage(sender.url||sender.tab?.url||'')};}
    if(m.type==='lingua:translate')return translate(m,sender);
    if(m.type==='lingua:cancel'){active.get((sender.tab?sender.tab.id+':':'extension:')+String(m.id||''))?.abort();return {};}
    if(m.type==='lingua:clear-cache'&&String(sender.url||'').startsWith(api.runtime.getURL(''))){memory.clear();cacheBytes=0;return {};}
    throw new Error('未知或未授权的操作');
  })().then(value=>reply({ok:true,...value}),error=>reply({ok:false,error:error.message||'操作失败',status:error.status||0,code:error.code||''}));return true;
});
