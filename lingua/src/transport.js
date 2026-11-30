/* Same-origin WebUI reuses its existing authorization. Independent clients use inference keys only. */
(()=>{
 const ext=globalThis.chrome?.runtime?.id&&globalThis.chrome?.storage?.local,native=globalThis.__TAURI__?.core,api=globalThis.LinguaInference;
 const loopback='http://127.0.0.1:9527',isWeb=!native&&!ext&&/^https?:$/.test(location.protocol);
 let managedCache=false;
 let endpoint=isWeb?location.origin:loopback,key='',model='',connectionRevision=0,managed=false,scope='',routeMode='auto',serverCaps=null;
 const sessionKey='lingua-web-api-session-v1';
 function webContext(){
  if(!isWeb)return null;
  try{
   const profiles=JSON.parse(localStorage.getItem('aih:control-plane-profiles:v1')||'[]');
   if(!Array.isArray(profiles))return null;
   const host=u=>['localhost','[::1]'].includes(u.hostname)?'127.0.0.1':u.hostname;
   const origin=new URL(location.origin),same=p=>{try{const u=new URL(p.endpoint);return u.protocol===origin.protocol&&host(u)===host(origin)&&u.port===origin.port;}catch{return false;}};
   const gate=profiles.find(p=>same(p)&&typeof p.managementKey==='string'&&p.managementKey.trim());
   if(!gate)return null;
   const id=new URLSearchParams(location.search).get('server')||sessionStorage.getItem('aih:explicit-control-plane-profile:v1')||localStorage.getItem('aih:active-control-plane-profile:v1')||gate.id;
   const selected=profiles.find(p=>p.id===id);
   if(!selected)return null;
   return {id,headers:{Authorization:'Bearer '+gate.managementKey.trim(),...(!same(selected)&&{'x-aih-server-id':id})}};
  }catch{return null;}
 }
 function context(){const c=webContext();if(!c||!managed||c.id!==scope)throw Error('WebUI 授权或目标服务已变化，请刷新连接');return c;}
 async function managedRequest(resource,clear=false){
  const c=context(),res=await fetch('/v0/webui/translation/'+resource,{method:clear?'POST':'GET',headers:{...c.headers,...(clear?{'Content-Type':'application/json'}:{})},...(clear?{body:'{}'}:{}),signal:AbortSignal.timeout(20000),cache:'no-store',redirect:'error',credentials:'same-origin'});
  if(!res.ok)throw Error(res.status===401||res.status===403?'WebUI 授权已失效，请返回管理中心重新授权':'翻译服务 HTTP '+res.status);
  return res.json();
 }
 function persistSession(){if(!isWeb)return;try{if(key)sessionStorage.setItem(sessionKey,JSON.stringify({endpoint,key,model,routeMode}));else sessionStorage.removeItem(sessionKey);}catch{}}

 async function init(){
  if(ext){
   const stored=await chrome.storage.local.get([api.connKey,'linguaConnection']);
   const current=stored[api.connKey],old=stored.linguaConnection;
   if(current){endpoint=api.normalize(current.endpoint||loopback);key=String(current.apiKey||'');model=String(current.model||'');routeMode=current.routeMode==='direct'?'direct':'auto';}
   else if(old){endpoint=api.normalize(old.endpoint||loopback);key='';model='';await chrome.storage.local.set({[api.connKey]:{endpoint,apiKey:'',model:''}});}
   if(old)await chrome.storage.local.remove('linguaConnection');
  }else if(isWeb){
   const c=webContext();managed=Boolean(c);scope=c?.id||'';key='';model='';
   if(managed){try{sessionStorage.removeItem(sessionKey);}catch{}}
   else{try{const saved=JSON.parse(sessionStorage.getItem(sessionKey)||'null');if(saved?.endpoint===location.origin){key=api.credential(saved.key);model=String(saved.model||'');routeMode=saved.routeMode==='direct'?'direct':'auto';}}catch{}}
  }else{try{endpoint=api.normalize(localStorage.getItem('lingua-api-endpoint-v1')||loopback);routeMode=localStorage.getItem('lingua-route-mode-v1')==='direct'?'direct':'auto';}catch{}}

  managedCache=false;serverCaps=null;connectionRevision++;
 }
 async function connect(value,credential,mode=routeMode){
  const next=api.normalize(value);
  if(isWeb&&next!==location.origin)throw Error('网页端请从对应服务的 /ui/lingua/ 打开');
  const secret=credential===undefined&&next===endpoint?key:credential?api.credential(credential):'';
  if(isWeb){managed=false;scope='';}
  endpoint=next;key=secret;model='';routeMode=mode==='direct'?'direct':'auto';managedCache=false;serverCaps=null;connectionRevision++;
  if(ext)await chrome.storage.local.set({[api.connKey]:{endpoint,apiKey:key,model,routeMode}});
  else if(isWeb)persistSession();
  else try{localStorage.setItem('lingua-api-endpoint-v1',endpoint);localStorage.setItem('lingua-route-mode-v1',routeMode);}catch{}
 }
 async function setModel(value){
  value=String(value||'');if(value===model)return;model=value;
  if(ext)await chrome.storage.local.set({[api.connKey]:{endpoint,apiKey:key,model,routeMode}});else if(isWeb&&!managed)persistSession();
 }
 async function request(resource){
  if(resource!=='models')throw Error('Lingua 仅支持普通 API 模型目录');
  if(managed){
   const [models,settings]=await Promise.all([managedRequest('models'),managedRequest('settings')]);
   managedCache=typeof settings.settings?.cacheEnabled==='boolean';return {...models,settings:settings.settings,managed:true};
  }
  api.credential(key);
  const rev=connectionRevision;
  const caps=routeMode==='direct'?null:native?await native.invoke('request_json',{endpoint,key,resource:'translation-capabilities',payload:null}):await api.capabilities(endpoint,key);
  if(rev!==connectionRevision)throw Error('连接已变化');
  serverCaps=caps?.protocol==='aih.translation.v1'&&caps.serverRouting===true?caps:null;
  const models=native?api.catalog(await native.invoke('request_json',{endpoint,key,resource,payload:null})):await api.models(endpoint,key);
  return {models,serverRouting:!!serverCaps,externalBatch:!!serverCaps?.externalBatch};
 }
 async function serverCache(clear=false){
  if(managed){if(!managedCache)throw Error('当前 Server 尚未启用统一缓存接口');return managedRequest(clear?'cache/clear':'cache',clear);}
  if(serverCaps?.cacheVersion!==1)throw Error('当前服务不支持统一译文缓存');
  if(native)return native.invoke('request_json',{endpoint,key,resource:clear?'translation-cache-clear':'translation-cache',payload:null});
  return api.serverCache(endpoint,key,clear);
 }
 async function stream(payload,signal,onEvent){
  if(signal.aborted)throw new DOMException('Cancelled','AbortError');
  if(managed){
   const c=context(),data={...payload};
   if(!data.model){delete data.model;delete data.provider;delete data.routes;}
   else if(!data.provider)delete data.provider;
   let size=0;
   await globalThis.LinguaSSE.consume('/v0/webui/translation/stream',{method:'POST',headers:{...c.headers,'Content-Type':'application/json',Accept:'text/event-stream'},body:JSON.stringify(data),cache:'no-store',redirect:'error',credentials:'same-origin'},{signal,check:async r=>{if(!r.ok){const e=await r.json().catch(()=>({}));throw Error(e.detail||e.error||'翻译服务 HTTP '+r.status);}},onData:raw=>{
    const e=JSON.parse(raw);if(!e||typeof e.type!=='string')throw Error('无效翻译事件');
    if(e.type==='delta'){if(typeof e.content!=='string')throw Error('无效译文分片');size+=e.content.length;if(size>1000000)throw Error('译文过长');}
    if(e.type==='done'&&(typeof e.text!=='string'||!e.text.trim()))throw Error('服务未返回译文');
    onEvent(e);return e.type==='done'||e.type==='error';
   }});return;
  }
  api.credential(key);if(serverCaps&&!native)return api.serverStream(endpoint,key,payload,signal,onEvent);
  const chosen=String(payload.model||payload.routes?.[0]?.model||model||'');
  if(!chosen&&!serverCaps)throw Error('请先选择翻译模型');
  const data=serverCaps?{...payload,serverRouting:true}:{...payload,model:chosen};
  if(native){
   const id=crypto.randomUUID(),channel=new native.Channel();
   channel.onmessage=event=>{if(!signal.aborted)onEvent(event);};
   const stop=()=>{void native.invoke('cancel_stream',{id}).catch(()=>{});};
   signal.addEventListener('abort',stop,{once:true});
   try{await native.invoke('stream_translation',{id,endpoint,key,payload:data,channel});}
   finally{signal.removeEventListener('abort',stop);}
   return;
  }
  return api.stream(endpoint,key,data,chosen,signal,onEvent);
 }
 window.LinguaTransport={init,connect,request,stream,setModel,serverCache,cacheSupported:()=>managed?managedCache:serverCaps?.cacheVersion===1,configureQuick:config=>native.invoke('quick_configure',{endpoint,key,config:{...config,serverRouting:!!serverCaps}}),endpoint:()=>endpoint,connectionRevision:()=>connectionRevision,hasKey:()=>managed||Boolean(key),managed:()=>managed,serverRouted:()=>managed||!!serverCaps,externalBatch:()=>managed||!!serverCaps?.externalBatch,routeMode:()=>routeMode,web:isWeb,scope:()=>scope,native:Boolean(native),extension:Boolean(ext),invoke:(command,args={})=>native.invoke(command,args)};
})();
