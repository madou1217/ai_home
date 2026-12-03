import { desktopRequirements } from '../../../../markdown-desktop/task-requirement-bridge';
import { buildServerScopedAppHref } from '../../services/app-navigation';
import {
  fetchAuthorizedWebUiResource, resolveActiveTransportTarget, subscribeTransportTargetChange,
  type WebUiTransportTarget,
} from '../../services/webui-auth-transport';
import type { Requirement } from '../requirements/requirements-api';
import { watchRequirementSnapshots } from '../requirements/requirement-snapshot-stream';
import { hasReviewedSubmission, type ReviewReceipt } from '../requirements/requirement-review-status';
import type { TaskRequirement } from './markdown-task-types';
import { readTaskSource, taskSource } from './markdown-requirement-source';

export type MarkdownRequirementLink = TaskRequirement;
type Row = Pick<Requirement, 'id' | 'source' | 'title' | 'updatedAt'> & ReviewReceipt;
interface CreateInput {
  taskId: string; title: string; description?: string; documentKey?: string; documentName?: string; workspace?: string;
}
const endpoint = '/v0/webui/requirements';
const changedServer = '请切回创建需求时使用的 AIH 服务';
const observedTime = () => performance.timeOrigin + performance.now();
const asError = (value: unknown) => value instanceof Error ? value : new Error(String(value));

function webScope(target: WebUiTransportTarget) {
  return 'web:' + (target.isRemote ? target.scopeKey : 'local@' + target.targetOrigin);
}
function currentWebTarget(server: string) {
  const target = resolveActiveTransportTarget();
  if (server !== webScope(target)) throw new Error(changedServer);
  return target;
}
export async function requirementScope(): Promise<string> {
  return desktopRequirements ? desktopRequirements.scope() : webScope(resolveActiveTransportTarget());
}
function link(row: Row, server: string, observedAt: number): MarkdownRequirementLink {
  return { id: row.id, server, title: row.title, status: row.status, updatedAt: row.updatedAt, done: hasReviewedSubmission(row), observedAt };
}
function rowsFrom(body: { requirements?: Row[]; snapshot?: { requirements?: Row[] } }): Row[] {
  const rows = (body.snapshot || body).requirements;
  if (!Array.isArray(rows)) throw new Error('AIH 服务未返回有效的需求列表');
  return rows;
}
async function readRows(server: string, ids: string[]) {
  if (desktopRequirements) return desktopRequirements.list<Row>(server, ids);
  const response = await fetchAuthorizedWebUiResource(endpoint, { cache: 'no-store' }, currentWebTarget(server));
  if (!response.ok) throw new Error('无法读取 AIH 需求（HTTP ' + response.status + '）');
  const rows = rowsFrom(await response.json());
  currentWebTarget(server);
  return rows;
}
export async function createTaskRequirement(input: CreateInput, server?: string): Promise<MarkdownRequirementLink> {
  const target = server ?? await requirementScope();
  const observedAt = observedTime();
  const title = input.title.trim();
  if (!title) throw new Error('请输入需求标题');
  const id = 'req_md_' + input.taskId;
  const client = desktopRequirements ? 'desktop' : 'web';
  const workspace = input.workspace || 'personal';
  const source = taskSource(input.taskId, workspace, client, input.documentKey);
  const description = [input.description?.trim(), input.documentName && '来源文档 · ' + input.documentName].filter(Boolean).join('\n\n');
  let row: Row | undefined;
  if (desktopRequirements) {
    row = await desktopRequirements.create<Row>(target, input.taskId, title, description, source);
  } else {
    const response = await fetchAuthorizedWebUiResource(endpoint, {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ id, title, source, description, priority: 1, mode: 'plan', status: 'idea' }),
    }, currentWebTarget(target));
    currentWebTarget(target);
    if (response.status === 409) {
      row = (await readRows(target, [id])).find(item => item.id === id);
    } else {
      const body = await response.json();
      if (!response.ok) throw new Error(body.message || body.error?.message || '创建需求失败（HTTP ' + response.status + '）');
      row = body.requirement;
    }
  }
  const origin = row && readTaskSource(row.source, row.id);
  if (!row || row.id !== id || origin?.taskId !== input.taskId || origin.client !== client || origin.workspace !== workspace) {
    throw new Error('AIH 返回的需求来源与当前待办不匹配');
  }
  return link(row, target, observedAt);
}

