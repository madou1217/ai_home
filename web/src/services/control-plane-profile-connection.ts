import type { ControlPlaneProfile } from '@/types';
import {
  isControlPlaneManagementKeyConfigured,
  fetchControlPlaneDeviceStatus,
  normalizeControlPlaneEndpoint,
  persistSharedControlPlaneProfileNow,
  saveControlPlaneProfile,
  type ControlPlaneProfileSaveInput
} from './control-plane-profiles';
import { profileChannelLabel } from './control-plane-profile-normalization';

export interface ConnectControlPlaneProfileInput {
  profiles: ControlPlaneProfile[];
  profileId?: string;
  endpoint?: string;
  name?: string;
  managementKey?: string;
}

export interface ProbeControlPlaneProfileResult {
  endpoint: string;
  name: string;
  usingSavedKey: boolean;
  serverVersion: string;
  hostLabel: string;
  accountCount: number;
  activeAccountCount: number;
  probedAt: number;
}

function findConnectionProfile(
  profiles: ControlPlaneProfile[],
  profileId: string,
  endpoint: string
) {
  return profiles.find((profile) => profile.id === profileId)
    || profiles.find((profile) => (
      profile.endpoint === endpoint
      || profile.routes.some((route) => route.endpoint === endpoint)
    ))
    || null;
}

/**
 * 探测目标 Server 的管理面连通性与凭证有效性（不持久化）。
 * 用于「连接 → 探测 → 保存 → 当前生效」流程中的独立探测阶段。
 */
export async function probeControlPlaneProfile(
  input: ConnectControlPlaneProfileInput
): Promise<ProbeControlPlaneProfileResult> {
  const endpoint = normalizeControlPlaneEndpoint(String(input.endpoint || ''));
  if (!endpoint) throw new Error('请输入有效的 Server 网关地址');
  const profiles = Array.isArray(input.profiles) ? input.profiles : [];
  const profileId = String(input.profileId || '').trim();
  const existing = findConnectionProfile(profiles, profileId, endpoint);
  const inputKey = String(input.managementKey || '').trim();
  const effectiveKey = inputKey || String(existing?.managementKey || '').trim();
  const hasSavedKey = isControlPlaneManagementKeyConfigured(existing);

  if (!effectiveKey && !hasSavedKey) {
    throw new Error('请输入 Management Key');
  }

  const deviceStatus = await fetchControlPlaneDeviceStatus({
    endpoint,
    managementKey: effectiveKey
  });

  return {
    endpoint,
    name: String(input.name || existing?.name || 'AIH Server').trim(),
    usingSavedKey: !inputKey && hasSavedKey,
    serverVersion: deviceStatus.version || '',
    hostLabel: deviceStatus.host && deviceStatus.port ? `${deviceStatus.host}:${deviceStatus.port}` : '',
    accountCount: deviceStatus.totalAccounts,
    activeAccountCount: deviceStatus.activeAccounts,
    probedAt: Date.now()
  };
}

export async function connectControlPlaneProfile(input: ConnectControlPlaneProfileInput) {
  const endpoint = normalizeControlPlaneEndpoint(String(input.endpoint || ''));
  if (!endpoint) throw new Error('请输入有效的 Server 网关地址');
  const profiles = Array.isArray(input.profiles) ? input.profiles : [];
  const profileId = String(input.profileId || '').trim();
  const existing = findConnectionProfile(profiles, profileId, endpoint);
  const managementKey = String(input.managementKey || '').trim();
  if (!managementKey && !isControlPlaneManagementKeyConfigured(existing)) {
    throw new Error('请输入 Management Key');
  }

  // Verify a replacement before persisting it. A mistyped/scanned stale key
  // must not overwrite a working credential and leave the client locked out.
  if (managementKey) {
    await fetchControlPlaneDeviceStatus({ endpoint, managementKey });
  }

  const inputName = String(input.name || '').trim();
  const keyForMatch = managementKey || existing?.managementKey || '';
  const serverProfile = existing
    || (keyForMatch
      ? profiles.find((profile) => profile.managementKey === keyForMatch) || null
      : null);
  const addingChannel = Boolean(serverProfile && !serverProfile.routes.some((route) => route.endpoint === endpoint));
  let endpointHost = endpoint;
  try {
    endpointHost = new URL(endpoint).host || endpoint;
  } catch (_error) {
    endpointHost = endpoint;
  }
  const routeLabel = addingChannel && serverProfile
    ? (inputName && inputName !== serverProfile.name
      ? profileChannelLabel(inputName)
      : endpointHost)
    : serverProfile?.routes.find((route) => route.endpoint === endpoint)?.label || '';
  // 编辑已保存的 server 时，managementKey 留空表示「不改动」——
  // 直接传空串会把已存的 key 清掉，等于把这条 server 弄废。
  // 上面的校验已保证：留空只在 existing 已配置 key 时允许。
  const saveInput: ControlPlaneProfileSaveInput = {
    id: serverProfile?.id || existing?.id,
    name: addingChannel && serverProfile
      ? serverProfile.name
      : inputName || serverProfile?.name || existing?.name || 'AIH Server',
    stableServerId: serverProfile?.stableServerId || existing?.stableServerId,
    endpoint,
    routes: serverProfile?.routes || existing?.routes,
    routeLabel,
    activeRouteId: serverProfile && serverProfile.endpoint === endpoint ? serverProfile.activeRouteId : '',
    authorizationState: serverProfile?.authorizationState || existing?.authorizationState,
    state: 'offline',
    ...(managementKey ? { managementKey } : {}),
    managementKeyConfigured: Boolean(managementKey)
      || Boolean(serverProfile?.managementKeyConfigured)
      || Boolean(existing?.managementKeyConfigured)
      || Boolean(serverProfile?.managementKey)
      || Boolean(existing?.managementKey)
  };
  const saved = saveControlPlaneProfile(saveInput);
  await persistSharedControlPlaneProfileNow(saved);
  return saved;
}
