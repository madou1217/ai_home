// The browser owns anchoring and transport; the shared quick controller owns
// markup, menus, state rendering, motion and actions.
(()=>{
 const api=globalThis.chrome||globalThis.browser;
 const codes={'简体中文':'zh-Hans','繁體中文':'zh-Hant','English':'en','日本語':'ja','한국어':'ko','Français':'fr','Deutsch':'de','Español':'es','Русский':'ru'};
 globalThis.LinguaBrowserSelection={
  mount({node,text,target,config,theme,motion,defaultModel,configured,send,fontsReady,position,remove,tooLong}){
   const root=node.attachShadow({mode:'closed'});const style=document.createElement('style');style.textContent=LinguaSelectionAssets.css;
   const template=document.createElement('template');template.innerHTML=LinguaSelectionAssets.markup;
   root.append(style,template.content.cloneNode(true));let closed=false,port=null,view=null;
   let state={revision:1,visible:true,status:'loading',source:text,output:'',message:'',from:'auto',target:codes[target]||target||'zh-Hans',original:config.selectionOriginal!==false,font:Number(config.selectionFont)||17,motion,theme,expanded:false,pinned:false,model:'',provider:'',defaultModel,models:[]};
   const refresh=()=>view?.refresh();
   function endPort(){if(port){const old=port;port=null;try{old.disconnect();}catch{}}}
   function fail(message){state.status='error';state.message=message;refresh();}
   function start(){
    endPort();state.output='';state.message='';state.status='loading';
    if(tooLong){fail('选区超过允许的翻译长度，请缩小选区。');return;}
    if(!configured){fail('尚未配置 API Key 或模型，请打开工作台。');return;}
    const revision=state.revision;let p;try{p=api.runtime.connect({name:'lingua:selection'});}catch{fail('扩展已更新，请刷新当前网页');return;}port=p;
    const current=()=>!closed&&port===p&&state.revision===revision;
    p.onMessage.addListener(m=>{
     if(!current())return;
     if(m.type==='event'){
      if(m.event.type==='start')state.status='streaming';
      if(m.event.type==='delta'){state.output+=String(m.event.content||'');state.status='streaming';}
     }else if(m.type==='done'){
      const output=String(m.text||'');
      if(!output.trim()){fail('服务没有返回完整译文');endPort();return;}
      state.output=output;state.status='done';state.message='';endPort();
      if(config.selectionCopy)void navigator.clipboard.writeText(output).catch(()=>{if(!closed&&state.revision===revision){state.message='自动复制失败，请手动复制';refresh();}});
     }else if(m.type==='error'){fail(m.message||'翻译未完成');endPort();}
     refresh();
    });
    p.onDisconnect.addListener(()=>{if(current()){port=null;if(['loading','streaming'].includes(state.status))fail('翻译连接中断，已保留部分译文');}});
    p.postMessage({type:'start',id:crypto.randomUUID(),text:state.source,source:state.from,target:state.target,model:state.model});
    refresh();
   }
   async function invoke(command,args={}){
    if(command==='quick_snapshot')return {...state};
    if(closed||args.revision!==undefined&&args.revision!==state.revision)return;
    switch(command){
     case 'quick_present':position();return;
     case 'quick_layout':state.expanded=!!args.expanded;node.classList.toggle('expanded',state.expanded);position();return;
     case 'quick_pin':state.pinned=!!args.pinned;return;
     case 'quick_cancel':endPort();if(['loading','streaming'].includes(state.status))state.status='cancelled';return;
     case 'quick_hide':remove();return;
     case 'quick_retry':state.revision++;start();return;
     case 'quick_choose':{const choice=args.choice||{};if(choice.from!==undefined)state.from=choice.from;if(choice.target!==undefined)state.target=choice.target;if(choice.model!==undefined)state.model=choice.model;state.revision++;start();return;}
     case 'clipboard_write':await navigator.clipboard.writeText(String(args.text||''));return;
     case 'quick_settings':await send({type:'lingua:open-workbench',source:'',output:''});return;
     case 'quick_workbench':await send({type:'lingua:open-workbench',source:state.source,output:state.output});return;
     default:throw Error('当前浏览器不支持此操作');
    }
   }
   view=LinguaQuickSurface.mount({root,appearanceRoot:node,invoke,fontsReady,browser:true});
   start();void send({type:'lingua:quick-catalog'}).then(r=>{if(!closed){state.defaultModel=r.defaultModel;state.models=r.models;refresh();}}).catch(()=>{});
   return {get pinned(){return state.pinned;},close:()=>view.close(),dispose(){closed=true;endPort();view.dispose();}};
  }
 };
})();
