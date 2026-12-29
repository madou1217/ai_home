import api from '@/services/api';
import { openSharedWebUiEventSource } from '@/services/shared-watch';
import type {
  NetworkLiveSnapshot,
  NetworkTrafficQuery,
  NetworkTrafficResponse,
  VerifyModesResponse
} from './types';

const BASE = '/webui/network/traffic';

export const networkTrafficAPI = {
  async list(query: NetworkTrafficQuery = {}, signal?: AbortSignal): Promise<NetworkTrafficResponse> {
    const params: Record<string, string | number> = {};
    if (query.category && query.category !== 'all') params.category = query.category;
    if (query.provider) params.provider = query.provider;
    if (query.accountRef) params.accountRef = query.accountRef;
    if (query.egressMode) params.egressMode = query.egressMode;
    if (query.status && query.status !== 'all') params.status = query.status;
    if (query.search) params.search = query.search;
    if (query.cursor) params.cursor = query.cursor;
    if (query.limit) params.limit = query.limit;
    if (query.fromMs) params.fromMs = query.fromMs;
    if (query.toMs) params.toMs = query.toMs;
    const response = await api.get<NetworkTrafficResponse>(BASE, { params, signal });
    return response.data;
  },

  async live(signal?: AbortSignal): Promise<NetworkLiveSnapshot> {
    const response = await api.get<NetworkLiveSnapshot>(`${BASE}/live`, { signal });
    return response.data;
  },

  async verifyModes(): Promise<VerifyModesResponse> {
    const response = await api.post<VerifyModesResponse>(`${BASE}/verify-modes`, {});
    return response.data;
  },

  watch() {
    return openSharedWebUiEventSource(`/v0${BASE}/watch`);
  }
};
