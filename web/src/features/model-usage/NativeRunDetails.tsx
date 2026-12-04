import type { ReactNode } from 'react';
import type { NativeRun, NativeSessionRow } from './agent-run-api';
import Button from '@/components/ui/AppButton';

const fmt = (n: number) => n.toLocaleString('zh-CN');

export default function NativeRunDetails({run, renderModel, onSession}: {
  run: NativeRun;
  renderModel: (row: NativeSessionRow) => ReactNode;
  onSession: (session: string) => void;
}) {
  const o = run.observations;
  const metrics = o ? [
    ['已声明轮次',o.claimed],['已匹配轮次',o.observed],
    ['冲突轮次',o.conflicted],['歧义轮次',o.ambiguous],
    ['未匹配轮次',o.claimed-o.observed-o.conflicted-o.ambiguous]
  ] as const : [];
  return (
    <section className="agent-run-result" aria-label="原生启动关联">
      <div className="agent-run-native-title">
        <strong>{run.provider === 'codex' ? 'Codex' : 'Claude'} · 原生启动</strong>
        <span className="agent-run-meta">{new Date(run.startedAt).toLocaleString('zh-CN',{hour12:false})}</span>
      </div>
      <p className="agent-run-meta">账号引用 <code>{run.account}</code> · 启动记录不代表请求成功</p>
      <details className="agent-run-sessions" open={run.sessions.length <= 1}>
        <summary>关联会话 · {fmt(run.sessions.length)}{run.truncated ? '+' : ''}</summary>
        {!run.sessions.length && <p className="agent-run-meta">尚未收到关联 Hook。</p>}
        {run.sessions.map(session => <div className="agent-run-session" key={session}>
          <code>{session}</code><Button type="link" size="small" disableDebounce onClick={()=>onSession(session)}>查看会话</Button>
        </div>)}
        {run.truncated && <p className="agent-run-meta">关联列表已截断，不代表全部会话。</p>}
      </details>
      {!o ? <p className="agent-run-meta">{run.provider === 'claude' ? 'Claude 目前仅支持启动关联，尚无精确 Message 级用量。' : '当前 Server 尚未提供 Turn 观测数据。'} 不显示推测用量。</p> : <>
        <dl className="agent-run-metrics">{metrics.map(([label,value])=><div key={label}><dt>{label}</dt><dd>{fmt(value)}</dd></div>)}</dl>
        {(o.conflicted > 0 || o.ambiguous > 0) && <p className="agent-run-meta" role="status">冲突与歧义轮次已排除，不计入任何推测用量。</p>}
        {!o.models.length && <p className="agent-run-meta">暂无可归因的 Turn 用量。请按需扫描后重新查询；不代表零消耗。</p>}
        {o.models.map(renderModel)}
      </>}
    </section>
  );
}
