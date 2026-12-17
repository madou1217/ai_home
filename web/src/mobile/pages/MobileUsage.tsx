import { writeClipboardText } from '@/utils/clipboard';
import { useRef, useState } from 'react';
import { Button, Input, Select, Spin, message } from 'antd';
import { CopyOutlined, ReloadOutlined, SyncOutlined } from '@ant-design/icons';
import dayjs from 'dayjs';
import ProviderIcon, { providerIds, providerNames } from '@/components/chat/ProviderIcon';
import AgentRunUsage from '@/features/model-usage/AgentRunUsage';
import type { UsageBreakdownTarget } from '@/features/model-usage/UsageBreakdownDrawer';
import {
  formatAccountScope,
  formatCacheRate,
  formatCost,
  formatModelShortName,
  formatTokens,
  usageCountLabel,
  usageCostLabel
} from '@/features/model-usage/model-usage-presentation';
import {
  USAGE_RANGE_OPTIONS,
  formatUsageTime,
  type UsageProviderFilter,
  type UsageRangeMode
} from '@/features/model-usage/model-usage-query';
import { useModelUsageDashboard, useUsageScope } from '@/features/model-usage/use-model-usage-dashboard';
import type { MobilePageProps } from '@/mobile/mobile-routes';
import { useSwitchFade } from '@/hooks/use-switch-fade';
import {
  EmptySignal,
  HudChips,
  HudField,
  HudIconButton,
  HudSection,
  MobilePage,
  MobileToolbar,
  MonoList,
  SwipeRow,
  TelemetryGrid,
  TelemetryTile,
  type HudChipItem,
  type HudTone
} from '@/mobile/ui';
import UsageBreakdownSheet from './usage/UsageBreakdownSheet';
import UsageRequestDetails from './usage/UsageRequestDetails';
import GatewayCoverage from '@/features/model-usage/GatewayCoverage';
import UsageTrendStrip from './usage/UsageTrendStrip';
import styles from './MobileUsage.module.css';

const LOCAL_INPUT_FORMAT = 'YYYY-MM-DDTHH:mm';

// 与桌面一致：逐个真实 Provider 平铺（用量按真实 Provider 结算，不收敛到产品族）
const PROVIDER_CHIPS: HudChipItem[] = [
  { key: '', label: '全部' },
  ...providerIds.map((provider) => ({
    key: provider,
    label: providerNames[provider],
    icon: <ProviderIcon provider={provider} size={14} />
  }))
];

const providerLabel = (provider: string) => providerNames[provider as keyof typeof providerNames] || provider;

/**
 * 移动端模型用量（/usage）。数据层 useModelUsageDashboard 与桌面 ModelUsage 同一套 API：
 * modelUsageAPI.startDashboardQuery / watchDashboardQueries / cancelDashboardQuery / scan / watchScan /
 * breakdown / requests，以及 accountsAPI.list（账号名映射）。
 */
export default function MobileUsage(_props: MobilePageProps) {
  return <UsageWorkspace key={useUsageScope()} />;
}

