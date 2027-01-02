import { resolveWebUiManagementKey, isSameServerOrigin } from './webui-auth-transport';
import {
  getActiveControlPlaneProfileId,
  setActiveControlPlaneProfileId
} from './control-plane-selection';
import type {
  ControlPlaneDescriptor,
  ControlPlaneDeviceStatus,
  ControlPlaneNodeSummary,
  ControlPlaneProfileBroker,
  ControlPlaneProfileConnectionMode,
  ControlPlaneProfileState,
  ControlPlaneProfile,
  ControlPlaneServerInfo,
  ServerAuthorizationState,
  ServerRoute
} from '@/types';
import type {
  ControlPlaneEventStreamFetch,
  ControlPlaneEventStreamRequest
} from './control-plane-api-client';
import {
  consumeControlPlaneEventStream,
  createControlPlaneApiClient,
  normalizeControlPlaneEndpoint
} from './control-plane-api-client';
import {
  mergeServerRoutes,
  migrateLegacyServerRoutes,
  normalizeStableServerId,
  selectServerRoute,
  stableServerIdentityFromCredential
} from './server-routes/server-route-service';

export { normalizeControlPlaneEndpoint };

import {
  getCurrentWebUiControlPlaneEndpoint,
  hasConfiguredManagementKey,
  inferProfileState,
  normalizeAnyDescriptor,
  normalizeDeviceAccounts,
  normalizeDeviceNodeSessionInput,
  normalizeDeviceNodeSessionMessages,
  normalizeDeviceNodeSessionStreamFrame,
  normalizeDeviceNodeSessions,
  normalizeDeviceNodes,
  normalizeDeviceSessionEvents,
  normalizeDeviceSessionMessages,
  normalizeDeviceSessionStreamFrame,
  normalizeDeviceSessions,
  normalizeDeviceStatus,
  logicalProfileName,
  normalizeProfile,
  normalizeProfileConnectionMode,
  normalizeProfileNodes,
  normalizeServerInfo,
  normalizeText,
  resolveControlPlaneProfileEndpointInput,
  resolveServerAuthorizationState,
  selectProfileRoute,
  stableProfileId,
} from './control-plane-profile-normalization';

export {
  CONTROL_PLANE_PROFILE_STATES,
  CONTROL_PLANE_PROFILE_CONNECTION_MODES,
  resolveControlPlaneProfileEndpointInput,
  normalizeControlPlaneProfileState,
} from './control-plane-profile-normalization';

export type {
  ControlPlaneProfileEndpointInput,
  ControlPlaneProfileEndpointResolution,
} from './control-plane-profile-normalization';


const STORAGE_KEY = 'aih:control-plane-profiles:v1';

/** 同一 AIH Server 的唯一键：host:port，loopback 别名归一。 */
export function serverEndpointKey(endpoint: string): string {
  try {
    const parsed = new URL(String(endpoint || '').trim());
    let host = parsed.hostname.toLowerCase();
    if (host === 'localhost' || host === '::1' || host === '[::1]') host = '127.0.0.1';
    host = host.replace(/^\[|\]$/g, '');
    const port = parsed.port || (parsed.protocol === 'https:' ? '443' : '80');
    return `${host}:${port}`;
  } catch (_error) {
    return String(endpoint || '').trim().toLowerCase();
  }
}
function isLearnedServerIdentity(value: string) {
  return /^node-/u.test(value);
}

/** 同一 Management Key 下已探测到真实节点身份时，让同一台机器的其他通道复用该身份。 */
function reconcileLogicalServerIdentities(profiles: ControlPlaneProfile[]): ControlPlaneProfile[] {
  const learnedByKey = new Map<string, string>();
  profiles.forEach((profile) => {
    const key = normalizeText(profile.managementKey, 4096);
    if (key && isLearnedServerIdentity(profile.stableServerId) && !learnedByKey.has(key)) {
      learnedByKey.set(key, profile.stableServerId);
    }
  });
  if (learnedByKey.size === 0) return profiles;
  let changed = false;
  const next = profiles.map((profile) => {
    const key = normalizeText(profile.managementKey, 4096);
    const learned = key ? learnedByKey.get(key) : '';
    if (!learned || profile.stableServerId === learned || isLearnedServerIdentity(profile.stableServerId)) {
      return profile;
    }
    changed = true;
    return { ...profile, stableServerId: learned };
  });
  return changed ? next : profiles;
}

export const CONTROL_PLANE_PROFILES_CHANGED_EVENT = 'aih:control-plane-profiles-changed';
const SHARED_PROFILE_API_PATH = '/v0/webui/control-plane/profiles';

// 共享 profile 同步是裸 fetch，必须显式携带当前 Server 的 Management Key。
function sharedProfileAuthHeaders(): Record<string, string> {
  const managementKey = resolveWebUiManagementKey();
  return managementKey ? { authorization: `Bearer ${managementKey}` } : {};
}
const DEFAULT_DEVICE_REQUEST_TIMEOUT_MS = 10000;
const CURRENT_CONTROL_PLANE_PROFILE_NAME = '当前 Server';

interface StorageLike {
  getItem: (key: string) => string | null;
  setItem: (key: string, value: string) => void;
  removeItem: (key: string) => void;
}

interface SharedControlPlaneProfilesResponse {
  ok?: boolean;
  profiles?: unknown;
  profile?: unknown;
  activeProfileId?: unknown;
}

export interface ControlPlaneProfilesChangeDetail {
  profileIds: string[];
  previousProfileIds: string[];
}



function getStorage(): StorageLike | null {
  if (typeof window === 'undefined') return null;
  return window.localStorage || null;
}

function getEventTarget(): EventTarget | null {
  if (typeof window === 'undefined') return null;
  if (typeof window.addEventListener !== 'function' || typeof window.dispatchEvent !== 'function') return null;
  return window;
}

function getSharedProfileFetch(): typeof fetch | null {
  if (typeof window === 'undefined') return null;
  const fetcher = (window as Window & { fetch?: typeof fetch }).fetch;
  return typeof fetcher === 'function' ? fetcher.bind(window) : null;
}


/**
 * 合并同一台逻辑 Server 的多条通道记录为一个 profile：
 * 路由（通道）进入 routes，只保留一个稳定身份、一份凭据和一个当前通道。
 */
function mergeLogicalServerProfiles(
  left: ControlPlaneProfile | null,
  right: ControlPlaneProfile | null
): ControlPlaneProfile | null {
  if (!left) return right;
  if (!right) return left;
  const preferred = chooseProfileForMerge(left, right) || right;
  const secondary = preferred === left ? right : left;
  const routes = mergeServerRoutes(left.routes, right.routes);
  const activeRoute = selectProfileRoute(
    routes,
    preferred.activeRouteId,
    preferred.endpoint
  );
  const managementKey = preferred.managementKey || secondary.managementKey;
  const managementKeyConfigured = Boolean(
    preferred.managementKeyConfigured
      || secondary.managementKeyConfigured
      || managementKey
  );
  const preferredBase = logicalProfileName(preferred.name);
  const mergedChannels = routes.length > Math.max(left.routes.length, right.routes.length);
  const mergingDistinctChannels = preferred.name !== secondary.name || mergedChannels;
  const mergedName = mergingDistinctChannels && preferredBase
    ? preferredBase
    : preferred.name;
  return {
    ...secondary,
    ...preferred,
    name: mergedName || preferred.name || secondary.name,
    stableServerId: isLearnedServerIdentity(preferred.stableServerId)
      ? preferred.stableServerId
      : isLearnedServerIdentity(secondary.stableServerId)
        ? secondary.stableServerId
        : preferred.stableServerId || secondary.stableServerId,
    endpoint: activeRoute?.endpoint || preferred.endpoint,
    routes,
    activeRouteId: activeRoute?.id || '',
    managementKey,
    managementKeyConfigured,
    authorizationState: resolveServerAuthorizationState(managementKeyConfigured),
    createdAt: Math.min(left.createdAt || right.createdAt, right.createdAt || left.createdAt),
    updatedAt: Math.max(left.updatedAt, right.updatedAt)
  };
}

function mergeProfilesByServerWithRemap(profiles: ControlPlaneProfile[]): {
  profiles: ControlPlaneProfile[];
  idRemap: Map<string, string>;
} {
  const byServer = new Map<string, { profile: ControlPlaneProfile; ids: Set<string> }>();
  profiles.forEach((profile) => {
    const key = profile.stableServerId || serverEndpointKey(profile.endpoint);
    const entry = byServer.get(key);
    if (!entry) {
      byServer.set(key, { profile, ids: new Set([profile.id]) });
      return;
    }
    const merged = mergeLogicalServerProfiles(entry.profile, profile);
    if (!merged) return;
    entry.profile = merged;
    entry.ids.add(profile.id);
    const nextKey = merged.stableServerId || key;
    if (nextKey !== key) {
      byServer.delete(key);
      byServer.set(nextKey, entry);
    }
  });
  const idRemap = new Map<string, string>();
  const merged = Array.from(byServer.values()).map(({ profile, ids }) => {
    ids.forEach((id) => idRemap.set(id, profile.id));
    idRemap.set(profile.id, profile.id);
    return profile;
  });
  return { profiles: merged, idRemap };
}

/** 旧 profile 合并后把本地当前选择跟随到代表 profile，避免当前 Server 意外回退。 */
function applyActiveProfileRemap(idRemap: Map<string, string>) {
  if (idRemap.size === 0) return;
  const current = getActiveControlPlaneProfileId();
  const mapped = current ? idRemap.get(current) : '';
  if (mapped && mapped !== current) {
    setActiveControlPlaneProfileId(mapped);
  }
}

