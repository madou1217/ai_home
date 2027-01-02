import type { LibraryItem } from './markdown-library';
import { committed, database, result } from './markdown-library-db';
import { editTask, notifyTaskCommit, taskDatabase } from './markdown-task-db';
import type { MarkdownTask, MarkdownTaskGroup, TaskRequirement } from './markdown-task-types';

export type { MarkdownTask, TaskRequirement } from './markdown-task-types';
export { subscribeTasks } from './markdown-task-db';

function taskTitle(input: string) {
  const title = input.trim();
  if (!title) throw new Error('请输入待办名称');
  return title;
}

async function documentRows(keys: string[]): Promise<LibraryItem[]> {
  if (!keys.length) return [];
  const db = await database();
  const items = db.transaction('items').objectStore('items');
  const rows = await Promise.all(keys.map(async key => {
    const item = await result<LibraryItem | undefined>(items.get(key));
    return item?.aliasOf ? result<LibraryItem | undefined>(items.get(item.aliasOf)) : item;
  }));
  return rows.filter((row): row is LibraryItem => Boolean(row));
}

function sortTasks(rows: MarkdownTask[]) {
  return rows.sort((a, b) =>
    b.createdAt - a.createdAt || a.batchPosition - b.batchPosition || a.id.localeCompare(b.id));
}

export async function listTasks(workspace: string): Promise<MarkdownTask[]> {
  const db = await taskDatabase();
  const tasks = db.transaction('tasks').objectStore('tasks');
  return sortTasks(await result<MarkdownTask[]>(tasks.index('workspace').getAll(workspace)));
}

export async function tasksForDocument(key: string): Promise<MarkdownTask[]> {
  const [document] = await documentRows([key]);
  if (!document) return [];
  const db = await taskDatabase();
  return sortTasks(await result<MarkdownTask[]>(db.transaction('tasks').objectStore('tasks').index('document').getAll(document.key)));
}

export async function readTask(id: string): Promise<MarkdownTask | undefined> {
  const db = await taskDatabase();
  return result(db.transaction('tasks').objectStore('tasks').get(id));
}

export function taskDocuments(task: MarkdownTask) { return documentRows(task.documentKeys); }

interface NewTask { title: string; done?: boolean }
async function insertTasks(workspace: string, entries: NewTask[], documentKeys: string[], groupId?: string) {
  if (!workspace) throw new Error('请选择工作区');
  if (!entries.length) throw new Error('请至少添加一项待办');
  const now = Date.now();
  const rows: MarkdownTask[] = entries.map((entry, batchPosition) => ({
    id: crypto.randomUUID(), workspace, title: taskTitle(entry.title), done: !!entry.done,
    documentKeys, explicitDocumentKeys: documentKeys, createdAt: now, updatedAt: now, batchPosition,
  }));
  const db = await taskDatabase();
  const tx = db.transaction(['tasks', 'groups'], 'readwrite');
  const done = committed(tx);
  if (groupId) {
    const group = await result<MarkdownTaskGroup | undefined>(tx.objectStore('groups').get(groupId));
    if (group?.workspace !== workspace) { await done; throw new Error('目标分组不属于当前工作区'); }
    rows.forEach(row => { row.groupId = groupId; });
  }
  const tasks = tx.objectStore('tasks');
  for (const row of rows) tasks.add(row);
  await done;
  notifyTaskCommit();
  return rows;
}

export function createTasks(workspace: string, entries: NewTask[], groupId?: string): Promise<MarkdownTask[]> {
  return insertTasks(workspace, entries, [], groupId);
}

export async function createTask(input: { title: string; workspace: string; documentKeys?: string[] }): Promise<MarkdownTask> {
  const keys = [...new Set(input.documentKeys)];
  const docs = await documentRows(keys);
  if (docs.length !== keys.length) throw new Error('要引用的文档未存入文档库');
  const [row] = await insertTasks(input.workspace, [input], [...new Set(docs.map(d => d.key))]);
  return row;
}

export function renameTask(id: string, input: string, expectedTitle?: string) {
  return editTask(id, current => {
    const title = taskTitle(input);
    if (current.title === title) return current;
    if (expectedTitle !== undefined && current.title !== expectedTitle) throw new Error('待办名称已在另一窗口修改，请重新编辑');
    return { ...current, title };
  });
}

export function setTaskDone(id: string, done: boolean) {
  return editTask(id, current => {
    if (current.requirementServer || current.requirement) throw new Error('此待办的完成状态随 AIH 需求更新');
    return current.done === done ? current : { ...current, done };
  });
}

