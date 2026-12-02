'use strict';
const $ = id => document.getElementById(id);
let secret = '', active = null, next = null, approval = '', clearTimer = null;
const status = text => { $('status').textContent = text; };
function clearContent() {
  if (clearTimer !== null) clearTimeout(clearTimer);
  clearTimer = null;
  $('plaintext').textContent = '';
  $('content').hidden = true;
}
function clearApproval() {
  approval = ''; $('approval-info').textContent = '';
  $('agree').checked = false; $('retire').disabled = true; $('approval').hidden = true;
}
function reset() {
  if (active) active.abort();
  active = null; secret = ''; next = null;
  clearContent(); clearApproval(); $('entries').replaceChildren();
  $('secret').value = ''; $('workspace').hidden = true; $('login').hidden = false; busy(false);
}
function busy(on) {
  for (const button of document.querySelectorAll('button')) button.disabled = on && button.id !== 'logout';
  if (!on) { $('next').disabled = !next; $('retire').disabled = !approval || !$('agree').checked; }
}
async function request(path, body = {}) {
  if (!secret || active) return null;
  clearContent();
  if (path !== 'retire') clearApproval();
  const controller = new AbortController();
  active = controller; busy(true); status('正在处理…');
  try {
    const response = await fetch('/api/' + path, {
      method:'POST', headers:{'Content-Type':'application/json','Authorization':'Bearer '+secret},
      body:JSON.stringify(body), cache:'no-store', credentials:'omit', redirect:'error',
      signal:controller.signal
    });
    if (controller.signal.aborted || active !== controller) return null;
    if (response.status === 401) { reset(); status('本地会话凭据无效'); return null; }
    if (!response.ok) { status(response.status === 409 ? '操作被阻止：请检查当前信任、消息状态或重新预览。' : '操作未完成，请重试。'); return null; }
    const result = await response.json();
    if (controller.signal.aborted || active !== controller || document.hidden) return null;
    status('操作完成'); return result;
  } catch {
    if (!controller.signal.aborted) status('连接已中断或操作失败');
    return null;
  } finally {
    if (active === controller) { active = null; busy(false); }
  }
}
async function read(position) {
  const value = await request('read', {position});
  if (!secret || !value || typeof value.text !== 'string' || document.hidden) return;
  $('plaintext').textContent = value.text; $('content').hidden = false;
  clearTimer = setTimeout(clearContent, 30000);
}
async function list(after = null) {
  const page = await request('list', {after});
  if (!page) return;
  next = page.next || null; $('next').disabled = !next;
  const rows = $('entries'); rows.replaceChildren();
  for (const item of page.entries) {
    const row = document.createElement('div'); row.className = 'entry';
    const info = document.createElement('div');
    const title = document.createElement('strong'); title.textContent = item.position.messageId;
    const peer = document.createElement('p'); peer.className='mono'; peer.textContent=item.position.sender;
    const detail = document.createElement('p'); detail.className='muted';
    detail.textContent = item.ciphertextBytes+' 字节密文 · 到期 '+new Date(item.expiresAt*1000).toLocaleString();
    info.append(title,peer,detail);
    const open=document.createElement('button');open.textContent='解密查看';open.addEventListener('click',()=>read(item.position));
    row.append(info,open);rows.append(row);
  }
  if (!page.entries.length) rows.textContent = '没有可列出的未过期消息。';
}
$('connect').addEventListener('click',async()=>{
  if(active)return;
  secret=$('secret').value.trim();$('secret').value='';
  if(!/^[A-Za-z0-9_-]{43}$/.test(secret)){secret='';status('请输入有效本地会话凭据');return;}
  $('login').hidden=true;$('workspace').hidden=false;await list();
});
$('refresh').addEventListener('click',()=>list());
$('first').addEventListener('click',()=>list());
$('next').addEventListener('click',()=>{if(next)void list(next);});
$('pull').addEventListener('click',async()=>{
  clearApproval();const v=await request('pull');
  if(v){await list();status('新增 '+v.imported+' 条，重复 '+v.duplicates+' 条。');}
});
$('preview').addEventListener('click',async()=>{
  clearApproval();const v=await request('preview');
  if(!v||v.unauthenticated!==true)return;
  approval=v.approval;$('approval-info').textContent='消息 '+v.messageId+'\n声称发送方 '+v.sender+'\n历史交换 '+v.exchangeId;
  $('approval').hidden=false;
});
$('agree').addEventListener('change',()=>{$('retire').disabled=!approval||!$('agree').checked||!!active;});
$('retire').addEventListener('click',async()=>{
  if(!$('agree').checked||!approval)return;
  const id=approval;clearApproval();const v=await request('retire',{approval:id});
  if(v)status('已明确处置该历史消息。请手动拉取继续。');
});
$('cancel').addEventListener('click',()=>{clearApproval();void request('clear');});
$('hide').addEventListener('click',clearContent);
$('logout').addEventListener('click',()=>{reset();busy(false);status('本地会话已从页面清除');});
document.addEventListener('visibilitychange',()=>{if(document.hidden){clearContent();clearApproval();if(active){active.abort();active=null;busy(false);}}});
window.addEventListener('pagehide',reset);
