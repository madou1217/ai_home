import type { ControlPlaneProfile } from '@/types';
import type { ControlPlaneEventStreamFetch } from './control-plane-api-client';
import {
  buildControlPlaneDeviceNodeSessionStreamRequest,
  buildControlPlaneDeviceSessionStreamRequest,
  fetchControlPlaneDeviceAccounts,
  fetchControlPlaneDeviceNodes,
  fetchControlPlaneDeviceNodeSessions,
  fetchControlPlaneDeviceNodeSessionMessages,
  fetchControlPlaneDeviceSessionEvents,
  fetchControlPlaneDeviceSessionMessages,
  fetchControlPlaneDeviceSessions,
  isControlPlaneManagementKeyConfigured,
  listControlPlaneProfiles,
  refreshControlPlaneDeviceState,
  saveControlPlaneProfile,
  sendControlPlaneDeviceNodeSessionInput,
  streamControlPlaneDeviceNodeSessionEvents,
  streamControlPlaneDeviceSessionEvents
} from './control-plane-profiles';
import {
  getActiveControlPlaneProfileId,
  resolveActiveControlPlaneProfile,
  resolveCurrentControlPlaneProfile,
  type ActiveControlPlaneResolution
} from './control-plane-selection';

export type ActiveControlPlaneUnavailableReason =
  | 'ready'
  | 'missing'
  | 'degraded'
  | 'offline'
  | 'missing-key';

export interface ActiveControlPlaneContext extends ActiveControlPlaneResolution {
  ready: boolean;
  reason: ActiveControlPlaneUnavailableReason;
}

function normalizeText(value: unknown, maxLength = 512) {
  const text = String(value ?? '').trim();
  return text.length > maxLength ? text.slice(0, maxLength) : text;
}

function getUnavailableReason(profile: ControlPlaneProfile | null): ActiveControlPlaneUnavailableReason {
  if (!profile) return 'missing';
  if (!isControlPlaneManagementKeyConfigured(profile)) return 'missing-key';
  if (profile.state === 'degraded') return 'degraded';
  if (profile.state === 'offline') return 'offline';
  return 'ready';
}

function createActiveControlPlaneError(reason: ActiveControlPlaneUnavailableReason) {
  const errorCode = reason === 'missing'
    ? 'missing_active_control_plane_profile'
    : reason === 'degraded'
      ? 'active_control_plane_degraded'
      : reason === 'offline'
        ? 'active_control_plane_offline'
        : 'missing_management_key';
  const error = new Error(errorCode);
  (error as Error & { code?: string }).code = errorCode;
  return error;
}

function normalizeSyncError(error: unknown) {
  const source = error as { code?: string; message?: string };
  return normalizeText(source?.code || source?.message || error || 'control_plane_sync_failed');
}

function schedulableAccountCount(summary: { bySchedulableStatus?: Record<string, number> }) {
  return Math.max(0, Number(summary.bySchedulableStatus?.schedulable) || 0);
}

type ActiveControlPlaneProfileSuccessPatch = Partial<Pick<
  ControlPlaneProfile,
  | 'nodes'
  | 'nodeCount'
  | 'accountCount'
  | 'activeAccountCount'
  | 'schedulableAccountCount'
  | 'sessionCount'
  | 'lastNodeSyncAt'
  | 'lastAccountsSyncAt'
  | 'lastSessionsSyncAt'
>>;

function resolveActiveControlPlaneRequest() {
  const context = resolveStoredActiveControlPlaneContext();
  const profile = requireActiveControlPlaneProfile(context);
  return { context, profile };
}

async function runActiveControlPlaneRequest<T>(
  handler: (profile: ControlPlaneProfile, context: ActiveControlPlaneContext) => Promise<T>
): Promise<T> {
  const { context, profile } = resolveActiveControlPlaneRequest();
  try {
    return await handler(profile, context);
  } catch (error) {
    markActiveControlPlaneProfileDegraded(profile, error);
    throw error;
  }
}

