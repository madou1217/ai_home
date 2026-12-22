import type {
  ChatRuntimeApi,
  DirectorySession,
  SessionDirectoryPage,
} from '@/chat-runtime';
import type { AggregatedProject, Provider, Session } from '@/types';
import { branchResultSession } from './message-operation';
import { isRuntimeOnlyWork, runtimeIdFromWorkKey, workRuntimeKey } from './work-runtime-identity';

export interface CanonicalSessionDirectoryQuery {
  /** 缺省 = 该项目下所有已注册 provider（一次请求，客户端按 providers 过滤）。 */
  readonly provider?: Provider;
  /** provider 缺省时的允许名单。 */
  readonly providers?: readonly Provider[];
  readonly projectPath: string;
  readonly sessionId?: string;
  readonly nativeSessionId?: string;
}

export interface CanonicalSessionDirectoryFocus {
  readonly provider?: string;
  readonly projectPath?: string;
  readonly nativeSessionId?: string;
}

export interface CanonicalSessionDirectoryResult {
  readonly sessions: readonly Session[];
}

export type CanonicalSessionDirectoryRequestStatus = 'loading' | 'ready' | 'failed';

/**
 * 目录请求状态机：result 始终保留最近一次成功数据，
 * key 变化 / 刷新 / 失败期间不清空，仅以 status + stale 表达。
 */
export interface CanonicalSessionDirectoryRequestState {
  readonly key: string;
  readonly result: CanonicalSessionDirectoryResult;
  readonly status: CanonicalSessionDirectoryRequestStatus;
  /** true 表示当前展示的 result 来自其他 key（后台刷新中的旧数据）。 */
  readonly stale: boolean;
  /** true 表示当前展示的 result 来自离线缓存回退（服务端不可达时的磁盘数据）。 */
  readonly offlineCached: boolean;
}

export type CanonicalSessionDirectoryRequestAction =
  | { readonly type: 'begin'; readonly key: string }
  | { readonly type: 'succeed'; readonly key: string; readonly result: CanonicalSessionDirectoryResult }
  | { readonly type: 'fail'; readonly key: string }
  | { readonly type: 'restore'; readonly key: string; readonly result: CanonicalSessionDirectoryResult }
  | { readonly type: 'pending'; readonly key: string }
  | { readonly type: 'empty' };

export const EMPTY_CANONICAL_SESSION_DIRECTORY: CanonicalSessionDirectoryResult = Object.freeze({
  sessions: Object.freeze([]),
});

export function createCanonicalSessionDirectoryRequestState(
  pending: boolean,
): CanonicalSessionDirectoryRequestState {
  return {
    key: '',
    result: EMPTY_CANONICAL_SESSION_DIRECTORY,
    status: pending ? 'loading' : 'ready',
    stale: false,
    offlineCached: false,
  };
}

/** 仅当保留了其他 key 的旧数据时才标记 stale。 */
function retainingStaleData(
  state: CanonicalSessionDirectoryRequestState,
  key: string,
): boolean {
  return state.stale || (state.result.sessions.length > 0 && state.key !== key);
}

export function reduceCanonicalSessionDirectoryRequest(
  state: CanonicalSessionDirectoryRequestState,
  action: CanonicalSessionDirectoryRequestAction,
): CanonicalSessionDirectoryRequestState {
  switch (action.type) {
    case 'begin':
      // 后台刷新：保留上一份结果；key 变化期间旧数据标 stale，不清空列表。
      return { ...state, status: 'loading', stale: retainingStaleData(state, action.key) };
    case 'succeed':
      return { key: action.key, result: action.result, status: 'ready', stale: false, offlineCached: false };
    case 'fail':
      // 失败保留旧数据，仅置 failed 状态，交由 UI 展示重试入口。
      return { ...state, status: 'failed', stale: retainingStaleData(state, action.key) };
    case 'restore':
      // 离线回退：无内存旧数据时载入磁盘缓存，保持 failed 语义并标注来源。
      return { key: action.key, result: action.result, status: 'failed', stale: false, offlineCached: true };
    case 'pending':
      // 项目目录尚未加载完成：视为加载中并保留旧数据，不当作"确实无项目"。
      return { ...state, status: 'loading', stale: retainingStaleData(state, action.key) };
    case 'empty':
      // 目录已就绪但确实没有可查询的项目：回到空目录。
      return createCanonicalSessionDirectoryRequestState(false);
  }
}