function changeDocumentLink(task: MarkdownTask, key: string, field: 'explicitDocumentKeys' | 'inlineDocumentKeys', include: boolean) {
  // Version 1 only supported explicit attachments.
  let explicit = task.explicitDocumentKeys ?? task.documentKeys;
  let inline = task.inlineDocumentKeys ?? [];
  const previous = field === 'explicitDocumentKeys' ? explicit : inline;
  if (previous.includes(key) === include) return task;
  const next = include ? [...previous, key] : previous.filter(item => item !== key);
  if (field === 'explicitDocumentKeys') explicit = next;
  else inline = next;
  return { ...task, explicitDocumentKeys: explicit, inlineDocumentKeys: inline, documentKeys: [...new Set([...explicit, ...inline])] };
}

export async function linkTaskDocument(id: string, key: string) {
  const [document] = await documentRows([key]);
  if (!document) throw new Error('要引用的文档未存入文档库');
  return editTask(id, current => changeDocumentLink(current, document.key, 'explicitDocumentKeys', true));
}

export async function unlinkTaskDocument(id: string, key: string) {
  const [document] = await documentRows([key]);
  const target = document?.key ?? key;
  return editTask(id, current => changeDocumentLink(current, target, 'explicitDocumentKeys', false));
}

/** Reconcile Markdown links from a durably saved document, including links into other workspaces. */
export async function syncDocumentTaskLinks(key: string, ids: string[], revision?: number): Promise<void> {
  const [document] = await documentRows([key]);
  if (!document || (revision !== undefined && document.revision !== revision)) return;
  const db = await taskDatabase();
  const tx = db.transaction(['tasks', 'documentRevisions'], 'readwrite');
  const finished = committed(tx);
  const revisions = tx.objectStore('documentRevisions');
  const previous = await result<number | undefined>(revisions.get(document.key));
  if (previous !== undefined && previous > document.revision) return finished;
  if (previous !== document.revision) revisions.put(document.revision, document.key);
  const tasks = tx.objectStore('tasks');
  const records = await result<MarkdownTask[]>(tasks.index('document').getAll(document.key));
  const attached = new Set(records.map(task => task.id));
  const wanted = new Set(ids);
  const additions = await Promise.all([...wanted].filter(id => !attached.has(id)).map(id =>
    result<MarkdownTask | undefined>(tasks.get(id))));
  let changed = false;
  for (const current of [...records, ...additions]) {
    if (!current) continue;
    const next = changeDocumentLink(current, document.key, 'inlineDocumentKeys', wanted.has(current.id));
    if (next !== current) {
      tasks.put({ ...next, updatedAt: Date.now() });
      changed = true;
    }
  }
  await finished;
  if (changed) notifyTaskCommit();
}

function checkRequirementServer(task: MarkdownTask, server: string) {
  if (!server) throw new Error('请先连接需求管理');
  if (task.requirementServer && task.requirementServer !== server) throw new Error('此待办已绑定其他 AIH 服务，请切回原连接');
}

export function prepareTaskRequirement(id: string, server: string) {
  return editTask(id, current => {
    checkRequirementServer(current, server);
    return current.requirementServer === server ? current : { ...current, requirementServer: server };
  });
}

function sameRequirement(previous: TaskRequirement | undefined, next: TaskRequirement) {
  return previous?.id === next.id && previous.server === next.server &&
    previous.updatedAt === next.updatedAt && previous.status === next.status &&
    previous.title === next.title && previous.done === next.done;
}

export function setTaskRequirement(id: string, requirement: TaskRequirement) {
  return editTask(id, current => {
    checkRequirementServer(current, requirement.server);
    if (!requirement.id || !Number.isSafeInteger(requirement.updatedAt) || requirement.updatedAt < 0) {
      throw new Error('需求服务返回的卡片无效');
    }
    const previous = current.requirement;
    if (previous && previous.id !== requirement.id) throw new Error('此待办已关联另一项需求');
    const done = (requirement.status === 'done' || requirement.status === 'archived') && requirement.done === true;
    const next = { ...requirement, done };
    if (previous) {
      if (previous.updatedAt > requirement.updatedAt) return current;
      if (previous.updatedAt === requirement.updatedAt) {
        const order = (next.observedAt ?? 0) - (previous.observedAt ?? 0);
        if (order < 0 || (order === 0 && (previous.done || !done))) return current;
      }
    }
    return { ...current, done, requirementServer: requirement.server, requirement: next };
  }, (before, after) => !sameRequirement(before.requirement, after.requirement!));
}
