import { useEffect, useRef, useState } from 'react';
import { HistoryOutlined } from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import { resolveActiveTransportTarget, subscribeTransportTargetChange } from '@/services/webui-auth-transport';
import { readRunHistory, sameRunServer, type HistorySource, type RunHistoryResult } from './agent-run-api';

export default function RunHistory({source,onChoose}: {source: HistorySource; onChoose:(id:string)=>void}) {
  const [history,setHistory] = useState<RunHistoryResult|null>(null);
  const [busy,setBusy] = useState(false);
  const [page,setPage] = useState(1);
  const cursors = useRef<(string|undefined)[]>([undefined]);
  const [error,setError] = useState('');
  const active = useRef<AbortController|null>(null);
  const target = useRef(resolveActiveTransportTarget());

  const clear = () => {
    active.current?.abort();
    active.current = null;
    setHistory(null);setBusy(false);setError('');setPage(1);cursors.current=[undefined];
  };
  useEffect(()=>{
    const changed=()=>{
      const next=resolveActiveTransportTarget();
      if(sameRunServer(next,target.current)) return;
      target.current=next;
      clear();
    };
    const unsubscribe=subscribeTransportTargetChange(changed);
    window.addEventListener('popstate',changed);
    window.addEventListener('hashchange',changed);
    window.addEventListener('focus',changed);
    changed();
    return ()=>{
      unsubscribe();
      window.removeEventListener('popstate',changed);
      window.removeEventListener('hashchange',changed);
      window.removeEventListener('focus',changed);
      active.current?.abort();active.current=null;
    };
  },[]);
  const load=async(nextPage=1,cursor?:string)=>{
    if(nextPage===1&&!cursor)clear();
    else {active.current?.abort();setError('');}
    const bound=resolveActiveTransportTarget(),controller=new AbortController();
    target.current=bound;active.current=controller;setBusy(true);
    const current=()=>active.current===controller&&!controller.signal.aborted&&sameRunServer(bound,resolveActiveTransportTarget());
    try{
      const data=await readRunHistory(source,bound,controller.signal,cursor);
      if(current()){setHistory(data);setPage(nextPage);cursors.current[nextPage-1]=nextPage===1?(data.firstCursor??cursor):cursor;}
    }catch(e){
      if(current())setError(e instanceof Error?e.message:'历史记录查询失败。');
    }finally{
      if(active.current===controller){active.current=null;setBusy(false);}
    }
  };
  return <section className="agent-run-history" aria-label="Run 历史">
    <div className="agent-run-history-toolbar">
      <Button size="small" icon={<HistoryOutlined/>} disableDebounce loading={busy} onClick={()=>void load()}>
        {history?'刷新历史':'查看历史'}
      </Button>
      {history&&<Button size="small" type="link" disableDebounce onClick={clear}>收起历史</Button>}
      <span className="agent-run-meta">{source==='gateway'?(history?.order==='first_association_desc'?'首次有效入账顺序':'入账顺序'):'启动时间'} · 每页最多 30 条</span>
    </div>
    {error&&<p className="agent-run-error" role="alert">{error}</p>}
    {history&&<>
      {history.scanTruncated&&<p className="agent-run-meta" role="status">已达到 4096 条检查上限，仅显示检查范围内的记录，历史可能不完整。</p>}
      {history.indexTruncated&&<p className="agent-run-meta" role="status">索引检查达到 65536 条上限，历史可能不完整。</p>}
      {!!history.indexSkipped&&<p className="agent-run-meta">索引跳过 {history.indexSkipped} 条无效记录。</p>}
      {history.skipped>0&&<p className="agent-run-meta">跳过 {history.skipped} 条不可读取或无效记录。</p>}
      {history.resultTruncated&&!history.nextCursor&&<p className="agent-run-meta">还有更多记录；可直接输入已知 Run ID 查询。</p>}
      {!history.entries.length&&<p className="agent-run-meta">未发现记录，不代表没有消耗。</p>}
      <div className="agent-run-history-list">
        {history.entries.map(row=><div key={row.id} className="agent-run-history-row">
          <div className="agent-run-history-info">
            <code>{row.id}</code>
            <span className="agent-run-meta">{row.provider==='codex'?'Codex · ':row.provider==='claude'?'Claude · ':''}
              {new Date(row.at).toLocaleString('zh-CN',{hour12:false})}{row.account?' · '+row.account:''}</span>
          </div>
          <Button size="small" type="link" disableDebounce onClick={()=>{onChoose(row.id);clear();}}>选择</Button>
        </div>)}
      </div>
      {history.order&&<div className="agent-run-history-toolbar">
        <Button size="small" disableDebounce disabled={busy||page<=1} onClick={()=>void load(page-1,cursors.current[page-2])}>上一页</Button>
        <span className="agent-run-meta">第 {page} 页</span>
        <Button size="small" disableDebounce disabled={busy||!history.nextCursor} onClick={()=>void load(page+1,history.nextCursor)}>下一页</Button>
        <span className="agent-run-meta">{source==='native'?'新增记录请刷新；索引更新后旧分页会失效。':'新增记录请刷新；删除可能改变分页。'}</span>
      </div>}
      <p className="agent-run-meta">历史仅用于发现 ID，不代表完整账单；选择后点击查询。</p>
    </>}
  </section>;
}
