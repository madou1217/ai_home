import dayjs, { type Dayjs } from 'dayjs';
import { buildServerScopedHref } from '@/services/server-selection-scope';
import { resolveActiveServer } from '@/services/webui-auth-transport';
import type { ManagementMetrics } from '@/types';

// A click refers to the displayed counters, not the time at which the next
// page happens to mount. Keep the bounds on reload and across pagination.
export function gatewayRequestLink(metrics: ManagementMetrics | null) {
  const snapshot = metrics?.requestWindow;
  if (!snapshot || metrics.historyDropped || !metrics.totalRequests) return undefined;
  const { fromMs, toMs, firstId, lastId } = snapshot;
  const token = [fromMs, toMs, firstId, lastId].join('.');
  if (!parseGatewayWindow(token) || lastId - firstId + 1 !== metrics.totalRequests) return undefined;
  const { serverId } = resolveActiveServer();
  return (endpoint?: string) => {
    const params = new URLSearchParams({ tab: 'requests', view: 'all', gatewayWindow: token });
    if (endpoint) params.set('endpoint', endpoint);
    return buildServerScopedHref(`/usage?${params}`, serverId);
  };
}

export function parseGatewayWindow(token: string | null) {
  if (!token || !/^\d{1,16}(?:\.\d{1,16}){3}$/.test(token)) return null;
  const values = token.split('.').map(Number);
  const [from, to, firstId, lastId] = values;
  if (!values.every(n => Number.isSafeInteger(n) && n > 0) || from > to || firstId > lastId) return null;
  const range: [Dayjs, Dayjs] = [dayjs(from), dayjs(to)];
  if (range.some(date => !date.isValid() || date.year() > 9999)) return null;
  return { range, firstId, lastId };
}
