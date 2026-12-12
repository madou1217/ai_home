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
  const { payload } = await fetchControlJson(path, init, target, allowOperationFailure);
  return payload as T;
}

async function fetchControlJson(
  path: string,
  init: RequestInit = {},
  target: WebUiTransportTarget = resolveActiveTransportTarget(),
  allowOperationFailure = false
) {
  const checkTarget = () => {
    if (!isPluginTargetCurrent(target)) throw new Error('操作设备已切换，请在当前设备重新操作');
  };
  checkTarget();
  const response = await fetchAuthorizedWebUiResource(path, { cache: 'no-store', ...init }, target);
  const payload = await response.json().catch(() => null);
  init.signal?.throwIfAborted();
  checkTarget();
  if (!response.ok || (!allowOperationFailure && payload?.ok === false)) {
    const detail = typeof payload?.error === 'string' ? payload.error : payload?.error?.message;
    throw new Error(payload?.message || detail || `请求失败（HTTP ${response.status}）`);
  }
  if (!payload || typeof payload !== 'object') throw new Error('插件返回了无效响应');
  return { payload, status: response.status };
}

// Only opt-in, idempotent inventory reads support deferred completion. Never
// replay a write, switch devices, or reset the deadline between polls.
export async function readHostInventory<T = any>(
  path: string,
  target: WebUiTransportTarget = resolveActiveTransportTarget(),
  timeoutMs = 30000
): Promise<T> {
  const deadline = AbortSignal.timeout(timeoutMs);
  const url = new URL(path, window.location.origin);
  url.searchParams.set('async', '1');
  let attempt = 0;
  for (;;) {
    deadline.throwIfAborted();
    const { payload, status } = await fetchControlJson(url.pathname + url.search, {
      // An older server may not implement async reads. Only apply the
      // shorter per-poll timeout once the server acknowledges discovery.
      signal: attempt ? AbortSignal.any([deadline, AbortSignal.timeout(5000)]) : deadline
    }, target);
    if (status === 200 && payload.pending !== true) return payload as T;
    if (status !== 202 || payload.kind !== 'host_discovery' || payload.pending !== true) {
      throw new Error('主机探测响应状态无效');
    }
    url.searchParams.delete('refresh');
    // Each GET has already waited for discovery. A first follow-up can
    // finish in the same 300 ms window. Back off for long-running probes.
    const hint = Number(payload.retryAfterMs) || 200;
    const delay = Math.min(1000, Math.max(35, hint, Math.min(200, 35 * 2 ** Math.min(attempt, 3))));
    attempt++;
    await new Promise(resolve => setTimeout(resolve, delay));
  }
}
