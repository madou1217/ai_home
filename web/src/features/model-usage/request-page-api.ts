import api from '@/services/api';
import type { ModelUsageQuery, ModelUsageRequestRow } from '@/types';

export const ledgerViews = ['usage', 'without-session', 'without-cost'] as const;
export const deliveryViews = ['all', 'failed', 'succeeded'] as const;
export const requestViews = [...ledgerViews, ...deliveryViews] as const;
export type LedgerView = typeof ledgerViews[number];
export type RequestView = typeof requestViews[number];
export type RequestRow = Omit<ModelUsageRequestRow, 'requestType'> & {
  requestType: ModelUsageRequestRow['requestType'] | 'websocket';
  rowKey: string;
  sourceKind: string;
  accountRef: string;
  sessionId: string;
  outcome: 'failed' | 'succeeded' | 'unobserved';
  hasUsage: boolean;
  egressMode?: string;
  egressNodeName?: string;
  egressExitIp?: string;
  egressRegion?: string;
  txBytes?: number;
  rxBytes?: number;
  txBps?: number;
  rxBps?: number;
  ttfbMs?: number;
};
export interface RequestPage {
  view: RequestView;
  rows: RequestRow[];
  nextCursor: string;
  totals: {
    total: number;
    succeeded: number;
    failed: number;
    unobserved: number;
    withUsage: number;
    totalTokens: number;
  };
  droppedSinceStart: number;
  endpoint?: string;
  firstId?: number;
  lastId?: number;
}

export interface DeliveryFilter {
  endpoint?: string;
  firstId?: number;
  lastId?: number;
}

export interface DetailFilter {
  accountRef?: string;
  requestId?: string;
  sessionId?: string;
}

export async function readRequestPage(
  query: ModelUsageQuery, view: RequestView, filters: DetailFilter & DeliveryFilter, cursor: string, signal: AbortSignal
) {
  const { data } = await api.get<RequestPage>('/webui/management/usage/requests', {
    signal,
    params: { from: query.from, to: query.to, provider: query.provider, model: query.model,
      view, ...filters, cursor, limit: 40 }
  });
  // An older server ignores the new parameters and returns a different population.
  if (data?.view !== view || !Array.isArray(data.rows) || typeof data.nextCursor !== 'string' ||
      !data.totals || !Number.isFinite(data.totals.total) || !Number.isFinite(data.totals.succeeded) ||
      !Number.isFinite(data.totals.failed) || !Number.isFinite(data.totals.unobserved) ||
      !Number.isFinite(data.totals.withUsage) || !Number.isFinite(data.totals.totalTokens)) {
    throw new Error('当前 Server 尚不支持分页请求明细，请先更新 Server。');
  }
  if ((filters.endpoint && data.endpoint !== filters.endpoint) ||
      (filters.firstId && (data.firstId !== filters.firstId || data.lastId !== filters.lastId))) {
    throw new Error('当前 Server 未确认首页范围或接口筛选，请先更新 Server。');
  }
  return data;
}