function saveActiveControlPlaneProfileSuccess(
  profile: ControlPlaneProfile,
  patch: ActiveControlPlaneProfileSuccessPatch = {}
) {
  return saveControlPlaneProfile({
    id: profile.id,
    name: profile.name,
    stableServerId: profile.stableServerId,
    endpoint: profile.endpoint,
    routes: profile.routes,
    activeRouteId: profile.activeRouteId,
    descriptor: profile.descriptor,
    state: 'ready',
    managementKey: profile.managementKey,
    managementKeyConfigured: profile.managementKeyConfigured,
    lastError: '',
    ...patch
  });
}

function withActiveControlPlaneMetadata<T extends Record<string, unknown>>(
  profile: ControlPlaneProfile,
  context: ActiveControlPlaneContext,
  payload: T
) {
  return {
    ...payload,
    activeProfileId: profile.id,
    activeProfileSource: context.source
  };
}

export function getActiveControlPlaneUnavailableText(
  input: ActiveControlPlaneContext | ActiveControlPlaneUnavailableReason
) {
  const reason = typeof input === 'string' ? input : input.reason;
  if (reason === 'missing') return '未选择 Server';
  if (reason === 'degraded') return '当前 Server 连接异常';
  if (reason === 'offline') return '当前 Server 离线';
  if (reason === 'missing-key') return '当前 Server 缺少 Management Key';
  return '';
}

function createActiveControlPlaneContext(resolution: ActiveControlPlaneResolution): ActiveControlPlaneContext {
  const reason = getUnavailableReason(resolution.profile);
  return {
    ...resolution,
    ready: reason === 'ready',
    reason
  };
}

export function resolveActiveControlPlaneContext(
  profiles?: ControlPlaneProfile[],
  profileId?: string
): ActiveControlPlaneContext {
  const sourceProfiles = Array.isArray(profiles) ? profiles : listControlPlaneProfiles();
  const resolution = profileId === undefined
    ? resolveCurrentControlPlaneProfile(sourceProfiles, getActiveControlPlaneProfileId())
    : resolveActiveControlPlaneProfile(sourceProfiles, profileId);
  return createActiveControlPlaneContext(resolution);
}

export function resolveStoredActiveControlPlaneContext(
  profiles = listControlPlaneProfiles(),
  storedProfileId = getActiveControlPlaneProfileId()
): ActiveControlPlaneContext {
  return createActiveControlPlaneContext(resolveCurrentControlPlaneProfile(profiles, storedProfileId));
}

export function isActiveControlPlaneResultCurrent(
  result: { activeProfileId?: unknown } | null | undefined,
  profiles?: ControlPlaneProfile[],
  profileId?: string
): boolean {
  const activeProfileId = normalizeText(result?.activeProfileId, 96);
  if (!activeProfileId) return false;
  const sourceProfiles = Array.isArray(profiles) ? profiles : listControlPlaneProfiles();
  const resolution = profileId === undefined
    ? resolveCurrentControlPlaneProfile(sourceProfiles, getActiveControlPlaneProfileId())
    : resolveActiveControlPlaneProfile(sourceProfiles, profileId);
  return resolution.profileId === activeProfileId;
}

export function requireActiveControlPlaneProfile(
  context = resolveStoredActiveControlPlaneContext()
): ControlPlaneProfile {
  if (context.profile && context.ready) {
    return context.profile;
  }
  throw createActiveControlPlaneError(context.reason);
}

export function markActiveControlPlaneProfileDegraded(
  profile: ControlPlaneProfile,
  error: unknown
): ControlPlaneProfile {
  return saveControlPlaneProfile({
    id: profile.id,
    name: profile.name,
    stableServerId: profile.stableServerId,
    endpoint: profile.endpoint,
    routes: profile.routes,
    activeRouteId: profile.activeRouteId,
    descriptor: profile.descriptor,
    state: 'degraded',
    managementKey: profile.managementKey,
    managementKeyConfigured: profile.managementKeyConfigured,
    lastError: normalizeSyncError(error)
  });
}

export async function refreshActiveControlPlaneDeviceState(options: {
  timeoutMs?: number;
  fetchImpl?: typeof fetch;
} = {}) {
  return runActiveControlPlaneRequest(async (profile, context) => {
    // 同一事实：返回值是 profile 本身，不是 { profile } 包装。
    const snapshot = await refreshControlPlaneDeviceState(profile, options);
    return {
      ...snapshot,
      activeProfileId: snapshot.id,
      activeProfileSource: context.source
    };
  });
}

