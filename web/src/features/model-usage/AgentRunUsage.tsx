import { useEffect, useRef, useState } from 'react';
import { Input, Segmented } from 'antd';
import { SearchOutlined } from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import HudStateView from '@/components/hud/HudStateView';
import { resolveActiveTransportTarget, subscribeTransportTargetChange } from '@/services/webui-auth-transport';
import { AGENT_RUN_PATTERN, NATIVE_SESSION_PATTERN, readAgentRun, readNativeSession, readNativeRun, sameRunServer, type AgentRunUsageRow, type AgentRunResult, type NativeSessionRow, type NativeRun } from './agent-run-api';
import NativeRunDetails from './NativeRunDetails';
import RunHistory from './RunHistory';
import RunStorage from './RunStorage';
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

function NativeDetails({ row }: { row: NativeSessionRow }) {
  const metrics = [
    ['观测记录', fmt(row.observations)], ['记录总 Tokens', fmt(row.total)],
    ['输入（含缓存）', fmt(row.input)], ['输出（含推理）', fmt(row.output)],
    ['缓存读取', fmt(row.cacheRead)], ['缓存写入', fmt(row.cacheWrite)],
    ['缓存命中率', row.input ? (100 * row.cacheRead / row.input).toFixed(1) + '%' : '—'],
    ['推理 Tokens', fmt(row.reasoning)], ['已归属账号', fmt(row.accounts)],
    ['未归属记录', fmt(row.unattributed)]
  ];
  return (
    <section className="agent-run-result" aria-label="原生会话用量详情">
      <strong className="agent-run-meta">{row.model}</strong>
      <dl className="agent-run-metrics">{metrics.map(([label,value]) => <div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}</dl>
      <div className="agent-run-meta">首末观测：{date(row.firstAt)} — {date(row.lastAt)}</div>
      {row.total !== row.input + row.output && <p className="agent-run-meta">原生记录的总量与分项不一致，保留原值。</p>}
    </section>
  );
}

export default function AgentRunUsage() {
  const [id, setId] = useState('');
  const [mode, setMode] = useState<'gateway' | 'native-run' | 'codex' | 'claude'>('gateway');
  const [nativeRun, setNativeRun] = useState<{id: string; run: NativeRun | null} | null>(null);
  const [nativeRows, setNativeRows] = useState<NativeSessionRow[] | null>(null);
  const [result, setResult] = useState<({ id: string } & AgentRunResult) | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const active = useRef<AbortController | null>(null);
  const target = useRef(resolveActiveTransportTarget());

  const clear = () => {
    active.current?.abort();
    active.current = null;
    setResult(null); setNativeRun(null); setNativeRows(null); setError(''); setBusy(false);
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

  const isRun = mode === 'gateway' || mode === 'native-run';
  const query = async () => {
    const runId = id.trim();
    clear();
    if (!(isRun ? AGENT_RUN_PATTERN : NATIVE_SESSION_PATTERN).test(runId)) {
      setError(isRun ? '请输入完整的 ar_ + 32 位小写十六进制 Run ID。' : '请输入完整原生 Session ID（UUID）。');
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
      if (mode === 'gateway') {
        const data = await readAgentRun(runId, bound, controller.signal);
        if (current()) setResult({ id: runId, ...data });
      } else if (mode === 'native-run') {
        const run = await readNativeRun(runId, bound, controller.signal);
        if (current()) setNativeRun({ id:runId, run });
      } else {
        const rows = await readNativeSession(mode, runId, bound, controller.signal);
        if (current()) setNativeRows(rows);
      }
    } catch (e) {
      if (current()) setError(e instanceof Error ? e.message : '查询失败，请重试。');
    } finally {
      if (active.current === controller) { active.current = null; setBusy(false); }
    }
  };

  return (
    <div className="agent-run-usage">
      <div className="agent-run-console-head">
        <Segmented value={mode} options={[{label:'Gateway Run',value:'gateway'},{label:'Native Run',value:'native-run'},{label:'Codex 会话',value:'codex'},{label:'Claude 会话',value:'claude'}]}
          onChange={value => { clear(); setId(''); setMode(value as typeof mode); }} />
        <div className="agent-run-storage-strip">
          <RunStorage/>
        </div>
      </div>
      <div className="agent-run-query-deck">
        <span className="agent-run-eyebrow">RUN // QUERY</span>
        <p className="agent-run-meta">{mode === 'gateway' ? '复制网关 CLI 启动时显示的 Run ID，查看该次进程启动的已入账用量。' : mode === 'native-run' ? '复制原生 CLI 启动时显示的 Native Run ID，查看该次启动的会话关联及已匹配用量。' : '输入原生 Session ID（UUID），查看该会话已扫描的用量记录，可能包含多次启动或网关镜像。'} 不受上方日期或模型筛选影响。</p>
        {isRun && <RunHistory key={mode} source={mode === 'gateway' ? 'gateway' : 'native'}
          onChoose={runId => { clear(); setId(runId); }} />}
        <form className="agent-run-form" onSubmit={e => { e.preventDefault(); void query(); }}>
          <Input aria-label={mode === 'native-run' ? 'Native Run ID' : isRun ? 'Agent Run ID' : 'Native Session ID'} placeholder={isRun ? 'ar_0123456789abcdef0123456789abcdef' : '01234567-89ab-4cde-8fab-0123456789ab'}
            value={id} maxLength={128} allowClear autoComplete="off" spellCheck={false}
            onChange={e => { clear(); setId(e.target.value); }} />
          <Button htmlType="submit" type="primary" icon={<SearchOutlined />} loading={busy} disableDebounce disabled={!id.trim()}>查询</Button>
        </form>
      </div>
      <div role="status" aria-live="polite" className="agent-run-meta" aria-atomic="true">
        {busy ? '正在查询当前 Server…' : result ? '已查询：' + result.id : nativeRun ? '已查询：' + nativeRun.id : nativeRows ? '已查询：' + id.trim() : ''}
      </div>
      {error && <div className="agent-run-error" role="alert">{error}</div>}
      {!busy && !error && !result && !nativeRun && !nativeRows && (
        <div className="agent-run-stage">
          <HudStateView
            compact
            code="RUN // READY"
            title={isRun ? '输入或从历史选择 Run ID 开始核查' : '输入原生 Session ID（UUID）核查用量'}
            description={isRun ? '点击上方「查看历史」可直接列出最近的启动记录并一键填入。' : '支持按 Codex / Claude 原生会话 UUID 检索已扫描的用量明细。'}
          />
        </div>
      )}
      {result && result.rows.length === 0 && <p className="agent-run-meta">未找到已入账记录。请核对 ID、当前 Server 和 CLI / Server 版本；未入账不等于零消耗。</p>}
      {result && result.rows.length > 1 && <p className="agent-run-meta">同一 ID 有 {result.rows.length} 个客户端归属，分别展示，不混合累计。</p>}
      {result?.rows.map(row => <RunDetails key={row.clientScope} row={row} multiple={result.rows.length > 1} />)}
      {result && <section className="agent-run-result" aria-label="Gateway 工具调用观测">
        <strong className="agent-run-meta">Gateway 工具调用观测</strong>
        <p className="agent-run-meta">统计 Canonical Responses、Chat Completions、Messages 及 Codex 原生 Responses HTTP/WS 路径观测到的完整模型工具调用和匹配的客户端结果。未观测不等于未执行；客户端报错不是网关独立验证的失败。Gemini 仅匹配显式 ID 及名称，其他原生透传暂不覆盖，不计入 Token 账本。</p>
        {result.tools === null ? <p className="agent-run-meta">当前 Server 版本未提供工具观测。</p> : result.tools.length === 0 ? <p className="agent-run-meta">暂无匹配的工具观测。</p> : result.tools.map(row => <section key={row.clientScope} className="agent-run-result">
          <div className="agent-run-meta">客户端归属 <code title={row.clientScope}>{row.clientScope.slice(0,12)}</code></div>
          <dl className="agent-run-metrics">
            {([['已观测调用',row.observed],['未观测结果',row.awaitingResult],['客户端返回',row.returned],['客户端报错',row.reportedFailure],['冲突',row.conflicted]] as const).map(([label,value]) => <div key={label}><dt>{label}</dt><dd>{fmt(value)}</dd></div>)}
          </dl>
        </section>)}
      </section>}
      {nativeRun && !nativeRun.run && <p className="agent-run-meta">未找到启动记录。请核对 Native Run ID、当前 Server 及 CLI 版本；未找到不等于零消耗。</p>}
      {nativeRun?.run && <NativeRunDetails run={nativeRun.run} renderModel={row => <NativeDetails key={row.model} row={row} />}
        onSession={session => { clear(); setMode(nativeRun.run!.provider); setId(session); }} />}
      {nativeRows?.length === 0 && <p className="agent-run-meta">未找到已扫描记录。请核对 Session ID、当前 Server，并按需使用本页扫描功能。</p>}
      {nativeRows?.map(row => <NativeDetails key={row.model} row={row} />)}
      <p className="agent-run-meta">{mode === 'gateway' ? '仅统计成功入账的模型用量，不代表所有请求、工具次数或实际账单。' : mode === 'native-run' ? '仅展示有证据的部分原生用量；不保证完整归因，不代表账单，不与 Gateway Run 相加。' : '原生观测不等于唯一请求或进程 Run，可能与 Gateway 记录重叠，不可相加。账号归属仅展示扫描器已有结果。'} 缓存、推理为子集，不重复相加。</p>
    </div>
  );
}
