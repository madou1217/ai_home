import { readHostInventory, requestPluginControlJson, runControlOperation } from '@/services/plugin-control-client';
import type { WebUiTransportTarget } from '@/services/webui-auth-transport';

const BASE = '/v1/management/webui/remote-desktop';

export type MultipathMode = 'auto' | 'aggregate' | 'redundant';

export interface RemoteDesktopLocalInfo {
  platform: string;
  hostApp?: string;
  hostInstalled: boolean;
  hostExecutable?: string;
  hostRunning: boolean;
  hostOnline: boolean;
  hostName?: string;
  hostState?: string;
  hostCodecMask?: string;
  captureSession?: {
    serverSessionId: number;
    consoleSessionId: number;
    hostSessionId: number;
    state: 'same-session' | 'different-session' | 'login-screen' | 'unknown';
    detail?: string;
  };
  hostWebPort: number;
  hostControlPort: number;
  supportsVirtualDisplay: boolean;
  clientApp?: string;
  clientInstalled: boolean;
  clientRunning?: boolean;
  clientExecutable?: string;
}

export interface RemoteDesktopLaneSnapshot {
  id: string;
  kind: string;
  family: string;
  label: string;
  remoteAddr?: string;
  localInterface?: string;
  networkGroup?: string;
  state: 'healthy' | 'degraded' | 'reconnecting' | 'down' | string;
  role: 'primary' | 'bonding' | 'standby' | 'degraded' | string;
  rttMs: number;
  jitterMs: number;
  txBytes: number;
  rxBytes: number;
  datagramsSent: number;
  datagramsRecv: number;
  drops: number;
  weight: number;
}

export interface RemoteDesktopRelayView {
  id: string;
  name: string;
  url: string;
  fallbackUrl?: string;
  secretSet?: boolean;
  secret?: string;
  enabled: boolean;
  lanes: number;
  insecureSkipVerify?: boolean;
  online?: boolean;
  rttMs?: number;
  activePairs?: number;
  error?: string;
}

export interface RemoteDesktopMultipathConfig {
  mode: MultipathMode;
  quicP2PLanes: number;
  enableDirectTCPMux: boolean;
  relays: RemoteDesktopRelayView[];
}

export interface RemoteDesktopBridgeStatus {
  connectRevision?: string;
  state: 'disconnected' | 'connecting' | 'connected' | 'error';
  hostId?: string;
  profileId?: string;
  profileName?: string;
  sessionId?: string;
  transportPath?: string;
  multipathMode?: MultipathMode;
  activeLanes?: number;
  physicalInterfaces?: number;
  aggregationActive?: boolean;
  lanes?: RemoteDesktopLaneSnapshot[];
  remotePeerAddr?: string;
  localEndpoint: string;
  tcpPorts: number[];
  udpPorts: number[];
  rttMs: number;
  txBytes: number;
  rxBytes: number;
  datagramsSent: number;
  datagramsRecv: number;
  datagramsDropped: number;
  activeTcpStreams: number;
  connectedAtMs?: number;
  lastError?: string;
  remoteHostInfo?: RemoteDesktopLocalInfo;
  /** User connect intent is still armed; dropped sessions are retried automatically. */
  autoReconnect?: boolean;
  /** Retry counter of the current outage (0 = idle). */
  reconnectAttempt?: number;
  /** Remaining wait before the next retry attempt. */
  nextReconnectInMs?: number;
}

export interface RemoteDesktopHostSession {
  sessionId: string;
  remoteAddr?: string;
  transportPath?: string;
  multipathMode?: MultipathMode;
  activeLanes?: number;
  physicalInterfaces?: number;
  aggregationActive?: boolean;
  lanes?: RemoteDesktopLaneSnapshot[];
  connected: boolean;
  startedAtMs: number;
  txBytes: number;
  rxBytes: number;
  datagramsIn: number;
  datagramsOut: number;
}

export interface RemoteDesktopHost {
  id: string;
  platform: string;
  name: string;
  online: boolean;
}

export interface RemoteDesktopStatusResponse {
  local: RemoteDesktopLocalInfo;
  bridge: RemoteDesktopBridgeStatus;
  bridgeHealthy: boolean;
  bridgeHostName?: string;
  hostSessions: RemoteDesktopHostSession[];
  multipath?: RemoteDesktopMultipathConfig;
}

