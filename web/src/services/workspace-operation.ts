import { awaitControlOperation } from './control-operation';
import {
  fetchAuthorizedWebUiResource,
  isTransportTargetStillValid,
  resolveActiveTransportTarget,
  type WebUiTransportTarget
} from './webui-auth-transport';

type Params = Record<string, string | number | undefined>;
type AuthFailure = (status: number, data: unknown, serverId: string) => void;

export class RestoreUnconfirmed extends Error {
  constructor(accepted: boolean) {
    super(`${accepted ? '撤销已受理，但' : ''}暂时无法确认撤销结果。请在原设备核对工作区，勿重复提交。`);
    this.name = 'RestoreUnconfirmed';
  }
}

// Keep the target pinned for the entire operation. Only the initial request
// can carry a restore body; all subsequent requests are receipt GETs.
function workspaceRequest<T>(
  path: string,
  init: RequestInit,
  target: WebUiTransportTarget,
  onAuthFailure?: AuthFailure
): Promise<T> {
  const checkTarget = () => {
    if (!isTransportTargetStillValid(target) || resolveActiveTransportTarget().scopeKey !== target.scopeKey) {
      throw new Error('工作区所在设备已切换，请刷新后重试');
    }
  };
  let submitted = false;
  let accepted = false;
  // One deadline across submission and receipt GETs: 75s worker budget plus delivery time.
  return awaitControlOperation<T>(path, 'workspace', init, 85000, async (url, request) => {
    checkTarget();
    if (request.method === 'POST') submitted = true;
    const response = await fetchAuthorizedWebUiResource(url, { ...request, cache: 'no-store' }, target);
    if (submitted && response.status === 202) accepted = true;
    if (response.status === 200 && url.startsWith('/v0/webui/fs/media?')) {
      if (!response.headers.get('content-type')?.startsWith('image/')) throw new Error('文件预览响应无效');
      const blob = await response.blob();
      checkTarget();
      return { status: 200, payload: { ok: true, operationId: response.headers.get('x-aih-operation-id'), blob } };
    }
    const payload = await response.json().catch(() => null);
    checkTarget();
    if (!response.ok || payload?.ok === false) {
      onAuthFailure?.(response.status, payload, target.isRemote ? target.serverId : '');
      const detail = payload?.message || payload?.error?.message || payload?.error;
      // Preserve the access/trust and unknown-project contracts of the file panels.
      throw Object.assign(new Error(String(detail || `工作区请求失败（HTTP ${response.status}）`)), {
        response: { status: response.status, data: payload }
      });
    }
    return { status: response.status, payload };
  }).catch((error) => {
    const status = error?.response?.status;
    // A lost reply (including target changes during polling) does not undo
    // a submitted restore. Only a direct client rejection is definitive.
    if (submitted && (accepted || !(status >= 400 && status < 500))) {
      throw new RestoreUnconfirmed(accepted);
    }
    throw error;
  });
}

export function workspaceClient(onAuthFailure: AuthFailure) {
  return <T>(
    path: string,
    params: Params = {},
    target = resolveActiveTransportTarget(),
    restore?: { commit: string }
  ): Promise<T> => {
    const query = new URLSearchParams();
    for (const [name, value] of Object.entries(params)) {
      if (value !== undefined) query.set(name, String(value));
    }
    const init: RequestInit = restore ? {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ commit: restore.commit })
    } : { method: 'GET' };
    return workspaceRequest(`/v0/webui/${path}?${query}`, init, target, onAuthFailure);
  };
}

export async function readWorkspaceMedia(source: string, signal: AbortSignal): Promise<Blob> {
  const result = await workspaceRequest<{ blob: Blob }>(source, { signal }, resolveActiveTransportTarget());
  return result.blob;
}
