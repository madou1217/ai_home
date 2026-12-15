import { checkWebUiAuthFailure } from './api';
import { awaitControlOperation } from './control-operation';
import { buildAuthorizedWebUiHeaders, isTransportTargetStillValid, resolveActiveTransportTarget, type WebUiTransportTarget } from './webui-auth-transport';

// Bind the device and authenticated path for the initial request and all
// receipt reads. A legacy server can still reply synchronously.
export async function runBoundCommand<T>(
  path: string, kind: 'app_desk' | 'app_desk_snapshot' | 'requirement_stage' | 'requirement_catalog', body: unknown,
  target: WebUiTransportTarget, send: typeof fetch = fetch, signal?: AbortSignal
): Promise<T> {
  const checkTarget = () => {
    if (!isTransportTargetStillValid(target) || resolveActiveTransportTarget().scopeKey !== target.scopeKey) {
      throw new Error('操作设备已切换，请在原设备核对结果');
    }
  };
  const snapshot = kind === 'app_desk_snapshot';
  const discovery = snapshot || kind === 'requirement_catalog';
  const timeoutMs = snapshot ? 3000 : discovery ? 35000 : 130000;
  const request: RequestInit = discovery ? { method: 'GET', signal } : {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body)
  };
  const run = () => awaitControlOperation<T>(path, kind, request, timeoutMs, async (url, init) => {
    checkTarget();
    const response = await send(url, {
      ...init, mode: 'same-origin', cache: 'no-store', headers: buildAuthorizedWebUiHeaders(init.headers, target)
    });
    const payload = await response.json().catch(() => null);
    init.signal?.throwIfAborted();
    checkTarget();
    if (!response.ok || payload?.ok === false) {
      checkWebUiAuthFailure(response.status, payload, target.isRemote ? target.serverId : '');
      // Preserve preflight details and status codes (including stale revisions).
      throw Object.assign(new Error(payload?.message || `操作失败（HTTP ${response.status}）`), {
        response: { status: response.status, data: payload }
      });
    }
    return { status: response.status, payload };
  });
  try {
    return await run();
  } catch (error) {
    if (error instanceof TypeError || error instanceof DOMException || (error as Error)?.name === 'TimeoutError') {
      if (snapshot) throw Object.assign(new Error('暂时无法连接服务'), { code: 'ERR_NETWORK', cause: error });
      if (discovery) throw new Error('原生目录读取中断，请刷新账号与模型');
      throw new Error('无法确认操作结果，请刷新原设备状态核实，勿重复提交');
    }
    throw error;
  }
}
