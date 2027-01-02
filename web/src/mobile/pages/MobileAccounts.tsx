import { useSettingsScope } from '@/features/settings/use-upstream-429-settings-scope';
import { useAccountRuntimeSelection } from '@/features/accounts/use-account-runtime-selection';
import AccountScheduling from '@/features/accounts/AccountScheduling';
import React, { useEffect, useMemo, useRef, useState } from 'react';
import { message } from 'antd';
import { useLocation } from 'react-router-dom';
import {
  CodeOutlined,
  SettingOutlined,
  DeleteOutlined,
  EditOutlined,
  ExportOutlined,
  GiftOutlined,
  ImportOutlined,
  PlusOutlined,
  ReloadOutlined,
  SyncOutlined
} from '@ant-design/icons';
import {
  EmptySignal,
  HudCard,
  HudChips,
  HudIconButton,
  HudSection,
  MobilePage,
  MobileToolbar,
  MonoList,
  SwipeRow,
  TelemetryGrid,
  TelemetryTile
} from '@/mobile/ui';
import type { HudChipItem, SwipeAction } from '@/mobile/ui';
import { useSwitchFade } from '@/hooks/use-switch-fade';
import type { MobilePageProps } from '@/mobile/mobile-routes';
import MobileBoot from '@/mobile/MobileBoot';
import { accountsAPI } from '@/services/api';
import type { Account } from '@/types';
import { getProviderFamily } from '@/providers/catalog';
import AccountActivityIcon from '@/features/accounts/AccountActivityIcon';
import { getAccountPrimaryLabel } from '@/features/accounts/AccountBadges';
import AccountFlowModals from '@/features/accounts/AccountFlowModals';
import { AccountRuntimeSettingsModal } from '@/features/accounts/AccountRuntimeSettingsModal';
import { useAccountsSnapshot } from '@/features/accounts/useAccountsSnapshot';
import type { UseAccountsSnapshotHandlers } from '@/features/accounts/useAccountsSnapshot';
import { useModelCatalog } from '@/features/accounts/useModelCatalog';
import { useTokenDropEvents } from '@/features/accounts/useTokenDropEvents';
import { useAccountActions } from '@/features/accounts/use-account-actions';
import { useAccountAppEntries } from '@/features/accounts/use-account-app-entries';
import { useAccountActivity } from '@/features/accounts/use-account-activity';
import { startAccountAppEntryPolling } from '@/features/accounts/app-entry-poller';
import { formatImportJobProgress } from '@/features/accounts/account-import-export';
import {
  canEditAccountConfig,
  canReauthAccount,
  canRestoreAccountScheduling,
  canRunAccountActivity,
  getReauthActionLabel,
  isAccountEnabled,
  requiresAccountReauth
} from '@/features/accounts/account-state';
import {
  getAccountModelProbe,
  getAccountRef,
  getModelProbeTagColor,
  getModelProbeTagLabel,
  getModelRefreshAccountRef
} from '@/features/accounts/account-model-catalog';
import {
  ACCOUNT_STATUS_FILTER_OPTIONS,
  PROVIDER_FAMILY_GROUPS,
  aggregateFamilyActivity,
  buildProviderStats,
  countPendingIssues,
  countUnavailable,
  familyRepresentative,
  filterAccountsByView,
  getAccountAppSupport,
  getStatusFilterCount,
  parseAccountRouteTarget,
  persistActiveProviderTab,
  readStoredActiveProviderTab,
  resolveAddAccountDefaultProvider
} from '@/features/accounts/account-view-model';
import type { AccountFilterValue, AccountProviderFilter } from '@/features/accounts/account-view-model';
import { useAccountOutcomes } from '@/features/account-status/useAccountOutcomes';
import MobileGlobalStatusCard from '@/features/account-status/MobileGlobalStatusCard';
import AccountRowContent from './accounts/AccountRowContent';
import AccountDetailSheet from './accounts/AccountDetailSheet';
import type { AccountModelProbeView } from './accounts/AccountDetailSheet';
import ExportAccountsSheet from './accounts/ExportAccountsSheet';
import { badgeStatusTone } from './accounts/account-tones';
import styles from './MobileAccounts.module.css';