function select(rows: Row[], wanted: Set<string>, server: string, observedAt: number) {
  const client = desktopRequirements ? 'desktop' : 'web';
  return rows.filter(row => wanted.has(row.id) && readTaskSource(row.source, row.id)?.client === client)
    .map(row => link(row, server, observedAt));
}
export async function readTaskRequirements(links: MarkdownRequirementLink[]): Promise<MarkdownRequirementLink[]> {
  if (!links.length) return [];
  const server = await requirementScope();
  const wanted = new Set(links.filter(item => item.server === server).map(item => item.id));
  if (!wanted.size) throw new Error(changedServer);
  const observedAt = observedTime();
  return select(await readRows(server, Array.from(wanted)), wanted, server, observedAt);
}

// An initial snapshot and foreground/reconnect reads cover time spent asleep or offline.
// WebUI streams the board watch. Native windows poll through their authenticated host.
export function watchTaskRequirements(links: MarkdownRequirementLink[], receive: (links: MarkdownRequirementLink[]) => void,
  onError: (error: Error) => void): () => void {
  if (!links.length) return () => {};
  let active = true;
  let generation = 0;
  let source: EventSource | undefined;
  let bound = '';
  let inFlight = false;
  const refresh = async (force = false) => {
    if (inFlight && !force) return;
    const turn = ++generation;
    inFlight = true;
    const valid = () => active && turn === generation;
    try {
      const server = await requirementScope();
      if (!valid()) return;
      if (bound !== server) { source?.close(); source = undefined; bound = server; }
      const wanted = new Set(links.filter(item => item.server === server).map(item => item.id));
      if (!wanted.size) throw new Error(changedServer);
      const deliver = (rows: Row[], observed: number) => {
        const selected = select(rows, wanted, server, observed);
        receive(selected);
        if (selected.length < wanted.size) onError(new Error('部分关联需求已删除或来源已变更'));
      };
      if (!desktopRequirements && !source) {
        const current = (): boolean => active && source === events && webScope(resolveActiveTransportTarget()) === server;
        const events: EventSource = watchRequirementSnapshots(snapshot => {
          if (current()) deliver(snapshot.requirements, observedTime());
        }, () => {
          if (current()) onError(new Error('AIH 状态连接中断，正在重连'));
        }, currentWebTarget(server));
        source = events;
      }
      const observed = observedTime();
      const rows = await readRows(server, Array.from(wanted));
      if (valid()) deliver(rows, observed);
    } catch (e) { if (valid()) onError(asError(e)); }
    finally { if (valid()) inFlight = false; }
  };
  const foreground = () => { if (!document.hidden) void refresh(); };
  const timer = window.setInterval(foreground, desktopRequirements ? 5000 : 60000);
  window.addEventListener('online', foreground);
  window.addEventListener('focus', foreground);
  document.addEventListener('visibilitychange', foreground);
  const stopScope = desktopRequirements ? undefined : subscribeTransportTargetChange(() => { void refresh(true); });
  void refresh();
  return () => {
    active = false; source?.close(); stopScope?.(); window.clearInterval(timer);
    window.removeEventListener('online', foreground); window.removeEventListener('focus', foreground);
    document.removeEventListener('visibilitychange', foreground);
  };
}
export async function openTaskRequirement(requirement: MarkdownRequirementLink) {
  if (desktopRequirements) return desktopRequirements.open(requirement.server, requirement.id);
  const { serverId } = currentWebTarget(requirement.server);
  window.open(buildServerScopedAppHref('/projects/requirements', serverId, 'requirement=' + encodeURIComponent(requirement.id)), '_blank', 'noopener');
}
