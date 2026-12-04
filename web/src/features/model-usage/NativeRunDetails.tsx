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
  const unit = run.provider === 'claude' ? '提示' : '轮次';
  const metrics = o ? [
    ['已声明' + unit,o.claimed],['已匹配' + unit,o.observed],
    ['冲突' + unit,o.conflicted],['歧义' + unit,o.ambiguous],
    ['未匹配' + unit,o.claimed-o.observed-o.conflicted-o.ambiguous]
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
      {!o ? <p className="agent-run-meta">{run.provider === 'claude' ? '当前 Server 尚未提供 Claude 消息观测数据。' : '当前 Server 尚未提供 Turn 观测数据。'} 不显示推测用量。</p> : <>
        <dl className="agent-run-metrics">{metrics.map(([label,value])=><div key={label}><dt>{label}</dt><dd>{fmt(value)}</dd></div>)}</dl>
        {(o.conflicted > 0 || o.ambiguous > 0) && <p className="agent-run-meta" role="status">冲突与歧义{unit}已排除，不计入任何推测用量。</p>}
        {!o.models.length && <p className="agent-run-meta">暂无可归因的{run.provider === 'claude' ? ' Message ' : ' Turn '}用量。请按需扫描后重新查询；不代表零消耗。</p>}
        {run.provider === 'claude' && <p className="agent-run-meta">仅统计有原生提示 ID 与消息链证据的结算消息；一个提示可能对应多条消息。</p>}
        {o.models.map(renderModel)}
        {o.tools && <section aria-label="原生工具观测">
          <strong>工具调用观测</strong>
          <dl className="agent-run-metrics">
            {([['观测调用',o.tools.observed],['仅调用前',o.tools.preOnly],['收到返回',o.tools.returned],['失败事件',o.tools.failed],['冲突调用',o.tools.conflicted]] as const).map(([label,value])=><div key={label}><dt>{label}</dt><dd>{fmt(value)}</dd></div>)}
          </dl>
          <p className="agent-run-meta">按原生工具 ID 去重，与用户任务和 Token 观测分开。收到返回不代表业务成功；仅调用前不代表已执行。未观测不代表没有调用。</p>
        </section>}
      </>}
    </section>
  );
}
