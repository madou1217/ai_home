import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react';
import { message } from 'antd';
import { useUsageFilters } from './use-usage-filters';
import type { Dayjs } from 'dayjs';
import { providerNames } from '@/components/chat/provider-registry';
import { resolveActiveTransportTarget, subscribeTransportTargetChange } from '@/services/webui-auth-transport';
import { readRouteSnapshot, writeRouteSnapshot } from '@/services/route-data-cache';
import { useUrlTab } from '@/hooks/use-url-tab';
import api, { accountsAPI, modelUsageAPI } from '@/services/api';

interface UsageDashboardSnapshotCache {
  stats: ModelUsageStats;
  models: ModelUsageModelRow[];
  sessions: ModelUsageSessionRow[];
  modelOptions: ModelUsageModelRow[];
  trend: ModelUsageTrend;
}
import type {
  Account,
  ModelUsageBreakdownResponse,
  ModelUsageDashboardQueryJob,
  ModelUsageModelRow,
  ModelUsageQuery,
  ModelUsageScanJob,
  ModelUsageSessionRow,
  ModelUsageStats,
  ModelUsageTrend,
  Provider
} from '@/types';
import type { UsageBreakdownTarget } from './UsageBreakdownDrawer';
import {
  calculateCacheHitRate,
  formatModelShortName,
  getCacheTokens
} from './model-usage-presentation';
import {
  EMPTY_USAGE_STATS,
  EMPTY_USAGE_TREND,
  buildUsageQuery,
  buildUsageRangeByMode,
  canScanUsageProvider,
  isUsageDashboardQueryActive,
  isUsageScanJobActive,
  type UsageProviderFilter,
  type UsageRangeMode
} from './model-usage-query';
import {
  formatUsageErrorMessage,
  isRetryableUsageError,
  isUsageDashboardJobNotFoundError,
  isUsageRequestCanceled,
  waitWithAbort
} from './usage-network-error';

const START_RETRY_DELAYS_MS = [500, 1500, 3000] as const;
const POLL_RETRY_DELAYS_MS = [2000, 3000, 5000] as const;
const MAX_AUTO_RECOVERIES = 3;
const AUTO_RECOVERY_COOLDOWN_MS = 2000;

const activeScope = () => resolveActiveTransportTarget().scopeKey;

// Remount both the dashboard jobs and the page cursor when the target changes.
export function useUsageScope() {
  return useSyncExternalStore(subscribeTransportTargetChange, activeScope, activeScope);
}

