import {
  fetchAuthorizedWebUiResource,
  isTransportTargetStillValid,
  resolveActiveTransportTarget,
  subscribeTransportTargetChange,
  type WebUiTransportTarget,
} from '@/services/webui-auth-transport';

export interface BrowserSurfaceEvent {
  type: string;
  frame?: number;
  data?: string;
  error?: string;
  width?: number;
  height?: number;
  controlToken?: string;
  imported?: number;
  skipped?: number;
}

export interface BrowserCapabilities {
  supported: boolean;
  scope?: string;
  scopes?: string[];
  hostOS?: string;
  hostArch?: string;
  reason?: string;
  capture?: boolean;
  pointer?: boolean;
  scroll?: boolean;
  text?: boolean;
  inputProtocol?: number;
  requiresUserStart?: boolean;
  mayActivateNativeWindow?: boolean;
  permissions?: string;
  browser?: { vendor: string; channel: string };
  transports?: string[];
}

const basePath = '/v0/webui/account-browser/live';
const maxEventBytes = 2 * 1024 * 1024;
const maxCommandBytes = 8 * 1024;
// Server failures are a closed vocabulary ({ok:false,error:<code>}). Only that
// code may cross into the UI; the body is never displayed or trusted further.
const failureCodePattern = /^[a-z][a-z0-9_]{2,63}$/;
const clampPointerDelta = (value: unknown) => Math.max(-2000, Math.min(2000, Number(value) || 0));

// Merge only adjacent same-gesture intents. Button/key/text boundaries and
// other commands stay in order; this keeps a 60Hz pointer stream to one
// in-flight command plus one latest pending position.
function coalesceBrowserCommand(tail: Record<string, unknown> | undefined, command: Record<string, unknown>): boolean {
  if (!tail) return false;
  if (tail.type === 'scroll' && command.type === 'scroll') {
    tail.deltaX = clampPointerDelta(Number(tail.deltaX || 0) + Number(command.deltaX || 0));
    tail.deltaY = clampPointerDelta(Number(tail.deltaY || 0) + Number(command.deltaY || 0));
    tail.frame = command.frame;
    return true;
  }
  if (tail.type === 'mouse' && command.type === 'mouse') {
    if (tail.action === 'move' && command.action === 'move') {
      tail.x = command.x;
      tail.y = command.y;
      tail.buttons = command.buttons;
      tail.modifiers = command.modifiers;
      tail.frame = command.frame;
      return true;
    }
    if (tail.action === 'wheel' && command.action === 'wheel') {
      tail.x = command.x;
      tail.y = command.y;
      tail.buttons = command.buttons;
      tail.modifiers = command.modifiers;
      tail.deltaX = clampPointerDelta(Number(tail.deltaX || 0) + Number(command.deltaX || 0));
      tail.deltaY = clampPointerDelta(Number(tail.deltaY || 0) + Number(command.deltaY || 0));
      tail.frame = command.frame;
      return true;
    }
  }
  if (tail.type === 'touch' && command.type === 'touch' && tail.action === 'move' && command.action === 'move') {
    tail.touches = command.touches;
    tail.modifiers = command.modifiers;
    tail.frame = command.frame;
    return true;
  }
  return false;
}

async function serverFailureCode(response: Response, fallback: string): Promise<string> {
  try {
    const body = await response.json() as { error?: unknown };
    const code = typeof body?.error === 'string' ? body.error.trim() : '';
    if (failureCodePattern.test(code)) return code;
  } catch (_error) {
    // An error response may have no JSON body; keep the status-based fallback.
  }
  return fallback;
}

// A bound transport never follows a changed selection to another execution
// host. Endpoints/keys are resolved by existing authenticated server routing.
function isCurrent(target: WebUiTransportTarget) {
  return isTransportTargetStillValid(target)
    && resolveActiveTransportTarget().scopeKey === target.scopeKey;
}

