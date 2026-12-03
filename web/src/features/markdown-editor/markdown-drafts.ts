export type EditorMode = 'preview' | 'split' | 'editor';
export interface Draft {
  content: string;
  fileName: string;
  savedAt: string;
  documentPath?: string;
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
      const legacy = JSON.parse(localStorage.getItem(legacyKey) || 'null');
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
export async function openDraftWindow(draft: Draft) {
  const url = new URL(window.location.href);
  const id = crypto.randomUUID();
  url.searchParams.set('markdownWindow', id);
  url.searchParams.set('panel', 'markdown-editor');
  url.searchParams.delete('markdownPath');
  const child = window.open('about:blank', '_blank', 'popup,width=1160,height=820');
  if (!child) throw new Error('请允许此页面打开新窗口');
  child.opener = null;
  try {
    await writeDraft(draft, id);
    child.location.replace(url.href);
  } catch (error) {
    child.close();
    throw error;
  }
}
