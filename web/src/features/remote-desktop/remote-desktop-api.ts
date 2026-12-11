import api from '@/services/api';

const BASE = '/webui/remote-desktop';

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
  state: 'disconnected' | 'connecting' | 'connected' | 'error';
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

export interface RemoteDesktopServerProfile {
  id: string;
  label: string;
  endpoint: string;
  isDefault?: boolean;
}

export interface RemoteDesktopStatusResponse {
  local: RemoteDesktopLocalInfo;
  bridge: RemoteDesktopBridgeStatus;
  bridgeHealthy: boolean;
  bridgeHostName?: string;
  hostSessions: RemoteDesktopHostSession[];
  servers: RemoteDesktopServerProfile[];
  multipath?: RemoteDesktopMultipathConfig;
}

export interface RemoteDesktopHostCredentials {
  username: string;
  password: string;
  webUrl: string;
  sourcePath?: string;
}

export const remoteDesktopAPI = {
  async getStatus(): Promise<RemoteDesktopStatusResponse> {
    const res = await api.get(`${BASE}/status`);
    return res.data;
  },
  async connect(profileId?: string): Promise<{ ok: boolean; canceled?: boolean; bridge: RemoteDesktopBridgeStatus; bridgeHealthy: boolean; bridgeHostName?: string }> {
    const res = await api.post(`${BASE}/connect`, { profileId: profileId || '' }, { timeout: 65000 });
    return res.data;
  },
  async disconnect(): Promise<{ ok: boolean; bridge: RemoteDesktopBridgeStatus }> {
    const res = await api.post(`${BASE}/disconnect`, {});
    return res.data;
  },
  async launchMoonlight(params: { profileId?: string; appName?: string; bitrateKbps?: number; autoConnect?: boolean }): Promise<{ ok: boolean; canceled?: boolean; bridge: RemoteDesktopBridgeStatus }> {
    const res = await api.post(`${BASE}/launch`, params, { timeout: 135000 });
    return res.data;
  },
  async stopMoonlight(): Promise<{ ok: boolean; local: RemoteDesktopLocalInfo }> {
    const res = await api.post(`${BASE}/stop-client`, {});
    return res.data;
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
    const res = await api.post(`${BASE}/multipath`, payload);
    return res.data;
  },
  async probeRelays(): Promise<{ ok: boolean; relays: RemoteDesktopRelayView[] }> {
    const res = await api.post(`${BASE}/multipath/probe`, {});
    return res.data;
  },
  async submitPairPin(params: { profileId?: string; pin: string; name?: string }): Promise<{ ok: boolean }> {
    const res = await api.post(`${BASE}/pair-pin`, params);
    return res.data;
  },
  async applyPreset(params: { profileId?: string; config: Record<string, unknown> }): Promise<{ ok: boolean }> {
    const res = await api.post(`${BASE}/preset`, params);
    return res.data;
  },
  async getCredentials(profileId?: string, refresh = false): Promise<RemoteDesktopHostCredentials> {
    const res = await api.get(`${BASE}/credentials`, {
      params: {
        ...(profileId ? { profileId } : {}),
        ...(refresh ? { refresh: '1' } : {})
      }
    });
    return res.data;
  }
};
