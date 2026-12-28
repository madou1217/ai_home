export interface QuotaResetEvent {
  id: number;
  eventKey: string;
  accountRef: string;
  provider: string;
  quotaKey: string;
  windowLabel?: string;
  windowMinutes?: number;
  eventKind: 'cycle_rollover' | 'replenishment';
  classification: 'natural' | 'early_inferred' | 'plan_upgrade' | 'unknown';
  cause?: string;
  previousRemainingPct: number | null;
  currentRemainingPct: number | null;
  previousExpectedResetAtMs?: number | null;
  exhaustedAtMs?: number | null;
  occurredAtMs: number;
  detectedAtMs: number;
  earlyDurationMs?: number;
  previousPlanType?: string | null;
  currentPlanType?: string | null;
}

export type AgyModelPoolKey = 'gemini' | 'claude_gpt';
export type AgyResetGroupKey = 'all' | AgyModelPoolKey;
export type AgyWindowFilterKey = 'all' | '5h' | 'week';

export interface NormalizedQuotaResetEvent extends QuotaResetEvent {
  groupKey?: AgyModelPoolKey;
  groupLabel?: string;
  windowKey?: '5h' | 'week';
  windowBadge: string;
}

function resolveAgyGroup(event: QuotaResetEvent): { key: AgyModelPoolKey; label: string } {
  const haystack = `${event.quotaKey || ''} ${event.windowLabel || ''}`.toLowerCase();
  if (haystack.includes('claude') || haystack.includes('gpt')) {
    return { key: 'claude_gpt', label: 'Claude & GPT' };
  }
  return { key: 'gemini', label: 'Gemini' };
}

function resolveAgyWindowBadge(event: QuotaResetEvent): string {
  const key = (event.quotaKey || '').toLowerCase();
  const label = (event.windowLabel || '').toLowerCase();
  if (
    key.endsWith('_week') ||
    label.includes('weekly') ||
    label.includes('week') ||
    label.includes('7天') ||
    (typeof event.windowMinutes === 'number' && event.windowMinutes > 360)
  ) {
    return 'Weekly';
  }
  return '5h';
}

function mergeEventNumbers(
  current: number | null | undefined,
  incoming: number | null | undefined,
  pick: 'min' | 'max'
): number | null {
  const hasCur = current !== null && current !== undefined && Number.isFinite(Number(current));
  const hasInc = incoming !== null && incoming !== undefined && Number.isFinite(Number(incoming));
  if (!hasCur && !hasInc) return null;
  if (!hasCur) return Number(incoming);
  if (!hasInc) return Number(current);
  return pick === 'min'
    ? Math.min(Number(current), Number(incoming))
    : Math.max(Number(current), Number(incoming));
}

export function normalizeQuotaResetEvents(
  provider: string,
  events: QuotaResetEvent[]
): NormalizedQuotaResetEvent[] {
  if (!Array.isArray(events) || events.length === 0) return [];
  if ((provider || '').trim().toLowerCase() !== 'agy') {
    return events.map((event) => ({
      ...event,
      windowBadge: event.windowLabel || ''
    }));
  }

  const deduped: NormalizedQuotaResetEvent[] = [];
  const indexByKey = new Map<string, number>();

  for (const event of events) {
    const group = resolveAgyGroup(event);
    const windowBadge = resolveAgyWindowBadge(event);
    const windowMinutes = windowBadge === 'Weekly' ? 10080 : 300;
    const quotaKey = group.key === 'claude_gpt'
      ? (windowBadge === 'Weekly' ? 'rate_limit:claude_gpt_week' : 'rate_limit:claude_gpt_5h')
      : (windowBadge === 'Weekly' ? 'rate_limit:gemini_week' : 'rate_limit:gemini_5h');
    const windowLabel = `${group.key === 'claude_gpt' ? 'Claude & GPT 模型池' : 'Gemini 模型池'} (${windowBadge})`;
    const dedupeKey = `${group.key}|${windowBadge}|${event.occurredAtMs || event.detectedAtMs}|${event.eventKind}|${event.classification}`;
    const existingIndex = indexByKey.get(dedupeKey);

    if (existingIndex === undefined) {
      indexByKey.set(dedupeKey, deduped.length);
      deduped.push({
        ...event,
        quotaKey,
        windowLabel,
        windowMinutes,
        groupKey: group.key,
        groupLabel: group.label,
        windowKey: windowBadge === 'Weekly' ? 'week' : '5h',
        windowBadge
      });
      continue;
    }

    const existing = deduped[existingIndex];
    existing.id = Math.min(existing.id, event.id);
    existing.previousRemainingPct = mergeEventNumbers(
      existing.previousRemainingPct,
      event.previousRemainingPct,
      'min'
    );
    existing.currentRemainingPct = mergeEventNumbers(
      existing.currentRemainingPct,
      event.currentRemainingPct,
      'min'
    );
    existing.previousExpectedResetAtMs = mergeEventNumbers(
      existing.previousExpectedResetAtMs,
      event.previousExpectedResetAtMs,
      'max'
    );
    existing.exhaustedAtMs = mergeEventNumbers(
      existing.exhaustedAtMs,
      event.exhaustedAtMs,
      'min'
    );
    existing.detectedAtMs = Math.max(existing.detectedAtMs || 0, event.detectedAtMs || 0);
    existing.earlyDurationMs = Math.max(existing.earlyDurationMs || 0, event.earlyDurationMs || 0);
    if (!existing.cause && event.cause) existing.cause = event.cause;
    if (!existing.previousPlanType && event.previousPlanType) {
      existing.previousPlanType = event.previousPlanType;
    }
    if (!existing.currentPlanType && event.currentPlanType) {
      existing.currentPlanType = event.currentPlanType;
    }
  }

  return deduped;
}
