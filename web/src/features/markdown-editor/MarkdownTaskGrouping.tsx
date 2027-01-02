import { useState } from 'react';
import { AppstoreOutlined } from '@ant-design/icons';
import type { MarkdownTask } from './markdown-task-types';
import { moveTasksToGroup, type MarkdownTaskGroup } from './markdown-task-groups';
import MarkdownToolDialog from './MarkdownToolDialog';
import styles from './MarkdownTaskGroups.module.css';
import taskStyles from './MarkdownTaskList.module.css';

export function MarkdownTaskGroupPicker({ task, groups }: { task: MarkdownTask; groups: MarkdownTaskGroup[] }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  async function move(groupId: string) {
    setBusy(true); setError('');
    try { await moveTasksToGroup(task.workspace, [task.id], groupId); }
    catch (e) { setError(e instanceof Error ? e.message : String(e)); }
    finally { setBusy(false); }
  }
  return <>
    <label className={styles.groupSelect}>所属分组<select aria-label="待办所属分组" disabled={busy}
      value={groups.some(group => group.id === task.groupId) ? task.groupId : ''} onChange={e => void move(e.target.value)}>
      <option value="">未分组</option>{groups.map(group => <option key={group.id} value={group.id}>{group.name}</option>)}
    </select></label>
    {error && <p className={taskStyles.error} role="alert">{error}</p>}
  </>;
}

export default function MarkdownTaskGrouping({ workspace, groups, tasks, trigger, close, moved }: {
  workspace: string; groups: MarkdownTaskGroup[]; tasks: MarkdownTask[]; trigger: HTMLButtonElement;
  close: () => void; moved: (count: number) => void;
}) {
  const [ids, setIds] = useState<string[]>([]);
  const [destination, setDestination] = useState('');
  const [query, setQuery] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const visible = tasks.filter(task => task.title.toLocaleLowerCase().includes(query.trim().toLocaleLowerCase()));
  async function save(dismiss: () => boolean) {
    if (!ids.length || busy) return;
    setBusy(true); setError('');
    try { await moveTasksToGroup(workspace, ids, destination); moved(ids.length); dismiss(); }
    catch (e) { setError(e instanceof Error ? e.message : String(e)); }
    finally { setBusy(false); }
  }
  return <MarkdownToolDialog title="整理待办分组" icon={<AppstoreOutlined aria-hidden="true" />} trigger={trigger} onDismiss={close}>
    {dismiss => <form className={taskStyles.form} onSubmit={e => { e.preventDefault(); void save(dismiss); }}>
      <label>目标分组<select className={styles.destination} aria-label="目标分组" value={destination} disabled={busy} onChange={e => setDestination(e.target.value)}>
        <option value="">未分组</option>{groups.map(group => <option key={group.id} value={group.id}>{group.name}</option>)}
      </select></label>
      <label className={taskStyles.search}><input type="search" data-md-initial="" aria-label="搜索要分组的待办" placeholder="搜索要整理的待办" value={query} disabled={busy} onChange={e => setQuery(e.target.value)} /></label>
      <button type="button" className={taskStyles.textButton} disabled={busy || !visible.length} onClick={() => {
        const all = visible.every(task => ids.includes(task.id));
        setIds(current => all ? current.filter(id => !visible.some(task => task.id === id)) : [...new Set([...current, ...visible.map(task => task.id)])]);
      }}>{visible.length && visible.every(task => ids.includes(task.id)) ? '取消选择当前结果' : '选择当前结果'} · {visible.length}</button>
      <ul className={styles.choices}>{visible.map(task => <li key={task.id}><label><input type="checkbox" disabled={busy} checked={ids.includes(task.id)}
        onChange={e => setIds(current => e.target.checked ? [...current, task.id] : current.filter(id => id !== task.id))} />
        <span>{task.title} <small className={taskStyles.muted}>· {task.done ? '已完成' : '待处理'}</small></span></label></li>)}</ul>
      {!visible.length && <p className={taskStyles.hint}>没有匹配的待办</p>}
      {error && <p className={taskStyles.error} role="alert">{error}</p>}
      <footer><span>已选 {ids.length} 项 · 仅调整分组，不更改状态和引用</span><button type="submit" className={taskStyles.primary} disabled={busy || !ids.length}>{busy ? '保存中…' : '移入分组'}</button></footer>
    </form>}
  </MarkdownToolDialog>;
}