export async function readBrowserCapabilities(signal?: AbortSignal): Promise<BrowserCapabilities> {
  const target = resolveActiveTransportTarget();
  const response = await fetchAuthorizedWebUiResource(`${basePath}/capabilities`, {
    cache: 'no-store', signal,
  }, target);
  if (!response.ok) throw new Error(await serverFailureCode(response, `browser_capabilities_http_${response.status}`));
  const caps = await response.json();
  if (!isCurrent(target)) throw new Error('browser_server_changed');
  if (typeof caps?.supported !== 'boolean') throw new Error('browser_capabilities_invalid');
  return caps;
}

export type BrowserSurfaceScope = {
  scope?: 'task' | 'account' | 'job';
  provider?: string;
  accountRef?: string;
  authJob?: string;
  browser?: string;
  importBrowser?: string;
  importProfile?: string;
  importDomain?: string;
  width?: number;
  height?: number;
  useProxy?: boolean;
  /** Isolates concurrent task tabs; job/account scopes derive a profile instead. */
  instance?: string;
  /** First page for the surface; not part of the server scope body. */
  initialUrl?: string;
  /** Explicit start/wake takes over an existing lease for this session on the server. */
  takeover?: boolean;
};

export interface BrowserSessionSummary {
  id: string;
  kind: 'task' | 'job' | 'account';
  title: string;
  provider?: string;
  accountRef?: string;
  authJob?: string;
  browser?: string;
  browserVersion?: string;
  running: boolean;
  lastUrl?: string;
  updatedAtMs?: number;
  locale?: string;
  timezone?: string;
  hardwareConcurrency?: number;
  preview?: string;
  proxyMode?: string;
  proxySelector?: string;
  proxyLabel?: string;
}

export interface BrowserTab {
  title: string;
  url: string;
}

export interface BrowserRuntimeOption {
  id: string;
  label: string;
  version?: string;
  default?: boolean;
}

export interface BrowserCookieProfile {
  id: string;
  name: string;
  hasCookies: boolean;
}

export interface BrowserCookieSource {
  id: string;
  label: string;
  profiles: BrowserCookieProfile[];
}

export interface BrowserSources {
  cookieImportSupported: boolean;
  serverProxyAvailable: boolean;
  reason?: string;
  permissionHint?: string;
  runtimes: BrowserRuntimeOption[];
  cookieSources: BrowserCookieSource[];
}

export interface BrowserFingerprint {
  browserName: string;
  browserVersion: string;
  userAgent: string;
  platform: string;
  locale: string;
  timezone: string;
  hardwareConcurrency: number;
  deviceMemory: number;
  webglVendor: string;
  webglRenderer: string;
  browserId?: string;
  proxyMode?: string;
  proxySelector?: string;
  proxyLabel?: string;
}

export interface BrowserFingerprintPatch {
  locale?: string;
  timezone?: string;
  hardwareConcurrency?: number;
  deviceMemory?: number;
  webglRenderer?: string;
  browserId?: string;
  proxyMode?: string;
  proxySelector?: string;
  proxyLabel?: string;
}

export interface BrowserFileImportResult {
  imported: number;
  skipped: number;
}

export interface BrowserResume {
  available: boolean;
  url?: string;
  updatedAtMs?: number;
  browser?: string;
}

function scopeBodyFor(scopeBody: BrowserSurfaceScope): Record<string, unknown> {
  const body: Record<string, unknown> = scopeBody.scope === 'account'
    ? { scope: 'account', provider: scopeBody.provider, accountRef: scopeBody.accountRef }
    : scopeBody.scope === 'job'
      ? { scope: 'job', authJob: scopeBody.authJob }
      : { scope: 'task' };
  if (scopeBody.browser) body.browser = scopeBody.browser;
  if (scopeBody.width && scopeBody.height) {
    body.width = scopeBody.width;
    body.height = scopeBody.height;
  }
  if (scopeBody.useProxy) body.useProxy = true;
  if (scopeBody.instance) body.instance = scopeBody.instance;
  if (scopeBody.takeover) body.takeover = true;
  if (scopeBody.importBrowser && scopeBody.importProfile) {
    body.importBrowser = scopeBody.importBrowser;
    body.importProfile = scopeBody.importProfile;
    if (scopeBody.importDomain) body.importDomain = scopeBody.importDomain;
  }
  return body;
}

