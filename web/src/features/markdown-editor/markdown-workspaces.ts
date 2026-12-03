import { committed, database, result } from './markdown-library-db';

export interface MarkdownWorkspace { id: string; name: string }
export const defaultWorkspace = 'personal';
const initial: MarkdownWorkspace[] = [{ id: defaultWorkspace, name: '个人工作区' }];
const activeKey = 'aih.markdown-workspace.active';
const changed = 'aih.markdown-workspace.changed';
export function activeWorkspace() {
  return sessionStorage.getItem(activeKey) || localStorage.getItem(activeKey) || defaultWorkspace;
}
export function rememberWorkspace(id: string) {
  sessionStorage.setItem(activeKey, id);
  localStorage.setItem(activeKey, id);
}
export function recentDocumentKey(id: string) {
  return id === defaultWorkspace ? 'aih.markdown-library.recent.v1' : 'aih.markdown-library.recent.' + id;
}
export async function listWorkspaces(): Promise<MarkdownWorkspace[]> {
  const db = await database();
  return await result(db.transaction('settings').objectStore('settings').get('workspaces')) || initial;
}
export async function saveWorkspace(name: string, existing?: string) {
  name = name.trim();
  if (!name) throw new Error('请输入工作区名称');
  const db = await database();
  const tx = db.transaction('settings', 'readwrite');
  const settings = tx.objectStore('settings');
  const done = committed(tx);
  const rows: MarkdownWorkspace[] = await result(settings.get('workspaces')) || initial;
  if (rows.some(w => w.id !== existing && w.name.toLocaleLowerCase() === name.toLocaleLowerCase())) {
    await done;
    throw new Error('已有同名工作区');
  }
  const workspace = { id: existing || crypto.randomUUID(), name };
  settings.put(existing ? rows.map(w => w.id === existing ? workspace : w) : [...rows, workspace], 'workspaces');
  await done;
  localStorage.setItem(changed, crypto.randomUUID());
  window.dispatchEvent(new Event(changed));
  return workspace;
}
export function subscribeWorkspaces(update: () => void) {
  const storage = (e: StorageEvent) => { if (e.key === changed) update(); };
  window.addEventListener('storage', storage);
  window.addEventListener(changed, update);
  return () => { window.removeEventListener('storage', storage); window.removeEventListener(changed, update); };
}