function readProfiles(storage = getStorage()): ControlPlaneProfile[] {
  if (!storage) return [];
  try {
    const parsed = JSON.parse(storage.getItem(STORAGE_KEY) || '[]');
    const source = Array.isArray(parsed) ? parsed : [];
    const normalizedProfiles = reconcileLogicalServerIdentities(
      source
        .map(normalizeProfile)
        .filter((item): item is ControlPlaneProfile => Boolean(item))
    );
    const merged = mergeProfilesByServerWithRemap(normalizedProfiles);
    applyActiveProfileRemap(merged.idRemap);
    const profiles = merged.profiles
      .sort((left, right) => right.updatedAt - left.updatedAt || left.name.localeCompare(right.name));
    const normalized = JSON.stringify(profiles);
    if (normalized !== JSON.stringify(source)) {
      if (profiles.length > 0) storage.setItem(STORAGE_KEY, normalized);
      else storage.removeItem(STORAGE_KEY);
    }
    return profiles;
  } catch (_error) {
    return [];
  }
}

function isReadyProfileCandidate(profile: ControlPlaneProfile | null | undefined) {
  return Boolean(
    profile
      && profile.state === 'ready'
      && hasConfiguredManagementKey(profile)
  );
}

export function isAutoCurrentControlPlaneProfile(profile: ControlPlaneProfile | null | undefined) {
  const currentEndpoint = getCurrentWebUiControlPlaneEndpoint();
  return Boolean(
    profile
      && currentEndpoint
      && profile.endpoint === currentEndpoint
      && profile.name === CURRENT_CONTROL_PLANE_PROFILE_NAME
      && !hasConfiguredManagementKey(profile)
  );
}

function chooseProfileForMerge(left: ControlPlaneProfile | null, right: ControlPlaneProfile | null) {
  if (!left) return right;
  if (!right) return left;
  const leftReady = isReadyProfileCandidate(left);
  const rightReady = isReadyProfileCandidate(right);
  if (rightReady && !leftReady) return right;
  if (leftReady && !rightReady) return left;
  return right.updatedAt >= left.updatedAt ? right : left;
}

function mergeControlPlaneProfiles(
  localProfiles: ControlPlaneProfile[],
  sharedProfiles: ControlPlaneProfile[]
): ControlPlaneProfile[] {
  const reconciled = reconcileLogicalServerIdentities([...localProfiles, ...sharedProfiles]);
  const locals = reconciled.slice(0, localProfiles.length);
  const shareds = reconciled.slice(localProfiles.length);
  const byServer = new Map<string, ControlPlaneProfile>();
  const findExistingKey = (profile: ControlPlaneProfile): string => {
    if (profile.stableServerId && byServer.has(profile.stableServerId)) return profile.stableServerId;
    const endpointKey = serverEndpointKey(profile.endpoint);
    for (const [key, candidate] of byServer) {
      if (
        candidate.stableServerId === profile.stableServerId
        || serverEndpointKey(candidate.endpoint) === endpointKey
        || candidate.routes.some((route) => route.endpoint === profile.endpoint)
        || profile.routes.some((route) => route.endpoint === candidate.endpoint)
      ) {
        return key;
      }
    }
    return '';
  };
  const mergeProfile = (profile: ControlPlaneProfile, preferSharedKey: boolean) => {
    const existingKey = findExistingKey(profile);
    const existing = existingKey ? byServer.get(existingKey) || null : null;
    if (existingKey) byServer.delete(existingKey);
    const merged = mergeLogicalServerProfiles(existing, profile);
    if (!merged) return;
    if (preferSharedKey && profile.managementKey) {
      merged.managementKey = profile.managementKey;
      merged.managementKeyConfigured = true;
      merged.authorizationState = resolveServerAuthorizationState(true);
      if (profile.state === 'ready') {
        merged.state = 'ready';
        merged.lastError = '';
      }
    }
    if (preferSharedKey) {
      // 共享库对“已保存通道”是权威：本地镜像里多出来的通道（例如在服务端
      // 已删除的离线兜底地址）必须随共享库消失，否则会被并集合并回来。
      const sharedRoutes = profile.routes || [];
      if (sharedRoutes.length > 0) {
        const activeRoute = selectProfileRoute(sharedRoutes, profile.activeRouteId || merged.activeRouteId, profile.endpoint);
        merged.routes = sharedRoutes;
        merged.activeRouteId = activeRoute?.id || '';
        merged.endpoint = activeRoute?.endpoint || profile.endpoint || merged.endpoint;
      }
    }
    byServer.set(merged.stableServerId || serverEndpointKey(merged.endpoint), merged);
  };
  locals.forEach((profile) => mergeProfile(profile, false));
  shareds.forEach((profile) => mergeProfile(profile, true));
  const sharedEndpoints = new Set<string>();
  shareds.forEach((profile) => {
    sharedEndpoints.add(serverEndpointKey(profile.endpoint));
    profile.routes.forEach((route) => sharedEndpoints.add(serverEndpointKey(route.endpoint)));
  });
  const merged = Array.from(byServer.values()).filter((profile) => (
    sharedEndpoints.size === 0
      || sharedEndpoints.has(serverEndpointKey(profile.endpoint))
      || profile.routes.some((route) => sharedEndpoints.has(serverEndpointKey(route.endpoint)))
      || isAutoCurrentControlPlaneProfile(profile)
  ));
  const currentEndpoint = getCurrentWebUiControlPlaneEndpoint();
  const hasReadyProfile = merged.some(isReadyProfileCandidate);
  return merged
    .filter((profile) => {
      if (!hasReadyProfile || !currentEndpoint) return true;
      if (profile.endpoint !== currentEndpoint) return true;
      // 只剔除 keyless 的「当前 Server」占位 profile；带 Management Key 的已配置
      // profile 即使处于 offline/degraded（冷启动遗留快照）也必须保留——否则
      // 共享同步会剥掉本地 Key，gate 把已配置客户端误踢回 /server-setup。
      return isReadyProfileCandidate(profile) || hasConfiguredManagementKey(profile);
    })
    .sort((left, right) => right.updatedAt - left.updatedAt || left.name.localeCompare(right.name));
}

// The Go store persists the logical server with its route list and active route.
function sharedProfileSnapshot(profile: ControlPlaneProfile) {
  return JSON.stringify(profile);
}

function normalizeSharedProfilesPayload(payload: SharedControlPlaneProfilesResponse) {
  const profiles: ControlPlaneProfile[] = [];
  const saved = new Map<string, string>();
  for (const raw of Array.isArray(payload.profiles) ? payload.profiles : []) {
    const profile = normalizeProfile(raw);
    if (!profile) continue;
    profiles.push(profile);
    // Snapshot before merging. Keep writeback for legacy servers that cannot
    // report key rotation and for migrations (e.g. /ui URLs or broker routes).
    if (raw.managementKeyOverridden === false
      && raw.endpoint === profile.endpoint && raw.connectionMode === profile.connectionMode) {
      saved.set(profile.id, sharedProfileSnapshot(profile));
    }
  }
  const activeProfileId = normalizeText(payload.activeProfileId, 96);
  return { profiles, activeProfileId, saved };
}

async function readSharedControlPlaneProfiles(options: { fetchImpl?: typeof fetch } = {}) {
  const fetcher = options.fetchImpl || getSharedProfileFetch();
  if (!fetcher || !resolveWebUiManagementKey()) return normalizeSharedProfilesPayload({});
  const response = await fetcher(SHARED_PROFILE_API_PATH, {
    method: 'GET',
    headers: { accept: 'application/json', ...sharedProfileAuthHeaders() },
    credentials: 'same-origin'
  });
  if (!response.ok) {
    throw new Error(`shared_control_plane_profiles_http_${response.status}`);
  }
  return normalizeSharedProfilesPayload(await response.json() as SharedControlPlaneProfilesResponse);
}

function persistSharedControlPlaneProfileRequest(
  profile: ControlPlaneProfile,
  options: { active?: boolean; fetchImpl?: typeof fetch } = {}
) {
  const fetcher = options.fetchImpl || getSharedProfileFetch();
  if (!fetcher || !profile || !resolveWebUiManagementKey()) return null;
  if (isAutoCurrentControlPlaneProfile(profile)) return null;
  return fetcher(SHARED_PROFILE_API_PATH, {
    method: 'POST',
    headers: {
      accept: 'application/json',
      'content-type': 'application/json',
      ...sharedProfileAuthHeaders()
    },
    credentials: 'same-origin',
    body: JSON.stringify({
      profile,
      active: options.active === true
    })
  });
}

function persistSharedControlPlaneProfile(
  profile: ControlPlaneProfile,
  options: { active?: boolean; fetchImpl?: typeof fetch } = {}
) {
  persistSharedControlPlaneProfileRequest(profile, options)?.catch(() => {});
}

/**
 * 删除一个已保存通道（Server 地址/备用路径）。
 *
 * 保存 profile 时通道只会合并、不会删除，所以离线兜底地址会永久残留；
 * 这里先在共享库删掉该通道，再从本地镜像去掉，避免同步时被合并回来。
 */
export async function removeControlPlaneRoute(
  profileId: string,
  routeId: string,
  options: { fetchImpl?: typeof fetch } = {}
): Promise<{ ok: boolean }> {
  const id = normalizeText(profileId, 96);
  const route = normalizeText(routeId, 96);
  if (!id || !route) return { ok: false };
  const fetcher = options.fetchImpl || getSharedProfileFetch();
  if (fetcher && resolveWebUiManagementKey()) {
    const response = await fetcher(
      `${SHARED_PROFILE_API_PATH}/${encodeURIComponent(id)}/routes/${encodeURIComponent(route)}`,
      {
        method: 'DELETE',
        headers: { accept: 'application/json', ...sharedProfileAuthHeaders() },
        credentials: 'same-origin'
      }
    );
    // 404 = 共享库里已经不存在（例如刚在另一处清理过）；本地镜像仍要清掉。
    if (!response.ok && response.status !== 404) {
      throw new Error(`control_plane_route_remove_http_${response.status}`);
    }
  }
  const profiles = readProfiles();
  const next = profiles.map((profile) => {
    if (profile.id !== id) return profile;
    const remaining = (profile.routes || []).filter((item) => item.id !== route);
    if (remaining.length === (profile.routes || []).length) return profile;
    const activeRouteId = remaining.some((item) => item.id === profile.activeRouteId)
      ? profile.activeRouteId
      : (remaining[0]?.id || '');
    const endpoint = remaining.find((item) => item.id === activeRouteId)?.endpoint || profile.endpoint;
    return { ...profile, routes: remaining, activeRouteId, endpoint, updatedAt: Date.now() };
  });
  writeProfiles(next);
  return { ok: true };
}

