import {
  booleanValue,
  nonNegativeInteger,
  protocolFailure,
  record,
  text,
} from './dto-guards';
import type {
  SubagentReceiverAgent,
  SubagentStateEntry,
  TimelineDetailByKind,
} from './timeline-details';
import { parseMessageMetrics } from './message-metrics-parser';

const ROLES = new Set(['user', 'assistant', 'system'] as const);
const STREAMS = new Set(['stdin', 'stdout', 'stderr'] as const);
const DECISIONS = new Set(['allow', 'deny'] as const);
const NOTICE_LEVELS = new Set(['info', 'warning', 'success'] as const);

export function parseMessageDetail(value: unknown): TimelineDetailByKind['message'] {
  const source = detail(value);
  const images = parseOptionalMessageImages(source);
  return {
    role: choice(source.role, ROLES, 'role'),
    ...optionalString(source, 'originalContent'),
    ...optionalText(source, 'phase'),
    ...optionalText(source, 'model'),
    ...optionalText(source, 'effort'),
    ...(images.length > 0 ? { images } : {}),
    ...(source.metrics === undefined ? {} : { metrics: parseMessageMetrics(source.metrics) }),
  };
}

function parseOptionalMessageImages(source: Record<string, unknown>): readonly string[] {
  const out: string[] = [];
  const seen = new Set<string>();
  const add = (candidate: unknown) => {
    if (typeof candidate !== 'string') return;
    const trimmed = candidate.trim();
    if (!trimmed || seen.has(trimmed)) return;
    seen.add(trimmed);
    out.push(trimmed);
  };
  if (Array.isArray(source.images)) {
    source.images.forEach((entry) => {
      if (typeof entry === 'string') {
        add(entry);
      } else if (entry && typeof entry === 'object') {
        const obj = entry as Record<string, unknown>;
        add(obj.dataUrl ?? obj.url ?? obj.path ?? obj.blob_path);
      }
    });
  }
  if (out.length === 0 && Array.isArray(source.inputs)) {
    source.inputs.forEach((entry) => {
      if (!entry || typeof entry !== 'object') return;
      const obj = entry as Record<string, unknown>;
      const kind = typeof obj.type === 'string' ? obj.type : '';
      if (kind === 'localImage' || kind === 'image' || kind === 'input_image') {
        add(obj.path ?? obj.url ?? obj.image_url);
      }
    });
  }
  return out;
}

export function parseReasoningDetail(value: unknown): TimelineDetailByKind['reasoning'] {
  const source = detail(value);
  return { ...optionalString(source, 'summary'), ...optionalStrings(source, 'segments'),
    ...(source.metrics === undefined ? {} : { metrics: parseMessageMetrics(source.metrics) }) };
}

export { parsePlanDetail } from './plan-detail-parser';

export function parseToolDetail(value: unknown): TimelineDetailByKind['tool'] {
  const source = detail(value);
  return {
    name: required(source, 'name'),
    ...optionalText(source, 'callId'), ...optionalUnknown(source, 'input'),
    ...optionalUnknown(source, 'result'), ...optionalInteger(source, 'exitCode'),
    ...optionalText(source, 'server'),
  };
}

export function parseShellDetail(value: unknown): TimelineDetailByKind['shell'] {
  const source = detail(value);
  return {
    command: required(source, 'command'),
    ...optionalText(source, 'cwd'), ...optionalText(source, 'callId'),
    ...optionalString(source, 'output'), ...optionalInteger(source, 'exitCode'),
    ...(typeof source.processId === 'string' ? optionalText(source, 'processId')
      : optionalNonNegativeInteger(source, 'processId')), ...optionalArray(source, 'actions'),
  };
}

export function parseDiffDetail(value: unknown): TimelineDetailByKind['diff'] {
  const source = detail(value);
  return { ...optionalStrings(source, 'paths'), ...optionalString(source, 'patch') };
}

export function parseFileChangeDetail(value: unknown): TimelineDetailByKind['file_change'] {
  const source = detail(value);
  return {
    ...optionalText(source, 'callId'),
    changes: array(source.changes, 'changes'),
    ...optionalString(source, 'diff'),
  };
}

export function parseTerminalDetail(value: unknown): TimelineDetailByKind['terminal'] {
  const source = detail(value);
  return {
    stream: choice(source.stream, STREAMS, 'stream'),
    ...optionalText(source, 'terminalId'), ...optionalText(source, 'artifactId'),
  };
}

export function parseQuestionDetail(value: unknown): TimelineDetailByKind['question'] {
  const source = detail(value);
  return {
    interactionId: required(source, 'interactionId'),
    ...optionalStrings(source, 'options'), ...optionalBoolean(source, 'answered'),
  };
}

