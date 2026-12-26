import api from '@/services/api';

export interface WindowsTunStatus {
  supported: boolean;
  platform: string;
  state: 'unknown' | 'healthy' | 'detected' | 'repairing' | 'repaired' | 'fallback' | 'unsupported' | string;
  message?: string;
  interfaceName?: string;
  tunEnabled: boolean;
  attempt?: number;
  lastAction?: string;
  lastActionAt?: number;
  lastCheckAt?: number;
  updatedAt?: number;
}

interface StatusResponse {
  ok: boolean;
  status: WindowsTunStatus;
}

export const netcompatAPI = {
  async status(signal?: AbortSignal): Promise<WindowsTunStatus> {
    const response = await api.get<StatusResponse>('/webui/netcompat', { signal });
    return response.data.status;
  },
  async repair(): Promise<WindowsTunStatus> {
    const response = await api.post<StatusResponse>('/webui/netcompat/repair', {}, { timeout: 120_000 });
    return response.data.status;
  }
};
