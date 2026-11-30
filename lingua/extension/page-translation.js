/* Page-scoped translation lifecycle. Source DOM stays authoritative; only
 * completed translations enter the bounded document cache. */
(()=>{
 const api=globalThis.chrome||globalThis.browser;
 const selector='p,h1,h2,h3,h4,h5,h6,li,blockquote,dt,dd,figcaption,td,th';
 const own='[data-lingua-result],[data-lingua-ui]';
 const MAX_CACHE=4_000_000, MAX_RECORDS=4000;
 function create({settings,allowed,mode,motion,onChange}){
  let enabled=false,epoch=0,observer=null,intersection=null,timer=0,frame=0,scanning=false,context='',bytes=0;
  const records=new Map(),cache=new Map(),jobs=new Map(),pending=new Set(),dirty=new Set();
  const stats=()=>{const s={enabled,total:0,done:0,waiting:0,streaming:0,failed:0,deferred:0,phase:'idle'};
   for(const r of records.values()){s.total++;if(r.status==='done')s.done++;else if(r.status==='error')s.failed++;else if(r.status==='streaming'||r.status==='loading')s.streaming++;else if(r.status==='deferred')s.deferred++;else s.waiting++;}
   if(enabled)s.phase=scanning||s.streaming||s.waiting?'working':s.failed?'partial':s.deferred?'viewport':s.total?'done':'empty';
   return s;
  };
  function notify(){onChange(stats());}
  function cachePut(key,text,serverExpiry){if(settings().serverCache&&!(serverExpiry>Date.now()))return;if(!settings().cache||!text||text.length*2>MAX_CACHE)return;const old=cache.get(key);if(old)bytes-=old.text.length*2;cache.delete(key);cache.set(key,{text,expires:Math.min(serverExpiry||Infinity,Date.now()+Math.max(1,Math.min(365,Number(settings().cacheDays)||7))*86400000)});bytes+=text.length*2;while(bytes>MAX_CACHE||cache.size>1000){const k=cache.keys().next().value;bytes-=cache.get(k).text.length*2;cache.delete(k);}}
  function cacheGet(key){if(!settings().cache)return;const v=cache.get(key);if(v===undefined)return;if(v.expires<=Date.now()){cache.delete(key);bytes-=v.text.length*2;return;}cache.delete(key);cache.set(key,v);return v.text;}
  function sourceSignature(el){return Array.from(el.childNodes).filter(n=>n!==undefined&&!(n.nodeType===1&&n.matches('[data-lingua-result]'))).map(n=>n.textContent||'').join('');}
  function skip(el){
   const c=settings();if(!el.isConnected||el.closest(own+',script,style,noscript,svg,video,audio,[hidden],[aria-hidden=true],input,textarea,select,button,[contenteditable],.notranslate'))return true;
   if(c.skipCode&&el.closest('code,pre,kbd,samp'))return true;
   if(c.skipSelectors){try{if(el.closest(c.skipSelectors))return true;}catch{}}
   if(c.privacy&&el.closest('form'))return true;
   return !!el.querySelector(selector)||el.getClientRects().length===0;
  }
  function restore(r){
   r.node?.remove();r.node=null;
   for(const h of r.hidden){if(h.wrapper?.parentNode)h.wrapper.replaceWith(...h.wrapper.childNodes);else if(h.el&&h.el.style.getPropertyValue('display')==='none'&&h.el.style.getPropertyPriority('display')==='important'){if(h.value)h.el.style.setProperty('display',h.value,h.priority);else h.el.style.removeProperty('display');}}
   r.hidden=[];r.replaced=false;
  }
  function hideOriginal(r){
   if(r.replaced||mode()!=='仅译文'||!r.node)return;
   for(const child of Array.from(r.el.childNodes)){
    if(child===r.node)continue;
    if(child.nodeType===3){const wrapper=document.createElement('span');wrapper.setAttribute('data-lingua-source','');wrapper.style.setProperty('display','none','important');child.before(wrapper);wrapper.append(child);r.hidden.push({wrapper});}
    else if(child.nodeType===1){r.hidden.push({el:child,value:child.style.getPropertyValue('display'),priority:child.style.getPropertyPriority('display')});child.style.setProperty('display','none','important');}
   }r.replaced=true;
  }
  function animate(n){if(motion()==='off'||!n.animate)return;n.animate(motion()==='reduced'?[{opacity:.45},{opacity:1}]:[{opacity:.25,transform:'translateY(2px)'},{opacity:1,transform:'translateY(0)'}],{duration:motion()==='reduced'?90:180,easing:'cubic-bezier(.2,.78,.24,1)'});}
  function makeNode(r){
   if(r.node)return r.node;
   const c=settings(),n=document.createElement('span'),computed=getComputedStyle(r.el);
   n.setAttribute('data-lingua-result','');n.setAttribute('lang',({'简体中文':'zh-Hans','繁體中文':'zh-Hant','English':'en','日本語':'ja','한국어':'ko','Français':'fr','Deutsch':'de','Español':'es'})[c.target]||'zh-Hans');
   const originalSize=parseFloat(computed.fontSize)||16,ratio=Math.max(.7,Math.min(1,Number(c.fontSize)/100||1)),color=/^#[0-9a-f]{6}$/i.test(c.color||'')?c.color:'#7152d6';
   const style=n.style;style.cssText='display:block;white-space:pre-wrap;overflow-wrap:anywhere;box-sizing:border-box;max-width:100%;min-width:0;';
   style.fontSize=(originalSize*ratio)+'px';style.fontFamily=computed.fontFamily;style.fontWeight=computed.fontWeight;style.lineHeight=computed.lineHeight==='normal'?'normal':(parseFloat(computed.lineHeight)*ratio||originalSize*1.5)+'px';style.letterSpacing=computed.letterSpacing;
   if(mode()==='仅译文'){style.color=computed.color;style.margin='0';}
   else{style.color=color;style.margin='0.35em 0 0.5em';if(c.style==='左侧细线'){style.borderLeft='2px solid '+color;style.paddingLeft='.65em';}if(c.style==='浅色背景'){style.background=color+'12';style.padding='.35em .5em';style.borderRadius='6px';}if(c.style==='虚线下划线')style.borderBottom='1px dashed '+color;}
   const text=document.createTextNode(''),status=document.createElement('span');status.style.cssText='display:inline-block;font:400 11px/1.5 system-ui,sans-serif;color:'+color+';opacity:.78;margin-inline-start:.4em;vertical-align:baseline;';n.append(text,status);
   if(c.position==='段落上方')r.el.prepend(n);else r.el.append(n);
   r.node=n;r.textNode=text;r.label=status;return n;
  }
  function render(r){
   if(!valid(r))return;
   if(r.status==='deferred')return;
   const n=makeNode(r),had=!!r.textNode.data;
   if(r.output!==r.textNode.data){
    if(r.output.startsWith(r.textNode.data))r.textNode.appendData(r.output.slice(r.textNode.length));else r.textNode.data=r.output;
   }
   if(r.output&&!had){hideOriginal(r);animate(n);}
   const previous=n.dataset.state;n.dataset.state=r.status;
   if(previous!==r.status){
    r.label.getAnimations?.().forEach(a=>a.cancel());
    if(motion()!=='off'&&['waiting','loading'].includes(r.status)&&r.label.animate)r.label.animate([{opacity:.45},{opacity:.85},{opacity:.45}],{duration:1250,iterations:Infinity,easing:'ease-in-out'});
   }
   r.label.textContent=r.status==='waiting'?'待翻译…':r.status==='loading'?'正在连接…':r.status==='streaming'?' ▏':r.status==='error'?'未完成 · 点击重试':'';
   r.label.hidden=r.status==='done';if(r.status==='done')r.label.textContent='';
   if(r.status==='error'){r.label.title=r.error||'翻译未完成';r.label.style.cursor='pointer';r.label.setAttribute('role','button');r.label.tabIndex=0;r.label.onclick=e=>{e.stopPropagation();retryRecord(r);};r.label.onkeydown=e=>{if(e.key==='Enter'||e.key===' '){e.preventDefault();retryRecord(r);}};}
   else{r.label.removeAttribute('role');r.label.removeAttribute('tabindex');r.label.onclick=null;r.label.onkeydown=null;r.label.style.cursor='';}
  }
  function flush(){frame=0;for(const r of dirty)render(r);dirty.clear();notify();}
  function mark(r){dirty.add(r);if(!frame)frame=requestAnimationFrame(flush);}
  function visible(el){const a=el.getBoundingClientRect();return a.bottom>=-200&&a.top<=innerHeight+200;}
  function valid(r){return enabled&&r.epoch===epoch&&records.get(r.el)===r&&r.el.isConnected&&sourceSignature(r.el)===r.signature;}
  function finishJob(job,status,error=''){
   if(jobs.get(job.key)!==job)return;
   jobs.delete(job.key);job.closed=true;try{job.port?.disconnect();}catch{}
   for(const r of job.members){if(!valid(r))continue;r.status=status;r.error=error;r.output=job.output;mark(r);}
   if(status==='done'&&job.output)cachePut(job.key,job.output,job.cacheExpiresAt);
   pump();
  }
  function attach(r,job){job.members.add(r);r.status=job.output?'streaming':'loading';r.output=job.output;mark(r);}
  function startJob(r){
   const existing=jobs.get(r.key);if(existing){attach(r,existing);return;}
   const job={key:r.key,members:new Set(),output:'',closed:false,port:null};jobs.set(job.key,job);attach(r,job);
   try{
    const p=api.runtime.connect({name:'lingua:page'});job.port=p;
    p.onMessage.addListener(m=>{
     if(job.closed||jobs.get(job.key)!==job)return;
     if(m.type==='event'&&m.event?.type==='delta'){
      job.output+=String(m.event.content||'');
      for(const a of job.members)if(valid(a)){a.output=job.output;a.status='streaming';mark(a);}
     }else if(m.type==='done'){
      const final=String(m.text||'');if(!final.trim()){finishJob(job,'error','服务未返回译文');return;}
      job.output=final;job.cacheExpiresAt=Number(m.cacheExpiresAt)||0;finishJob(job,'done');
     }else if(m.type==='error'){finishJob(job,'error',m.message||'翻译未完成');}
    });
    p.onDisconnect.addListener(()=>{if(!job.closed)finishJob(job,'error','翻译连接中断，已保留部分译文');});
    p.postMessage({type:'start',id:crypto.randomUUID(),text:r.original,target:settings().target});
   }catch(e){finishJob(job,'error',String(e.message||e));}
  }
  function pump(){
   if(!enabled)return;
   const max=Math.max(1,Math.min(20,Number(settings().concurrency)||3));
   // Visible/near-visible records first. A shared request serves identical paragraphs.
   const queue=[...pending].sort((a,b)=>Number(visible(b.el))-Number(visible(a.el)));
   for(const r of queue){
    if(!valid(r)){pending.delete(r);continue;}
    const hit=cacheGet(r.key);if(hit!==undefined){pending.delete(r);r.output=hit;r.status='done';mark(r);continue;}
    if(!jobs.has(r.key)&&jobs.size>=max)continue;
    pending.delete(r);startJob(r);
   }
   if(!frame)notify();
  }
  function enqueue(r){if(!valid(r)||r.status==='done')return;const hit=cacheGet(r.key);if(hit!==undefined){r.output=hit;r.status='done';mark(r);return;}r.status='waiting';pending.add(r);mark(r);}
  function detach(r){pending.delete(r);dirty.delete(r);intersection?.unobserve(r.el);for(const job of jobs.values()){if(job.members.delete(r)&&!job.members.size){jobs.delete(job.key);job.closed=true;try{job.port?.disconnect();}catch{}}}restore(r);records.delete(r.el);}
  function retryRecord(r){if(!valid(r)||r.status!=='error')return;r.output='';restore(r);enqueue(r);pump();}
  function scan(){
   if(!enabled)return;scanning=true;
   for(const r of [...records.values()])if(!valid(r))detach(r);
   for(const el of document.querySelectorAll(selector)){
    if(records.size>=MAX_RECORDS)break;if(records.has(el)||skip(el))continue;
    const original=el.innerText?.trim();if(!original||original.length<2||Array.from(original).length>Math.min(40000,Math.max(500,Number(settings().maxChars)||12000)))continue;
    const key=JSON.stringify([context,original]);const r={el,original,key,signature:sourceSignature(el),epoch,status:'deferred',output:'',hidden:[],node:null,replaced:false};records.set(el,r);
    if(!settings().viewport||visible(el)||cacheGet(key)!==undefined)enqueue(r);else intersection?.observe(el);
   }
   scanning=false;pump();
  }
  function start(){
   if(!allowed()||mode()==='仅原文')return false;if(enabled)return true;
   enabled=true;epoch++;scanning=true;notify();
   if(settings().viewport)intersection=new IntersectionObserver(entries=>{for(const e of entries)if(e.isIntersecting){const r=records.get(e.target);intersection?.unobserve(e.target);if(r)enqueue(r);}pump();},{rootMargin:'200px'});
   if(settings().dynamic){observer=new MutationObserver(changes=>{if(changes.every(m=>{const t=m.target.nodeType===1?m.target:m.target.parentElement;return t?.closest(own)||m.type==='childList'&&[...m.addedNodes,...m.removedNodes].every(n=>n.nodeType===1&&n.matches('[data-lingua-result],[data-lingua-source]'));}))return;clearTimeout(timer);timer=setTimeout(scan,180);});observer.observe(document.body,{childList:true,subtree:true,characterData:true});}
   scan();return true;
  }
  function stop(){
   enabled=false;epoch++;observer?.disconnect();observer=null;intersection?.disconnect();intersection=null;clearTimeout(timer);if(frame)cancelAnimationFrame(frame);frame=0;
   for(const job of jobs.values()){job.closed=true;try{job.port?.disconnect();}catch{}}
   jobs.clear();pending.clear();dirty.clear();for(const r of records.values())restore(r);records.clear();notify();
  }
  function invalidate(next){if(next===context)return;context=next;cache.clear();bytes=0;}
  return {start,stop,stats,scan,retry(){for(const r of records.values())if(r.status==='error')retryRecord(r);pump();},invalidate,clearCache(){cache.clear();bytes=0;},capture(el){const r=records.get(el);return r?r.original:null;}};
 }
 globalThis.LinguaPageTranslation={create,selector};
})();