export function combineCanonicalSessionDirectoryResults(
  results: readonly CanonicalSessionDirectoryResult[],
): CanonicalSessionDirectoryResult {
  const sessions = new Map<string, Session>();
  results.flatMap((result) => result.sessions).forEach((session) => {
    const identity = sessionIdentity(session);
    const current = sessions.get(identity);
    if (!current || session.updatedAt > current.updatedAt) sessions.set(identity, session);
  });
  // Base and focus requests can straddle the first native binding. The
  // provider identity supersedes the placeholder, regardless of timestamps.
  for (const session of sessions.values()) {
    if (session.runtimeSessionId && !isRuntimeOnlyWork(session)) {
      sessions.delete(nativeIdentity(session.provider, workRuntimeKey(session.runtimeSessionId)));
    }
  }
  return { sessions: sortSessionsByActivity([...sessions.values()]) };
}

export function overlayCanonicalSessionDirectoryFocus(
  base: CanonicalSessionDirectoryResult,
  exact: CanonicalSessionDirectoryResult,
  focus: CanonicalSessionDirectoryQuery,
): CanonicalSessionDirectoryResult {
  if (focus.sessionId) {
    // A retry can acquire its native ID between the directory and focus reads.
    const sessions = base.sessions.filter((session) => session.runtimeSessionId !== focus.sessionId);
    return combineCanonicalSessionDirectoryResults([{ sessions }, exact]);
  }
  const nativeSessionId = String(focus.nativeSessionId || '').trim();
  if (!nativeSessionId) {
    return combineCanonicalSessionDirectoryResults([base, exact]);
  }
  if (!focus.provider) return combineCanonicalSessionDirectoryResults([base, exact]);
  const focusedIdentity = nativeIdentity(focus.provider, nativeSessionId);
  const baseWithoutFocusedIdentity = {
    sessions: base.sessions.filter((session) => sessionIdentity(session) !== focusedIdentity),
  };
  return combineCanonicalSessionDirectoryResults([baseWithoutFocusedIdentity, exact]);
}

export function resolveCanonicalSessionDirectoryFocus(
  session: Session | null,
  persisted: CanonicalSessionDirectoryFocus,
): CanonicalSessionDirectoryFocus {
  if (session && (session.draft || !session.projectPath)) return {};
  return {
    provider: session?.provider || persisted.provider,
    projectPath: session?.projectPath || persisted.projectPath,
    nativeSessionId: session?.id || persisted.nativeSessionId,
  };
}

export function buildCanonicalSessionDirectoryQueries(
  projects: readonly AggregatedProject[],
  providers: readonly Provider[],
  focus: CanonicalSessionDirectoryFocus = {},
): CanonicalSessionDirectoryQuery[] {
  const queries = new Map<string, CanonicalSessionDirectoryQuery>();
  // 按项目去重后批量读取，provider 名单仍由客户端过滤。
  projects.forEach((project) => {
    const projectPath = project.path.trim();
    if (!projectPath) return;
    const query = { projectPath, providers };
    queries.set(directoryQueryIdentity(query), query);
  });
  const focusProvider = providers.find((provider) => provider === focus.provider);
  const focusProjectPath = String(focus.projectPath || '').trim();
  const nativeSessionId = String(focus.nativeSessionId || '').trim();
  if (focusProvider && focusProjectPath && nativeSessionId) {
    const sessionId = runtimeIdFromWorkKey(nativeSessionId);
    const query = {
      provider: focusProvider,
      projectPath: focusProjectPath,
      ...(sessionId ? { sessionId } : { nativeSessionId }),
    };
    queries.set(directoryQueryIdentity(query), query);
  }
  return [...queries.values()];
}

