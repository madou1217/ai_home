type Props = { p2p: unknown; readAt: number };
type RecordValue = Record<string, unknown>;

function record(value: unknown): RecordValue | undefined {
  return value && typeof value === 'object' && !Array.isArray(value) ? value as RecordValue : undefined;
}
function count(value: unknown): number | undefined {
  return typeof value === 'number' && Number.isSafeInteger(value) && value >= 0 ? value : undefined;
}
function dateLabel(value: unknown): string {
  const timestamp = typeof value === 'string' ? Date.parse(value) : NaN;
  return Number.isFinite(timestamp) ? new Date(timestamp).toLocaleString() : '未知';
}
function text(value: unknown): string {
  return typeof value === 'string' && value.length > 0 ? value : '未知';
}
function metric(value: unknown): string {
  const n = count(value);
  return n === undefined ? '—' : n.toLocaleString();
}

// Read-only historical snapshot. Never infer online status or authorize a
// send from cached connection metadata. Older servers may omit new fields.
export default function FabricConnectionPool({ p2p, readAt }: Props) {
  const state = record(p2p);
  const pool = record(state?.bulkQUICCache);
  const idle = count(pool?.idleConnections);
  const capacity = count(pool?.capacity);
  const paths = Array.isArray(pool?.paths) ? pool.paths.map(record).filter((v): v is RecordValue => !!v) : undefined;
  const metrics = [
    ['空闲连接', idle === undefined ? '—' : capacity === undefined ? metric(idle) : metric(idle) + ' / ' + metric(capacity)],
    ['缓存命中', metric(pool?.hits)],
    ['缓存未命中', metric(pool?.misses)],
    ['LRU 淘汰', metric(pool?.evictions)],
    ['失效回收', metric(pool?.invalidations)],
  ];
  return <section className="fabric-pool" aria-label="QUIC 连接池">
    <h3>QUIC · 共享连接池</h3>
    {!pool || idle === undefined ? <p>{state?.enabled === false ? 'P2P 未启用。' : '当前 Server 未提供连接池状态。'}</p> : <>
      <p>快照读取于 {new Date(readAt).toLocaleString()}，请刷新拓扑获取新状态。缓存记录不代表实时在线或业务授权。</p>
      <dl className="fabric-pool-metrics">
        {metrics.map(([label, value]) => <div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}
      </dl>
      <p>空闲回收：{metric(pool.idleTimeoutSeconds)} 秒 · 最大复用年龄：{metric(pool.maxReuseAgeSeconds)} 秒</p>
      {paths === undefined ? <p>当前 Server 未提供逐路径详情。</p> : paths.length === 0 ? <p>快照中没有空闲连接。</p> :
        paths.map((p, i) => <div className="fabric-record fabric-pool-path" key={text(p.pathId) + '-' + i}>
          <strong>{text(p.pathId)}</strong>
          <code>{text(p.nodeId)}</code><code>{text(p.endpoint)}</code>
          <span>信任 Epoch {metric(p.epoch)} · 已开启 Stream {metric(p.streamsUsed)}</span>
          <span>空闲起始：{dateLabel(p.idleSince)} · 预计回收期限：{dateLabel(p.expiresAt)}</span>
        </div>)}
    </>}
  </section>;
}
