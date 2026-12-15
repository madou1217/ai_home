import type { WebUiTransportTarget } from '@/services/webui-auth-transport';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { requirementsAPI, type RequirementEvent } from './requirements-api';
import type { RequirementEventsPage, RequirementTimelineFilters } from './requirement-timeline-types';

type Operation = 'head' | 'before' | 'after';
interface Failure { message: string; operation: Operation; needsReload: boolean }
interface TimelineState {
  key: string;
  events: RequirementEvent[];
  loading: boolean;
  loadingOlder: boolean;
  refreshing: boolean;
  hasOlder: boolean;
  failure: Failure | null;
}
interface Controls { key: string; refresh: () => void; loadOlder: () => void }

class TimelinePageError extends Error {}
const emptyState = (key: string): TimelineState => ({
  key, events: [], loading: true, loadingOlder: false, refreshing: false, hasOlder: false, failure: null
});

function pageFailure(error: unknown, operation: Operation): Failure {
  const response = (error as { response?: { status?: number; data?: { message?: string; error?: string } } })?.response;
  const code = response?.data?.error;
  return {
    operation,
    needsReload: error instanceof TimelinePageError || response?.status === 400 || response?.status === 404 || response?.status === 409,
    message: response?.data?.message || (code === 'requirements_events_cursor_stale' ? '历史游标已失效，请重新加载当前筛选。' : error instanceof Error ? error.message : '时间线暂时无法加载，请重试。')
  };
}

function validatePage(
  result: { events: RequirementEvent[]; page: RequirementEventsPage },
  requirementId: string,
  filters: RequirementTimelineFilters,
  operation: Operation,
  cursor?: string
): void {
  const { page, events } = result;
  const direction = operation === 'after' ? 'after' : 'before';
  if (!page || page.direction !== direction || page.order !== (direction === 'after' ? 'asc' : 'desc')
    || page.view !== filters.view || page.scope !== filters.scope || page.stage !== filters.stage
    || (page.runId || '') !== (filters.runId || '') || typeof page.hasMore !== 'boolean'
    || !Array.isArray(events)) {
    throw new TimelinePageError('时间线分页范围不匹配或服务尚未提供分页，请重新加载。');
  }
  if (operation !== 'before' && (typeof page.afterCursor !== 'string' || !page.afterCursor)) {
    throw new TimelinePageError('时间线缺少新记录水位，请重新加载。');
  }
  if (page.hasMore && (!events.length || typeof page.nextCursor !== 'string' || !page.nextCursor || page.nextCursor === cursor
    || (direction === 'before' && page.beforeCursor !== page.nextCursor)
    || (direction === 'after' && page.afterCursor !== page.nextCursor))) {
    throw new TimelinePageError('时间线分页游标未前进，请重新加载。');
  }
  let previous: number | undefined;
  const pageIds = new Set<string>();
  for (const event of events) {
    const sequence = event.sequence;
    if (!event.id || pageIds.has(event.id) || event.requirementId !== requirementId || typeof sequence !== 'number' || !Number.isSafeInteger(sequence) || sequence <= 0
      || (previous !== undefined && (direction === 'after' ? sequence <= previous : sequence >= previous))) {
      throw new TimelinePageError('时间线记录顺序不完整，请重新加载。');
    }
    pageIds.add(event.id);
    previous = sequence;
  }
}