export async function readActiveControlPlaneDeviceNodes(options: {
  timeoutMs?: number;
  fetchImpl?: typeof fetch;
} = {}) {
  return runActiveControlPlaneRequest(async (profile, context) => {
    const nodes = await fetchControlPlaneDeviceNodes(profile, options);
    const nextProfile = saveActiveControlPlaneProfileSuccess(profile, {
      nodes,
      nodeCount: nodes.length,
      lastNodeSyncAt: Date.now()
    });
    return withActiveControlPlaneMetadata(nextProfile, context, {
      profile: nextProfile,
      nodes
    });
  });
}

export async function readActiveControlPlaneDeviceAccounts(options: {
  timeoutMs?: number;
  fetchImpl?: typeof fetch;
} = {}) {
  return runActiveControlPlaneRequest(async (profile, context) => {
    const accounts = await fetchControlPlaneDeviceAccounts(profile, options);
    const nextProfile = saveActiveControlPlaneProfileSuccess(profile, {
      accountCount: accounts.summary.total,
      activeAccountCount: accounts.summary.active,
      schedulableAccountCount: schedulableAccountCount(accounts.summary),
      lastAccountsSyncAt: Date.now()
    });
    return withActiveControlPlaneMetadata(nextProfile, context, {
      profile: nextProfile,
      accounts: accounts.accounts,
      accountSummary: accounts.summary
    });
  });
}

export async function readActiveControlPlaneDeviceSessions(options: {
  timeoutMs?: number;
  fetchImpl?: typeof fetch;
} = {}) {
  return runActiveControlPlaneRequest(async (profile, context) => {
    const sessions = await fetchControlPlaneDeviceSessions(profile, options);
    const nextProfile = saveActiveControlPlaneProfileSuccess(profile, {
      sessionCount: sessions.summary.total,
      lastSessionsSyncAt: Date.now()
    });
    return withActiveControlPlaneMetadata(nextProfile, context, {
      profile: nextProfile,
      sessions: sessions.sessions,
      sessionSummary: sessions.summary
    });
  });
}

export async function readActiveControlPlaneDeviceSessionMessages(sessionRef: string, options: {
  limit?: number;
  timeoutMs?: number;
  fetchImpl?: typeof fetch;
} = {}) {
  return runActiveControlPlaneRequest(async (profile, context) => {
    const messages = await fetchControlPlaneDeviceSessionMessages(profile, sessionRef, options);
    const nextProfile = saveActiveControlPlaneProfileSuccess(profile, {
      lastSessionsSyncAt: Date.now(),
    });
    return withActiveControlPlaneMetadata(nextProfile, context, {
      profile: nextProfile,
      session: messages.session,
      messages: messages.messages,
      messageSummary: messages.summary
    });
  });
}

export async function readActiveControlPlaneDeviceNodeSessions(nodeId: string, options: {
  limit?: number;
  timeoutMs?: number;
  fetchImpl?: typeof fetch;
} = {}) {
  return runActiveControlPlaneRequest(async (profile, context) => {
    const sessions = await fetchControlPlaneDeviceNodeSessions(profile, nodeId, options);
    const nextProfile = saveActiveControlPlaneProfileSuccess(profile, {
      lastSessionsSyncAt: Date.now(),
    });
    return withActiveControlPlaneMetadata(nextProfile, context, {
      profile: nextProfile,
      nodeId: sessions.nodeId,
      sessions: sessions.sessions,
      sessionSummary: sessions.summary
    });
  });
}

export async function readActiveControlPlaneDeviceNodeSessionMessages(nodeId: string, sessionRef: string, options: {
  limit?: number;
  timeoutMs?: number;
  fetchImpl?: typeof fetch;
} = {}) {
  return runActiveControlPlaneRequest(async (profile, context) => {
    const messages = await fetchControlPlaneDeviceNodeSessionMessages(profile, nodeId, sessionRef, options);
    const nextProfile = saveActiveControlPlaneProfileSuccess(profile, {
      lastSessionsSyncAt: Date.now(),
    });
    return withActiveControlPlaneMetadata(nextProfile, context, {
      profile: nextProfile,
      nodeId: messages.nodeId,
      session: messages.session,
      messages: messages.messages,
      messageSummary: messages.summary
    });
  });
}

