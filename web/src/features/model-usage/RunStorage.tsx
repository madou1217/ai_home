import { useEffect, useRef, useState } from 'react';
import { Select } from 'antd';
import { DatabaseOutlined } from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import { resolveActiveTransportTarget, subscribeTransportTargetChange } from '@/services/webui-auth-transport';
import { sameRunServer } from './agent-run-api';
import { readRunStorage, storageKinds, type RunStorageReport } from './run-storage-api';

const n=(value:number)=>value.toLocaleString('zh-CN');
function bytes(value:number){
  return value>=1048576?(value/1048576).toFixed(2)+' MiB':value>=1024?(value/1024).toFixed(1)+' KiB':n(value)+' B';
}
export default function RunStorage(){
  const [days,setDays]=useState(90),[report,setReport]=useState<RunStorageReport|null>(null),[busy,setBusy]=useState(false),[error,setError]=useState('');
  const active=useRef<AbortController|null>(null),target=useRef(resolveActiveTransportTarget());
  const clear=()=>{active.current?.abort();active.current=null;setReport(null);setBusy(false);setError('');};
  useEffect(()=>{
    const changed=()=>{const next=resolveActiveTransportTarget();if(sameRunServer(next,target.current))return;target.current=next;clear();};
    const unsub=subscribeTransportTargetChange(changed);
    window.addEventListener('focus',changed);window.addEventListener('popstate',changed);window.addEventListener('hashchange',changed);
    changed();
    return ()=>{unsub();window.removeEventListener('focus',changed);window.removeEventListener('popstate',changed);window.removeEventListener('hashchange',changed);active.current?.abort();active.current=null;};
  },[]);
  const inspect=async()=>{
    clear();const bound=resolveActiveTransportTarget(),controller=new AbortController();target.current=bound;active.current=controller;setBusy(true);
    const current=()=>active.current===controller&&!controller.signal.aborted&&sameRunServer(bound,resolveActiveTransportTarget());
    try{const result=await readRunStorage(days,bound,controller.signal);if(current())setReport(result);}
    catch(e){if(current())setError(e instanceof Error?e.message:'存储检查失败。');}
    finally{if(active.current===controller){active.current=null;setBusy(false);}}
  };
  return <section className="agent-run-history" aria-label="历史存储检查">
    <div className="agent-run-history-toolbar agent-run-storage-toolbar">
      <Button size="small" icon={<DatabaseOutlined/>} disableDebounce loading={busy} onClick={()=>void inspect()}>检查历史存储</Button>
      <Select size="small" aria-label="预览期限" value={days} options={[30,90,180,365].map(value=>({value,label:value+' 天'}))} onChange={value=>{clear();setDays(value);}}/>
      {report&&<Button size="small" type="link" disableDebounce onClick={clear}>收起检查</Button>}
      <span className="agent-run-meta">只读年龄预览 · 不执行清理</span>
    </div>
    {error&&<p className="agent-run-error" role="alert">{error}</p>}
    {report&&<section className="agent-run-result">
      <p className="agent-run-meta">检查时间：{new Date(report.at).toLocaleString('zh-CN',{hour12:false})} · 超过 {report.days} 天仅代表启动较早，不代表可删除。</p>
      <dl className="agent-run-metrics">{([
        ['共享业务数据库',bytes(report.database.bytes)],['当前 Native 历史索引',bytes(report.index.bytes)],
        ['已验证启动凭据',n(report.launches)],['超过预览期限',n(report.older)],['已检查凭据大小',bytes(report.receiptBytes)],
      ] as const).map(([label,value])=><div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}</dl>
      {report.preservedIndex&&<p className="agent-run-meta">保留的旧索引：{bytes(report.preservedIndex.bytes)} · 恢复目录 {report.recoveryGenerations} / 8 个（含当前及中断构建）。不会自动删除。升级 Server 和 CLI 后，在主机本地运行 <code>aih usage history-prune</code> 可预览非活动恢复代的安全清理。索引损坏时，在对应 Server 主机运行 <code>aih usage history-recover</code> 后刷新。</p>}
      <p className="agent-run-meta">数据库大小包含其他业务与 SQLite 辅助文件，索引为独立可重建缓存；均为逻辑文件大小，不是可释放空间。</p>
      {(report.truncated||report.skipped>0||report.database.incomplete||report.index.incomplete||report.preservedIndex?.incomplete)&&<p className="agent-run-meta" role="status">检查可能不完整：已检查 {n(report.examined)} 条，跳过 {n(report.skipped)} 条；达到预算或文件状态异常时不推断剩余数据。</p>}
      <details className="agent-run-sessions"><summary>记录数量与归因证据（行数）</summary>
        <dl className="agent-run-metrics">{report.counts.map(row=><div key={row.kind}><dt>{storageKinds[row.kind]}</dt><dd>{row.truncated?'≥ ':''}{n(row.rows)}</dd></div>)}</dl>
        <p className="agent-run-meta">账本、任务声明、消息链与工具冲突证据全部保留。不同表的行数不可相加为任务或调用次数。</p>
      </details>
      <p className="agent-run-meta">自动删除未启用。不会删除原始凭据、会话或归因证据。</p>
    </section>}
  </section>;
}
