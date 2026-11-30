/* Lingua speaks inference APIs only. Never import management credentials. */
(()=>{
 const ext=globalThis.chrome?.runtime?.id&&globalThis.chrome?.storage?.local,native=globalThis.__TAURI__?.core,api=globalThis.LinguaInference;
 const loopback='http://127.0.0.1:9527',isWeb=!native&&!ext&&/^https?:$/.test(location.protocol);
 let endpoint=isWeb?location.origin:loopback,key='',model='',connectionRevision=0;
 async function init(){
  if(ext){
   const stored=await chrome.storage.local.get([api.connKey,'linguaConnection']);
   const current=stored[api.connKey],old=stored.linguaConnection;
   if(current){endpoint=api.normalize(current.endpoint||loopback);key=String(current.apiKey||'');model=String(current.model||'');}
   else if(old){endpoint=api.normalize(old.endpoint||loopback);key='';model='';await chrome.storage.local.set({[api.connKey]:{endpoint,apiKey:'',model:''}});}
   if(old)await chrome.storage.local.remove('linguaConnection');
  }else if(!isWeb){try{endpoint=api.normalize(localStorage.getItem('lingua-api-endpoint-v1')||loopback);}catch{}}
  connectionRevision++;
 }
 async function connect(value,credential){
  const next=api.normalize(value);
  if(isWeb&&next!==location.origin)throw Error('网页端请从对应服务的 /ui/lingua/ 打开');
  const secret=credential?api.credential(credential):'';
  endpoint=next;key=secret;model='';connectionRevision++;
  if(ext)await chrome.storage.local.set({[api.connKey]:{endpoint,apiKey:key,model}});
  else if(!isWeb)try{localStorage.setItem('lingua-api-endpoint-v1',endpoint);}catch{}
 }
 async function setModel(value){
  value=String(value||'');if(value===model)return;model=value;
  if(ext)await chrome.storage.local.set({[api.connKey]:{endpoint,apiKey:key,model}});
 }
 async function request(resource){
  if(resource!=='models')throw Error('Lingua 仅支持普通 API 模型目录');
  api.credential(key);
  if(native)return {models:api.catalog(await native.invoke('request_json',{endpoint,key,resource,payload:null}))};
  return {models:await api.models(endpoint,key)};
 }
 async function stream(payload,signal,onEvent){
  if(signal.aborted)throw new DOMException('Cancelled','AbortError');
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
 window.LinguaTransport={init,connect,request,stream,setModel,configureQuick:config=>native.invoke('quick_configure',{endpoint,key,config}),endpoint:()=>endpoint,connectionRevision:()=>connectionRevision,hasKey:()=>Boolean(key),native:Boolean(native),extension:Boolean(ext),invoke:(command,args={})=>native.invoke(command,args)};
})();
