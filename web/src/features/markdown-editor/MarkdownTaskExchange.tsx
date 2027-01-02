import { useMemo, useRef, useState } from 'react';
import { CopyOutlined, DownloadOutlined, ImportOutlined } from '@ant-design/icons';
import MarkdownToolDialog from './MarkdownToolDialog';
import { createTasks, type MarkdownTask } from './markdown-tasks';
import { formatTaskChecklist, parseTaskChecklist } from './markdown-task-exchange';
import styles from './MarkdownTaskList.module.css';

interface Props {
  workspace: string; groupId?: string; tasks: MarkdownTask[]; initial: string; mode: 'import' | 'copy';
  trigger: HTMLButtonElement | null; close: () => void; imported: (count: number) => void;
}
export default function MarkdownTaskExchange({ workspace, groupId, tasks, initial, mode, trigger, close, imported }: Props) {
  const copying = mode === 'copy';
  const [text, setText] = useState(() => copying ? formatTaskChecklist(tasks) : initial);
  const entries = useMemo(() => copying ? [] : parseTaskChecklist(text), [copying, text]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const area = useRef<HTMLTextAreaElement>(null);
  async function submit(dismiss: () => boolean) {
    setBusy(true);
    setError('');
    try {
      if (copying) {
        try { await navigator.clipboard.writeText(text); }
        catch {
          area.current?.focus(); area.current?.select();
          if (!document.execCommand('copy')) {
            setError('清单已选中，可使用系统复制快捷键。');
            return;
          }
        }
      } else {
        await createTasks(workspace, entries, groupId);
        imported(entries.length);
      }
      dismiss();
    } catch (e) { setError(e instanceof Error ? e.message : String(e)); }
    finally { setBusy(false); }
  }
  return <MarkdownToolDialog title={copying ? '复制 Markdown 清单' : '导入 Markdown 清单'} icon={copying ? <CopyOutlined aria-hidden="true" /> : <ImportOutlined aria-hidden="true" />} trigger={trigger} onDismiss={close}>
    {dismiss => <form className={styles.form} onSubmit={event => { event.preventDefault(); if (!busy) void submit(dismiss); }}>
      <label>{copying ? '当前清单' : 'Markdown 检查清单'}
        <textarea ref={area} data-md-initial="" readOnly={copying} value={text} onChange={event => setText(event.target.value)}
          placeholder={'- [ ] 待处理的事项\n- [x] 已完成的事项'} rows={8} spellCheck={false} className={styles.markdownInput} /></label>
      {error && <small role="alert">{error}</small>}
      <footer><span>{copying ? tasks.length + ' 项任务' : entries.length ? '将导入 ' + entries.length + ' 项，含 ' + entries.filter(e => e.done).length + ' 项已完成' : '粘贴含任务框的 Markdown 文本'}</span>
        <button type="submit" className={styles.primary} disabled={busy || (copying ? !text : !entries.length)}>{copying ? <CopyOutlined aria-hidden="true" /> : <DownloadOutlined aria-hidden="true" />}{copying ? '复制清单' : '导入任务'}</button></footer>
    </form>}
  </MarkdownToolDialog>;
}
