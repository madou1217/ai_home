import type { ChatMessage } from '@/types';

// 高水位 60%:与服务端自动压缩阈值(lib/server/webui-chat-routes-opencode-proxy.js)保持一致
export const CONTEXT_WARNING_THRESHOLD_PERCENT = 60;
export const CONTEXT_CRITICAL_THRESHOLD_PERCENT = 90;
export const DEFAULT_CONTEXT_MAX_TOKENS = 128000;

export type ContextSegmentKey = 'user' | 'assistant' | 'system' | 'used' | 'free';

export interface ContextSegment {
  key: ContextSegmentKey;
  label: string;
  tokens: number;
  percent: number;
  color: string;
}

export interface ContextStats {
  usedTokens: number;
  freeTokens: number;
  contextWindow: number;
  percent: number;
  isWarning: boolean;
  isCritical: boolean;
  breakdownSegments: ContextSegment[];
  segments: ContextSegment[];
}

export function formatCompactTokens(tokens: number): string {
  if (tokens >= 1000) return `${(tokens / 1000).toFixed(1)}k`;
  return String(Math.round(tokens));
}

function estimateRoleTokenBuckets(messages: ChatMessage[]): Record<'user' | 'assistant' | 'system', number> {
  const buckets = { user: 0, assistant: 0, system: 0 };
  for (const msg of messages) {
    const role: 'user' | 'assistant' | 'system' =
      msg.role === 'user' || msg.role === 'assistant' || msg.role === 'system'
        ? msg.role
        : 'system';
    const measured = (msg.metrics?.inputTokens || 0) + (msg.metrics?.outputTokens || 0);
    if (measured > 0) {
      buckets[role] += measured;
    } else {
      const len = String(msg.content || '').length;
      if (len > 0) buckets[role] += Math.round(len / 1.5);
    }
  }
  return buckets;
}

export function estimateContextTokens(messages: ChatMessage[]): number {
  let totalOutput = 0;
  let totalInput = 0;
  for (const msg of messages) {
    if (msg.metrics?.outputTokens) totalOutput += msg.metrics.outputTokens;
    if (msg.metrics?.inputTokens) totalInput += msg.metrics.inputTokens;
  }
  // 估算当前对话累积 token:未带精确 metrics 时按字符粗算 (~1.5 字符/token)
  const approxTotal = totalOutput + totalInput;
  if (approxTotal === 0 && messages.length > 0) {
    const charCount = messages.reduce((acc, m) => acc + String(m.content || '').length, 0);
    return Math.round(charCount / 1.5);
  }
  return approxTotal;
}

const ROLE_META: ReadonlyArray<{ key: 'user' | 'assistant' | 'system'; label: string; color: string }> = [
  { key: 'user', label: '用户消息', color: 'var(--color-accent)' },
  { key: 'assistant', label: '助手回复', color: 'var(--hud-violet, #a855f7)' },
  { key: 'system', label: '系统与工具', color: 'var(--color-warning)' },
];

export function computeContextStats(
  messages: ChatMessage[],
  maxTokens: number = DEFAULT_CONTEXT_MAX_TOKENS,
  measuredTokens?: number,
): ContextStats {
  const safeWindow = Math.max(1, maxTokens);
  const usedTokens = measuredTokens ?? estimateContextTokens(messages);
  const percent = Math.min(100, Math.round((usedTokens / safeWindow) * 100));
  const freeTokens = Math.max(0, safeWindow - usedTokens);

  const buckets = estimateRoleTokenBuckets(messages);
  const rawSum = buckets.user + buckets.assistant + buckets.system;

  const breakdownSegments: ContextSegment[] = [];
  if (usedTokens > 0) {
    if (rawSum > 0) {
      let assigned = 0;
      const activeRoles = ROLE_META.filter((m) => buckets[m.key] > 0);
      activeRoles.forEach((meta, idx) => {
        const isLast = idx === activeRoles.length - 1;
        const scaled = measuredTokens !== undefined
          ? (isLast
            ? Math.max(0, usedTokens - assigned)
            : Math.round((buckets[meta.key] / rawSum) * usedTokens))
          : buckets[meta.key];
        assigned += scaled;
        if (scaled > 0) {
          breakdownSegments.push({
            key: meta.key,
            label: meta.label,
            tokens: scaled,
            percent: Math.min(100, Math.round((scaled / safeWindow) * 1000) / 10),
            color: meta.color,
          });
        }
      });
    } else {
      // 服务端已返回总量但消息体尚未拉取时，不伪造角色分布
      breakdownSegments.push({
        key: 'used',
        label: '已用上下文',
        tokens: usedTokens,
        percent: Math.min(100, Math.round((usedTokens / safeWindow) * 1000) / 10),
        color: percent >= CONTEXT_CRITICAL_THRESHOLD_PERCENT
          ? 'var(--color-danger)'
          : percent >= CONTEXT_WARNING_THRESHOLD_PERCENT
            ? 'var(--color-warning)'
            : 'var(--color-accent)',
      });
    }
  }

  const segments: ContextSegment[] = [...breakdownSegments];
  if (freeTokens > 0) {
    segments.push({
      key: 'free',
      label: '剩余可用',
      tokens: freeTokens,
      percent: Math.max(0, Math.round((freeTokens / safeWindow) * 1000) / 10),
      color: 'var(--color-border-strong)',
    });
  }

  return {
    usedTokens,
    freeTokens,
    contextWindow: safeWindow,
    percent,
    isWarning: percent >= CONTEXT_WARNING_THRESHOLD_PERCENT,
    isCritical: percent >= CONTEXT_CRITICAL_THRESHOLD_PERCENT,
    breakdownSegments,
    segments,
  };
}