// Inventory of installed runtimes and readable cookie profiles. No browser is
// launched and no cookie value crosses this endpoint.
export async function readBrowserSources(signal?: AbortSignal): Promise<BrowserSources> {
  const target = resolveActiveTransportTarget();
  const response = await fetchAuthorizedWebUiResource(`${basePath}/sources`, {
    cache: 'no-store', signal,
  }, target);
  if (!response.ok) throw new Error(await serverFailureCode(response, `browser_sources_http_${response.status}`));
  const value = await response.json() as BrowserSources;
  if (!isCurrent(target)) throw new Error('browser_server_changed');
  if (!Array.isArray(value?.runtimes) || !Array.isArray(value?.cookieSources)) {
    throw new Error('browser_sources_invalid');
  }
  return value;
}

export async function readBrowserSessions(signal?: AbortSignal): Promise<BrowserSessionSummary[]> {
  const target = resolveActiveTransportTarget();
  const response = await fetchAuthorizedWebUiResource(`${basePath}/sessions`, {
    cache: 'no-store', signal,
  }, target);
  if (!response.ok) throw new Error(await serverFailureCode(response, `browser_sessions_http_${response.status}`));
  const value = await response.json() as { sessions?: BrowserSessionSummary[] };
  if (!isCurrent(target)) throw new Error('browser_server_changed');
  return Array.isArray(value?.sessions) ? value.sessions : [];
}

// Release a listed session: the server stops its browser and removes the
// private profile (cookies, fingerprint and last-page state).
export async function deleteBrowserSession(kind: BrowserSessionSummary['kind'], id: string): Promise<void> {
  const target = resolveActiveTransportTarget();
  const response = await fetchAuthorizedWebUiResource(`${basePath}/sessions/delete`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ kind, id }),
  }, target);
  if (!response.ok) throw new Error(await serverFailureCode(response, `browser_session_delete_http_${response.status}`));
  if (!isCurrent(target)) throw new Error('browser_server_changed');
}

export interface BrowserProxyProbe {
  ok: boolean;
  available: boolean;
  challenged: boolean;
  ip?: string;
  httpStatus?: number;
  elapsedMs?: number;
  error?: string;
}

// Check one exit's current Google reputation through its own proxy entry. It
// never launches a browser and never falls back to the host's direct route.
export async function probeBrowserProxy(selector: string, signal?: AbortSignal): Promise<BrowserProxyProbe> {
  const target = resolveActiveTransportTarget();
  const response = await fetchAuthorizedWebUiResource(`${basePath}/proxy-probe`, {
    method: 'POST',
    headers: { 'content-type': 'application/json' },
    body: JSON.stringify({ selector }),
    cache: 'no-store',
    signal,
  }, target);
  if (!response.ok) throw new Error(await serverFailureCode(response, `browser_proxy_probe_http_${response.status}`));
  const value = await response.json() as { probe?: BrowserProxyProbe };
  if (!isCurrent(target)) throw new Error('browser_server_changed');
  if (!value?.probe || typeof value.probe.available !== 'boolean') throw new Error('browser_proxy_probe_invalid');
  return value.probe;
}

// Start the stored exit's local entry ahead of the first precheck. Best
// effort: failures are silent and surface through the probe itself.
export async function warmBrowserProxy(selector: string): Promise<void> {
  const target = resolveActiveTransportTarget();
  const response = await fetchAuthorizedWebUiResource(`${basePath}/proxy-warm`, {
    method: 'POST',
    headers: { 'content-type': 'application/json' },
    body: JSON.stringify({ selector }),
    cache: 'no-store',
  }, target);
  void response.body?.cancel().catch(() => {});
}

