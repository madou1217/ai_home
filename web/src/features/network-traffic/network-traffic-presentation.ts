import type { NetworkTraceRecord } from './types';

export const CATEGORY_LABELS: Record<string, string> = {
  relay: 'Relay 中转',
  native_cli: 'CLI 原生',
  internal_oauth: 'OAuth 刷新',
  internal_usage: '额度查询',
  internal_models: '模型发现',
  internal_probe: '出口探测',
  internal_other: '内部请求'
};

export const CATEGORY_COLORS: Record<string, string> = {
  relay: 'blue',
  native_cli: 'purple',
  internal_oauth: 'cyan',
  internal_usage: 'geekblue',
  internal_models: 'default',
  internal_probe: 'gold',
  internal_other: 'default'
};

export const EGRESS_MODE_LABELS: Record<string, string> = {
  pool: '出口池',
  url: '外部代理',
  proxy: '代理',
  system: '系统代理',
  tun: '外部 TUN',
  direct: '直连',
  ssh: 'SSH 出口',
  unbound: '默认网络',
  legacy_unknown: '未上报（旧进程）'
};

export function formatBytes(bytes?: number | null): string {
  const n = Number(bytes || 0);
  if (!Number.isFinite(n) || n <= 0) return '0 B';
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  if (n < 1024 * 1024 * 1024) return `${(n / (1024 * 1024)).toFixed(2)} MB`;
  return `${(n / (1024 * 1024 * 1024)).toFixed(2)} GB`;
}

export function formatSpeed(bps?: number | null): string {
  const n = Number(bps || 0);
  if (!Number.isFinite(n) || n <= 0) return '—';
  if (n < 1024) return `${Math.round(n)} B/s`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB/s`;
  return `${(n / (1024 * 1024)).toFixed(2)} MB/s`;
}

export function formatDurationMs(ms?: number | null): string {
  const n = Number(ms || 0);
  if (!Number.isFinite(n) || n <= 0) return '—';
  if (n < 1000) return `${Math.round(n)} ms`;
  if (n < 60_000) return `${(n / 1000).toFixed(2)} s`;
  const mins = Math.floor(n / 60_000);
  const secs = Math.round((n % 60_000) / 1000);
  return `${mins}m ${secs}s`;
}

export function describeEgressRoute(rec: Pick<NetworkTraceRecord, 'egressMode' | 'egressNodeName' | 'egressExitIp' | 'egressRegion' | 'egressProxy' | 'hostRouteHint'>): string {
  const mode = EGRESS_MODE_LABELS[rec.egressMode] || rec.egressMode || '默认网络';
  const parts = [mode];
  if (rec.egressNodeName) parts.push(rec.egressNodeName);
  if (rec.egressExitIp) parts.push(rec.egressExitIp);
  else if (rec.egressProxy && !rec.egressNodeName) parts.push(rec.egressProxy);
  if (rec.hostRouteHint) parts.push(rec.hostRouteHint);
  return parts.join(' · ');
}

export function shortAccountRef(ref?: string | null): string {
  if (!ref) return '—';
  return ref.length > 15 ? `${ref.slice(0, 9)}…${ref.slice(-4)}` : ref;
}

export function isFailedTrace(rec: Pick<NetworkTraceRecord, 'errorCode' | 'statusCode'>): boolean {
  return Boolean(rec.errorCode) || (rec.statusCode > 0 && rec.statusCode >= 400);
}
