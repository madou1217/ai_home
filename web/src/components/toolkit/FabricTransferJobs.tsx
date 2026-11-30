import { useCallback, useEffect, useRef, useState } from 'react';
import { Popconfirm, Switch } from 'antd';
import { ReloadOutlined } from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import { fetchAuthorizedWebUiResource, resolveActiveTransportTarget, subscribeTransportTargetChange } from '@/services/webui-auth-transport';

type Props = { nodeId: string; p2p: unknown; busy: boolean };
type Obj = Record<string, unknown>;
const states: Record<string, string> = {
  preparing: '准备中', sending: '传输中', 'cancel-requested': '已请求取消',
  received: '接收端已确认', cancelled: '已取消（回执未确认）',
  'timed-out': '已超时（回执未确认）', failed: '失败（回执未确认）',
};
const active = new Set(['preparing', 'sending', 'cancel-requested']);
const activePollMs = 2000;
const idlePollMs = 10000;
const errorPollMs = 30000;
function obj(v: unknown): Obj | undefined {
  return v && typeof v === 'object' && !Array.isArray(v) ? v as Obj : undefined;
}
function num(v: unknown): number | undefined {
  return typeof v === 'number' && Number.isSafeInteger(v) && v >= 0 ? v : undefined;
}
function str(v: unknown): string { return typeof v === 'string' && v ? v : '未知'; }
function time(v: unknown): string {
  const n = typeof v === 'string' ? Date.parse(v) : NaN;
  return Number.isFinite(n) ? new Date(n).toLocaleString() : '未知';
}
function localScope() {
  return !resolveActiveTransportTarget().isRemote && ['127.0.0.1', '[::1]'].includes(window.location.hostname);
}
function parseJobs(v: unknown): Obj[] {
  const data = obj(v);
  if (data?.ok !== true || !Array.isArray(data.jobs) || data.jobs.length > 32) throw new Error('无法识别传输任务列表');
  const rows = data.jobs.map(obj);
  const ids = new Set<string>();
  for (const row of rows) {
    if (!row || typeof row.id !== 'string' || !/^[0-9a-f-]{36}$/i.test(row.id) || ids.has(row.id) || typeof row.state !== 'string' || typeof row.nodeId !== 'string') throw new Error('无法识别传输任务记录');
    ids.add(row.id);
  }
  return rows as Obj[];
}
function metric(v: unknown): string { return num(v)?.toLocaleString() ?? '—'; }

