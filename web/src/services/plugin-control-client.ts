import { awaitControlOperation } from './control-operation';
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
  // Only these control-plane routes support receipts. Do not opt uploads,
  // arbitrary plugin invocations, or receipt reads into submission.
  const method = init.method?.toUpperCase() || 'GET';
  if (method === 'GET' && /^\/v1\/management\/webui\/plugins\/network-connectors(?:\?[^#]*)?$/.test(path)) {
    const query = new URL(path, window.location.origin).searchParams;
    if (Array.from(query.keys()).every(key => key === 'contributionId')) {
      return readHostInventory<T>(path, target, 30000, init);
    }
  }
  if (method === 'POST') {
    if (/^\/v1\/management\/plugins\/instances\/[^/?#]+\/(enable|disable)$/.test(path)) {
      return submitControlOperation<T>(path, 'plugin_instance', init, target, 130000);
    }
    if (/^\/v1\/management\/webui\/plugins\/network-connectors\/[^/?#]+$/.test(path)) {
      return submitControlOperation<T>(path, 'network_connector', init, target, 670000, allowOperationFailure);
    }
    if (path === '/v1/management/webui/clipboard/transports/probe') {
      return submitControlOperation<T>(path, 'clipboard_probe', init, target, 45000);
    }
  }
  const { payload } = await fetchControlJson(path, init, target, allowOperationFailure);
  return payload as T;
}

type ResponseErrorHandler = (status: number, data: unknown, serverId: string) => void;

async function fetchControlJson(
  path: string,
  init: RequestInit = {},
  target: WebUiTransportTarget = resolveActiveTransportTarget(),
  allowOperationFailure = false,
  onResponseError?: ResponseErrorHandler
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
    if (!response.ok) onResponseError?.(response.status, payload, target.isRemote ? target.serverId : '');
    const detail = typeof payload?.error === 'string' ? payload.error : payload?.error?.message;
    throw new Error(payload?.message || detail || `请求失败（HTTP ${response.status}）`);
  }
  // On an older entry server a remote read might succeed without checking
  // the binding. Do not unlock the editor on such an unverified response.
  if (init.headers && new Headers(init.headers).has('x-aih-expected-endpoint')
      && response.headers.get('x-aih-endpoint-bound') !== '1') {
    throw new Error('入口 Server 尚不能核对远端设备地址，请先更新入口 Server');
  }
  if (!payload || typeof payload !== 'object') throw new Error('插件返回了无效响应');
  return { payload, status: response.status };
}

// Only opt-in, idempotent inventory reads support deferred completion. Never
// replay a write, switch devices, or reset the deadline between polls.
export async function readHostInventory<T = any>(
  path: string,
  target: WebUiTransportTarget = resolveActiveTransportTarget(),
  timeoutMs = 30000,
  { onResponseError, ...init }: RequestInit & { onResponseError?: ResponseErrorHandler } = {}
): Promise<T> {
  const deadline = operationDeadline(timeoutMs, init.signal);
  const url = new URL(path, window.location.origin);
  url.searchParams.set('async', '1');
  let attempt = 0;
  for (;;) {
    deadline.throwIfAborted();
    let lastStatus = 0;
    let lastPayload: any = null;
    let result: { payload: any; status: number };
    try {
      result = await fetchControlJson(url.pathname + url.search, {
        ...init, method: 'GET', redirect: 'error',
        // An older server may not implement async reads. Only apply the
        // shorter per-poll timeout once the server acknowledges discovery.
        signal: attempt ? AbortSignal.any([deadline, AbortSignal.timeout(5000)]) : deadline
      }, target, false, (status, payload) => {
        lastStatus = status;
        lastPayload = payload;
      });
    } catch (error) {
      // Idempotent inventory GETs ride out brief server restarts (503
      // server_restarting) and listener handoff resets within the original
      // deadline instead of failing the whole read on the first blip.
      if (deadline.aborted || init.signal?.aborted) throw error;
      const restarting = lastStatus === 503 || lastPayload?.error === 'server_restarting';
      const transportReset = error instanceof TypeError && lastStatus === 0;
      if (!restarting && !transportReset) {
        if (lastStatus > 0 && onResponseError) {
          onResponseError(lastStatus, lastPayload, target.isRemote ? target.serverId : '');
        }
        throw error;
      }
      url.searchParams.delete('refresh');
      const retryDelay = Math.min(1000, 200 * 2 ** Math.min(attempt, 3));
      attempt++;
      await new Promise(resolve => setTimeout(resolve, retryDelay));
      continue;
    }
    const { payload, status } = result;
    if (status === 200 && payload.pending !== true) return payload as T;
    if (status !== 202 || payload.kind !== 'host_discovery' || payload.pending !== true) {
      throw new Error('主机探测响应状态无效');
    }
    url.searchParams.delete('refresh');
    // A hidden tab may defer even a zero-delay timer for a second. If the
    // server explicitly allows it, join the pending GET immediately once.
    // Later polls still back off, under the original device and deadline.
    if (attempt === 0 && payload.retryAfterMs === 0) {
      attempt++;
      continue;
    }
    const hint = Number(payload.retryAfterMs) || 200;
    const delay = Math.min(1000, Math.max(35, hint, Math.min(200, 35 * 2 ** Math.min(attempt, 3))));
    attempt++;
    await new Promise(resolve => setTimeout(resolve, delay));
  }
}

// Unlike host discovery, a native inventory query has a specific receipt.
// Poll that ID on the original device rather than launching another process.
export function readControlOperation<T>(
  path: string, kind: string, target: WebUiTransportTarget, timeoutMs: number,
  onResponseError?: ResponseErrorHandler
): Promise<T> {
  return awaitControlOperation<T>(path, kind, { method: 'GET' }, timeoutMs,
    (url, request) => fetchControlJson(url, request, target, false, onResponseError));
}

// Submit exactly once. A pending command has an opaque ID; never infer
// success from a 202 or retry the POST after a timeout or a target change.
export async function runControlOperation<T = any>(
  path: string,
  kind: string,
  body: unknown,
  timeoutMs: number,
  target: WebUiTransportTarget = resolveActiveTransportTarget()
): Promise<T> {
  return submitControlOperation<T>(path, kind, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body)
  }, target, timeoutMs);
}

function operationDeadline(timeoutMs: number, signal?: AbortSignal | null) {
  const timeout = AbortSignal.timeout(timeoutMs);
  return signal ? AbortSignal.any([timeout, signal]) : timeout;
}

async function submitControlOperation<T>(
  path: string,
  kind: string,
  init: RequestInit,
  target: WebUiTransportTarget,
  timeoutMs: number,
  allowOperationFailure = false
): Promise<T> {
  return awaitControlOperation<T>(path, kind, init, timeoutMs,
    (url, request) => fetchControlJson(url, request, target, allowOperationFailure), allowOperationFailure);
}
