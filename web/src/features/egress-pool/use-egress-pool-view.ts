import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react';
import { watchEgressUpstreams } from '@/services/api';
import { egressPoolAPI } from './egress-pool-api';
import type { NodeFilter } from './egress-pool-presentation';
import type { EgressPoolView } from './types';

type Filters = { poolId: string; filter: NodeFilter; query: string };
type Selection = Filters & { page: number; pageSize: number };

interface RequestScope {
  selection: Selection;
  version?: string;
  controller?: AbortController;
  queued: boolean;
}

interface Snapshot {
  selection: Selection;
  view: EgressPoolView;
  fetchedAt: number;
}

export function useEgressPoolView(autoRefresh: boolean) {
  const [selection, setSelection] = useState<Selection>({ poolId: '', filter: 'all', query: '', page: 1, pageSize: 50 });
  const [snapshot, setSnapshot] = useState<Snapshot>();
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const scopeRef = useRef<RequestScope>();

  // SSE、手动刷新和异步操作结束后都读当前筛选，不捕获发起操作时的页码或池。
  const load = useCallback(async function load(force = false): Promise<EgressPoolView | null | undefined> {
    const scope = scopeRef.current;
    if (!scope) return;
    if (scope.controller && !force) {
      // 连续通知合并为一次补读，避免慢请求被持续抢占。
      scope.queued = true;
      return;
    }
    if (force) {
      scope.controller?.abort();
      scope.version = undefined;
      setLoading(true);
    }
    const controller = new AbortController();
    scope.controller = controller;
    scope.queued = false;
    try {
      const next = await egressPoolAPI.view({ ...scope.selection, version: scope.version }, controller.signal);
      if (controller.signal.aborted) return;
      // 304 只复用同一份筛选快照，保留时间锚点，避免延长冷却倒计时。
      if (next) {
        scope.version = next.version;
        setSnapshot({ selection: scope.selection, view: next, fetchedAt: Date.now() });
      } else if (!scope.version) {
        throw new Error('未获取到当前筛选的节点，请刷新');
      }
      setError('');
      return next;
    } catch (cause: unknown) {
      if (!controller.signal.aborted) setError((cause as Error)?.message?.trim() || '出口池状态读取失败');
    } finally {
      if (!controller.signal.aborted) {
        scope.controller = undefined;
        setLoading(false);
        if (scope.queued) void load();
      }
    }
  }, []);

  useLayoutEffect(() => {
    const scope: RequestScope = { selection, queued: false };
    scopeRef.current = scope;
    setError('');
    void load(true);
    return () => {
      scope.controller?.abort();
      scopeRef.current = undefined;
    };
  }, [selection, load]);

  useEffect(() => {
    if (!autoRefresh) return;
    const source = watchEgressUpstreams();
    const refresh = () => {
      if (document.visibilityState === 'visible') void load();
    };
    source.onopen = refresh;
    source.onmessage = refresh;
    document.addEventListener('visibilitychange', refresh);
    return () => {
      source.close();
      document.removeEventListener('visibilitychange', refresh);
    };
  }, [autoRefresh, load]);

  // 全局状态、池目录和输入框保持挂载。按选择对象隔离每次切换（包括 A → B → A），
  // 在新请求启动前的第一次渲染就撤下旧行、分页和操作，失败也不能退回旧页。
  return {
    selection,
    changeFilters: (patch: Partial<Filters>) => setSelection((prev) => ({ ...prev, ...patch, page: 1 })),
    changePage: (page: number) => setSelection((prev) => ({ ...prev, page })),
    view: snapshot?.view,
    pageView: snapshot?.selection === selection && !error ? snapshot.view : undefined,
    nodeCounts: snapshot?.selection.poolId === selection.poolId ? snapshot.view.nodeCounts : undefined,
    fetchedAt: snapshot?.fetchedAt,
    loading,
    error,
    load
  };
}