export function parseApprovalDetail(value: unknown): TimelineDetailByKind['approval'] {
  const source = detail(value);
  return {
    interactionId: required(source, 'interactionId'), action: required(source, 'action'),
    ...optionalChoice(source, 'decision', DECISIONS),
  };
}

export function parseSubagentDetail(value: unknown): TimelineDetailByKind['subagent'] {
  const source = detail(value);
  const receiverThreadIds = parseSubagentThreadIds(source.receiverThreadIds ?? source.receiver_thread_ids);
  const receiverAgents = parseSubagentReceiverAgents(source.receiverAgents ?? source.receiver_agents);
  const agentsStates = parseSubagentStates(source.agentsStates ?? source.agents_states);
  return {
    agentId: required(source, 'agentId'),
    ...safeOptionalTrimmed(source.state, 'state'),
    ...safeOptionalTrimmed(source.tool, 'tool'),
    ...safeOptionalRawString(source.prompt, 'prompt'),
    ...safeOptionalTrimmed(source.model, 'model'),
    ...safeOptionalTrimmed(source.reasoningEffort ?? source.reasoning_effort, 'reasoningEffort'),
    ...safeOptionalTrimmed(source.agentNickname ?? source.agent_nickname, 'agentNickname'),
    ...safeOptionalTrimmed(source.agentRole ?? source.agent_role, 'agentRole'),
    ...safeOptionalTrimmed(source.senderThreadId ?? source.sender_thread_id, 'senderThreadId'),
    ...(receiverThreadIds ? { receiverThreadIds } : {}),
    ...(receiverAgents ? { receiverAgents } : {}),
    ...(agentsStates ? { agentsStates } : {}),
  };
}

function safeOptionalTrimmed(value: unknown, field: string): Partial<Record<string, string>> {
  if (typeof value !== 'string') return {};
  const trimmed = value.trim();
  return trimmed ? { [field]: trimmed } : {};
}

function safeOptionalRawString(value: unknown, field: string): Partial<Record<string, string>> {
  if (typeof value !== 'string' || !value.trim()) return {};
  return { [field]: value };
}

function parseSubagentThreadIds(value: unknown): readonly string[] | undefined {
  if (!Array.isArray(value)) return undefined;
  const out: string[] = [];
  const seen = new Set<string>();
  for (const entry of value) {
    if (typeof entry !== 'string') continue;
    const trimmed = entry.trim();
    if (!trimmed || seen.has(trimmed)) continue;
    seen.add(trimmed);
    out.push(trimmed);
  }
  return out.length > 0 ? out : undefined;
}

function parseSubagentReceiverAgents(value: unknown): readonly SubagentReceiverAgent[] | undefined {
  if (!Array.isArray(value)) return undefined;
  const out: SubagentReceiverAgent[] = [];
  const seen = new Set<string>();
  for (const entry of value) {
    if (!entry || typeof entry !== 'object' || Array.isArray(entry)) continue;
    const obj = entry as Record<string, unknown>;
    const rawId = obj.threadId ?? obj.thread_id ?? obj.id;
    if (typeof rawId !== 'string') continue;
    const threadId = rawId.trim();
    if (!threadId || seen.has(threadId)) continue;
    seen.add(threadId);
    const rawNick = obj.agentNickname ?? obj.agent_nickname ?? obj.nickname;
    const rawRole = obj.agentRole ?? obj.agent_role ?? obj.role;
    out.push({
      threadId,
      ...(typeof rawNick === 'string' && rawNick.trim() ? { agentNickname: rawNick.trim() } : {}),
      ...(typeof rawRole === 'string' && rawRole.trim() ? { agentRole: rawRole.trim() } : {}),
    });
  }
  return out.length > 0 ? out : undefined;
}

function parseSubagentStates(value: unknown): Readonly<Record<string, SubagentStateEntry>> | undefined {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return undefined;
  const out: Record<string, SubagentStateEntry> = {};
  const FALLBACK_STATUS_KEYS = ['completed', 'errored', 'running', 'interrupted', 'pendingInit', 'shutdown', 'notFound'] as const;
  for (const [rawThreadId, rawEntry] of Object.entries(value as Record<string, unknown>)) {
    const threadId = rawThreadId.trim();
    if (!threadId) continue;
    if (typeof rawEntry === 'string') {
      const trimmed = rawEntry.trim();
      if (trimmed) out[threadId] = { status: trimmed };
      continue;
    }
    if (!rawEntry || typeof rawEntry !== 'object' || Array.isArray(rawEntry)) continue;
    const obj = rawEntry as Record<string, unknown>;
    const status = typeof obj.status === 'string' && obj.status.trim() ? obj.status.trim() : undefined;
    const message = typeof obj.message === 'string' && obj.message.trim() ? obj.message : undefined;
    if (status || message) {
      out[threadId] = {
        ...(status ? { status } : {}),
        ...(message ? { message } : {}),
      };
      continue;
    }
    for (const key of FALLBACK_STATUS_KEYS) {
      if (Object.prototype.hasOwnProperty.call(obj, key)) {
        const fallbackMsg = typeof obj[key] === 'string' && (obj[key] as string).trim()
          ? (obj[key] as string)
          : undefined;
        out[threadId] = { status: key, ...(fallbackMsg ? { message: fallbackMsg } : {}) };
        break;
      }
    }
  }
  return Object.keys(out).length > 0 ? out : undefined;
}

