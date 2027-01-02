import type { MarkdownTask } from './markdown-task-types';

let connection: Promise<IDBDatabase> | undefined;

// Previously released windows open the document library at exactly version 1.
// A separate task database lets those windows keep saving documents concurrently.
export function taskDatabase(): Promise<IDBDatabase> {
  if (!connection) connection = new Promise<IDBDatabase>((resolve, reject) => {
    const open = indexedDB.open('aih.markdown-tasks', 3);
    open.onupgradeneeded = () => {
      const db = open.result;
      if (!db.objectStoreNames.contains('tasks')) {
        const store = db.createObjectStore('tasks', { keyPath: 'id' });
        store.createIndex('workspace', 'workspace');
        store.createIndex('document', 'documentKeys', { multiEntry: true });
      }
      if (!db.objectStoreNames.contains('documentRevisions')) db.createObjectStore('documentRevisions');
      if (!db.objectStoreNames.contains('groups')) {
        const groups = db.createObjectStore('groups', { keyPath: 'id' });
        groups.createIndex('workspace', 'workspace');
      }
    };
    open.onsuccess = () => {
      const db = open.result;
      db.onversionchange = () => { db.close(); connection = undefined; };
      db.onclose = () => { connection = undefined; };
      resolve(db);
    };
    open.onerror = () => { connection = undefined; reject(open.error); };
  });
  return connection;
}

const listeners = new Set<() => void>();
const eventName = 'aih.markdown-tasks.changed';
let channel: BroadcastChannel | undefined;
function notify() {
  listeners.forEach(listener => queueMicrotask(() => { if (listeners.has(listener)) listener(); }));
}
function sharedChannel() {
  if (!channel && typeof BroadcastChannel !== 'undefined') {
    try { channel = new BroadcastChannel(eventName); }
    catch { return undefined; }
    channel.onmessage = notify;
  }
  return channel;
}
function onStorage(event: StorageEvent) { if (event.key === eventName) notify(); }
export function subscribeTasks(listener: () => void) {
  if (!listeners.size) {
    sharedChannel();
    window.addEventListener('storage', onStorage);
    window.addEventListener('focus', notify);
  }
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
    if (!listeners.size) {
      window.removeEventListener('storage', onStorage);
      window.removeEventListener('focus', notify);
    }
  };
}
const localCommitHooks = new Set<() => void>();
export function registerLocalTaskCommitHook(hook: () => void) {
  localCommitHooks.add(hook);
  return () => { localCommitHooks.delete(hook); };
}
export function notifyTaskCommit(origin: 'local' | 'server' = 'local') {
  const shared = sharedChannel();
  try {
    if (shared) shared.postMessage(null);
    else localStorage.setItem(eventName, crypto.randomUUID());
  } catch {
    // A closing WebView may have disabled its messaging or storage.
    // All readers also refresh on focus. The IndexedDB commit has succeeded.
  }
  notify();
  if (origin === 'local') {
    localCommitHooks.forEach(hook => { try { hook(); } catch { /* ignore */ } });
  }
}

// The read and the write run under the same IndexedDB transaction across windows.
// A no-op produces no broadcast, preventing the requirement watcher from echoing it.
export async function editTask(
  id: string,
  edit: (current: MarkdownTask) => MarkdownTask,
  affectsView: (before: MarkdownTask, after: MarkdownTask) => boolean = () => true,
): Promise<MarkdownTask> {
  const db = await taskDatabase();
  return new Promise<MarkdownTask>((resolve, reject) => {
    const tx = db.transaction('tasks', 'readwrite');
    const tasks = tx.objectStore('tasks');
    const request = tasks.get(id);
    let value: MarkdownTask;
    let changed = false;
    let failure: unknown;
    request.onsuccess = () => {
      try {
        const current: MarkdownTask | undefined = request.result;
        if (!current) throw new Error('这项待办已不存在');
        value = edit(current);
        if (value !== current) {
          changed = affectsView(current, value);
          if (changed) value.updatedAt = Date.now();
          tasks.put(value);
        }
      } catch (error) {
        failure = error;
        tx.abort();
      }
    };
    tx.onabort = () => reject(failure ?? tx.error ?? new Error('待办未能保存'));
    tx.oncomplete = () => { if (changed) notifyTaskCommit(); resolve(value); };
  });
}
