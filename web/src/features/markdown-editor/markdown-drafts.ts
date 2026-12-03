export type EditorMode = 'preview' | 'split' | 'editor';
export interface Draft {
  content: string;
  fileName: string;
  savedAt: string;
  documentPath?: string;
  libraryKey?: string;
  mode?: EditorMode;
  dirty?: boolean;
}

export const emptyDraft: Draft = { content: '', fileName: 'untitled.md', savedAt: '' };
const legacyKey = 'aih.markdown-editor.draft.v1';

export function draftKey() {
  const id = new URLSearchParams(location.search).get('markdownWindow');
  return id && /^[a-zA-Z0-9-]{1,80}$/.test(id) ? id : 'main';
}
function database(): Promise<IDBDatabase> {
  return new Promise((resolve, reject) => {
    const request = indexedDB.open('aih.markdown-editor', 1);
    request.onupgradeneeded = () => request.result.createObjectStore('drafts');
    request.onsuccess = () => resolve(request.result);
    request.onerror = () => reject(request.error);
  });
}
export async function readDraft(): Promise<Draft> {
  const key = draftKey();
  const db = await database();
  try {
    const result = await new Promise<Draft | undefined>((resolve, reject) => {
      const request = db.transaction('drafts').objectStore('drafts').get(key);
      request.onsuccess = () => resolve(request.result);
      request.onerror = () => reject(request.error);
    });
    if (result) return result;
    if (key === 'main') {
      let legacy: Draft | undefined;
      try { legacy = JSON.parse(localStorage.getItem(legacyKey) || 'null'); } catch { /* Invalid legacy drafts can be skipped. */ }
      if (typeof legacy?.content === 'string') return { ...emptyDraft, ...legacy };
    }
    return emptyDraft;
  } finally { db.close(); }
}
export async function writeDraft(draft: Draft, key = draftKey()): Promise<void> {
  const db = await database();
  try {
    await new Promise<void>((resolve, reject) => {
      const tx = db.transaction('drafts', 'readwrite');
      tx.oncomplete = () => resolve();
      tx.onabort = tx.onerror = () => reject(tx.error || new Error('草稿保存失败'));
      tx.objectStore('drafts').put(draft, key);
    });
  } finally { db.close(); }
}
export async function openDraftWindow(draft: Draft, ready?: Promise<void>) {
  const url = new URL(window.location.href);
  const id = crypto.randomUUID();
  url.searchParams.set('markdownWindow', id);
  url.searchParams.set('panel', 'markdown-editor');
  for (const key of ['markdownPath', 'markdownTask', 'markdownWorkspace', 'markdownView']) url.searchParams.delete(key);
  const child = window.open('about:blank', '_blank', 'popup,width=1160,height=820');
  if (!child) throw new Error('请允许此页面打开新窗口');
  child.opener = null;
  try {
    await ready;
    await writeDraft(draft.libraryKey ? { ...emptyDraft, libraryKey: draft.libraryKey } : draft, id);
    child.location.replace(url.href);
  } catch (error) {
    child.close();
    throw error;
  }
}

// Read legacy entries one at a time; an older window can contain a large file.
export async function* legacyDrafts(): AsyncGenerator<{ key: string; draft: Draft }> {
  const db = await database();
  let last: IDBValidKey | undefined;
  let main = false;
  try {
    while (true) {
      const row = await new Promise<IDBCursorWithValue | null>((resolve, reject) => {
        const cursor = db.transaction('drafts').objectStore('drafts').openCursor(last === undefined ? undefined : IDBKeyRange.lowerBound(last, true));
        cursor.onsuccess = () => resolve(cursor.result);
        cursor.onerror = () => reject(cursor.error);
      });
      if (!row) break;
      last = row.key;
      const draft = row.value as Draft;
      if (row.key === 'main') main = true;
      if (typeof row.key === 'string' && !draft.libraryKey && typeof draft.content === 'string') yield { key: row.key, draft };
    }
    if (!main) {
      const stored = localStorage.getItem(legacyKey);
      if (stored) {
        let entry: Draft | undefined;
        try { entry = JSON.parse(stored); } catch { /* Skip an invalid legacy record. */ }
        if (entry && typeof entry.content === 'string') yield { key: 'main', draft: { ...emptyDraft, ...entry } };
      }
    }
  } finally { db.close(); }
}
