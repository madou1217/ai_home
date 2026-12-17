import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react';
import { message } from 'antd';
import { useSearchParams } from 'react-router-dom';
import { parseGatewayWindow } from './gateway-request-window';
import type { Dayjs } from 'dayjs';
import { providerNames } from '@/components/chat/provider-registry';
import { resolveActiveTransportTarget, subscribeTransportTargetChange } from '@/services/webui-auth-transport';
import { useUrlTab } from '@/hooks/use-url-tab';
import api, { accountsAPI, modelUsageAPI } from '@/services/api';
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

function getErrorMessage(error: unknown, fallback: string) {
  const requestError = error as { message?: string; response?: { data?: { message?: string } } };
  return requestError?.response?.data?.message || requestError?.message || fallback;
}

const sections = ['overview', 'requests', 'runs'] as const;
const activeScope = () => resolveActiveTransportTarget().scopeKey;

// Remount both the dashboard jobs and the page cursor when the target changes.
export function useUsageScope() {
  return useSyncExternalStore(subscribeTransportTargetChange, activeScope, activeScope);
}

export function useModelUsageDashboard() {
  const [section, selectSection] = useUrlTab(sections, 'overview');
  const overview = section === 'overview';
  const [source, selectSource] = useUrlTab(['gateway', 'combined'] as const, 'gateway', 'scope');
  const gatewayOnly = !overview || source === 'gateway';
  const scope = useRef(activeScope()).current;
  const [params, setParams] = useSearchParams();
  const token = params.get('gatewayWindow');
  const pinned = useMemo(() => parseGatewayWindow(token), [token]);
  const [selectedMode, setRangeMode] = useState<UsageRangeMode>('today');
  const [selectedRange, setRange] = useState<[Dayjs, Dayjs]>(() => buildUsageRangeByMode('today'));
  const rangeMode = pinned ? 'custom' : selectedMode;
  const range = pinned?.range ?? selectedRange;
  const releaseWindow = () => {
    if (!params.has('gatewayWindow')) return;
    const next = new URLSearchParams(params);
    next.delete('gatewayWindow');
    setParams(next, { replace: true });
  };
  const [provider, setProvider] = useState<UsageProviderFilter>('');
  const [model, setModel] = useState('');
  const [modelOptions, setModelOptions] = useState<ModelUsageModelRow[]>([]);
  const [stats, setStats] = useState<ModelUsageStats>(EMPTY_USAGE_STATS);
  const [models, setModels] = useState<ModelUsageModelRow[]>([]);
  const [sessions, setSessions] = useState<ModelUsageSessionRow[]>([]);
  const [trend, setTrend] = useState<ModelUsageTrend>(EMPTY_USAGE_TREND);
  const [accountsByRef, setAccountsByRef] = useState<Map<string, Account>>(() => new Map());
  const [loading, setLoading] = useState(false);
  const [hasDashboardSnapshot, setHasDashboardSnapshot] = useState(false);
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

  const query = useMemo(() => ({
    ...buildUsageQuery(range, rangeMode, provider, model, 50), gatewayOnly
  }), [model, provider, range, rangeMode, gatewayOnly]);

  const beginUsageTransition = useCallback((quiet = false) => {
    quietNextLoadRef.current = quiet;
    setLoading(overview);
    setDashboardLoadError('');
    setDashboardQueryJob(null);
    breakdownSequenceRef.current += 1;
    setBreakdownTarget(null);
    setBreakdown(null);
    setBreakdownLoading(false);
  }, [overview]);

  const cancelDashboardQuery = useCallback((jobId: string) => {
    if (!jobId || activeScope() !== scope) return;
    void modelUsageAPI.cancelDashboardQuery(jobId).catch(() => {});
  }, [scope]);

  const applyDashboardQueryJob = useCallback((job: ModelUsageDashboardQueryJob) => {
    if (!job.id || job.id !== activeDashboardQueryIdRef.current) return;
    setDashboardQueryJob(job);
    if (job.dashboard && job.status === 'succeeded') {
      setStats(job.dashboard.stats || EMPTY_USAGE_STATS);
      setModels(job.dashboard.models || []);
      setSessions(job.dashboard.sessions || []);
      setModelOptions(job.dashboard.modelOptions || []);
      setTrend(job.dashboard.trend || EMPTY_USAGE_TREND);
      setHasDashboardSnapshot(true);
      setDashboardLoadError('');
    }
    if (isUsageDashboardQueryActive(job)) {
      setLoading(true);
      return;
    }
    setLoading(false);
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
  }, []);

  useEffect(() => {
    if (section === 'runs') return;
    let active = true;
    accountsAPI.list()
      .then((response) => {
        if (!active) return;
        setAccountsByRef(new Map(response.accounts.map((account) => [account.accountRef, account])));
      })
      .catch(() => {});
    return () => { active = false; };
  }, [section === 'runs']);

  const handleDashboardQueryJob = useCallback((job: ModelUsageDashboardQueryJob) => {
    if (!job.id) return;
    const pending = dashboardQueryJobsRef.current;
    if (pending.size >= 32 && !pending.has(job.id)) pending.delete(pending.keys().next().value!);
    pending.set(job.id, job);
    applyDashboardQueryJob(job);
  }, [applyDashboardQueryJob]);

  useEffect(() => {
    if (!overview) return;
    const watcher = modelUsageAPI.watchDashboardQueries({
      onJob: handleDashboardQueryJob,
      onSnapshot: (jobs) => {
        dashboardQueryJobsRef.current = new Map(jobs.slice(-32).map(job => [job.id, job]));
        const activeJob = dashboardQueryJobsRef.current.get(activeDashboardQueryIdRef.current);
        if (activeJob) applyDashboardQueryJob(activeJob);
      }
    });
    return () => {
      watcher.close();
      loadSequenceRef.current += 1;
      const activeJobId = activeDashboardQueryIdRef.current;
      activeDashboardQueryIdRef.current = '';
      cancelDashboardQuery(activeJobId);
    };
  }, [applyDashboardQueryJob, cancelDashboardQuery, handleDashboardQueryJob, overview]);

  const loadUsage = useCallback(async (
    nextQuery: ModelUsageQuery,
    options: { quiet?: boolean } = {}
  ) => {
    const loadSequence = loadSequenceRef.current + 1;
    loadSequenceRef.current = loadSequence;
    const previousJobId = activeDashboardQueryIdRef.current;
    activeDashboardQueryIdRef.current = '';
    cancelDashboardQuery(previousJobId);
    activeDashboardQueryQuietRef.current = options.quiet !== false;
    setDashboardQueryJob(null);
    setDashboardLoadError('');
    setBreakdownTarget(null);
    setBreakdown(null);
    setLoading(true);
    try {
      const response = await modelUsageAPI.startDashboardQuery({ ...nextQuery, scan: false });
      if (loadSequence !== loadSequenceRef.current) {
        cancelDashboardQuery(response.job?.id || '');
        return;
      }
      const jobId = response.job?.id || '';
      if (!jobId) throw new Error('未取得用量查询任务');
      if (nextQuery.gatewayOnly && !response.job.query?.gatewayOnly) {
        cancelDashboardQuery(jobId);
        throw new Error('当前 Server 不支持单独统计网关，请更新 Server 或切换到「含本地会话」。');
      }
      activeDashboardQueryIdRef.current = jobId;
      const latestJob = dashboardQueryJobsRef.current.get(jobId) || response.job;
      if (latestJob) {
        dashboardQueryJobsRef.current.set(jobId, latestJob);
        applyDashboardQueryJob(latestJob);
      }
    } catch (error: unknown) {
      if (loadSequence !== loadSequenceRef.current) return;
      const errorMessage = getErrorMessage(error, '加载模型用量失败');
      setDashboardLoadError(errorMessage);
      if (!options.quiet) message.error(errorMessage);
      setLoading(false);
    }
  }, [applyDashboardQueryJob, cancelDashboardQuery]);

  useEffect(() => {
    breakdownSequenceRef.current += 1;
    setBreakdownTarget(null);
    setDashboardLoadError('');
    setDashboardQueryJob(null);
    if (!overview) {
      setLoading(false);
      return;
    }
    // Do not label another filter's totals as the current query, even on failure.
    setHasDashboardSnapshot(false);
    setStats(EMPTY_USAGE_STATS);
    setModels([]);
    setSessions([]);
    setTrend(EMPTY_USAGE_TREND);
    const quiet = quietNextLoadRef.current;
    quietNextLoadRef.current = true;
    loadUsage(query, { quiet });
  }, [loadUsage, query, refreshRevision, overview]);

  // The stream may disconnect between the accepted response and the terminal
  // event. Read the same job, never start a duplicate aggregation on reconnect.
  useEffect(() => {
    if (!overview || !loading || !dashboardQueryJob?.id) return;
    const id = dashboardQueryJob.id;
    const controller = new AbortController();
    let timer: number;
    const check = async () => {
      if (controller.signal.aborted || id !== activeDashboardQueryIdRef.current || activeScope() !== scope) return;
      try {
        const { data } = await api.get<{ job: ModelUsageDashboardQueryJob }>(
          `/webui/management/usage/dashboard/query/${encodeURIComponent(id)}`, { signal: controller.signal }
        );
        if (!controller.signal.aborted && data.job?.id === id && !isUsageDashboardQueryActive(data.job)) {
          applyDashboardQueryJob(data.job);
          return;
        }
      } catch (error) {
        if (controller.signal.aborted || id !== activeDashboardQueryIdRef.current) return;
        setLoading(false);
        setDashboardLoadError(getErrorMessage(error, '查询连接中断，请刷新'));
        return;
      }
      timer = window.setTimeout(check, 2500);
    };
    timer = window.setTimeout(check, 1500);
    return () => { controller.abort(); window.clearTimeout(timer); };
  }, [overview, loading, dashboardQueryJob?.id, applyDashboardQueryJob, scope]);

  const handleRangeChange = (value: null | [Dayjs | null, Dayjs | null]) => {
    if (!value || !value[0] || !value[1]) return;
    beginUsageTransition();
    releaseWindow();
    setRangeMode('custom');
    setRange([value[0], value[1]]);
    setModel('');
  };

  const handleRangeModeChange = (value: UsageRangeMode) => {
    beginUsageTransition();
    releaseWindow();
    setRangeMode(value);
    setModel('');
    setRange(value === 'custom' ? range : buildUsageRangeByMode(value));
  };

  const handleProviderChange = (value: UsageProviderFilter) => {
    if (value === provider && !model) return;
    beginUsageTransition();
    setProvider(value);
    setModelOptions([]);
    setModel('');
  };

  const handleModelChange = (value: string | undefined) => {
    const next = String(value || '').trim();
    if (next === model) return;
    beginUsageTransition();
    setModel(next);
  };

  const requestUsageRefresh = useCallback((quiet: boolean) => {
    beginUsageTransition(quiet);
    if (rangeMode !== 'custom') setRange(buildUsageRangeByMode(rangeMode));
    setRefreshRevision((current) => current + 1);
  }, [beginUsageTransition, rangeMode]);

  const handleRefreshUsage = () => requestUsageRefresh(false);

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
      message.error(getErrorMessage(error, '扫描模型用量失败'));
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
        setBreakdownError(getErrorMessage(error, '加载用量分量失败'));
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
    ? [
      hasDashboardSnapshot ? '正在切换数据范围' : '正在加载模型用量',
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
