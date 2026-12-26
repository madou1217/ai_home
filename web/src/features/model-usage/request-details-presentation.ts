import type { Account } from '@/types';
import { getAccountIdentityLabel } from '@/utils/account-labels';
import type { RequestRow, RequestView } from './request-page-api';

export const viewLabels: Record<RequestView, string> = {
  usage: '网关入账', 'without-session': '无会话 ID', 'without-cost': '无成本金额',
  all: '全部请求', failed: '失败', succeeded: '成功'
};

export const viewCaptions: Record<RequestView, string> = {
  usage: '按网关入账时间排列，不含本地扫描。仅有用量表示未记录交付结果。',
  'without-session': '这些记录没有会话 ID，计入模型用量，不参与会话排名。',
  'without-cost': '账本没有正金额，可能缺少定价或费率为零，不能据此判断免费。',
  all: '按请求结束时间排列，仅含启用记录后的网关请求。',
  failed: '包含流式传输中途失败的请求，即使 HTTP 状态为 200。',
  succeeded: '交付成功不代表返回了用量。没有用量时 Tokens 显示为「—」。'
};

export function accountName(accounts: Map<string, Account>, ref: string) {
  if (!ref) return '未记录账号';
  const account = accounts.get(ref);
  if (!account) return ref;
  const provider = String(account.provider || '').trim();
  const displayId = String(account.displayId || '').trim();
  if (provider && displayId) return `${provider}#${displayId} (CLI)`;
  return getAccountIdentityLabel(account) || ref;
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
