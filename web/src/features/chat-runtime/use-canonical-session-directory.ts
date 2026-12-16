import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import { createBrowserSessionDirectoryClient } from '@/chat-runtime';
import {
  resolveActiveTransportTarget,
  resolveWebUiManagementKey,
  subscribeTransportTargetChange,
} from '@/services/webui-auth-transport';
import {
  readCachedSessionDirectory,
  writeCachedSessionDirectory,
} from '@/services/session-offline-cache';
import type { AggregatedProject } from '@/types';
import {
  buildCanonicalSessionDirectoryQueries,
  combineCanonicalSessionDirectoryResults,
  createCanonicalSessionDirectoryRequestState,
  loadCanonicalSessionDirectory,
  mergeCanonicalSessionDirectory,
  overlayCanonicalSessionDirectoryFocus,
  reduceCanonicalSessionDirectoryRequest,
} from './canonical-session-directory';
import type {
  CanonicalSessionDirectoryFocus,
  CanonicalSessionDirectoryQuery,
  CanonicalSessionDirectoryRequestState,
  SessionDirectoryApi,
} from './canonical-session-directory';
import { chatRuntimeProviders } from './runtime-provider-registry';

export interface CanonicalSessionDirectory {
  readonly projects: AggregatedProject[];
  readonly ready: boolean;
  /** 仅精确查询确认没有绑定后，原生历史才能用默认账号发起领养。 */
  readonly bindingLookup: 'pending' | 'bound' | 'unbound' | 'failed';
  readonly status: 'loading' | 'ready' | 'failed';
  /** true 表示列表展示的是上一份成功数据（key 变化/刷新期间保留）。 */
  readonly stale: boolean;
  /** true 表示列表展示的是离线缓存回退数据（服务端不可达）。 */
  readonly offlineCached: boolean;
  readonly refresh: () => Promise<void>;
}

export interface UseCanonicalSessionDirectoryOptions {
  /** 项目目录尚未加载完成时为 true，用于区分"加载中"与"确实无项目"。 */
  readonly catalogLoading?: boolean;
}

export function useCanonicalSessionDirectory(
  projects: readonly AggregatedProject[],
  focus: CanonicalSessionDirectoryFocus = {},
  customApi?: SessionDirectoryApi,
  options: UseCanonicalSessionDirectoryOptions = {},
): CanonicalSessionDirectory {
  const [authRevision, setAuthRevision] = useState(0);
  const target = resolveActiveTransportTarget();
  const serverKey = `${target.serverId || 'local'}:${target.isRemote ? target.scopeKey : 'same-origin'}`;
  useEffect(() => {
    // Ignore unrelated profile synchronizations. Never put credentials into
    // request keys, the offline directory or diagnostic output.
    let credential = resolveWebUiManagementKey();
    return subscribeTransportTargetChange(() => {
      const next = resolveActiveTransportTarget();
      const key = resolveWebUiManagementKey();
      if (target.serverId === next.serverId && target.scopeKey === next.scopeKey && key === credential) return;
      credential = key;
      setAuthRevision((revision) => revision + 1);
    });
  }, [serverKey]);
  const api = useMemo(() => customApi ?? createBrowserSessionDirectoryClient(target),
    [customApi, serverKey, authRevision]);
  const providers = chatRuntimeProviders.providers();
  const providerKey = providers.join(',');
  const baseKey = [
    serverKey,
    providerKey,
    ...projects.map((project) => project.path.trim()).filter(Boolean).sort(),
  ].join('\u0000');
  const focusDescriptorKey = [
    serverKey,
    providerKey,
    String(focus.provider || '').trim(),
    String(focus.projectPath || '').trim(),
    String(focus.nativeSessionId || '').trim(),
  ].join('\u0000');
  const baseQueries = useMemo(
    () => buildCanonicalSessionDirectoryQueries(projects, providers),
    [baseKey],
  );
  const focusQuery = useMemo(
    () => buildCanonicalSessionDirectoryQueries([], providers, focus)[0] || null,
    [focusDescriptorKey],
  );
  const focusQueries = useMemo(
    () => focusQuery ? [focusQuery] : [],
    [focusQuery],
  );
  const focusKey = focusQuery ? focusDescriptorKey : '';
  // 仅基础目录接入离线缓存：focus 是单会话覆盖查询，缓存价值低，不为它增加条目。
  const base = useDirectoryRequest(
    baseKey,
    baseQueries,
    api,
    Boolean(options.catalogLoading),
    serverKey,
  );
  const focused = useDirectoryRequest(
    focusKey,
    focusQueries,
    api,
    false,
    serverKey,
    false,
  );
  // key 在查询成功时才写入。切换会话首帧仍可能持有上一次的 ready，不能把它当成新身份。
  const focusLoaded = focused.status === 'ready' && focused.key === focusKey;
  const directory = useMemo(() => {
    if (focusQuery && focusLoaded) {
      return overlayCanonicalSessionDirectoryFocus(base.result, focused.result, focusQuery);
    }
    return combineCanonicalSessionDirectoryResults([base.result]);
  }, [base.result, focusLoaded, focusQuery, focused.result]);
  const status = focusQuery ? focused.status : base.status;
  const stale = focusQuery ? focused.stale : base.stale;
  const offlineCached = focusQuery ? focused.offlineCached : base.offlineCached;
  const refresh = useCallback(async (): Promise<void> => {
    await Promise.all([base.refresh(), focused.refresh()]);
  }, [base.refresh, focused.refresh]);

  return {
    projects: useMemo(
      () => mergeCanonicalSessionDirectory(projects, directory.sessions),
      [directory.sessions, projects],
    ),
    ready: status === 'ready' && (focusQuery ? focusLoaded : !baseQueries.length || base.key === baseKey),
    bindingLookup: !focusQuery ? 'unbound'
      : focusLoaded ? (focused.result.sessions.length ? 'bound' : 'unbound')
      : focused.status === 'failed' ? 'failed' : 'pending',
    status,
    stale,
    offlineCached,
    refresh,
  };
}

