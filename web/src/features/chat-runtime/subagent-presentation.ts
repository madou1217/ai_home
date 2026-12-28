import type { EventStatus } from '@/components/chat/EventBlock';
import type { TimelineItem } from '@/chat-runtime';

export type SubagentTimelineItem = Extract<TimelineItem, { kind: 'subagent' }>;

export interface SubagentTargetEntry {
  readonly threadId: string;
  readonly shortThreadId: string;
  readonly nickname?: string;
  readonly role?: string;
  readonly status?: string;
  readonly statusBadge: EventStatus;
  readonly message?: string;
}

export interface SubagentViewModel {
  readonly title: string;
  readonly toolCode: string;
  readonly callId: string;
  readonly shortCallId: string;
  readonly prompt: string;
  readonly preview: string;
  readonly headerMeta: string;
  readonly model?: string;
  readonly reasoningEffort?: string;
  readonly targets: readonly SubagentTargetEntry[];
}

export function describeSubagentTool(tool?: string): { title: string; code: string } {
  switch (tool) {
    case 'spawnAgent':
    case 'spawn_agent':
      return { title: '派生子代理', code: 'SPAWN' };
    case 'sendInput':
    case 'send_input':
      return { title: '派发给子代理', code: 'DISPATCH' };
    case 'wait':
      return { title: '等待子代理', code: 'WAIT' };
    case 'resumeAgent':
    case 'resume_agent':
      return { title: '恢复子代理', code: 'RESUME' };
    case 'closeAgent':
    case 'close_agent':
      return { title: '关闭子代理', code: 'CLOSE' };
    default:
      return { title: '子代理', code: 'AGENT' };
  }
}

export function describeSubagentEntryStatus(status?: string): EventStatus {
  switch (status) {
    case 'completed':
      return { label: '已完成', tone: 'success' };
    case 'running':
    case 'inProgress':
      return { label: '运行中', tone: 'running', dot: true };
    case 'pendingInit':
    case 'pending':
      return { label: '初始化中', tone: 'running', dot: true };
    case 'errored':
    case 'failed':
      return { label: '执行出错', tone: 'failed' };
    case 'interrupted':
    case 'cancelled':
    case 'shutdown':
      return { label: '已中断', tone: 'cancelled' };
    case 'notFound':
      return { label: '未找到', tone: 'attention' };
    default:
      return { label: status || '未知', tone: 'neutral' };
  }
}

export function formatShortAgentId(id: string): string {
  const value = String(id || '').trim();
  if (!value) return '';
  if (value.length >= 16 && value.includes('-')) return value.slice(0, 8);
  if (value.length > 16) return `${value.slice(0, 9)}…${value.slice(-4)}`;
  return value;
}

export function extractPlainPreview(text?: string, maxLength = 110): string {
  if (!text) return '';
  const lines = text.split(/\r?\n/);
  for (const rawLine of lines) {
    const cleaned = rawLine
      .replace(/^\s{0,3}#{1,6}\s+/, '')
      .replace(/^\s*[-*+]\s+/, '')
      .replace(/\*\*|__|`+/g, '')
      .replace(/\s+/g, ' ')
      .trim();
    if (!cleaned) continue;
    return cleaned.length > maxLength ? `${cleaned.slice(0, maxLength)}…` : cleaned;
  }
  return '';
}

function formatTargetLabel(target: SubagentTargetEntry): string {
  return target.nickname ? `${target.nickname} · #${target.shortThreadId}` : `#${target.shortThreadId}`;
}

export function buildSubagentViewModel(item: SubagentTimelineItem): SubagentViewModel {
  const { detail } = item;
  const { title, code: toolCode } = describeSubagentTool(detail.tool);
  const callId = detail.agentId || item.id;
  const shortCallId = formatShortAgentId(callId);

  const receiverMap = new Map<string, { nickname?: string; role?: string }>();
  for (const agent of detail.receiverAgents || []) {
    receiverMap.set(agent.threadId, {
      nickname: agent.agentNickname,
      role: agent.agentRole,
    });
  }

  const orderedIds: string[] = [];
  const seen = new Set<string>();
  const addId = (rawId: string) => {
    const id = String(rawId || '').trim();
    if (!id || seen.has(id)) return;
    seen.add(id);
    orderedIds.push(id);
  };
  for (const id of detail.receiverThreadIds || []) addId(id);
  for (const agent of detail.receiverAgents || []) addId(agent.threadId);
  for (const id of Object.keys(detail.agentsStates || {})) addId(id);

  const targets: SubagentTargetEntry[] = orderedIds.map((threadId) => {
    const meta = receiverMap.get(threadId);
    const stateEntry = detail.agentsStates?.[threadId];
    const nickname = meta?.nickname || (orderedIds.length === 1 ? detail.agentNickname : undefined);
    const role = meta?.role || (orderedIds.length === 1 ? detail.agentRole : undefined);
    const status = stateEntry?.status;
    return {
      threadId,
      shortThreadId: formatShortAgentId(threadId),
      ...(nickname ? { nickname } : {}),
      ...(role ? { role } : {}),
      ...(status ? { status } : {}),
      statusBadge: describeSubagentEntryStatus(status),
      ...(stateEntry?.message ? { message: stateEntry.message } : {}),
    };
  });

  const prompt = (detail.prompt || item.content || '').trim();
  const headerMeta = targets.length === 1
    ? (targets[0].nickname || `#${targets[0].shortThreadId}`)
    : targets.length > 1
      ? `${targets.length} 个子代理`
      : '';

  const firstMessagePreview = targets.map((target) => extractPlainPreview(target.message)).find(Boolean) || '';
  const targetFallback = targets.length === 1
    ? formatTargetLabel(targets[0])
    : targets.length > 1
      ? targets.slice(0, 3).map((t) => (t.nickname ? t.nickname : `#${t.shortThreadId}`)).join(', ')
      : shortCallId;

  const preview = extractPlainPreview(detail.prompt)
    || firstMessagePreview
    || extractPlainPreview(item.content)
    || targetFallback;

  return {
    title,
    toolCode,
    callId,
    shortCallId,
    prompt,
    preview,
    headerMeta,
    ...(detail.model ? { model: detail.model } : {}),
    ...(detail.reasoningEffort ? { reasoningEffort: detail.reasoningEffort } : {}),
    targets,
  };
}