export interface RemoteDesktopHostCredentials {
  username: string;
  password: string;
  webUrl: string;
  sourcePath?: string;
}

interface DesktopConnectResult {
  ok: boolean;
  canceled?: boolean;
  bridge: RemoteDesktopBridgeStatus;
  bridgeHealthy?: boolean;
  bridgeHostName?: string;
}

export function createRemoteDesktopAPI(target: WebUiTransportTarget) {
  const get = (path: string, options?: { params?: Record<string, string>; timeout?: number }) => {
    const query = options?.params ? '?' + new URLSearchParams(options.params) : '';
    return requestPluginControlJson(path + query, { signal: AbortSignal.timeout(options?.timeout || 15000) }, target);
  };
  const post = (path: string, body: unknown, options?: { timeout?: number }) => requestPluginControlJson(path, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body),
    signal: AbortSignal.timeout(options?.timeout || 15000)
  }, target, true);
  return {
    async getStatus(): Promise<RemoteDesktopStatusResponse> {
      // Synchronous read on purpose: the async discovery protocol returns 202
      // pending while a probe is outstanding, and a bridge flapping between
      // error/connecting (auto-reconnect) invalidates the cached view on every
      // flip. The client would then poll 202s until its deadline and keep the
      // stale "connected" snapshot — exactly when the reconnect note matters.
      return requestPluginControlJson(`${BASE}/status`, { signal: AbortSignal.timeout(12000) }, target);
    },
    async getHosts(): Promise<RemoteDesktopHost[]> {
      const res = await readHostInventory(`${BASE}/hosts`, target, 15000);
      return res.hosts;
    },
    async connect(hostId: string, expectedRevision?: string): Promise<DesktopConnectResult> {
      const res = await runControlOperation<DesktopConnectResult>(
        `${BASE}/connect`, 'remote_desktop_connect', { hostId, expectedRevision }, 65000, target
      );
      if (!res.canceled && (res.bridge?.state !== 'connected' || res.bridge.hostId !== hostId)) {
        throw new Error('未能确认所选远端主机的连接，请刷新状态核对。');
      }
      return res;
    },
    async disconnect(): Promise<{ ok: boolean; bridge: RemoteDesktopBridgeStatus }> {
      const res = await post(`${BASE}/disconnect`, {});
      return res;
    },
    async launchMoonlight(params: { hostId: string; appName?: string; bitrateKbps?: number; autoConnect?: boolean }): Promise<{ ok: boolean; canceled?: boolean; bridge: RemoteDesktopBridgeStatus }> {
      const res = await post(`${BASE}/launch`, params, { timeout: 135000 });
      return res;
    },
    async stopMoonlight(): Promise<{ ok: boolean; local: RemoteDesktopLocalInfo }> {
      const res = await post(`${BASE}/stop-client`, {});
      return res;
    },
    async updateMultipath(payload: {
      mode?: MultipathMode;
      quicP2PLanes?: number;
      enableDirectTCPMux?: boolean;
      relays?: Array<{
        id?: string;
        name: string;
        url: string;
        fallbackUrl?: string;
        secret?: string;
        enabled: boolean;
        lanes: number;
        insecureSkipVerify?: boolean;
      }>;
    }): Promise<{ ok: boolean; mode: MultipathMode; bridge?: RemoteDesktopBridgeStatus }> {
      const res = await post(`${BASE}/multipath`, payload);
      return res;
    },
    async probeRelays(): Promise<{ ok: boolean; relays: RemoteDesktopRelayView[] }> {
      const res = await post(`${BASE}/multipath/probe`, {});
      return res;
    },
    async submitPairPin(params: { hostId: string; pin: string; name?: string }): Promise<{ ok: boolean }> {
      // The host blocks until Moonlight finishes the pairing handshake; the whole
      // relay chain (panel -> controller -> host -> Sunshine) needs this budget.
      const res = await post(`${BASE}/pair-pin`, params, { timeout: 60000 });
      return res;
    },
    async applyPreset(params: { hostId: string; config: Record<string, unknown> }): Promise<{ ok: boolean }> {
      const res = await post(`${BASE}/preset`, params, { timeout: 25000 });
      return res;
    },
    async getCredentials(hostId: string, refresh = false): Promise<RemoteDesktopHostCredentials> {
      return get(`${BASE}/credentials`, { params: { hostId, ...(refresh ? { refresh: '1' } : {}) }, timeout: 35000 });
    }
  };
}