export async function sendActiveControlPlaneDeviceNodeSessionInput(nodeId: string, sessionRef: string, input: string, options: {
  appendNewline?: boolean;
  promptId?: string;
  timeoutMs?: number;
  fetchImpl?: typeof fetch;
} = {}) {
  return runActiveControlPlaneRequest(async (profile, context) => {
    const result = await sendControlPlaneDeviceNodeSessionInput(profile, nodeId, sessionRef, input, options);
    const nextProfile = saveActiveControlPlaneProfileSuccess(profile, {
      lastSessionsSyncAt: Date.now(),
    });
    return withActiveControlPlaneMetadata(nextProfile, context, {
      profile: nextProfile,
      nodeId: result.nodeId,
      session: result.session,
      accepted: result.accepted,
      appendNewline: result.appendNewline,
      promptId: result.promptId
    });
  });
}

export async function readActiveControlPlaneDeviceSessionEvents(sessionRef: string, options: {
  cursor?: number;
  limit?: number;
  timeoutMs?: number;
  fetchImpl?: typeof fetch;
} = {}) {
  return runActiveControlPlaneRequest(async (profile, context) => {
    const events = await fetchControlPlaneDeviceSessionEvents(profile, sessionRef, options);
    const nextProfile = saveActiveControlPlaneProfileSuccess(profile, {
      lastSessionsSyncAt: Date.now(),
    });
    return withActiveControlPlaneMetadata(nextProfile, context, {
      profile: nextProfile,
      session: events.session,
      events: events.events,
      cursor: events.cursor,
      requiresSnapshot: events.requiresSnapshot,
      truncated: events.truncated
    });
  });
}

export function buildActiveControlPlaneDeviceSessionStreamRequest(sessionRef: string, options: {
  cursor?: number;
  limit?: number;
  intervalMs?: number;
} = {}) {
  const { context, profile } = resolveActiveControlPlaneRequest();
  return {
    ...buildControlPlaneDeviceSessionStreamRequest(profile, sessionRef, options),
    activeProfileId: profile.id,
    activeProfileSource: context.source
  };
}

export function streamActiveControlPlaneDeviceSessionEvents(sessionRef: string, handlers: {
  onFrame: Parameters<typeof streamControlPlaneDeviceSessionEvents>[2]['onFrame'];
}, options: {
  cursor?: number;
  limit?: number;
  intervalMs?: number;
  signal?: AbortSignal;
  fetchImpl?: ControlPlaneEventStreamFetch;
} = {}) {
  const { profile } = resolveActiveControlPlaneRequest();
  return streamControlPlaneDeviceSessionEvents(profile, sessionRef, handlers, options);
}

export function buildActiveControlPlaneDeviceNodeSessionStreamRequest(nodeId: string, sessionRef: string, options: {
  cursor?: number;
  limit?: number;
  intervalMs?: number;
} = {}) {
  const { context, profile } = resolveActiveControlPlaneRequest();
  return {
    ...buildControlPlaneDeviceNodeSessionStreamRequest(profile, nodeId, sessionRef, options),
    activeProfileId: profile.id,
    activeProfileSource: context.source
  };
}

export function streamActiveControlPlaneDeviceNodeSessionEvents(nodeId: string, sessionRef: string, handlers: {
  onFrame: Parameters<typeof streamControlPlaneDeviceNodeSessionEvents>[3]['onFrame'];
}, options: {
  cursor?: number;
  limit?: number;
  intervalMs?: number;
  signal?: AbortSignal;
  fetchImpl?: ControlPlaneEventStreamFetch;
} = {}) {
  const { profile } = resolveActiveControlPlaneRequest();
  return streamControlPlaneDeviceNodeSessionEvents(profile, nodeId, sessionRef, handlers, options);
}
