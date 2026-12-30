import { writeClipboardText } from '@/utils/clipboard';
import './ModelUsage.css';
import { useState } from 'react';
import {
  Space,
  Tabs,
  Tooltip,
  Typography,
  message
} from 'antd';
import { ProColumns } from '@ant-design/pro-components';
import {
  CopyOutlined,
  EyeOutlined,
  SyncOutlined
} from '@ant-design/icons';
import { useModelUsageDashboard, useUsageScope } from '@/features/model-usage/use-model-usage-dashboard';
import type {
  ModelUsageModelRow,
  ModelUsageSessionRow,
  Provider
} from '@/types';
import ProviderIcon, { providerIds, providerNames } from '@/components/chat/ProviderIcon';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import LiquidSegmented from '@/components/ui/LiquidSegmented';
import PageScaffold from '@/components/ui/PageScaffold';
import SectionCard from '@/components/ui/SectionCard';
import SettingStatusTag, { type SettingStatusState } from '@/components/ui/SettingStatusTag';
import ListTable from '@/components/ui/ListTable';
import HudSkeleton from '@/components/ui/HudSkeleton';
import UsageTrendChart from '@/features/model-usage/UsageTrendChart';
import UsageModelMixChart from '@/features/model-usage/UsageModelMixChart';
import GatewayCoverage from '@/features/model-usage/GatewayCoverage';
import UsageKpiRow from '@/features/model-usage/UsageKpiRow';
import UsageFilterToolbar from '@/features/model-usage/UsageFilterToolbar';
import UsageEmptyState from '@/features/model-usage/UsageEmptyState';
import RequestDetailsSection from '@/features/model-usage/RequestDetailsSection';
import AgentRunUsage from '@/features/model-usage/AgentRunUsage';
import UsageBreakdownDrawer from '@/features/model-usage/UsageBreakdownDrawer';
import {
  formatAccountScope,
  formatCacheRate,
  formatCost,
  formatModelShortName,
  formatTokens,
  getCacheTokens
} from '@/features/model-usage/model-usage-presentation';
import {
  USAGE_RANGE_OPTIONS,
  formatUsageTime as formatTime,
  type UsageProviderFilter
} from '@/features/model-usage/model-usage-query';

const { Text } = Typography;

type ProviderFilter = UsageProviderFilter;
// Segmented 无法分组，所以这里逐个 Provider 平铺，靠 providerNames 的站点后缀
// （"WorkBuddy · 国际站" / "WorkBuddy · 国内站"）区分同族站点。用量是按真实
// Provider 结算的，筛选轴不能收敛到产品族。
const PROVIDER_OPTIONS: Array<{ label: string; value: ProviderFilter }> = [
  { label: '全部', value: '' },
  ...providerIds.map((provider) => ({ label: providerNames[provider], value: provider }))
];

const RANGE_OPTIONS = USAGE_RANGE_OPTIONS;

function formatProvider(provider: Provider) {
  return (
    <Space size={6}>
      <ProviderIcon provider={provider} size={14} />
      <span>{providerNames[provider] || provider}</span>
    </Space>
  );
}

function renderAccountScope(accountCount: number, unattributedCalls: number) {
  const value = formatAccountScope(accountCount, unattributedCalls);
  if (unattributedCalls <= 0) return value;
  return (
    <Tooltip title="未归属部分缺少可审计账号证据，不按默认账号、时间或调度结果猜测。">
      <span>{value}</span>
    </Tooltip>
  );
}

function renderCacheTokens(row: {
  cacheReadInputTokens: number;
  cacheCreationInputTokens: number;
}) {
  return (
    <Tooltip title={`读取 ${formatTokens(row.cacheReadInputTokens)} · 写入 ${formatTokens(row.cacheCreationInputTokens)}`}>
      <span>{formatTokens(getCacheTokens(row))}</span>
    </Tooltip>
  );
}

function getSessionKey(row: ModelUsageSessionRow) {
  return `${row.provider}:${row.sessionId}`;
}

export default function ModelUsage() {
  return <UsageWorkspace key={useUsageScope()} />;
}

