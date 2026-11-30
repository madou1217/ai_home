/* Unified, keyboard-accessible select popup. Native <select> remains the form
   value source, so existing delegated actions, import/export and tests still work. */
(()=>{
  let session=null, exiting=null, serial=0;
  const eligible=s=>s instanceof HTMLSelectElement&&!s.multiple&&s.size<=1&&!s.disabled&&!s.closest('[inert],[hidden]');
  const mode=()=>document.documentElement.dataset.motion;
  function close(restore=false,immediate=false){
    if(!session)return;
    const {select,menu}=session;session=null;
    select.removeAttribute('aria-expanded');select.removeAttribute('aria-controls');select.removeAttribute('aria-activedescendant');
    if(restore&&select.isConnected&&!select.closest('[inert]'))select.focus({preventScroll:true});
    if(exiting){exiting.remove();exiting=null;}
    if(immediate||mode()==='off'||!menu.isConnected){menu.remove();return;}
    exiting=menu;menu.classList.add('closing');menu.inert=true;
    const done=()=>{menu.remove();if(exiting===menu)exiting=null;};
    menu.addEventListener('animationend',done,{once:true});setTimeout(done,180);
  }
  function place(){
    const s=session;if(!s)return;
    if(!eligible(s.select)||!s.select.getClientRects().length){close(false,true);return;}
    const r=s.select.getBoundingClientRect(),w=innerWidth,h=innerHeight;
    if(r.bottom<0||r.top>h||r.right<0||r.left>w){close(false,true);return;}
    const width=Math.min(w-16,Math.max(r.width,s.options.length>12?260:160,Math.min(420,s.longest*7+42)));
    const below=h-r.bottom-12,above=r.top-12,flip=below<180&&above>below;
    const max=Math.max(70,Math.min(340,flip?above:below));
    Object.assign(s.menu.style,{width:width+'px',maxHeight:max+'px',left:Math.max(8,Math.min(w-width-8,r.left))+'px'});
    s.menu.classList.toggle('above',flip);
    const modalRect=s.modal?.getBoundingClientRect();
    const offsetX=modalRect?.left||0,offsetY=modalRect?.top||0;
    s.menu.style.left=Math.max(8,Math.min(w-width-8,r.left))-offsetX+'px';
    s.menu.style.top=(flip?Math.max(8,r.top-5-s.menu.offsetHeight):Math.min(h-8-s.menu.offsetHeight,r.bottom+5))-offsetY+'px';
  }
  function focusIndex(index,scroll=true){
    const s=session;if(!s)return;
    s.active=index;
    for(const row of s.list.querySelectorAll('[role=option]'))row.classList.toggle('active',Number(row.dataset.index)===index);
    const row=s.list.querySelector('[data-index="'+index+'"]');
    const focus=s.search||s.select;
    if(row){focus.setAttribute('aria-activedescendant',row.id);if(scroll)row.scrollIntoView({block:'nearest'});}
    else focus.removeAttribute('aria-activedescendant');
  }
  function draw(query=''){
    const s=session;if(!s)return;
    s.list.replaceChildren();s.visible=[];let group=null;
    const needle=query.trim().toLocaleLowerCase();
    for(const opt of s.options){
      if(needle&&!opt.text.toLocaleLowerCase().includes(needle)&&!opt.value.toLocaleLowerCase().includes(needle))continue;
      if(opt.group&&opt.group!==group){const label=document.createElement('div');label.className='lingua-select-group';label.textContent=opt.group;s.list.append(label);}
      group=opt.group;
      const row=document.createElement('div');row.id=s.list.id+'-'+opt.index;row.className='lingua-select-option';row.dataset.index=opt.index;row.setAttribute('role','option');row.setAttribute('aria-selected',String(opt.index===s.select.selectedIndex));row.setAttribute('aria-disabled',String(opt.disabled));
      const text=document.createElement('span');text.textContent=opt.text;const tick=document.createElement('span');tick.className='select-tick';tick.textContent='✓';tick.setAttribute('aria-hidden','true');row.append(text,tick);s.list.append(row);
      if(!opt.disabled)s.visible.push(opt.index);
    }
    if(!s.list.children.length){const empty=document.createElement('div');empty.className='lingua-select-empty';empty.textContent='没有匹配项';s.list.append(empty);}
    focusIndex(s.visible.includes(s.select.selectedIndex)?s.select.selectedIndex:s.visible[0]??-1,false);place();
  }
  function choose(index){
    const s=session;if(!s||!s.visible.includes(index)||!eligible(s.select))return;
    const el=s.select,changed=el.selectedIndex!==index;close(true);
    if(changed){el.selectedIndex=index;el.dispatchEvent(new Event('input',{bubbles:true}));el.dispatchEvent(new Event('change',{bubbles:true}));}
  }
  function open(select){
    if(!eligible(select))return;if(session?.select===select){close(true);return;}
    close(false,true);if(exiting){exiting.remove();exiting=null;}
    const options=[...select.options].map((o,index)=>({index,text:o.label,value:o.value,group:o.parentElement.tagName==='OPTGROUP'?o.parentElement.label:null,disabled:o.disabled||o.parentElement.tagName==='OPTGROUP'&&o.parentElement.disabled}));
    if(!options.length)return;
    const menu=document.createElement('div');menu.className='lingua-select-menu';menu.setAttribute('aria-label',select.getAttribute('aria-label')||'选择选项');
    const list=document.createElement('div');list.className='lingua-select-list';list.id='lingua-options-'+ ++serial;list.setAttribute('role','listbox');
    const modal=select.closest('#overlay');let search=null;
    if(options.length>12){search=document.createElement('input');search.className='lingua-select-search';search.placeholder='搜索选项…';search.setAttribute('aria-label','搜索选项');search.setAttribute('role','combobox');search.setAttribute('aria-autocomplete','list');search.setAttribute('aria-controls',list.id);search.setAttribute('aria-expanded','true');menu.append(search);}
    menu.append(list);
    // Modal overlay is a separate focus scope; menu must stay inside it.
    (modal||document.body).append(menu);
    session={select,menu,list,search,options,modal,visible:[],active:-1,longest:Math.max(...options.map(o=>o.text.length))};
    select.setAttribute('aria-expanded','true');select.setAttribute('aria-controls',list.id);
    list.addEventListener('pointermove',e=>{const row=e.target.closest('[data-index]');if(row&&session?.visible.includes(+row.dataset.index))focusIndex(+row.dataset.index,false);});
    list.addEventListener('pointerdown',e=>e.preventDefault());
    list.addEventListener('click',e=>{const row=e.target.closest('[data-index]');if(row)choose(+row.dataset.index);});
    search?.addEventListener('input',()=>draw(search.value));
    draw();(search||select).focus({preventScroll:true});focusIndex(session.active);place();
  }
  document.addEventListener('pointerdown',e=>{
    const sel=e.target.closest?.('select');
    if(eligible(sel)&&e.button===0){e.preventDefault();open(sel);return;}
    if(session&&!session.menu.contains(e.target))close(false);
  },true);
  // Pointerdown prevention suppresses the platform picker; suppress click default too.
  document.addEventListener('click',e=>{const sel=e.target.closest?.('select');if(eligible(sel)){e.preventDefault();if(e.detail===0&&!session)open(sel);}},true);
  document.addEventListener('keydown',e=>{
    if(e.isComposing)return;
    const s=session,sel=e.target.closest?.('select');
    if(!s){if(eligible(sel)&&['Enter',' ','ArrowDown','ArrowUp','F4'].includes(e.key)){e.preventDefault();e.stopImmediatePropagation();open(sel);}return;}
    if(e.key==='Escape'){e.preventDefault();e.stopImmediatePropagation();close(true);return;}
    if(e.key==='Tab'){close(true,true);return;}
    if(e.target!==s.select&&!s.menu.contains(e.target))return;
    if(['ArrowDown','ArrowUp','Home','End','Enter'].includes(e.key)||e.key===' '&&!s.search){
      e.preventDefault();e.stopImmediatePropagation();
      const i=s.visible.indexOf(s.active);
      if(e.key==='Enter'||e.key===' '){choose(s.active);return;}
      const next=e.key==='Home'?0:e.key==='End'?s.visible.length-1:e.key==='ArrowDown'?Math.min(s.visible.length-1,i+1):Math.max(0,i-1);
      focusIndex(s.visible[next]??-1);
    }else if(!s.search&&e.key.length===1&&!e.ctrlKey&&!e.metaKey&&!e.altKey){
      const letter=e.key.toLocaleLowerCase(),next=s.options.find(o=>!o.disabled&&o.text.toLocaleLowerCase().startsWith(letter));if(next){e.preventDefault();focusIndex(next.index);}
    }
  },true);
  document.addEventListener('focusin',e=>{if(session&&e.target!==session.select&&!session.menu.contains(e.target))close(false);});
  window.addEventListener('resize',()=>{if(session)close(false,true)});
  document.addEventListener('scroll',e=>{if(session&&!session.menu.contains(e.target))close(false,true)},true);
  const observer=new MutationObserver(()=>{if(session&&(!eligible(session.select)||!session.select.isConnected||!session.menu.isConnected||session.select.options.length!==session.options.length))close(false,true);});
  observer.observe(document.body,{childList:true,subtree:true,attributes:true,attributeFilter:['inert','hidden','disabled']});
  window.addEventListener('blur',()=>close(false,true));
})();