/** 等待共享 profile 写入完成（用于刚新增通道后立即经同源代理探测该通道）。 */
export async function persistSharedControlPlaneProfileNow(
  profile: ControlPlaneProfile,
  options: { active?: boolean; fetchImpl?: typeof fetch } = {}
) {
  try {
    await persistSharedControlPlaneProfileRequest(profile, options);
  } catch (_error) {
    // 共享存储写入失败不阻塞本地操作；后续同步会重试。
  }
}

function removeSharedControlPlaneProfile(profileId: string, options: { fetchImpl?: typeof fetch } = {}) {
  const fetcher = options.fetchImpl || getSharedProfileFetch();
  const id = normalizeText(profileId, 96);
  if (!fetcher || !id || !resolveWebUiManagementKey()) return;
  fetcher(`${SHARED_PROFILE_API_PATH}/${encodeURIComponent(id)}`, {
    method: 'DELETE',
    headers: { accept: 'application/json', ...sharedProfileAuthHeaders() },
    credentials: 'same-origin'
  }).catch(() => {});
}

function findMergedProfileForSource(
  merged: ControlPlaneProfile[],
  source: ControlPlaneProfile
): ControlPlaneProfile | null {
  const sourceEndpoints = new Set([source.endpoint, ...source.routes.map((route) => route.endpoint)]);
  return merged.find((profile) => (
    profile.stableServerId === source.stableServerId
      || profile.endpoint === source.endpoint
      || profile.routes.some((route) => sourceEndpoints.has(route.endpoint))
  )) || null;
}

export async function syncSharedControlPlaneProfiles(options: { fetchImpl?: typeof fetch } = {}) {
  const shared = await readSharedControlPlaneProfiles(options);
  const local = readProfiles();
  const merged = mergeControlPlaneProfiles(local, shared.profiles);
  const activeBefore = getActiveControlPlaneProfileId();
  if (activeBefore && !merged.some((profile) => profile.id === activeBefore)) {
    const activeSource = local.find((profile) => profile.id === activeBefore)
      || shared.profiles.find((profile) => profile.id === activeBefore)
      || null;
    const activeTarget = activeSource ? findMergedProfileForSource(merged, activeSource) : null;
    if (activeTarget && activeTarget.id !== activeBefore) {
      setActiveControlPlaneProfileId(activeTarget.id);
    }
  }
  if (JSON.stringify(merged) !== JSON.stringify(local)) {
    writeProfiles(merged);
  }
  // 只回写合并/去重后的列表。用 local 会把已从共享库删除的陈旧 profile 重新复活。
  merged
    .filter((profile) => (
      isReadyProfileCandidate(profile)
        || (isLearnedServerIdentity(profile.stableServerId) && Boolean(profile.managementKey))
    ))
    .filter((profile) => shared.saved.get(profile.id) !== sharedProfileSnapshot(profile))
    .forEach((profile) => persistSharedControlPlaneProfile(profile, { fetchImpl: options.fetchImpl }));
  if (merged.some(isReadyProfileCandidate)) {
    shared.profiles
      .filter(isAutoCurrentControlPlaneProfile)
      .forEach((profile) => removeSharedControlPlaneProfile(profile.id, { fetchImpl: options.fetchImpl }));
  }
  return {
    profiles: merged,
    activeProfileId: shared.activeProfileId
  };
}

const LOCAL_BOOTSTRAP_API_PATH = '/v0/webui/control-plane/bootstrap';

export type ControlPlaneBootstrapIssue = 'unauthorized';

const CONTROL_PLANE_BOOTSTRAP_ISSUE_EVENT = 'aih:control-plane-bootstrap-issue';
let lastBootstrapIssue: ControlPlaneBootstrapIssue | null = null;

/** 最近一次本机引导失败的原因；仅用于首启页提示，不参与授权判断。 */
export function getLastControlPlaneBootstrapIssue(): ControlPlaneBootstrapIssue | null {
  return lastBootstrapIssue;
}

/** 清除首启页的授权提示（连接成功后调用）。 */
export function clearControlPlaneBootstrapIssue() {
  if (lastBootstrapIssue !== null) publishControlPlaneBootstrapIssue(null);
}

export function addControlPlaneBootstrapIssueListener(
  listener: (issue: ControlPlaneBootstrapIssue | null) => void
) {
  const target = getEventTarget();
  if (!target || typeof target.addEventListener !== 'function') return () => {};
  const handler = (event: Event) => {
    listener(((event as CustomEvent).detail as ControlPlaneBootstrapIssue | null) ?? null);
  };
  target.addEventListener(CONTROL_PLANE_BOOTSTRAP_ISSUE_EVENT, handler);
  return () => target.removeEventListener(CONTROL_PLANE_BOOTSTRAP_ISSUE_EVENT, handler);
}

function publishControlPlaneBootstrapIssue(issue: ControlPlaneBootstrapIssue | null) {
  lastBootstrapIssue = issue;
  const target = getEventTarget();
  if (!target || typeof target.dispatchEvent !== 'function') return;
  target.dispatchEvent(new CustomEvent(CONTROL_PLANE_BOOTSTRAP_ISSUE_EVENT, { detail: issue }));
}

/**
 * bootstrapLocalControlPlaneProfile 在「当前 origin 没有可用 Key」时向本机服务取回
 * 本机 profile（endpoint + 当前 Management Key）。
 *
 * 为什么需要它：共享 profile 同步本身要带 Key，Key 又只存在当前 origin 的 localStorage。
 * 浏览器/PWA 清掉站点存储后，客户端就再也读不到服务端已经存着的 profile，页面永远停在
 * 「未连接」。服务端只对 loopback 页面开放这个入口（见 webui-auth-gate 的窄口规则），
 * 局域网/远端客户端仍然必须自带 Key。
 */
export async function bootstrapLocalControlPlaneProfile(
  options: { fetchImpl?: typeof fetch } = {}
): Promise<ControlPlaneProfile | null> {
  if (typeof window === 'undefined') return null;
  // 已有可用 Key 说明 profile 正常，不覆盖用户当前选择。
  if (resolveWebUiManagementKey()) return null;
  const fetcher = options.fetchImpl || getSharedProfileFetch();
  if (!fetcher) return null;
  // 首次渲染在等这一步：服务不可达时必须很快放弃，不能把页面卡住。
  const controller = typeof AbortController === 'function' ? new AbortController() : null;
  const timer = controller ? setTimeout(() => controller.abort(), 1500) : null;
  try {
    const response = await fetcher(LOCAL_BOOTSTRAP_API_PATH, {
      method: 'GET',
      headers: { accept: 'application/json' },
      credentials: 'same-origin',
      ...(controller ? { signal: controller.signal } : {})
    });
    if (response.status === 401) {
      // 非 loopback 页面必须自带 Management Key；401 说明浏览器侧 Key 缺失或已过期。
      publishControlPlaneBootstrapIssue('unauthorized');
      return null;
    }
    if (!response.ok) return null;
    const payload = await response.json() as SharedControlPlaneProfilesResponse;
    if (!payload || payload.ok !== true) return null;
    const profile = normalizeProfile(payload.profile);
    if (!profile || !profile.managementKey) return null;
    // 只接受与当前页面同源的 profile（localhost / 127.0.0.1 视为同源）。
    if (!isSameServerOrigin(profile.endpoint, window.location.origin)) return null;
    publishControlPlaneBootstrapIssue(null);
    return saveControlPlaneProfile(profile);
  } catch (_error) {
    return null;
  } finally {
    if (timer) clearTimeout(timer);
  }
}

function parseProfileIdsFromStorageValue(value: string | null): string[] {
  try {
    const parsed = JSON.parse(value || '[]');
    return (Array.isArray(parsed) ? parsed : [])
      .map((item) => normalizeText((item as { id?: unknown })?.id, 96))
      .filter(Boolean);
  } catch (_error) {
    return [];
  }
}

function createControlPlaneProfilesChangeEvent(detail: ControlPlaneProfilesChangeDetail) {
  if (typeof CustomEvent === 'function') {
    return new CustomEvent<ControlPlaneProfilesChangeDetail>(CONTROL_PLANE_PROFILES_CHANGED_EVENT, { detail });
  }
  const event = new Event(CONTROL_PLANE_PROFILES_CHANGED_EVENT);
  Object.defineProperty(event, 'detail', {
    value: detail,
    enumerable: true
  });
  return event as CustomEvent<ControlPlaneProfilesChangeDetail>;
}

function emitControlPlaneProfilesChange(
  detail: ControlPlaneProfilesChangeDetail,
  eventTarget = getEventTarget()
) {
  if (!eventTarget || typeof eventTarget.dispatchEvent !== 'function') return;
  eventTarget.dispatchEvent(createControlPlaneProfilesChangeEvent(detail));
}

export function addControlPlaneProfilesChangeListener(
  listener: (detail: ControlPlaneProfilesChangeDetail) => void,
  eventTarget = getEventTarget()
) {
  if (!eventTarget || typeof eventTarget.addEventListener !== 'function'
    || typeof eventTarget.removeEventListener !== 'function') return () => {};
  const handler = (event: Event) => {
    const detail = (event as CustomEvent<ControlPlaneProfilesChangeDetail>).detail || {
      profileIds: [],
      previousProfileIds: []
    };
    listener({
      profileIds: Array.isArray(detail.profileIds)
        ? detail.profileIds.map((id) => normalizeText(id, 96)).filter(Boolean)
        : [],
      previousProfileIds: Array.isArray(detail.previousProfileIds)
        ? detail.previousProfileIds.map((id) => normalizeText(id, 96)).filter(Boolean)
        : []
    });
  };
  const storageHandler = (event: Event) => {
    const storageEvent = event as StorageEvent;
    if (storageEvent.key !== STORAGE_KEY) return;
    listener({
      profileIds: parseProfileIdsFromStorageValue(storageEvent.newValue),
      previousProfileIds: parseProfileIdsFromStorageValue(storageEvent.oldValue)
    });
  };
  eventTarget.addEventListener(CONTROL_PLANE_PROFILES_CHANGED_EVENT, handler);
  eventTarget.addEventListener('storage', storageHandler);
  return () => {
    eventTarget.removeEventListener(CONTROL_PLANE_PROFILES_CHANGED_EVENT, handler);
    eventTarget.removeEventListener('storage', storageHandler);
  };
}