export type SessionDirectoryApi = Pick<ChatRuntimeApi, 'listSessions' | 'listSessionDirectory'>;

// Share only in-flight requests on the same bound transport, never across servers.
interface DirectoryRequests {
  readonly pending: Map<string, Promise<SessionDirectoryPage>>;
  windowStart: number;
  used: number;
}
const directoryRequests = new WeakMap<SessionDirectoryApi, DirectoryRequests>();
const DIRECTORY_REQUEST_BUDGET = 120;
const DIRECTORY_BUDGET_WINDOW_MS = 2000;

async function guardedPage(
  api: SessionDirectoryApi,
  key: string,
  read: () => Promise<SessionDirectoryPage>,
  current: () => boolean,
  exact = false,
): Promise<SessionDirectoryPage> {
  const requests: DirectoryRequests = directoryRequests.get(api) ?? {
    pending: new Map(), windowStart: Date.now(), used: 0,
  };
  directoryRequests.set(api, requests);
  while (current()) {
    const pending = requests.pending.get(key);
    if (pending) return pending;
    const now = Date.now();
    const remaining = requests.windowStart + DIRECTORY_BUDGET_WINDOW_MS - now;
    if (remaining <= 0) {
      requests.windowStart = now;
      requests.used = 0;
    }
    if (requests.used < DIRECTORY_REQUEST_BUDGET) {
      requests.used += 1;
      const request = read().finally(() => requests.pending.delete(key));
      requests.pending.set(key, request);
      return request;
    }
    // An exact lookup must fail closed. Large legacy lists may continue in the
    // next window, but not after unmount, a server switch or a newer refresh.
    if (exact) throw new Error('chat_session_lookup_throttled');
    await new Promise<void>((resolve) => setTimeout(resolve, remaining));
  }
  throw new Error('chat_directory_request_superseded');
}

function projectPages(queries: readonly CanonicalSessionDirectoryQuery[]) {
  const pages: CanonicalSessionDirectoryQuery[][] = [];
  let size = 0;
  for (const query of queries) {
    const length = new URLSearchParams({ projectPath: query.projectPath }).toString().length + 1;
    if (!pages.length || pages[pages.length - 1].length >= 64 || size + length > 7000) {
      pages.push([]);
      size = 0;
    }
    pages[pages.length - 1].push(query);
    size += length;
  }
  return pages;
}

export async function loadCanonicalSessionDirectory(
  queries: readonly CanonicalSessionDirectoryQuery[],
  api: SessionDirectoryApi,
  current: () => boolean = () => true,
): Promise<CanonicalSessionDirectoryResult> {
  const byPath = new Map<string, CanonicalSessionDirectoryQuery>();
  const singles: CanonicalSessionDirectoryQuery[] = [];
  for (const query of queries) {
    if (query.provider || query.sessionId || query.nativeSessionId || !api.listSessionDirectory) singles.push(query);
    else byPath.set(query.projectPath, query);
  }
  const sessions: Session[] = [];
  const readBatch = api.listSessionDirectory?.bind(api);
  if (readBatch) {
    for (const page of projectPages([...byPath.values()])) {
      const paths = page.map((query) => query.projectPath);
      const result = await guardedPage(api, JSON.stringify(paths), () => readBatch(paths), current);
      for (const row of result.sessions) {
        const query = byPath.get(row.projectPath);
        if (query) sessions.push(...projectRuntimeSession(row, query));
      }
      singles.push(...page.slice(result.projectPaths.length));
    }
  }
  const remaining = await mapWithConcurrency(singles, async (query) => {
    const { projectPath, provider, nativeSessionId, sessionId } = query;
    const page = await guardedPage(api, directoryQueryIdentity(query), async () => ({
      projectPaths: [projectPath],
      sessions: await api.listSessions({ projectPath, provider, nativeSessionId, sessionId }),
    }), current, Boolean(sessionId || nativeSessionId));
    return page.sessions.flatMap((row) => projectRuntimeSession(row, query));
  }, 6);
  return combineCanonicalSessionDirectoryResults([{ sessions: sessions.concat(remaining.flat()) }]);
}

