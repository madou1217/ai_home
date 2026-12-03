import { useEffect, useRef, useState } from 'react';
import { Input } from 'antd';
import { SearchOutlined } from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import { resolveActiveTransportTarget, subscribeTransportTargetChange } from '@/services/webui-auth-transport';
import { AGENT_RUN_PATTERN, readAgentRun, sameRunServer, type AgentRunUsageRow } from './agent-run-api';
import './agent-run-usage.css';

const fmt = (n: number) => n.toLocaleString('zh-CN');
const date = (n: number) => new Date(n).toLocaleString('zh-CN', { hour12: false });

function RunDetails({ row, multiple }: { row: AgentRunUsageRow; multiple: boolean }) {
  const metrics = [
    ['已入账调用', fmt(row.calls)], ['总 Tokens', fmt(row.total)],
    ['输入（含缓存）', fmt(row.input)], ['输出（含推理）', fmt(row.output)],
    ['缓存读取', fmt(row.cacheRead)], ['缓存写入', fmt(row.cacheWrite)],
    ['缓存命中率', row.input ? (100 * row.cacheRead / row.input).toFixed(1) + '%' : '—'],
    ['推理 Tokens', fmt(row.reasoning)], ['上游账号', fmt(row.accounts)]
  ];
  return (
    <section className="agent-run-result" aria-label="Agent Run 用量详情">
      {multiple && <div className="agent-run-meta">客户端归属 <code title={row.clientScope}>{row.clientScope.slice(0, 12)}</code></div>}
      <dl className="agent-run-metrics">
        {metrics.map(([label, value]) => <div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}
      </dl>
      <div className="agent-run-meta">首末入账：{date(row.firstAt)} — {date(row.lastAt)}</div>
    </section>
  );
}

export default function AgentRunUsage() {
  const [id, setId] = useState('');
  const [result, setResult] = useState<{ id: string; rows: AgentRunUsageRow[] } | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const active = useRef<AbortController | null>(null);
  const target = useRef(resolveActiveTransportTarget());

  const clear = () => {
    active.current?.abort();
    active.current = null;
    setResult(null); setError(''); setBusy(false);
  };

  useEffect(() => {
    const changed = () => {
      const next = resolveActiveTransportTarget();
      if (sameRunServer(target.current, next)) return;
      target.current = next;
      clear();
      setId('');
    };
    const unsubscribe = subscribeTransportTargetChange(changed);
    window.addEventListener('popstate', changed);
    window.addEventListener('hashchange', changed);
    window.addEventListener('focus', changed);
    changed();
    return () => {
      unsubscribe();
      window.removeEventListener('popstate', changed);
      window.removeEventListener('hashchange', changed);
      window.removeEventListener('focus', changed);
      active.current?.abort();
      active.current = null;
    };
  }, []);

  const query = async () => {
    const runId = id.trim();
    clear();
    if (!AGENT_RUN_PATTERN.test(runId)) {
      setError('请输入完整的 ar_ + 32 位小写十六进制 Run ID。');
      return;
    }
    const controller = new AbortController();
    const bound = resolveActiveTransportTarget();
    target.current = bound;
    active.current = controller;
    setBusy(true);
    const current = () => active.current === controller && !controller.signal.aborted &&
      sameRunServer(bound, resolveActiveTransportTarget());
    try {
      const rows = await readAgentRun(runId, bound, controller.signal);
      if (current()) setResult({ id: runId, rows });
    } catch (e) {
      if (current()) setError(e instanceof Error ? e.message : '查询失败，请重试。');
    } finally {
      if (active.current === controller) { active.current = null; setBusy(false); }
    }
  };

  return (
    <div className="agent-run-usage">
      <p className="agent-run-meta">复制 Gemini 启动时显示的 Run ID，查看该次进程启动的累计用量，不受上方日期或模型筛选影响。</p>
      <form className="agent-run-form" onSubmit={e => { e.preventDefault(); void query(); }}>
        <Input aria-label="Agent Run ID" placeholder="ar_0123456789abcdef0123456789abcdef"
          value={id} maxLength={128} allowClear autoComplete="off" spellCheck={false}
          onChange={e => { clear(); setId(e.target.value); }} />
        <Button htmlType="submit" type="primary" icon={<SearchOutlined />} loading={busy} disableDebounce disabled={!id.trim()}>查询</Button>
      </form>
      <div role="status" aria-live="polite" className="agent-run-meta" aria-atomic="true">
        {busy ? '正在查询当前 Server…' : result ? '已查询：' + result.id : ''}
      </div>
      {error && <div className="agent-run-error" role="alert">{error}</div>}
      {result && result.rows.length === 0 && <p className="agent-run-meta">未找到已入账记录。请核对 ID、当前 Server 和 CLI / Server 版本；未入账不等于零消耗。</p>}
      {result && result.rows.length > 1 && <p className="agent-run-meta">同一 ID 有 {result.rows.length} 个客户端归属，分别展示，不混合累计。</p>}
      {result?.rows.map(row => <RunDetails key={row.clientScope} row={row} multiple={result.rows.length > 1} />)}
      <p className="agent-run-meta">仅统计成功入账的模型用量；缓存、推理为子集，不重复相加。不代表所有请求、工具次数或实际账单。</p>
    </div>
  );
}
