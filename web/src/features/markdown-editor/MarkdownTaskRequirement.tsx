import { useRef, useState } from 'react';
import { BranchesOutlined, CheckCircleOutlined, ExportOutlined, LoadingOutlined } from '@ant-design/icons';
import type { LibraryItem } from './markdown-library';
import { createTaskRequirement, openTaskRequirement, requirementScope } from './markdown-requirements';
import { prepareTaskRequirement, setTaskRequirement, taskDocuments, type MarkdownTask } from './markdown-tasks';
import MarkdownToolDialog from './MarkdownToolDialog';
import { taskRequirementStatus } from './task-requirement-status';
import styles from './MarkdownTaskList.module.css';

function RequirementForm({ task, document, documentKey, close, trigger, created }: {
  task: MarkdownTask; document?: LibraryItem; documentKey?: string; close: () => void; trigger: HTMLButtonElement | null; created: () => void;
}) {
  const [title, setTitle] = useState(task.title);
  const [description, setDescription] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const submitting = useRef(false);
  async function submit(dismiss: () => boolean) {
    if (submitting.current || !title.trim()) return;
    submitting.current = true; setBusy(true); setError('');
    try {
      const server = await requirementScope();
      const prepared = await prepareTaskRequirement(task.id, server);
      if (!prepared.requirement) {
        const documents = await taskDocuments(prepared);
        const source = documents.find(row => row.key === documentKey) || documents[0];
        const linked = await createTaskRequirement({
          taskId: task.id, title: title.trim(), description: description.trim(), workspace: task.workspace,
          documentKey: source?.key, documentName: source?.name,
        }, server);
        await setTaskRequirement(task.id, linked);
      }
      created(); dismiss();
    } catch (e) { setError(e instanceof Error ? e.message : String(e)); }
    finally { submitting.current = false; setBusy(false); }
  }
  return <MarkdownToolDialog title="从待办创建需求" icon={<BranchesOutlined aria-hidden="true" />} trigger={trigger} onDismiss={close}>
    {dismiss => <form className={styles.form} onSubmit={e => { e.preventDefault(); void submit(dismiss); }}>
      <label>需求标题<input data-md-initial="" value={title} onChange={e => setTitle(e.target.value)} required disabled={busy} /></label>
      <label>需求说明 <small>选填</small><textarea value={description} disabled={busy} rows={3} onChange={e => setDescription(e.target.value)} placeholder="写下目标或验收条件" /></label>
      {document && <span className={styles.muted}>来源文档 · {document.name}</span>}
      <p className={styles.hint}>保存到 AIH 需求管理的「想法」。需求通过验收时，此待办将自动完成。</p>
      {error && <small role="alert">{error}</small>}
      <footer><button type="button" className={styles.secondary} disabled={busy} onClick={dismiss}>取消</button>
        <button type="submit" className={styles.primary} disabled={busy || !title.trim()}>{busy ? <LoadingOutlined aria-hidden="true" /> : <BranchesOutlined aria-hidden="true" />}创建需求</button></footer>
    </form>}
  </MarkdownToolDialog>;
}

export default function MarkdownTaskRequirement({ task, docs, documentKey, creating, setCreating, created }: {
  task: MarkdownTask; docs: LibraryItem[]; documentKey?: string; creating: boolean; setCreating: (open: boolean) => void; created: () => void;
}) {
  const trigger = useRef<HTMLButtonElement>(null);
  const [error, setError] = useState('');
  const link = task.requirement;
  return <section className={styles.requirement} aria-label="关联需求">
    <header><h3><BranchesOutlined aria-hidden="true" />AIH 需求</h3></header>
    {link ? <>
      <button type="button" className={styles.boardLink} title="在需求管理中打开" aria-label={'在需求管理中打开 ' + link.title}
        onClick={() => { setError(''); void openTaskRequirement(link).catch(e => setError(e instanceof Error ? e.message : String(e))); }}>
        <strong>{link.title}</strong><ExportOutlined aria-hidden="true" /></button>
      <span className={styles.remoteStatus} data-done={link.done || undefined}>{link.done && <CheckCircleOutlined aria-hidden="true" />}{taskRequirementStatus(link)}</span>
    </> : <button type="button" ref={trigger} className={styles.secondary} onClick={() => setCreating(true)}>
      <BranchesOutlined aria-hidden="true" />{task.requirementServer ? '重试关联需求' : '创建 AIH 需求'}</button>}
    {error && <small role="alert">{error}</small>}
    {creating && !link && <RequirementForm task={task} documentKey={documentKey} document={docs.find(d => d.key === documentKey) || docs[0]} trigger={trigger.current}
      close={() => setCreating(false)} created={created} />}
  </section>;
}