function UsageWorkspace() {
  const [usageTab, setUsageTab] = useState<'model' | 'session'>('model');
  const {
    section, selectSection, source, selectSource, refreshRevision, filterError, openLedger, rangeMode, range, provider, model, query,
    stats, models, sessions, trend, accountsByRef, loading, hasDashboardSnapshot,
    dashboardLoadError, dashboardStatusText, modelSelectOptions, totalCacheTokens,
    overallCacheHitRate, canScan, scanActive, breakdownTarget, breakdown, breakdownLoading, breakdownError,
    handleRangeChange, handleRangeModeChange, handleProviderChange, handleModelChange,
    handleRefreshUsage, handleScan, openBreakdown, closeBreakdown
  } = useModelUsageDashboard();
  const overview = section === 'overview';

  const copySessionId = async (sessionId: string) => {
    const value = String(sessionId || '').trim();
    if (!value) return;
    try {
      await writeClipboardText(value);
      message.success('会话 ID 已复制');
    } catch {
      message.error('复制失败');
    }
  };

  const modelColumns: ProColumns<ModelUsageModelRow>[] = [
    {
      title: 'Provider',
      dataIndex: 'provider',
      width: 108,
      render: (_, row) => formatProvider(row.provider)
    },
    {
      title: '模型',
      dataIndex: 'model',
      width: 180,
      ellipsis: true,
      // ProTable passes the already-rendered cell node as the first argument
      // to render. For a string field that node is an object, so coercing it
      // produces the visible "[object Object]". Read the canonical value from
      // the row instead.
      render: (_, row) => {
        const fullName = String(row.model || '').trim();
        if (!fullName) return '-';
        return <Tooltip title={fullName}>{formatModelShortName(fullName)}</Tooltip>;
      }
    },
    {
      title: '账号',
      key: 'accounts',
      width: 112,
      render: (_, row) => renderAccountScope(row.accountCount, row.unattributedCalls)
    },
    {
      title: '调用', dataIndex: 'calls', width: 68, align: 'right',
      render: (_, row) => source === 'gateway' ? (
        <Button type="link" size="small" aria-label={`核对该模型 ${row.calls} 条入账`}
          onClick={() => openLedger('usage', { kind: 'model', row })}>{row.calls}</Button>
      ) : row.calls
    },
    {
      title: '普通输入',
      dataIndex: 'inputTokens',
      width: 82,
      align: 'right',
      render: (_, row) => formatTokens(row.inputTokens)
    },
    {
      title: '普通输出',
      dataIndex: 'outputTokens',
      width: 82,
      align: 'right',
      render: (_, row) => formatTokens(row.outputTokens)
    },
    {
      title: '推理', dataIndex: 'reasoningOutputTokens', width: 72, align: 'right',
      render: (_, row) => formatTokens(row.reasoningOutputTokens)
    },
    {
      title: '缓存',
      key: 'cache',
      width: 82,
      align: 'right',
      render: (_, row) => renderCacheTokens(row)
    },
    {
      title: '缓存率',
      dataIndex: 'cacheHitRate',
      width: 74,
      align: 'right',
      render: (_, row) => formatCacheRate(row.cacheHitRate)
    },
    {
      title: 'Tokens',
      dataIndex: 'totalTokens',
      width: 96,
      align: 'right',
      render: (_, row) => <span className="usage-num-nowrap" title={row.totalTokens.toLocaleString()}>{formatTokens(row.totalTokens)}</span>
    },
    {
      title: '成本',
      dataIndex: 'costUsd',
      width: 80,
      align: 'right',
      render: (_, row) => <span className="usage-num-nowrap">{row.costUsd > 0 ? formatCost(row.costUsd) : '—'}</span>
    },
    {
      title: '',
      key: 'action',
      width: 44,
      align: 'center',
      render: (_, row) => (
        <Button
          aria-label={`查看 ${row.model || '未知模型'} 的账号分量`}
          icon={<EyeOutlined />}
          size="small"
          onClick={() => void openBreakdown({ kind: 'model', row })}
        />
      )
    }
  ];

  const sessionColumns: ProColumns<ModelUsageSessionRow>[] = [
    {
      title: 'Provider',
      dataIndex: 'provider',
      width: 124,
      render: (_, row) => formatProvider(row.provider)
    },
    {
      title: '会话',
      dataIndex: 'sessionId',
      width: 250,
      ellipsis: true,
      render: (_, row) => (
        <span className="usage-session-cell">
          <span className="usage-session-id" title={row.sessionId}>{row.sessionId}</span>
          <Tooltip title="复制会话 ID">
            <Button
              className="copy-icon-btn"
              type="text"
              size="small"
              icon={<CopyOutlined />}
              onClick={() => copySessionId(row.sessionId)}
            />
          </Tooltip>
        </span>
      )
    },
    {
      title: '项目',
      dataIndex: 'project',
      width: 150,
      ellipsis: true,
      render: (_, row) => row.project || '-'
    },
    {
      title: '账号',
      key: 'accounts',
      width: 138,
      render: (_, row) => renderAccountScope(row.accountCount, row.unattributedCalls)
    },
    {
      title: '调用', dataIndex: 'calls', width: 86, align: 'right',
      render: (_, row) => source === 'gateway' ? (
        <Button type="link" size="small" aria-label={`核对该会话 ${row.calls} 条入账`}
          onClick={() => openLedger('usage', { kind: 'session', row })}>{row.calls}</Button>
      ) : row.calls
    },
    {
      title: '普通输入',
      dataIndex: 'inputTokens',
      width: 96,
      align: 'right',
      render: (_, row) => formatTokens(row.inputTokens)
    },
    {
      title: '普通输出',
      dataIndex: 'outputTokens',
      width: 96,
      align: 'right',
      render: (_, row) => formatTokens(row.outputTokens)
    },
    {
      title: '推理', dataIndex: 'reasoningOutputTokens', width: 90, align: 'right',
      render: (_, row) => formatTokens(row.reasoningOutputTokens)
    },
    {
      title: '缓存',
      key: 'cache',
      width: 96,
      align: 'right',
      render: (_, row) => renderCacheTokens(row)
    },
    {
      title: '缓存率',
      dataIndex: 'cacheHitRate',
      width: 88,
      align: 'right',
      render: (_, row) => formatCacheRate(row.cacheHitRate)
    },
    {
      title: 'Tokens',
      dataIndex: 'totalTokens',
      width: 104,
      align: 'right',
      render: (_, row) => <span className="usage-num-nowrap" title={row.totalTokens.toLocaleString()}>{formatTokens(row.totalTokens)}</span>
    },
    {
      title: '成本',
      dataIndex: 'costUsd',
      width: 96,
      align: 'right',
      render: (_, row) => <span className="usage-num-nowrap">{row.costUsd > 0 ? formatCost(row.costUsd) : '—'}</span>
    },
    {
      title: '更新时间',
      dataIndex: 'updatedAtMs',
      width: 124,
      render: (_, row) => formatTime(row.updatedAtMs)
    },
    {
      title: '',
      key: 'action',
      width: 56,
      align: 'center',
      render: (_, row) => (
        <Button
          aria-label="查看会话账号与模型分量"
          icon={<EyeOutlined />}
          size="small"
          onClick={() => void openBreakdown({ kind: 'session', row })}
        />
      )
    }
  ];

  const hasUsageData = stats.totalCalls > 0
    || stats.totalTokens > 0
    || models.length > 0
    || sessions.length > 0;
  const isColdLoading = !hasDashboardSnapshot && !dashboardLoadError && !filterError;
  const hasActiveFilters = Boolean(provider || model.trim());
  const dashboardStatusTag: { status: SettingStatusState; label: string } | null = loading
    ? {
      status: 'saving',
      label: hasDashboardSnapshot ? '刷新中' : '加载中'
    }
    : dashboardLoadError
      ? {
        status: 'error',
        label: '加载失败'
      }
      : null;
  const dashboardBodyClassName = [
    'usage-dashboard-body',
    loading ? 'usage-dashboard-body--loading' : '',
    loading && hasDashboardSnapshot ? 'usage-dashboard-body--refreshing' : '',
    dashboardLoadError ? 'usage-dashboard-body--error' : ''
  ].filter(Boolean).join(' ');

  return (
    <PageScaffold ghost
      code="USAGE"
      title="模型用量"
      subTitle={overview ? source === 'gateway'
        ? '只统计网关入账，可在请求明细中核对。未返回用量的请求不计入。'
        : '合并网关与本地会话，按可匹配的记录去重。与网关入账口径不同。' : undefined}
      extra={overview ? [
        <LiquidSegmented key="scope" size="md" ariaLabel="统计来源" value={source} onChange={next => selectSource(next as typeof source)}
          options={[{ label: '仅网关', value: 'gateway' }, { label: '含本地会话', value: 'combined' }]} />,
        source === 'combined' && <Tooltip key="scan" title={canScan ? '扫描本地会话，不会补造网关请求' : '该来源的用量随请求记录'}>
          <span><Button icon={<SyncOutlined />} onClick={handleScan} disabled={!canScan} loading={scanActive}>扫描本地会话</Button></span>
        </Tooltip>
      ] : undefined}
    >
      <Tabs
        activeKey={section}
        animated={{ inkBar: true, tabPane: false }}
        onChange={(key) => selectSection(key as typeof section)}
        items={[
          { key: 'overview', label: '用量概览' },
          { key: 'requests', label: '请求明细' },
          { key: 'runs', label: 'Agent 运行记录' }
        ]}
      />
      <div key={section} className="aih-panel-enter">
      {section === 'runs' ? <SectionCard><AgentRunUsage /></SectionCard> : <>
      <div className={dashboardBodyClassName} aria-busy={loading}>
      <div
        className={`usage-query-progress${dashboardStatusText ? ' usage-query-progress--visible' : ''}${dashboardLoadError && !loading ? ' usage-query-progress--error' : ''}`}
        role="status"
        aria-live="polite"
        aria-atomic="true"
      >
        {dashboardStatusTag ? (
          <SettingStatusTag
            status={dashboardStatusTag.status}
            label={dashboardStatusTag.label}
            compact
            live="off"
          />
        ) : null}
        {dashboardStatusText ? (
          <Text type={dashboardLoadError && !loading ? 'danger' : 'secondary'} className="usage-query-progress-text">
            {dashboardStatusText}
          </Text>
        ) : null}
        {dashboardLoadError && !loading ? (
          <Button size="small" onClick={handleRefreshUsage}>
            重试
          </Button>
        ) : null}
      </div>

      <SectionCard bordered className="usage-filter-card">
        <UsageFilterToolbar
          exactModel={!overview}
          rangeMode={rangeMode}
          rangeOptions={RANGE_OPTIONS}
          range={range}
          provider={provider}
          providerOptions={PROVIDER_OPTIONS}
          model={model}
          modelOptions={modelSelectOptions}
          loading={loading}
          onRangeModeChange={handleRangeModeChange}
          onRangeChange={handleRangeChange}
          onProviderChange={handleProviderChange}
          onModelChange={handleModelChange}
          onRefresh={handleRefreshUsage}
        />
      </SectionCard>

      {section === 'requests' ? (
        <RequestDetailsSection key={provider} filterError={filterError} query={query} accounts={accountsByRef} revision={refreshRevision} />
      ) : isColdLoading ? (
        <HudSkeleton variant="usage" label="正在汇总模型用量" />
      ) : <>
      {hasDashboardSnapshot && <UsageKpiRow stats={stats} totalCacheTokens={totalCacheTokens} overallCacheHitRate={overallCacheHitRate} />}
      {hasDashboardSnapshot && source === 'gateway' && <GatewayCoverage stats={stats} open={openLedger} />}
      <div>
        {!hasUsageData ? (
          <SectionCard className="usage-insights-card usage-insights-card--empty">
            <UsageEmptyState
              loading={loading}
              error={dashboardLoadError}
              hasActiveFilters={hasActiveFilters}
              rangeMode={rangeMode}
              canScan={canScan}
              scanning={scanActive}
              onRetry={handleRefreshUsage}
              onExpandRange={() => handleRangeModeChange('7d')}
              onResetFilters={() => handleProviderChange('')}
              onScan={() => void handleScan()}
            />
          </SectionCard>
        ) : (
          <>
            <SectionCard className="usage-insights-card" bodyStyle={{ padding: 0 }}>
              <div className="usage-insight-grid">
                <UsageTrendChart trend={trend} />
                <UsageModelMixChart
                  models={models}
                  onSelectModel={(row) => void openBreakdown({ kind: 'model', row })}
                />
              </div>
            </SectionCard>

            <SectionCard className="usage-results-card">
              <Tabs
                activeKey={usageTab}
                animated={{ inkBar: true, tabPane: true }}
                onChange={(key) => setUsageTab(key as 'model' | 'session')}
                items={[
                  {
                    key: 'model',
                    label: `按模型 (${models.length})`,
                    children: (
                      <ListTable<ModelUsageModelRow>
                        loading={loading && models.length === 0}
                        rowKey={(row) => `${row.provider}:${row.model || 'unknown'}`}
                        tableLayout="fixed"
                        columns={modelColumns}
                        dataSource={models}
                        scroll={{ x: 1040 }}
                      />
                    )
                  },
                  {
                    key: 'session',
                    label: `按会话 (${sessions.length}${stats.totalSessions > sessions.length ? ` / ${stats.totalSessions}` : ''})`,
                    children: !sessions.length && stats.totalCalls > 0 ? (
                      <InlineNote tone="info">该范围的记录没有会话 ID，已计入模型用量。</InlineNote>
                    ) : (
                      <ListTable<ModelUsageSessionRow>
                        loading={loading && sessions.length === 0}
                        rowKey={getSessionKey}
                        columns={sessionColumns}
                        dataSource={sessions}
                        scroll={{ x: 1560 }}
                      />
                    )
                  }
                ]}
              />
            </SectionCard>
          </>
        )}
      </div>

      <UsageBreakdownDrawer
        target={breakdownTarget}
        onLedger={source === 'gateway' && breakdownTarget ? ref => openLedger('usage', breakdownTarget, ref) : undefined}
        data={breakdown}
        loading={breakdownLoading}
        error={breakdownError}
        onRetry={() => breakdownTarget && void openBreakdown(breakdownTarget)}
        accountsByRef={accountsByRef}
        onClose={closeBreakdown}
      />
      </>}
      </div>
      </>}
      </div>
    </PageScaffold>
  );
}