function writeProfiles(profiles: ControlPlaneProfile[], storage = getStorage(), eventTarget = getEventTarget()) {
  if (!storage) return;
  const previousProfileIds = parseProfileIdsFromStorageValue(storage.getItem(STORAGE_KEY));
  if (profiles.length === 0) {
    storage.removeItem(STORAGE_KEY);
    emitControlPlaneProfilesChange({ profileIds: [], previousProfileIds }, eventTarget);
    return;
  }
  storage.setItem(STORAGE_KEY, JSON.stringify(profiles));
  emitControlPlaneProfilesChange({
    profileIds: profiles.map((profile) => profile.id),
    previousProfileIds
  }, eventTarget);
}

/** A remote rotation already updated the proxy's profile. Do not re-publish
 * a stale profile snapshot or change the selected/default Server here. */
export function replaceProfileCredential(expected: ControlPlaneProfile, replacement: string) {
  const profiles = readProfiles();
  const index = profiles.findIndex(item => item.id === expected.id && item.endpoint === expected.endpoint);
  if (index < 0) throw new Error('Server 连接已变更');
  const current = profiles[index];
  if (current.managementKey === replacement) return current;
  if (current.managementKey !== expected.managementKey) throw new Error('Server 凭据已变更');
  const next = { ...current, managementKey: replacement, managementKeyConfigured: true, updatedAt: Date.now() };
  profiles[index] = next;
  writeProfiles(profiles);
  return next;
}

export function listControlPlaneProfiles(): ControlPlaneProfile[] {
  ensureCurrentControlPlaneProfile();
  return readProfiles();
}

export function ensureCurrentControlPlaneProfile(): ControlPlaneProfile | null {
  const endpoint = getCurrentWebUiControlPlaneEndpoint();
  if (!endpoint) return null;
  const profiles = readProfiles();
  const existing = profiles.find((profile) => profile.endpoint === endpoint) || null;
  if (existing) return existing;
  if (profiles.some(isReadyProfileCandidate)) return null;
  return saveControlPlaneProfile({
    name: CURRENT_CONTROL_PLANE_PROFILE_NAME,
    endpoint,
    state: 'offline',
    lastError: ''
  });
}

export function isControlPlaneProfileReady(profile: Pick<
  ControlPlaneProfile,
  'state' | 'managementKey' | 'managementKeyConfigured'
> | null) {
  return Boolean(
    profile
      && profile.state === 'ready'
      && hasConfiguredManagementKey(profile)
  );
}

export function isControlPlaneProfileRefreshable(profile: Pick<
  ControlPlaneProfile,
  'managementKey' | 'managementKeyConfigured'
> | null) {
  return hasConfiguredManagementKey(profile);
}

export function isControlPlaneManagementKeyConfigured(profile: Pick<
  ControlPlaneProfile,
  'managementKey' | 'managementKeyConfigured'
> | null) {
  return hasConfiguredManagementKey(profile);
}

export interface ControlPlaneProfileNodeSummary {
  total: number;
  cached: number;
  online: number;
  offline: number;
  unknown: number;
  disabled: number;
  dataPlaneTransports: number;
  bootstrapTransports: number;
  underlayTransports: number;
  lastSeenAt: number;
  transportKinds: string[];
}

function maxTimestamp(...values: unknown[]): number {
  return values.reduce<number>((max, value) => {
    const timestamp = Math.max(0, Number(value) || 0);
    return timestamp > max ? timestamp : max;
  }, 0);
}

function addTransportKind(kinds: Set<string>, value: unknown) {
  const kind = normalizeText(value, 64);
  if (kind) kinds.add(kind);
}

export function summarizeControlPlaneProfileNodes(
  profile: Pick<ControlPlaneProfile, 'nodes' | 'nodeCount'> | null
): ControlPlaneProfileNodeSummary {
  const nodes = Array.isArray(profile?.nodes) ? profile.nodes : [];
  const transportKinds = new Set<string>();
  const summary = nodes.reduce<ControlPlaneProfileNodeSummary>((next, node) => {
    const status = node.connection?.status || 'unknown';
    if (status === 'online') next.online += 1;
    else if (status === 'offline') next.offline += 1;
    else next.unknown += 1;
    if (node.disabled) next.disabled += 1;
    addTransportKind(transportKinds, node.connection?.transportKind);
    (node.preferredTransports || []).forEach((kind) => addTransportKind(transportKinds, kind));
    (node.transports || []).forEach((transport) => {
      addTransportKind(transportKinds, transport.kind);
      if (transport.routeRole === 'bootstrap') next.bootstrapTransports += 1;
      else if (transport.routeRole === 'underlay') next.underlayTransports += 1;
      else next.dataPlaneTransports += 1;
      next.lastSeenAt = maxTimestamp(next.lastSeenAt, transport.updatedAt, transport.createdAt);
    });
    next.lastSeenAt = maxTimestamp(next.lastSeenAt, node.lastSeenAt, node.connection?.lastSeenAt);
    return next;
  }, {
    total: 0,
    cached: nodes.length,
    online: 0,
    offline: 0,
    unknown: 0,
    disabled: 0,
    dataPlaneTransports: 0,
    bootstrapTransports: 0,
    underlayTransports: 0,
    lastSeenAt: 0,
    transportKinds: []
  });
  summary.total = Math.max(nodes.length, Math.max(0, Number(profile?.nodeCount) || 0));
  summary.unknown += Math.max(0, summary.total - nodes.length);
  summary.transportKinds = Array.from(transportKinds).sort();
  return summary;
}

export function summarizeControlPlaneProfiles(profiles: ControlPlaneProfile[] = []) {
  return (Array.isArray(profiles) ? profiles : []).reduce((summary, profile) => {
    summary.total += 1;
    if (isControlPlaneProfileReady(profile)) summary.ready += 1;
    if (profile.state === 'degraded') summary.degraded += 1;
    if (profile.state === 'offline') summary.offline += 1;
    summary.nodes += Math.max(0, Number(profile.nodeCount) || 0);
    summary.accounts += Math.max(0, Number(profile.accountCount) || 0);
    summary.activeAccounts += Math.max(0, Number(profile.activeAccountCount) || 0);
    summary.schedulableAccounts += Math.max(0, Number(profile.schedulableAccountCount) || 0);
    summary.sessions += Math.max(0, Number(profile.sessionCount) || 0);
    return summary;
  }, {
    total: 0,
    ready: 0,
    degraded: 0,
    offline: 0,
    nodes: 0,
    accounts: 0,
    activeAccounts: 0,
    schedulableAccounts: 0,
    sessions: 0
  });
}

export type ControlPlaneClientReadinessStatus = 'ready' | 'attention' | 'blocked';

export interface ControlPlaneClientReadinessItem {
  id: 'profile-store' | 'server-switching' | 'active-server' | 'management-key' | 'node-data-plane';
  label: string;
  status: ControlPlaneClientReadinessStatus;
  detail: string;
}

function createClientReadinessItem(
  id: ControlPlaneClientReadinessItem['id'],
  label: string,
  status: ControlPlaneClientReadinessStatus,
  detail: string
): ControlPlaneClientReadinessItem {
  return { id, label, status, detail };
}

export function summarizeControlPlaneClientReadiness(
  profiles: ControlPlaneProfile[] = [],
  activeProfileId = ''
): ControlPlaneClientReadinessItem[] {
  const items = Array.isArray(profiles) ? profiles : [];
  const activeId = normalizeText(activeProfileId, 96);
  const active = items.find((profile) => profile.id === activeId) || null;
  const readyCount = items.filter((profile) => isControlPlaneProfileReady(profile)).length;
  const configuredCount = items.filter(hasConfiguredManagementKey).length;
  const nodeSummary = summarizeControlPlaneProfileNodes(active);

  return [
    createClientReadinessItem(
      'profile-store',
      '本地服务器簿',
      items.length > 0 ? 'ready' : 'blocked',
      items.length > 0
        ? `已保存 ${items.length} 个 Server，${configuredCount} 个已配置 Key`
        : '还没有保存可切换的 Server'
    ),
    createClientReadinessItem(
      'server-switching',
      '多服务器切换',
      items.length > 1 ? 'ready' : items.length === 1 ? 'attention' : 'blocked',
      items.length > 1
        ? `${items.length} 个 server 可在当前 client 内切换`
        : items.length === 1
          ? '当前只有 1 个 server；添加第二个后可直接切换'
          : '需要先添加 Server 并配置 Management Key'
    ),
    createClientReadinessItem(
      'active-server',
      '当前服务器',
      !active ? 'blocked' : active.state === 'ready' ? 'ready' : 'attention',
      !active
        ? '未选择当前服务器'
        : active.state === 'degraded'
          ? `${active.name || active.endpoint} 同步异常`
          : active.state === 'offline'
            ? `${active.name || active.endpoint} 当前离线`
            : `${active.name || active.endpoint} 已选中`
    ),
    createClientReadinessItem(
      'management-key',
      'Management Key',
      active && hasConfiguredManagementKey(active) ? 'ready' : active ? 'attention' : 'blocked',
      active && hasConfiguredManagementKey(active)
        ? 'Management Key 已保存，可读取账号、节点和会话摘要'
        : active
          ? '缺少 Management Key'
          : '添加 Server 时需要保存 Management Key'
    ),
    createClientReadinessItem(
      'node-data-plane',
      '节点数据面',
      !active ? 'blocked' : nodeSummary.online > 0 ? 'ready' : 'attention',
      !active
        ? '未选择 server，无法读取节点'
        : nodeSummary.total > 0
          ? `${nodeSummary.online}/${nodeSummary.total} 节点在线，${nodeSummary.dataPlaneTransports} 条数据面`
          : readyCount > 0
            ? '当前 server 尚未同步节点摘要'
            : '配置 Management Key 后同步节点摘要'
    )
  ];
}

