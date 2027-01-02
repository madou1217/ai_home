import { committed, result } from './markdown-library-db';
import { notifyTaskCommit, taskDatabase } from './markdown-task-db';
import type { MarkdownTask, MarkdownTaskGroup } from './markdown-task-types';

export type { MarkdownTaskGroup } from './markdown-task-types';

export async function listTaskGroups(workspace: string): Promise<MarkdownTaskGroup[]> {
  const db = await taskDatabase();
  const rows = await result<MarkdownTaskGroup[]>(db.transaction('groups').objectStore('groups').index('workspace').getAll(workspace));
  return rows.sort((a, b) => a.createdAt - b.createdAt || a.id.localeCompare(b.id));
}

export async function saveTaskGroup(workspace: string, input: string, existing?: MarkdownTaskGroup) {
  const name = input.trim();
  if (!workspace) throw new Error('请选择工作区');
  if (!name) throw new Error('请输入分组名称');
  if (name.length > 120) throw new Error('分组名称最多 120 个字符');
  if (name === '未分组' || name === '全部待办') throw new Error('此名称为系统视图保留，请使用其他名称');
  const db = await taskDatabase();
  const tx = db.transaction('groups', 'readwrite');
  const done = committed(tx);
  const store = tx.objectStore('groups');
  const rows = await result<MarkdownTaskGroup[]>(store.index('workspace').getAll(workspace));
  const current = existing && rows.find(row => row.id === existing.id);
  if (existing && (!current || current.name !== existing.name)) {
    await done;
    throw new Error('分组已在另一窗口修改，请刷新后重试');
  }
  if (rows.some(row => row.id !== existing?.id && row.name.toLocaleLowerCase() === name.toLocaleLowerCase())) {
    await done;
    throw new Error('当前工作区已有同名分组');
  }
  const now = Date.now();
  const group: MarkdownTaskGroup = { id: current?.id || crypto.randomUUID(), workspace, name,
    createdAt: current?.createdAt || now, updatedAt: now };
  store.put(group);
  await done;
  notifyTaskCommit();
  return group;
}

// Destination and tasks are validated under one transaction: no cross-workspace
// moves and no partial batch, even when two windows organize tasks concurrently.
export async function moveTasksToGroup(workspace: string, ids: string[], groupId?: string) {
  const unique = [...new Set(ids)];
  if (!unique.length) throw new Error('请先选择待办');
  const db = await taskDatabase();
  const tx = db.transaction(['tasks', 'groups'], 'readwrite');
  const done = committed(tx);
  const store = tx.objectStore('tasks');
  const [rows, group] = await Promise.all([
    Promise.all(unique.map(id => result<MarkdownTask | undefined>(store.get(id)))),
    groupId ? result<MarkdownTaskGroup | undefined>(tx.objectStore('groups').get(groupId)) : undefined,
  ]);
  if (rows.some(row => !row || row.workspace !== workspace) || (groupId && group?.workspace !== workspace)) {
    await done;
    throw new Error('待办或目标分组不属于当前工作区，请刷新后重试');
  }
  const now = Date.now();
  for (const row of rows) if (row && (row.groupId || '') !== (groupId || '')) {
    store.put({ ...row, groupId: groupId || undefined, updatedAt: now });
  }
  await done;
  notifyTaskCommit();
}
