import type { Account } from '@/types';
import type { RequestRow, RequestView } from './request-page-api';

export const viewLabels: Record<RequestView, string> = {
  usage: '网关入账', all: '全部请求', failed: '失败', succeeded: '成功'
};

export function accountName(accounts: Map<string, Account>, ref: string) {
  if (!ref) return '未记录账号';
  const account = accounts.get(ref);
  return account?.displayName || account?.email || ref;
}

export function outcomeLabel(row: RequestRow) {
  if (row.outcome === 'unobserved') return '仅有用量';
  const label = row.outcome === 'failed' ? '失败' : '成功';
  return row.statusCode ? `${label} · ${row.statusCode}` : label;
}

export function timingLabel(row: RequestRow) {
  if (!row.requestType) return '未记录';
  const transport = { stream: '流式', sync: '同步', websocket: 'WebSocket' }[row.requestType];
  return `${transport} · ${row.durationMs > 0 ? `${row.durationMs.toLocaleString()} ms` : '<1 ms'}`;
}

export function sourceLabel(row: RequestRow) {
  if (!row.hasUsage) return '未关联用量';
  if (row.sourceKind === 'server_go_gateway') return 'Go 网关账本';
  return row.sourceKind.endsWith('_estimated') ? '历史估算' : '历史网关记录';
}
