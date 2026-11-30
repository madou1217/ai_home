import { useEffect, useRef, useState } from 'react';
import { ReloadOutlined } from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import { fetchAuthorizedWebUiResource, resolveActiveTransportTarget, subscribeTransportTargetChange } from '@/services/webui-auth-transport';

type Obj = Record<string, unknown>;
type State = { channels: Obj; rows: Obj[]; watches?: Obj[] };
function record(v: unknown): Obj | undefined {
  return v && typeof v === 'object' && !Array.isArray(v) ? v as Obj : undefined;
}
function count(v: unknown): number | undefined {
  return typeof v === 'number' && Number.isSafeInteger(v) && v >= 0 ? v : undefined;
}
function metric(v: unknown): string { return count(v)?.toLocaleString() ?? '—'; }
function text(v: unknown): string { return typeof v === 'string' && v.length ? v : '未知'; }
function stamp(v: unknown): string {
  const ms = typeof v === 'string' ? Date.parse(v) : NaN;
  return Number.isFinite(ms) ? new Date(ms).toLocaleString() : '未知';
}
function local() {
  return !resolveActiveTransportTarget().isRemote && ['127.0.0.1', '[::1]'].includes(window.location.hostname);
}
function records(v: unknown, max: number): Obj[] {
  if (!Array.isArray(v) || v.length > max) throw new Error('状态列表格式不受支持');
  const rows = v.map(record);
  if (rows.some(r => !r)) throw new Error('状态记录格式不受支持');
  return rows as Obj[];
}
function parse(v: unknown, nodeId: string): State {
  const root = record(v), channels = record(root?.channels);
  if (root?.ok !== true || root.nodeId !== nodeId || !channels) throw new Error('本机身份或 Session 状态不匹配，请刷新拓扑');
  const rows = records(channels.sessions, 256);
  const ids = new Set<number>();
  for (const r of rows) {
    const id = count(r.id);
    if (!id || ids.has(id) || typeof r.nodeId !== 'string' || typeof r.service !== 'string') throw new Error('无法识别认证 Channel');
    ids.add(id);
  }
  if (count(channels.readyChannels) !== rows.length) throw new Error('认证 Channel 数量不匹配');
  const watches = root.watches === undefined ? undefined : records(root.watches, 8);
  return { channels, rows, watches };
}
const outcomeLabels: Record<string, string> = { reachable: '认证挑战成功', unavailable: '路径不可达', rejected: '认证或业务拒绝' };
const watchLabels: Record<string, string> = { running: '监测中', stopped: '已停止', rejected: '已拒绝', 'authorization-changed': '授权已变化' };

