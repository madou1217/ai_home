import { committed, database, result } from './markdown-library-db';
import { defaultWorkspace } from './markdown-workspaces';
import { inlineTaskIds } from './markdown-inline-task-index';
import { syncDocumentTaskLinks } from './markdown-tasks';
import { emptyDraft, legacyDrafts, type Draft } from './markdown-drafts';

export interface LibraryItem {
  key: string;
  name: string;
  path: string;
  external?: boolean;
  createdAt?: number;
  updatedAt: number;
  revision: number;
  aliasOf?: string;
  inlineTaskIds?: string[];
  workspace?: string;
}

export interface HistoryEntry {
  path: string;
  name: string;
  openedAt: number;
}
export interface LibraryDraft extends Draft {
  baseText?: string;
  baseName?: string;
}
export interface LibraryDocument extends LibraryItem { draft: LibraryDraft; openedVia?: string }

const subscribers = new Set<() => void>();
let events: BroadcastChannel | undefined;

function channel() {
  if (!events && typeof BroadcastChannel !== 'undefined') {
    events = new BroadcastChannel('aih.markdown-library.updated');
    events.onmessage = () => subscribers.forEach((notify) => notify());
  }
  return events;
}
export function subscribeLibrary(notify: () => void) {
  channel();
  subscribers.add(notify);
  return () => { subscribers.delete(notify); };
}
export async function createLibraryDraft(): Promise<LibraryDraft> {
  const db = await database();
  const tx = db.transaction('settings', 'readwrite');
  const settings = tx.objectStore('settings');
  const done = committed(tx);
  const counter = Number(await result(settings.get('sequence')) || 0) + 1;
  settings.put(counter, 'sequence');
  await done;
  return { ...emptyDraft, fileName: '未命名 ' + counter + '.md' };
}
async function indexTaskLinks(row: LibraryItem, ids: string[]) {
  try { await syncDocumentTaskLinks(row.key, ids, row.revision); }
  catch { window.dispatchEvent(new Event('aih-markdown-task-index-error')); }
}
export async function readLibrary(key: string): Promise<LibraryDocument | undefined> {
  const db = await database();
  const tx = db.transaction(['items', 'bodies']);
  const [meta, draft] = await Promise.all([result<LibraryItem>(tx.objectStore('items').get(key)), result<LibraryDraft>(tx.objectStore('bodies').get(key))]);
  if (meta?.aliasOf) {
    const original = await readLibrary(meta.aliasOf);
    return original ? { ...original, openedVia: meta.path } : undefined;
  }
  if (!meta || !draft) return undefined;
  // A document is durable before its derived index. Replay interrupted indexing when it opens.
  const ids = meta.inlineTaskIds ?? inlineTaskIds(draft.content);
  if (meta.inlineTaskIds || ids.length) await indexTaskLinks(meta, ids);
  return { ...meta, draft };
}
export async function findLibraryPath(path: string): Promise<LibraryItem | undefined> {
  const db = await database();
  return result(db.transaction('items').objectStore('items').index('path').get(path));
}
export async function storeLibraryAlias(path: string, source: string) {
  const db = await database();
  const tx = db.transaction('items', 'readwrite');
  const done = committed(tx);
  const items = tx.objectStore('items');
  const original = await result<LibraryItem | undefined>(items.get(source));
  items.put({ workspace: original?.workspace || defaultWorkspace, key: 'alias-' + path, aliasOf: source, name: path.split(/[\\/]/).pop() || path, path, createdAt: original?.createdAt || Date.now(), updatedAt: Date.now(), revision: 1 } satisfies LibraryItem);
  await done;
  channel()?.postMessage(source);
  subscribers.forEach((notify) => notify());
}
export async function listLibrary(limit: number, query = '', workspace = defaultWorkspace) {
  const db = await database();
  const tx = db.transaction('items');
  const needle = query.trim().toLocaleLowerCase();
  const rows: LibraryItem[] = [];
  return new Promise<{ rows: LibraryItem[]; more: boolean }>((resolve, reject) => {
    const request = tx.objectStore('items').index('updated').openCursor(null, 'prev');
    request.onerror = () => reject(request.error);
    request.onsuccess = () => {
      const cursor = request.result;
      if (!cursor) { resolve({ rows, more: false }); return; }
      const row: LibraryItem = cursor.value;
      if (!row.external && (row.workspace || defaultWorkspace) === workspace && (!needle || (row.name + '\n' + row.path).toLocaleLowerCase().includes(needle))) {
        if (rows.length === limit) { resolve({ rows, more: true }); return; }
        rows.push(row);
      }
      cursor.continue();
    };
  });
}
export async function moveLibraryDocument(key: string, workspace: string) {
  const db = await database();
  const tx = db.transaction('items', 'readwrite');
  const done = committed(tx);
  const items = tx.objectStore('items');
  const request = items.openCursor();
  request.onsuccess = () => {
    const cursor = request.result;
    if (!cursor) return;
    const item: LibraryItem = cursor.value;
    if (item.key === key || item.aliasOf === key) cursor.update({ ...item, workspace });
    cursor.continue();
  };
  await done;
  channel()?.postMessage(key);
  subscribers.forEach((notify) => notify());
}
export async function storeLibrary(key: string, revision: number, draft: LibraryDraft, workspace = defaultWorkspace, external = false): Promise<LibraryDocument> {
  const db = await database();
  const tx = db.transaction(['items', 'bodies'], 'readwrite');
  const done = committed(tx);
  const items = tx.objectStore('items');
  const bodies = tx.objectStore('bodies');
  const previous = await result<LibraryItem | undefined>(items.get(key));
  // A second window can have an older buffer for this draft. Preserve both
  // versions and detach the conflicting edit from the original disk grant.
  if (previous && previous.revision !== revision) {
    const current = await result<LibraryDraft>(bodies.get(key));
    if (current.content === draft.content && current.fileName === draft.fileName && current.documentPath === draft.documentPath) {
      await done;
      return { ...previous, draft: current };
    }
    key = crypto.randomUUID();
    draft = { ...draft, fileName: draft.fileName.replace(/\.md$/i, '') + '（冲突副本）.md', documentPath: '', savedAt: '', dirty: true, baseText: '', baseName: '' };
    revision = 0;
  }
  const row: LibraryItem = { key, workspace: previous?.workspace || workspace, revision: revision + 1, name: draft.fileName, path: draft.documentPath || '', createdAt: previous?.createdAt || Date.now(), updatedAt: Date.now(), ...(external || previous?.external ? { external: true } : {}) };
  const ids = inlineTaskIds(draft.content);
  if (ids.length || previous?.inlineTaskIds) row.inlineTaskIds = ids;
  items.put(row);
  bodies.put(draft, key);
  await done;
  channel()?.postMessage(key);
  subscribers.forEach((notify) => notify());
  if (row.inlineTaskIds) await indexTaskLinks(row, row.inlineTaskIds);
  return { ...row, draft };
}

