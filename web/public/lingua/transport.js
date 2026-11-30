/* Same-origin WebUI reuses its existing authorization. Independent clients use inference keys only. */
(()=>{
 const ext=globalThis.chrome?.runtime?.id&&globalThis.chrome?.storage?.local,native=globalThis.__TAURI__?.core,api=globalThis.LinguaInference;
 const loopback='http://127.0.0.1:9527',isWeb=!native&&!ext&&/^https?:$/.test(location.protocol);
 let endpoint=isWeb?location.origin:loopback,key='',model='',connectionRevision=0,managed=false,scope='';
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
 async function managedRequest(resource){
  const c=context(),res=await fetch('/v0/webui/translation/'+resource,{headers:c.headers,signal:AbortSignal.timeout(20000),cache:'no-store',redirect:'error',credentials:'same-origin'});
  if(!res.ok)throw Error(res.status===401||res.status===403?'WebUI 授权已失效，请返回管理中心重新授权':'翻译服务 HTTP '+res.status);
  return res.json();
 }
 function persistSession(){if(!isWeb)return;try{if(key)sessionStorage.setItem(sessionKey,JSON.stringify({endpoint,key,model}));else sessionStorage.removeItem(sessionKey);}catch{}}

 async function init(){
  if(ext){
   const stored=await chrome.storage.local.get([api.connKey,'linguaConnection']);
   const current=stored[api.connKey],old=stored.linguaConnection;
   if(current){endpoint=api.normalize(current.endpoint||loopback);key=String(current.apiKey||'');model=String(current.model||'');}
   else if(old){endpoint=api.normalize(old.endpoint||loopback);key='';model='';await chrome.storage.local.set({[api.connKey]:{endpoint,apiKey:'',model:''}});}
   if(old)await chrome.storage.local.remove('linguaConnection');
  }else if(isWeb){
   const c=webContext();managed=Boolean(c);scope=c?.id||'';key='';model='';
   if(managed){try{sessionStorage.removeItem(sessionKey);}catch{}}
   else{try{const saved=JSON.parse(sessionStorage.getItem(sessionKey)||'null');if(saved?.endpoint===location.origin){key=api.credential(saved.key);model=String(saved.model||'');}}catch{}}
  }else{try{endpoint=api.normalize(localStorage.getItem('lingua-api-endpoint-v1')||loopback);}catch{}}

  connectionRevision++;
 }
 async function connect(value,credential){
  const next=api.normalize(value);
  if(isWeb&&next!==location.origin)throw Error('网页端请从对应服务的 /ui/lingua/ 打开');
  const secret=credential?api.credential(credential):'';
  if(isWeb){managed=false;scope='';}
  endpoint=next;key=secret;model='';connectionRevision++;
  if(ext)await chrome.storage.local.set({[api.connKey]:{endpoint,apiKey:key,model}});
  else if(isWeb)persistSession();
  else try{localStorage.setItem('lingua-api-endpoint-v1',endpoint);}catch{}
 }
 async function setModel(value){
  value=String(value||'');if(value===model)return;model=value;
  if(ext)await chrome.storage.local.set({[api.connKey]:{endpoint,apiKey:key,model}});else if(isWeb&&!managed)persistSession();
 }
 async function request(resource){
  if(resource!=='models')throw Error('Lingua 仅支持普通 API 模型目录');
  if(managed){
   const [models,settings]=await Promise.all([managedRequest('models'),managedRequest('settings')]);
   return {...models,settings:settings.settings,managed:true};
  }
  api.credential(key);
  if(native)return {models:api.catalog(await native.invoke('request_json',{endpoint,key,resource,payload:null}))};
  return {models:await api.models(endpoint,key)};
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
  api.credential(key);const chosen=String(payload.model||payload.routes?.[0]?.model||model||'');
  if(!chosen)throw Error('请先选择翻译模型');
  const data={...payload,model:chosen};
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
 window.LinguaTransport={init,connect,request,stream,setModel,configureQuick:config=>native.invoke('quick_configure',{endpoint,key,config}),endpoint:()=>endpoint,connectionRevision:()=>connectionRevision,hasKey:()=>managed||Boolean(key),managed:()=>managed,web:isWeb,scope:()=>scope,native:Boolean(native),extension:Boolean(ext),invoke:(command,args={})=>native.invoke(command,args)};
})();