export interface ControlPlaneProfileSaveInput {
  id?: string;
  name?: string;
  stableServerId?: string;
  endpoint?: string;
  routes?: Array<Partial<ServerRoute> & Pick<ServerRoute, 'kind' | 'endpoint'>>;
  routeLabel?: string;
  activeRouteId?: string;
  authorizationState?: ServerAuthorizationState;
  connectionMode?: ControlPlaneProfileConnectionMode;
  broker?: ControlPlaneProfileBroker | null;
  descriptor?: ControlPlaneDescriptor | null;
  serverInfo?: ControlPlaneServerInfo | null;
  state?: ControlPlaneProfileState;
  managementKey?: string;
  managementKeyConfigured?: boolean;
  nodes?: ControlPlaneNodeSummary[];
  nodeCount?: number;
  accountCount?: number;
  activeAccountCount?: number;
  schedulableAccountCount?: number;
  sessionCount?: number;
  lastNodeSyncAt?: number;
  lastStatusSyncAt?: number;
  lastAccountsSyncAt?: number;
  lastSessionsSyncAt?: number;
  lastError?: string;
}

export function saveControlPlaneProfile(input: ControlPlaneProfileSaveInput): ControlPlaneProfile {
  const requestedRoutes = mergeServerRoutes(input.routes);
  const requestedRoute = selectProfileRoute(
    requestedRoutes,
    input.activeRouteId,
    input.endpoint
  );
  const endpointResolution = resolveControlPlaneProfileEndpointInput({
    ...input,
    endpoint: input.endpoint || requestedRoute?.endpoint || ''
  });
  const requestedEndpoint = endpointResolution.endpoint;
  const now = Date.now();
  const profiles = readProfiles();
  const suppliedStableServerId = normalizeStableServerId(input.stableServerId);
  const suppliedManagementKey = normalizeText(input.managementKey, 4096);
  const requestedKey = serverEndpointKey(requestedEndpoint);
  const requestedId = normalizeText(input.id, 96);
  const endpointDerivedStableServerId = normalizeStableServerId('', requestedEndpoint);
  const explicitSuppliedStableServerId = suppliedStableServerId
    && suppliedStableServerId !== endpointDerivedStableServerId
    ? suppliedStableServerId
    : '';
  const existing = profiles.find((profile) => (
    (requestedId && profile.id === requestedId)
      || (explicitSuppliedStableServerId && profile.stableServerId === explicitSuppliedStableServerId)
      || profile.endpoint === requestedEndpoint
      || serverEndpointKey(profile.endpoint) === requestedKey
      || profile.routes.some((route) => route.endpoint === requestedEndpoint)
  )) || null;
  const effectiveManagementKey = suppliedManagementKey || existing?.managementKey || '';
  const existingStableServerId = existing?.stableServerId
    && existing.stableServerId !== endpointDerivedStableServerId
    ? existing.stableServerId
    : '';
  const peerLearnedStableServerId = effectiveManagementKey
    ? profiles.find((profile) => (
      profile.managementKey === effectiveManagementKey
        && isLearnedServerIdentity(profile.stableServerId)
    ))?.stableServerId || ''
    : '';
  const stableServerId = isLearnedServerIdentity(explicitSuppliedStableServerId)
    ? explicitSuppliedStableServerId
    : peerLearnedStableServerId
      || explicitSuppliedStableServerId
      || (existingStableServerId && isLearnedServerIdentity(existingStableServerId) ? existingStableServerId : '')
      || stableServerIdentityFromCredential(effectiveManagementKey)
      || existingStableServerId
      || endpointDerivedStableServerId;
  const descriptor = normalizeAnyDescriptor(input.descriptor) || existing?.descriptor || null;
  const serverInfo = normalizeServerInfo(input.serverInfo) || existing?.serverInfo || null;
  const lastError = normalizeText(input.lastError || '', 512);
  const nodes = input.nodes === undefined ? (existing?.nodes || []) : normalizeProfileNodes(input.nodes);
  const routeLabel = normalizeText(input.routeLabel, 120)
    || existing?.routes.find((route) => route.endpoint === requestedEndpoint)?.label
    || '';
  const routes = mergeServerRoutes(
    existing?.routes,
    requestedRoutes,
    migrateLegacyServerRoutes({
      endpoint: requestedEndpoint,
      connectionMode: input.connectionMode || endpointResolution.connectionMode,
      broker: null,
      state: input.state,
      routes: requestedRoutes,
      label: routeLabel,
      lastError
    })
  );
  const activeRoute = selectProfileRoute(
    routes,
    input.activeRouteId || (input.endpoint ? '' : existing?.activeRouteId),
    requestedEndpoint || existing?.endpoint
  );
  const endpoint = activeRoute?.endpoint || requestedEndpoint;
  const retainExistingConnectionMode = existing?.endpoint === endpoint
    ? existing.connectionMode
    : undefined;
  const connectionMode = normalizeProfileConnectionMode(
    input.connectionMode || retainExistingConnectionMode,
    endpoint
  );
  const broker = null;
  const managementKey = effectiveManagementKey;
  const managementKeyConfigured = Boolean(
    input.managementKeyConfigured === true
      || suppliedManagementKey
      || existing?.managementKeyConfigured
      || existing?.managementKey
  );
  const state = inferProfileState({
    requestedState: input.state,
    existing,
    managementKey,
    managementKeyConfigured,
    lastError
  });
  const profile: ControlPlaneProfile = {
    id: existing?.id || stableProfileId(endpoint),
    stableServerId,
    name: normalizeText(input.name, 120) || existing?.name || descriptor?.endpoint || endpoint,
    endpoint,
    routes,
    activeRouteId: activeRoute?.id || '',
    authorizationState: resolveServerAuthorizationState(managementKeyConfigured),
    connectionMode,
    broker,
    state,
    managementKey,
    managementKeyConfigured,
    nodes,
    nodeCount: Math.max(nodes.length, Number(input.nodeCount === undefined ? existing?.nodeCount : input.nodeCount) || 0),
    accountCount: Math.max(0, Number(input.accountCount === undefined ? existing?.accountCount : input.accountCount) || 0),
    activeAccountCount: Math.max(0, Number(input.activeAccountCount === undefined ? existing?.activeAccountCount : input.activeAccountCount) || 0),
    schedulableAccountCount: Math.max(0, Number(input.schedulableAccountCount === undefined ? existing?.schedulableAccountCount : input.schedulableAccountCount) || 0),
    sessionCount: Math.max(0, Number(input.sessionCount === undefined ? existing?.sessionCount : input.sessionCount) || 0),
    lastNodeSyncAt: Math.max(0, Number(input.lastNodeSyncAt === undefined ? existing?.lastNodeSyncAt : input.lastNodeSyncAt) || 0),
    lastStatusSyncAt: Math.max(0, Number(input.lastStatusSyncAt === undefined ? existing?.lastStatusSyncAt : input.lastStatusSyncAt) || 0),
    lastAccountsSyncAt: Math.max(0, Number(input.lastAccountsSyncAt === undefined ? existing?.lastAccountsSyncAt : input.lastAccountsSyncAt) || 0),
    lastSessionsSyncAt: Math.max(0, Number(input.lastSessionsSyncAt === undefined ? existing?.lastSessionsSyncAt : input.lastSessionsSyncAt) || 0),
    descriptor,
    serverInfo,
    lastCheckedAt: descriptor ? now : (existing?.lastCheckedAt || 0),
    lastError,
    createdAt: existing?.createdAt || now,
    updatedAt: now
  };
  const profileKey = serverEndpointKey(profile.endpoint);
  const next = profiles.filter((item) => (
    item.id !== profile.id
      && serverEndpointKey(item.endpoint) !== profileKey
      && (!profile.stableServerId || item.stableServerId !== profile.stableServerId)
  ));
  next.unshift(profile);
  // 探测到真实节点指纹后，把同凭据旧记录归并到同一个逻辑 Server（routes 合并），
  // 不再把每条通道保存成一台独立 Server。
  const adopted = isLearnedServerIdentity(profile.stableServerId) && profile.managementKey
    ? next.map((item) => (
      item.id !== profile.id
        && item.managementKey === profile.managementKey
        && !isLearnedServerIdentity(item.stableServerId)
        ? { ...item, stableServerId: profile.stableServerId }
        : item
    ))
    : next;
  const mergedResult = mergeProfilesByServerWithRemap(adopted);
  applyActiveProfileRemap(mergedResult.idRemap);
  const mergedList = mergedResult.profiles;
  const saved = mergedList.find((item) => item.id === profile.id)
    || mergedList.find((item) => item.stableServerId === profile.stableServerId)
    || profile;
  writeProfiles(mergedList);
  persistSharedControlPlaneProfile(saved);
  return saved;
}

interface ControlPlaneRequestOptions {
  timeoutMs?: number;
  fetchImpl?: typeof fetch;
  routeEndpoint?: string;
}

function createProfileApiClient(profile: ControlPlaneRequestProfile, options: ControlPlaneRequestOptions = {}) {
  const endpoint = normalizeControlPlaneEndpoint(profile.endpoint);
  const routeEndpoint = normalizeControlPlaneEndpoint(options.routeEndpoint || '');
  const targetEndpoint = routeEndpoint || endpoint;
  const currentOrigin = typeof window !== 'undefined'
    ? normalizeControlPlaneEndpoint(window.location.origin)
    : '';
  const remote = Boolean(currentOrigin && targetEndpoint && targetEndpoint !== currentOrigin && profile.id);
  return createControlPlaneApiClient({
    // 远程 profile 走当前 Server 的同源 /v0 代理，避免浏览器 CORS 预检失败；
    // 代理用本地 Management Key 鉴权，再用 profile 里保存的远端 Key 转发。
    endpoint: remote ? currentOrigin : targetEndpoint,
    managementKey: remote ? resolveWebUiManagementKey() : profile.managementKey,
    serverId: remote ? profile.id : undefined,
    routeEndpoint: remote && routeEndpoint ? routeEndpoint : undefined,
    timeoutMs: options.timeoutMs || DEFAULT_DEVICE_REQUEST_TIMEOUT_MS,
    fetchImpl: options.fetchImpl
  });
}

