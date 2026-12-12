import { checkWebUiAuthFailure } from '@/services/api';
import { awaitControlOperation } from '@/services/control-operation';
import { buildAuthorizedWebUiHeaders, isTransportTargetStillValid, resolveActiveTransportTarget } from '@/services/webui-auth-transport';
import { withDeskFetch } from './desk-network';

// Keep the device, management path and auth context bound across the initial
// command and every read. Never send a second POST, even to a legacy server.
export async function runDeskCommand<T>(path: string, body: unknown): Promise<T> {
  const target = resolveActiveTransportTarget();
  const checkTarget = () => {
    if (!isTransportTargetStillValid(target) || resolveActiveTransportTarget().scopeKey !== target.scopeKey) {
      throw new Error('操作设备已切换，请在原设备核对结果');
    }
  };
  const run = (send: typeof fetch) => awaitControlOperation<T>(path, 'app_desk', {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body)
  }, 130000, async (url, init) => {
    checkTarget();
    const response = await send(url, {
      ...init, mode: 'same-origin', cache: 'no-store', headers: buildAuthorizedWebUiHeaders(init.headers, target)
    });
    const payload = await response.json().catch(() => null);
    init.signal?.throwIfAborted();
    checkTarget();
    if (!response.ok || payload?.ok === false) {
      checkWebUiAuthFailure(response.status, payload, target.isRemote ? target.serverId : '');
      // Preserve structured preflight errors for the explicit override dialog.
      throw Object.assign(new Error(payload?.message || `操作失败（HTTP ${response.status}）`), {
        response: { status: response.status, data: payload }
      });
    }
    return { status: response.status, payload };
  });
  try {
    return await (target.isRemote ? run(fetch) : withDeskFetch(run));
  } catch (error) {
    if (error instanceof TypeError || error instanceof DOMException) {
      throw new Error('无法确认操作结果，请刷新看台核实，勿重复提交');
    }
    throw error;
  }
}