function useDirectoryRequest(
  key: string,
  queries: readonly CanonicalSessionDirectoryQuery[],
  api: SessionDirectoryApi,
  catalogPending: boolean,
  serverKey: string,
  cache = true,
) {
  const cacheScope = cache ? serverKey : undefined;
  const enabled = Boolean(key && queries.length > 0);
  // Loading state only controls the empty-directory placeholder. Once a
  // concrete query set exists, changes to the project catalog's loading flag
  // must not recreate `refresh` and issue the same directory requests again.
  const waitingForCatalog = !enabled && catalogPending;
  const [state, setState] = useState<CanonicalSessionDirectoryRequestState>(() => (
    createCanonicalSessionDirectoryRequestState(enabled || waitingForCatalog)
  ));
  // Never render another server's retained rows, even during the render before
  // the request effect runs. Failures may only reuse this server's own cache.
  const [scope, setScope] = useState(serverKey);
  if (scope !== serverKey) {
    setScope(serverKey);
    setState(createCanonicalSessionDirectoryRequestState(enabled || waitingForCatalog));
  }
  const activeRefresh = useRef<(() => Promise<void>) | null>(null);
  const requestSequenceRef = useRef(0);

  const refresh: () => Promise<void> = useCallback(async (): Promise<void> => {
    // A delayed caller can keep the old callback across a server switch, even
    // A → B → A. Reject it before it can supersede the current request.
    if (activeRefresh.current !== refresh) return;
    const requestId = ++requestSequenceRef.current;
    const currentRequest = () => activeRefresh.current === refresh && requestId === requestSequenceRef.current;
    if (!enabled) {
      setState((current) => reduceCanonicalSessionDirectoryRequest(
        current,
        waitingForCatalog ? { type: 'pending', key } : { type: 'empty' },
      ));
      return;
    }
    // 后台刷新：保留上一份成功数据，仅在展示其他 key 的旧数据时标 stale。
    setState((current) => reduceCanonicalSessionDirectoryRequest(current, { type: 'begin', key }));
    try {
      const result = await loadCanonicalSessionDirectory(queries, api, currentRequest);
      if (currentRequest()) {
        if (cacheScope) writeCachedSessionDirectory(cacheScope, key, result.sessions);
        setState((current) => reduceCanonicalSessionDirectoryRequest(
          current,
          { type: 'succeed', key, result },
        ));
      }
    } catch (_error) {
      if (!currentRequest()) return;
      // 失败保留旧数据，仅置 failed 状态；内存无旧数据时回退磁盘离线缓存。
      const cachedSessions = cacheScope ? readCachedSessionDirectory(cacheScope, key) : [];
      setState((current) => {
        const failed = reduceCanonicalSessionDirectoryRequest(current, { type: 'fail', key });
        if (failed.result.sessions.length > 0 || cachedSessions.length === 0) return failed;
        return reduceCanonicalSessionDirectoryRequest(
          failed,
          { type: 'restore', key, result: { sessions: cachedSessions } },
        );
      });
    }
  }, [api, cacheScope, enabled, key, queries, serverKey, waitingForCatalog]);

  useLayoutEffect(() => {
    activeRefresh.current = refresh;
    return () => {
      activeRefresh.current = null;
      requestSequenceRef.current += 1;
    };
  }, [refresh]);
  useEffect(() => { void refresh(); }, [refresh]);

  return {
    key: state.key,
    result: state.result,
    status: state.status,
    stale: state.stale,
    offlineCached: state.offlineCached,
    refresh,
  };
}
