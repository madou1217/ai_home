import {
  fetchAuthorizedWebUiResource,
  guardedWebUiEventSource,
  isTransportTargetStillValid,
  resolveActiveTransportTarget,
  type WebUiTransportTarget,
} from '../services/webui-auth-transport';
import { awaitControlOperation } from '../services/control-operation';
import { ChatRuntimeApiClient, ChatRuntimeApiError } from './api-client';
import type { ChatRuntimeCommand } from './types';
import type { ChatRuntimeTransport } from './api-types';

// Capture the device at session open, not after an upload/reconnect has finished.
function boundTransport(target: WebUiTransportTarget): ChatRuntimeTransport {
  const checkTarget = () => {
    const active = resolveActiveTransportTarget();
    if (!isTransportTargetStillValid(target) || active.scopeKey !== target.scopeKey || active.serverId !== target.serverId) {
      throw new Error('操作设备已切换，请在原设备核对会话。');
    }
  };
  const request: ChatRuntimeTransport['fetch'] = async (url, init) => {
    checkTarget();
    const response = await fetchAuthorizedWebUiResource(url, { ...init, redirect: 'error' }, target);
    checkTarget();
    return response;
  };
  return {
    fetch: request,
    submitTurn: (path, command) => submitTurn(path, command, request, checkTarget),
    fetchBlob: async (url, init) => {
      const response = await request(url, init);
      if (!response.ok) throw new Error(`authorized_media_http_${response.status}`);
      const blob = await response.blob();
      checkTarget();
      return blob;
    },
    openEvents: (path) => {
      checkTarget();
      return guardedWebUiEventSource(path, { target });
    },
  };
}

// Only the initial request contains the message. A lost acknowledgement is
// not a rejection: never replay the POST or trust a proxy's error as a receipt.
async function submitTurn(
  path: string, command: ChatRuntimeCommand, request: ChatRuntimeTransport['fetch'], checkTarget: () => void,
): Promise<Record<string, unknown>> {
  checkTarget();
  try {
    const result = await awaitControlOperation<Record<string, unknown>>(path, 'chat_turn', {
      method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify(command),
    }, 130000, async (url, init) => {
      const response = await request(url, { ...init, cache: 'no-store' });
      const payload = await response.json().catch(() => null);
      init.signal?.throwIfAborted();
      checkTarget();
      const initial = init.method === 'POST';
      if (!response.ok || payload?.ok === false) {
        const expected = new URL(url, window.location.origin).searchParams.get('operationId');
        const bound = payload?.sessionId === command.sessionId && payload?.commandId === command.commandId;
        if (payload?.ok !== false || typeof payload.error !== 'string' || !payload.error
          || (initial && !bound && (response.status >= 500 || response.status === 408 || response.status < 400))
          || (!initial && (!expected || payload.operationId !== expected || !bound))) {
          throw new Error('chat_dispatch_unconfirmed');
        }
        throw new ChatRuntimeApiError(payload.error, response.status, payload.details,
          typeof payload.message === 'string' && payload.message ? payload.message : payload.error);
      }
      // Previous servers ignore async=1 and return their completed dispatch as 202.
      const legacy = initial && response.status === 202 && payload?.ok === true
        && payload.pending === undefined && payload.operationId === undefined;
      return { status: legacy ? 200 : response.status, payload };
    });
    const turn = result.result as Record<string, unknown> | null;
    if (result.sessionId !== command.sessionId || result.commandId !== command.commandId
      || typeof turn?.turnId !== 'string' || !turn.turnId.trim()
      || typeof turn.runId !== 'string' || !turn.runId.trim()) throw new Error('chat_dispatch_unconfirmed');
    return result;
  } catch (error) {
    if (error instanceof ChatRuntimeApiError) throw error;
    throw new Error('无法确认消息是否已提交，请在原设备刷新会话核对，勿重复发送。');
  }
}

export function createBrowserChatRuntimeApiClient(target = resolveActiveTransportTarget()): ChatRuntimeApiClient {
  return new ChatRuntimeApiClient(boundTransport(target));
}

/** A multi-page directory must not follow a server change between requests. */
export function createBrowserSessionDirectoryClient(target: WebUiTransportTarget) {
  const client = createBrowserChatRuntimeApiClient(target);
  return {
    listSessions: client.listSessions.bind(client),
    listSessionDirectory: client.listSessionDirectory.bind(client),
  };
}
