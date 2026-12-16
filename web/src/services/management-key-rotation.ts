import type { ControlPlaneProfile } from '@/types';
import {
  buildAuthorizedWebUiHeaders, isSameServerOrigin, isTransportTargetStillValid,
  resolveActiveTransportTarget, resolveWebUiManagementKey, type WebUiTransportTarget
} from './webui-auth-transport';
import { listControlPlaneProfiles, replaceProfileCredential, saveControlPlaneProfile } from './control-plane-profiles';

export const MIN_MANAGEMENT_KEY_LENGTH = 32;
// Profile storage and the remote proxy can persist at most 4096 characters.
export const MAX_MANAGEMENT_KEY_LENGTH = 4096;

function createRotationError(code: string, message: string, cause?: unknown) {
  const error = new Error(message) as Error & { code?: string; cause?: unknown };
  error.code = code;
  if (cause !== undefined) error.cause = cause;
  return error;
}

export function normalizeReplacementManagementKey(value: unknown) {
  const managementKey = String(value || '').trim();
  if (
    managementKey.length < MIN_MANAGEMENT_KEY_LENGTH
    || managementKey.length > MAX_MANAGEMENT_KEY_LENGTH
    || /[\r\n\0]/.test(managementKey)
  ) {
    throw createRotationError(
      'invalid_management_key',
      `Management Key 必须为 ${MIN_MANAGEMENT_KEY_LENGTH}-${MAX_MANAGEMENT_KEY_LENGTH} 个字符，且不能包含换行。`
    );
  }
  return managementKey;
}

export function normalizeSavedManagementKey(value: unknown) {
  const managementKey = String(value || '').trim();
  if (!managementKey || managementKey.length > MAX_MANAGEMENT_KEY_LENGTH || /[\r\n\0]/.test(managementKey)) {
    throw createRotationError('invalid_management_key', 'Management Key 无效。');
  }
  return managementKey;
}

export function generateSecureToken(cryptoImpl: Crypto = window.crypto) {
  if (!cryptoImpl || typeof cryptoImpl.getRandomValues !== 'function') {
    throw createRotationError('secure_random_unavailable', '当前客户端无法生成安全密钥。');
  }
  const bytes = cryptoImpl.getRandomValues(new Uint8Array(32));
  let binary = '';
  bytes.forEach((byte) => { binary += String.fromCharCode(byte); });
  return btoa(binary)
    .replace(/\+/g, '-')
    .replace(/\//g, '_')
    .replace(/=+$/g, '');
}

export function generateManagementKey(cryptoImpl: Crypto = window.crypto) {
  return generateSecureToken(cryptoImpl);
}

function profileWithManagementKey(profile: ControlPlaneProfile, managementKey: string) {
  return {
    name: profile.name,
    endpoint: profile.endpoint,
    connectionMode: profile.connectionMode,
    broker: profile.broker,
    descriptor: profile.descriptor,
    state: profile.state,
    managementKey,
    managementKeyConfigured: true,
    nodes: profile.nodes,
    nodeCount: profile.nodeCount,
    accountCount: profile.accountCount,
    activeAccountCount: profile.activeAccountCount,
    schedulableAccountCount: profile.schedulableAccountCount,
    sessionCount: profile.sessionCount,
    lastNodeSyncAt: profile.lastNodeSyncAt,
    lastStatusSyncAt: profile.lastStatusSyncAt,
    lastAccountsSyncAt: profile.lastAccountsSyncAt,
    lastSessionsSyncAt: profile.lastSessionsSyncAt,
    lastError: ''
  };
}

export async function updateSavedManagementKey(
  profile: ControlPlaneProfile,
  value: unknown
) {
  const managementKey = normalizeSavedManagementKey(value);
  return saveControlPlaneProfile(profileWithManagementKey(profile, managementKey));
}

async function sendRotation(target: WebUiTransportTarget, managementKey: string, localOverride?: string) {
  if (!isTransportTargetStillValid(target)) throw new Error('Server 地址已变更，请重新读取。');
  const headers = buildAuthorizedWebUiHeaders({ 'Content-Type': 'application/json' }, target);
  if (!target.isRemote && localOverride) headers.set('Authorization', `Bearer ${localOverride}`);
  const response = await fetch('/v0/webui/server-config/management-key/rotate', {
    method: 'POST', credentials: 'same-origin', redirect: 'error', headers, body: JSON.stringify({ managementKey })
  });
  const result = await response.json();
  if (!response.ok || !result?.ok || result.managementKey !== managementKey) {
    throw new Error(result?.message || '未能确认 Management Key 轮换结果');
  }
}

export async function rotateManagementKey(target: WebUiTransportTarget, value: unknown) {
  const replacement = normalizeReplacementManagementKey(value);
  const live = resolveActiveTransportTarget();
  const profile = listControlPlaneProfiles().find(item => target.serverId
    ? item.id === target.serverId : isSameServerOrigin(item.endpoint, target.targetOrigin));
  if (!profile || !target.targetOrigin || !isSameServerOrigin(profile.endpoint, target.targetOrigin)
    || live.scopeKey !== target.scopeKey || live.serverId !== target.serverId) {
    throw new Error('当前 Server 已变更或未配置，请重新选择。');
  }
  const previous = String(profile.managementKey || '').trim();
  if (!previous || (!target.isRemote && previous !== resolveWebUiManagementKey())) {
    throw new Error('请先更新当前 Server 的客户端凭据。');
  }
  // Once dispatched, finish saving to the captured profile even if the tab switches.
  await sendRotation(target, replacement);
  try {
    return replaceProfileCredential(profile, replacement);
  } catch (saveError) {
    try {
      const current = listControlPlaneProfiles().find(item => item.id === profile.id);
      if (!current || current.endpoint !== profile.endpoint || current.managementKey !== previous) throw saveError;
      await sendRotation(target, previous, replacement);
    } catch (rollbackError) {
      throw createRotationError('management_key_rotation_recovery_required',
        'Server 已轮换，但客户端保存失败。请保留新 Key，并更新该 Server 的客户端凭据。', rollbackError);
    }
    throw createRotationError('management_key_client_save_failed',
      '当前客户端保存新 Management Key 失败；Server 已恢复原 Key。', saveError);
  }
}