export function useModelUsageDashboard() {
  const { section, selectSection, rangeMode, range, provider, model, filterError,
    changeRange, changeProvider, changeModel, openLedger, resetFilters } = useUsageFilters();
  const overview = section === 'overview';
  // agy / codebuddy 家族原生 CLI 会话主要走直连本地记录；筛到这些来源且未显式选 scope 时默认看「含本地会话」。
  const nativeFirstProviders = ['agy', 'codebuddy', 'codebuddycn', 'workbuddy', 'workbuddycn'];
  const defaultSource = nativeFirstProviders.includes(String(provider || '').toLowerCase()) ? 'combined' : 'gateway';
  const [source, selectSource] = useUrlTab(['gateway', 'combined'] as const, defaultSource, 'scope');
  const gatewayOnly = !overview || source === 'gateway';
  const scope = useRef(activeScope()).current;
  const query = useMemo(() => ({
    ...buildUsageQuery(range, provider, model), gatewayOnly
  }), [model, provider, range, gatewayOnly]);
  const initialCacheKey = useMemo(() => (
    rangeMode === 'custom'
      ? `usage:${JSON.stringify({ rangeMode, from: query.from, to: query.to, provider, model, gatewayOnly })}`
      : `usage:${JSON.stringify({ rangeMode, provider, model, gatewayOnly })}`
  ), [gatewayOnly, model, provider, query.from, query.to, rangeMode]);
  const initialSnap = useRef<UsageDashboardSnapshotCache | undefined>(
    readRouteSnapshot<UsageDashboardSnapshotCache>(scope, initialCacheKey)
  ).current;
  const initialAccounts = useRef<Array<[string, Account]> | undefined>(
    readRouteSnapshot<Array<[string, Account]>>(scope, 'usage:accounts')
  ).current;
  const [modelOptions, setModelOptions] = useState<ModelUsageModelRow[]>(() => initialSnap?.modelOptions ?? []);
  const [stats, setStats] = useState<ModelUsageStats>(() => initialSnap?.stats ?? EMPTY_USAGE_STATS);
  const [models, setModels] = useState<ModelUsageModelRow[]>(() => initialSnap?.models ?? []);
  const [sessions, setSessions] = useState<ModelUsageSessionRow[]>(() => initialSnap?.sessions ?? []);
  const [trend, setTrend] = useState<ModelUsageTrend>(() => initialSnap?.trend ?? EMPTY_USAGE_TREND);
  const [accountsByRef, setAccountsByRef] = useState<Map<string, Account>>(() => new Map(initialAccounts ?? []));
  const [loading, setLoading] = useState(() => !initialSnap && !filterError);
  const [retryingConnection, setRetryingConnection] = useState(false);
  const [hasDashboardSnapshot, setHasDashboardSnapshot] = useState(() => Boolean(initialSnap));
  const [dashboardLoadError, setDashboardLoadError] = useState('');
  const [dashboardQueryJob, setDashboardQueryJob] = useState<ModelUsageDashboardQueryJob | null>(null);
  const [scanning, setScanning] = useState(false);
  const [scanJob, setScanJob] = useState<ModelUsageScanJob | null>(null);
  const [breakdownTarget, setBreakdownTarget] = useState<UsageBreakdownTarget | null>(null);
  const [breakdown, setBreakdown] = useState<ModelUsageBreakdownResponse | null>(null);
  const [breakdownError, setBreakdownError] = useState('');
  const [breakdownLoading, setBreakdownLoading] = useState(false);
  const [refreshRevision, setRefreshRevision] = useState(0);
  const completedScanJobIdsRef = useRef<Set<string>>(new Set());
  const completedDashboardQueryIdsRef = useRef<Set<string>>(new Set());
  const dashboardQueryJobsRef = useRef<Map<string, ModelUsageDashboardQueryJob>>(new Map());
  const activeDashboardQueryIdRef = useRef('');
  const activeDashboardQueryQuietRef = useRef(true);
  const loadSequenceRef = useRef(0);
  const quietNextLoadRef = useRef(true);
  const refreshAfterScanRef = useRef<() => void>(() => {});
  const breakdownSequenceRef = useRef(0);
  const startAbortRef = useRef<AbortController | null>(null);
  const recoverableLoadErrorRef = useRef(false);
  const lastRecoverableFailureAtRef = useRef(0);
  const autoRecoveryCountRef = useRef(0);
  const lostJobRestartedRef = useRef(false);
  const loadingRef = useRef(false);
  const lastQueryKeyRef = useRef('');
  const currentCacheKeyRef = useRef(initialCacheKey);
  currentCacheKeyRef.current = initialCacheKey;
  const hasSnapshotRef = useRef(Boolean(initialSnap));
  hasSnapshotRef.current = hasDashboardSnapshot;
  const accountsLoadedRef = useRef(Boolean(initialAccounts));
  const accountsLoadingRef = useRef(false);
  const mountedRef = useRef(true);

  const latestQueryRef = useRef(query);
  latestQueryRef.current = query;
  const overviewRef = useRef(overview);
  overviewRef.current = overview;
  const filterErrorRef = useRef(filterError);
  filterErrorRef.current = filterError;

  const updateLoading = useCallback((next: boolean) => {
    loadingRef.current = next;
    setLoading(next);
  }, []);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const loadAccountsIfNeeded = useCallback(() => {
    if (accountsLoadedRef.current || accountsLoadingRef.current || activeScope() !== scope) return;
    accountsLoadingRef.current = true;
    accountsAPI.list()
      .then((response) => {
        if (!mountedRef.current || activeScope() !== scope) return;
        accountsLoadedRef.current = true;
        const entries = response.accounts.map((account) => [account.accountRef, account] as [string, Account]);
        writeRouteSnapshot(scope, 'usage:accounts', entries);
        setAccountsByRef(new Map(entries));
      })
      .catch(() => {})
      .finally(() => {
        accountsLoadingRef.current = false;
      });
  }, [scope]);

  const beginUsageTransition = useCallback((quiet = false) => {
    quietNextLoadRef.current = quiet;
    updateLoading(overview);
    setRetryingConnection(false);
    recoverableLoadErrorRef.current = false;
    setDashboardLoadError('');
    setDashboardQueryJob(null);
    breakdownSequenceRef.current += 1;
    setBreakdownTarget(null);
    setBreakdown(null);
    setBreakdownLoading(false);
  }, [overview, updateLoading]);

  const cancelDashboardQuery = useCallback((jobId: string) => {
    if (!jobId || activeScope() !== scope) return;
    void modelUsageAPI.cancelDashboardQuery(jobId).catch(() => {});
  }, [scope]);

  const applyDashboardQueryJob = useCallback((job: ModelUsageDashboardQueryJob) => {
    if (!job.id || job.id !== activeDashboardQueryIdRef.current) return;
    setDashboardQueryJob(job);
    if (job.dashboard && job.status === 'succeeded') {
      const nextStats = job.dashboard.stats || EMPTY_USAGE_STATS;
      // A partial price catalogue must not push the most-used model below
      // priced single calls. Match the default token chart on both layouts.
      const nextModels = [...(job.dashboard.models || [])].sort((a, b) => b.totalTokens - a.totalTokens);
      const nextSessions = job.dashboard.sessions || [];
      const nextOptions = job.dashboard.modelOptions || [];
      const nextTrend = job.dashboard.trend || EMPTY_USAGE_TREND;
      setStats(nextStats);
      setModels(nextModels);
      setSessions(nextSessions);
      setModelOptions(nextOptions);
      setTrend(nextTrend);
      setHasDashboardSnapshot(true);
      hasSnapshotRef.current = true;
      writeRouteSnapshot(scope, currentCacheKeyRef.current, {
        stats: nextStats,
        models: nextModels,
        sessions: nextSessions,
        modelOptions: nextOptions,
        trend: nextTrend,
      } satisfies UsageDashboardSnapshotCache);
      setDashboardLoadError('');
      setRetryingConnection(false);
      recoverableLoadErrorRef.current = false;
      autoRecoveryCountRef.current = 0;
      lostJobRestartedRef.current = false;
    }
    if (isUsageDashboardQueryActive(job)) {
      if (!hasSnapshotRef.current) updateLoading(true);
      return;
    }
    updateLoading(false);
    setRetryingConnection(false);
    if (job.status === 'succeeded' && job.dashboard) {
      setDashboardLoadError('');
      return;
    }
    if (completedDashboardQueryIdsRef.current.has(job.id)) return;
    completedDashboardQueryIdsRef.current.add(job.id);
    const errorMessage = job.error || (job.status === 'cancelled' ? '本次查询已取消' : '未收到完整统计，请重试');
    setDashboardLoadError(errorMessage);
    if (!activeDashboardQueryQuietRef.current) {
      message.error(errorMessage);
    }
  }, [updateLoading]);

  useEffect(() => {
    if (section === 'runs') return;
    loadAccountsIfNeeded();
  }, [loadAccountsIfNeeded, section]);

  const handleDashboardQueryJob = useCallback((job: ModelUsageDashboardQueryJob) => {
    if (!job.id) return;
    const pending = dashboardQueryJobsRef.current;
    if (pending.size >= 32 && !pending.has(job.id)) pending.delete(pending.keys().next().value!);
    pending.set(job.id, job);
    applyDashboardQueryJob(job);
  }, [applyDashboardQueryJob]);

  const loadUsage = useCallback(async (
    nextQuery: ModelUsageQuery,
    options: {
      quiet?: boolean;
      preserveAutoRecoveryCount?: boolean;
      preserveRestartGuard?: boolean;
    } = {}
  ) => {
    startAbortRef.current?.abort();
    const controller = new AbortController();
    startAbortRef.current = controller;

    const loadSequence = loadSequenceRef.current + 1;
    loadSequenceRef.current = loadSequence;
    const previousJobId = activeDashboardQueryIdRef.current;
    activeDashboardQueryIdRef.current = '';
    cancelDashboardQuery(previousJobId);
    activeDashboardQueryQuietRef.current = options.quiet !== false;
    recoverableLoadErrorRef.current = false;
    if (!options.preserveAutoRecoveryCount) {
      autoRecoveryCountRef.current = 0;
    }
    if (!options.preserveRestartGuard) {
      lostJobRestartedRef.current = false;
    }
    setRetryingConnection(false);
    setDashboardQueryJob(null);
    setDashboardLoadError('');
    setBreakdownTarget(null);
    setBreakdown(null);
    if (!hasSnapshotRef.current || options.quiet === false) {
      updateLoading(true);
    }

    for (let attempt = 0; attempt <= START_RETRY_DELAYS_MS.length; attempt += 1) {
      try {
        const response = await modelUsageAPI.startDashboardQuery(
          { ...nextQuery, scan: false },
          { signal: controller.signal }
        );
        if (
          controller.signal.aborted
          || loadSequence !== loadSequenceRef.current
          || activeScope() !== scope
        ) {
          cancelDashboardQuery(response.job?.id || '');
          return;
        }
        const jobId = response.job?.id || '';
        if (!jobId) throw new Error('未取得用量查询任务');
        if (nextQuery.gatewayOnly && !response.job.query?.gatewayOnly) {
          cancelDashboardQuery(jobId);
          throw new Error('当前 Server 不支持单独统计网关，请更新 Server 或切换到「含本地会话」。');
        }
        setRetryingConnection(false);
        autoRecoveryCountRef.current = 0;
        activeDashboardQueryIdRef.current = jobId;
        const latestJob = dashboardQueryJobsRef.current.get(jobId) || response.job;
        if (latestJob) {
          dashboardQueryJobsRef.current.set(jobId, latestJob);
          applyDashboardQueryJob(latestJob);
        }
        if (!accountsLoadedRef.current) {
          loadAccountsIfNeeded();
        }
        return;
      } catch (error: unknown) {
        if (
          controller.signal.aborted
          || isUsageRequestCanceled(error)
          || loadSequence !== loadSequenceRef.current
          || activeScope() !== scope
        ) {
          return;
        }
        if (isRetryableUsageError(error)) {
          if (attempt < START_RETRY_DELAYS_MS.length) {
            setRetryingConnection(true);
            const stillActive = await waitWithAbort(START_RETRY_DELAYS_MS[attempt], controller.signal);
            if (
              !stillActive
              || loadSequence !== loadSequenceRef.current
              || activeScope() !== scope
            ) {
              return;
            }
            continue;
          }
          setRetryingConnection(false);
          updateLoading(false);
          recoverableLoadErrorRef.current = true;
          lastRecoverableFailureAtRef.current = Date.now();
          const errorMessage = formatUsageErrorMessage(error, '加载模型用量失败', { autoRecovering: true });
          setDashboardLoadError(errorMessage);
          if (!options.quiet) message.error(errorMessage);
          return;
        }
        setRetryingConnection(false);
        updateLoading(false);
        recoverableLoadErrorRef.current = false;
        const errorMessage = formatUsageErrorMessage(error, '加载模型用量失败');
        setDashboardLoadError(errorMessage);
        if (!options.quiet) message.error(errorMessage);
        return;
      }
    }
  }, [applyDashboardQueryJob, cancelDashboardQuery, loadAccountsIfNeeded, scope, updateLoading]);

  const tryAutoRecover = useCallback((reason: 'watch' | 'online' | 'visible') => {
    if (!overviewRef.current || filterErrorRef.current || !recoverableLoadErrorRef.current || loadingRef.current || activeScope() !== scope) {
      return;
    }
    if (autoRecoveryCountRef.current >= MAX_AUTO_RECOVERIES) {
      return;
    }
    if (reason !== 'watch' && Date.now() - lastRecoverableFailureAtRef.current < AUTO_RECOVERY_COOLDOWN_MS) {
      return;
    }
    recoverableLoadErrorRef.current = false;
    autoRecoveryCountRef.current += 1;
    void loadUsage(latestQueryRef.current, { quiet: true, preserveAutoRecoveryCount: true });
  }, [loadUsage, scope]);

  useEffect(() => {
    if (!overview || filterError) return;
    const watcher = modelUsageAPI.watchDashboardQueries({
      onJob: handleDashboardQueryJob,
      onSnapshot: (jobs) => {
        dashboardQueryJobsRef.current = new Map(jobs.slice(-32).map(job => [job.id, job]));
        const activeJob = dashboardQueryJobsRef.current.get(activeDashboardQueryIdRef.current);
        if (activeJob) applyDashboardQueryJob(activeJob);
        tryAutoRecover('watch');
      }
    });
    return () => {
      watcher.close();
      loadSequenceRef.current += 1;
      startAbortRef.current?.abort();
      startAbortRef.current = null;
      const activeJobId = activeDashboardQueryIdRef.current;
      activeDashboardQueryIdRef.current = '';
      cancelDashboardQuery(activeJobId);
    };
  }, [applyDashboardQueryJob, cancelDashboardQuery, handleDashboardQueryJob, overview, filterError, tryAutoRecover]);

  useEffect(() => {
    if (!overview || filterError || typeof window === 'undefined') return;
    const onOnline = () => tryAutoRecover('online');
    const onVisibilityChange = () => {
      if (document.visibilityState === 'visible') {
        tryAutoRecover('visible');
      }
    };
    window.addEventListener('online', onOnline);
    document.addEventListener('visibilitychange', onVisibilityChange);
    return () => {
      window.removeEventListener('online', onOnline);
      document.removeEventListener('visibilitychange', onVisibilityChange);
    };
  }, [overview, filterError, tryAutoRecover]);

  useEffect(() => {
    breakdownSequenceRef.current += 1;
    setBreakdownTarget(null);
    setDashboardLoadError('');
    setDashboardQueryJob(null);
    if (!overview) {
      lastQueryKeyRef.current = '';
      startAbortRef.current?.abort();
      startAbortRef.current = null;
      updateLoading(false);
      setRetryingConnection(false);
      recoverableLoadErrorRef.current = false;
      return;
    }
    const nextFilterScopeKey = rangeMode === 'custom'
      ? JSON.stringify({ rangeMode, from: query.from, to: query.to, provider, model, gatewayOnly })
      : JSON.stringify({ rangeMode, provider, model, gatewayOnly });
    const queryChanged = lastQueryKeyRef.current !== '' && lastQueryKeyRef.current !== nextFilterScopeKey;
    lastQueryKeyRef.current = nextFilterScopeKey;
    // Do not label another filter's totals as the current query, even on failure.
    // Same-query refreshes keep the previous snapshot mounted to avoid collapse/CLS jitter.
    if (queryChanged || Boolean(filterError)) {
      setHasDashboardSnapshot(false);
      setStats(EMPTY_USAGE_STATS);
      setModels([]);
      setSessions([]);
      setTrend(EMPTY_USAGE_TREND);
    }
    if (filterError) {
      startAbortRef.current?.abort();
      startAbortRef.current = null;
      updateLoading(false);
      setRetryingConnection(false);
      recoverableLoadErrorRef.current = false;
      setDashboardLoadError(filterError);
      return;
    }
    const quiet = quietNextLoadRef.current;
    quietNextLoadRef.current = true;
    loadUsage(query, { quiet });
    return () => {
      startAbortRef.current?.abort();
    };
  }, [loadUsage, query, refreshRevision, overview, filterError, updateLoading, rangeMode, provider, model, gatewayOnly]);

  // The stream may disconnect between the accepted response and the terminal
  // event. Read the same job, never start a duplicate aggregation on reconnect.
  useEffect(() => {
    if (!overview || !loading || !dashboardQueryJob?.id) return;
    const id = dashboardQueryJob.id;
    const controller = new AbortController();
    let timer: number;
    let consecutiveErrors = 0;
    const check = async () => {
      if (controller.signal.aborted || id !== activeDashboardQueryIdRef.current || activeScope() !== scope) return;
      try {
        const { data } = await api.get<{ job: ModelUsageDashboardQueryJob }>(
          `/webui/management/usage/dashboard/query/${encodeURIComponent(id)}`, { signal: controller.signal }
        );
        consecutiveErrors = 0;
        setRetryingConnection(false);
        if (!controller.signal.aborted && data.job?.id === id) {
          const prev = dashboardQueryJobsRef.current.get(id);
          if (
            !isUsageDashboardQueryActive(data.job)
            || !prev
            || prev.status !== data.job.status
            || prev.completedShards !== data.job.completedShards
          ) {
            dashboardQueryJobsRef.current.set(id, data.job);
            applyDashboardQueryJob(data.job);
          }
          if (!isUsageDashboardQueryActive(data.job)) {
            return;
          }
        }
      } catch (error) {
        if (
          controller.signal.aborted
          || isUsageRequestCanceled(error)
          || id !== activeDashboardQueryIdRef.current
          || activeScope() !== scope
        ) {
          return;
        }
        if (isUsageDashboardJobNotFoundError(error)) {
          if (!lostJobRestartedRef.current) {
            lostJobRestartedRef.current = true;
            void loadUsage(latestQueryRef.current, { quiet: true, preserveRestartGuard: true });
            return;
          }
          setRetryingConnection(false);
          updateLoading(false);
          recoverableLoadErrorRef.current = false;
          setDashboardLoadError(formatUsageErrorMessage(error, '查询任务已失效，请重新加载'));
          return;
        }
        if (isRetryableUsageError(error)) {
          if (consecutiveErrors < POLL_RETRY_DELAYS_MS.length) {
            const delay = POLL_RETRY_DELAYS_MS[consecutiveErrors++];
            setRetryingConnection(true);
            timer = window.setTimeout(check, delay);
            return;
          }
          setRetryingConnection(false);
          updateLoading(false);
          recoverableLoadErrorRef.current = true;
          lastRecoverableFailureAtRef.current = Date.now();
          setDashboardLoadError(formatUsageErrorMessage(error, '查询连接中断，请刷新', { autoRecovering: true }));
          return;
        }
        setRetryingConnection(false);
        updateLoading(false);
        recoverableLoadErrorRef.current = false;
        setDashboardLoadError(formatUsageErrorMessage(error, '查询连接中断，请刷新'));
        return;
      }
      timer = window.setTimeout(check, 2500);
    };
    timer = window.setTimeout(check, 1500);
    return () => { controller.abort(); window.clearTimeout(timer); };
  }, [overview, loading, dashboardQueryJob?.id, applyDashboardQueryJob, loadUsage, scope, updateLoading]);

  const handleRangeChange = (value: null | [Dayjs | null, Dayjs | null]) => {
    if (!value || !value[0] || !value[1]) return;
    if (!filterError && !model && value[0].isSame(range[0]) && value[1].isSame(range[1])) return;
    beginUsageTransition();
    changeRange('custom', [value[0], value[1]]);
  };

  const handleRangeModeChange = (value: UsageRangeMode) => {
    if (value !== 'custom' || model) beginUsageTransition();
    changeRange(value, value === 'custom' ? range : buildUsageRangeByMode(value));
  };

  const handleProviderChange = (value: UsageProviderFilter) => {
    if (value === provider && !model && !filterError) return;
    beginUsageTransition();
    setModelOptions([]);
    changeProvider(value);
  };

  const handleModelChange = (value: string | undefined) => {
    const next = String(value || '').trim();
    if (next === model) return;
    beginUsageTransition();
    changeModel(next);
  };

  const requestUsageRefresh = (quiet: boolean) => {
    if (filterError) return;
    beginUsageTransition(quiet);
    if (rangeMode !== 'custom') changeRange(rangeMode, buildUsageRangeByMode(rangeMode), false);
    else setRefreshRevision((current) => current + 1);
  };

  const handleRefreshUsage = () => filterError ? resetFilters() : requestUsageRefresh(false);

  refreshAfterScanRef.current = () => requestUsageRefresh(true);

  const handleScanJobUpdate = useCallback((job: ModelUsageScanJob) => {
    setScanJob(job);

    if (job.status !== 'succeeded' && job.status !== 'failed') return;
    if (!job.id || completedScanJobIdsRef.current.has(job.id)) return;
    completedScanJobIdsRef.current.add(job.id);

    if (job.status === 'succeeded') {
      message.success('扫描完成');
      refreshAfterScanRef.current();
      return;
    }

    message.error(job.error || '扫描模型用量失败');
  }, []);

  useEffect(() => {
    if (gatewayOnly) return;
    const watcher = modelUsageAPI.watchScan({
      onSnapshot: (jobs) => {
        const sorted = [...jobs].sort((left, right) => {
          const leftAt = Number(left.finishedAt || left.startedAt || 0);
          const rightAt = Number(right.finishedAt || right.startedAt || 0);
          return rightAt - leftAt;
        });
        const latest = sorted.find(isUsageScanJobActive) || sorted[0] || null;
        if (!latest) return;
        setScanJob(latest);
      },
      onJob: handleScanJobUpdate
    });
    return () => {
      watcher.close();
    };
  }, [handleScanJobUpdate, gatewayOnly]);

  const handleScan = async () => {
    if (gatewayOnly || !canScanUsageProvider(provider)) return;
    setScanning(true);
    try {
      const response = await modelUsageAPI.scan(provider);
      if (response.job) {
        setScanJob(response.job);
      }
      message.info(response.alreadyRunning ? '扫描已在进行' : '扫描已开始');
    } catch (error: unknown) {
      message.error(formatUsageErrorMessage(error, '扫描模型用量失败'));
    } finally {
      setScanning(false);
    }
  };

  const openBreakdown = useCallback(async (target: UsageBreakdownTarget) => {
    if (loading) return;
    const sequence = breakdownSequenceRef.current + 1;
    breakdownSequenceRef.current = sequence;
    setBreakdownError('');
    setBreakdownTarget(target);
    setBreakdown(null);
    setBreakdownLoading(true);
    try {
      const response = await modelUsageAPI.breakdown({
        ...query,
        provider: target.row.provider,
        model: target.kind === 'model' ? target.row.model : query.model,
        sessionId: target.kind === 'session' ? target.row.sessionId : '',
        limit: 500
      });
      if (sequence === breakdownSequenceRef.current) setBreakdown(response);
    } catch (error: unknown) {
      if (sequence === breakdownSequenceRef.current) {
        setBreakdownError(formatUsageErrorMessage(error, '加载用量分量失败'));
      }
    } finally {
      if (sequence === breakdownSequenceRef.current) setBreakdownLoading(false);
    }
  }, [loading, query]);

  const closeBreakdown = () => {
    breakdownSequenceRef.current += 1;
    setBreakdownTarget(null);
    setBreakdown(null);
    setBreakdownLoading(false);
  };

  const modelSelectOptions = useMemo(() => {
    const grouped = new Map<string, Set<Provider>>();
    modelOptions.forEach((item) => {
      const modelName = String(item.model || '').trim();
      if (!modelName) return;
      if (!grouped.has(modelName)) grouped.set(modelName, new Set());
      grouped.get(modelName)?.add(item.provider);
    });
    return Array.from(grouped.entries())
      .sort((left, right) => left[0].localeCompare(right[0]))
      .map(([modelName, providers]) => {
        const suffix = provider
          ? ''
          : ` · ${Array.from(providers).map((item) => providerNames[item] || item).join('/')}`;
        return {
          label: `${formatModelShortName(modelName)}${suffix}`,
          title: modelName,
          value: modelName
        };
      });
  }, [modelOptions, provider]);

  const dashboardProgress = dashboardQueryJob && dashboardQueryJob.totalShards > 0
    ? `${dashboardQueryJob.completedShards}/${dashboardQueryJob.totalShards}`
    : '';
  const dashboardStatusText = loading
    ? retryingConnection
      ? '服务连接中断，正在重试'
      : [
        hasDashboardSnapshot ? '正在刷新模型用量' : '正在加载模型用量',
        dashboardProgress ? `已汇总 ${dashboardProgress}` : ''
      ].filter(Boolean).join(' · ')
    : dashboardLoadError
      ? hasDashboardSnapshot ? '刷新失败，请重试' : dashboardLoadError
      : '';

  return {
    section,
    selectSection,
    source,
    selectSource,
    refreshRevision,
    filterError,
    openLedger,
    rangeMode,
    range,
    provider,
    model,
    query,
    stats,
    models,
    sessions,
    trend,
    accountsByRef,
    loading,
    hasDashboardSnapshot,
    dashboardLoadError,
    dashboardStatusText,
    modelSelectOptions,
    totalCacheTokens: getCacheTokens(stats),
    overallCacheHitRate: calculateCacheHitRate(stats),
    scanning,
    canScan: !gatewayOnly && canScanUsageProvider(provider),
    scanActive: !gatewayOnly && (scanning || isUsageScanJobActive(scanJob)),
    breakdownTarget,
    breakdown,
    breakdownLoading,
    breakdownError,
    handleRangeChange,
    handleRangeModeChange,
    handleProviderChange,
    handleModelChange,
    handleRefreshUsage,
    handleScan,
    openBreakdown,
    closeBreakdown
  };
}
