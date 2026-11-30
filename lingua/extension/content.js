/* Lingua content surface; translated text is never inserted as HTML. */
(() => {
  const api=globalThis.chrome||globalThis.browser;
  if(window.top!==window)return;
  let config={},rule=null,protectedSite=false,configured=false,generation=0,enabled=false,observer=null,intersection=null;
  const applied=new Map(),queued=new Map(),ids=new Set(),videoState=new Map();
  const pageSelector='p,h1,h2,h3,h4,h5,h6,li,blockquote,dt,dd,figcaption,td,th';
  let motionPreference='system',leavingOverlay=null,skipped=new WeakMap(),panel=null,anchor=null,selectionTimer=0,mutationTimer=0,selectionId=null,selectionResize=null;
  const send=async message=>{const response=await api.runtime.sendMessage(message);if(!response?.ok)throw Object.assign(new Error(response?.error||'扩展通信失败'),{status:response?.status,code:response?.code});return response;};
  const css=String.raw, media=matchMedia('(prefers-reduced-motion: reduce)');
  const motionLevel=()=>motionPreference==='system'?(media.matches?'reduced':'full'):motionPreference;
  function updateMotion(){if(panel)panel.host.dataset.linguaMotion=motionLevel();if(motionLevel()==='off'&&leavingOverlay){leavingOverlay.remove();leavingOverlay=null;}}
  media.addEventListener('change',updateMotion);

  let fontLoad;
  function loadPanelFonts(){
    if(!fontLoad&&document.fonts&&typeof FontFace==='function'){
      fontLoad=Promise.allSettled([['Lingua UI Latin','Inter.woff2'],['Lingua UI CJK','NotoSansSC.woff2']].map(async([family,file])=>{
        const res=await fetch(api.runtime.getURL('fonts/'+file));if(!res.ok)throw Error('font resource unavailable');
        const face=new FontFace(family,await res.arrayBuffer(),{weight:'100 900',style:'normal'});await face.load();document.fonts.add(face);
      }));
    }
    return fontLoad||Promise.resolve();
  }
  function ui(){
    if(panel)return panel;
    void loadPanelFonts();
    const host=document.createElement('div');host.setAttribute('data-lingua-ui','');host.style.cssText='position:fixed;inset:0;z-index:2147483647;pointer-events:none';
    const root=host.attachShadow({mode:'closed'});
    const sheet=document.createElement('style');sheet.textContent=css`/* LINGUA_DESIGN_TOKENS */
      :host{font:400 13px/1.5 'Lingua UI Latin','Lingua UI CJK','Noto Sans CJK SC','PingFang SC','Microsoft YaHei',sans-serif;font-synthesis:none;font-optical-sizing:auto;color:#202632;--accent:#465ce5;--ease:cubic-bezier(.2,.8,.2,1)}
      *{box-sizing:border-box}button{font:inherit;font-synthesis:none;cursor:pointer;color:inherit;border:0;background:transparent;border-radius:7px;padding:7px 10px;transition:background var(--ds-feedback),transform var(--ds-feedback) var(--ease),opacity var(--ds-feedback)}
      button:hover{background:#eef1ff}button:active{transform:scale(.96)}button:focus-visible{outline:2px solid var(--accent);outline-offset:2px}
      .mark{display:grid;place-items:center;width:30px;height:30px;border-radius:9px;color:white;background:var(--accent);font-weight:700}
      .floating,.bubble,.card{pointer-events:auto;position:fixed;background:#fff;border:1px solid #e4e7ef;box-shadow:0 10px 32px #20325924;border-radius:12px;animation:enter .24s var(--ease) both}
      .floating{bottom:28px;right:24px;display:grid;place-items:center;width:42px;height:42px;padding:0;border-radius:12px;background:var(--accent);color:white;font-size:19px;font-weight:700}
      .floating:hover{background:#364cda;transform:translateY(-2px)}.bubble{padding:4px 8px;display:flex;gap:5px;align-items:center;color:var(--accent);font-weight:600}
      .card{width:min(360px,calc(100vw - 24px));max-height:min(460px,calc(100vh - 24px));overflow:auto;padding:16px}
      .header{display:flex;align-items:center;gap:9px;margin-bottom:12px}.header b{flex:1;font-size:14px}.muted{color:#7a8295;font-size:12px}
      .text{white-space:pre-wrap;overflow-wrap:anywhere;line-height:1.75;font-size:14px;max-height:250px;overflow:auto}
      .foot{display:flex;justify-content:flex-end;gap:6px;margin-top:14px;border-top:1px solid #edf0f5;padding-top:10px}.primary{background:var(--accent);color:white}.primary:hover{background:#374bd1}
      @keyframes enter{from{opacity:0;transform:translateY(5px) scale(.98)}to{opacity:1;transform:translateY(0) scale(1)}}.exit{animation:exit .18s var(--ease) both}@keyframes exit{to{opacity:0;transform:translateY(4px) scale(.98)}}
      @media(prefers-color-scheme:dark){:host{color:#e8eaf0}.bubble,.card{background:#222736;border-color:#343c50}.muted{color:#a5aabd}.foot{border-color:#343c50}button:hover{background:#303c66}.primary{background:#465ce5}}
      :host([data-lingua-motion=reduced]) *, :host([data-lingua-motion=reduced]) *::before, :host([data-lingua-motion=reduced]) *::after{transition-duration:90ms!important;animation-duration:90ms!important}
      :host([data-lingua-motion=reduced]) :is(.floating,.bubble,.card){animation-name:fade-in}
      :host([data-lingua-motion=reduced]) .exit{animation-name:fade-out}
      :host([data-lingua-motion=reduced]) button:active,:host([data-lingua-motion=reduced]) .floating:hover{transform:none}
      :host([data-lingua-motion=off]) *, :host([data-lingua-motion=off]) *::before, :host([data-lingua-motion=off]) *::after{animation:none!important;transition:none!important}
      @keyframes fade-in{from{opacity:0}to{opacity:1}}@keyframes fade-out{to{opacity:0}}
      .exit{pointer-events:none!important}
      .selection-card{padding:13px 15px;width:min(420px,calc(100vw - 24px));overflow:hidden;max-height:min(480px,calc(100vh - 24px));display:flex;flex-direction:column}
      .selection-card .header{margin-bottom:8px;gap:8px}.selection-card .mark{width:26px;height:26px;font-size:13px;border-radius:8px}.selection-card .header b{font-size:13px;font-weight:600}.selection-card .header .close{font-size:15px;padding:3px 7px;color:inherit}
      .selection-original{font-size:12px;color:#7a8295;white-space:pre-wrap;overflow-wrap:anywhere;max-height:85px;overflow:auto;border-bottom:1px solid #e4e7ef;padding:5px 0 9px;margin-bottom:8px}
      .selection-card{background:#fcfcff;border-color:#e6e5ed;border-radius:var(--ds-radius-popup);box-shadow:0 20px 54px #29244524,0 4px 12px #29244514;color:#242536;--accent:#7152d6;--ease:var(--ds-ease)}
      .selection-card .mark{background:#eee9fc;color:#7152d6;width:22px;height:22px;border-radius:7px}.selection-card .header{padding-bottom:8px;border-bottom:1px solid #e6e5ed}.selection-card .selection-original{background:#f3f2f8;border:0;border-radius:8px;padding:9px 11px;margin-bottom:12px;color:#777b8b}.selection-card .foot{border-color:#e6e5ed}.selection-card button:not(:disabled):hover,.bubble button:not(:disabled):hover{background:#f1eef7}.bubble .primary:not(:disabled):hover{background:#e4dcf9;color:#7152d6}
      .selection-card .text{min-height:68px;max-height:220px;overflow:auto;line-height:1.65;font-weight:500}
      .bubble{padding:5px;border-color:#e6e5ed;border-radius:12px;background:#fcfcff;color:#7152d6;box-shadow:0 7px 22px #2d274c20;gap:3px;animation-duration:var(--ds-enter);--ease:var(--ds-ease)}.bubble .primary{background:#eee9fc;color:#7152d6;font-weight:600}.bubble button{font-size:13px;padding:7px 9px;border-radius:8px}.bubble .sep{width:1px;height:20px;background:#e6e5ed}
      @media(prefers-color-scheme:dark){.selection-card,.bubble{background:#242431;color:#e9e8f2;border-color:#3b394a;--accent:#b7a3ff}.selection-card .selection-original{background:#2c2b3a;color:#a4a1b6}.selection-card .mark,.bubble .primary{background:#39314f;color:#b7a3ff}.selection-card .header,.selection-card .foot{border-color:#3b394a}.selection-card button:not(:disabled):hover,.bubble button:not(:disabled):hover{background:#353344}.bubble .primary:not(:disabled):hover{background:#46395e;color:#b7a3ff}.bubble .sep{background:#3b394a}}
      .bubble.exit,.selection-card.exit{animation-duration:var(--ds-exit)}

      .selection-card .foot{margin-top:10px;padding-top:8px;align-items:center}.selection-card .foot .muted{margin-right:auto}
      .selection-card .text::-webkit-scrollbar,.selection-original::-webkit-scrollbar{width:7px}.selection-card .text::-webkit-scrollbar-thumb,.selection-original::-webkit-scrollbar-thumb{background:#acb5c4;border-radius:8px;border:2px solid transparent;background-clip:padding-box}
      .selection-card .text.loading{color:#7a8295}.selection-card .text.error{color:#ba5151}
      @media(prefers-color-scheme:dark){.selection-original{color:#a5aabd;border-color:#343c50}.selection-card .text.error{color:#ef9a9a}}


    `.replaceAll('\\`','`');
    root.append(sheet);document.documentElement.append(host);
    panel={host,root,floating:null,overlay:null};updateMotion();return panel;
  }
  function place(node,rect){const width=node.getBoundingClientRect().width,height=node.getBoundingClientRect().height;node.style.left=Math.max(12,Math.min(innerWidth-width-12,rect.left))+'px';node.style.top=Math.max(12,Math.min(innerHeight-height-12,rect.bottom+10))+'px';}
  function removeOverlay(){
    if(selectionId){const id=selectionId;selectionId=null;void send({type:'lingua:cancel',id}).catch(()=>{});}
    selectionResize?.disconnect();selectionResize=null;
    if(leavingOverlay){leavingOverlay.remove();leavingOverlay=null;}
    if(!panel?.overlay)return;
    const n=panel.overlay;panel.overlay=null;n.inert=true;
    if(motionLevel()==='off'){n.remove();return;}
    leavingOverlay=n;n.classList.add('exit');
    const done=()=>{n.remove();if(leavingOverlay===n)leavingOverlay=null;};
    n.addEventListener('animationend',e=>{if(e.target===n)done()});setTimeout(done,motionLevel()==='reduced'?110:200);
  }
  function btn(label,action,className=''){const b=document.createElement('button');b.textContent=label;b.className=className;b.type='button';b.addEventListener('click',action);return b;}
  function card(title,message,rect){removeOverlay();const {root}=ui(),node=document.createElement('section');node.className='card';node.setAttribute('role','dialog');node.setAttribute('aria-label',title);const head=document.createElement('div');head.className='header';const logo=document.createElement('div');logo.className='mark';logo.textContent='译';const label=document.createElement('b');label.textContent=title;head.append(logo,label,btn('✕',removeOverlay));const text=document.createElement('div');text.className='text';text.textContent=message;const foot=document.createElement('div');foot.className='foot';node.append(head,text,foot);root.append(node);panel.overlay=node;place(node,rect||{left:innerWidth-380,bottom:60});return {node,text,foot};}
  async function request(text,operation,target,id){ids.add(id);try{const res=await send({type:'lingua:translate',id,text,operation,target});return res.skipped?null:res.text;}finally{ids.delete(id);}}
  function cancelAll(){for(const id of ids)void send({type:'lingua:cancel',id}).catch(()=>{});ids.clear();}
  function mode(){return rule?.action==='总是翻译'&&rule.mode?rule.mode:config.mode;}
  function skip(el){
    if(!el.isConnected||el.closest('[data-lingua-ui],[data-lingua-result],script,style,noscript,svg,video,audio,[hidden],[aria-hidden=true]'))return true;
    if(config.skipCode&&el.closest('code,pre,kbd,samp'))return true;
    if(config.skipInput&&el.closest('input,textarea,select,button,[contenteditable]'))return true;
    if(config.skipSelectors){try{if(el.closest(config.skipSelectors))return true;}catch{/* invalid selector ignored */}}
    if(config.privacy&&el.closest('form'))return true;
    const text=el.innerText?.trim();return !text||text.length<2||el.querySelector(pageSelector)!==null||el.getClientRects().length===0;
  }
  function apply(el,text,original,g){
    if(g!==generation||!enabled||!el.isConnected||el.innerText?.trim()!==original||applied.has(el)||!text)return;
    const n=document.createElement(el.tagName==='LI'?'span':'div');n.setAttribute('data-lingua-result','');n.textContent=text;n.lang=({'简体中文':'zh-Hans','繁體中文':'zh-Hant','English':'en','日本語':'ja','한국어':'ko','Français':'fr','Deutsch':'de'})[config.target]||'zh-Hans';
    const color=/^#[0-9a-f]{6}$/i.test(config.color||'')?config.color:'#465ce5',font=Math.max(70,Math.min(150,Number(config.fontSize)||100));
    n.style.cssText='display:block;white-space:pre-wrap;overflow-wrap:anywhere;margin:6px 0 10px;line-height:1.65;color:'+color+';font-size:'+font+'%;';
    if(config.style==='左侧细线')n.style.cssText+='border-left:2px solid '+color+';padding-left:10px;';
    if(config.style==='浅色背景')n.style.cssText+='background:'+color+'13;padding:7px 9px;border-radius:6px;';
    if(config.style==='虚线下划线')n.style.cssText+='border-bottom:1px dashed '+color+';';
    const was=el.style.display, contained=['LI','TD','TH','DT','DD','FIGCAPTION'].includes(el.tagName), hidden=[];
    if(contained){
      if(mode()==='仅译文'){
        // Preserve existing DOM nodes, event listeners, and table/list structure.
        for(const child of Array.from(el.childNodes)){
          if(child.nodeType===Node.TEXT_NODE){
            const wrapper=document.createElement('span');wrapper.hidden=true;child.before(wrapper);wrapper.append(child);hidden.push({wrapper});
          }else if(child.nodeType===Node.ELEMENT_NODE){
            hidden.push({element:child,display:child.style.display});child.style.display='none';
          }
        }
      }
      if(config.position==='段落上方')el.prepend(n);else el.append(n);
    }else{
      if(config.position==='段落上方')el.before(n);else el.after(n);
      if(mode()==='仅译文')el.style.display='none';
    }
    applied.set(el,{node:n,display:was,original,hidden});
    if(motionLevel()!=='off')n.animate(motionLevel()==='reduced'?[{opacity:0},{opacity:1}]:[{opacity:0,transform:'translateY(3px)'},{opacity:1,transform:'translateY(0)'}],{duration:motionLevel()==='reduced'?90:230,easing:'cubic-bezier(.2,.75,.25,1)'});
  }
  async function translateElement(el,g){
    if(g!==generation||!enabled||applied.has(el)||queued.has(el)||skip(el))return;
    const original=el.innerText.trim();if(skipped.get(el)===original)return;const limit=Math.min(40000,Math.max(500,Number(config.maxChars)||12000));
    if(Array.from(original).length>limit)return;
    const id=crypto.randomUUID();queued.set(el,id);
    try{const result=await request(original,'page',config.target,id);if(result===null){skipped.set(el,original);return;}apply(el,result,original,g);}
    catch(e){if(g===generation&&enabled&&!String(e.message).includes('取消')){
      if(e.status===401||e.status===403){stopPage();card('Lingua 网页翻译',e.message+'，请在高级设置中重新连接。');}
      else {skipped.set(el,original);console.debug('Lingua paragraph skipped:',e.message);}
    }}
    finally{if(queued.get(el)===id)queued.delete(el);}
  }
  function scan(){
    if(!enabled)return;const g=generation;
    for(const [el,v] of applied)if(!el.isConnected){v.node.remove();applied.delete(el);}
    for(const el of document.querySelectorAll(pageSelector)){
      if(applied.has(el)||queued.has(el)||skip(el))continue;
      if(config.viewport&&intersection)intersection.observe(el);else void translateElement(el,g);
    }
  }
  function startPage(){
    if(!configured||!config.enabled||protectedSite||rule?.action==='从不翻译'||mode()==='仅原文')return false;
    if(enabled)return true;enabled=true;generation++;
    if(config.viewport)intersection=new IntersectionObserver(entries=>{for(const entry of entries)if(entry.isIntersecting){intersection?.unobserve(entry.target);void translateElement(entry.target,generation);}}, {rootMargin:'200px'});
    if(config.dynamic){observer=new MutationObserver(records=>{if(records.every(r=>r.target.nodeType===1&&r.target.closest?.('[data-lingua-ui],[data-lingua-result]')))return;clearTimeout(mutationTimer);mutationTimer=setTimeout(scan,250);});observer.observe(document.body,{childList:true,subtree:true,characterData:true});}
    scan();syncFloating();return true;
  }
  function stopPage(){
    enabled=false;generation++;cancelAll();intersection?.disconnect();intersection=null;observer?.disconnect();observer=null;clearTimeout(mutationTimer);
    for(const [el,v] of applied){v.node.remove();if(el.isConnected)el.style.display=v.display;for(const item of v.hidden||[]){if(item.wrapper?.parentNode)item.wrapper.replaceWith(...item.wrapper.childNodes);if(item.element)item.element.style.display=item.display;}}
    applied.clear();queued.clear();skipped=new WeakMap();syncFloating();
  }
  function togglePage(){if(enabled){stopPage();return false;}if(!configured){card('Lingua 网页翻译','请先在扩展高级设置中连接 AIH Server。');return false;}return startPage();}
  function syncFloating(){
    if(!config.enabled||!config.floating||protectedSite||rule?.action==='从不翻译'){panel?.floating?.remove();if(panel)panel.floating=null;return;}
    const p=ui();
    if(!p.floating){p.floating=btn('译',()=>{const active=togglePage();if(!active&&!enabled&&mode()==='仅原文')card('网页翻译','当前显示模式为仅原文，请先修改设置。');},'floating');p.root.append(p.floating);}
    p.floating.textContent=enabled?'✓':'译';p.floating.title=enabled?'还原原文':'翻译当前网页';p.floating.setAttribute('aria-label',p.floating.title);
  }
  function selection(){
    const s=getSelection();if(!s||s.isCollapsed||!s.rangeCount)return null;
    const nodes=[s.anchorNode?.parentElement,s.focusNode?.parentElement];
    if(nodes.some(el=>!el||el.closest('input,textarea,[contenteditable],[data-lingua-ui],script,style')||config.privacy&&el.closest('form')))return null;
    const text=s.toString().trim();if(!text)return null;
    const max=Math.min(Math.max(100,Number(config.selectionMax)||5000),Math.max(500,Number(config.maxChars)||12000),40000);
    const range=s.getRangeAt(0);
    if(config.privacy&&range.cloneContents().querySelector('form,input,textarea,[contenteditable]'))return null;
    return {text,rect:range.getBoundingClientRect(),tooLong:Array.from(text).length>max};
  }
  const selectionTarget=()=>config.selectionTarget&&config.selectionTarget!=='跟随默认语言'?config.selectionTarget:config.target||'简体中文';
  const allowedSelection=()=>config.enabled&&config.selection&&!protectedSite&&rule?.action!=='从不翻译';
  function positionSelection(node,rect){
    const r=rect||{left:innerWidth-375,top:65,bottom:65};
    const width=node.offsetWidth,height=node.offsetHeight,above=r.top-12,below=innerHeight-r.bottom-12;
    let up=config.selectionPosition==='优先上方'||config.selectionPosition==='自动避让'&&below<height+10&&above>below;
    if(up&&above<height&&below>above)up=false;
    if(!up&&below<height&&above>below)up=true;
    node.style.left=Math.max(12,Math.min(innerWidth-width-12,r.left))+'px';
    node.style.top=Math.max(12,Math.min(innerHeight-height-12,up?r.top-height-8:r.bottom+8))+'px';
  }
  function selectionCard(text,rect){
    const v=card('划词翻译','正在翻译…',rect);v.node.classList.add('selection-card');v.node.dataset.selectionCard='true';
    const head=v.node.querySelector('.header');head.lastElementChild.classList.add('close');head.lastElementChild.setAttribute('aria-label','关闭翻译');
    const target=document.createElement('span');target.className='muted';target.textContent=selectionTarget();head.insertBefore(target,head.lastElementChild);
    if(config.selectionOriginal){const source=document.createElement('div');source.className='selection-original';source.textContent=text;v.node.insertBefore(source,v.text);}
    v.text.style.fontSize=Math.max(12,Math.min(20,Number(config.selectionFont)||17))+'px';v.text.classList.add('loading');v.text.setAttribute('role','status');v.text.setAttribute('aria-live','polite');
    const status=document.createElement('span');status.className='muted';status.textContent='AIH';v.foot.append(status);
    positionSelection(v.node,rect);
    if(typeof ResizeObserver==='function'){selectionResize=new ResizeObserver(()=>positionSelection(v.node,rect));selectionResize.observe(v.node);}
    return v;
  }
  async function translateSelection(text,rect,tooLong=false){
    if(!allowedSelection())return;
    const max=Math.min(Math.max(100,Number(config.selectionMax)||5000),Math.max(500,Number(config.maxChars)||12000),40000);
    if(tooLong||Array.from(text).length>max){const v=selectionCard('选区过长',rect);v.text.textContent='选区超过 '+max+' 字符，请缩小选区或使用工作台。';v.text.classList.remove('loading');return;}
    const v=selectionCard(text,rect);
    if(!configured){v.text.textContent='尚未配置 API Key 或模型，请打开 Lingua 扩展设置。';v.text.classList.remove('loading');return;}
    const id=crypto.randomUUID();selectionId=id;
    try{
      const result=await request(text,'selection',selectionTarget(),id);
      if(selectionId!==id||!v.node.isConnected||panel.overlay!==v.node)return;
      v.text.textContent=result??'';v.text.classList.remove('loading');
      const copyButton=btn('复制',async()=>{try{await navigator.clipboard.writeText(result);copyButton.textContent='已复制';setTimeout(()=>{if(copyButton.isConnected)copyButton.textContent='复制';},1200);}catch{copyButton.textContent='复制失败';}});
      v.foot.append(copyButton);if(config.selectionCopy)void navigator.clipboard.writeText(result).catch(()=>{if(v.node.isConnected)v.foot.firstChild.textContent='自动复制失败';});
    }catch(e){
      if(selectionId!==id||panel.overlay!==v.node)return;
      v.text.textContent=e.message;v.text.classList.remove('loading');v.text.classList.add('error');v.foot.append(btn('重试',()=>void translateSelection(text,rect)));
    }finally{if(selectionId===id)selectionId=null;}
  }
  function showSelection(){
    if(!allowedSelection()||config.selectionTrigger==='快捷键触发')return;
    const s=selection();if(!s)return;anchor=s.rect;
    if(config.selectionTrigger==='选中后自动翻译'){if(configured)void translateSelection(s.text,s.rect,s.tooLong);return;}
    removeOverlay();const p=ui(),n=document.createElement('div');n.className='bubble';
    const trigger=btn('译 · 翻译',()=>void translateSelection(s.text,s.rect,s.tooLong),'primary');trigger.setAttribute('aria-label','翻译选区');
    const sep=document.createElement('span');sep.className='sep';const copySource=btn('复制',async()=>{try{await navigator.clipboard.writeText(s.text);copySource.textContent='已复制';}catch{copySource.textContent='复制失败';}});n.append(trigger,sep,copySource);p.root.append(n);p.overlay=n;positionSelection(n,s.rect);
  }
  function scheduleSelection(){clearTimeout(selectionTimer);selectionTimer=setTimeout(showSelection,Math.max(0,Math.min(2000,Number(config.selectionDelay)||0)));}
  document.addEventListener('pointerup',e=>{if(e.button!==0||e.target.closest?.('[data-lingua-ui]'))return;scheduleSelection();});
  document.addEventListener('keyup',e=>{if(e.shiftKey&&['ArrowLeft','ArrowRight','ArrowUp','ArrowDown','Home','End'].includes(e.key))scheduleSelection();});
  document.addEventListener('keydown',e=>{if(e.key==='Escape'){clearTimeout(selectionTimer);removeOverlay();}});
  document.addEventListener('pointerdown',e=>{if(!e.target.closest?.('[data-lingua-ui]')){clearTimeout(selectionTimer);removeOverlay();}});
  window.addEventListener('resize',()=>{clearTimeout(selectionTimer);removeOverlay();});
  window.addEventListener('scroll',e=>{if(e.target===document||e.target===window){clearTimeout(selectionTimer);removeOverlay();}},{passive:true});
  function eligibleInput(el){
    if(!el||el.disabled||el.readOnly||el.closest?.('[data-lingua-ui]'))return false;
    if(!(el instanceof HTMLTextAreaElement||el instanceof HTMLInputElement&&['text','search'].includes(el.type)||el.isContentEditable))return false;
    if(/password|passcode|token|secret|credit|card|otp|email|account|payment|phone/i.test([el.name,el.id,el.autocomplete,el.getAttribute('aria-label')].join(' ')))return false;
    if(config.privacy&&el.closest('form')?.querySelector('input[type=password],input[autocomplete*=cc-],input[autocomplete=one-time-code]'))return false;
    return true;
  }
  let inputBusy=false;
  document.addEventListener('input',async e=>{
    if(!config.enabled||!config.input||protectedSite||rule?.action==='从不翻译'||inputBusy||e.isComposing)return;
    const el=e.target;if(!eligibleInput(el))return;const editable=el.isContentEditable,raw=editable?el.innerText:el.value;
    if(!raw?.endsWith('   ')||raw.trim().length<2)return;
    inputBusy=true;const rect=el.getBoundingClientRect(),v=card('输入框翻译','正在翻译…',rect);
    try{const result=await request(raw.slice(0,-3),'replace',config.inputTarget,crypto.randomUUID());v.text.textContent=result;
      const replace=()=>{if(!el.isConnected||(editable?el.innerText:el.value)!==raw){v.text.textContent='原输入已变化，请重新翻译。';return;}
        if(editable)el.textContent=result;else{const proto=el instanceof HTMLTextAreaElement?HTMLTextAreaElement.prototype:HTMLInputElement.prototype;Object.getOwnPropertyDescriptor(proto,'value').set.call(el,result);}el.dispatchEvent(new InputEvent('input',{bubbles:true,inputType:'insertReplacementText',data:result}));removeOverlay();};
      v.foot.append(btn('取消',removeOverlay),btn('替换原文',replace,'primary'));if(!config.inputConfirm)replace();
    }catch(error){v.text.textContent=error.message;}finally{inputBusy=false;}
  },true);
  function cleanVideos(){for(const [video,s] of videoState){s.overlay.remove();for(const [track,handler] of s.handlers)track.removeEventListener('cuechange',handler);videoState.delete(video);}}
  function scanVideos(){
    if(!config.enabled||!config.subtitle||protectedSite||rule?.action==='从不翻译'||config.subtitleMode==='原字幕'){cleanVideos();return;}
    for(const [video,s] of videoState)if(!video.isConnected){s.overlay.remove();videoState.delete(video);}
    for(const video of document.querySelectorAll('video')){
      if(videoState.has(video)||!video.textTracks?.length)continue;
      const tracks=Array.from(video.textTracks).filter(t=>t.mode!=='disabled');if(!tracks.length)continue;
      const overlay=document.createElement('div');overlay.setAttribute('data-lingua-ui','');overlay.style.cssText='position:fixed;pointer-events:none;z-index:2147483646;background:#111c;color:#fff;text-align:center;padding:5px 10px;border-radius:5px;display:none;white-space:pre-wrap;line-height:1.45;font-size:'+(config.subtitleSize==='大'?22:config.subtitleSize==='小'?14:18)+'px';
      document.documentElement.append(overlay);const state={overlay,handlers:[],revision:0,last:''};videoState.set(video,state);
      for(const track of tracks){const handler=async()=>{const text=Array.from(track.activeCues||[]).map(cue=>String(cue.text||'').replace(/<[^>]*>/g,'')).join('\n').trim();if(text===state.last)return;state.last=text;const rev=++state.revision;if(!text){overlay.style.display='none';return;}
        try{const result=await request(text,'batch',config.target,crypto.randomUUID());if(rev!==state.revision||!videoState.has(video))return;const rect=video.getBoundingClientRect();overlay.textContent=result;overlay.style.left=Math.max(0,rect.left+rect.width*.1)+'px';overlay.style.width=Math.max(0,rect.width*.8)+'px';overlay.style.top=Math.max(0,rect.bottom-90)+'px';overlay.style.display='block';}
        catch{overlay.style.display='none';}};track.addEventListener('cuechange',handler);state.handlers.push([track,handler]);void handler();}
    }
  }
  async function refresh(){
    try{const next=await send({type:'lingua:preferences'});const was=enabled,previous=JSON.stringify(config);config=next.config||{};motionPreference=next.motion||'system';updateMotion();rule=next.rule;configured=next.configured===true;protectedSite=next.protected===true;
      if(config.privacy&&document.querySelector('input[type=password]'))protectedSite=true;
      if(previous!==JSON.stringify(config)){clearTimeout(selectionTimer);removeOverlay();if(was)stopPage();}
      if(!configured||!config.enabled||protectedSite||rule?.action==='从不翻译'){stopPage();removeOverlay();cleanVideos();}
      else if(config.auto&&rule?.action!=='手动翻译'||rule?.action==='总是翻译'||was)startPage();
      syncFloating();scanVideos();
    }catch{stopPage();}
  }
  api.runtime.onMessage.addListener((m,_s,reply)=>{
    if(m.type==='lingua:toggle-page'){reply({ok:true,enabled:togglePage(),configured});return;}
    if(m.type==='lingua:page-state'){reply({ok:true,enabled,protected:protectedSite,configured});return;}
    if(m.type==='lingua:select-command'){const s=selection();if(s&&allowedSelection())void translateSelection(s.text,s.rect,s.tooLong);reply({ok:true,started:!!s&&allowedSelection()});return;}
    if(m.type==='lingua:preferences-changed'){void refresh();reply({ok:true});}
  });
  setInterval(()=>{if(config.subtitle)scanVideos();},2000);
  void refresh();
})();
