/* Lingua transport: separate from all visual rendering and historical clients. */
(() => {
  const ext = globalThis.chrome?.runtime?.id && globalThis.chrome?.storage?.local;
  const native = globalThis.__TAURI__?.core;
  const loopback = 'http://127.0.0.1:9527';
  const allowed = new Set(['settings','models','languages','providers','detect','stream']);
  let key = '', endpoint = native || ext || !/^https?:$/.test(location.protocol) ? loopback : location.origin;
  let serverId = '', connectionRevision=0;
  function normalize(value) {
    const u = new URL(value);
    if (u.username || u.password || u.search || u.hash || (u.pathname !== '/' && u.pathname !== '')) throw new Error('请输入不带路径或凭据的 Server 地址');
    if (u.protocol !== 'https:' && !(u.protocol === 'http:' && ['127.0.0.1','localhost','[::1]'].includes(u.hostname))) throw new Error('远程服务必须使用 HTTPS');
    return u.origin;
  }
  function sameOrigin(value) { try { return new URL(value).origin === location.origin; } catch { return false; } }
  async function init() {
    if (ext) {
      const stored = await chrome.storage.local.get(['linguaConnection']);
      if (stored.linguaConnection) {
        endpoint = normalize(stored.linguaConnection.endpoint || loopback);
        key = String(stored.linguaConnection.key || '');
      }
    } else if (!native) {
      try {
        const profiles = JSON.parse(localStorage.getItem('aih:control-plane-profiles:v1') || '[]');
        const profile = profiles.find(p => sameOrigin(p.endpoint));
        key = String(profile?.managementKey || '');
        const active = profiles.find(p => p.id === localStorage.getItem('aih:active-control-plane-profile:v1'));
        if (active && !sameOrigin(active.endpoint)) serverId = String(active.id || '');
      } catch { /* storage may be unavailable */ }
    }
  }
  async function connect(value, credential) {
    const next = normalize(value);
    if (!native && !ext && next !== location.origin) throw new Error('网页端请通过该 AIH Server 的 /ui/lingua/ 打开工作台');
    endpoint = next; serverId = ''; key = String(credential || '');connectionRevision++;
    if (ext) await chrome.storage.local.set({linguaConnection:{endpoint,key}});
  }
  function headers(json = true) {
    return {...(json?{'Content-Type':'application/json'}:{}),...(key?{Authorization:'Bearer '+key}:{}),...(serverId?{'x-aih-server-id':serverId}:{})};
  }
  async function request(resource, payload, signal) {
    if (!allowed.has(resource) || resource === 'stream') throw new Error('不支持的接口');
    if (native) return native.invoke('request_json',{endpoint, key, resource, payload:payload??null});
    const response = await fetch(endpoint+'/v0/webui/translation/'+resource,{method:payload===undefined?'GET':'POST',headers:headers(payload!==undefined),body:payload===undefined?undefined:JSON.stringify(payload),signal,redirect:'error',cache:'no-store'});
    return readJson(response);
  }
  async function readJson(response) {
    const data = await response.json().catch(()=>({}));
    if (!response.ok) throw Object.assign(new Error(response.status===401||response.status===403?'连接未授权，请填写管理密钥':data.detail||data.message||'HTTP '+response.status),{status:response.status,code:data.error});
    return data;
  }
  async function stream(payload, signal, onEvent) {
    if (signal.aborted) throw new DOMException('Cancelled','AbortError');
    if (native) {
      const id = crypto.randomUUID(), channel = new native.Channel();
      channel.onmessage = event => { if (!signal.aborted) onEvent(event); };
      const stop = () => { void native.invoke('cancel_stream',{id}).catch(()=>{}); };
      signal.addEventListener('abort',stop,{once:true});
      try { await native.invoke('stream_translation',{id,endpoint,key,payload,channel}); }
      finally { signal.removeEventListener('abort',stop); }
      return;
    }
    const response = await fetch(endpoint+'/v0/webui/translation/stream',{method:'POST',headers:{...headers(),Accept:'text/event-stream'},body:JSON.stringify(payload),signal,redirect:'error',cache:'no-store'});
    if (!response.ok) { await readJson(response); return; }
    if (!response.body) throw new Error('服务未返回流式响应');
    const reader = response.body.getReader(), decoder = new TextDecoder();
    let buffer = '';
    const emit = block => {
      const data=block.split(/\r?\n/).filter(l=>l.startsWith('data:')).map(l=>l.slice(5).trimStart()).join('\n');
      if (data && data !== '[DONE]' && !signal.aborted) onEvent(JSON.parse(data));
    };
    try {
      while (true) {
        const {value,done} = await reader.read();
        buffer += decoder.decode(value || new Uint8Array(),{stream:!done});
        let match; while ((match=/\r?\n\r?\n/.exec(buffer))) {
          emit(buffer.slice(0,match.index)); buffer=buffer.slice(match.index+match[0].length);
        }
        if (buffer.length>2_000_000) throw new Error('响应事件过大');
        if (done) break;
      }
      if (buffer.trim()) emit(buffer);
    } finally { reader.releaseLock(); }
  }
  window.LinguaTransport={init,connect,request,stream,configureQuick:config=>native.invoke('quick_configure',{endpoint,key,config}),endpoint:()=>endpoint,connectionRevision:()=>connectionRevision,hasKey:()=>Boolean(key),native:Boolean(native),extension:Boolean(ext),invoke:(command,args={})=>native.invoke(command,args)};
})();
