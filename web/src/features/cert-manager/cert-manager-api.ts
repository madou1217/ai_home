import api from '@/services/api';

const BASE = '/webui/cert-manager';

export interface CertCAStatus {
  initialized: boolean;
  certPath?: string;
  trusted?: boolean;
  trustMethod?: string;
  trustDetail?: string;
  commonName?: string;
  subject?: string;
  fingerprint256?: string;
  validFrom?: string;
  validTo?: string;
  daysRemaining?: number;
}

export interface ManagedCertItem {
  id: string;
  name: string;
  source: 'ca_signed' | 'self_signed' | 'imported' | string;
  commonName?: string;
  issuerCN?: string;
  subjectAltName?: string;
  fingerprint256?: string;
  validFrom?: string;
  validTo?: string;
  daysRemaining: number;
  hasPrivateKey: boolean;
  certPath?: string;
  keyPath?: string;
  dnsNames?: string[];
  ipAddresses?: string[];
  deployedTargets?: string[];
  createdAtMs?: number;
}

export interface CertServerOption {
  id: string;
  label: string;
  endpoint: string;
  active: boolean;
}

export interface CertManagerStatusResponse {
  pluginAvailable: boolean;
  pluginId: string;
  platform?: string;
  stateRoot?: string;
  error?: string;
  ca?: CertCAStatus;
  certs: ManagedCertItem[];
  servers: CertServerOption[];
}

export interface ExportedCertPayload {
  id: string;
  certPath: string;
  keyPath?: string;
  certPem: string;
  fullchainPem: string;
  keyPem?: string;
  caCertPem?: string;
}

export const certManagerAPI = {
  getStatus: async (): Promise<CertManagerStatusResponse> => {
    const res = await api.get<CertManagerStatusResponse>(`${BASE}/status`);
    return res.data;
  },
  initCA: async (params: { commonName?: string; force?: boolean } = {}): Promise<{ ok: boolean; ca: CertCAStatus }> => {
    const res = await api.post(`${BASE}/ca/init`, params);
    return res.data;
  },
  trustCA: async (): Promise<{ ok: boolean; trusted?: boolean; detail?: string; needsManualStep?: boolean; manualCommand?: string; message?: string; ca?: CertCAStatus }> => {
    const res = await api.post(`${BASE}/ca/trust`, {});
    return res.data;
  },
  downloadCAUrl: () => `/v1/management${BASE}/ca/download`,
  issueCert: async (params: {
    name: string;
    mode: 'ca_signed' | 'self_signed';
    commonName: string;
    dnsNames: string[];
    ipAddresses: string[];
    days: number;
  }): Promise<{ ok: boolean; cert: ManagedCertItem; ca?: CertCAStatus }> => {
    const res = await api.post(`${BASE}/certs/issue`, params);
    return res.data;
  },
  importCert: async (params: {
    name: string;
    certPem: string;
    keyPem?: string;
    chainPem?: string;
  }): Promise<{ ok: boolean; cert: ManagedCertItem }> => {
    const res = await api.post(`${BASE}/certs/import`, params);
    return res.data;
  },
  exportCert: async (id: string, includeKey = false): Promise<ExportedCertPayload> => {
    const res = await api.post<ExportedCertPayload>(`${BASE}/certs/export`, { id, includeKey });
    return res.data;
  },
  deleteCert: async (id: string): Promise<{ ok: boolean }> => {
    const res = await api.post(`${BASE}/certs/delete`, { id });
    return res.data;
  },
  deployRemoteDesktop: async (certId: string, profileId?: string): Promise<{ ok: boolean; target: string; certPath: string }> => {
    const res = await api.post(`${BASE}/certs/deploy-remote-desktop`, { certId, profileId });
    return res.data;
  }
};
