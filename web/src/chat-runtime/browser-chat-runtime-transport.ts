import {
  fetchAuthorizedWebUiBlob,
  fetchAuthorizedWebUiResource,
  guardedWebUiEventSource,
  resolveActiveTransportTarget,
  type WebUiTransportTarget,
} from '../services/webui-auth-transport';
import { ChatRuntimeApiClient } from './api-client';
import type { ChatRuntimeTransport } from './api-types';

export const browserChatRuntimeTransport: ChatRuntimeTransport = {
  fetch: fetchAuthorizedWebUiResource,
  fetchBlob: fetchAuthorizedWebUiBlob,
  openEvents: (path) => guardedWebUiEventSource(path),
};

export function createBrowserChatRuntimeApiClient(): ChatRuntimeApiClient {
  return new ChatRuntimeApiClient(browserChatRuntimeTransport);
}

/** A multi-page directory must not follow a server change between requests. */
export function createBrowserSessionDirectoryClient(target: WebUiTransportTarget) {
  const client = new ChatRuntimeApiClient({
    ...browserChatRuntimeTransport,
    fetch: (input, init) => {
      const active = resolveActiveTransportTarget();
      if (active.serverId !== target.serverId || active.scopeKey !== target.scopeKey) {
        return Promise.reject(new Error('chat_directory_target_changed'));
      }
      return fetchAuthorizedWebUiResource(input, init, target);
    },
  });
  return {
    listSessions: client.listSessions.bind(client),
    listSessionDirectory: client.listSessionDirectory.bind(client),
  };
}
