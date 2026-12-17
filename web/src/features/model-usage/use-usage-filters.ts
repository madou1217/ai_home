import { useMemo, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import dayjs, { type Dayjs } from 'dayjs';
import { providerIds } from '@/providers/catalog';
import { resolveActiveServer } from '@/services/webui-auth-transport';
import { parseGatewayWindow } from './gateway-request-window';
import { buildUsageRangeByMode, USAGE_RANGE_OPTIONS, type UsageProviderFilter, type UsageRangeMode } from './model-usage-query';
import type { UsageBreakdownTarget } from './UsageBreakdownDrawer';
import type { LedgerView } from './request-page-api';

type Range = [Dayjs, Dayjs];
const sections = ['overview', 'requests', 'runs'] as const;
type Section = typeof sections[number];

function readRange(value: string | null): Range | null {
  if (!value || !/^\d{1,15}\.\d{1,15}$/.test(value)) return null;
  const [from, to] = value.split('.').map(Number);
  if (from <= 0 || to < from || dayjs(to).year() > 9999) return null;
  return [dayjs(from), dayjs(to)];
}

function setFilter(params: URLSearchParams, name: string, value?: string) {
  if (value) params.set(name, value);
  else params.delete(name);
}

// The URL carries the actual interval (inclusive milliseconds), not a relative
// label recomputed on navigation. Only an explicit refresh advances a preset.
export function useUsageFilters() {
  const [params, navigate] = useSearchParams();
  const section = sections.find(key => key === params.get('tab')) ?? 'overview';
  const [today] = useState(() => buildUsageRangeByMode('today'));
  const gatewayWindow = params.get('gatewayWindow');
  const usageWindow = params.get('usageWindow');
  const parsed = useMemo(() => gatewayWindow !== null
    ? parseGatewayWindow(gatewayWindow)?.range : readRange(usageWindow), [gatewayWindow, usageWindow]);
  const invalidRange = !parsed && (gatewayWindow !== null || usageWindow !== null);
  const range = parsed || today;
  const rangeMode: UsageRangeMode = gatewayWindow !== null ? 'custom' : !parsed ? 'today'
    : USAGE_RANGE_OPTIONS.find(item => item.value === params.get('range'))?.value ?? 'custom';
  const provider = providerIds.find(id => id === params.get('provider')) ?? ('' as const);
  const model = (params.get('model') || '').trim();
  const filterError = invalidRange ? '时间范围无效，请重新选择时间范围。'
    : params.get('provider') && !provider ? '无法识别此 Provider，请重新选择。' : '';

  function current() {
    const next = new URLSearchParams(params);
    setFilter(next, 'server', resolveActiveServer().serverId);
    if (!invalidRange && !gatewayWindow) writeRange(next, rangeMode, range);
    return next;
  }
  function writeRange(next: URLSearchParams, mode: UsageRangeMode, bounds: Range) {
    next.delete('gatewayWindow');
    next.set('usageWindow', bounds.map(date => date.valueOf()).join('.'));
    next.set('range', mode);
  }
  function changeRange(mode: UsageRangeMode, bounds: Range, clearModel = true) {
    const next = current();
    writeRange(next, mode, bounds);
    if (clearModel) next.delete('model');
    navigate(next, { replace: true });
  }
  function changeProvider(value: UsageProviderFilter) {
    const next = current();
    setFilter(next, 'provider', value);
    for (const key of ['model', 'accountRef', 'sessionId', 'requestId', 'searchBy']) next.delete(key);
    navigate(next, { replace: true });
  }
  function changeModel(value: string) {
    const next = current();
    setFilter(next, 'model', value);
    navigate(next, { replace: true });
  }
  function resetFilters() {
    const next = new URLSearchParams();
    for (const key of ['server', 'tab', 'scope']) setFilter(next, key, params.get(key) || '');
    navigate(next, { replace: true });
  }
  function selectSection(value: Section) {
    const next = current();
    setFilter(next, 'tab', value === 'overview' ? '' : value);
    navigate(next, { replace: true });
  }
  function openLedger(view: LedgerView, target?: UsageBreakdownTarget, accountRef?: string) {
    const next = current();
    // A home snapshot refers to delivery IDs. Billing has its own time axis
    // and may have no matching HTTP request, endpoint or request ID at all.
    writeRange(next, rangeMode, range);
    next.delete('endpoint');
    next.delete('requestId');
    next.delete('searchBy');
    next.set('tab', 'requests');
    next.set('view', view);
    setFilter(next, 'provider', target?.row.provider || provider);
    setFilter(next, 'model', target?.kind === 'model' ? target.row.model : model);
    setFilter(next, 'sessionId', target?.kind === 'session' ? target.row.sessionId : '');
    setFilter(next, 'accountRef', accountRef);
    navigate(next);
  }
  return { section, selectSection, rangeMode, range, provider, model, filterError,
    changeRange, changeProvider, changeModel, openLedger, resetFilters };
}