export default function FabricSessionDashboard({ nodeId, busy }: { nodeId: string; busy: boolean }) {
  const [state, setState] = useState<State | null>(null);
  const [working, setWorking] = useState(false);
  const [note, setNote] = useState('');
  const controller = useRef<AbortController | null>(null);
  const generation = useRef(0);
  useEffect(() => {
    const reset = () => {
      generation.current++;
      controller.current?.abort(); controller.current = null;
      setState(null); setNote(''); setWorking(false);
    };
    const stop = subscribeTransportTargetChange(reset);
    return () => { stop(); generation.current++; controller.current?.abort(); controller.current = null; };
  }, []);
  const refresh = async () => {
    if (busy || controller.current || !local()) return;
    const target = resolveActiveTransportTarget(), seq = generation.current, abort = new AbortController();
    controller.current = abort; setWorking(true); setNote(''); setState(null);
    let timedOut = false;
    const timer = window.setTimeout(() => { timedOut = true; abort.abort(); }, 25000);
    try {
      const res = await fetchAuthorizedWebUiResource('/v1/management/network-fabric/sessions', {
        method: 'GET', cache: 'no-store', credentials: 'omit', redirect: 'error', signal: abort.signal,
      }, target);
      if (res.status === 404 || res.status === 405) throw new Error('当前 Server 未提供 Session 诊断接口');
      if (!res.ok) throw new Error('读取 Session 失败（HTTP ' + res.status + '）');
      const next = parse(await res.json(), nodeId);
      if (generation.current === seq && local() && !abort.signal.aborted) setState(next);
    } catch (err) {
      if (generation.current === seq && (!abort.signal.aborted || timedOut)) setNote(timedOut ? 'Session 查询超时' : err instanceof Error ? err.message : 'Session 查询失败');
    } finally {
      window.clearTimeout(timer);
      if (controller.current === abort) { controller.current = null; setWorking(false); }
    }
  };
  return <section className="fabric-sessions" aria-label="认证 Session 与探测">
    <h3>Session · 认证通道与探测</h3>
    <div className="fabric-controls"><Button size="small" icon={<ReloadOutlined />} loading={working} disabled={busy || working} onClick={() => void refresh()}>刷新 Session 诊断</Button></div>
    <p>本机 Channel 不是物理连接数；读写字节包含协议数据。探测是独立认证挑战的历史采样，不证明其他业务实时可达。</p>
    {note ? <InlineNote>{note}</InlineNote> : null}
    {state ? <>
      <p>通道快照时间：{stamp(state.channels.observedAt)}</p>
      <dl className="fabric-pool-metrics">
        <div><dt>已认证通道</dt><dd>{metric(state.channels.readyChannels)}</dd></div>
        <div><dt>已登记 / 上限</dt><dd>{metric(state.channels.registeredChannels)} / {metric(state.channels.channelLimit)}</dd></div>
        <div><dt>握手中 / 上限</dt><dd>{metric(state.channels.pendingHandshakes)} / {metric(state.channels.handshakeLimit)}</dd></div>
      </dl>
      {state.rows.length === 0 ? <p>快照中没有已认证通道。</p> : state.rows.map(r => <div className="fabric-record fabric-session-row" key={metric(r.id)}>
        <strong>Channel #{metric(r.id)} · {r.direction === 'inbound' ? '入站' : r.direction === 'outbound' ? '出站' : '方向未知'} · {text(r.service)}</strong>
        <code>{text(r.nodeId)}</code>
        <span>Epoch {metric(r.epoch)} · 认证时间 {stamp(r.readyAt)}</span>
        <span>读取 {metric(r.readBytes)} B · 写入 {metric(r.writtenBytes)} B</span>
        <span>最近读取 {stamp(r.lastReadAt)} · 最近写入 {stamp(r.lastWriteAt)}</span>
      </div>)}
      <h3>QUIC · 复用前认证挑战</h3>
      <p>以下为本机进程累计统计，仅在借用连接时执行挑战，不是后台心跳或实时在线证明。</p>
      {record(state.channels.quicReuseHealth) ? <dl className="fabric-pool-metrics" aria-label="QUIC 复用健康统计">
        <div><dt>挑战成功</dt><dd>{metric(record(state.channels.quicReuseHealth)?.confirmed)}</dd></div>
        <div><dt>挑战失败</dt><dd>{metric(record(state.channels.quicReuseHealth)?.failed)}</dd></div>
        <div><dt>旧协议连接</dt><dd>{metric(record(state.channels.quicReuseHealth)?.legacyConnections)}</dd></div>
        <div><dt>成功挑战累计耗时 (μs)</dt><dd>{metric(record(state.channels.quicReuseHealth)?.challengeMicros)}</dd></div>
      </dl> : <p>当前 Server 未提供 QUIC 复用健康统计。</p>}
      <h3>独立认证探测（历史采样）</h3>
      <p>在下方持续健康监测中显式启动已登记 TCP 探针。读取本面板不会启动新的探测。过期或授权变化的采样由 Server 清除。</p>
      {state.watches === undefined ? <p>当前 Server 未提供合并探测快照。</p> : state.watches.length === 0 ? <p>当前没有已登记的监测任务。</p> : state.watches.map((w,i) => {
        const sample = record(w.last);
        return <div className="fabric-record fabric-session-row" key={text(w.pathId) + '-' + i}>
          <strong>{text(w.pathId)} · {watchLabels[text(w.state)] ?? text(w.state)}</strong>
          <span>间隔 {metric(w.intervalSeconds)} 秒 · 累计采样 {metric(w.samples)}</span>
          {sample ? <span>{outcomeLabels[text(sample.outcome)] ?? '未知结果'} · {stamp(sample.observedAt)}{count(sample.connectionAndProbeMs) !== undefined ? ' · 连接及挑战总耗时 ' + metric(sample.connectionAndProbeMs) + ' ms' : ''}</span> : <span>没有有效历史采样</span>}
        </div>;
      })}
    </> : null}
  </section>;
}
