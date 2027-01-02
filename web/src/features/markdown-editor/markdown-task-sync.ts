// 浏览器 IndexedDB（aih.markdown-tasks）与 aih-server 共享存储（/v0/webui/todolist）之间的
// 双向 LWW 实时同步桥接。
//
// 设计原则：
// 1. 本地 IndexedDB 仍是即时读写的单一视图缓存，离线或旧版服务端（404）下零报错降级；
// 2. 服务端维护 ~/.ai_home/run/todolist/store.json，与 CLI `aih todo` / `aih todolist` 同源；
// 3. 通过 SSE `/v0/webui/todolist/watch` 接收 CLI 或其他设备变更并实时合入 IndexedDB；
// 4. 所有合并采用 updatedAt Last-Write-Wins + 删除墓碑（deletedTaskIds / deletedGroupIds），
//    不丢失 WebUI 独有的 documentKeys / requirement 元信息。

import api from '@/services/api';
import { openSharedWebUiEventSource } from '@/services/shared-watch';
import { committed, result } from './markdown-library-db';
import { notifyTaskCommit, registerLocalTaskCommitHook, taskDatabase } from './markdown-task-db';
import type { MarkdownTask, MarkdownTaskGroup } from './markdown-task-types';

const BASE = '/webui/todolist';
const TOMBSTONE_STORAGE_KEY = 'aih.markdown-tasks.deleted.v1';

interface ServerTask {
  id: string;
  workspace: string;
  groupId?: string;
  title: string;
  done: boolean;
  note?: string;
  priority?: string;
  documentKeys?: string[];
  explicitDocumentKeys?: string[];
  inlineDocumentKeys?: string[];
  createdAt: number;
  updatedAt: number;
  batchPosition: number;
}

interface ServerSyncResponse {
  ok: boolean;
  updatedAtMs: number;
  groups: MarkdownTaskGroup[];
  tasks: ServerTask[];
  deletedGroupIds?: Record<string, number>;
  deletedTaskIds?: Record<string, number>;
}

interface LocalTombstones {
  tasks: Record<string, number>;
  groups: Record<string, number>;
}

function readTombstones(): LocalTombstones {
  try {
    const raw = localStorage.getItem(TOMBSTONE_STORAGE_KEY);
    if (!raw) return { tasks: {}, groups: {} };
    const parsed = JSON.parse(raw) as Partial<LocalTombstones>;
    return {
      tasks: parsed.tasks && typeof parsed.tasks === 'object' ? parsed.tasks : {},
      groups: parsed.groups && typeof parsed.groups === 'object' ? parsed.groups : {}
    };
  } catch {
    return { tasks: {}, groups: {} };
  }
}

function writeTombstones(next: LocalTombstones): void {
  try {
    localStorage.setItem(TOMBSTONE_STORAGE_KEY, JSON.stringify(next));
  } catch {
    // 忽略隐私模式或配额受限
  }
}

export function recordDeletedTaskTombstone(id: string): void {
  if (!id) return;
  const cur = readTombstones();
  cur.tasks[id] = Date.now();
  writeTombstones(cur);
}

export function recordDeletedGroupTombstone(id: string): void {
  if (!id) return;
  const cur = readTombstones();
  cur.groups[id] = Date.now();
  writeTombstones(cur);
}

let inFlightSync: Promise<boolean> | null = null;
let serverUnsupported = false;

/**
 * 与服务端执行一次双向 LWW 合并（将浏览器 IndexedDB 与 ~/.ai_home/run/todolist/store.json 对齐）。
 * 若本地发生增量写入/更新/删除，自动触发 notifyTaskCommit() 刷新全部窗口。
 */
