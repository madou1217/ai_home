import { guardedWebUiEventSource, type WebUiTransportTarget } from '../../services/webui-auth-transport';
import type { RequirementSnapshot } from './requirements-api';

export function watchRequirementSnapshots(receive: (value: RequirementSnapshot) => void, onError: () => void,
  target?: WebUiTransportTarget) {
  // The server emits a heartbeat every 25 s, even when no card changes.
  const source = guardedWebUiEventSource('/v0/webui/requirements/watch', { target, silenceTimeoutMs: 75_000 });
  const snapshot = (event: MessageEvent) => {
    try {
      const value = JSON.parse(event.data);
      const data = value?.snapshot ?? value;
      if (!Array.isArray(data?.requirements)) throw new Error('invalid_requirement_snapshot');
      receive(data);
    } catch { onError(); }
  };
  // The authenticated fetch transport exposes SSE data as a message. Native
  // EventSource transports retain the server's named snapshot event.
  source.onmessage = snapshot;
  source.addEventListener('snapshot', snapshot);
  source.onerror = onError;
  return source;
}
