import {
  fetchAuthorizedWebUiResource, isTransportTargetStillValid,
  resolveActiveTransportTarget, type WebUiTransportTarget
} from '@/services/webui-auth-transport';

export const AGENT_RUN_PATTERN = /^ar_[0-9a-f]{32}$/;

export interface AgentRunUsageRow {
  runId: string;
  clientScope: string;
  calls: number;
  input: number;
  output: number;
  cacheRead: number;
  cacheWrite: number;
  reasoning: number;
  total: number;
  firstAt: number;
  lastAt: number;
  accounts: number;
}

const invalid = () => new Error('Server 返回的 Agent Run 用量格式无效。');
function object(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw invalid();
  return value as Record<string, unknown>;
}
function count(value: unknown): number {
  if (typeof value !== 'number' || !Number.isSafeInteger(value) || value < 0) throw invalid();
  return value;
}
function parse(value: unknown, id: string): AgentRunUsageRow[] {
  const body = object(value);
  if (body.ok !== true || body.scope !== 'recorded_successful_usage_facts' ||
    !Array.isArray(body.runs) || body.runs.length > 100) throw invalid();
  const scopes = new Set<string>();
  return body.runs.map(value => {
    const r = object(value);
    if (r.run_id !== id || typeof r.client_scope !== 'string' ||
      !/^[0-9a-f]{64}$/.test(r.client_scope) || scopes.has(r.client_scope)) throw invalid();
    scopes.add(r.client_scope);
    const row = {
      runId: id, clientScope: r.client_scope, calls: count(r.recorded_calls),
      input: count(r.input_tokens), output: count(r.output_tokens),
      cacheRead: count(r.cache_read_input_tokens), cacheWrite: count(r.cache_write_input_tokens),
      reasoning: count(r.reasoning_output_tokens), total: count(r.total_tokens),
      firstAt: count(r.first_at_ms), lastAt: count(r.last_at_ms), accounts: count(r.account_count)
    };
    if (!row.calls || !row.accounts || row.accounts > row.calls ||
      !Number.isSafeInteger(row.input + row.output) || row.input + row.output !== row.total ||
      row.cacheRead > row.input || row.cacheWrite > row.input - row.cacheRead ||
      row.reasoning > row.output || !row.firstAt || row.firstAt > row.lastAt ||
      row.lastAt > 8640000000000000) throw invalid();
    return row;
  });
}

export function sameRunServer(a: WebUiTransportTarget, b: WebUiTransportTarget) {
  return a.scopeKey === b.scopeKey && a.targetOrigin === b.targetOrigin && a.serverId === b.serverId;
}
export async function readAgentRun(id: string, target: WebUiTransportTarget, signal: AbortSignal) {
  const valid = () => target.targetOrigin && isTransportTargetStillValid(target) &&
    sameRunServer(target, resolveActiveTransportTarget());
  if (!AGENT_RUN_PATTERN.test(id)) throw new Error('请输入完整的 Agent Run ID。');
  if (!valid()) throw new Error('当前 Server 已变化，请重新查询。');
  const response = await fetchAuthorizedWebUiResource(
    '/v0/webui/management/usage/agent-runs?' + new URLSearchParams({ run_id: id }),
    { method: 'GET', cache: 'no-store', signal }, target
  );
  if (response.status === 401 || response.status === 403) throw new Error('管理鉴权失败，请检查 Server 连接配置。');
  if (response.status === 404 || response.status === 405) throw new Error('当前 Server 尚未支持 Agent Run 查询，请升级。');
  if (!response.ok) throw new Error('查询失败（HTTP ' + response.status + '），请重试。');
  const rows = parse(await response.json(), id);
  if (!valid()) throw new Error('当前 Server 已变化，请重新查询。');
  return rows;
}

export type NativeProvider = 'codex' | 'claude';
export const NATIVE_SESSION_PATTERN = /^[0-9a-f]{8}-[0-9a-f]{4}-[47][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;
export interface NativeSessionRow {
  model: string;
  observations: number;
  input: number;
  output: number;
  cacheRead: number;
  cacheWrite: number;
  reasoning: number;
  total: number;
  firstAt: number;
  lastAt: number;
  accounts: number;
  unattributed: number;
}
export async function readNativeSession(provider: NativeProvider, id: string, target: WebUiTransportTarget, signal: AbortSignal): Promise<NativeSessionRow[]> {
  const valid = () => target.targetOrigin && isTransportTargetStillValid(target) &&
    sameRunServer(target, resolveActiveTransportTarget());
  if (!NATIVE_SESSION_PATTERN.test(id)) throw new Error('请输入完整原生 Session ID。');
  if (!valid()) throw new Error('当前 Server 已变化，请重新查询。');
  const response = await fetchAuthorizedWebUiResource(
    '/v0/webui/management/usage/native-sessions?' + new URLSearchParams({ provider, session_id: id }),
    { method: 'GET', cache: 'no-store', signal }, target
  );
  if (response.status === 401 || response.status === 403) throw new Error('管理鉴权失败，请检查 Server 连接配置。');
  if (response.status === 404 || response.status === 405) throw new Error('当前 Server 尚未支持原生会话查询，请升级。');
  if (!response.ok) throw new Error('查询失败（HTTP ' + response.status + '），请重试。');
  const body = object(await response.json());
  if (body.ok !== true || body.provider !== provider || body.session_id !== id ||
    body.scope !== 'native_session_jsonl_observations' || !Array.isArray(body.models) || body.models.length > 100) throw invalid();
  const seen = new Set<string>();
  const rows = body.models.map(value => {
    const r = object(value);
    if (typeof r.model !== 'string' || !r.model || r.model.length > 512 || seen.has(r.model)) throw invalid();
    seen.add(r.model);
    const row = {
      model: r.model, observations: count(r.observations), input: count(r.input_tokens),
      output: count(r.output_tokens), cacheRead: count(r.cache_read_input_tokens), cacheWrite: count(r.cache_write_input_tokens),
      reasoning: count(r.reasoning_output_tokens), total: count(r.total_tokens), firstAt: count(r.first_at_ms),
      lastAt: count(r.last_at_ms), accounts: count(r.account_count), unattributed: count(r.unattributed_observations)
    };
    if (!row.observations || row.accounts > row.observations || row.unattributed > row.observations ||
      row.cacheRead > row.input || row.cacheWrite > row.input - row.cacheRead ||
      row.reasoning > row.output || !row.firstAt || row.firstAt > row.lastAt ||
      row.lastAt > 8640000000000000 || !Number.isSafeInteger(row.input + row.output)) throw invalid();
    return row;
  });
  if (!valid()) throw new Error('当前 Server 已变化，请重新查询。');
  return rows;
}
