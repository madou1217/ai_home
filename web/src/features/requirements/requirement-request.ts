import { checkWebUiAuthFailure } from '@/services/api';
import { fetchAuthorizedWebUiResource, isTransportTargetStillValid, resolveActiveTransportTarget, type WebUiTransportTarget } from '@/services/webui-auth-transport';
import type { Requirement } from './requirements-api';

const base = '/v0/webui/requirements';
export const unconfirmed = '无法确认操作结果，请在原设备刷新核对，勿重复提交。';
export class RequirementEditConflict extends Error {
  constructor(message: string, readonly status = 409) { super(message); }
}

// Bind before validation, not in an interceptor that resolves the active device
// later. A lost response is not permission to replay a write on either device.
export async function request(target: WebUiTransportTarget, method: 'GET' | 'POST' | 'PATCH' | 'DELETE', suffix = '', body?: unknown,
  options: { signal?: AbortSignal; timeoutMs?: number } = {}) {
  const timeout = AbortSignal.timeout(options.timeoutMs ?? 30000);
  const signal = options.signal ? AbortSignal.any([timeout, options.signal]) : timeout;
  const checkDevice = () => {
    if (!isTransportTargetStillValid(target) || resolveActiveTransportTarget().scopeKey !== target.scopeKey) {
      throw new Error('设备已切换，请在原设备核对需求。');
    }
  };
  signal.throwIfAborted();
  checkDevice();
  const failure = method === 'GET' ? '无法读取需求，请刷新看板。' : unconfirmed;
  const response = await fetchAuthorizedWebUiResource(base + suffix, {
    method, mode: 'same-origin', cache: 'no-store', redirect: 'error', signal,
    ...(body ? { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) } : {})
  }, target).catch(() => { throw new Error(failure); });
  const data = await response.json().catch(() => null);
  if (signal.aborted) throw new Error(failure);
  checkDevice();
  if (!response.ok) {
    checkWebUiAuthFailure(response.status, data, target.isRemote ? target.serverId : '');
    const { status } = response;
    const error = status === 404 || (status === 409 && data?.error === 'requirements_edit_conflict')
      ? new RequirementEditConflict('需求已变更或删除，请刷新核对。', status)
      : new Error(typeof data?.message === 'string' ? data.message : `操作失败（HTTP ${status}）`);
    throw Object.assign(error, { status, response: { status, data } });
  }
  if (data?.ok !== true) throw new Error(failure);
  return data;
}

export function version(item: Requirement) {
  if (!Number.isSafeInteger(item.updatedAt) || item.updatedAt <= 0) throw new RequirementEditConflict('需求缺少版本，请刷新核对。');
  return item.updatedAt;
}
