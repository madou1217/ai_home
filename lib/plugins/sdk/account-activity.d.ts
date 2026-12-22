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
  /** 声明 execute 支持批量；probe 仍逐账号。readOnly 动作不能声明。 */
  batch?: { maxAccounts: number };
}
export type AccountActivityInvocation = { schemaVersion: 1; kind: 'describe' } | {
  schemaVersion: 1;
  kind: 'probe' | 'execute';
  provider: string;
  actionId: string;
  accountRef: string;
  params: Record<string, string | boolean>;
} | {
  schemaVersion: 1;
  kind: 'batch';
  provider: string;
  actionId: string;
  accountRefs: string[];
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
/** 批量调用：只能对批次内账号发起已声明操作。 */
export interface AccountActivityAccounts {
  readonly refs: readonly string[];
  request(accountRef: string, input: { operation: string; body?: unknown }): Promise<AccountActivityHTTPResponse>;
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
/** 批量结果：每项必须点名批次内账号，一次调用返回全部账号。 */
export interface AccountActivityBatchResult {
  schemaVersion: 1;
  status: 'batch';
  results: Array<Omit<AccountActivityResult, 'schemaVersion'> & { accountRef: string }>;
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
  /** Only available during a batch invocation. */
  accounts?: AccountActivityAccounts;
}
export type AccountActivityHandler = (input: AccountActivityInvocation, context: AccountActivityContext) =>
  AccountActivityDescriptor | AccountActivityResult | AccountActivityBatchResult | Promise<AccountActivityDescriptor | AccountActivityResult | AccountActivityBatchResult>;
