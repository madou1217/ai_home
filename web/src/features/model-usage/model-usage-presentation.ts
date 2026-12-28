import type { ModelUsageModelRow, ModelUsageStats } from '@/types';

export interface ModelMixDatum {
  key: string;
  label: string;
  provider: ModelUsageModelRow['provider'] | '';
  model: string;
  tokens: number;
  costUsd: number;
  isOther: boolean;
}

/**
 * 展示用短模型名：去掉目录/网关前缀，只保留最后一段。
 * 查询、过滤、alias 解析与成本计算仍然使用完整模型 ID，本函数只服务于显示。
 */
export function formatModelShortName(model: string) {
  const value = String(model || '').trim();
  if (!value) return '';
  const segments = value.split('/').filter(Boolean);
  return segments.length > 0 ? segments[segments.length - 1] : value;
}

export function formatTokens(value: number) {
  const number = Number(value) || 0;
  if (number >= 1_000_000_000) return `${(number / 1_000_000_000).toFixed(2)}B`;
  if (number >= 1_000_000) return `${(number / 1_000_000).toFixed(2)}M`;
  if (number >= 1_000) return `${(number / 1_000).toFixed(1)}K`;
  return String(number);
}

export function usageCountLabel(stats: ModelUsageStats) {
  const sessions = stats.totalSessions > 0 ? `已识别 ${stats.totalSessions.toLocaleString()} 个会话` : '未记录会话 ID';
  return stats.totalCalls ? `${stats.totalCalls.toLocaleString()} 次调用 · ${sessions}` : '暂无调用';
}

export function usageCostLabel(stats: ModelUsageStats) {
  const gaps = stats.gatewayCoverage?.callsWithoutCost;
  if (gaps === undefined || !stats.totalCalls) return '仅汇总已记录的金额';
  return `${(stats.totalCalls - gaps).toLocaleString()} / ${stats.totalCalls.toLocaleString()} 条有成本金额`;
}

export function formatCost(value: number) {
  const number = Number(value) || 0;
  if (number <= 0) return '$0.0000';
  if (number < 0.0001) return '<$0.0001';
  if (number < 0.01) return `$${number.toFixed(4)}`;
  return `$${number.toFixed(2)}`;
}

function formatCompactAxisNumber(value: number) {
  const number = Math.max(0, Number(value) || 0);
  if (number >= 1_000_000_000) return `${Number((number / 1_000_000_000).toFixed(1))}B`;
  if (number >= 1_000_000) return `${Number((number / 1_000_000).toFixed(1))}M`;
  if (number >= 1_000) return `${Number((number / 1_000).toFixed(1))}K`;
  if (number >= 10) return String(Math.round(number));
  if (number >= 0.01) return String(Number(number.toFixed(2)));
  return String(Number(number.toFixed(4)));
}

export function formatModelMixAxisValue(value: number) {
  return formatCompactAxisNumber(value);
}

export function formatCacheRate(value: number | null | undefined) {
  if (value == null) return '-';
  const number = Number(value);
  if (!Number.isFinite(number)) return '-';
  return `${(Math.max(0, Math.min(1, number)) * 100).toFixed(1)}%`;
}

export function getCacheTokens(row: {
  cacheReadInputTokens: number;
  cacheCreationInputTokens: number;
}) {
  return (Number(row.cacheReadInputTokens) || 0) + (Number(row.cacheCreationInputTokens) || 0);
}

export function calculateCacheHitRate(row: {
  inputTokens: number;
  cacheReadInputTokens: number;
  cacheCreationInputTokens: number;
}) {
  const inputTokens = Number(row.inputTokens) || 0;
  const cacheReadInputTokens = Number(row.cacheReadInputTokens) || 0;
  const cacheCreationInputTokens = Number(row.cacheCreationInputTokens) || 0;
  const inputSideTokens = inputTokens + cacheReadInputTokens + cacheCreationInputTokens;
  return inputSideTokens > 0 ? cacheReadInputTokens / inputSideTokens : null;
}

export function formatAccountScope(accountCount: number, unattributedCalls: number) {
  const known = Math.max(0, Number(accountCount) || 0);
  const hasUnattributed = Math.max(0, Number(unattributedCalls) || 0) > 0;
  if (known === 0) return hasUnattributed ? '仅未归属' : '0 个账号';
  return hasUnattributed ? `${known} 个 + 未归属` : `${known} 个`;
}

export function buildModelMixData(
  models: ModelUsageModelRow[],
  limit = 8
): ModelMixDatum[] {
  const tokensOf = (row: ModelUsageModelRow) => Number(row.totalTokens) || 0;
  const costOf = (row: ModelUsageModelRow) => Number(row.costUsd) || 0;
  const ranked = [...models]
    .filter((row) => tokensOf(row) > 0 || costOf(row) > 0)
    .sort((left, right) => (
      tokensOf(right) - tokensOf(left)
      || costOf(right) - costOf(left)
      || String(left.model || '').localeCompare(String(right.model || ''))
    ));
  const modelNameCounts = ranked.reduce((counts, row) => {
    const shortName = formatModelShortName(row.model || '未知模型') || '未知模型';
    counts.set(shortName, (counts.get(shortName) || 0) + 1);
    return counts;
  }, new Map<string, number>());
  const head: ModelMixDatum[] = ranked.slice(0, Math.max(1, limit)).map((row) => {
    const shortName = formatModelShortName(row.model || '未知模型') || '未知模型';
    return {
      key: `${row.provider}:${row.model}`,
      label: (modelNameCounts.get(shortName) || 0) > 1
        ? `${row.provider} · ${shortName}`
        : shortName,
      provider: row.provider,
      model: row.model,
      tokens: tokensOf(row),
      costUsd: costOf(row),
      isOther: false
    };
  });
  const tail = ranked.slice(Math.max(1, limit));
  if (tail.length === 0) return head;
  head.push({
    key: '__other__',
    label: `其他 ${tail.length} 个模型`,
    provider: '',
    model: '',
    tokens: tail.reduce((total, row) => total + tokensOf(row), 0),
    costUsd: tail.reduce((total, row) => total + costOf(row), 0),
    isOther: true
  });
  return head;
}
