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
  timeoutMs = 30000,
  init: RequestInit = {}
): Promise<T> {
  const deadline = operationDeadline(timeoutMs, init.signal);
  const url = new URL(path, window.location.origin);
  url.searchParams.set('async', '1');
  let attempt = 0;
  for (;;) {
    deadline.throwIfAborted();
    const { payload, status } = await fetchControlJson(url.pathname + url.search, {
      ...init, method: 'GET', redirect: 'error',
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
  // The connector caller sets an RPC-specific timeout for legacy synchronous
  // servers. After a 202 the host owns the command; its overall deadline also
  // covers descriptor/status discovery. Never reset that clock between GETs.
  const deadline = AbortSignal.timeout(timeoutMs);
  const submission = init.signal ? AbortSignal.any([deadline, init.signal]) : deadline;
  const url = new URL(path, window.location.origin);
  url.searchParams.set('async', '1');
  let next = await fetchControlJson(url.pathname + url.search, {
    ...init, signal: submission, redirect: 'error'
  }, target, allowOperationFailure);
  const checkCancellation = () => {
    if (kind !== 'network_connector' || init.signal?.reason?.name !== 'TimeoutError') init.signal?.throwIfAborted();
  };
  let operationId: string | undefined;
  let attempt = 0;
  while (next.status === 202) {
    const pending = next.payload;
    if (pending.kind !== kind || pending.pending !== true
        || typeof pending.operationId !== 'string' || !/^[0-9a-f]{32}$/.test(pending.operationId)
        || (operationId && operationId !== pending.operationId)) {
      throw new Error('操作进度响应无效');
    }
    operationId = pending.operationId;
    url.searchParams.delete('async');
    url.searchParams.set('operationId', pending.operationId);
    // An OS permission prompt may remain open for minutes.
    const slow = kind === 'network_connector' || kind === 'plugin_instance';
    const backoff = 35 * 2 ** Math.min(attempt++, slow ? 6 : 3);
    const delay = Math.min(2000, Math.max(backoff, Number(pending.retryAfterMs) || 35));
    await new Promise(resolve => setTimeout(resolve, delay));
    try {
      const signal = kind === 'network_connector' ? deadline : submission;
      signal.throwIfAborted();
      checkCancellation();
      next = await fetchControlJson(url.pathname + url.search, {
        signal: AbortSignal.any([signal, AbortSignal.timeout(5000)]), redirect: 'error'
      }, target, allowOperationFailure);
      checkCancellation();
    } catch (error) {
      if (error instanceof TypeError || error instanceof DOMException) {
        throw new Error('操作已受理，暂时无法确认结果，请刷新状态核实，勿重复提交');
      }
      throw error;
    }
  }
  const failedOperation = allowOperationFailure && next.payload.ok === false;
  if (next.status !== 200 || next.payload.pending === true || (!failedOperation && next.payload.ok !== true)
      || (operationId && next.payload.operationId !== operationId)) {
    throw new Error('没有收到操作完成结果');
  }
  if (kind === 'clipboard_probe' && (!Array.isArray(next.payload.transports) || !next.payload.transports.length)) {
    throw new Error('未收到路径探测结果');
  }
  return next.payload as T;
}