async function mapWithConcurrency<T, R>(
  items: readonly T[],
  worker: (item: T, index: number) => Promise<R>,
  limit: number,
): Promise<R[]> {
  const results = new Array<R>(items.length);
  let nextIndex = 0;
  const runWorker = async () => {
    while (nextIndex < items.length) {
      const index = nextIndex;
      nextIndex += 1;
      results[index] = await worker(items[index], index);
    }
  };
  const workerCount = Math.min(Math.max(1, Number(limit) || 1), items.length);
  await Promise.all(Array.from({ length: workerCount }, () => runWorker()));
  return results;
}

export function mergeCanonicalSessionDirectory(
  projects: readonly AggregatedProject[],
  canonicalSessions: readonly Session[],
): AggregatedProject[] {
  const sessionsByProject = groupSessionsByProject(canonicalSessions);
  const knownPaths = new Set(projects.map((project) => project.path));
  const missingProjects = [...sessionsByProject.entries()]
    .filter(([projectPath]) => !knownPaths.has(projectPath))
    .map(([projectPath, sessions]) => ({
      id: `canonical:${projectPath}`,
      name: projectPath.split('/').filter(Boolean).slice(-1)[0] || projectPath,
      path: projectPath,
      providers: [...new Set(sessions.map((session) => session.provider))],
      sessions: sortSessionsByActivity(sessions),
    }));
  return sortProjectsByActivity([...projects, ...missingProjects].map((project) => {
    const canonical = sessionsByProject.get(project.path);
    if (!canonical?.length) return project;
    return mergeProjectSessions(project, canonical);
  }));
}

function projectRuntimeSession(
  session: DirectorySession,
  query: CanonicalSessionDirectoryQuery,
): Session[] {
  const nativeSessionId = typeof session.runtimeBinding.nativeSessionId === 'string'
    ? session.runtimeBinding.nativeSessionId.trim()
    : '';
  const providerAllowed = query.provider
    ? session.provider === query.provider
    : !query.providers || query.providers.includes(session.provider as Provider);
  // A bookmarked retry can still be running before its first native ID.
  // Never use that exception for directory scans, prewarms or stage runs.
  const openingActiveTurn = query.sessionId === session.sessionId && session.activeTurn?.turnId
    && !('requirementStage' in session.policy) && !('requirementStage' in session.runtimeBinding);
  if (!providerAllowed
    || (query.sessionId && session.sessionId !== query.sessionId)
    || (!nativeSessionId && (!(session.unboundFailure || openingActiveTurn) || session.policy.lineage))
    || session.projectPath !== query.projectPath
    || (query.nativeSessionId && nativeSessionId !== query.nativeSessionId)) return [];
  if (session.policy.lineage) {
    return [{ ...branchResultSession({ result: { session } }), status: session.state }];
  }
  return [{
    id: nativeSessionId || workRuntimeKey(session.sessionId),
    // Keep the canonical runtime identity on the project session. Without
    // this, a deep link selects the provider's default account and the
    // runtime surface rejects the existing session as an account mismatch.
    runtimeSessionId: session.sessionId,
    title: sessionTitle(session.policy.title),
    createdAt: session.createdAt,
    updatedAt: session.updatedAt,
    provider: session.provider as Provider,
    accountRef: session.executionAccountRef,
    projectPath: query.projectPath,
    model: typeof session.policy.model === 'string' ? session.policy.model : undefined,
    status: session.state,
  }];
}

function groupSessionsByProject(sessions: readonly Session[]): Map<string, Session[]> {
  const grouped = new Map<string, Session[]>();
  sessions.forEach((session) => {
    const projectPath = String(session.projectPath || '').trim();
    if (!projectPath) return;
    const current = grouped.get(projectPath) || [];
    current.push(session);
    grouped.set(projectPath, current);
  });
  return grouped;
}