type ControlPlaneRequestProfile = Pick<ControlPlaneProfile, 'endpoint' | 'managementKey'>
  & Partial<Pick<ControlPlaneProfile, 'id' | 'managementKeyConfigured'>>;

async function fetchDeviceJson(profile: ControlPlaneRequestProfile, path: string, options: ControlPlaneRequestOptions = {}) {
  return createProfileApiClient(profile, options).getJson(path, {
    requireManagementKey: true,
    httpErrorPrefix: 'control_plane_device_http'
  });
}

async function postDeviceJson(profile: ControlPlaneRequestProfile, path: string, body: unknown, options: ControlPlaneRequestOptions = {}) {
  return createProfileApiClient(profile, options).postJson(path, body, {
    requireManagementKey: true,
    httpErrorPrefix: 'control_plane_device_http'
  });
}

export async function fetchControlPlaneDeviceNodes(profile: Pick<ControlPlaneProfile, 'endpoint' | 'managementKey'> & Partial<Pick<ControlPlaneProfile, 'id'>>, options: ControlPlaneRequestOptions = {}): Promise<ControlPlaneNodeSummary[]> {
  const payload = await fetchDeviceJson(profile, '/v0/node-rpc/device-nodes', options);
  return normalizeDeviceNodes(payload);
}

export async function fetchControlPlaneDeviceStatus(profile: Pick<ControlPlaneProfile, 'endpoint' | 'managementKey'> & Partial<Pick<ControlPlaneProfile, 'id'>>, options: ControlPlaneRequestOptions = {}): Promise<ControlPlaneDeviceStatus> {
  const payload = await fetchDeviceJson(profile, '/v0/node-rpc/device-status', options);
  const status = normalizeDeviceStatus(payload);
  if (!status) {
    throw new Error('invalid_control_plane_device_status');
  }
  return status;
}

export async function fetchControlPlaneDeviceAccounts(profile: Pick<ControlPlaneProfile, 'endpoint' | 'managementKey'> & Partial<Pick<ControlPlaneProfile, 'id'>>, options: ControlPlaneRequestOptions = {}): Promise<ReturnType<typeof normalizeDeviceAccounts>> {
  const payload = await fetchDeviceJson(profile, '/v0/node-rpc/device-accounts', options);
  return normalizeDeviceAccounts(payload);
}

export async function fetchControlPlaneDeviceSessions(profile: Pick<ControlPlaneProfile, 'endpoint' | 'managementKey'>, options: {
  timeoutMs?: number;
  fetchImpl?: typeof fetch;
} = {}) {
  const payload = await fetchDeviceJson(profile, '/v0/node-rpc/device-sessions', options);
  return normalizeDeviceSessions(payload);
}

export async function fetchControlPlaneDeviceNodeSessions(
  profile: Pick<ControlPlaneProfile, 'endpoint' | 'managementKey'>,
  nodeId: string,
  options: {
    limit?: number;
    timeoutMs?: number;
    fetchImpl?: typeof fetch;
  } = {}
) {
  const node = normalizeText(nodeId, 96);
  const params = new URLSearchParams({ nodeId: node });
  if (options.limit !== undefined) params.set('limit', String(options.limit));
  const payload = await fetchDeviceJson(profile, `/v0/node-rpc/device-node-sessions?${params.toString()}`, options);
  return normalizeDeviceNodeSessions(payload);
}

export async function fetchControlPlaneDeviceSessionMessages(
  profile: Pick<ControlPlaneProfile, 'endpoint' | 'managementKey'>,
  sessionRef: string,
  options: {
    limit?: number;
    timeoutMs?: number;
    fetchImpl?: typeof fetch;
  } = {}
) {
  const ref = normalizeText(sessionRef, 96);
  const params = new URLSearchParams({ sessionRef: ref });
  if (options.limit !== undefined) params.set('limit', String(options.limit));
  const payload = await fetchDeviceJson(profile, `/v0/node-rpc/device-session-messages?${params.toString()}`, options);
  return normalizeDeviceSessionMessages(payload);
}

export async function fetchControlPlaneDeviceNodeSessionMessages(
  profile: Pick<ControlPlaneProfile, 'endpoint' | 'managementKey'>,
  nodeId: string,
  sessionRef: string,
  options: {
    limit?: number;
    timeoutMs?: number;
    fetchImpl?: typeof fetch;
  } = {}
) {
  const node = normalizeText(nodeId, 96);
  const ref = normalizeText(sessionRef, 96);
  const params = new URLSearchParams({ nodeId: node, sessionRef: ref });
  if (options.limit !== undefined) params.set('limit', String(options.limit));
  const payload = await fetchDeviceJson(profile, `/v0/node-rpc/device-node-session-messages?${params.toString()}`, options);
  return normalizeDeviceNodeSessionMessages(payload);
}

export interface DeviceNodeSessionStartResult {
  ok: boolean;
  accepted: boolean;
  status: string;
  runId: string;
  sessionId: string;
}

/**
 * 起一个远端 node 会话（使用 Management Key 鉴权：POST device-node-session-start）。
 * 传 sessionId 可在同一 session 上续话。返回 runId 供拉取事件。
 */
export async function startControlPlaneDeviceNodeSession(
  profile: Pick<ControlPlaneProfile, 'endpoint' | 'managementKey'>,
  params: {
    nodeId: string;
    provider: string;
    projectPath: string;
    prompt: string;
    sessionId?: string;
    accountRef?: string;
    model?: string;
  },
  options: {
    timeoutMs?: number;
    fetchImpl?: typeof fetch;
  } = {}
): Promise<DeviceNodeSessionStartResult> {
  const payload = await postDeviceJson(profile, '/v0/node-rpc/device-node-session-start', {
    nodeId: normalizeText(params.nodeId, 96),
    provider: normalizeText(params.provider, 64),
    projectPath: normalizeText(params.projectPath, 2048),
    prompt: String(params.prompt ?? ''),
    sessionId: normalizeText(params.sessionId, 96),
    accountRef: normalizeText(params.accountRef, 96),
    model: normalizeText(params.model, 96)
  }, options);
  const envelope = (payload && typeof payload === 'object' ? payload : {}) as Record<string, unknown>;
  const result = (envelope.result && typeof envelope.result === 'object'
    ? envelope.result
    : envelope) as Record<string, unknown>;
  return {
    ok: envelope.ok === undefined ? true : Boolean(envelope.ok),
    accepted: Boolean(result.accepted),
    status: normalizeText(result.status, 32),
    runId: normalizeText(result.runId, 96),
    sessionId: normalizeText(result.sessionId, 96)
  };
}

export interface DeviceNodeSessionRunEvent {
  type: string;
  text: string;
  sessionId: string;
}

export interface DeviceNodeSessionRunEventsResult {
  status: string;
  sessionId: string;
  events: DeviceNodeSessionRunEvent[];
}

/**
 * 拉取某个 run 的事件（GET device-node-session-run-events，nodeId 必填）。
 * delta/result 文本即模型回复；done 表示本轮结束。
 */
export async function fetchControlPlaneDeviceNodeSessionRunEvents(
  profile: Pick<ControlPlaneProfile, 'endpoint' | 'managementKey'>,
  nodeId: string,
  runId: string,
  options: {
    cursor?: number;
    limit?: number;
    timeoutMs?: number;
    fetchImpl?: typeof fetch;
  } = {}
): Promise<DeviceNodeSessionRunEventsResult> {
  const params = new URLSearchParams({
    nodeId: normalizeText(nodeId, 96),
    runId: normalizeText(runId, 96)
  });
  if (options.cursor !== undefined) params.set('cursor', String(options.cursor));
  params.set('limit', String(options.limit && options.limit > 0 ? options.limit : 100));
  const payload = await fetchDeviceJson(
    profile,
    `/v0/node-rpc/device-node-session-run-events?${params.toString()}`,
    options
  );
  const envelope = (payload && typeof payload === 'object' ? payload : {}) as Record<string, unknown>;
  const result = (envelope.result && typeof envelope.result === 'object'
    ? envelope.result
    : envelope) as Record<string, unknown>;
  const rawEvents = Array.isArray(result.events) ? result.events : [];
  const events: DeviceNodeSessionRunEvent[] = rawEvents.map((entry) => {
    const source = (entry && typeof entry === 'object' ? entry : {}) as Record<string, unknown>;
    const delta = typeof source.delta === 'string' ? source.delta : '';
    const content = typeof source.content === 'string' ? source.content : '';
    return {
      type: normalizeText(source.type, 40),
      text: delta || content,
      sessionId: normalizeText(source.sessionId, 96)
    };
  });
  return {
    status: normalizeText(result.status, 32),
    sessionId: normalizeText(result.sessionId, 96),
    events
  };
}

export async function sendControlPlaneDeviceNodeSessionInput(
  profile: Pick<ControlPlaneProfile, 'endpoint' | 'managementKey'>,
  nodeId: string,
  sessionRef: string,
  input: string,
  options: {
    appendNewline?: boolean;
    promptId?: string;
    timeoutMs?: number;
    fetchImpl?: typeof fetch;
  } = {}
) {
  const payload = await postDeviceJson(profile, '/v0/node-rpc/device-node-session-input', {
    nodeId: normalizeText(nodeId, 96),
    sessionRef: normalizeText(sessionRef, 96),
    input: String(input ?? ''),
    appendNewline: options.appendNewline !== false,
    promptId: normalizeText(options.promptId, 256)
  }, options);
  return normalizeDeviceNodeSessionInput(payload);
}

export async function fetchControlPlaneDeviceSessionEvents(
  profile: Pick<ControlPlaneProfile, 'endpoint' | 'managementKey'>,
  sessionRef: string,
  options: {
    cursor?: number;
    limit?: number;
    timeoutMs?: number;
    fetchImpl?: typeof fetch;
  } = {}
) {
  const ref = normalizeText(sessionRef, 96);
  const params = new URLSearchParams({ sessionRef: ref });
  if (options.cursor !== undefined) params.set('cursor', String(options.cursor));
  if (options.limit !== undefined) params.set('limit', String(options.limit));
  const payload = await fetchDeviceJson(profile, `/v0/node-rpc/device-session-events?${params.toString()}`, options);
  return normalizeDeviceSessionEvents(payload);
}

