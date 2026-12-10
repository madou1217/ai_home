import api from '@/services/api';

const BASE = '/webui/remote-desktop';

export interface RemoteDesktopHostInfo {
  platform: string;
  hostApp?: string;
  hostInstalled: boolean;
  hostExecutable?: string;
  hostRunning: boolean;
  hostOnline: boolean;
  hostName?: string;
  hostState?: string;
  hostCodecMask?: string;
  hostWebPort: number;
  hostControlPort: number;
  supportsVirtualDisplay: boolean;
  clientApp?: string;
  clientInstalled: boolean;
  clientExecutable?: string;
}

export interface RemoteDesktopBridgeStatus {
  state: 'disconnected' | 'connecting' | 'connected' | 'error';
  profileId?: string;
  profileName?: string;
  sessionId?: string;
  transportPath?: string;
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
  remoteHostInfo?: RemoteDesktopHostInfo;
}

export interface RemoteDesktopHostSession {
  sessionId: string;
  remoteAddr?: string;
  transportPath?: string;
  connected: boolean;
  startedAtMs: number;
  txBytes: number;
  rxBytes: number;
  datagramsIn: number;
  datagramsOut: number;
}

export interface RemoteDesktopServerOption {
  id: string;
  label: string;
  endpoint: string;
  active: boolean;
}

export interface RemoteDesktopStatusResponse {
  local: RemoteDesktopHostInfo;
  bridge: RemoteDesktopBridgeStatus;
  bridgeHealthy: boolean;
  bridgeHostName?: string;
  hostSessions: RemoteDesktopHostSession[];
  servers: RemoteDesktopServerOption[];
}

export interface RemoteDesktopHostCredentials {
  username: string;
  password: string;
  webUrl: string;
  sourcePath?: string;
}

export const remoteDesktopAPI = {
  getStatus: async (): Promise<RemoteDesktopStatusResponse> => {
    const res = await api.get<RemoteDesktopStatusResponse>(`${BASE}/status`);
    return res.data;
  },
  getCredentials: async (profileId?: string, refresh = false): Promise<RemoteDesktopHostCredentials> => {
    const params: Record<string, string> = {};
    if (profileId) params.profileId = profileId;
    if (refresh) params.refresh = '1';
    const res = await api.get<RemoteDesktopHostCredentials>(`${BASE}/credentials`, {
      params: Object.keys(params).length > 0 ? params : undefined
    });
    return res.data;
  },
  connect: async (profileId: string): Promise<{ ok: boolean; bridge: RemoteDesktopBridgeStatus; bridgeHealthy: boolean; bridgeHostName?: string }> => {
    const res = await api.post(`${BASE}/connect`, { profileId });
    return res.data;
  },
  disconnect: async (): Promise<{ ok: boolean; bridge: RemoteDesktopBridgeStatus }> => {
    const res = await api.post(`${BASE}/disconnect`, {});
    return res.data;
  },
  launchMoonlight: async (params: { profileId?: string; appName?: string; autoConnect?: boolean }): Promise<{ ok: boolean; bridge: RemoteDesktopBridgeStatus }> => {
    const res = await api.post(`${BASE}/launch`, params);
    return res.data;
  },
  submitPairPin: async (params: { profileId?: string; pin: string; name?: string }): Promise<{ ok: boolean }> => {
    const res = await api.post(`${BASE}/pair-pin`, params);
    return res.data;
  },
  applyPreset: async (params: { profileId?: string; config: Record<string, unknown> }): Promise<{ ok: boolean }> => {
    const res = await api.post(`${BASE}/preset`, params);
    return res.data;
  }
};
