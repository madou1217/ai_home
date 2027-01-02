import { fetchAuthorizedWebUiResource, managementAPI } from '@/services/api';

export interface DatabaseBackupSettings {
  autoEnabled: boolean;
  intervalMinutes: number;
  maxCount: number;
  minFreeGB: number;
}

export interface DatabaseBackupHealth {
  state: string;
  checkedAt?: string;
  durationMs: number;
  message?: string;
}

export interface DatabaseBackupManifest {
  version: number;
  id: string;
  createdAt: string;
  note?: string;
  source: string;
  size: number;
  compressedSize: number;
  sha256: string;
  compressedSha256: string;
  schemaVersion: number;
  integrityCheck: string;
  verifyState: string;
  lastVerifiedAt?: string;
  durationMs: number;
}

export interface DatabaseBackupJob {
  id: string;
  kind: 'create' | 'verify' | 'restore-stage' | 'health-check' | string;
  state: 'running' | 'done' | 'failed' | string;
  stage?: string;
  targetId?: string;
  message?: string;
  backupId?: string;
  startedAt: string;
  finishedAt?: string;
}

export interface DatabaseBackupPendingRestore {
  version: number;
  id: string;
  staged: string;
  sha256: string;
  requested: string;
}

export interface DatabaseBackupOverview {
  ok: boolean;
  directory: string;
  dbPath: string;
  dbSize: number;
  dbWalSize: number;
  freeBytes: number;
  totalCompressedBytes: number;
  totalUncompressedBytes: number;
  settings: DatabaseBackupSettings;
  health: DatabaseBackupHealth;
  backups: DatabaseBackupManifest[];
  activeJob?: DatabaseBackupJob | null;
  lastJob?: DatabaseBackupJob | null;
  pendingRestore?: DatabaseBackupPendingRestore | null;
}

const BASE = '/v0/webui/backup-db';

async function callAPI<T>(suffix = '', init: RequestInit = {}): Promise<T> {
  const response = await fetchAuthorizedWebUiResource(BASE + suffix, {
    ...init,
    headers: {
      'Content-Type': 'application/json',
      ...(init.headers || {})
    }
  });
  let payload: Record<string, unknown> = {};
  try {
    payload = (await response.json()) as Record<string, unknown>;
  } catch {
    payload = {};
  }
  if (!response.ok || payload.ok === false) {
    const message = String(payload.message || payload.error || ('HTTP ' + String(response.status)));
    throw new Error(message);
  }
  return payload as unknown as T;
}

export const databaseBackupAPI = {
  overview: () => callAPI<DatabaseBackupOverview>(),
  create: (note?: string) => callAPI<{ ok: boolean; job: DatabaseBackupJob }>('/create', {
    method: 'POST',
    body: JSON.stringify({ note: note || '' })
  }),
  verify: (id: string) => callAPI<{ ok: boolean; job: DatabaseBackupJob }>('/verify', {
    method: 'POST',
    body: JSON.stringify({ id })
  }),
  stageRestore: (id: string) => callAPI<{ ok: boolean; job: DatabaseBackupJob }>('/restore', {
    method: 'POST',
    body: JSON.stringify({ id })
  }),
  cancelRestore: () => callAPI<{ ok: boolean; message?: string }>('/cancel-restore', { method: 'POST', body: '{}' }),
  deleteBackup: (id: string) => callAPI<{ ok: boolean }>('/delete', {
    method: 'POST',
    body: JSON.stringify({ id })
  }),
  prune: (keep?: number) => callAPI<{ ok: boolean; removed: number }>('/prune', {
    method: 'POST',
    body: JSON.stringify({ keep: keep || 0 })
  }),
  healthCheck: () => callAPI<{ ok: boolean; job: DatabaseBackupJob }>('/health-check', { method: 'POST', body: '{}' }),
  saveSettings: (settings: Partial<DatabaseBackupSettings>) => callAPI<{ ok: boolean; settings: DatabaseBackupSettings }>('/settings', {
    method: 'POST',
    body: JSON.stringify(settings)
  }),
  restartServer: () => managementAPI.restart()
};
