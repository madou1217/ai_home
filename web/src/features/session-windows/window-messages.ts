import { requestPluginControlJson } from '@/services/plugin-control-client';
import { isSameServerOrigin, type WebUiTransportTarget } from '@/services/webui-auth-transport';

export interface WindowMessage {
  id: string;
  requestId?: string;
  from: string;
  to: string;
  body: string;
  createdAt: string;
  replyTo?: string;
  acknowledgedAt?: string;
}

function endpoint(key: string) {
  return `/v0/webui/collaboration/windows/${encodeURIComponent(key)}/messages`;
}

function headers(target: WebUiTransportTarget) {
  const result = new Headers();
  if (target.isRemote) {
    if (!target.remoteEndpoint || isSameServerOrigin(target.remoteEndpoint, window.location.origin)) {
      throw new Error('无法确认远端设备地址');
    }
    result.set('x-aih-expected-endpoint', target.remoteEndpoint);
  }
  return result;
}

interface Receipt {
  ok: boolean;
  sessionKey: string;
}

function validMessage(item: WindowMessage, key: string) {
  return typeof item?.id === 'string' && item.id.length > 0 && typeof item.body === 'string'
    && typeof item.createdAt === 'string' && Number.isFinite(Date.parse(item.createdAt))
    && (item.acknowledgedAt === undefined || (typeof item.acknowledgedAt === 'string' && Number.isFinite(Date.parse(item.acknowledgedAt))))
    && ((item.from === key && item.to === 'webui' && typeof item.replyTo === 'string')
      || (item.from === 'webui' && item.to === key && typeof item.requestId === 'string'));
}

export async function readConversation(target: WebUiTransportTarget, key: string, signal: AbortSignal) {
  const result = await requestPluginControlJson<Receipt & { messages: WindowMessage[] }>(
    endpoint(key), { signal, headers: headers(target), redirect: 'error' }, target,
  );
  if (!result.ok || result.sessionKey !== key || !Array.isArray(result.messages)
    || !result.messages.every((item) => validMessage(item, key))) throw new Error('无法核对目标窗口');
  return result.messages;
}

export async function sendNote(target: WebUiTransportTarget, key: string, body: string, requestId: string) {
  const requestHeaders = headers(target);
  requestHeaders.set('Content-Type', 'application/json');
  const result = await requestPluginControlJson<Receipt & { message: WindowMessage }>(endpoint(key), {
    method: 'POST', headers: requestHeaders, redirect: 'error',
    body: JSON.stringify({ body, requestId }),
    signal: AbortSignal.timeout(15000),
  }, target);
  if (!result.ok || result.sessionKey !== key || !validMessage(result.message, key)
    || result.message.requestId !== requestId || result.message.from !== 'webui' || result.message.body !== body) {
    throw new Error('未收到目标窗口的投递记录');
  }
  return result.message;
}
