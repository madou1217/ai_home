import { isPluginTargetCurrent } from '@/services/plugin-control-client';
import {
  fetchAuthorizedWebUiResource,
  isSameServerOrigin,
  isTransportTargetStillValid,
  type WebUiTransportTarget
} from '@/services/webui-auth-transport';

export interface ViewAction {
  name: string;
  label: string;
  mode: 'read' | 'write' | 'confirm';
}

export interface View {
  id: string;
  title: string;
  pluginId: string;
  instanceId: string;
  contributionId: string;
  publisher: string;
  generation: number;
  digest: string;
  actions: ViewAction[];
  retireAction?: string;
  statePath?: string;
}

export interface ViewAsset {
  name: 'js' | 'css';
  size: number;
  sha256: string;
}

interface ViewCall {
  handle: string;
  requestId: string;
  action: string;
  params: object;
  ticket?: string;
}

type CallResult = { value: unknown } | { confirmation: { ticket: string; summary: string } };
export const maxCallBytes = 256 * 1024;
export const byteLength = (text: string) => new TextEncoder().encode(text).length;
export const randomId = () => Array.from(crypto.getRandomValues(new Uint8Array(16)), n => n.toString(16).padStart(2, '0')).join('');

export class ViewError extends Error {
  constructor(readonly code: string, message: string, readonly fatal = false) {
    super(message);
  }
}

export function expiredView() {
  return new ViewError('plugin_ui_expired', '插件界面已失效，请重新打开。', true);
}

function validView(view: View) {
  return view && [view.id, view.title, view.pluginId, view.instanceId, view.contributionId, view.publisher, view.digest]
    .every(value => typeof value === 'string' && value.trim() !== '')
    && Number.isSafeInteger(view.generation) && view.generation > 0
    && Array.isArray(view.actions) && view.actions.length <= 128
    && new Set(view.actions.map(action => action.name)).size === view.actions.length
    && view.actions.every(({ name, label, mode }) => typeof name === 'string' && /^[a-zA-Z][a-zA-Z0-9_.-]{0,95}$/.test(name)
      && typeof label === 'string' && label.trim() && ['read', 'write', 'confirm'].includes(mode));
}

export function sameView(view: View, other: View) {
  return view.id === other.id && view.generation === other.generation && view.digest === other.digest
    && view.pluginId === other.pluginId && view.instanceId === other.instanceId
    && view.contributionId === other.contributionId && view.publisher === other.publisher
    && view.title === other.title && view.retireAction === other.retireAction && view.statePath === other.statePath
    && view.actions.length === other.actions.length && view.actions.every(({ name, label, mode }, i) =>
      name === other.actions[i].name && label === other.actions[i].label && mode === other.actions[i].mode);
}

export function pluginViewAPI(target: WebUiTransportTarget) {
  // An expired handle and an expired ticket both return 409. Only the latter
  // allows the view to keep running. Never retry a call here.
  async function post<T>(kind: string, args: object, signal?: AbortSignal): Promise<T> {
    const closing = kind === 'close';
    const checkTarget = () => {
      if (!(closing ? isTransportTargetStillValid(target) : isPluginTargetCurrent(target))) throw expiredView();
    };
    checkTarget();
    const headers = new Headers({ 'Content-Type': 'application/json' });
    if (target.isRemote) {
      if (!target.serverId || !target.remoteEndpoint || isSameServerOrigin(target.remoteEndpoint, window.location.origin)) {
        throw new ViewError('plugin_ui_target', '无法核对远端设备地址，请重新选择设备。', true);
      }
      headers.set('x-aih-expected-endpoint', target.remoteEndpoint);
    }
    const body = JSON.stringify({ ...args, kind });
    if (kind === 'call' && byteLength(body) > maxCallBytes) throw new ViewError('plugin_ui_invalid', '请求超过 256 KiB。');
    const timeout = AbortSignal.timeout(kind === 'call' ? 10000 : 15000);
    const deadline = signal ? AbortSignal.any([signal, timeout]) : timeout;
    const response = await fetchAuthorizedWebUiResource('/v1/management/webui/plugins/ui', {
      method: 'POST', headers, body, signal: deadline, cache: 'no-store', redirect: 'error', keepalive: closing
    }, target);
    const text = await response.text();
    deadline.throwIfAborted();
    if (target.isRemote && response.headers.get('x-aih-endpoint-bound') !== '1') {
      throw new ViewError('plugin_ui_target', '远端设备地址已变更或入口未核对地址，请重新选择设备。', true);
    }
    if (kind === 'call' && byteLength(text) > maxCallBytes) throw new ViewError('plugin_ui_response_invalid', '响应超过 256 KiB。');
    let payload;
    try { payload = JSON.parse(text); } catch { payload = null; }
    if (kind === 'open' && response.ok && typeof payload?.handle === 'string' && !isPluginTargetCurrent(target)) {
      // A target switch raced open. Only the original pinned route may close it.
      void post('close', { handle: payload.handle }).catch(() => {});
    }
    checkTarget();
    if (!response.ok) {
      if (response.status === 409 && payload?.error === 'plugin_ui_expired') throw expiredView();
      if (response.status === 401 || response.status === 403) throw new ViewError('plugin_ui_denied', '设备授权已失效。', true);
      const code = typeof payload?.error === 'string' && /^[a-zA-Z0-9_.-]{1,96}$/.test(payload.error) ? payload.error : 'plugin_ui_error';
      if (code === 'server_proxy_endpoint_changed' || code === 'server_proxy_profile_not_found') throw expiredView();
      const message = code.startsWith('plugin_') && typeof payload?.message === 'string'
        ? payload.message : `插件请求失败（HTTP ${response.status}）`;
      throw new ViewError(code, message);
    }
    if (!payload || typeof payload !== 'object' || Array.isArray(payload)) throw new ViewError('plugin_ui_invalid', '插件界面响应无效。', true);
    return payload;
  }

  return {
    list: async (signal?: AbortSignal) => {
      const { views } = await post<{ views: View[] }>('list', {}, signal);
      if (!Array.isArray(views) || !views.every(validView)) throw new ViewError('plugin_ui_invalid', '插件界面描述无效。', true);
      return views;
    },
    open: (id: string, signal?: AbortSignal) => post<{ handle: string; view: View; assets: ViewAsset[] }>('open', { id }, signal),
    asset: (handle: string, name: ViewAsset['name'], offset: number, signal: AbortSignal) =>
      post<{ data: string }>('asset', { handle, name, offset }, signal),
    call: (request: ViewCall, signal: AbortSignal) => post<CallResult>('call', request, signal),
    close: (handle: string) => post<{ ok: true }>('close', { handle })
  };
}

export type ViewAPI = ReturnType<typeof pluginViewAPI>;