export function parseCommandDetail(value: unknown): TimelineDetailByKind['command'] {
  const source = detail(value);
  return { commandId: required(source, 'commandId'), command: required(source, 'command') };
}

export function parseAttachmentDetail(value: unknown): TimelineDetailByKind['attachment'] {
  const source = detail(value);
  return {
    name: required(source, 'name'), mimeType: required(source, 'mimeType'),
    ...optionalText(source, 'url'),
  };
}

export function parseArtifactDetail(value: unknown): TimelineDetailByKind['artifact'] {
  const source = detail(value);
  return {
    artifactId: required(source, 'artifactId'), name: required(source, 'name'),
    mimeType: required(source, 'mimeType'), ...optionalNonNegativeInteger(source, 'size'),
  };
}

export function parseNoticeDetail(value: unknown): TimelineDetailByKind['notice'] {
  const source = detail(value);
  return { level: choice(source.level, NOTICE_LEVELS, 'level'), ...optionalText(source, 'code') };
}

export function parseErrorDetail(value: unknown): TimelineDetailByKind['error'] {
  const source = detail(value);
  return { code: required(source, 'code'), ...optionalBoolean(source, 'retryable') };
}

function detail(value: unknown): Record<string, unknown> {
  return record(value, 'chat_runtime_timeline_detail_invalid');
}

function code(field: string): string {
  return `chat_runtime_timeline_detail_${field}_invalid`;
}

function required(source: Record<string, unknown>, field: string): string {
  return text(source[field], code(field));
}

function choice<const T extends string>(value: unknown, values: ReadonlySet<T>, field: string): T {
  const result = text(value, code(field)) as T;
  if (!values.has(result)) protocolFailure(code(field));
  return result;
}

// 可选字段的缺省判定：null 与缺省等价。服务端旧数据曾把 "state": null 写进
// subagent 详情，整条会话不能因为它被判定为协议错误而打不开。
function absent(value: unknown): boolean {
  return value === undefined || value === null;
}

function optionalChoice<const T extends string>(
  source: Record<string, unknown>, field: string, values: ReadonlySet<T>,
): Partial<Record<typeof field, T>> {
  return absent(source[field]) ? {} : { [field]: choice(source[field], values, field) };
}

function optionalText(source: Record<string, unknown>, field: string): Partial<Record<string, string>> {
  return absent(source[field]) ? {} : { [field]: required(source, field) };
}

function optionalString(source: Record<string, unknown>, field: string): Partial<Record<string, string>> {
  const value = source[field];
  if (absent(value)) return {};
  if (typeof value !== 'string') protocolFailure(code(field));
  return { [field]: value };
}

function optionalStrings(source: Record<string, unknown>, field: string) {
  return absent(source[field]) ? {} : { [field]: strings(source[field], field) };
}

function strings(value: unknown, field: string): readonly string[] {
  return array(value, field).map((entry) => text(entry, code(field)));
}

function array(value: unknown, field: string): readonly unknown[] {
  if (!Array.isArray(value)) protocolFailure(code(field));
  return value;
}

function optionalArray(source: Record<string, unknown>, field: string) {
  return absent(source[field]) ? {} : { [field]: array(source[field], field) };
}

function integer(value: unknown, field: string): number {
  if (!Number.isSafeInteger(value)) protocolFailure(code(field));
  return Number(value);
}

function optionalInteger(source: Record<string, unknown>, field: string) {
  return absent(source[field]) ? {} : { [field]: integer(source[field], field) };
}

function optionalNonNegativeInteger(source: Record<string, unknown>, field: string) {
  return absent(source[field])
    ? {} : { [field]: nonNegativeInteger(source[field], code(field)) };
}

function optionalBoolean(source: Record<string, unknown>, field: string) {
  return absent(source[field]) ? {} : { [field]: booleanValue(source[field], code(field)) };
}

function optionalUnknown(source: Record<string, unknown>, field: string) {
  return absent(source[field]) ? {} : { [field]: source[field] };
}
