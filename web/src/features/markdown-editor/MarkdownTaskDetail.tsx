import { useEffect, useRef, useState } from 'react';
import { CheckOutlined, CopyOutlined, CloseOutlined, EditOutlined, RightOutlined } from '@ant-design/icons';
import { subscribeLibrary, type LibraryItem } from './markdown-library';
import { renameTask, taskDocuments, type MarkdownTask } from './markdown-tasks';
import { shareTaskUrl } from './markdown-task-navigation';
import { message } from 'antd';
import MarkdownTaskDocuments from './MarkdownTaskDocuments';
import MarkdownTaskRequirement from './MarkdownTaskRequirement';
import styles from './MarkdownTaskList.module.css';
import { MarkdownTaskGroupPicker } from './MarkdownTaskGrouping';
import type { MarkdownTaskGroup } from './markdown-task-groups';

export interface TaskRequirementIntent { taskId: string; nonce: number; documentKey?: string }

export default function MarkdownTaskDetail({ task, openDocument, close, intent, onCreated, groups }: {
  task: MarkdownTask; openDocument: (key: string) => void; close: () => void;
  intent?: TaskRequirementIntent; onCreated: () => void; groups: MarkdownTaskGroup[];
}) {
  const [docs, setDocs] = useState<LibraryItem[]>([]);
  const [error, setError] = useState('');
  const [editing, setEditing] = useState(false);
  const [title, setTitle] = useState('');
  const [baseTitle, setBaseTitle] = useState('');
  const [saving, setSaving] = useState(false);
  const [creating, setCreating] = useState(false);
  const handledIntent = useRef<number>();
  const closeButton = useRef<HTMLButtonElement>(null);
  const editButton = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    closeButton.current?.focus({ preventScroll: true });
  }, []);
  useEffect(() => {
    if (intent?.taskId !== task.id || intent.nonce === handledIntent.current) return;
    handledIntent.current = intent.nonce;
    if (!task.requirement) setCreating(true);
  }, [intent, task.id, task.requirement]);
  useEffect(() => {
    let version = 0;
    const load = () => {
      const ticket = ++version;
      void taskDocuments(task).then(rows => { if (version === ticket) setDocs(rows); })
        .catch(e => { if (version === ticket) setError(String(e)); });
    };
    load(); const stop = subscribeLibrary(load);
    return () => { version++; stop(); };
  }, [task]);
  const sourceKey = intent?.taskId === task.id ? intent.documentKey : undefined;
  const finishEdit = () => { setEditing(false); requestAnimationFrame(() => editButton.current?.focus()); };
  async function persistTitle() {
    if (!title.trim() || saving) return;
    setSaving(true); setError('');
    try { await renameTask(task.id, title.trim(), baseTitle); finishEdit(); }
    catch (e) { setError(e instanceof Error ? e.message : String(e)); }
    finally { setSaving(false); }
  }
  return <aside className={styles.detail} aria-label="待办详情" onKeyDown={e => {
    if (e.key !== 'Escape' || e.nativeEvent.isComposing) return;
    if ((e.target as Element).closest('dialog')) return;
    if (editing) finishEdit(); else close();
    e.stopPropagation();
  }}>
    <div className={styles.detailTop}><span>待办详情</span><button type="button" className={styles.copyLink} title="复制待办链接" aria-label="复制待办链接"
      onClick={() => {
        const url = shareTaskUrl(task.id, task.workspace);
        if (!navigator.clipboard) { setError('待办链接：' + url); return; }
        void navigator.clipboard.writeText(url).then(() => message.success('已复制待办链接')).catch(() => setError('无法访问剪贴板。待办链接：' + url));
      }}><CopyOutlined aria-hidden="true" /></button><button type="button" ref={closeButton} className={styles.icon} title="返回清单" aria-label="返回待办清单" onClick={close}><CloseOutlined aria-hidden="true" /></button></div>
    {editing ? <form className={styles.rename} onSubmit={e => { e.preventDefault(); void persistTitle(); }}>
      <label>待办名称<input value={title} autoFocus disabled={saving} onChange={e => setTitle(e.target.value)} /></label>
      <button className={styles.primary} disabled={saving || !title.trim()}><CheckOutlined aria-hidden="true" />保存名称</button>
      <button type="button" className={styles.textButton} disabled={saving} onClick={finishEdit}>取消</button>
    </form> : <div className={styles.detailTitle}><h2>{task.title}</h2>
      <button type="button" ref={editButton} className={styles.icon} aria-label="编辑待办名称" title="编辑待办名称"
        onClick={() => { setBaseTitle(task.title); setTitle(task.title); setError(''); setEditing(true); }}><EditOutlined aria-hidden="true" /></button></div>}
    <div className={styles.detailState} data-done={task.done || undefined}>{task.done ? <CheckOutlined aria-hidden="true" /> : <RightOutlined aria-hidden="true" />}{task.done ? '已完成' : '待处理'}</div>
    <MarkdownTaskGroupPicker task={task} groups={groups} />
    <MarkdownTaskDocuments task={task} docs={docs} open={openDocument} report={setError} />
    <MarkdownTaskRequirement task={task} docs={docs} documentKey={sourceKey} creating={creating} setCreating={setCreating} created={onCreated} />
    {error && <p className={styles.error} role="alert">{error}</p>}
  </aside>;
}
