// An installed /ui/ worker can be unable to start (including to update
// itself). In that state even same-origin API requests can stall before reaching
// the server. /healthz is a scriptless JSON document outside its scope.
// Only the local desk may use this context; never retry a failed mutation.
import type { AxiosRequestConfig } from 'axios';

const HEALTH = '/healthz';
const LOCAL_APPS = '/v1/management/webui/apps';
let frame: HTMLIFrameElement | undefined;
let loading: Promise<void> | undefined;
let readers = 0;
let idle: number | undefined;

function needsNetworkContext() {
  if (typeof window === 'undefined' || !document.body
      || !['127.0.0.1', 'localhost', '[::1]'].includes(location.hostname)
      || navigator.serviceWorker?.controller?.scriptURL !== location.origin + '/ui/sw.js') return false;
  // The updated worker installs static network routes. Once the browser has
  // actually used one for this API origin it needs no compatibility context.
  return !performance.getEntriesByType('resource').some(entry =>
    (entry as PerformanceEntry & { workerMatchedSourceType?: string }).workerMatchedSourceType === 'network'
    && entry.name.startsWith(location.origin + '/v1/'));
}

function openNetworkContext() {
  const element = document.createElement('iframe');
  element.hidden = true;
  element.inert = true;
  element.referrerPolicy = 'no-referrer';
  element.setAttribute('sandbox', 'allow-same-origin');
  element.src = location.origin + HEALTH;
  frame = element;
  return new Promise<void>(resolve => {
    const finish = () => {
      window.clearTimeout(timer);
      element.onload = element.onerror = null;
      resolve();
    };
    const timer = window.setTimeout(finish, 120);
    element.onload = element.onerror = finish;
    document.body.appendChild(element);
  });
}

// A stable function avoids allocating a new Axios fetch adapter per poll.
// Pick one network stack *before* dispatch. Never retry an HTTP request.
async function deskFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const request = new Request(input, { ...init, mode: 'same-origin', redirect: 'error', cache: 'no-store' });
  const url = new URL(request.url);
  const read = request.method === 'GET' && (url.pathname === LOCAL_APPS || url.pathname.startsWith(LOCAL_APPS + '/'));
  const command = request.method === 'POST' && url.search === '?async=1'
    && /^\/v1\/management\/webui\/apps\/(?:launch|desk\/(?:cleanup|history\/clear|kill|renew|restart))$/.test(url.pathname);
  if (url.origin !== location.origin || !(read || command)) {
    throw new Error('无效的看台请求');
  }
  let direct: typeof fetch | undefined;
  try {
    loading ??= openNetworkContext();
    await loading;
    const client = frame?.contentWindow as (Window & typeof globalThis) | null;
    if (client && client.location.href === location.origin + HEALTH
        && client.document.contentType === 'application/json' && !client.navigator.serviceWorker?.controller) {
      direct = client.fetch.bind(client);
    }
  } catch { /* Embedding may be disabled. Keep the normal transport. */ }
  request.signal.throwIfAborted();
  return direct ? direct(request) : fetch(request);
}

export async function withDeskNetwork<T>(read: (config: AxiosRequestConfig) => Promise<T>): Promise<T> {
  return withDeskFetch(send => read(send === deskFetch ? { adapter: 'fetch', env: { fetch: deskFetch } } : {}));
}

export async function withDeskFetch<T>(run: (send: typeof fetch) => Promise<T>): Promise<T> {
  if (!needsNetworkContext()) return run(fetch);
  readers++;
  window.clearTimeout(idle);
  try {
    return await run(deskFetch);
  } finally {
    if (--readers === 0) {
      // Keep the context for the next tick, never remove it mid-body.
      idle = window.setTimeout(() => {
        frame?.remove();
        frame = undefined;
        loading = undefined;
      }, 5000);
    }
  }
}