export class LibrarySession {
  key: string;
  private revision: number;
  private last?: LibraryDraft;
  private pending?: LibraryDraft;
  private running?: Promise<void>;
  private flushDelay?: () => void;
  private forkName?: string;
  constructor(row?: LibraryDocument, private readonly fork?: (row: LibraryDocument) => void, readonly workspace = row?.workspace || defaultWorkspace, readonly external = row?.external ?? false) {
    this.key = row?.key ?? crypto.randomUUID();
    this.revision = row?.revision ?? 0;
    this.last = row?.draft;
  }
  write(next: LibraryDraft, deferred = false) {
    if (!deferred) this.flushDelay?.();
    if (this.forkName === next.fileName) this.forkName = undefined;
    if (this.forkName) next = { ...next, fileName: this.forkName, documentPath: '', baseText: '', savedAt: '', dirty: true };
    const prev = this.pending ?? this.last;
    if (prev?.content === next.content && prev.fileName === next.fileName && prev.documentPath === next.documentPath &&
        prev.mode === next.mode && prev.dirty === next.dirty && prev.savedAt === next.savedAt && prev.baseText === next.baseText) {
      // An aborted write can leave a newer edit queued. An explicit retry must restart it.
      if (this.running || !this.pending) return this.running;
    }
    this.pending = next;
    if (!this.running) {
      // Bound the write delay from the first input. A file operation or switch
      // can flush immediately, even while a continuous typing burst is active.
      const ready = deferred ? new Promise<void>(resolve => {
        const flush = () => { window.clearTimeout(timer); this.flushDelay = undefined; resolve(); };
        const timer = window.setTimeout(flush, 120);
        this.flushDelay = flush;
      }) : Promise.resolve();
      this.running = ready.then(() => this.drain()).finally(() => { this.running = undefined; });
    }
    return this.running;
  }
  private async drain() {
    while (this.pending) {
      const draft = this.pending;
      this.pending = undefined;
      this.last = draft;
      let row: LibraryDocument;
      try { row = await storeLibrary(this.key, this.revision, draft, this.workspace, this.external); }
      catch (error) { this.last = undefined; throw error; }
      if (row.key !== this.key) {
        this.forkName = row.name;
        this.key = row.key;
        // Update any later keystrokes already waiting for this transaction.
        const pending: LibraryDraft | undefined = this.queued();
        if (pending) this.pending = { ...pending, fileName: row.name, documentPath: '', baseText: '', savedAt: '', dirty: true };
        this.fork?.(row);
      }
      this.revision = row.revision;
      this.last = row.draft;
    }
  }
  private queued(): LibraryDraft | undefined { return this.pending; }
}