/**
 * /accounts 移动端：Provider 族芯片（真实分族计数）+ 状态筛选 + 遥测 KPI + 账号等宽列表。
 * 数据与动作全部来自 features/accounts（与桌面 Accounts.tsx 同一套 hook / 业务弹窗）。
 */
export default function MobileAccounts(_props: MobilePageProps) {
  const { scope } = useSettingsScope();
  return <DeviceAccounts key={scope.generation} />;
}

function DeviceAccounts() {
  const location = useLocation();
  const handlersRef = React.useRef<UseAccountsSnapshotHandlers>({});
  const snapshot = useAccountsSnapshot(handlersRef);
  const { accounts, hydratingDetails, removingAccountRefs, loading, loaded, refreshing } = snapshot;
  const tokenDrops = useTokenDropEvents(accounts);
  const accountOutcomes = useAccountOutcomes();
  const {
    modelCatalog,
    refreshingModelAccountRefs,
    refreshAccountModelCatalog,
    clearModelAccountRefreshing,
    loadModelCatalog
  } = useModelCatalog(accounts);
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
  const { getAccountActivity } = useAccountActivity();
  const actions = useAccountActions({
    snapshot,
    handlersRef,
    modelCatalog: { clearModelAccountRefreshing, loadModelCatalog },
    loadAppEntries,
    serverRuntime,
    onOpenAppResponse: (result) => {
      if (result.egressWarning) {
        message.warning(`账号出口未生效：${result.egressWarning}`);
      }
    }
  });

  const [activeProvider, setActiveProvider] = useState<AccountProviderFilter>(() => readStoredActiveProviderTab());
  const [filterStatus, setFilterStatus] = useState<AccountFilterValue>('all');
  const [selectedRef, setSelectedRef] = useState<string | null>(null);
  const [exportOpen, setExportOpen] = useState(false);
  const routeTarget = useMemo(() => parseAccountRouteTarget(location.search), [location.search]);
  const { runtimeSettingsAccount, initialTab, setRuntimeSettingsAccount } = useAccountRuntimeSelection(
    accounts, routeTarget, loaded && !loading && !hydratingDetails, location.search, setSelectedRef
  );

  useEffect(() => {
    persistActiveProviderTab(activeProvider);
  }, [activeProvider]);

  // 仪表盘深链 ?provider=&accountRef=：切到所属产品族、清空状态筛选，加载后打开该账号详情。
  useEffect(() => {
    if (!routeTarget) return;
    setActiveProvider(getProviderFamily(routeTarget.provider));
    setFilterStatus('all');
  }, [routeTarget]);

  const providerStats = useMemo(() => buildProviderStats(accounts), [accounts]);
  const activeStats = providerStats[activeProvider] || providerStats.all;

  // 与桌面账号页一致：0 账号的 Provider 族不占筛选芯片；已存的空族回落到全部。
  useEffect(() => {
    if (!loaded) return;
    if (activeProvider === 'all') return;
    if ((providerStats[activeProvider]?.total || 0) > 0) return;
    setActiveProvider('all');
  }, [activeProvider, loaded, providerStats]);
  const filteredAccounts = useMemo(
    () => filterAccountsByView(accounts, activeProvider, filterStatus),
    [accounts, activeProvider, filterStatus]
  );
  const providerActivity = aggregateFamilyActivity(accounts, getAccountActivity);
  const pendingIssues = countPendingIssues(activeStats);
  const unavailable = countUnavailable(activeStats);
  // 切换 Provider / 状态筛选时整列换一批账号行：只碰 opacity 的淡入表达「换掉了」。
  const listRef = useRef<HTMLDivElement | null>(null);
  useSwitchFade(listRef, `${activeProvider}|${filterStatus}`, { scope: 'mobile-accounts' });

  const selectedAccount = selectedRef
    ? accounts.find((account) => getAccountRef(account) === selectedRef) || null
    : null;

  // 账号被删除 / 从快照移除后自动收起详情抽屉。
  useEffect(() => {
    if (selectedRef && !loading && !accounts.some((account) => getAccountRef(account) === selectedRef)) {
      setSelectedRef(null);
    }
  }, [accounts, loading, selectedRef]);

  const providerChips: HudChipItem[] = [
    { key: 'all', label: '全部', count: providerStats.all.total },
    ...PROVIDER_FAMILY_GROUPS.filter((group) => (providerStats[group.family]?.total || 0) > 0).map((group) => ({
      key: group.family,
      label: group.label,
      count: providerStats[group.family]?.total || 0,
      icon: (
        <AccountActivityIcon
          provider={familyRepresentative(group.family)}
          activity={providerActivity[group.family] || null}
          size={14}
        />
      )
    }))
  ];

  const statusChips: HudChipItem[] = ACCOUNT_STATUS_FILTER_OPTIONS.map((option) => ({
    key: option.value,
    label: option.label,
    count: getStatusFilterCount(activeStats, option.value)
  }));

  const openCli = (record: Account) => {
    if (!actions.guardAccountLaunch(record, 'CLI')) return;
    if (serverRuntime) {
      void actions.chooseCliTerminal(record);
      return;
    }
    if (!appEntries?.[record.provider]?.cli) {
      void actions.handleOpenApp(record, 'cli');
      return;
    }
    void actions.chooseCliTerminal(record);
  };

  // 左滑与详情抽屉底部共用的主操作；需重新登录的账号只暴露「重新登录」。
  // 调度规则是第三方/自建上游的 API Key 账号专属，登录态与官方地址账号没有入口。
  const runAccountReward = async (record: Account, actionId: string) => {
    try {
      const result = await accountsAPI.runAccountActivity(record.provider, record.accountRef, actionId);
      if (result.status === 'claimed' || result.status === 'completed') {
        message.success(`${getAccountPrimaryLabel(record)}：${result.message || (result.status === 'claimed' ? '领取成功' : '执行完成')}`);
      } else if (result.status === 'already_claimed') {
        message.info(`${getAccountPrimaryLabel(record)}：已经领过了`);
      } else if (result.status === 'nothing_claimable') {
        message.info(`${getAccountPrimaryLabel(record)}：${result.message || '当前没有可领活动'}`);
      } else {
        message.warning(result.error || result.message || '领取失败');
      }
    } catch (error: any) {
      message.error(error?.response?.data?.error || error?.message || '领取失败');
    }
  };

  const buildPrimaryActions = (record: Account): SwipeAction[] => {
    if (requiresAccountReauth(record)) {
      return [
        {
          key: 'reauth',
          label: '重新登录',
          icon: <SyncOutlined />,
          tone: 'primary',
          onAction: () => { void actions.handleReauth(record); }
        }
      ];
    }
    const list: SwipeAction[] = [];
    const support = getAccountAppSupport(record, appEntries, appCapabilities, serverRuntime);
    if (appEntries && support.cliSupported) {
      list.push({
        key: 'cli',
        label: '终端',
        icon: <CodeOutlined />,
        disabled: !record.configured || !isAccountEnabled(record),
        onAction: () => openCli(record)
      });
    }
    if (canEditAccountConfig(record)) {
      list.push({ key: 'edit', label: '编辑', icon: <EditOutlined />, onAction: () => actions.handleEdit(record) });
    } else if (canReauthAccount(record)) {
      list.push({
        key: 'reauth',
        label: getReauthActionLabel(record),
        icon: <SyncOutlined />,
        onAction: () => { void actions.handleReauth(record); }
      });
    }
    if (canRestoreAccountScheduling(record)) {
      list.push({
        key: 'restore-scheduling',
        label: '恢复调度',
        icon: <ReloadOutlined />,
        onAction: () => actions.handleRestoreScheduling(record)
      });
    }
    // 账号福利（签到 / 领试用套餐）：动作由服务端 activityActions 下发，前端不判断 provider。
    if (canRunAccountActivity(record)) {
      for (const action of record.activityActions || []) {
        list.push({
          key: `activity:${action.id}`,
          label: action.label,
          icon: <GiftOutlined />,
          onAction: () => { void runAccountReward(record, action.id); }
        });
      }
    }
    // 出口、窗口激活、别名选号、上下文窗口合并成一个「运行设置」入口。
    list.push({
      key: 'runtime-settings',
      label: '运行设置',
      icon: <SettingOutlined />,
      onAction: () => setRuntimeSettingsAccount(record)
    });
    list.push({
      key: 'export-account',
      label: '导出',
      icon: <ExportOutlined />,
      onAction: () => { void actions.handleExport({ accountRef: record.accountRef }); }
    });
    list.push({
      key: 'delete',
      label: '删除',
      icon: <DeleteOutlined />,
      tone: 'danger',
      onAction: () => actions.confirmDeleteAccount(record)
    });
    return list;
  };

  const getModelProbeView = (record: Account): AccountModelProbeView => {
    const probe = getAccountModelProbe(record, modelCatalog);
    const refreshingModels = Boolean(refreshingModelAccountRefs[getModelRefreshAccountRef(record)]);
    return {
      label: getModelProbeTagLabel(
        probe,
        refreshingModels,
        record.provider,
        record.status,
        record.configured
      ),
      tone: badgeStatusTone(getModelProbeTagColor(probe, refreshingModels)),
      refreshing: refreshingModels
    };
  };

  const resetFilters = () => {
    setActiveProvider('all');
    setFilterStatus('all');
  };

  const toolbar = (
    <MobileToolbar
      start={(
        <span className={styles.syncStatus} role="status" aria-live="polite">
          <span className={`mhud-status ${hydratingDetails ? 'mhud-tone--info' : 'mhud-tone--ok'}`}>
            <span className={`hud-led ${hydratingDetails ? 'hud-led--info hud-led--live' : 'hud-led--ok'}`} aria-hidden="true" />
            {hydratingDetails ? '详情补全中' : '状态就绪'}
          </span>
        </span>
      )}
    >
      <AccountScheduling mobile />
      <HudIconButton
        icon={<SyncOutlined spin={refreshing} />}
        label="刷新"
        disabled={refreshing}
        onClick={() => { void actions.handleReload(); }}
      />
      <HudIconButton
        icon={<ExportOutlined />}
        label="导出"
        loading={actions.exportingAccounts}
        onClick={() => setExportOpen(true)}
      />
      <HudIconButton
        icon={<ImportOutlined />}
        label="导入"
        disabled={actions.hasActiveImportJob}
        onClick={actions.openImportModal}
      />
      <HudIconButton
        icon={<PlusOutlined />}
        label="添加账号"
        tone="primary"
        showLabel
        onClick={() => actions.openAddAccountModal(resolveAddAccountDefaultProvider(activeProvider))}
      />
    </MobileToolbar>
  );

  const selectedSupport = selectedAccount ? getAccountAppSupport(selectedAccount, appEntries, appCapabilities, serverRuntime) : null;

  return (
    <MobilePage
      toolbar={toolbar}
      lead="管理 OAuth 与密钥账号状态，密钥账号可达性以模型探测为准。"
    >
      <TelemetryGrid>
        <TelemetryTile
          wide
          label="可用账号"
          value={activeStats.healthy}
          unit={`/ ${activeStats.total}`}
          tone={activeStats.healthy > 0 ? 'ok' : 'muted'}
          led
          track={activeStats.total > 0 ? (activeStats.healthy / activeStats.total) * 100 : null}
          sub={activeStats.total > 0
            ? `可用率 ${Math.round((activeStats.healthy / activeStats.total) * 100)}%`
            : '当前筛选下暂无账号'}
        />
        <TelemetryTile
          label="待处理"
          value={pendingIssues}
          tone={pendingIssues > 0 ? 'warn' : 'muted'}
          led={pendingIssues > 0}
          sub={`需登录 ${activeStats.reauthRequired} · 冷却/阻塞 ${activeStats.runtimeBlocked}`}
        />
        <TelemetryTile
          label="耗尽 / 停用"
          value={unavailable}
          tone={unavailable > 0 ? 'err' : 'muted'}
          led={unavailable > 0}
          sub={`耗尽 ${activeStats.exhausted} · 停用 ${activeStats.policyBlocked}`}
        />
      </TelemetryGrid>

      <MobileGlobalStatusCard outcomes={accountOutcomes} />

      {actions.hasActiveImportJob ? (
        <HudCard code="IMPORT" title="账号导入正在后台运行" tone="info" className="aih-fade-in">
          <span className={styles.importProgress} role="status" aria-live="polite">
            <SyncOutlined spin aria-hidden="true" />
            {formatImportJobProgress(actions.importJob)}
          </span>
        </HudCard>
      ) : null}

      <HudSection title="Provider" code="PROV">
        <HudChips
          ariaLabel="按 Provider 筛选账号"
          items={providerChips}
          value={activeProvider}
          onChange={(key) => setActiveProvider(key)}
        />
        <HudChips
          ariaLabel="按状态筛选账号"
          items={statusChips}
          value={filterStatus}
          onChange={(key) => setFilterStatus(key as AccountFilterValue)}
        />
      </HudSection>

      <HudSection title="账号列表" code="POOL" count={filteredAccounts.length}>
        <div ref={listRef}>
        {loading && accounts.length === 0 ? (
          <MobileBoot label="加载账号列表" />
        ) : filteredAccounts.length === 0 ? (
          accounts.length === 0 ? (
            <EmptySignal
              title="暂无账号"
              description="还没有账号。添加 OAuth 或密钥账号，或从文件导入。"
              action={(
                <HudIconButton
                  icon={<PlusOutlined />}
                  label="添加账号"
                  tone="primary"
                  showLabel
                  onClick={() => actions.openAddAccountModal(resolveAddAccountDefaultProvider(activeProvider))}
                />
              )}
            />
          ) : (
            <EmptySignal
              title="无匹配账号"
              description="当前筛选条件下没有账号，可重置筛选查看全部。"
              action={(
                <HudIconButton icon={<SyncOutlined />} label="显示全部账号" tone="primary" showLabel onClick={resetFilters} />
              )}
            />
          )
        ) : (
          <MonoList ariaLabel="账号列表" className="aih-fade-in">
            {filteredAccounts.map((record) => {
              const accountRef = getAccountRef(record);
              return (
                <SwipeRow
                  key={accountRef}
                  actions={buildPrimaryActions(record)}
                  onTap={() => setSelectedRef(accountRef)}
                  ariaLabel={`查看 ${getAccountPrimaryLabel(record)} 详情`}
                >
                  <AccountRowContent
                    record={record}
                    activity={getAccountActivity(record)}
                    removing={Boolean(removingAccountRefs[accountRef])}
                    desktopRunning={runningAccounts.includes(accountRef)}
                  />
                </SwipeRow>
              );
            })}
          </MonoList>
        )}
        </div>
      </HudSection>

      <AccountDetailSheet
        record={selectedAccount}
        onClose={() => setSelectedRef(null)}
        actions={actions}
        primaryActions={selectedAccount ? buildPrimaryActions(selectedAccount) : []}
        appSupport={selectedSupport}
        appEntriesLoaded={Boolean(appEntries)}
        desktopRunning={selectedAccount ? runningAccounts.includes(getAccountRef(selectedAccount)) : false}
        activity={selectedAccount ? getAccountActivity(selectedAccount) : null}
        drops={tokenDrops}
        modelProbe={selectedAccount ? getModelProbeView(selectedAccount) : null}
        onRefreshModels={(record) => { void refreshAccountModelCatalog(record); }}
        onOpenRuntimeSettings={(record) => setRuntimeSettingsAccount(record)}
        accountOutcomesData={accountOutcomes.data}
        accountOutcomesUnavailable={accountOutcomes.unavailable}
        accountOutcomesLoading={accountOutcomes.loading}
      />
      <ExportAccountsSheet
        open={exportOpen}
        exporting={actions.exportingAccounts}
        onClose={() => setExportOpen(false)}
        onExport={(scope) => { void actions.handleExport(scope); }}
      />
      <AccountFlowModals actions={actions} />
      <AccountRuntimeSettingsModal
        account={runtimeSettingsAccount}
        initialTab={initialTab}
        models={runtimeSettingsAccount ? getAccountModelProbe(runtimeSettingsAccount, modelCatalog).models : []}
        onClose={() => setRuntimeSettingsAccount(null)}
      />
    </MobilePage>
  );
}
