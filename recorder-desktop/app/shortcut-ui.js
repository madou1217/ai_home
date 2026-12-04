'use strict';
(() => {
  const dialog=get('shortcut-dialog');
  async function refreshKeys(list) {
    list ??= await api['shortcut-list']();
    get('key-message').textContent=list.filter(item=>item.error).map(item=>item.label+' · '+item.error).join('；');
    get('keys').classList.toggle('conflict',list.some(item=>item.error));
    get('key-rows').replaceChildren(...list.map(({id,label,key,error})=>{
      const row=document.createElement('form'),name=document.createElement('label'),input=document.createElement('input'),save=document.createElement('button');
      name.textContent=label;name.htmlFor='key-'+id;input.id=name.htmlFor;input.value=key;
      input.placeholder='未绑定';save.textContent='保存';save.type='submit';
      input.onkeydown=e=>{
        if(e.key==='Tab'||e.key==='Escape'||e.key==='Enter')return;
        if(e.key==='Backspace'||e.key==='Delete'){e.preventDefault();input.value='';return;}
        if(['Control','Meta','Shift','Alt'].includes(e.key))return;
        if(!(e.ctrlKey||e.metaKey||e.altKey||e.shiftKey))return;
        e.preventDefault();
        input.value=[e.ctrlKey?'Control':'',e.metaKey?'Meta':'',e.altKey?'Alt':'',e.shiftKey?'Shift':'',e.code==='Space'?'Space':e.key.toUpperCase()].filter(Boolean).join('+');
      };
      row.onsubmit=async e=>{
        e.preventDefault();save.disabled=true;
        try{await refreshKeys(await api['shortcut-save'](id,input.value));get('key-message').textContent='已保存 '+label;}
        catch(err){get('key-message').textContent=label+' · '+describe(err);input.focus();}
        finally{save.disabled=false;}
      };
      row.append(name,input,save);
      if(error)input.setAttribute('aria-invalid','true');
      return row;
    }));
  }
  bind('keys',async()=>{await refreshKeys();dialog.showModal();});
  bind('close-keys',()=>dialog.close());
  window.recorderShortcut=async id=>{
    if(preparing||busy||dialog.open||get('picker').open)return;
    if(recording){
      if((id==='audio'&&audioOnly)||(id==='record'&&!audioOnly))stopRecording();
      return;
    }
    if(document.querySelector('dialog[open]'))return;
    if(id==='capture')get('capture-tools').click();
    if(id==='color')get('pick-color').click();
    if(id==='audio'){useAudioMode(true);await startRecording();}
    if(id==='record'){
      useAudioMode(false);
      if(!display)await selectSource();
      if(display)await startRecording();
    }
  };
  void refreshKeys().then(()=>{
    if(get('keys').classList.contains('conflict'))notice('有快捷键无法注册，可在「快捷键」中更换。');
  }).catch(e=>notice(describe(e)));
})();