function buildDeviceSessionStreamPath(
  sessionRef: string,
  options: { cursor?: number; limit?: number; intervalMs?: number } = {}
) {
  const ref = normalizeText(sessionRef, 96);
  const params = new URLSearchParams({ sessionRef: ref });
  if (options.cursor !== undefined) params.set('cursor', String(options.cursor));
  if (options.limit !== undefined) params.set('limit', String(options.limit));
  if (options.intervalMs !== undefined) params.set('intervalMs', String(options.intervalMs));
  return `/v0/node-rpc/device-session-stream?${params.toString()}`;
}

function buildDeviceNodeSessionStreamPath(
  nodeId: string,
  sessionRef: string,
  options: { cursor?: number; limit?: number; intervalMs?: number } = {}
) {
  const node = normalizeText(nodeId, 96);
  const ref = normalizeText(sessionRef, 96);
  const params = new URLSearchParams({ nodeId: node, sessionRef: ref });
  if (options.cursor !== undefined) params.set('cursor', String(options.cursor));
  if (options.limit !== undefined) params.set('limit', String(options.limit));
  if (options.intervalMs !== undefined) params.set('intervalMs', String(options.intervalMs));
  return `/v0/node-rpc/device-node-session-stream?${params.toString()}`;
}

export function buildControlPlaneDeviceSessionStreamRequest(
  profile: Pick<ControlPlaneProfile, 'endpoint' | 'managementKey'>,
  sessionRef: string,
  options: {
    cursor?: number;
    limit?: number;
    intervalMs?: number;
    timeoutMs?: number;
  } = {}
): ControlPlaneEventStreamRequest {
  return createProfileApiClient(profile, options)
    .buildEventStreamRequest(buildDeviceSessionStreamPath(sessionRef, options), {
      requireManagementKey: true
    });
}

export function streamControlPlaneDeviceSessionEvents(
  profile: Pick<ControlPlaneProfile, 'endpoint' | 'managementKey'>,
  sessionRef: string,
  handlers: {
    onFrame: (frame: ReturnType<typeof normalizeDeviceSessionEvents>) => void;
  },
  options: {
    cursor?: number;
    limit?: number;
    intervalMs?: number;
    timeoutMs?: number;
    signal?: AbortSignal;
    fetchImpl?: ControlPlaneEventStreamFetch;
  } = {}
) {
  const request = buildControlPlaneDeviceSessionStreamRequest(profile, sessionRef, options);
  return consumeControlPlaneEventStream(request, {
    onFrame: (frame) => {
      const normalized = normalizeDeviceSessionStreamFrame(frame);
      if (!normalized) {
        throw new Error('invalid_control_plane_device_session_stream_frame');
      }
      handlers.onFrame(normalized);
    }
  }, {
    fetchImpl: options.fetchImpl,
    signal: options.signal,
    httpErrorPrefix: 'control_plane_device_session_stream_http'
  });
}

export function buildControlPlaneDeviceNodeSessionStreamRequest(
  profile: Pick<ControlPlaneProfile, 'endpoint' | 'managementKey'>,
  nodeId: string,
  sessionRef: string,
  options: {
    cursor?: number;
    limit?: number;
    intervalMs?: number;
    timeoutMs?: number;
  } = {}
): ControlPlaneEventStreamRequest {
  return createProfileApiClient(profile, options)
    .buildEventStreamRequest(buildDeviceNodeSessionStreamPath(nodeId, sessionRef, options), {
      requireManagementKey: true
    });
}

export function streamControlPlaneDeviceNodeSessionEvents(
  profile: Pick<ControlPlaneProfile, 'endpoint' | 'managementKey'>,
  nodeId: string,
  sessionRef: string,
  handlers: {
    onFrame: (frame: NonNullable<ReturnType<typeof normalizeDeviceNodeSessionStreamFrame>>) => void;
  },
  options: {
    cursor?: number;
    limit?: number;
    intervalMs?: number;
    timeoutMs?: number;
    signal?: AbortSignal;
    fetchImpl?: ControlPlaneEventStreamFetch;
  } = {}
) {
  const request = buildControlPlaneDeviceNodeSessionStreamRequest(profile, nodeId, sessionRef, options);
  return consumeControlPlaneEventStream(request, {
    onFrame: (frame) => {
      const normalized = normalizeDeviceNodeSessionStreamFrame(frame);
      if (!normalized) {
        throw new Error('invalid_control_plane_device_node_session_stream_frame');
      }
      handlers.onFrame(normalized);
    }
  }, {
    fetchImpl: options.fetchImpl,
    signal: options.signal,
    httpErrorPrefix: 'control_plane_device_node_session_stream_http'
  });
}

interface ControlPlaneRouteProbe {
  route: ServerRoute;
  metrics: {
    totalAccounts: number;
    activeAccounts: number;
    schedulableAccounts: number;
  } | null;
  serverInfo: ControlPlaneServerInfo | null;
  error: string;
}

function extractServerInfoFromStatus(status: Record<string, unknown> | null | undefined): ControlPlaneServerInfo | null {
  if (!status || typeof status !== 'object') return null;
  const sys = status.system && typeof status.system === 'object' ? status.system as Record<string, unknown> : {};
  const cfg = status.config && typeof status.config === 'object' ? status.config as Record<string, unknown> : {};
  const providersObj = status.providers && typeof status.providers === 'object'
    ? status.providers as Record<string, unknown>
    : null;
  const providerCount = providersObj ? Object.keys(providersObj).length : undefined;
  return normalizeServerInfo({
    ...cfg,
    ...sys,
    backend: status.backend,
    strategy: status.strategy,
    providerMode: status.providerMode,
    uptimeSec: status.uptimeSec,
    modelsCached: status.modelsCached,
    providerCount,
    totalRequests: status.totalRequests,
    successRate: status.successRate
  });
}

export async function fetchControlPlaneServerLiveInfo(
  profile: ControlPlaneProfile,
  options: ControlPlaneRequestOptions = {}
): Promise<ControlPlaneServerInfo | null> {
  const client = createProfileApiClient(profile, options);
  const status = await client.getJson('/v0/management/status', {
    requireManagementKey: true,
    httpErrorPrefix: 'control_plane_status_http'
  }) as Record<string, unknown>;
  let info = extractServerInfoFromStatus(status);
  // 兼容旧版远端 Server：若 status 未携带 config 摘要，补充拉取公开配置接口。
  if (info && info.port === undefined && !info.modelCacheSync) {
    try {
      const cfgResp = await client.getJson('/v1/management/webui/server-config', {
        requireManagementKey: true,
        httpErrorPrefix: 'control_plane_server_config_http'
      }) as { config?: Record<string, unknown> };
      const c = cfgResp?.config;
      if (c && typeof c === 'object') {
        const retry = c.upstream429Retry && typeof c.upstream429Retry === 'object'
          ? c.upstream429Retry as Record<string, unknown>
          : {};
        info = normalizeServerInfo({
          ...info,
          port: c.port,
          openNetwork: c.openNetwork,
          goCoreEnabled: c.goCoreEnabled,
          proxyConfigured: Boolean(String(c.proxyUrl || '').trim()),
          proxyUrlMasked: c.proxyUrl,
          modelCacheSync: c.modelCacheSync,
          modelsProbeAccounts: c.modelsProbeAccounts,
          windowActivation: c.windowActivation,
          mcpBridgeSharing: c.mcpBridgeSharing,
          relayPortMode: c.relayPortMode,
          maxAttempts: c.maxAttempts,
          largePasteChars: c.largePasteChars,
          upstream429RetryEnabled: Boolean(retry.enabled),
          apiKeyConfigured: c.apiKeyConfigured,
          managementKeyConfigured: c.managementKeyConfigured
        }) || info;
      }
    } catch (_err) {
      // 忽略旧版配置接口不可达
    }
  }
  if (info) {
    saveControlPlaneProfile({
      id: profile.id,
      name: profile.name,
      stableServerId: profile.stableServerId,
      endpoint: profile.endpoint,
      routes: profile.routes,
      activeRouteId: profile.activeRouteId,
      descriptor: profile.descriptor,
      serverInfo: info,
      state: profile.state,
      managementKey: profile.managementKey,
      managementKeyConfigured: profile.managementKeyConfigured
    });
  }
  return info;
}

async function probeControlPlaneRoute(
  profile: ControlPlaneProfile,
  route: ServerRoute,
  options: ControlPlaneRequestOptions,
  now: number
): Promise<ControlPlaneRouteProbe> {
  const startedAt = Date.now();
  const client = createProfileApiClient(profile, { ...options, routeEndpoint: route.endpoint });
  try {
    const status = await client.getJson('/v0/management/status', {
      requireManagementKey: true,
      httpErrorPrefix: 'control_plane_status_http'
    }) as Record<string, unknown>;
    const rttMs = Math.max(1, Date.now() - startedAt);
    const serverInfo = extractServerInfoFromStatus(status);
    let accounts: Array<{ schedulableStatus?: string }> = [];
    try {
      const payload = await client.getJson('/v0/management/accounts', {
        requireManagementKey: true,
        httpErrorPrefix: 'control_plane_accounts_http'
      }) as { accounts?: Array<{ schedulableStatus?: string }> };
      accounts = Array.isArray(payload?.accounts) ? payload.accounts : [];
    } catch (_error) {
      accounts = [];
    }
    return {
      route: {
        ...route,
        health: 'healthy',
        rttMs,
        failureRate: Math.max(0, route.failureRate * 0.5),
        consecutiveFailures: 0,
        lastCheckedAt: now,
        lastSuccessAt: now,
        lastError: '',
        updatedAt: now
      },
      metrics: {
        totalAccounts: Number(status?.totalAccounts) || accounts.length,
        activeAccounts: Number(status?.activeAccounts) || 0,
        schedulableAccounts: accounts.filter((account) => account.schedulableStatus === 'schedulable').length
      },
      serverInfo,
      error: ''
    };
  } catch (error) {
    const message = normalizeRefreshError(error);
    const consecutiveFailures = route.consecutiveFailures + 1;
    return {
      route: {
        ...route,
        health: consecutiveFailures >= 3 ? 'offline' : 'degraded',
        failureRate: Math.min(1, route.failureRate + 0.5),
        consecutiveFailures,
        lastCheckedAt: now,
        lastFailureAt: now,
        lastError: message,
        updatedAt: now
      },
      metrics: null,
      serverInfo: null,
      error: message
    };
  }
}