export async function deleteLibrary(key: string) {
  const db = await database();
  const tx = db.transaction(['items', 'bodies', 'history'], 'readwrite');
  const done = committed(tx);
  const items = tx.objectStore('items');
  const meta = await result<LibraryItem | undefined>(items.get(key));
  items.delete(key);
  tx.objectStore('bodies').delete(key);
  if (meta?.path) tx.objectStore('history').delete(meta.path);
  const aliases = items.openCursor();
  aliases.onsuccess = () => {
    const cursor = aliases.result;
    if (!cursor) return;
    const item: LibraryItem = cursor.value;
    if (item.aliasOf === key) cursor.delete();
    cursor.continue();
  };
  await done;
  channel()?.postMessage(key);
  subscribers.forEach((notify) => notify());
}

// 打开历史独立于文档库：任何带磁盘路径的文档（包括 aih md /Downloads/xxx.md）都会记录。
export async function recordHistory(path: string, name: string) {
  if (!path) return;
  const db = await database();
  const tx = db.transaction('history', 'readwrite');
  const done = committed(tx);
  tx.objectStore('history').put({ path, name, openedAt: Date.now() } satisfies HistoryEntry);
  await done;
  channel()?.postMessage('history');
  subscribers.forEach((notify) => notify());
}

export async function forgetHistory(path: string) {
  if (!path) return;
  const db = await database();
  const tx = db.transaction('history', 'readwrite');
  const done = committed(tx);
  tx.objectStore('history').delete(path);
  await done;
  channel()?.postMessage('history');
  subscribers.forEach((notify) => notify());
}

export async function listHistory(limit = 40, query = ''): Promise<HistoryEntry[]> {
  const db = await database();
  const tx = db.transaction('history');
  const needle = query.trim().toLocaleLowerCase();
  return new Promise<HistoryEntry[]>((resolve, reject) => {
    const rows: HistoryEntry[] = [];
    const request = tx.objectStore('history').index('opened').openCursor(null, 'prev');
    request.onerror = () => reject(request.error);
    request.onsuccess = () => {
      const cursor = request.result;
      if (!cursor) { resolve(rows); return; }
      const row: HistoryEntry = cursor.value;
      if (!needle || (row.name + '\n' + row.path).toLocaleLowerCase().includes(needle)) {
        if (rows.length === limit) { resolve(rows); return; }
        rows.push({ ...row, name: row.name || row.path.split(/[\\/]/).pop() || row.path });
      }
      cursor.continue();
    };
  });
}

let migration: Promise<void> | undefined;
export function migrateLibrary() {
  if (!migration) migration = migrate().catch((error) => { migration = undefined; throw error; });
  return migration;
}
async function migrate() {
  const db = await database();
  if (await result(db.transaction('settings').objectStore('settings').get('imported-v1'))) return;
  for await (const { key, draft } of legacyDrafts()) {
    const target = 'legacy-' + key;
    if (!await readLibrary(target)) await storeLibrary(target, 0, draft);
  }
  const tx = db.transaction('settings', 'readwrite');
  const done = committed(tx);
  tx.objectStore('settings').put(true, 'imported-v1');
  await done;
}
