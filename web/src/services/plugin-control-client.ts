import {
  fetchAuthorizedWebUiResource,
  isTransportTargetStillValid,
  resolveActiveTransportTarget,
  type WebUiTransportTarget
} from './webui-auth-transport';

export function isPluginTargetCurrent(target: WebUiTransportTarget) {
  return isTransportTargetStillValid(target)
    && resolveActiveTransportTarget().scopeKey === target.scopeKey;
}

// Bind before asynchronous preparation (including reading an uploaded file).
// A stale permission dialog must never apply to a newly selected device.
export async function requestPluginControlJson<T = any>(
  path: string,
  init: RequestInit = {},
  target: WebUiTransportTarget = resolveActiveTransportTarget(),
  allowOperationFailure = false
): Promise<T> {
  const checkTarget = () => {
    if (!isPluginTargetCurrent(target)) throw new Error('操作设备已切换，请在当前设备重新操作');
  };
  checkTarget();
  const response = await fetchAuthorizedWebUiResource(path, { cache: 'no-store', ...init }, target);
  const payload = await response.json().catch(() => null);
  checkTarget();
  if (!response.ok || (!allowOperationFailure && payload?.ok === false)) {
    const detail = typeof payload?.error === 'string' ? payload.error : payload?.error?.message;
    throw new Error(payload?.message || detail || `请求失败（HTTP ${response.status}）`);
  }
  if (!payload || typeof payload !== 'object') throw new Error('插件返回了无效响应');
  return payload as T;
}