function UsageWorkspace() {
  const usage = useModelUsageDashboard();
  const [view, setView] = useState<'model' | 'session'>('model');
  // 「按模型 / 按会话」切换是整列换一批行：只碰 opacity 的淡入表达「换掉了」。
  const rankListRef = useRef<HTMLDivElement | null>(null);
  useSwitchFade(rankListRef, view, { scope: 'mobile-usage-rank' });
  const {
    breakdownTarget,
    rangeMode,
    range,
    provider,
    model,
    stats,
    models,
    sessions,
    trend,
    loading,
    hasDashboardSnapshot,
    dashboardLoadError,
    dashboardStatusText,
    modelSelectOptions,
    totalCacheTokens,
    overallCacheHitRate,
    scanActive,
    canScan
  } = usage;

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

  const openBreakdown = (target: UsageBreakdownTarget) => {
    void usage.openBreakdown(target);
  };

  const applyCustomBound = (index: 0 | 1, raw: string) => {
    // datetime-local 的值是 ISO 本地时间（YYYY-MM-DDTHH:mm），dayjs 原生可解析
    const next = dayjs(raw);
    if (!raw || !next.isValid()) return;
    const start = index === 0 ? next : range[0];
    const end = index === 1 ? next : range[1];
    if (end.isAfter(dayjs().endOf('day'))) {
      message.warning('结束时间不能晚于今天');
      return;
    }
    if (!start.isBefore(end)) {
      message.warning('开始时间需早于结束时间');
      return;
    }
    usage.handleRangeChange([start, end]);
  };

  const statusTone: HudTone = loading ? 'info' : dashboardLoadError ? 'err' : scanActive ? 'info' : 'ok';
  const statusLabel = loading ? '同步中' : dashboardLoadError ? '加载失败' : scanActive ? '扫描中' : '就绪';
  const statusText = dashboardStatusText
    || (scanActive ? '扫描进行中' : `${range[0].format('MM-DD HH:mm')} → ${range[1].format('MM-DD HH:mm')}`);

  const toolbar = (
    <MobileToolbar
      start={(
        <span className={styles.status} role="status" aria-live="polite">
          <span className="mhud-status">
            <span className={`hud-led hud-led--${statusTone}${loading || scanActive ? ' hud-led--live' : ''}`} />
            <span className={`mhud-tone--${statusTone}`}>{statusLabel}</span>
          </span>
          <span className={`${styles.statusText}${dashboardLoadError && !loading ? ' mhud-tone--err' : ''}`}>{statusText}</span>
        </span>
      )}
    >
      <HudIconButton icon={<ReloadOutlined />} label="刷新" onClick={usage.handleRefreshUsage} loading={loading} />
      {usage.section === 'overview' && usage.source === 'combined' && <HudIconButton icon={<SyncOutlined />} label={canScan ? '扫描' : '用量随请求自动记录，点击刷新查看'}
        tone="primary" onClick={() => void usage.handleScan()} disabled={!canScan} loading={scanActive} />}
    </MobileToolbar>
  );

  const listRows = view === 'model' ? models : sessions;

  return (
    <MobilePage
      toolbar={usage.section === 'runs' ? undefined : toolbar}
      lead={usage.section !== 'overview' ? undefined : usage.source === 'gateway'
        ? '仅统计网关入账，可在请求明细核对。' : '合并网关和本地会话，按可匹配的记录去重。'}
    >
      <HudChips ariaLabel="用量页面" value={usage.section}
        items={[{key:'overview',label:'用量概览'}, {key:'requests',label:'请求明细'}, {key:'runs',label:'Agent 运行记录'}]}
        onChange={(key) => usage.selectSection(key as typeof usage.section)} />
      {usage.section === 'runs' ? <HudSection title="Agent 运行记录" code="RUN"><AgentRunUsage /></HudSection> : <>
      <div className={styles.filters}>
        {usage.section === 'overview' && <HudChips ariaLabel="统计来源" value={usage.source}
          items={[{key:'gateway',label:'仅网关'}, {key:'combined',label:'含本地会话'}]}
          onChange={key => usage.selectSource(key as typeof usage.source)} />}
        <HudChips
          ariaLabel="时间范围"
          value={rangeMode}
          onChange={(key) => usage.handleRangeModeChange(key as UsageRangeMode)}
          items={USAGE_RANGE_OPTIONS.map((option) => ({ key: option.value, label: option.label }))}
        />
        {rangeMode === 'custom' ? (
          <div className={styles.customRange}>
            <HudField label="开始">
              <Input
                type="datetime-local"
                aria-label="开始时间"
                value={range[0].format(LOCAL_INPUT_FORMAT)}
                max={range[1].format(LOCAL_INPUT_FORMAT)}
                onChange={(event) => applyCustomBound(0, event.target.value)}
              />
            </HudField>
            <HudField label="结束">
              <Input
                type="datetime-local"
                aria-label="结束时间"
                value={range[1].format(LOCAL_INPUT_FORMAT)}
                min={range[0].format(LOCAL_INPUT_FORMAT)}
                max={dayjs().endOf('day').format(LOCAL_INPUT_FORMAT)}
                onChange={(event) => applyCustomBound(1, event.target.value)}
              />
            </HudField>
          </div>
        ) : null}
        <HudChips
          ariaLabel="来源 Provider"
          value={provider}
          onChange={(key) => usage.handleProviderChange(key as UsageProviderFilter)}
          items={PROVIDER_CHIPS}
        />
        <HudField label="模型">
          {usage.section === 'requests' ? <Input.Search key={model} aria-label="精确筛选模型"
            placeholder="输入完整模型名" allowClear defaultValue={model} maxLength={256} onSearch={usage.handleModelChange} /> : <Select
            allowClear
            showSearch
            optionFilterProp="label"
            placeholder="全部模型"
            value={model || undefined}
            onChange={usage.handleModelChange}
            options={modelSelectOptions}
            style={{ width: '100%' }}
          />}
        </HudField>
      </div>

      {usage.section === 'requests' ? (
        <UsageRequestDetails key={provider} filterError={usage.filterError} query={usage.query} accounts={usage.accountsByRef} revision={usage.refreshRevision} />
      ) : <div className={`${styles.body}${loading && hasDashboardSnapshot ? ` ${styles.bodyRefreshing}` : ''}`} aria-busy={loading}>
        {dashboardLoadError && !loading && !hasDashboardSnapshot ? (
          <EmptySignal
            title="加载失败"
            description={`加载模型用量失败：${dashboardLoadError}`}
            action={<Button icon={<ReloadOutlined />} onClick={usage.handleRefreshUsage}>重试</Button>}
          />
        ) : null}

        {hasDashboardSnapshot && <TelemetryGrid>
          <TelemetryTile
            wide
            label="总 Tokens"
            led={loading ? 'live' : true}
            tone="info"
            value={formatTokens(stats.totalTokens)}
            sub={usageCountLabel(stats)}
          />
          <TelemetryTile label="输入" tone="info" value={formatTokens(stats.inputTokens)} sub="不含缓存读写" />
          <TelemetryTile label="普通输出" tone="info" value={formatTokens(stats.outputTokens)} sub={`推理 ${formatTokens(stats.reasoningOutputTokens)}`} />
          <TelemetryTile
            label="缓存"
            tone="info"
            value={formatTokens(totalCacheTokens)}
            sub={`读 ${formatTokens(stats.cacheReadInputTokens)} · 写 ${formatTokens(stats.cacheCreationInputTokens)}`}
          />
          <TelemetryTile
            label="缓存命中率"
            tone="warn"
            value={formatCacheRate(overallCacheHitRate)}
            track={overallCacheHitRate == null ? null : overallCacheHitRate * 100}
            sub="缓存读取占比"
          />
          <TelemetryTile wide label="估算成本" tone="ok" value={stats.totalCostUsd > 0 ? formatCost(stats.totalCostUsd) : '—'} sub={usageCostLabel(stats)} />
        </TelemetryGrid>}
        {hasDashboardSnapshot && usage.source === 'gateway' && <GatewayCoverage stats={stats} open={usage.openLedger} />}

        {hasDashboardSnapshot && <>
        <HudSection title="时间趋势" code="TREND">
          <UsageTrendStrip trend={trend} />
        </HudSection>

        <HudSection title="用量排行" code="RANK">
          <HudChips
            ariaLabel="用量维度"
            value={view}
            onChange={(key) => setView(key as 'model' | 'session')}
            items={[
              { key: 'model', label: '按模型', count: models.length },
              { key: 'session', label: stats.totalSessions > sessions.length ? `最近 ${sessions.length} 个会话` : '按会话', count: stats.totalSessions }
            ]}
          />
          <div ref={rankListRef}>
          {loading && listRows.length === 0 ? (
            <div className={styles.listLoading}><Spin /></div>
          ) : view === 'session' && stats.totalCalls > 0 && !sessions.length ? (
            <span role="status">该范围的记录没有会话 ID，已计入模型用量。</span>
          ) : listRows.length === 0 ? (
            <EmptySignal
              description={canScan ? '当前范围内暂无用量记录，可执行扫描同步本地用量。' : '当前范围内暂无用量记录，用量随请求自动记录。'}
              action={canScan
                ? <Button icon={<SyncOutlined />} loading={scanActive} onClick={() => void usage.handleScan()}>扫描</Button>
                : <Button icon={<ReloadOutlined />} onClick={usage.handleRefreshUsage}>刷新</Button>}
            />
          ) : view === 'model' ? (
            <MonoList ariaLabel="按模型用量" className="aih-fade-in">
              {models.map((row) => (
                <SwipeRow
                  key={`${row.provider}:${row.model || 'unknown'}`}
                  onTap={() => openBreakdown({ kind: 'model', row })}
                  ariaLabel={`查看 ${row.model || '未知模型'} 的账号分量`}
                >
                  <span className="mhud-row__icon"><ProviderIcon provider={row.provider} size={18} /></span>
                  <span className="mhud-row__main">
                    <span className="mhud-row__title" title={row.model || '未知模型'}>
                      {formatModelShortName(row.model) || '未知模型'}
                    </span>
                    <span className="mhud-row__meta">
                      {providerLabel(row.provider)} · {formatAccountScope(row.accountCount, row.unattributedCalls)} · {row.calls} 次
                    </span>
                  </span>
                  <span className="mhud-row__side">
                    <span className="mhud-tone--info">{formatTokens(row.totalTokens)}</span>
                    <span className={styles.cost}>{row.costUsd > 0 ? formatCost(row.costUsd) : '—'}</span>
                  </span>
                </SwipeRow>
              ))}
            </MonoList>
          ) : (
            <MonoList ariaLabel="按会话用量" className="aih-fade-in">
              {sessions.map((row) => (
                <SwipeRow
                  key={`${row.provider}:${row.sessionId}`}
                  onTap={() => openBreakdown({ kind: 'session', row })}
                  ariaLabel={`查看会话 ${row.project || row.sessionId} 的账号与模型分量`}
                  actions={[{
                    key: 'copy',
                    label: '复制 ID',
                    icon: <CopyOutlined />,
                    onAction: () => void copySessionId(row.sessionId)
                  }]}
                >
                  <span className="mhud-row__icon"><ProviderIcon provider={row.provider} size={18} /></span>
                  <span className="mhud-row__main">
                    <span className="mhud-row__title">{row.project || row.sessionId}</span>
                    <span className="mhud-row__meta">
                      {providerLabel(row.provider)} · {formatAccountScope(row.accountCount, row.unattributedCalls)} · {formatUsageTime(row.updatedAtMs)}
                    </span>
                  </span>
                  <span className="mhud-row__side">
                    <span className="mhud-tone--info">{formatTokens(row.totalTokens)}</span>
                    <span className={styles.cost}>{row.costUsd > 0 ? formatCost(row.costUsd) : '—'}</span>
                  </span>
                </SwipeRow>
              ))}
            </MonoList>
          )}
          </div>
        </HudSection>
        </>}
      </div>}
      </>}

      <UsageBreakdownSheet
        target={breakdownTarget}
        onLedger={usage.source === 'gateway' && breakdownTarget
          ? ref => usage.openLedger('usage', breakdownTarget, ref) : undefined}
        data={usage.breakdown}
        loading={usage.breakdownLoading}
        error={usage.breakdownError}
        onRetry={() => usage.breakdownTarget && openBreakdown(usage.breakdownTarget)}
        accountsByRef={usage.accountsByRef}
        onClose={usage.closeBreakdown}
        onCopySessionId={(sessionId) => void copySessionId(sessionId)}
      />
    </MobilePage>
  );
}
