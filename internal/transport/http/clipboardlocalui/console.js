'use strict';
const $ = id => document.getElementById(id);
let online = false, outboxNext = '';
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
function clearDraft() { $('draft').value = ''; }
function reset() {
  if (active) active.abort();
  active = null; secret = ''; next = null; online=false; outboxNext=''; $('outbox-entries').replaceChildren(); $('capacity-metrics').replaceChildren(); clearDraft(); $('recipient').value=''; $('message-id').value=''; $('outbox-result').textContent=''; $('online').hidden=true; $('pull').hidden=false; $('preview').hidden=false;
  clearContent(); clearApproval(); $('entries').replaceChildren();
  $('secret').value = ''; $('workspace').hidden = true; $('login').hidden = false; busy(false);
}
function busy(on) {
  for (const button of document.querySelectorAll('button')) button.disabled = on && button.id !== 'logout';
  if (!on) { $('next').disabled = !next; $('outbox-next').disabled = !outboxNext; $('retire').disabled = !approval || !$('agree').checked; }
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
  const caps=await request('capabilities');
  if(!caps||!secret){reset();return;}
  online=caps.online===true;
  $('online').hidden=!online;$('pull').hidden=online;$('preview').hidden=online;
  $('login').hidden=true;$('workspace').hidden=false;await list();
});
$('refresh').addEventListener('click',()=>list());
$('first').addEventListener('click',()=>list());
$('next').addEventListener('click',()=>{if(next)void list(next);});
$('pull').addEventListener('click',async()=>{
  if(online)return;
  clearApproval();const v=await request('pull');
  if(v){await list();status('新增 '+v.imported+' 条，重复 '+v.duplicates+' 条。');}
});
$('preview').addEventListener('click',async()=>{
  if(online)return;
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
function displayOutbox(v) {
  $('message-id').value=v.messageId;
  const names={pending:'已入队，等待发送',accepted:'中继已接收（不代表对端已读取）',blocked:'发送阻塞，请离线检查',expired:'已过期',retired:'已处置'};
  $('outbox-result').textContent=(names[v.state]||'未知状态')+' · 尝试 '+v.attempts;
}
$('enqueue').addEventListener('click',async()=>{
  if(!online||!secret||active)return;
  const recipient=$('recipient').value.trim(), text=$('draft').value;
  if(!recipient||!text||new TextEncoder().encode(text).length>1048576){status('请填写有效设备 ID 和不超过 1 MiB 的文本');return;}
  // Know the exact durable receipt ID before transmitting. A response
  // lost after commit is not a reason to create another message.
  const messageId=Array.from(crypto.getRandomValues(new Uint8Array(16)),v=>v.toString(16).padStart(2,'0')).join('');
  $('message-id').value=messageId;
  clearDraft();$('outbox-result').textContent='等待入队回执 · '+messageId;
  const v=await request('enqueue-with-id',{recipient,text,messageId});
  if(v&&secret&&online){displayOutbox(v);status('消息已持久入队；请查询消息 ID，不要重复发送。');}
  else if(secret&&online){$('outbox-result').textContent='提交结果未知 · '+messageId;status('未取得入队回执；可能已提交。请按上方消息 ID 查询，或刷新持久回执列表，不要直接重复发送。');}
});
$('outbox-status').addEventListener('click',async()=>{
  if(!online)return;
  const messageId=$('message-id').value.trim();
  if(!/^[a-f0-9]{32}$/.test(messageId)){status('请输入 32 位小写十六进制消息 ID');return;}
  const v=await request('outbox-status',{messageId});
  if(v&&secret&&online)displayOutbox(v);
});
async function listOutbox(before='') {
  if(!online)return;
  const page=await request('outbox-list',{before});
  if(!page||!secret||!online)return;
  outboxNext=page.next||'';$('outbox-next').disabled=!outboxNext;
  const rows=$('outbox-entries');rows.replaceChildren();
  for(const item of page.entries){
    const row=document.createElement('div');row.className='entry';
    const info=document.createElement('div'), id=document.createElement('strong'), detail=document.createElement('p');
    id.textContent=item.messageId;detail.className='muted';detail.textContent=item.state+' · 尝试 '+item.attempts;
    info.append(id,detail);
    const select=document.createElement('button');select.textContent='查看回执';
    select.addEventListener('click',()=>{displayOutbox(item);status('已选择本机持久回执');});
    row.append(info,select);rows.append(row);
  }
  if(!page.entries.length)rows.textContent='当前中继没有可列出的发送回执。';
}
$('outbox-first').addEventListener('click',()=>listOutbox());
$('outbox-next').addEventListener('click',()=>{if(outboxNext)void listOutbox(outboxNext);});
$('capacity-refresh').addEventListener('click',async()=>{
  if(!online)return;
  const v=await request('capacity');
  if(!v||!secret||!online)return;
  const rows=$('capacity-metrics');rows.replaceChildren();
  for(const m of v.metrics){
    const line=document.createElement('p');const pct=Math.floor(100*m.used/m.limit);
    line.textContent=m.name+': '+m.used+' / '+m.limit+' ('+pct+'%)'+(pct>=95?' · 临近耗尽':pct>=80?' · 预警':'');
    rows.append(line);
  }
  const expired=document.createElement('p');
  expired.textContent='当前中继可逻辑清理的过期发送密文：'+v.outboxExpiredBytes+' B';
  rows.append(expired);
});
$('hide').addEventListener('click',clearContent);
$('logout').addEventListener('click',()=>{reset();busy(false);status('本地会话已从页面清除');});
document.addEventListener('visibilitychange',()=>{if(document.hidden){clearContent();clearApproval();clearDraft();if(active){active.abort();active=null;busy(false);}}});
window.addEventListener('pagehide',reset);