/**
 * 刷新一台逻辑 Server：逐条通道探测并写回路由健康，复用 server-route-selector
 * 选择当前通道；任一通道可用即保持 Server 就绪，真实节点指纹写回 stableServerId。
 */
export async function refreshControlPlaneDeviceState(profile: ControlPlaneProfile, options: {
  timeoutMs?: number;
  fetchImpl?: typeof fetch;
} = {}): Promise<ControlPlaneProfile> {
  const endpoint = normalizeControlPlaneEndpoint(profile.endpoint);
  if (!endpoint) throw new Error('invalid_control_plane_endpoint');
  const now = Date.now();
  const baseRoutes = mergeServerRoutes(
    profile.routes,
    migrateLegacyServerRoutes({
      endpoint,
      state: profile.state,
      routes: profile.routes,
      label: profile.routes.length === 0 ? profile.name : '',
      lastError: profile.lastError
    })
  );
  const probes = await Promise.all(
    baseRoutes.map((route) => probeControlPlaneRoute(profile, route, options, now))
  );
  const routes = mergeServerRoutes(...probes.map((probe) => [probe.route]));
  const succeeded = probes.filter((probe) => probe.metrics !== null);
  if (succeeded.length === 0) {
    const failure = probes.find((probe) => probe.error)?.error || 'control_plane_refresh_failed';
    saveControlPlaneProfile({
      id: profile.id,
      name: profile.name,
      stableServerId: profile.stableServerId,
      endpoint: profile.endpoint,
      routes,
      activeRouteId: profile.activeRouteId,
      descriptor: profile.descriptor,
      state: isControlPlaneManagementKeyConfigured(profile) ? 'degraded' : 'offline',
      managementKey: profile.managementKey,
      managementKeyConfigured: profile.managementKeyConfigured,
      lastError: failure
    });
    throw new Error(failure);
  }
  const selection = selectServerRoute(routes, {
    operation: 'read',
    now,
    previous: {
      selectedRouteId: profile.activeRouteId,
      selectedAt: 0,
      challengerRouteId: '',
      challengerSince: 0
    }
  });
  const activeRoute = selection.route || succeeded[0].route;
  const activeProbe = succeeded.find((probe) => probe.route.id === activeRoute.id) || succeeded[0];
  const metrics = activeProbe?.metrics || null;
  const serverInfo = activeProbe?.serverInfo || profile.serverInfo || null;
  let stableServerId = profile.stableServerId;
  try {
    const nodes = await fetchControlPlaneDeviceNodes(
      { ...profile, endpoint: activeRoute.endpoint },
      { ...options, routeEndpoint: activeRoute.endpoint }
    );
    const serverNode = nodes.find((node) => node.role === 'server' && (node.fingerprint || node.id))
      || nodes.find((node) => node.fingerprint || node.id)
      || null;
    const candidate = normalizeStableServerId(serverNode?.fingerprint)
      || normalizeStableServerId(serverNode?.id);
    if (candidate) stableServerId = candidate;
  } catch (_error) {
    // 节点指纹是增强信息；旧服务或节点接口不可用时保持现有身份。
  }
  return saveControlPlaneProfile({
    id: profile.id,
    name: profile.name,
    stableServerId,
    endpoint: activeRoute.endpoint,
    routes,
    activeRouteId: activeRoute.id,
    descriptor: profile.descriptor,
    serverInfo,
    state: 'ready',
    managementKey: profile.managementKey,
    managementKeyConfigured: profile.managementKeyConfigured,
    nodes: [],
    nodeCount: 0,
    accountCount: metrics?.totalAccounts ?? 0,
    activeAccountCount: metrics?.activeAccounts ?? 0,
    schedulableAccountCount: metrics?.schedulableAccounts ?? 0,
    sessionCount: 0,
    lastNodeSyncAt: 0,
    lastStatusSyncAt: now,
    lastAccountsSyncAt: now,
    lastSessionsSyncAt: 0,
    lastError: ''
  });
}

// normalizeRefreshError 把刷新失败归一成可持久化的短码。
//
// 与 active-control-plane 的 normalizeSyncError 同口径：优先取稳定 code，其次 message；
// 不允许把对象直接写进 lastError（服务端 404 错误体是对象，React 渲染会炸）。
function normalizeRefreshError(error: unknown) {
  const source = error as { code?: string; message?: string };
  return normalizeText(
    source?.code || source?.message || error || 'control_plane_refresh_failed',
    200
  );
}

/** 统一把刷新/同步失败写回 profile，保留最新路由健康与节点指纹。 */
export function markControlPlaneProfileFailure(profile: ControlPlaneProfile, error: unknown): ControlPlaneProfile {
  const current = listControlPlaneProfiles().find((item) => item.id === profile.id) || profile;
  return saveControlPlaneProfile({
    id: current.id,
    name: current.name,
    stableServerId: current.stableServerId,
    endpoint: current.endpoint,
    routes: current.routes,
    activeRouteId: current.activeRouteId,
    descriptor: current.descriptor,
    state: isControlPlaneManagementKeyConfigured(current) ? 'degraded' : 'offline',
    managementKey: current.managementKey,
    managementKeyConfigured: current.managementKeyConfigured,
    lastError: normalizeRefreshError(error)
  });
}

export async function refreshControlPlaneProfileStates(profiles: ControlPlaneProfile[] = [], options: {
  timeoutMs?: number;
  fetchImpl?: typeof fetch;
} = {}) {
  const entries = Array.isArray(profiles) ? profiles : [];
  const results = await Promise.all(entries.map(async (profile) => {
    if (!isControlPlaneProfileRefreshable(profile)) {
      return {
        profileId: profile.id,
        endpoint: profile.endpoint,
        status: 'skipped' as const,
        profile
      };
    }

    try {
      // refreshControlPlaneDeviceState 返回**已经保存的 profile 本身**（saveControlPlaneProfile
      // 的返回值），不是 { profile } 包装：曾经按包装取值会让这里的 profile 变成 undefined。
      const refreshed = await refreshControlPlaneDeviceState(profile, options);
      return {
        profileId: profile.id,
        endpoint: profile.endpoint,
        status: 'refreshed' as const,
        profile: refreshed
      };
    } catch (error) {
      const failedProfile = markControlPlaneProfileFailure(profile, error);
      return {
        profileId: profile.id,
        endpoint: profile.endpoint,
        status: 'failed' as const,
        profile: failedProfile,
        error: failedProfile.lastError
      };
    }
  }));

  return {
    profiles: listControlPlaneProfiles(),
    results,
    refreshed: results.filter((item) => item.status === 'refreshed').length,
    failed: results.filter((item) => item.status === 'failed').length,
    skipped: results.filter((item) => item.status === 'skipped').length
  };
}

export interface ControlPlaneServerRefreshResult {
  profiles: ControlPlaneProfile[];
  refreshed: number;
  failed: number;
  skipped: number;
  succeededProfileIds: string[];
  failedProfileIds: string[];
  lastError: string;
}

/**
 * 刷新一台逻辑 Server：该 profile 的 routes 内每条通道都会被探测，成功通道中
 * 由 route-selector 选出当前通道；结果写回同一个 profile，不产生新的 Server。
 */
export async function refreshControlPlaneServerProfiles(
  target: Pick<ControlPlaneProfile, 'id' | 'stableServerId'> | string,
  options: {
    timeoutMs?: number;
    fetchImpl?: typeof fetch;
    profiles?: ControlPlaneProfile[];
  } = {}
): Promise<ControlPlaneServerRefreshResult> {
  const source = Array.isArray(options.profiles) && options.profiles.length > 0
    ? options.profiles
    : listControlPlaneProfiles();
  const targetId = typeof target === 'string' ? normalizeText(target, 96) : normalizeText(target.id, 96);
  const targetStable = typeof target === 'string' ? '' : normalizeText(target.stableServerId, 96);
  const profile = source.find((item) => item.id === targetId)
    || source.find((item) => targetStable && item.stableServerId === targetStable)
    || null;
  if (!profile) {
    return {
      profiles: source,
      refreshed: 0,
      failed: 0,
      skipped: 0,
      succeededProfileIds: [],
      failedProfileIds: [],
      lastError: 'server_not_found'
    };
  }
  if (!isControlPlaneProfileRefreshable(profile)) {
    return {
      profiles: source,
      refreshed: 0,
      failed: 0,
      skipped: 1,
      succeededProfileIds: [],
      failedProfileIds: [],
      lastError: ''
    };
  }
  try {
    const refreshed = await refreshControlPlaneDeviceState(profile, options);
    return {
      profiles: listControlPlaneProfiles(),
      refreshed: 1,
      failed: 0,
      skipped: 0,
      succeededProfileIds: [refreshed.id],
      failedProfileIds: [],
      lastError: ''
    };
  } catch (error) {
    const message = normalizeRefreshError(error);
    markControlPlaneProfileFailure(profile, error);
    return {
      profiles: listControlPlaneProfiles(),
      refreshed: 0,
      failed: 1,
      skipped: 0,
      succeededProfileIds: [],
      failedProfileIds: [profile.id],
      lastError: message
    };
  }
}

export function removeControlPlaneProfile(profileId: string): ControlPlaneProfile[] {
  const id = normalizeText(profileId, 96);
  const next = readProfiles().filter((profile) => profile.id !== id);
  writeProfiles(next);
  removeSharedControlPlaneProfile(id);
  return next;
}

