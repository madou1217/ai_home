import { useCallback, useMemo, useState } from 'react';
import { Segmented } from 'antd';
import HudStateView from '@/components/hud/HudStateView';
import { resolveOrderedDirection, useSurfaceSwitch } from '@/hooks/use-surface-switch';

import type { ModelUsageTrend } from '@/types';
import EChartCanvas, { buildChartTooltipStyle, type UsageChartPalette } from './EChartCanvas';
import { formatCost, formatTokens } from './model-usage-presentation';
import { buildTrendSlots as buildSlots, formatTrendAxisTime as formatAxisTime } from './model-usage-query';

type TrendMode = 'tokens' | 'cost' | 'cache';

interface UsageTrendChartProps {
  trend: ModelUsageTrend;
}

function createBaseOption(
  palette: UsageChartPalette,
  labels: string[],
  ariaDescription: string
) {
  return {
    animationDuration: 240,
    animationDurationUpdate: 180,
    aria: { enabled: true, description: ariaDescription },
    grid: { left: 10, right: 16, top: 42, bottom: 8, containLabel: true },
    legend: {
      top: 0,
      left: 0,
      itemWidth: 12,
      itemHeight: 6,
      textStyle: { color: palette.muted, fontSize: 11, fontFamily: palette.fontMono }
    },
    tooltip: {
      trigger: 'axis',
      ...buildChartTooltipStyle(palette),
      axisPointer: { lineStyle: { color: palette.brand, opacity: 0.6 } }
    },
    xAxis: {
      type: 'category',
      boundaryGap: false,
      data: labels,
      axisLine: { lineStyle: { color: palette.border } },
      axisTick: { show: false },
      axisLabel: { color: palette.faint, hideOverlap: true, fontSize: 11, fontFamily: palette.fontMono }
    },
    yAxis: {
      type: 'value',
      axisLabel: { color: palette.faint, fontSize: 11, fontFamily: palette.fontMono },
      splitLine: { lineStyle: { color: palette.border, type: 'dashed' } }
    }
  };
}

const TREND_MODES: readonly TrendMode[] = ['tokens', 'cost', 'cache'];

export default function UsageTrendChart({ trend }: UsageTrendChartProps) {
  const [mode, setMode] = useState<TrendMode>('tokens');
  const { surfaceRef, switchSurface } = useSurfaceSwitch<HTMLDivElement>();
  const slots = useMemo(() => buildSlots(trend), [trend]);
  const labels = useMemo(() => slots.map((point, index) => (
    formatAxisTime(point?.bucketStartMs || trend.fromMs + index * trend.bucketMs, trend.bucketMs)
  )), [slots, trend.bucketMs, trend.fromMs]);
  // 空区间只有桶骨架、没有真实用量：折叠图表高度，避免空白坐标轴占据首屏。
  const isEmpty = useMemo(() => slots.every((point) => {
    if (!point) return true;
    const tokens = (point.inputTokens || 0)
      + (point.cacheReadInputTokens || 0)
      + (point.cacheCreationInputTokens || 0)
      + (point.outputTokens || 0)
      + (point.reasoningOutputTokens || 0);
    return tokens === 0 && (point.costUsd || 0) === 0;
  }), [slots]);

  const buildOption = useCallback((palette: UsageChartPalette) => {
    const base = createBaseOption(palette, labels, '模型用量随时间变化图');
    if (mode === 'cost') {
      return {
        ...base,
        tooltip: { ...base.tooltip, valueFormatter: (value: unknown) => formatCost(Number(value) || 0) },
        yAxis: { ...base.yAxis, axisLabel: { ...base.yAxis.axisLabel, formatter: (value: number) => formatCost(value) } },
        series: [{
          name: '估算成本',
          type: 'line',
          data: slots.map((point) => point && point.costUsd > 0 ? point.costUsd : null),
          showSymbol: true,
          smooth: false,
          lineStyle: { width: 2.2, color: palette.success, shadowBlur: palette.glow, shadowColor: palette.success },
          areaStyle: { color: palette.success, opacity: 0.14 },
          connectNulls: false
        }]
      };
    }
    if (mode === 'cache') {
      return {
        ...base,
        tooltip: { ...base.tooltip, valueFormatter: (value: unknown) => `${Number(value || 0).toFixed(1)}%` },
        yAxis: {
          ...base.yAxis,
          min: 0,
          max: 100,
          axisLabel: { ...base.yAxis.axisLabel, formatter: '{value}%' }
        },
        series: [{
          name: '缓存命中率',
          type: 'line',
          data: slots.map((point) => point?.cacheHitRate == null ? null : point.cacheHitRate * 100),
          showSymbol: false,
          smooth: 0.18,
          lineStyle: { width: 2.4, color: palette.amber, shadowBlur: palette.glow, shadowColor: palette.amber },
          areaStyle: { color: palette.amber, opacity: 0.12 },
          connectNulls: false
        }]
      };
    }
    // HUD 系列色全部来自语义 token：青（输入）/ 绿（缓存读取）/ 琥珀（缓存写入）/ 玫红（输出）/ 思考紫（推理）
    const tokenSeries = [
      ['输入', 'inputTokens', palette.brand],
      ['缓存读取', 'cacheReadInputTokens', palette.success],
      ['缓存写入', 'cacheCreationInputTokens', palette.amber],
      ['输出', 'outputTokens', palette.danger],
      ['推理', 'reasoningOutputTokens', palette.violet]
    ] as const;
    return {
      ...base,
      tooltip: { ...base.tooltip, valueFormatter: (value: unknown) => formatTokens(Number(value) || 0) },
      yAxis: { ...base.yAxis, axisLabel: { ...base.yAxis.axisLabel, formatter: (value: number) => formatTokens(value) } },
      series: tokenSeries.map(([name, field, color]) => ({
        name,
        type: 'line',
        stack: 'tokens',
        data: slots.map((point) => point?.[field] ?? null),
        showSymbol: false,
        smooth: 0.16,
        lineStyle: { width: 1.6, color, shadowBlur: palette.glow, shadowColor: color },
        areaStyle: { color, opacity: 0.12 },
        connectNulls: false
      }))
    };
  }, [labels, mode, slots]);

  return (
    <div className={`usage-chart-shell${isEmpty ? ' usage-chart-shell--empty' : ''}`}>
      <div className="usage-chart-heading">
        <div>
          <strong>时间趋势</strong>
          <span>同一时间轴切换 Tokens、成本与缓存率</span>
        </div>
        <Segmented
          size="small"
          value={mode}
          options={[
            { label: 'Tokens', value: 'tokens' },
            { label: '成本', value: 'cost' },
            { label: '缓存率', value: 'cache' }
          ]}
          onChange={(value) => {
            const next = value as TrendMode;
            switchSurface(() => setMode(next), {
              current: mode,
              next,
              direction: resolveOrderedDirection(TREND_MODES, mode, next)
            });
          }}
        />
      </div>
      <div ref={surfaceRef} className="usage-chart-scroll">
        {slots.length === 0 || isEmpty ? (
          <HudStateView compact code="NO_TREND" title="当前区间没有用量" />
        ) : mode === 'cost' && !slots.some(point => point && point.costUsd > 0) ? (
          <HudStateView compact code="NO_COST" title="暂无可汇总的成本金额" />
        ) : (
          <EChartCanvas ariaLabel="模型用量时间趋势" buildOption={buildOption} />
        )}
      </div>
    </div>
  );
}