export async function syncTodoListWithServer(): Promise<boolean> {
  if (serverUnsupported) return false;
  if (inFlightSync) return inFlightSync;

  inFlightSync = (async () => {
    try {
      const db = await taskDatabase();
      const readTx = db.transaction(['tasks', 'groups'], 'readonly');
      const [localTasks, localGroups] = await Promise.all([
        result<MarkdownTask[]>(readTx.objectStore('tasks').getAll()),
        result<MarkdownTaskGroup[]>(readTx.objectStore('groups').getAll())
      ]);
      const tombstones = readTombstones();

      const response = await api.post<ServerSyncResponse>(`${BASE}/sync`, {
        groups: localGroups,
        tasks: localTasks,
        deletedGroupIds: tombstones.groups,
        deletedTaskIds: tombstones.tasks
      });
      const data = response.data;
      if (!data?.ok) return false;

      const serverTasks = Array.isArray(data.tasks) ? data.tasks : [];
      const serverGroups = Array.isArray(data.groups) ? data.groups : [];
      const deletedTasks = data.deletedTaskIds || {};
      const deletedGroups = data.deletedGroupIds || {};

      // 将服务端墓碑同步到本地记录，防止后续重复复活
      const mergedTombstones: LocalTombstones = {
        tasks: { ...tombstones.tasks, ...deletedTasks },
        groups: { ...tombstones.groups, ...deletedGroups }
      };
      writeTombstones(mergedTombstones);

      const writeTx = db.transaction(['tasks', 'groups'], 'readwrite');
      const done = committed(writeTx);
      const taskStore = writeTx.objectStore('tasks');
      const groupStore = writeTx.objectStore('groups');

      const localTaskMap = new Map(localTasks.map((t) => [t.id, t]));
      const localGroupMap = new Map(localGroups.map((g) => [g.id, g]));
      let changed = false;

      // 1. 删除服务端已墓碑标记的分组与任务
      for (const [gid, delTs] of Object.entries(deletedGroups)) {
        const local = localGroupMap.get(gid);
        if (local && delTs >= local.updatedAt) {
          groupStore.delete(gid);
          localGroupMap.delete(gid);
          changed = true;
        }
      }
      for (const [tid, delTs] of Object.entries(deletedTasks)) {
        const local = localTaskMap.get(tid);
        if (local && delTs >= local.updatedAt) {
          taskStore.delete(tid);
          localTaskMap.delete(tid);
          changed = true;
        }
      }

      // 2. 合入服务端分组
      for (const sg of serverGroups) {
        if (!sg?.id || !sg.name) continue;
        const local = localGroupMap.get(sg.id);
        if (!local || sg.updatedAt > local.updatedAt || local.name !== sg.name) {
          groupStore.put({
            id: sg.id,
            workspace: sg.workspace || 'personal',
            name: sg.name,
            createdAt: sg.createdAt || Date.now(),
            updatedAt: sg.updatedAt || Date.now()
          });
          changed = true;
        }
      }

      // 3. 合入服务端任务（保留本地独有的 requirement / documentKeys 绑定）
      for (const st of serverTasks) {
        if (!st?.id || !st.title) continue;
        const local = localTaskMap.get(st.id);
        const docKeys = local?.documentKeys?.length
          ? local.documentKeys
          : (Array.isArray(st.documentKeys) ? st.documentKeys : []);
        const needsWrite = !local
          || st.updatedAt > local.updatedAt
          || local.title !== st.title
          || local.done !== Boolean(st.done)
          || (local.groupId || '') !== (st.groupId || '');
        if (needsWrite) {
          const merged: MarkdownTask & { note?: string; priority?: string } = {
            ...(local || {}),
            id: st.id,
            workspace: st.workspace || local?.workspace || 'personal',
            groupId: st.groupId || undefined,
            title: st.title,
            done: Boolean(st.done),
            documentKeys: docKeys,
            explicitDocumentKeys: local?.explicitDocumentKeys ?? (Array.isArray(st.explicitDocumentKeys) ? st.explicitDocumentKeys : docKeys),
            inlineDocumentKeys: local?.inlineDocumentKeys ?? (Array.isArray(st.inlineDocumentKeys) ? st.inlineDocumentKeys : []),
            createdAt: st.createdAt || local?.createdAt || Date.now(),
            updatedAt: st.updatedAt || Date.now(),
            batchPosition: typeof st.batchPosition === 'number' ? st.batchPosition : (local?.batchPosition ?? 0)
          };
          if (st.note) merged.note = st.note;
          if (st.priority) merged.priority = st.priority;
          taskStore.put(merged);
          changed = true;
        }
      }

      await done;
      if (changed) notifyTaskCommit('server');
      return true;
    } catch (error: unknown) {
      const status = (error as { response?: { status?: number } })?.response?.status;
      if (status === 404) {
        serverUnsupported = true;
      }
      return false;
    } finally {
      inFlightSync = null;
    }
  })();

  return inFlightSync;
}

let pushDebounceTimer: number | null = null;

/** 在本地 IndexedDB 写入后异步触发一次去抖同步，确保 WebUI 与 CLI 秒级一致。 */
export function scheduleTodoListPush(): void {
  if (serverUnsupported || typeof window === 'undefined') return;
  if (pushDebounceTimer !== null) window.clearTimeout(pushDebounceTimer);
  pushDebounceTimer = window.setTimeout(() => {
    pushDebounceTimer = null;
    void syncTodoListWithServer();
  }, 180);
}

/**
 * 订阅服务端 TodoList 变更流（SSE）：
 * 无论通过 `aih todo` CLI 还是其他设备修改，Markdown 编辑器待办视图均实时更新。
 */
export function subscribeTodoListServerSync(): () => void {
  if (typeof window === 'undefined') return () => {};
  const stopLocalHook = registerLocalTaskCommitHook(scheduleTodoListPush);
  void syncTodoListWithServer();

  let active = true;
  let timer: number | null = null;
  const triggerSync = () => {
    if (!active || serverUnsupported) return;
    if (timer !== null) window.clearTimeout(timer);
    timer = window.setTimeout(() => {
      timer = null;
      if (active) void syncTodoListWithServer();
    }, 150);
  };

  const source = openSharedWebUiEventSource(`/v0${BASE}/watch`);
  source.onmessage = (evt) => {
    try {
      const payload = JSON.parse(String(evt.data || '{}')) as { type?: string };
      if (payload.type === 'changed') triggerSync();
    } catch {
      triggerSync();
    }
  };
  const onFocus = () => {
    if (document.visibilityState === 'visible') triggerSync();
  };
  window.addEventListener('focus', onFocus);
  document.addEventListener('visibilitychange', onFocus);

  return () => {
    active = false;
    stopLocalHook();
    if (timer !== null) window.clearTimeout(timer);
    source.close();
    window.removeEventListener('focus', onFocus);
    document.removeEventListener('visibilitychange', onFocus);
  };
}