function mergeProjectSessions(
  project: AggregatedProject,
  canonicalSessions: readonly Session[],
): AggregatedProject {
  const sessions = new Map<string, Session>();
  project.sessions.forEach((session) => sessions.set(sessionIdentity(session), session));
  canonicalSessions.forEach((canonical) => {
    const identity = sessionIdentity(canonical);
    const history = sessions.get(identity);
    sessions.set(identity, history ? mergeSessionHistory(history, canonical) : canonical);
  });
  const mergedSessions = sortSessionsByActivity([...sessions.values()]);
  return {
    ...project,
    providers: [...new Set([
      ...project.providers,
      ...canonicalSessions.map((session) => session.provider),
    ])],
    sessions: mergedSessions,
    ...(project.sessionTotal === undefined ? {} : {
      sessionTotal: Math.max(project.sessionTotal, mergedSessions.length),
    }),
  };
}

// 记录被创建/物化不是对话活动：打开一个原生会话会新建 canonical 记录并写入
// 当前时间，但它并不代表这条会话刚有过消息。只有 updatedAt 明显晚于 createdAt
// 才能说明该记录真的被对话事件推进过；否则以原生历史的活动时间为准。
// 容差覆盖旧版本把 session.created 自身的写入时间算进 updated_at 的偏移。
const RECORD_TOUCH_WINDOW_MS = 10_000;

function mergeSessionHistory(history: Session, canonical: Session): Session {
  const canonicalTitle = sessionTitle(canonical.title);
  const historyTitle = sessionTitle(history.title);
  const canonicalActivityAt = canonical.createdAt !== undefined
    && canonical.updatedAt - canonical.createdAt < RECORD_TOUCH_WINDOW_MS
    ? 0
    : canonical.updatedAt;
  return {
    ...canonical,
    ...history,
    ...(canonical.runtimeSessionId ? {
      runtimeSessionId: canonical.runtimeSessionId,
      accountRef: canonical.accountRef,
      // A freshly created canonical row has a placeholder title until its
      // first prompt is persisted. Keep the native/history title in that
      // window instead of regressing the visible row to "新会话".
      title: isPlaceholderTitle(canonicalTitle) && !isPlaceholderTitle(historyTitle)
        ? history.title : canonical.title,
    } : {}),
    updatedAt: Math.max(history.updatedAt, canonicalActivityAt),
    status: canonical.status,
  };
}

function sessionTitle(value: unknown): string {
  return value === undefined || value === null ? '' : String(value).trim();
}

function isPlaceholderTitle(value: string): boolean {
  return !value || value === '新会话' || value === '新对话';
}

function sessionIdentity(value: Pick<Session, 'provider' | 'id'> | CanonicalSessionDirectoryQuery): string {
  const identity = 'id' in value ? value.id : value.projectPath;
  return nativeIdentity((value.provider || '*') as Provider, identity);
}

function nativeIdentity(provider: Provider, nativeSessionId: string): string {
  return `${provider}\u0000${nativeSessionId}`;
}

function directoryQueryIdentity(query: CanonicalSessionDirectoryQuery): string {
  return `${query.provider || '*'}\u0000${query.projectPath}\u0000${query.nativeSessionId || ''}\u0000${query.sessionId || ''}`;
}

function sortSessionsByActivity(sessions: Session[]): Session[] {
  return [...sessions].sort((left, right) => {
    const delta = (Number(right.updatedAt) || 0) - (Number(left.updatedAt) || 0);
    if (delta !== 0) return delta;
    // 时间相同（旧会话 updatedAt=0、同一批次物化）时必须有确定顺序，
    // 否则每次快照合并都会按输入顺序重排，列表行会来回跳。
    return sessionIdentity(left).localeCompare(sessionIdentity(right));
  });
}

function sortProjectsByActivity(projects: readonly AggregatedProject[]): AggregatedProject[] {
  return [...projects].sort((left, right) => {
    const delta = projectActivity(right) - projectActivity(left);
    if (delta !== 0) return delta;
    return String(left.path || left.id).localeCompare(String(right.path || right.id));
  });
}

function projectActivity(project: AggregatedProject): number {
  return Math.max(
    Number(project.addedAt) || 0,
    ...project.sessions.map((session) => Number(session.updatedAt) || 0),
  );
}
