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

export interface GatewayToolObservation {
  clientScope: string;
  observed: number;
  awaitingResult: number;
  returned: number;
  reportedFailure: number;
  conflicted: number;
}
export interface AgentRunResult {
  rows: AgentRunUsageRow[];
  tools: GatewayToolObservation[] | null;
}
function parseGatewayTools(body: Record<string, unknown>): GatewayToolObservation[] | null {
  if (body.tool_observations === undefined && body.tool_scope === undefined) return null;
  if (body.tool_scope !== 'canonical_gateway_tool_evidence' || !Array.isArray(body.tool_observations) || body.tool_observations.length > 100) throw invalid();
  const scopes = new Set<string>();
  return body.tool_observations.map(value => {
    const t = object(value);
    if (typeof t.client_scope !== 'string' || !/^[0-9a-f]{64}$/.test(t.client_scope) || scopes.has(t.client_scope)) throw invalid();
    scopes.add(t.client_scope);
    const row = {clientScope:t.client_scope, observed:count(t.observed), awaitingResult:count(t.awaiting_result), returned:count(t.returned), reportedFailure:count(t.reported_failure), conflicted:count(t.conflicted)};
    const sum = row.awaitingResult + row.returned + row.reportedFailure + row.conflicted;
    if (!row.observed || !Number.isSafeInteger(sum) || sum !== row.observed) throw invalid();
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
  const body = object(await response.json());
  const rows = parse(body, id);
  const tools = parseGatewayTools(body);
  if (!valid()) throw new Error('当前 Server 已变化，请重新查询。');
  return { rows, tools };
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
  const rows = parseNativeModels(body.models);
  if (!valid()) throw new Error('当前 Server 已变化，请重新查询。');
  return rows;
}

function parseNativeModels(models: unknown): NativeSessionRow[] {
  if (!Array.isArray(models) || models.length > 100) throw invalid();
  const seen = new Set<string>();
  return models.map(value => {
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
}

export interface NativeToolObservation {
  observed: number;
  preOnly: number;
  returned: number;
  failed: number;
  conflicted: number;
}
export interface NativeRunObservation {
  claimed: number;
  observed: number;
  conflicted: number;
  ambiguous: number;
  models: NativeSessionRow[];
  tools?: NativeToolObservation;
}
export interface NativeRun {
  runId: string;
  provider: NativeProvider;
  account: string;
  startedAt: number;
  sessions: string[];
  truncated: boolean;
  observations: NativeRunObservation | null;
}
export async function readNativeRun(id: string, target: WebUiTransportTarget, signal: AbortSignal): Promise<NativeRun | null> {
  const valid = () => target.targetOrigin && isTransportTargetStillValid(target) &&
    sameRunServer(target, resolveActiveTransportTarget());
  if (!AGENT_RUN_PATTERN.test(id)) throw new Error('请输入完整的 Native Run ID。');
  if (!valid()) throw new Error('当前 Server 已变化，请重新查询。');
  const response = await fetchAuthorizedWebUiResource(
    '/v0/webui/management/usage/native-runs?' + new URLSearchParams({run_id:id}),
    {method:'GET',cache:'no-store',signal},target
  );
  if (response.status === 401 || response.status === 403) throw new Error('管理鉴权失败，请检查 Server 连接配置。');
  if (response.status === 404 || response.status === 405) throw new Error('当前 Server 尚未支持 Native Run 查询，请升级。');
  if (!response.ok) throw new Error('查询失败（HTTP ' + response.status + '），请重试。');
  const body = object(await response.json());
  if (!valid()) throw new Error('当前 Server 已变化，请重新查询。');
  if (body.ok !== true || body.scope !== 'native_launch_session_association') throw invalid();
  if (body.run === null) {
    if (body.codex_turn_observations !== undefined || body.claude_prompt_observations !== undefined) throw invalid();
    return null;
  }
  const report = object(body.run), launch = object(report.launch);
  if (launch.run_id !== id || (launch.provider !== 'codex' && launch.provider !== 'claude') ||
    typeof launch.account_ref !== 'string' || !/^acct_[0-9a-f]{20}$/.test(launch.account_ref) ||
    typeof report.truncated !== 'boolean' || !Array.isArray(report.sessions) || report.sessions.length > 100 ||
    report.sessions.some(s => typeof s !== 'string' || !NATIVE_SESSION_PATTERN.test(s)) ||
    new Set(report.sessions).size !== report.sessions.length) throw invalid();
  const startedAt = count(launch.started_at_ms);
  if (!startedAt || startedAt > 8640000000000000) throw invalid();
  let observations: NativeRunObservation | null = null;
  if ((launch.provider === 'codex' && body.claude_prompt_observations !== undefined) ||
    (launch.provider === 'claude' && body.codex_turn_observations !== undefined)) throw invalid();
  const observed = launch.provider === 'claude' ? body.claude_prompt_observations : body.codex_turn_observations;
  if (observed !== undefined) {
    const o = object(observed);
    observations = {
      claimed: count(o.claimed_turns), observed: count(o.observed_turns),
      conflicted: count(o.conflicted_turns), ambiguous: count(o.ambiguous_turns),
      models: parseNativeModels(o.models)
    };
    if (o.tools !== undefined) {
      const t = object(o.tools);
      const tools = {observed:count(t.observed),preOnly:count(t.pre_only),returned:count(t.returned),failed:count(t.failed),conflicted:count(t.conflicted)};
      const sum = tools.preOnly + tools.returned + tools.failed + tools.conflicted;
      if (!Number.isSafeInteger(sum) || sum !== tools.observed) throw invalid();
      observations.tools = tools;
    }
    const excluded = observations.conflicted + observations.ambiguous;
    if (!Number.isSafeInteger(excluded) || excluded > observations.claimed ||
      observations.observed > observations.claimed - excluded ||
      (observations.observed > 0) !== (observations.models.length > 0)) throw invalid();
  }
  return {runId:id,provider:launch.provider,account:launch.account_ref,startedAt,
    sessions:report.sessions,truncated:report.truncated,observations};
}

export type HistorySource = 'gateway' | 'native';
export interface HistoryEntry {
  id: string;
  at: number;
  provider?: NativeProvider;
  account?: string;
}
export interface RunHistoryResult {
  entries: HistoryEntry[];
  examined: number;
  skipped: number;
  scanTruncated: boolean;
  resultTruncated: boolean;
  nextCursor?: string;
  order?: 'first_association_desc' | 'native_started_desc';
  firstCursor?: string;
  indexSkipped?: number;
  indexTruncated?: boolean;
}
export async function readRunHistory(source: HistorySource, target: WebUiTransportTarget, signal: AbortSignal, cursor?: string): Promise<RunHistoryResult> {
  const valid = () => target.targetOrigin && isTransportTargetStillValid(target) &&
    sameRunServer(target, resolveActiveTransportTarget());
  if (!valid()) throw new Error('当前 Server 已变化，请重新查询。');
  const response = await fetchAuthorizedWebUiResource(
    '/v0/webui/management/usage/run-history?' + new URLSearchParams(cursor ? {source,cursor} : {source}),
    {method:'GET',cache:'no-store',signal},target
  );
  if (response.status === 401 || response.status === 403) throw new Error('管理鉴权失败，请检查 Server 连接配置。');
  if (response.status === 404 || response.status === 405) throw new Error('当前 Server 尚未支持历史记录，请升级。');
  if (response.status === 409) throw new Error('历史索引已变化，请点击刷新历史。');
  if (!response.ok) throw new Error('查询失败（HTTP ' + response.status + '），请重试。');
  const body = object(await response.json());
  if (!valid()) throw new Error('当前 Server 已变化，请重新查询。');
  if (body.ok !== true || body.scope !== 'bounded_run_discovery' || body.source !== source) throw invalid();
  const h = object(body.history);
  const examined = count(h.examined), skipped = count(h.skipped);
  if (examined > 4096 || skipped > examined || typeof h.scan_truncated !== 'boolean' ||
    typeof h.result_truncated !== 'boolean' || !Array.isArray(h.entries) || h.entries.length > 30 ||
    h.entries.length > examined-skipped) throw invalid();
  const ids = new Set<string>();
  const entries = h.entries.map(value => {
    const r = object(value), at = count(r.at_ms);
    if (typeof r.run_id !== 'string' || !AGENT_RUN_PATTERN.test(r.run_id) ||
        ids.has(r.run_id) || at > 8640000000000000) throw invalid();
    ids.add(r.run_id);
    if (source === 'gateway') {
      if (r.provider !== undefined || r.account_ref !== undefined) throw invalid();
      return {id:r.run_id,at};
    }
    if (!at || (r.provider !== 'codex' && r.provider !== 'claude') ||
        typeof r.account_ref !== 'string' || !/^acct_[0-9a-f]{20}$/.test(r.account_ref)) throw invalid();
    return {id:r.run_id,at,provider:r.provider as NativeProvider,account:r.account_ref};
  });
  if (h.order !== undefined && h.order !== (source === 'gateway' ? 'first_association_desc' : 'native_started_desc')) throw invalid();
  const native = h.order === 'native_started_desc';
  const firstPattern = /^n1\.[0-9a-f]{32}\.0\.-$/;
  const pagePattern = /^n1\.[0-9a-f]{32}\.[1-9][0-9]{0,14}\.ar_[0-9a-f]{32}$/;
  const first = h.first_cursor;
  const next = h.next_cursor;
  const indexSkipped = h.index_skipped === undefined ? 0 : count(h.index_skipped);
  const indexTruncated = h.index_truncated === undefined ? false : h.index_truncated;
  if (typeof indexTruncated !== 'boolean' || indexSkipped > 65536 ||
      (!native && (first !== undefined || indexSkipped || indexTruncated))) throw invalid();
  if (native && first !== undefined && (typeof first !== 'string' || !firstPattern.test(first))) throw invalid();
  if (native && (entries.length || cursor || next !== undefined) && typeof first !== 'string') throw invalid();
  if (next !== undefined) {
    if (typeof next !== 'string' || !h.result_truncated || h.scan_truncated || examined !== 30) throw invalid();
    if (native) {
      if (!pagePattern.test(next) || typeof first !== 'string' || next.split('.')[1] !== first.split('.')[1] || next === cursor) throw invalid();
    } else if (h.order !== 'first_association_desc' || !/^[1-9][0-9]{0,18}$/.test(next) ||
      (cursor !== undefined && (next.length > cursor.length || (next.length === cursor.length && next >= cursor)))) throw invalid();
  }
  if (native && cursor !== undefined && (typeof first !== 'string' || cursor.split('.')[1] !== first.split('.')[1])) throw invalid();
  if (h.order !== undefined && (h.scan_truncated || examined > 30 || h.result_truncated !== (next !== undefined))) throw invalid();
  return {entries,examined,skipped,scanTruncated:h.scan_truncated,resultTruncated:h.result_truncated,
    order:h.order as RunHistoryResult['order'],nextCursor:next as string|undefined,
    firstCursor:first as string|undefined,indexSkipped,indexTruncated};
}
