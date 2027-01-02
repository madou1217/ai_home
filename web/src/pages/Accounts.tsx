import { useSettingsScope } from '@/features/settings/use-upstream-429-settings-scope';
import { useAccountRuntimeSelection } from '@/features/accounts/use-account-runtime-selection';
import AccountScheduling from '@/features/accounts/AccountScheduling';
import AccountCardGrid from '@/components/account/AccountCardGrid';
import RoutingWeightsDrawer from '@/components/account/RoutingWeightsDrawer';
import './Accounts.css';
import React, { useState, useEffect, useMemo, useRef } from 'react';
import Button from '@/components/ui/AppButton';
import LiquidSegmented from '@/components/ui/LiquidSegmented';
import PageScaffold from '@/components/ui/PageScaffold';
import SectionCard from '@/components/ui/SectionCard';
import ListTable from '@/components/ui/ListTable';
import { useLocation } from 'react-router-dom';
import {
  Space,
  Tag,
  Badge,
  Select,
  message,
  Dropdown,
  Tooltip,
  Switch,
  Popover,
  Menu,
  Tabs,
  Typography,
  Modal
} from 'antd';
import type { MenuProps } from 'antd';
import {
  PlusOutlined,
  AppstoreOutlined,
  UnorderedListOutlined,
  DeleteOutlined,
  CheckCircleOutlined,
  CopyOutlined,
  FilterOutlined,
  MoreOutlined,
  SyncOutlined,
  ExportOutlined,
  ImportOutlined,
  MobileOutlined,
  CodeOutlined,
  DesktopOutlined,
  GlobalOutlined,
  QrcodeOutlined,
  UndoOutlined,
  ReloadOutlined,
  GiftOutlined,
  SettingOutlined,
  FileSearchOutlined,
  BarChartOutlined,
  ApiOutlined,
  RobotOutlined,
  DownOutlined,
} from '@ant-design/icons';
import { accountsAPI } from '@/services/api';
import { formatTimeCell } from '@/utils/datetime';
import type { Account, AccountActivityAction, AccountActivityJob, AccountActivityResult } from '@/types';
import { providerNames } from '@/components/chat/ProviderIcon';
import { getProviderFamily } from '@/providers/catalog';
import TokenUsageCell from '@/components/account/TokenUsageCell';
import UsageProgressEffects from '@/features/accounts/UsageProgressEffects';
import { RotatingAccountTitle } from '@/features/accounts/RotatingAccountTitle';
import { AccountCliId } from '@/features/accounts/AccountCliId';
import { formatDetectSkipSummary } from '@/features/accounts/detect-skip-summary';
import {
  useTokenDropEvents
} from '@/features/accounts/useTokenDropEvents';
import {
  canCopyAccountEmail,
  canEditAccountConfig,
  canReauthAccount,
  canRestoreAccountScheduling,
  getAccountDisplayState,
  getReauthActionLabel,
  getUsageSortValue,
  hasKnownUsage,
  isAccountEnabled,
  requiresAccountReauth
} from '@/features/accounts/account-state';
import {
  getAccountModelProbe,
  getAccountRef,
  getModelProbeStatusDetail,
  getModelProbeTagColor,
  getModelProbeTagLabel,
  getModelRefreshAccountRef
} from '@/features/accounts/account-model-catalog';
import {
  EXPORT_ACTIONS,
  formatImportJobProgress
} from '@/features/accounts/account-import-export';
import {
  ACCOUNT_STATUS_FILTER_OPTIONS,
  PROVIDER_FAMILY_GROUPS,
  aggregateFamilyActivity,
  canViewQuotaResetHistory,
  countPendingIssues,
  countUnavailable,
  createProviderStats,
  familyRepresentative,
  getAccountAppSupport,
  getCodexAppAccountActionMeta,
  getDefaultAccountActionMeta,
  parseAccountRouteTarget,
  persistActiveProviderTab,
  readStoredActiveProviderTab,
  resolveAddAccountDefaultProvider,
  tallyProviderStats
} from '@/features/accounts/account-view-model';
import type {
  AccountFilterValue,
  AccountProviderFilter,
  ProviderStats
} from '@/features/accounts/account-view-model';
import {
  useAccountsSnapshot
} from '@/features/accounts/useAccountsSnapshot';
import type { UseAccountsSnapshotHandlers } from '@/features/accounts/useAccountsSnapshot';
import {
  useModelCatalog
} from '@/features/accounts/useModelCatalog';
import { useAccountActions } from '@/features/accounts/use-account-actions';
import Reveal from '@/components/ui/Reveal';
import { resolveOrderedDirection, useSurfaceSwitch } from '@/hooks/use-surface-switch';
import { useAccountAppEntries } from '@/features/accounts/use-account-app-entries';
import { useAccountActivity } from '@/features/accounts/use-account-activity';
import AccountFlowModals from '@/features/accounts/AccountFlowModals';
import { ProviderDesktopSetup } from '@/features/accounts/ProviderDesktopSetup';
import AccountConfigFilesModal from '@/features/accounts/AccountConfigFilesModal';
import { AccountRuntimeSettingsModal } from '@/features/accounts/AccountRuntimeSettingsModal';
import { AccountActivityModal } from '@/features/accounts/AccountActivityModal';
import { canRetryActivityJobAfterInstall, getActivityInstallHint, installActivityClient } from '@/features/accounts/activity-app-install';
import type { ActivityInstallHint } from '@/features/accounts/activity-app-install';
import { AccountEgressBadge } from '@/features/egress-upstream/AccountEgressBadge';
import { AccountFingerprintBadge } from '@/features/accounts/AccountFingerprintBadge';
import { useAccountFingerprints } from '@/features/accounts/use-account-fingerprints';
import AccountEgressBulkPicker from '@/features/egress-upstream/AccountEgressBulkPicker';
import { useAccountEgressSummary } from '@/features/egress-upstream/use-account-egress-summary';
import {
  formatCodexResetMenuLabel,
  isCodexOAuthResetEligible
} from '@/features/accounts/codex-reset-credit-model';
import {
  getAccountPrimaryLabel,
  getAccountSecondaryLabel,
  getPlanTagColor,
  getPlanTagLabel,
  renderAccountDisplayBadge,
  renderAccountLoginTypeTag,
  renderAccountRegionTag,
  renderAccountVendorTag,
  renderAccountRoleTags
} from '@/features/accounts/AccountBadges';
import AccountRefreshLogo from '@/features/accounts/AccountRefreshLogo';
import AccountActivityIcon from '@/features/accounts/AccountActivityIcon';
import AccountSubscriptionLines from '@/features/accounts/AccountSubscriptionLines';
import { startAccountAppEntryPolling } from '@/features/accounts/app-entry-poller';
import { useAccountOutcomes } from '@/features/account-status/useAccountOutcomes';
import GlobalStatusPanel from '@/features/account-status/GlobalStatusPanel';
import AccountHealthIcon from '@/features/account-status/AccountHealthIcon';
import AccountsStatusSummary from '@/features/accounts/AccountsStatusSummary';

// 桌面账号页（≥ 768px）。移动端由 web/src/mobile/pages/MobileAccounts 独立渲染，
// 两端共用 features/accounts 下的数据 hook、业务动作（useAccountActions）与业务弹窗（AccountFlowModals）。

const ACCOUNTS_VIEW_MODE_STORAGE_KEY = 'accounts-view-mode:v1';

function readStoredAccountsViewMode(): 'card' | 'list' {
  if (typeof window === 'undefined') return 'card';
  try {
    const saved = window.localStorage.getItem(ACCOUNTS_VIEW_MODE_STORAGE_KEY);
    if (saved === 'card' || saved === 'list') return saved;
  } catch (_error) {}
  return 'card';
}