// Open pages of a running source browser. Fetched only when the user opens the
// import picker; the server never launches that browser for this.
export async function readBrowserTabs(browser: string, signal?: AbortSignal): Promise<BrowserTab[]> {
  const target = resolveActiveTransportTarget();
  const query = new URLSearchParams({ browser });
  const response = await fetchAuthorizedWebUiResource(`${basePath}/tabs?${query.toString()}`, {
    cache: 'no-store', signal,
  }, target);
  if (!response.ok) throw new Error(await serverFailureCode(response, `browser_tabs_http_${response.status}`));
  const value = await response.json() as { tabs?: BrowserTab[] };
  if (!isCurrent(target)) throw new Error('browser_server_changed');
  return Array.isArray(value?.tabs) ? value.tabs : [];
}

// Per-profile stable fingerprint used by the startup summary. Reading may
// create the seed on first use; it never launches the browser.
export async function readBrowserFingerprint(
  requestedScope: BrowserSurfaceScope = {},
  signal?: AbortSignal,
): Promise<BrowserFingerprint> {
  const target = resolveActiveTransportTarget();
  const response = await fetchAuthorizedWebUiResource(`${basePath}/fingerprint`, {
    method: 'POST',
    body: JSON.stringify(scopeBodyFor(requestedScope)),
    headers: { 'content-type': 'application/json' },
    cache: 'no-store',
    signal,
  }, target);
  if (!response.ok) throw new Error(await serverFailureCode(response, `browser_fingerprint_http_${response.status}`));
  const value = await response.json() as { fingerprint?: BrowserFingerprint };
  if (!value?.fingerprint || typeof value.fingerprint.userAgent !== 'string') {
    throw new Error('browser_fingerprint_invalid');
  }
  return value.fingerprint;
}

export async function updateBrowserFingerprint(
  requestedScope: BrowserSurfaceScope,
  update: BrowserFingerprintPatch,
): Promise<BrowserFingerprint> {
  const target = resolveActiveTransportTarget();
  const response = await fetchAuthorizedWebUiResource(`${basePath}/fingerprint/update`, {
    method: 'POST',
    body: JSON.stringify({ ...scopeBodyFor(requestedScope), update }),
    headers: { 'content-type': 'application/json' },
    cache: 'no-store',
  }, target);
  if (!response.ok) throw new Error(await serverFailureCode(response, `browser_fingerprint_http_${response.status}`));
  const value = await response.json() as { fingerprint?: BrowserFingerprint };
  if (!value?.fingerprint) throw new Error('browser_fingerprint_invalid');
  return value.fingerprint;
}

export async function resetBrowserFingerprint(requestedScope: BrowserSurfaceScope = {}): Promise<void> {
  const target = resolveActiveTransportTarget();
  const response = await fetchAuthorizedWebUiResource(`${basePath}/fingerprint/reset`, {
    method: 'POST',
    body: JSON.stringify(scopeBodyFor(requestedScope)),
    headers: { 'content-type': 'application/json' },
    cache: 'no-store',
  }, target);
  if (!response.ok) throw new Error(await serverFailureCode(response, `browser_fingerprint_http_${response.status}`));
}

// Tab-driven automatic import: the host backs up the selected browser's
// profiles through the user's Terminal and injects the site cookies.
export async function importBrowserTab(
  requestedScope: BrowserSurfaceScope,
  input: { browser: string; domain?: string; url?: string },
): Promise<BrowserFileImportResult> {
  const target = resolveActiveTransportTarget();
  const response = await fetchAuthorizedWebUiResource(`${basePath}/import-tab`, {
    method: 'POST',
    body: JSON.stringify({
      ...scopeBodyFor(requestedScope),
      browser: input.browser,
      ...(input.domain ? { domain: input.domain } : {}),
      ...(input.url ? { url: input.url } : {}),
    }),
    headers: { 'content-type': 'application/json' },
    cache: 'no-store',
  }, target);
  if (!response.ok) throw new Error(await serverFailureCode(response, `browser_import_http_${response.status}`));
  const value = await response.json() as BrowserFileImportResult;
  return { imported: Number(value.imported) || 0, skipped: Number(value.skipped) || 0 };
}