/** Older-history paging and live following have independent cursors. Neither replaces loaded rows. */
export function useRequirementTimeline(requirementId: string, updatedAt: number, filters: RequirementTimelineFilters, device: WebUiTransportTarget) {
  const { view, scope, stage, runId } = filters;
  const target = useMemo(() => ({ requirementId, filters: { view, scope, stage, ...(runId ? { runId } : {}) } }), [requirementId, view, scope, stage, runId]);
  const [reloadVersion, setReloadVersion] = useState(0);
  const key = useMemo(() => JSON.stringify([device.scopeKey, target, reloadVersion]), [device.scopeKey, target, reloadVersion]);
  const [state, setState] = useState<TimelineState>(() => emptyState(key));
  const generation = useRef(0);
  const controls = useRef<Controls | null>(null);

  useEffect(() => {
    const currentGeneration = ++generation.current;
    const controller = new AbortController();
    const entries = new Map<string, RequirementEvent>();
    const sequenceOwners = new Map<number, string>();
    let current = emptyState(key);
    let disposed = false;
    let headLoaded = false;
    let headPending = false;
    let olderPending = false;
    let afterPending = false;
    let refreshRequested = false;
    let stopped = false;
    let beforeCursor: string | undefined;
    let afterCursor: string | undefined;
    let refreshTimer: number | undefined;
    const active = () => !disposed && generation.current === currentGeneration;

    const publish = (patch: Partial<TimelineState>) => {
      if (!active()) return;
      current = { ...current, ...patch };
      setState(current);
    };
    const merge = (events: RequirementEvent[]) => {
      // Check the whole page before mutating the visible history.
      for (const event of events) {
        const sequence = event.sequence as number;
        const existing = entries.get(event.id);
        const owner = sequenceOwners.get(sequence);
        if ((existing && existing.sequence !== sequence) || (owner && owner !== event.id)) {
          throw new TimelinePageError('时间线记录标识冲突，请重新加载。');
        }
      }
      for (const event of events) {
        entries.set(event.id, event);
        sequenceOwners.set(event.sequence as number, event.id);
      }
      if (events.length) publish({ events: [...entries.values()].sort((a, b) => (b.sequence as number) - (a.sequence as number)) });
    };
    const clearFailure = (operation: Operation) => {
      if (current.failure?.operation === operation) publish({ failure: null });
    };
    const fail = (error: unknown, operation: Operation) => {
      if (!active() || controller.signal.aborted || (stopped && current.failure?.needsReload)) return;
      const failure = pageFailure(error, operation);
      if (failure.needsReload) {
        stopped = true;
        window.clearInterval(poll);
        controller.abort();
      }
      publish({ failure });
    };
    const fetchPage = async (operation: Operation, cursor?: string) => {
      const result = await requirementsAPI.eventPage(target.requirementId, {
        ...target.filters, limit: 100,
        ...(operation === 'before' ? { before: cursor } : operation === 'after' ? { after: cursor } : {})
      }, device, controller.signal);
      if (!active() || stopped) return null;
      validatePage(result, target.requirementId, target.filters, operation, cursor);
      return result;
    };
    const queueRefresh = () => {
      if (!active() || stopped) return;
      refreshRequested = true;
      if (refreshTimer !== undefined) return;
      refreshTimer = window.setTimeout(() => {
        refreshTimer = undefined;
        if (document.visibilityState === 'visible') void followNewEvents();
      }, 200);
    };

    async function loadHead() {
      if (!active() || stopped || headPending || headLoaded) return;
      headPending = true;
      refreshRequested = false;
      publish({ loading: true });
      let succeeded = false;
      try {
        const result = await fetchPage('head');
        if (!result) return;
        merge(result.events);
        beforeCursor = result.page.beforeCursor;
        afterCursor = result.page.afterCursor;
        headLoaded = true;
        clearFailure('head');
        publish({ hasOlder: result.page.hasMore });
        succeeded = true;
      } catch (error) { fail(error, 'head'); }
      finally {
        headPending = false;
        publish({ loading: false });
        if (succeeded && refreshRequested) queueRefresh();
      }
    }

    async function followNewEvents() {
      if (!active() || stopped) return;
      if (headPending || afterPending) { refreshRequested = true; return; }
      if (!headLoaded) { await loadHead(); return; }
      afterPending = true;
      refreshRequested = false;
      publish({ refreshing: true });
      let succeeded = false;
      try {
        // The server returns the oldest unread page first. Drain every page before advancing to the head.
        while (active() && !stopped) {
          const result = await fetchPage('after', afterCursor);
          if (!result) return;
          merge(result.events);
          afterCursor = result.page.afterCursor;
          if (!result.page.hasMore) break;
        }
        clearFailure('after');
        succeeded = true;
      } catch (error) { fail(error, 'after'); }
      finally {
        afterPending = false;
        publish({ refreshing: false });
        if (succeeded && refreshRequested) queueRefresh();
      }
    }

    async function loadOlder() {
      if (!active() || stopped || !headLoaded || olderPending || !current.hasOlder || !beforeCursor) return;
      olderPending = true;
      publish({ loadingOlder: true });
      try {
        const result = await fetchPage('before', beforeCursor);
        if (!result) return;
        merge(result.events);
        beforeCursor = result.page.beforeCursor;
        // Older pages never move the live-follow watermark.
        publish({ hasOlder: result.page.hasMore });
        clearFailure('before');
      } catch (error) { fail(error, 'before'); }
      finally { olderPending = false; publish({ loadingOlder: false }); }
    }

    controls.current = { key, refresh: queueRefresh, loadOlder: () => { void loadOlder(); } };
    publish(current);
    void loadHead();
    const onVisible = () => { if (document.visibilityState === 'visible') queueRefresh(); };
    window.addEventListener('focus', onVisible);
    document.addEventListener('visibilitychange', onVisible);
    const poll = window.setInterval(onVisible, 5000);
    return () => {
      disposed = true;
      controller.abort();
      if (refreshTimer !== undefined) window.clearTimeout(refreshTimer);
      window.clearInterval(poll);
      window.removeEventListener('focus', onVisible);
      document.removeEventListener('visibilitychange', onVisible);
      if (controls.current?.key === key) controls.current = null;
    };
  }, [key, target, device]);

  useEffect(() => {
    if (controls.current?.key === key) controls.current.refresh();
  }, [key, updatedAt]);
  const refresh = useCallback(() => { if (controls.current?.key === key) controls.current.refresh(); }, [key]);
  const loadOlder = useCallback(() => { if (controls.current?.key === key) controls.current.loadOlder(); }, [key]);
  const reload = useCallback(() => setReloadVersion((version) => version + 1), []);
  return { ...(state.key === key ? state : emptyState(key)), refresh, loadOlder, reload };
}