function persistAccountsViewMode(mode: 'card' | 'list'): void {
  if (typeof window === 'undefined') return;
  try { window.localStorage.setItem(ACCOUNTS_VIEW_MODE_STORAGE_KEY, mode); } catch (_error) {}
}

function isActivityJobTerminal(status: string): boolean {
  return status === 'succeeded' || status === 'partial' || status === 'failed';
}

export default function Accounts() {
  const { scope } = useSettingsScope();
  return <DeviceAccounts key={scope.generation} />;
}

function DeviceAccounts() {
  const [viewMode, setViewMode] = useState<'card' | 'list'>(readStoredAccountsViewMode);
  const { surfaceRef: viewBodyRef, switchSurface: switchViewSurface } = useSurfaceSwitch<HTMLDivElement>();
  const location = useLocation();
  const accountsHandlersRef = React.useRef<UseAccountsSnapshotHandlers>({});
  const accountsSnapshot = useAccountsSnapshot(accountsHandlersRef);
  const {
    accounts,
    hydratingDetails,
    removingAccountRefs,
    loading,
    loaded
  } = accountsSnapshot;
  const tokenDrops = useTokenDropEvents(accounts);
  const accountOutcomes = useAccountOutcomes();
  const {
    modelCatalog,
    refreshingModelAccountRefs,
    clearModelAccountRefreshing,
    loadModelCatalog
  } = useModelCatalog(accounts);
  const [activeProvider, setActiveProvider] = useState<AccountProviderFilter>(() => readStoredActiveProviderTab());
  const [filterStatus, setFilterStatus] = useState<AccountFilterValue>('all');
  // 按需扫描本机已登录账号（CodeBuddy / WorkBuddy 家族与 Cline）：不等待后台轮询，结果当场可见。
  const [detectingHostAccounts, setDetectingHostAccounts] = useState(false);
  const [exportMenuOpen, setExportMenuOpen] = useState(false);
  const accountRouteTarget = useMemo(() => parseAccountRouteTarget(location.search), [location.search]);

  // 桌面/CLI 入口按宿主机实测结果控制：加载完成前两个图标都隐藏，避免闪烁。
  // runningAccounts 记录桌面运行中的账号，用于给图标挂角标。
  const {
    appEntries,
    appCapabilities,
    serverRuntime,
    runningAccounts,
    applyAppEntries,
    markAppEntriesUnavailable,
    loadAppEntries
  } = useAccountAppEntries();
  useEffect(() => startAccountAppEntryPolling({
    request: () => accountsAPI.listAppEntries(),
    onResult: applyAppEntries,
    onError: markAppEntriesUnavailable
  }), [applyAppEntries, markAppEntriesUnavailable]);

  // 网关请求活动轮询：驱动账号行首图标「运行中」旋转，转速随请求速率变化。
  const { getAccountActivity } = useAccountActivity();

  const accountActions = useAccountActions({
    snapshot: accountsSnapshot,
    handlersRef: accountsHandlersRef,
    modelCatalog: { clearModelAccountRefreshing, loadModelCatalog },
    loadAppEntries,
    serverRuntime,
    onOpenAppResponse: (result) => {
      if (result.egressWarning) {
        message.warning(`账号出口未生效：${result.egressWarning}`);
      }
    }
  });
  const {
    updatingStatusAccountRefs,
    refreshingUsageAccountRefs,
    refreshingAccountRefs,
    copyAccountEmail,
    handleEdit,
    handleRestoreScheduling,
    handleReauth,
    confirmDeleteAccount,
    confirmBatchDeleteAccounts,
    handleToggleStatus,
    handleSetDefault,
    handleSetMobile,
    handleRefreshUsage,
    handleRefreshAccount,
    handleOpenApp,
    scheduleCliTerminalPicker,
    openCliWithDefaultTerminal,
    guardAccountLaunch,
    openModelManagement,
    openQuotaStats,
    openAddAccountModal,
    openImportModal,
    handleExport,
    exportingAccounts,
    hasActiveImportJob,
    importJob,
    setKimiDesktopLoginRequest,
    setResetCenterAccount
  } = accountActions;

  // 账号出口摘要：列表 / 卡片上的出口徽标与「批量设置出口」共用（见 features/egress-upstream）。
  const egressSummary = useAccountEgressSummary();
  const fingerprints = useAccountFingerprints();
  const [bulkEgressOpen, setBulkEgressOpen] = useState(false);
  // 批量选择：选中后在列表上方显示批量操作（目前提供批量删除）。
  const [selectedAccountRefs, setSelectedAccountRefs] = useState<Set<string>>(() => new Set());
  const [routingWeightsOpen, setRoutingWeightsOpen] = useState(false);
  // 账号活动（签到 / 领臭鸡蛋）：入口只在声明了该动作的供应商 tab 出现；
  // 动作清单来自服务端下发的 activityActions，前端不判断 provider。
  const [rewardsRunning, setRewardsRunning] = useState(false);
  const [rewardsOpen, setRewardsOpen] = useState(false);
  const [rewardsTitle, setRewardsTitle] = useState('');
  const [rewardsResults, setRewardsResults] = useState<AccountActivityResult[]>([]);
  const [rewardsJob, setRewardsJob] = useState<AccountActivityJob | null>(null);
  const rewardsPollTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  // 记下最近一次批量动作，安装客户端后按同一动作 + 同 provider 组合重试。
  const rewardsActionRef = useRef<AccountActivityAction | null>(null);
  const [configRef, setConfigRef] = useState('');
  const configFilesAccount = accounts.find(item => item.accountRef === configRef) || null;
  const { runtimeSettingsAccount, initialTab, setRuntimeSettingsAccount } = useAccountRuntimeSelection(
    accounts, accountRouteTarget, loaded && !loading && !hydratingDetails, location.search
  );

  const renderEgressBadge = (record: Account) => (
    <AccountEgressBadge
      entry={egressSummary.byAccount.get(getAccountRef(record))}
      onOpen={requiresAccountReauth(record) ? undefined : () => setRuntimeSettingsAccount(record)}
    />
  );

  const renderFingerprintBadge = (record: Account) => (
    <AccountFingerprintBadge
      accountRef={getAccountRef(record)}
      policy={fingerprints.byProvider.get(record.provider)}
      entry={egressSummary.byAccount.get(getAccountRef(record))}
      onOpen={requiresAccountReauth(record) ? undefined : () => setRuntimeSettingsAccount(record)}
    />
  );

  useEffect(() => {
    persistActiveProviderTab(activeProvider);
  }, [activeProvider]);

  // 页面卸载时停止轮询；后台任务本身在服务端继续跑，重新进入页面不会重复领取。
  useEffect(() => () => {
    if (rewardsPollTimer.current) clearTimeout(rewardsPollTimer.current);
  }, []);

  // 按产品族分组统计（族内所有站点账号合并计数）
  const providerStats = useMemo<ProviderStats>(() => {
    const stats = createProviderStats();
    accounts.forEach(account => tallyProviderStats(stats, account));
    return stats;
  }, [accounts]);
  const activeStats = providerStats[activeProvider] || providerStats.all;
  // 只保留有账号的 Provider 族：空族不占 tab，避免 1280 宽度下折成两行、选中线落到整块底部。
  // 添加账号仍走独立弹窗，不受这里的导航过滤影响。
  const visibleFamilyGroups = useMemo(
    () => PROVIDER_FAMILY_GROUPS.filter((group) => (providerStats[group.family]?.total || 0) > 0),
    [providerStats]
  );

  useEffect(() => {
    if (!loaded) return;
    if (activeProvider === 'all') return;
    if (visibleFamilyGroups.some((group) => group.family === activeProvider)) return;
    setActiveProvider('all');
  }, [activeProvider, loaded, visibleFamilyGroups]);

  // Provider 级桌面端入口：族 tab 下没有任何账号时，仍可安装/打开官方客户端。
  // 能力与安装状态来自 app-entries（Toolkit 应用清单），这里不判断厂商；
  // 无桌面系统（serverRuntime）一律不出现安装/打开。
  const activeFamilyProvider = activeProvider === 'all' ? '' : familyRepresentative(activeProvider);
  const providerDesktopSetup = React.useMemo(() => {
    if (!activeFamilyProvider || !appEntries) return null;
    if (serverRuntime) return null;
    if ((providerStats[activeProvider]?.total || 0) > 0) return null;
    // 多站点族（如 CodeBuddy 国际/国内）共用一个 tab，但桌面客户端不是同一个，
    // 不应替用户选站点；族内任一站点有账号时行内入口已经能处理安装/打开。
    const group = PROVIDER_FAMILY_GROUPS.find((entry) => entry.family === activeProvider);
    if (group?.multiSite) return null;
    const capability = appCapabilities[activeFamilyProvider];
    if (!capability?.desktop) return null;
    return {
      provider: activeFamilyProvider,
      label: capability.label || activeFamilyProvider,
      installed: Boolean(appEntries[activeFamilyProvider]?.desktop)
    };
  }, [activeFamilyProvider, activeProvider, appCapabilities, appEntries, providerStats, serverRuntime]);

  // 过滤账号
  const filteredAccounts = useMemo(() => {
    let filtered = accounts;

    // 按产品族过滤：族内国内站/国际站账号一起显示，各自带站点标记。
    if (activeProvider !== 'all') {
      filtered = filtered.filter(a => getProviderFamily(a.provider) === activeProvider);
    }

    // 按状态过滤
    if (filterStatus !== 'all') {
      filtered = filtered.filter((account) => getAccountDisplayState(account) === filterStatus);
    }

    return filtered;
  }, [accounts, activeProvider, filterStatus]);

  const selectedRecords = useMemo(
    () => filteredAccounts.filter((record) => selectedAccountRefs.has(getAccountRef(record))),
    [filteredAccounts, selectedAccountRefs]
  );

  // 切换 tab / 筛选或账号被移除后，把不再可见的选中项从集合里剔除。
  useEffect(() => {
    setSelectedAccountRefs((current) => {
      if (current.size === 0) return current;
      const visible = new Set(filteredAccounts.map((record) => getAccountRef(record)));
      const next = new Set<string>();
      for (const ref of current) {
        if (visible.has(ref)) next.add(ref);
      }
      return next.size === current.size ? current : next;
    });
  }, [filteredAccounts]);

  const toggleAccountSelection = React.useCallback((accountRef: string) => {
    setSelectedAccountRefs((current) => {
      const next = new Set(current);
      if (next.has(accountRef)) next.delete(accountRef);
      else next.add(accountRef);
      return next;
    });
  }, []);

  const handleBatchDelete = () => {
    if (selectedRecords.length === 0) return;
    confirmBatchDeleteAccounts(selectedRecords, {
      onSettled: () => setSelectedAccountRefs(new Set())
    });
  };

  // 当前供应商 tab 下可见账号声明的动作（按动作 id 去重，providers 记录族内哪些站点可执行）。
  // “全部” tab 不提供入口：动作只在支持它的供应商菜单下出现。
  const visibleActivityActions = useMemo(() => {
    if (activeProvider === 'all') return [];
    const actions = new Map<string, { action: AccountActivityAction; providers: Set<string> }>();
    for (const record of filteredAccounts) {
      for (const action of record.activityActions || []) {
        const entry = actions.get(action.id) || { action, providers: new Set<string>() };
        entry.providers.add(record.provider);
        actions.set(action.id, entry);
      }
    }
    return [...actions.values()].map(({ action, providers }) => ({
      action,
      providers: [...providers]
    }));
  }, [activeProvider, filteredAccounts]);

  const rewardsProgressText = rewardsJob && rewardsRunning
    ? (rewardsJob.status === 'queued'
      ? `${rewardsJob.actionLabel}：排队中，共 ${rewardsJob.progress.total} 个账号`
      : `${rewardsJob.actionLabel}：进行中 ${rewardsJob.progress.completed}/${rewardsJob.progress.total}`)
    : '';

  const renderProviderActivityActions = () => (
    <Space size={8} wrap>
      {visibleActivityActions.map(({ action, providers }) => (
        <Button
          key={action.id}
          size="small"
          icon={<GiftOutlined />}
          title={action.description || action.label}
          loading={rewardsJob?.actionId === action.id ? rewardsRunning : false}
          disabled={rewardsRunning}
          onClick={() => void runProviderRewards(action, providers)}
        >
          {action.label}
        </Button>
      ))}
      {rewardsProgressText ? (
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          {rewardsProgressText}
        </Typography.Text>
      ) : null}
    </Space>
  );

  useEffect(() => {
    if (!accountRouteTarget) return;
    // 从仪表盘错误跳入账号页时，确保目标账号不会被 provider/status 过滤掉。
    // 深链 query 是真实 Provider ID，tab 轴是产品族，这里换算到所属族。
    setActiveProvider(getProviderFamily(accountRouteTarget.provider));
    setFilterStatus('all');
  }, [accountRouteTarget]);

  const handleOpenAddAccountModal = () => {
    // 弹窗内 provider 下拉默认跟随当前选中的 tab（族 → 其国际站成员），
    // 仍可在弹窗里切到组内的另一个站点。
    openAddAccountModal(resolveAddAccountDefaultProvider(activeProvider));
  };

  // 领取结果只带 provider + accountRef；展示名由页面补（与账号行同一套文案）。
  const presentRewards = (results: AccountActivityResult[], title?: string) => {
    if (title) setRewardsTitle(title);
    setRewardsResults(results.map((result) => {
      const record = accounts.find((item) => (
        item.provider === result.provider && item.accountRef === result.accountRef
      ));
      return {
        ...result,
        displayName: record ? getAccountPrimaryLabel(record) : (result.accountRef || result.provider)
      };
    }));
    setRewardsOpen(true);
  };

  const describeInstallClient = (hint: ActivityInstallHint) => {
    const providerLabel = providerNames[hint.appId as keyof typeof providerNames] || hint.appId;
    return hint.kind === 'desktop' ? `${providerLabel} Desktop` : `${providerLabel} CLI`;
  };

  const installClientForActivity = async (hint: ActivityInstallHint) => {
    const label = describeInstallClient(hint);
    message.info(`正在安装 ${label}，进度显示在右下角任务队列`);
    await installActivityClient(hint);
    message.success(`${label} 安装完成`);
  };

  // 活动结果明确要求装客户端时，先弹确认；确认后安装 + 重跑同一动作。
  // 返回 true 表示已经接管本次结果，调用方不要再用原失败结果覆盖提示。
  const promptInstallForActivity = (
    result: AccountActivityResult,
    onRetry: () => Promise<void>,
    actionLabel?: string
  ) => {
    const hint = getActivityInstallHint(result);
    if (!hint) return false;
    const label = describeInstallClient(hint);
    const taskName = actionLabel || '该操作';
    Modal.confirm({
      title: `需要安装 ${label}`,
      content: `${taskName}需要 ${label} 解密账号凭据。确认后会自动安装，安装完成后继续执行。`,
      okText: '安装并继续',
      cancelText: '取消',
      onOk: async () => {
        try {
          await installClientForActivity(hint);
          await onRetry();
        } catch (error: any) {
          message.error(error?.response?.data?.message || error?.message || `${label} 安装失败`);
          presentRewards([result], actionLabel);
        }
      },
      onCancel: () => presentRewards([result], actionLabel)
    });
    return true;
  };

  const showRewardsSummary = (job: AccountActivityJob) => {
    const summary = job.summary;
    if (summary && summary.claimed > 0) {
      message.success(`${job.actionLabel}：${summary.claimed} 个账号成功`);
    } else if (summary && summary.failed > 0) {
      message.warning(`${job.actionLabel}：${summary.failed} 个账号失败，详情见结果`);
    } else if (summary && summary.alreadyClaimed > 0) {
      message.info(`${job.actionLabel}：今天已经领过了`);
    } else {
      message.info(`${job.actionLabel}：当前没有可领取的活动`);
    }
  };

  const finishRewardsJob = (job: AccountActivityJob) => {
    setRewardsRunning(false);
    setRewardsJob(job);
    presentRewards(job.results || [], job.actionLabel);
    showRewardsSummary(job);
  };

  const pollRewardsJob = async (jobId: string) => {
    try {
      const response = await accountsAPI.getAccountActivityJob(jobId);
      const job = response.job;
      if (!job) throw new Error('领取任务不存在');
      if (isActivityJobTerminal(job.status)) {
        finishRewardsJob(job);
        return;
      }
      setRewardsJob(job);
      rewardsPollTimer.current = setTimeout(() => { void pollRewardsJob(jobId); }, 1000);
    } catch (error: any) {
      setRewardsRunning(false);
      setRewardsJob(null);
      message.error(error?.response?.data?.error || error?.message || '领取任务查询失败');
    }
  };

  // 只跑当前供应商 tab 里声明了该动作的账号（族内站点一起跑，如 Qoder 国际站 + 国内站）。
  // 开始请求立即返回 job，真正的领取在服务端后台串行执行，页面轮询进度。
  const runProviderRewards = async (action: AccountActivityAction, providers: string[]) => {
    if (rewardsRunning || providers.length === 0) return;
    if (rewardsPollTimer.current) {
      clearTimeout(rewardsPollTimer.current);
      rewardsPollTimer.current = null;
    }
    setRewardsRunning(true);
    setRewardsJob(null);
    rewardsActionRef.current = action;
    try {
      const started = await accountsAPI.startAccountActivityJob({
        providers,
        actionId: action.id
      });
      if (!started.job) {
        throw new Error('服务端未返回领取任务，请重启 Server 后重试');
      }
      setRewardsJob(started.job);
      if (started.alreadyRunning) {
        message.info(`${action.label}：已有任务在跑，继续跟踪进度`);
      }
      void pollRewardsJob(started.job.id);
    } catch (error: any) {
      setRewardsRunning(false);
      message.error(error?.response?.data?.error || error?.message || `${action.label}失败`);
    }
  };

  // 只有整批都缺客户端时自动重试；混批安装后保留既有结果和防抖。
  const retryRewardsAfterInstall = async (hint: ActivityInstallHint) => {
    const action = rewardsActionRef.current;
    const job = rewardsJob;
    if (!action || !job) return;
    setRewardsOpen(false);
    try {
      await installClientForActivity(hint);
      if (canRetryActivityJobAfterInstall(job)) {
        await runProviderRewards(action, job.providers);
      } else {
        message.info('客户端已安装；本批包含已执行账号，保留防抖，未自动重试。');
        presentRewards(job.results, action.label);
      }
    } catch (error: any) {
      message.error(error?.response?.data?.message || error?.message || '安装失败');
    }
  };

  const runOneReward = async (
    record: Account,
    actionId: string,
    options: { installRetried?: boolean } = {}
  ) => {
    if (rewardsRunning) return;
    const action = (record.activityActions || []).find((item) => item.id === actionId);
    if (rewardsPollTimer.current) {
      clearTimeout(rewardsPollTimer.current);
      rewardsPollTimer.current = null;
    }
    setRewardsJob(null);
    setRewardsRunning(true);
    try {
      const result = await accountsAPI.runAccountActivity(record.provider, record.accountRef, actionId);
      if (!options.installRetried && promptInstallForActivity(
        result,
        () => runOneReward(record, actionId, { installRetried: true }),
        action?.label
      )) {
        return;
      }
      presentRewards([result], action?.label);
      if (result.status === 'claimed' || result.status === 'completed') {
        message.success(`${getAccountPrimaryLabel(record)}：${action?.label || '领取'}成功`);
      } else if (result.status === 'error') {
        message.warning(`${getAccountPrimaryLabel(record)}：${result.error || result.message || '领取失败'}`);
      }
    } catch (error: any) {
      message.error(error?.response?.data?.error || error?.message || '领取失败');
    } finally {
      setRewardsRunning(false);
    }
  };

  // 账号操作菜单（⋮）—— 列表列与卡片视图共用同一套 items + 点击分发，避免逻辑分叉。
  // 需要重新登录的账号只能重新登录（外加只读查看配置文件，便于排查凭据）：调度规则是第三方上游专属，
  // 登录态账号本来就没有入口。
  const buildAccountMenuItems = (record: Account): MenuProps['items'] => {
    if (requiresAccountReauth(record)) {
      return [
        { key: 'reauth', label: '重新登录', icon: <SyncOutlined /> },
        { key: 'account-config', label: '账号配置', icon: <FileSearchOutlined /> }
      ];
    }
    const menuItems: MenuProps['items'] = [];
    const defaultAction = getDefaultAccountActionMeta(record);
    menuItems.push({
      key: 'set-default',
      label: defaultAction.label,
      icon: defaultAction.active ? <CheckCircleOutlined style={{ color: 'var(--color-accent)' }} /> : <CheckCircleOutlined />,
      disabled: defaultAction.disabled
    });
    const codexAppAction = getCodexAppAccountActionMeta(record);
    if (codexAppAction) {
      menuItems.push({
        key: 'set-mobile',
        label: codexAppAction.label,
        icon: codexAppAction.active ? <MobileOutlined style={{ color: 'var(--color-accent)' }} /> : <MobileOutlined />,
        disabled: codexAppAction.disabled
      });
    }
    // 重置额度与重置历史合并成一个入口，弹窗内 Tab 切换：同一件事不占两行菜单。
    const canResetCredits = isCodexOAuthResetEligible(record);
    const canViewResetHistory = canViewQuotaResetHistory(record);
    if (canResetCredits || canViewResetHistory) {
      menuItems.push({
        key: 'reset-center',
        label: canResetCredits && canViewResetHistory
          ? '重置额度 / 历史'
          : (canResetCredits ? formatCodexResetMenuLabel(record) : '重置历史记录'),
        icon: <UndoOutlined />
      });
    }
    // 额度统计对所有账号可见：API Key / 积分型账号没有窗口期，页面展示最新快照的当前额度。
    menuItems.push({ key: 'models', label: '模型管理', icon: <ApiOutlined /> });
    menuItems.push({
      key: 'quota-stats',
      label: '额度统计',
      icon: <BarChartOutlined />
    });
    if (canReauthAccount(record)) {
      menuItems.push({ key: 'reauth', label: getReauthActionLabel(record), icon: <SyncOutlined /> });
    }
    // 同类项合并：编辑、查看配置文件与导出都是「这台账号的配置」，合成一个入口。
    // API Key 账号直接打开编辑弹窗（内含配置文件 Tab）；OAuth 账号没有可编辑凭据，
    // 打开只读的配置文件面板。
    menuItems.push({ key: 'account-config', label: '账号配置', icon: <FileSearchOutlined /> });
    // 出口、窗口激活、别名选号、上下文窗口改的都是「这个账号怎么跑」，合成一个入口，
    // 弹窗内用 Tab 切换；不再用「更多」子菜单让一个动作占一行。
    menuItems.push({ key: 'runtime-settings', label: '运行设置', icon: <SettingOutlined /> });
    if (record.provider === 'codex') {
      menuItems.push({ key: 'codex-agents', label: 'Agents 配置', icon: <RobotOutlined /> });
    }
    if (canRestoreAccountScheduling(record)) {
      menuItems.push({ key: 'restore-scheduling', label: '恢复调度', icon: <ReloadOutlined /> });
    }

    // 账号活动（签到 / 领臭鸡蛋）：动作来自服务端下发的 activityActions，
    // 前端不判断 provider（新增 provider 只加描述符）。多个活动收进子菜单。
    const activityItems: MenuProps['items'] = (record.activityActions || []).map((action) => ({
      key: `activity:${action.id}`,
      label: action.label,
      icon: <GiftOutlined />
    }));
    if (activityItems.length === 1 && activityItems[0]) {
      menuItems.push(activityItems[0]);
    } else if (activityItems.length > 1) {
      menuItems.push({ key: 'activities', label: '账号活动', icon: <GiftOutlined />, children: activityItems });
    }
    // 国内站共享账号折叠进来的另一个客户端：直接从同一张卡片打开它，
    // 不需要用户理解「同一个账号有两个 Provider 行」。
    for (const binding of record.clientBindings || []) {
      const label = providerNames[binding.provider] || binding.provider;
      const capability = appCapabilities[binding.provider];
      if (!capability) continue;
      if (capability.desktop) {
        menuItems.push({
          key: `binding-desktop:${binding.provider}`,
          label: `打开 ${label} 桌面端`,
          icon: <DesktopOutlined />
        });
      }
      if (capability.cli) {
        menuItems.push({
          key: `binding-cli:${binding.provider}`,
          label: `用 ${label} CLI 打开`,
          icon: <CodeOutlined />
        });
      }
    }
    menuItems.push({ type: 'divider' });
    menuItems.push({ key: 'delete', label: '删除账号', danger: true, icon: <DeleteOutlined /> });
    return menuItems;
  };

  const handleAccountMenuClick = (record: Account, key: string) => {
    if (requiresAccountReauth(record) && key !== 'reauth' && key !== 'account-config') return;
    if (key === 'set-default') { handleSetDefault(record); return; }
    if (key === 'set-mobile') { handleSetMobile(record); return; }
    if (key === 'reset-center') {
      setResetCenterAccount(record);
      return;
    }
    if (key === 'models') { openModelManagement(record); return; }
    if (key === 'quota-stats') {
      openQuotaStats(record);
      return;
    }
    if (key === 'reauth') { handleReauth(record); return; }
    if (key === 'account-config') {
      // 需重新登录的账号只允许只读查看，不能进编辑表单。
      if (!requiresAccountReauth(record) && canEditAccountConfig(record)) handleEdit(record);
      else setConfigRef(record.accountRef);
      return;
    }
    if (key === 'restore-scheduling') { handleRestoreScheduling(record); return; }
    if (key.startsWith('binding-desktop:') || key.startsWith('binding-cli:')) {
      const separator = key.indexOf(':');
      const kind = key.slice(0, separator) === 'binding-desktop' ? 'desktop' : 'cli';
      const binding = (record.clientBindings || []).find(
        (item) => item.provider === key.slice(separator + 1)
      );
      if (!binding) return;
      const target: Account = {
        ...record,
        provider: binding.provider,
        accountRef: binding.accountRef,
        displayId: binding.displayId || record.displayId,
        displayName: binding.displayName || record.displayName,
        clientBindings: undefined
      };
      if (guardAccountLaunch(target, kind === 'desktop' ? 'Desktop' : 'CLI')) {
        void handleOpenApp(target, kind);
      }
      return;
    }
    if (key.startsWith('activity:')) {
      void runOneReward(record, key.slice('activity:'.length));
      return;
    }
    if (key === 'runtime-settings') {
      setRuntimeSettingsAccount(record);
      return;
    }
    if (key === 'codex-agents') {
      setRuntimeSettingsAccount(record, 'codexAgents');
      return;
    }
    if (key === 'delete') {
      confirmDeleteAccount(record);
    }
  };

  const hasAgyQuotaRows = filteredAccounts.some(
    (account) => account.usageSnapshot?.kind === 'agy_code_assist_quota'
  );

  const columns = [
    {
      title: '账号',
      dataIndex: 'displayName',
      key: 'displayName',
      // 唯一弹性列承接大屏留白，其他列保持紧凑宽度。
      render: (_text: any, record: Account) => {
        const requiresReauth = requiresAccountReauth(record);
        const enabled = isAccountEnabled(record);
        const {
          desktopInstalled,
          desktopSupported,
          cliInstalled,
          cliSupported
        } = getAccountAppSupport(record, appEntries, appCapabilities, serverRuntime);
        const desktopEntryClassName = desktopInstalled
          ? undefined
          : 'account-client-entry-button--uninstalled';
        const cliEntryClassName = cliInstalled
          ? undefined
          : 'account-client-entry-button--uninstalled';
        const secondaryLabel = getAccountSecondaryLabel(record);

        return (
          <div style={{ display: 'flex', alignItems: 'flex-start', gap: 10 }}>
          <div style={{ flexShrink: 0 }}>
            <AccountRefreshLogo
              account={record}
              activity={getAccountActivity(record)}
              refreshing={Boolean(refreshingAccountRefs[getAccountRef(record)])}
              onRefresh={handleRefreshAccount}
            />
          </div>
          <div style={{ flex: 1, minWidth: 0 }}>
            <div className="account-email-row" style={{ display: 'flex', alignItems: 'center', gap: 8, height: 24 }}>
              <div style={{ fontWeight: 600, minWidth: 0, flex: '0 1 auto', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                <RotatingAccountTitle record={record} />
              </div>
              <div style={{ display: 'flex', alignItems: 'center', gap: 4, flexShrink: 0 }}>
                <AccountHealthIcon
                  accountRef={getAccountRef(record)}
                  data={accountOutcomes.data}
                  unavailable={accountOutcomes.unavailable}
                />
                {/* 默认 / App 角色只由下方标签行表达（renderAccountRoleTags），此处不再重复图标 */}
                {canCopyAccountEmail(record) ? (
                  <Tooltip title="复制账号">
                    <Button
                      className="copy-icon-btn"
                      type="text"
                      size="small"
                      icon={<CopyOutlined />}
                      onClick={() => copyAccountEmail(record)}
                    />
                  </Tooltip>
                ) : null}
              </div>
            </div>
            <AccountCliId record={record} className="account-cli-id" />
            <AccountSubscriptionLines
              record={record}
              onConfirm={handleRefreshUsage}
              confirming={Boolean(refreshingUsageAccountRefs[getAccountRef(record)])}
            />
            {secondaryLabel ? (
              <Tooltip title={secondaryLabel}>
                <div className="account-secondary-label">
                  {secondaryLabel}
                </div>
              </Tooltip>
            ) : null}
            <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap', marginTop: 4 }}>
              {renderAccountRoleTags(record)}
              <Tag
                color={getPlanTagColor(record)}
                className="account-plan-tag"
                title={getPlanTagLabel(record)}
                style={{ fontSize: 11, lineHeight: '18px', padding: '0 4px', margin: 0 }}
              >
                {getPlanTagLabel(record)}
              </Tag>
              {renderAccountRegionTag(record)}
              {renderAccountVendorTag(record)}
              {renderAccountLoginTypeTag(record)}
              {renderEgressBadge(record)}
              {renderFingerprintBadge(record)}
              {/* 操作按钮必须保持语义化图标（DesktopOutlined / CodeOutlined），禁止替换为 ProviderIcon，避免与行首厂商主图标混淆 */}
              {appEntries && desktopSupported ? (
                <Tooltip title={requiresReauth ? '需要重新登录后才能打开 Desktop' : !record.configured ? '账号未配置，完成授权后可打开 Desktop' : runningAccounts.includes(getAccountRef(record)) ? 'Desktop 运行中（点击关闭）' : desktopInstalled ? '打开 Desktop' : '未安装 Desktop，点击后确认安装'}>
                  <Badge dot={runningAccounts.includes(getAccountRef(record))} status="success">
                    <Button
                      className={desktopEntryClassName}
                      type="text"
                      size="small"
                      aria-label={desktopInstalled
                        ? `打开 ${providerNames[record.provider] || record.provider} Desktop`
                        : `安装 ${providerNames[record.provider] || record.provider} Desktop`}
                      icon={<DesktopOutlined />}
                      disabled={requiresReauth || !record.configured}
                      onClick={(event: any) => {
                        event?.stopPropagation?.();
                        handleOpenApp(record, 'desktop');
                      }}
                    />
                  </Badge>
                </Tooltip>
              ) : null}
              {record.provider === 'kimi' ? (
                <Tooltip title={requiresReauth ? '需要重新登录后才能使用桌面托管登录' : '桌面托管登录（微信扫码）'}>
                  <Button
                    type="text"
                    size="small"
                    aria-label="kimi 桌面托管登录"
                    icon={<QrcodeOutlined />}
                    disabled={requiresReauth}
                    onClick={(event: any) => {
                      event?.stopPropagation?.();
                      setKimiDesktopLoginRequest({ account: record, openAfterLogin: false });
                    }}
                  />
                </Tooltip>
              ) : null}
              {appEntries && cliSupported ? (
                <Tooltip title={requiresReauth ? '需要重新登录后才能打开 CLI' : !record.configured ? '账号未配置，完成授权后可打开 CLI' : !enabled ? '账号已关闭，请先开启开关后再打开 CLI' : cliInstalled ? '单击选择终端，双击使用系统默认终端' : '未安装原生 CLI，点击后确认安装'}>
                  <Button
                    className={cliEntryClassName}
                    type="text"
                    size="small"
                    aria-label={cliInstalled
                      ? `打开 ${providerNames[record.provider] || record.provider} CLI`
                      : `安装 ${providerNames[record.provider] || record.provider} CLI`}
                    icon={<CodeOutlined />}
                    disabled={requiresReauth || !record.configured || !enabled}
                    onClick={(event: any) => {
                      event?.stopPropagation?.();
                      if (serverRuntime) {
                        scheduleCliTerminalPicker(record);
                        return;
                      }
                      if (!cliInstalled) {
                        void handleOpenApp(record, 'cli');
                        return;
                      }
                      scheduleCliTerminalPicker(record);
                    }}
                    onDoubleClick={(event: any) => {
                      event?.stopPropagation?.();
                      if (serverRuntime) {
                        void accountActions.chooseCliTerminal(record);
                      } else if (cliInstalled) openCliWithDefaultTerminal(record);
                    }}
                  />
                </Tooltip>
              ) : null}
            </div>
          </div>
          </div>
        );
      },
    },
    {
      title: '开关',
      dataIndex: 'status',
      key: 'status',
      width: 64,
      align: 'center' as const,
      render: (_status: any, record: Account) => {
        const accountRef = getAccountRef(record);
        const enabled = isAccountEnabled(record);
        const requiresReauth = requiresAccountReauth(record);
        return (
          <span style={{ display: 'inline-flex', justifyContent: 'center', width: 52 }}>
            <Switch
              checked={enabled}
              checkedChildren="开"
              unCheckedChildren="关"
              loading={Boolean(updatingStatusAccountRefs[accountRef])}
              disabled={requiresReauth}
              onChange={(checked) => handleToggleStatus(record, checked)}
            />
          </span>
        );
      }
    },
    {
      title: '调度状态',
      dataIndex: 'schedulableStatus',
      key: 'schedulableStatus',
      width: 112,
      render: (_status: any, record: Account) => renderAccountDisplayBadge(record)
    },
    {
      title: '模型探测',
      key: 'modelProbe',
      width: 96,
      render: (_value: any, record: Account) => {
        const requiresReauth = requiresAccountReauth(record);
        const probe = getAccountModelProbe(record, modelCatalog);
        const modelRefreshing = Boolean(refreshingModelAccountRefs[getModelRefreshAccountRef(record)]);
        const tagLabel = getModelProbeTagLabel(
          probe,
          modelRefreshing,
          record.provider,
          record.status,
          record.configured
        );
        const tagDetail = getModelProbeStatusDetail(probe);
        return (
          <div style={{ display: 'flex', alignItems: 'center', gap: 6 }} className="accounts-model-probe">
            <span
              className={requiresReauth ? undefined : 'accounts-model-probe-badge-link'}
              role={requiresReauth ? undefined : 'button'}
              tabIndex={requiresReauth ? undefined : 0}
              onClick={requiresReauth ? undefined : () => openModelManagement(record)}
              onKeyDown={requiresReauth ? undefined : (event) => {
                if (event.key !== 'Enter' && event.key !== ' ') return;
                event.preventDefault();
                openModelManagement(record);
              }}
              style={{
                cursor: requiresReauth ? 'default' : 'pointer',
                display: 'inline-flex',
                alignItems: 'center',
                transition: 'opacity 0.2s'
              }}
              onMouseEnter={(e) => { e.currentTarget.style.opacity = '0.8'; }}
              onMouseLeave={(e) => { e.currentTarget.style.opacity = '1'; }}
            >
              <Tooltip title={tagDetail || undefined}>
                <Badge
                  status={getModelProbeTagColor(probe, modelRefreshing) as any}
                  text={tagLabel}
                />
              </Tooltip>
            </span>
          </div>
        );
      }
    },
    {
      title: '剩余额度',
      dataIndex: 'remainingPct',
      key: 'remainingPct',
      width: hasAgyQuotaRows ? 224 : 176,
      className: 'accounts-remaining-col',
      sorter: (a: Account, b: Account, sortOrder?: 'ascend' | 'descend' | null) => {
        const aKnown = hasKnownUsage(a);
        const bKnown = hasKnownUsage(b);
        if (aKnown !== bKnown) {
          const missingLastCompare = aKnown ? -1 : 1;
          return sortOrder === 'descend'
            ? -missingLastCompare
            : missingLastCompare;
        }
        const usageDiff = getUsageSortValue(a) - getUsageSortValue(b);
        if (usageDiff !== 0) return usageDiff;
        return String(getAccountRef(a)).localeCompare(String(getAccountRef(b)));
      },
      render: (_pct: any, record: Account) => (
        <div className="accounts-remaining-cell">
          <UsageProgressEffects record={record} activity={getAccountActivity(record)} drops={tokenDrops} />
        </div>
      )
    },
    {
      title: 'Token 用量',
      dataIndex: 'tokenUsage',
      key: 'tokenUsage',
      width: 206,
      className: 'accounts-token-usage-col',
      // 单元格宽度随折叠变化（1~4 格最多 186px），预留 206px 确保柱状图不溢出到相邻列。
      align: 'center' as const,
      render: (_value: any, record: Account) => (
        <TokenUsageCell usage={record.tokenUsage} />
      )
    },
    {
      title: '额度更新时间',
      dataIndex: 'updatedAt',
      key: 'updatedAt',
      width: 118,
      className: 'accounts-time-col',
      sorter: (a: Account, b: Account) => (a.updatedAt || 0) - (b.updatedAt || 0),
      render: (timestamp: any) => {
        const t = formatTimeCell(timestamp);
        if (!t) return '-';
        return (
          <div>
            <div>{t.absolute}</div>
            <div style={{ fontSize: '12px', color: 'var(--color-muted)' }}>{t.relative}</div>
          </div>
        );
      }
    },
    {
      title: (
        <Tooltip title="仅统计经 aih server 成功转发的请求时间，不代表账号在其他客户端或本地 CLI 的全部使用记录。">
          <span>上次成功使用</span>
        </Tooltip>
      ),
      dataIndex: 'lastUsedAt',
      key: 'lastUsedAt',
      width: 118,
      className: 'accounts-time-col',
      sorter: (a: Account, b: Account) => (a.lastUsedAt || 0) - (b.lastUsedAt || 0),
      render: (timestamp?: any) => {
        const t = formatTimeCell(timestamp);
        if (!t) return '-';
        return (
          <div>
            <div>{t.absolute}</div>
            <div style={{ fontSize: '12px', color: 'var(--color-muted)' }}>{t.relative}</div>
          </div>
        );
      }
    },
    {
      title: '操作',
      key: 'actions',
      width: 76,
      align: 'center' as const,
      fixed: 'right' as const,
      render: (_: any, record: Account) => (
        requiresAccountReauth(record) ? (
          <Button type="link" size="small" icon={<SyncOutlined />} onClick={() => handleReauth(record)}>
            重新登录
          </Button>
        ) : (
          <Dropdown
            menu={{
              items: buildAccountMenuItems(record),
              onClick: ({ key }: { key: string }) => handleAccountMenuClick(record, key)
            }}
            trigger={['click']}
          >
            <Button type="text" icon={<MoreOutlined />} />
          </Dropdown>
        )
      )
    }
  ];
  // 族 tab 聚合账号活动，复用行首图标组件，保证转轴与速率语义完全一致。
  // 族内多个站点（国内站/国际站）的流量相加，tab 上看到的是整个产品的活跃度。
  const providerActivity = aggregateFamilyActivity(accounts, getAccountActivity);

  const tabItems = [
    {
      key: 'all',
      label: (
        <span className="accounts-provider-tab-label" title={`全部 (${providerStats.all.total})`}>
          全部 ({providerStats.all.total})
        </span>
      )
    },
    ...visibleFamilyGroups.map((group) => {
      const representative = familyRepresentative(group.family);
      return {
        key: group.family,
        label: (
          <span
            className="accounts-provider-tab-label"
            title={`${group.label} (${providerStats[group.family]?.total || 0})`}
          >
            <AccountActivityIcon
              provider={representative}
              activity={providerActivity[group.family] || null}
              size={14}
            />
            <span className="accounts-provider-tab-name">{group.label}</span> ({providerStats[group.family]?.total || 0})
          </span>
        )
      };
    })
  ];
  const exportMenuItems: MenuProps['items'] = EXPORT_ACTIONS.map((action) => ({
    key: action.key,
    label: (
      <span className="accounts-export-menu-item">
        <span>{action.label}</span>
        <small>{action.description}</small>
      </span>
    )
  }));
  const exportMenuContent = (
    <Menu
      className="accounts-export-menu"
      items={exportMenuItems}
      selectable={false}
      onClick={({ key }) => {
        setExportMenuOpen(false);
        const action = EXPORT_ACTIONS.find((item) => item.key === key);
        if (action) void handleExport(action.scope);
      }}
    />
  );

  const detectHostAccounts = async () => {
    setDetectingHostAccounts(true);
    try {
      const result = await accountsAPI.detectHostAccounts();
      const registered = result.updated || 0;
      const inventory = Object.entries(result.accounts || {})
        .filter(([, count]) => count > 0)
        .map(([provider, count]) => `${provider} ${count}`)
        .join('、');
      const summary = inventory ? `本机已入库：${inventory}` : '本机暂无可识别的已登录账号';
      const skipped = formatDetectSkipSummary(result.skipped);
      const suffix = skipped ? `；${skipped}` : '';
      if (registered > 0) {
        message.success(`扫描完成：新增/更新 ${registered} 个账号（${summary}）${suffix}`);
        accountsSnapshot.requestAccountsSnapshotUpdate();
      } else {
        message.info(`扫描完成：没有新增账号（${summary}）${suffix}`);
      }
    } catch {
      message.error('扫描本机账号失败');
    } finally {
      setDetectingHostAccounts(false);
    }
  };

  const getAccountExitClassName = React.useCallback((record: Account) => (
    removingAccountRefs[getAccountRef(record)]
      ? 'accounts-row-exiting animate__animated animate__fadeOutLeft animate__faster'
      : ''
  ), [removingAccountRefs]);

  const pendingIssueCount = countPendingIssues(activeStats);
  const unavailableCount = countUnavailable(activeStats);

  return (
    <PageScaffold ghost code="ACCOUNTS" className="accounts-page"
      title="账号管理"
      subTitle="统一管理 OAuth 和密钥账号；密钥账号的网络可达性以模型探测为准。"
      extra={(
        <>
          <Popover
            key="export"
            trigger="click"
            placement="bottomRight"
            arrow={false}
            open={exportMenuOpen}
            onOpenChange={setExportMenuOpen}
            content={exportMenuContent}
            overlayClassName="accounts-export-popover"
          >
            <Button
              icon={<ExportOutlined />}
              loading={exportingAccounts}
              disabled={exportingAccounts}
            >
              导出
            </Button>
          </Popover>
          <Button
            key="detect"
            icon={<SyncOutlined />}
            loading={detectingHostAccounts}
            disabled={detectingHostAccounts}
            onClick={() => void detectHostAccounts()}
          >
            扫描本机账号
          </Button>
          <Button
            key="import"
            icon={<ImportOutlined />}
            disabled={hasActiveImportJob}
            onClick={openImportModal}
          >
            导入
          </Button>
          <Button
            key="add"
            type="primary"
            icon={<PlusOutlined />}
            onClick={handleOpenAddAccountModal}
          >
            添加账号
          </Button>
        </>
      )}
    >
      {/* 顶部统计 */}
      <AccountsStatusSummary
        hydratingDetails={hydratingDetails}
        stats={activeStats}
        pendingIssueCount={pendingIssueCount}
        unavailableCount={unavailableCount}
      />

      <Reveal open={hasActiveImportJob}>
        <div className="accounts-import-running" role="status" aria-live="polite">
          <SyncOutlined spin aria-hidden="true" />
          <strong>账号导入正在后台运行</strong>
          <span>{formatImportJobProgress(importJob)}</span>
        </div>
      </Reveal>

      <SectionCard
        title="账号列表"
        // 列表自动订阅快照；账号刷新统一由行首 Logo 触发。
        extra={
          <Space size={8} wrap>
            <AccountScheduling />
            <Button icon={<BarChartOutlined />} onClick={() => setRoutingWeightsOpen(true)}>
              路由权重
            </Button>
            <Button icon={<GlobalOutlined />} onClick={() => setBulkEgressOpen(true)}>
              批量设置出口
            </Button>
            <Select
              value={filterStatus}
              onChange={(nextStatus) => {
                const statusOrder = ACCOUNT_STATUS_FILTER_OPTIONS.map((item) => item.value);
                switchViewSurface(() => setFilterStatus(nextStatus), {
                  slot: 'status',
                  current: filterStatus,
                  next: nextStatus,
                  direction: resolveOrderedDirection(statusOrder, filterStatus, nextStatus)
                });
              }}
              style={{ width: 156 }}
              options={ACCOUNT_STATUS_FILTER_OPTIONS.map((option) => ({ label: option.label, value: option.value }))}
              suffixIcon={<FilterOutlined />}
            />
            <LiquidSegmented
              size="md"
              ariaLabel="账号视图模式"
              value={viewMode}
              onChange={(next) => {
                switchViewSurface(() => {
                  setViewMode(next);
                  persistAccountsViewMode(next);
                }, {
                  slot: 'viewMode',
                  current: viewMode,
                  next,
                  direction: next === 'list' ? 'forward' : 'backward'
                });
              }}
              options={[
                { value: 'card', icon: <AppstoreOutlined />, label: '卡片' },
                { value: 'list', icon: <UnorderedListOutlined />, label: '列表' },
              ]}
            />
          </Space>
        }
      >
        {/* 卡片与列表共用筛选、视图切换；Provider 导航独占一行。 */}
        <Tabs
          className="accounts-provider-tabs"
          activeKey={activeProvider}
          animated={{ inkBar: true, tabPane: false }}
          onChange={(key) => {
            const tabOrder = tabItems.map((tab) => tab.key);
            switchViewSurface(() => setActiveProvider(key), {
              slot: 'provider',
              current: activeProvider,
              next: key,
              direction: resolveOrderedDirection(tabOrder, activeProvider, key)
            });
          }}
          items={tabItems.map((tab) => ({ key: tab.key, label: tab.label }))}
        />
        <Reveal open={selectedRecords.length > 0}>
          <div className="accounts-selection-bar" role="status" aria-live="polite">
            <span>已选择 {selectedRecords.length} 个账号</span>
            <Space size={8}>
              <Button size="small" onClick={() => setSelectedAccountRefs(new Set())}>
                取消选择
              </Button>
              <Dropdown
                trigger={['click']}
                menu={{
                  items: [
                    { key: 'batch-delete', label: '批量删除', icon: <DeleteOutlined />, danger: true }
                  ],
                  onClick: ({ key }) => {
                    if (key === 'batch-delete') handleBatchDelete();
                  }
                }}
              >
                <Button size="small">
                  操作 <DownOutlined />
                </Button>
              </Dropdown>
            </Space>
          </div>
        </Reveal>
        {providerDesktopSetup ? (
          <ProviderDesktopSetup
            provider={providerDesktopSetup.provider}
            label={providerDesktopSetup.label}
            installed={providerDesktopSetup.installed}
            onRefresh={() => loadAppEntries({ refresh: true })}
          />
        ) : null}
        {/* 卡片视图：供应商动作放在 tab 内容区顶部；列表视图把它并到“可用 n”同一行。 */}
        <Reveal open={viewMode === 'card' && (visibleActivityActions.length > 0 || Boolean(rewardsProgressText))}>
          <div className="accounts-activity-bar">
            {renderProviderActivityActions()}
          </div>
        </Reveal>
        <div ref={viewBodyRef}>
        {viewMode === 'card' ? (
          <div className="aih-panel-enter" style={{ marginBottom: 16 }}>
            <AccountCardGrid
              accounts={filteredAccounts}
              provider={activeProvider as any}
              loading={loading}
              getActivity={getAccountActivity}
              onRefresh={handleRefreshAccount}
              isRefreshing={(record) => Boolean(refreshingAccountRefs[getAccountRef(record)])}
              renderHealth={(record) => (
                <AccountHealthIcon
                  accountRef={getAccountRef(record)}
                  data={accountOutcomes.data}
                  unavailable={accountOutcomes.unavailable}
                />
              )}
              renderUsage={(record) => (
                <UsageProgressEffects
                  record={record}
                  activity={getAccountActivity(record)}
                  drops={tokenDrops}
                />
              )}
              renderExtraTags={(account) => (
                <>
                  {renderEgressBadge(account)}
                  {renderFingerprintBadge(account)}
                  {(account.clientBindings || []).map((binding) => (
                    <Tag key={`binding-${binding.provider}`} color="default">
                      {providerNames[binding.provider] || binding.provider}
                    </Tag>
                  ))}
                </>
              )}
              getMenuItems={buildAccountMenuItems}
              onMenuClick={handleAccountMenuClick}
              onConfirmSubscription={handleRefreshUsage}
              isConfirmingSubscription={(record) => Boolean(refreshingUsageAccountRefs[getAccountRef(record)])}
              onCopy={copyAccountEmail}
              isCliSupported={(record) => Boolean(appEntries) && getAccountAppSupport(record, appEntries, appCapabilities, serverRuntime).cliSupported}
              isDesktopSupported={(record) => Boolean(appEntries) && getAccountAppSupport(record, appEntries, appCapabilities, serverRuntime).desktopSupported}
              onOpenApp={(record) => {
                if (guardAccountLaunch(record, 'Desktop')) void handleOpenApp(record, 'desktop');
              }}
              onOpenCli={(record) => {
                if (!guardAccountLaunch(record, 'CLI')) return;
                if (serverRuntime) {
                  scheduleCliTerminalPicker(record);
                  return;
                }
                if (!appEntries?.[record.provider]?.cli) {
                  void handleOpenApp(record, 'cli');
                  return;
                }
                scheduleCliTerminalPicker(record);
              }}
              selectedAccountRefs={selectedAccountRefs}
              onToggleSelect={toggleAccountSelection}
            />
          </div>
        ) : (
          <div className="aih-panel-enter">
            <ListTable
              headerTitle={
                <Space size={12}>
                  <Badge status="success" text={`可用 ${activeStats.healthy}`} />
                  {pendingIssueCount > 0 && (
                    <Badge status="warning" text={`待处理 ${pendingIssueCount}`} />
                  )}
                  {unavailableCount > 0 && (
                    <Badge status="error" text={`不可用 ${unavailableCount}`} />
                  )}
                </Space>
              }
              toolBarRender={() => (
                visibleActivityActions.length > 0 || rewardsProgressText
                  ? [renderProviderActivityActions()]
                  : []
              )}
              dataSource={filteredAccounts}
              columns={columns}
              rowKey={(record) => record.accountRef}
              rowSelection={{
                selectedRowKeys: [...selectedAccountRefs],
                onChange: (keys) => setSelectedAccountRefs(new Set(keys.map(String)))
              }}
              rowClassName={(record) => [
                accountRouteTarget?.provider === record.provider && accountRouteTarget.accountRef === getAccountRef(record) ? 'accounts-row-target' : '',
                getAccountExitClassName(record)
              ].filter(Boolean).join(' ')}
              onRow={(record) => ({
                'data-account-ref': getAccountRef(record)
              } as React.HTMLAttributes<HTMLElement>)}
              loading={loading}
              toolbar={false as any}
              tableLayout="fixed"
              scroll={{ x: hasAgyQuotaRows ? 1288 : 1240 }}
            />
          </div>
        )}
        </div>
      </SectionCard>

      <GlobalStatusPanel outcomes={accountOutcomes} />

      <RoutingWeightsDrawer
        open={routingWeightsOpen}
        onClose={() => setRoutingWeightsOpen(false)}
        accounts={accounts}
        modelCatalog={modelCatalog}
        defaultProvider={activeProvider}
      />
      <AccountFlowModals actions={accountActions} />
      <AccountEgressBulkPicker
        open={bulkEgressOpen}
        view={egressSummary.view}
        providers={[...new Set(filteredAccounts.map((account) => account.provider))]}
        onClose={(changed) => {
          setBulkEgressOpen(false);
          if (changed) void egressSummary.reload();
        }}
      />
      <AccountConfigFilesModal
        account={configFilesAccount}
        onClose={() => setConfigRef('')}
        onExport={configFilesAccount && !requiresAccountReauth(configFilesAccount) ? () => void handleExport({ accountRef: configFilesAccount.accountRef }) : undefined}
        exporting={exportingAccounts}
      />
      <AccountRuntimeSettingsModal
        account={runtimeSettingsAccount}
        initialTab={initialTab}
        models={runtimeSettingsAccount ? getAccountModelProbe(runtimeSettingsAccount, modelCatalog).models : []}
        showUpstream429Retry
        showMCPPolicy
        onClose={() => {
          setRuntimeSettingsAccount(null);
          void egressSummary.reload();
        }}
      />
      <AccountActivityModal
        open={rewardsOpen}
        title={rewardsTitle}
        results={rewardsResults}
        onInstallAndRetry={rewardsJob ? retryRewardsAfterInstall : undefined}
        canRetryAfterInstall={canRetryActivityJobAfterInstall(rewardsJob)}
        onClose={() => setRewardsOpen(false)}
      />
    </PageScaffold>
  );
};
