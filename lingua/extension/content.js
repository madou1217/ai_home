/* Lingua content surface; translated text is never inserted as HTML. */
(() => {
  const api=globalThis.chrome||globalThis.browser;
  if(window.top!==window||globalThis.__linguaContentMounted)return;globalThis.__linguaContentMounted=true;
  let config={},rule=null,protectedSite=false,configured=false,generation=0,enabled=false,observer=null,intersection=null;
  const ids=new Set(),videoState=new Map();
  const pageSelector='p,h1,h2,h3,h4,h5,h6,li,blockquote,dt,dd,figcaption,td,th';
  let selectionView=null,selectionTheme='system',selectionModel='',motionPreference='system',leavingOverlay=null,skipped=new WeakMap(),panel=null,anchor=null,selectionTimer=0,mutationTimer=0,selectionId=null,selectionResize=null;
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
  function updateGlassTheme(){panel?.host.classList.toggle('glass-dark',selectionTheme==='dark'||selectionTheme==='system'&&matchMedia('(prefers-color-scheme: dark)').matches);}
  matchMedia('(prefers-color-scheme: dark)').addEventListener('change',updateGlassTheme);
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
      /* V4.1 liquid-glass surfaces, no nested button bezel. */
      .bubble,.floating{--glass-ink:#58429b;--glass-top:rgba(255,255,255,.98);--glass-bottom:rgba(236,234,245,.94);--glass-edge:rgba(156,144,189,.48);--glass-sheen:rgba(255,255,255,.88);color:var(--glass-ink);background:linear-gradient(180deg,var(--glass-top),var(--glass-bottom));border:1px solid var(--glass-edge);box-shadow:inset 0 0 0 1px #ffffff75,0 2px 4px #30244b12,0 7px 18px #30244b23;isolation:isolate;backdrop-filter:blur(12px) saturate(135%);-webkit-backdrop-filter:blur(12px) saturate(135%);transition:box-shadow var(--ds-feedback) var(--ease),filter var(--ds-feedback),transform var(--ds-feedback) var(--ease)}
      .bubble{width:84px;height:32px;padding:0;display:block;border-radius:16px;animation:glass-enter var(--ds-enter) var(--ease) both}
      .bubble::before,.floating::before{content:'';position:absolute;inset:2px 5px auto;height:8px;border-radius:10px;background:linear-gradient(180deg,var(--glass-sheen),transparent);pointer-events:none;z-index:-1}
      .bubble button{display:flex;align-items:center;justify-content:center;gap:7px;width:100%;height:100%;padding:0 7px;border-radius:15px;font-size:13px;font-weight:500;color:inherit;background:transparent}
      .bubble button:hover,.bubble button:active{background:transparent;color:inherit;transform:none}
      .bubble:hover,.floating:hover{background:linear-gradient(180deg,var(--glass-top),var(--glass-bottom));filter:brightness(1.035);box-shadow:inset 0 0 0 1px #ffffff90,0 3px 6px #30244b18,0 9px 22px #30244b28;transform:translateY(-1px)}
      .bubble:active,.floating:active{transform:scale(.985);filter:brightness(.97)}
      .bubble .trigger-glyph{display:grid;place-items:center;width:19px;height:20px;flex:none}
      .bubble svg,.floating svg{width:18px;height:18px;fill:none;stroke:currentColor;stroke-width:1.55;stroke-linecap:round;stroke-linejoin:round}
      .floating{width:40px;height:40px;border-radius:20px;padding:0;display:grid;place-items:center}
      .floating svg{width:20px;height:20px}
      .floating[data-phase=done]{--glass-ink:#527d63}
      @keyframes glass-enter{from{opacity:0;transform:translateY(3px) scale(.96)}to{opacity:1;transform:none}}
      :host(.glass-dark) :is(.bubble,.floating){--glass-ink:#d8caff;--glass-top:rgba(69,66,83,.97);--glass-bottom:rgba(48,44,64,.96);--glass-edge:rgba(172,164,196,.55);--glass-sheen:rgba(255,255,255,.22);box-shadow:inset 0 0 0 1px #ffffff18,0 3px 5px #0003,0 8px 20px #0005}
      @media(prefers-reduced-transparency:reduce){.bubble,.floating{backdrop-filter:none;-webkit-backdrop-filter:none;background:#f6f3fb}:host(.glass-dark) :is(.bubble,.floating){background:#393548}}
      @media(prefers-contrast:more){.bubble,.floating{backdrop-filter:none;-webkit-backdrop-filter:none;background:#fff;border-color:#58429b}:host(.glass-dark) :is(.bubble,.floating){background:#302c40;border-color:#d8caff}}
      :host([data-lingua-motion=reduced]) .bubble{animation-name:fade-in}
      :host([data-lingua-motion=reduced]) :is(.bubble,.floating):is(:hover,:active){transform:none}
      :host([data-lingua-motion=off]) :is(.bubble,.floating):is(:hover,:active){transform:none}
      .page-ring{position:absolute;inset:-2px;border:2px solid transparent;border-radius:50%;pointer-events:none}
      .floating[data-phase=working] .page-ring{border-top-color:#7152d6;border-right-color:#b7a3ff;animation:page-spin 850ms linear infinite}
      .floating[data-phase=done] .page-ring{border-color:#6b9c80}
      .floating[data-phase=partial] .page-ring{border-color:#c39854}
      .floating[data-phase=viewport] .page-ring{border-color:#b7a3ff}
      @keyframes page-spin{to{transform:rotate(360deg)}}
      .page-progress{pointer-events:auto;position:fixed;bottom:27px;right:76px;max-width:min(310px,calc(100vw - 100px));padding:9px 12px;border:1px solid #e6e5ed;border-radius:12px;background:#fcfcff;box-shadow:0 5px 20px #30244b16;color:#242536;display:grid;grid-template-columns:1fr auto;gap:3px 8px;animation:fade-in 150ms ease both}
      .page-progress[hidden],.page-progress [hidden]{display:none!important}
      .page-meter{grid-column:1/-1;height:3px;background:#e9e5f1;border-radius:3px;overflow:hidden;margin-top:3px}
      .page-meter>span{display:block;width:100%;height:100%;transform-origin:left center;transform:scaleX(0);background:#7152d6;border-radius:3px;transition:transform 180ms cubic-bezier(.2,.78,.24,1)}
      .page-progress[data-phase=done] .page-meter>span{background:#6b9c80}
      :host(.glass-dark) .page-meter{background:#3b394a}
      .page-label{font-weight:500;font-size:12px}.page-detail{grid-column:1;white-space:normal;font-size:11px;color:#777b8b}
      .page-retry{grid-column:2;grid-row:1/3;align-self:center;background:#eee9fc;color:#7152d6;padding:4px 8px;font-size:12px}
      :host(.glass-dark) .page-progress{background:#242431;border-color:#3b394a;color:#e9e8f2}
      :host(.glass-dark) .page-detail{color:#a4a1b6}
      :host([data-lingua-motion=reduced]) .page-ring{animation:none!important;border-color:#b7a3ff}
      .selection-quick{pointer-events:auto;position:fixed}.selection-quick.exit{pointer-events:none;animation:exit var(--ds-exit) var(--ds-ease) both}



    `.replaceAll('\\`','`');
    root.append(sheet);document.documentElement.append(host);
    panel={host,root,floating:null,overlay:null};updateMotion();updateGlassTheme();return panel;
  }
  function place(node,rect){const width=node.getBoundingClientRect().width,height=node.getBoundingClientRect().height;node.style.left=Math.max(12,Math.min(innerWidth-width-12,rect.left))+'px';node.style.top=Math.max(12,Math.min(innerHeight-height-12,rect.bottom+10))+'px';}
  function removeOverlay(){
    if(selectionView){selectionView.dispose();selectionView=null;}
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
  let pageState={enabled:false,phase:'idle',total:0,done:0,waiting:0,streaming:0,failed:0,deferred:0};
  let cacheAllowed=true,cacheDaysEffective=7,serverCache=false,pendingStart=false,startSequence=0;
  const page=LinguaPageTranslation.create({settings:()=>({...config,serverCache,cache:config.cache===true&&cacheAllowed,cacheDays:Math.min(Number(config.cacheDays)||7,cacheDaysEffective)}),allowed:()=>configured&&config.enabled&&!protectedSite&&rule?.action!=='从不翻译',mode,motion:motionLevel,onChange:state=>{pageState=state;enabled=state.enabled;syncFloating();}});
  function applyCacheContext(next){const previous=pageContext;pageContext=String(next.cacheContext||'');cacheAllowed=next.cacheAllowed!==false;cacheDaysEffective=Number(next.cacheDaysEffective)||7;serverCache=next.serverCache===true;if(previous!==pageContext)page.invalidate(pageContext);}
  function startPage(){return page.start();}
  function stopPage(){startSequence++;pendingStart=false;page.stop();}
  async function togglePage(){
    if(enabled||pendingStart){stopPage();return false;}
    if(!configured){card('Lingua 网页翻译','请先在扩展高级设置中配置 API Key。');return false;}
    if(mode()==='仅原文')return false;
    if(!serverCache)return startPage();
    const sequence=++startSequence;pendingStart=true;syncFloating();
    try{const next=await send({type:'lingua:cache-context'});if(sequence!==startSequence)return false;applyCacheContext(next);}
    catch{if(sequence!==startSequence)return false;cacheAllowed=false;page.clearCache();}
    finally{if(sequence===startSequence){pendingStart=false;syncFloating();}}
    return sequence===startSequence&&startPage();
  }
  const glassGlyph='<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M3 5h12M9 3v2M6 5c0 7 5 10 9 11M12 5c0 6-4 10-9 12M13 21l5-12 5 12M15 17h6"/></svg>';
  function syncFloating(){
    if(!config.enabled||!config.floating||protectedSite||rule?.action==='从不翻译'){panel?.floating?.remove();panel?.pageStatus?.remove();if(panel){panel.floating=null;panel.pageStatus=null;}return;}
    const p=ui();
    if(!p.floating){
      p.floating=btn('',async()=>{const active=await togglePage();if(!active&&!enabled&&mode()==='仅原文')card('网页翻译','当前显示模式为仅原文，请先修改设置。');},'floating');
      p.floating.innerHTML=glassGlyph+'<span class="page-ring" aria-hidden="true"></span>';p.root.append(p.floating);
      const status=document.createElement('div');status.className='page-progress';status.setAttribute('role','status');
      const label=document.createElement('span'),detail=document.createElement('small'),retry=btn('重试',()=>page.retry(),'page-retry');
      label.className='page-label';detail.className='page-detail';
      const meter=document.createElement('div');meter.className='page-meter';meter.setAttribute('role','progressbar');meter.setAttribute('aria-label','网页翻译进度');meter.setAttribute('aria-valuemin','0');meter.setAttribute('aria-valuemax','100');meter.append(document.createElement('span'));
      status.append(label,detail,retry,meter);p.root.append(status);p.pageStatus=status;
    }
    const s=pageState,working=pendingStart||s.phase==='working';
    const phase=pendingStart?'working':s.phase;if(p.floating.dataset.phase!==phase)p.floating.innerHTML=(s.phase==='done'?'<svg viewBox="0 0 24 24" aria-hidden="true"><path d="m5 12 4 4 10-10"/></svg>':glassGlyph)+'<span class="page-ring" aria-hidden="true"></span>';
    p.floating.dataset.phase=phase;p.floating.setAttribute('aria-pressed',String(enabled));p.floating.setAttribute('aria-busy',String(working));
    const title=pendingStart?'取消启动':enabled?'还原原文':'翻译当前网页';p.floating.title=title;p.floating.setAttribute('aria-label',title);
    const status=p.pageStatus;status.hidden=!enabled&&!pendingStart;status.dataset.phase=s.phase;
    status.querySelector('.page-label').textContent=pendingStart?'正在检查缓存':working?'正在翻译':s.phase==='partial'?'部分译文未完成':s.phase==='viewport'?'当前视区已完成':s.phase==='empty'?'没有可翻译段落':'网页翻译完成';
    status.querySelector('.page-detail').textContent=s.total?(`已完成 ${s.done}/${s.total} · 翻译中 ${s.streaming} · 待翻译 ${s.waiting+s.deferred}`+(s.failed?` · 失败 ${s.failed}`:'')):'正在识别段落';
    status.querySelector('.page-retry').hidden=!s.failed;
    const fraction=s.total?s.done/s.total:0;const meter=status.querySelector('.page-meter');meter.hidden=!s.total;meter.setAttribute('aria-valuenow',String(Math.round(fraction*100)));meter.firstElementChild.style.transform='scaleX('+fraction+')';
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
  function translateSelection(text,rect,tooLong=false){
    if(!allowedSelection())return;
    clearTimeout(selectionTimer);removeOverlay();if(leavingOverlay){leavingOverlay.remove();leavingOverlay=null;}const p=ui(),node=document.createElement('div');node.className='selection-quick';node.dataset.selectionCard='true';p.root.append(node);p.overlay=node;
    const position=()=>positionSelection(node,rect);
    selectionView=LinguaBrowserSelection.mount({node,text,target:selectionTarget(),config,theme:selectionTheme,motion:motionPreference,defaultModel:selectionModel,configured,send,fontsReady:loadPanelFonts,position,remove:removeOverlay,tooLong});
    position();if(typeof ResizeObserver==='function'){selectionResize=new ResizeObserver(position);selectionResize.observe(node);}
  }
  function showSelection(){
    if(selectionView?.pinned)return;
    if(!allowedSelection()||config.selectionTrigger==='快捷键触发')return;
    const s=selection();if(!s)return;anchor=s.rect;if(panel?.overlay?.classList.contains('bubble')&&panel.overlay._linguaSource===s.text)return;
    if(config.selectionTrigger==='选中后自动翻译'){void translateSelection(s.text,s.rect,s.tooLong);return;}
    removeOverlay();if(leavingOverlay){leavingOverlay.remove();leavingOverlay=null;}const p=ui(),n=document.createElement('div');n.className='bubble';n._linguaSource=s.text;
    const trigger=btn('翻译',()=>void translateSelection(s.text,s.rect,s.tooLong));trigger.setAttribute('aria-label','翻译选中内容');
    const glyph=document.createElement('span');glyph.className='trigger-glyph';glyph.setAttribute('aria-hidden','true');glyph.innerHTML='<svg viewBox="0 0 24 24"><path d="M3 5h12M9 3v2M6 5c0 7 5 10 9 11M12 5c0 6-4 10-9 12M13 21l5-12 5 12M15 17h6"/></svg>';trigger.prepend(glyph);n.append(trigger);p.root.append(n);p.overlay=n;positionSelection(n,s.rect);
  }
  function scheduleSelection(){clearTimeout(selectionTimer);selectionTimer=setTimeout(showSelection,Math.max(0,Math.min(2000,Number(config.selectionDelay)||0)));}
  // Ctrl+left uses the hit paragraph, not the previous text selection.
  let chord=null,blockContextUntil=0,blockContextPoint=null;
  function paragraphAt(target){
    const el=target?.closest?.(pageSelector);
    if(!el||el.closest('[data-lingua-ui],[data-lingua-result],input,textarea,button,[contenteditable],script,style,.notranslate')||config.privacy&&el.closest('form')||config.skipCode&&el.closest('pre,code,kbd,samp'))return null;
    if(config.skipSelectors){try{if(el.closest(config.skipSelectors))return null;}catch{}}
    const text=page.capture(el)||el.innerText?.trim();if(!text)return null;
    const max=Math.min(Math.max(100,Number(config.selectionMax)||5000),Math.max(500,Number(config.maxChars)||12000),40000);
    return {text,rect:el.getBoundingClientRect(),tooLong:Array.from(text).length>max};
  }
  document.addEventListener('pointerdown',e=>{
    if(e.button!==0||!e.ctrlKey||e.metaKey||e.altKey||e.shiftKey||!allowedSelection()||e.target.closest?.('[data-lingua-ui],a[href]'))return;
    const p=paragraphAt(e.target);if(!p)return;chord={...p,x:e.clientX,y:e.clientY};clearTimeout(selectionTimer);e.preventDefault();blockContextUntil=performance.now()+700;blockContextPoint={x:e.clientX,y:e.clientY};
  },true);
  document.addEventListener('contextmenu',e=>{if(chord||blockContextPoint&&performance.now()<blockContextUntil&&Math.hypot(e.clientX-blockContextPoint.x,e.clientY-blockContextPoint.y)<12){e.preventDefault();e.stopPropagation();}},true);
  document.addEventListener('pointerup',e=>{
    if(chord){const p=chord;chord=null;clearTimeout(selectionTimer);if(Math.hypot(e.clientX-p.x,e.clientY-p.y)<6){e.preventDefault();e.stopPropagation();void translateSelection(p.text,p.rect,p.tooLong);}return;}
    if(e.button!==0||e.target.closest?.('[data-lingua-ui]')||e.ctrlKey||e.metaKey||e.altKey)return;scheduleSelection();
  },true);
  document.addEventListener('pointercancel',()=>{chord=null;});
  document.addEventListener('keyup',e=>{if(e.shiftKey&&['ArrowLeft','ArrowRight','ArrowUp','ArrowDown','Home','End'].includes(e.key))scheduleSelection();});
  document.addEventListener('keydown',e=>{if(e.key==='Escape'&&!e.defaultPrevented){clearTimeout(selectionTimer);if(selectionView)void selectionView.close();else removeOverlay();}});
  document.addEventListener('pointerdown',e=>{if(!e.target.closest?.('[data-lingua-ui]')){clearTimeout(selectionTimer);if(!selectionView?.pinned)removeOverlay();}});
  window.addEventListener('resize',()=>{clearTimeout(selectionTimer);if(!selectionView?.pinned)removeOverlay();});
  window.addEventListener('scroll',e=>{if(e.target===document||e.target===window){clearTimeout(selectionTimer);if(!selectionView?.pinned)removeOverlay();}},{passive:true});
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
  let pageContext='';
  async function refresh(){
    try{const next=await send({type:'lingua:preferences'});const was=enabled,previous=JSON.stringify(config);config=next.config||{};const previousContext=pageContext;applyCacheContext(next);if(previousContext!==pageContext&&was)stopPage();motionPreference=next.motion||'system';selectionTheme=next.theme||'system';selectionModel=next.defaultModel||'';updateMotion();updateGlassTheme();rule=next.rule;configured=next.configured===true;protectedSite=next.protected===true;
      if(config.privacy&&document.querySelector('input[type=password]'))protectedSite=true;
      if(previous!==JSON.stringify(config)){clearTimeout(selectionTimer);removeOverlay();if(was)stopPage();}
      if(!configured||!config.enabled||protectedSite||rule?.action==='从不翻译'){stopPage();removeOverlay();cleanVideos();}
      else if(config.auto&&rule?.action!=='手动翻译'||rule?.action==='总是翻译'||was)startPage();
      syncFloating();scanVideos();
    }catch{stopPage();}
  }
  api.runtime.onMessage.addListener((m,_s,reply)=>{
    if(m.type==='lingua:toggle-page'){void togglePage().then(()=>reply({ok:true,...pageState,configured}));return true;}
    if(m.type==='lingua:page-state'){reply({ok:true,...pageState,protected:protectedSite,configured});return;}
    if(m.type==='lingua:select-command'){const s=selection();if(s&&allowedSelection())void translateSelection(s.text,s.rect,s.tooLong);reply({ok:true,started:!!s&&allowedSelection()});return;}
    if(m.type==='lingua:cache-cleared'){page.clearCache();reply({ok:true});return;}
    if(m.type==='lingua:preferences-changed'){void refresh();reply({ok:true});}
  });
  setInterval(()=>{if(config.subtitle)scanVideos();},2000);
  void refresh();
})();
