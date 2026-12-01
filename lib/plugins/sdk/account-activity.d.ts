/** Account peripheral business capability, account.activity@1. */
export type ActivityParameter =
  | { key: string; label: string; description?: string; required?: boolean; type: 'string' | 'boolean' }
  | { key: string; label: string; description?: string; required?: boolean; type: 'enum'; options: { value: string; label: string; description?: string }[] }
  | { key: 'accountRefs'; label: string; description?: string; required?: false; type: 'account-refs'; emptyMeans?: 'all'; maxItems: number };

export interface AccountActivityOperation {
  id: string;
  method: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE' | 'HEAD';
  url: string;
  readOnly: boolean;
}
export interface AccountActivityDescriptor {
  schemaVersion: 1;
  provider: string;
  actionId: string;
  label: string;
  description?: string;
  readOnly?: boolean;
  schedulable?: boolean;
  supportsProbe?: boolean;
  timeoutMs?: number;
  scheduleDebounceMs?: number;
  params?: ActivityParameter[];
  requests?: AccountActivityOperation[];
}
export type AccountActivityInvocation = { schemaVersion: 1; kind: 'describe' } | {
  schemaVersion: 1;
  kind: 'probe' | 'execute';
  provider: string;
  actionId: string;
  accountRef: string;
  params: Record<string, string | boolean>;
};
export interface AccountActivityHTTPResponse {
  status: number;
  ok: boolean;
  json?: Record<string, unknown>;
  error?: string;
}
export interface AccountActivityAccount {
  readonly ref: string;
  readonly provider: string;
  request(input: { operation: string; body?: unknown }): Promise<AccountActivityHTTPResponse>;
}
export interface AccountActivityResult {
  schemaVersion: 1;
  status: 'completed' | 'claimed' | 'already_claimed' | 'nothing_claimable' | 'not_applicable' | 'dry_run' | 'skipped' | 'error';
  message?: string;
  error?: string;
  auth?: boolean;
  credits?: number;
  streakDays?: number;
  isStreakDay?: boolean;
  activity?: Record<string, unknown>;
  claimable?: Record<string, unknown>[];
  metadata?: Record<string, unknown>;
}
export interface AccountActivityContext {
  invocationId: string;
  instanceId: string;
  generation: number;
  deadline: number;
  signal: AbortSignal;
  payload: Uint8Array;
  /** Only available during probe/execute, never describe. */
  account?: AccountActivityAccount;
}
export type AccountActivityHandler = (input: AccountActivityInvocation, context: AccountActivityContext) =>
  AccountActivityDescriptor | AccountActivityResult | Promise<AccountActivityDescriptor | AccountActivityResult>;