export default function FabricTransferJobs({ nodeId, p2p, busy }: Props) {
  const [jobs, setJobs] = useState<Obj[] | null>(null);
  const [note, setNote] = useState('');
  const [working, setWorking] = useState(false);
  const [readAt, setReadAt] = useState(0);
  const [automatic, setAutomatic] = useState(true);
  const [visible, setVisible] = useState(() => document.visibilityState === 'visible');
  const [confirming, setConfirming] = useState('');
  const [failedRead, setFailedRead] = useState(false);
  const generation = useRef(0);
  const controller = useRef<AbortController | null>(null);
  const enabled = obj(p2p)?.enabled === true;
  useEffect(() => {
    const reset = () => {
      generation.current++;
      controller.current?.abort(); controller.current = null;
      setJobs(null); setNote(''); setWorking(false); setReadAt(0);
      setConfirming(''); setFailedRead(false); setAutomatic(false);
    };
    const stop = subscribeTransportTargetChange(reset);
    const visibilityChanged = () => setVisible(document.visibilityState === 'visible');
    document.addEventListener('visibilitychange', visibilityChanged);
    return () => { stop(); document.removeEventListener('visibilitychange', visibilityChanged); generation.current++; controller.current?.abort(); controller.current = null; };
  }, []);
  const request = useCallback(async (cancelId?: string) => {
    if (!enabled || busy || !localScope() || controller.current) return;
    if (cancelId && !jobs?.some(j => j.id === cancelId && ['preparing', 'sending'].includes(str(j.state)) && !j.finishedAt)) return;
    const seq = generation.current;
    const target = resolveActiveTransportTarget();
    const abort = new AbortController();
    controller.current = abort; setWorking(true); setNote('');
    let timedOut = false;
    const timeout = window.setTimeout(() => { timedOut = true; abort.abort(); }, 25000);
    const call = async (op: string, body?: Obj) => {
      if (!localScope() || generation.current !== seq) throw new Error('管理目标已变化');
      const response = await fetchAuthorizedWebUiResource('/v1/management/network-fabric/' + op, {
        method: body ? 'POST' : 'GET', headers: body ? { 'Content-Type': 'application/json' } : undefined,
        body: body ? JSON.stringify(body) : undefined, cache: 'no-store', credentials: 'omit', redirect: 'error', signal: abort.signal,
      }, target);
      if (response.status === 404) throw new Error('当前 Server 未提供长任务管理接口');
      if (!response.ok) throw new Error('任务操作未通过（HTTP ' + response.status + '）');
      return response.json() as Promise<unknown>;
    };
    try {
      const identity = obj(await call('snapshot'));
      if (identity?.nodeId !== nodeId || identity.ok !== true) throw new Error('本机 Server 身份已变化，请重新读取拓扑');
      if (cancelId) {
        const receipt = obj(await call('clipboard-bulk-job-cancel', { jobId: cancelId }));
        if (receipt?.ok !== true || obj(receipt.job)?.id !== cancelId) throw new Error('取消请求结果无法确认，请重新查询');
      }
      const rows = parseJobs(await call('clipboard-bulk-jobs'));
      if (generation.current !== seq || !localScope()) return;
      setJobs(rows); setReadAt(Date.now()); setFailedRead(false);
      if (cancelId) setNote('取消请求已返回；请以任务最新状态为准，不能据此判断远端未入库。');
    } catch (error) {
      if (generation.current === seq && (!abort.signal.aborted || timedOut)) {
        setJobs(null); setReadAt(0); setFailedRead(true);
        setNote(timedOut ? '请求超时，请重新查询任务状态' : error instanceof Error ? error.message : '任务查询失败');
      }
    } finally {
      window.clearTimeout(timeout);
      if (controller.current === abort) { controller.current = null; setWorking(false); }
    }
  }, [enabled, busy, nodeId, jobs]);

  // One timer only, scheduled after the previous request settles. Never
  // issue a mutation from a timer; pause while a confirmation is open.
  const hasActive = jobs?.some(j => active.has(str(j.state))) ?? false;
  useEffect(() => {
    if (!automatic || !enabled || !visible || busy || working || confirming || !localScope()) return;
    const delay = failedRead ? errorPollMs : jobs === null ? 0 : hasActive ? activePollMs : idlePollMs;
    const timer = window.setTimeout(() => {
      if (document.visibilityState === 'visible' && localScope()) void request();
    }, delay);
    return () => window.clearTimeout(timer);
  }, [automatic, enabled, visible, busy, working, confirming, failedRead, jobs, hasActive, request]);

  return <section className="fabric-jobs" aria-label="文件传输任务">
    <h3>Session · 文件传输任务</h3>
    <p>任务由本机 Server 管理，最多保留 32 条内存记录；重启不会自动重放任务。进度仅统计已确认分块。</p>
    {!enabled ? <p>当前 Server 未启用 P2P 长任务管理。</p> : <div className="fabric-controls">
      <Button size="small" icon={<ReloadOutlined />} loading={working} disabled={busy || working || !!confirming} onClick={() => void request()}>刷新文件传输任务</Button>
      <label><Switch size="small" aria-label="自动刷新传输任务" checked={automatic} disabled={busy} onChange={setAutomatic} /> 自动刷新</label>
      <span>{!automatic ? '自动刷新已关闭' : !visible ? '后台页面暂停刷新' : confirming ? '确认操作期间暂停刷新' : failedRead ? '查询失败，30 秒后重试' : hasActive ? '活跃任务每 2 秒刷新' : '空闲每 10 秒刷新'}</span>
      {readAt ? <span>读取于 {new Date(readAt).toLocaleString()}</span> : null}
    </div>}
    {note ? <InlineNote>{note}</InlineNote> : null}
    {!enabled || jobs === null ? null : jobs.length === 0 ? <p>当前没有文件传输任务。</p> : jobs.map(j => {
      const p = obj(j.progress), r = obj(j.result);
      const total = num(p?.totalChunks), confirmed = num(p?.confirmedChunks);
      const progress = total !== undefined && total > 0 && confirmed !== undefined && confirmed <= total;
      const state = str(j.state);
      return <div className="fabric-record fabric-job" key={str(j.id)}>
        <div className="fabric-job-header"><strong>{states[state] ?? '未知状态：' + state}</strong>
          {active.has(state) && state !== 'cancel-requested' && !j.finishedAt ? <Popconfirm title="取消这个文件传输任务？" description="已确认的分块可能保留，接收端已提交内容不会回滚。" disabled={busy || working} open={confirming === j.id} onOpenChange={open => setConfirming(open ? str(j.id) : '')} onConfirm={() => { setConfirming(''); void request(str(j.id)); }}>
            <Button size="small" danger disabled={busy || working}>请求取消</Button>
          </Popconfirm> : null}
        </div>
        <dl className="fabric-job-meta">
          <dt>任务 ID</dt><dd><code>{str(j.id)}</code></dd>
          <dt>目标节点</dt><dd><code>{str(j.nodeId)}</code></dd>
          <dt>文件 ID</dt><dd><code>{str(j.itemId)}</code></dd>
          <dt>调度模式</dt><dd>{str(j.schedule)}</dd>
          <dt>开始时间</dt><dd>{time(j.startedAt)}</dd>
          {j.finishedAt ? <><dt>结束时间</dt><dd>{time(j.finishedAt)}</dd></> : null}
        </dl>
        {progress ? <progress aria-label="已确认分块" max={total} value={confirmed} /> : null}
        <p>已确认分块 {metric(confirmed)} / {metric(total)} · 已确认字节 {metric(p?.confirmedBytes)} / {metric(p?.totalBytes)} · 复用分块 {metric(p?.reusedChunks)}</p>
        {r ? <p>新建 QUIC 连接 {metric(r.muxConnections)} · 复用连接 {metric(r.muxReusedConnections)} · Stream {metric(r.muxStreams)} · TCP 会话 {metric(r.tcpSessions)} · Relay 会话 {metric(r.relaySessions)}</p> : null}
        {j.error === 'receipt_not_confirmed' ? <p>未确认最终回执，不代表远端一定没有入库。</p> : null}
      </div>;
    })}
  </section>;
}