// The tombstone hint restores the last page without keeping a browser process.
export async function readBrowserResume(
  requestedScope: BrowserSurfaceScope = {},
  signal?: AbortSignal,
): Promise<BrowserResume> {
  const target = resolveActiveTransportTarget();
  const response = await fetchAuthorizedWebUiResource(`${basePath}/resume`, {
    method: 'POST',
    body: JSON.stringify(scopeBodyFor(requestedScope)),
    headers: { 'content-type': 'application/json' },
    cache: 'no-store',
    signal,
  }, target);
  if (!response.ok) {
    throw new Error(await serverFailureCode(response, `browser_resume_http_${response.status}`));
  }
  const value = await response.json() as BrowserResume;
  if (!isCurrent(target)) throw new Error('browser_server_changed');
  return value;
}

export function connectBrowserSurface(
  onEvent: (event: BrowserSurfaceEvent) => void,
  onClose: () => void,
  requestedScope: BrowserSurfaceScope = {},
) {
  const target = resolveActiveTransportTarget();
  const controller = new AbortController();
  let closed = false;
  let token = '';
  let reader: ReadableStreamDefaultReader<Uint8Array> | undefined;
  let unsubscribe = () => {};
  let idleTimer: ReturnType<typeof setTimeout> | undefined;
  const queue: Record<string, unknown>[] = [];
  let publishing = false;
  let inFlight = false;

  const close = () => {
    if (closed) return;
    closed = true;
    token = '';
    queue.length = 0;
    if (idleTimer) clearTimeout(idleTimer);
    unsubscribe();
    controller.abort();
    void reader?.cancel().catch(() => {});
    onClose();
  };
  const fail = (error: unknown) => {
    if (closed) return;
    onEvent({ type: 'error', error: error instanceof Error ? error.message : 'browser_connection_failed' });
    close();
  };
  const refreshIdle = () => {
    if (idleTimer) clearTimeout(idleTimer);
    // Proxy binding runs before the first event and may retry a slow exit;
    // keep the watchdog above that window, not just the heartbeat interval.
    idleTimer = setTimeout(() => fail(new Error('browser_stream_timeout')), 35000);
  };

  unsubscribe = subscribeTransportTargetChange(() => { if (!isCurrent(target)) close(); });

  // Strictly serial command POSTs preserve order across separate HTTP requests.
  // Never retry an ambiguous acknowledgement: that could double-type/click.
  const publish = async () => {
    if (publishing || closed) return;
    publishing = true;
    try {
      while (queue.length && !closed) {
        if (!isCurrent(target) || !token) { close(); break; }
        const body = JSON.stringify(queue.shift()!);
        inFlight = true;
        const commandController = new AbortController();
        const cancel = () => commandController.abort();
        controller.signal.addEventListener('abort', cancel, { once: true });
        const timeout = setTimeout(cancel, 5000);
        try {
          const response = await fetchAuthorizedWebUiResource(`${basePath}/command`, {
            method: 'POST',
            headers: { 'content-type': 'application/json', 'X-AIH-Browser-Session': token },
            body,
            signal: commandController.signal,
            cache: 'no-store',
          }, target);
          if (!response.ok) {
            const code = await serverFailureCode(response, `browser_command_http_${response.status}`);
            // A momentarily full command queue rejects one command, not the
            // browser lease. Drop stale queued motion and keep the session alive.
            if (response.status === 429 || code === 'browser_control_backpressure') {
              for (let i = queue.length - 1; i >= 0; i -= 1) {
                const queued = queue[i];
                if (queued.type === 'mouse' || queued.type === 'scroll' || queued.type === 'pointer' || queued.type === 'touch') queue.splice(i, 1);
              }
              continue;
            }
            throw new Error(code);
          }
          void response.body?.cancel().catch(() => {});
          if (!isCurrent(target)) close();
        } finally {
          inFlight = false;
          clearTimeout(timeout);
          controller.signal.removeEventListener('abort', cancel);
        }
      }
    } catch (error) { fail(error); }
    finally { publishing = false; }
  };

  const send = (command: Record<string, unknown>) => {
    if (closed || !token || !isCurrent(target)) { if (!closed && !isCurrent(target)) close(); return false; }
    const body = JSON.stringify(command);
    if (new TextEncoder().encode(body).byteLength > maxCommandBytes) return false;
    // Adjacent unsent movements and wheel deltas may be coalesced, never
    // clicks/text or anything across an intervening command. Keep one bounded
    // latest intent so pointer/touch streams cannot fill the command queue.
    const tail = queue[queue.length - 1];
    if (!coalesceBrowserCommand(tail, command)) {
      if (queue.length + Number(inFlight) >= 8) { fail(new Error('browser_control_backpressure')); return false; }
      queue.push({ ...command });
    }
    void publish();
    return true;
  };

  void (async () => {
    refreshIdle();
    try {
      if (!isCurrent(target)) { close(); return; }
      const scopeBody = scopeBodyFor(requestedScope);
      const response = await fetchAuthorizedWebUiResource(`${basePath}/stream`, {
        method: 'POST', body: JSON.stringify(scopeBody),
        headers: { 'content-type': 'application/json' },
        cache: 'no-store', signal: controller.signal,
      }, target);
      if (closed || !isCurrent(target)) { void response.body?.cancel().catch(() => {}); close(); return; }
      if (!response.ok || !response.body) {
        throw new Error(await serverFailureCode(response, `browser_stream_http_${response.status}`));
      }
      reader = response.body.getReader();
      const decoder = new TextDecoder('utf-8', { fatal: true });
      let line = '';
      let lineBytes = 0;
      const receiveLine = () => {
        line += decoder.decode(); // Finish UTF-8 validation for this event.
        const event: BrowserSurfaceEvent = JSON.parse(line);
        line = '';
        lineBytes = 0;
        if (!event || typeof event.type !== 'string') throw new Error('browser_event_invalid');
        refreshIdle();
        if (event.type === 'session') {
          if (token || !/^[a-f0-9]{64}$/.test(event.controlToken || '')) throw new Error('browser_control_lease_invalid');
          token = event.controlToken!;
        } else {
          if (!token) throw new Error('browser_control_lease_missing');
          // Heartbeats reach the view too: a CDP screencast sends no frames for
          // a static page, and liveness must not look like a stale picture.
          onEvent(event);
        }
      };
      while (!closed) {
        const { value, done } = await reader.read();
        if (closed || !isCurrent(target)) { close(); return; }
        if (done) break;
        // Bound UTF-8 bytes per EVENT, not TCP/fetch chunks. A single chunk
        // may contain many valid events; a codepoint may span two chunks.
        let offset = 0;
        while (offset < value.byteLength) {
          const newline = value.indexOf(10, offset);
          const end = newline < 0 ? value.byteLength : newline;
          const part = value.subarray(offset, end);
          lineBytes += part.byteLength;
          if (lineBytes > maxEventBytes) throw new Error('browser_event_too_large');
          line += decoder.decode(part, { stream: true });
          offset = end + (newline < 0 ? 0 : 1);
          if (newline >= 0) receiveLine();
          if (closed) return;
        }
      }
      decoder.decode(); // Detect an incomplete final multibyte character.
      if (lineBytes) throw new Error('browser_event_truncated');
      close();
    } catch (error) { fail(error); }
    finally { try { reader?.releaseLock(); } catch (_) { /* cancellation already owns the reader */ } }
  })();

  return { send, close };
}
