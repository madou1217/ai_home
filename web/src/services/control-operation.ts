// The transport owns routing, authentication and typed HTTP failures. Only
// this function may switch from one submission to receipt-only GETs.
export async function awaitControlOperation<T>(
  path: string,
  kind: string,
  init: RequestInit,
  timeoutMs: number,
  send: (url: string, request: RequestInit) => Promise<{ status: number; payload: Record<string, unknown> }>,
  allowOperationFailure = false
): Promise<T> {
  // The connector caller sets an RPC-specific timeout for legacy synchronous
  // servers. After a 202 the host owns the command; its overall deadline also
  // covers descriptor/status discovery. Never reset that clock between GETs.
  const deadline = AbortSignal.timeout(timeoutMs);
  const submission = init.signal ? AbortSignal.any([deadline, init.signal]) : deadline;
  const url = new URL(path, window.location.origin);
  url.searchParams.set('async', '1');
  let next = await send(url.pathname + url.search, {
    ...init, signal: submission, redirect: 'error'
  });
  const checkCancellation = () => {
    if (kind !== 'network_connector' || init.signal?.reason?.name !== 'TimeoutError') init.signal?.throwIfAborted();
  };
  let operationId: string | undefined;
  let attempt = 0;
  while (next.status === 202) {
    const pending = next.payload;
    if (!pending || pending.kind !== kind || pending.pending !== true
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
      next = await send(url.pathname + url.search, {
        signal: AbortSignal.any([signal, AbortSignal.timeout(5000)]), redirect: 'error'
      });
      checkCancellation();
    } catch (error) {
      if (kind === 'app_desk_snapshot') throw error;
      if (error instanceof TypeError || error instanceof DOMException) {
        throw new Error('操作已受理，暂时无法确认结果，请刷新状态核实，勿重复提交');
      }
      throw error;
    }
  }
  if (!next.payload) throw new Error('没有收到操作完成结果');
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
