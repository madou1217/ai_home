import { useState } from 'react';
import { AppstoreOutlined, CheckCircleOutlined, EditOutlined, FolderOutlined, PlusOutlined, RightOutlined, SearchOutlined } from '@ant-design/icons';
import type { MarkdownTask } from './markdown-task-types';
import { saveTaskGroup, type MarkdownTaskGroup } from './markdown-task-groups';
import { taskRequirementStatus } from './task-requirement-status';
import MarkdownToolDialog from './MarkdownToolDialog';
import styles from './MarkdownTaskGroups.module.css';
import taskStyles from './MarkdownTaskList.module.css';

export const allTaskGroups = '*';
export const taskGroupPreviewLimit = 4;
export function groupForTask(task: MarkdownTask, groups: MarkdownTaskGroup[]) {
  return groups.some(group => group.id === task.groupId) ? task.groupId! : '';
}

export default function MarkdownTaskGroups({ workspace, workspaceName, groups, tasks, onGroup, onTask }: {
  workspace: string; workspaceName: string; groups: MarkdownTaskGroup[]; tasks: MarkdownTask[];
  onGroup: (id: string) => void; onTask: (id: string) => void;
}) {
  const [query, setQuery] = useState('');
  const [editor, setEditor] = useState<{ group?: MarkdownTaskGroup; trigger: HTMLButtonElement }>();
  const [name, setName] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const grouped = new Map<string, MarkdownTask[]>([['', []], ...groups.map(group => [group.id, []] as [string, MarkdownTask[]])]);
  tasks.forEach(task => grouped.get(groupForTask(task, groups))!.push(task));
  const cards: { id: string; name: string; group?: MarkdownTaskGroup; tasks: MarkdownTask[] }[] = groups.map(group => ({ id: group.id, name: group.name, group, tasks: grouped.get(group.id)! }));
  const ungrouped = grouped.get('')!;
  if (ungrouped.length || !cards.length) cards.push({ id: '', name: '未分组', group: undefined, tasks: ungrouped });
  const needle = query.trim().toLocaleLowerCase();
  const matching = cards.filter(card => !needle || card.name.toLocaleLowerCase().includes(needle) ||
    card.tasks.some(task => (task.title + '\n' + (task.requirement?.title || '')).toLocaleLowerCase().includes(needle)));
  async function save(dismiss: () => boolean) {
    if (busy || !name.trim()) return;
    setBusy(true); setError('');
    try { await saveTaskGroup(workspace, name, editor?.group); dismiss(); }
    catch (e) { setError(e instanceof Error ? e.message : String(e)); }
    finally { setBusy(false); }
  }
  return <>
    <div className={styles.toolbar}>
      <span className={styles.workspace} title={workspaceName}><FolderOutlined aria-hidden="true" />{workspaceName}</span>
      <button type="button" className={taskStyles.textButton} onClick={() => onGroup(allTaskGroups)}>全部待办 · {tasks.length}</button>
      <button type="button" className={taskStyles.primary} onClick={e => { setName(''); setError(''); setEditor({ trigger: e.currentTarget }); }}><PlusOutlined aria-hidden="true" />新建分组</button>
    </div>
    <label className={taskStyles.search}><SearchOutlined aria-hidden="true" /><input type="search" aria-label="搜索分组或待办" placeholder="搜索分组、待办或需求" value={query} onChange={e => setQuery(e.target.value)} /></label>
    <div className={styles.grid} aria-label="Group 卡片列表">
      {matching.map(card => {
        const done = card.tasks.filter(task => task.done).length;
        const preview = [...card.tasks].sort((a, b) => Number(a.done) - Number(b.done)).slice(0, taskGroupPreviewLimit);
        return <article className={styles.card} key={card.id} aria-label={'分组 ' + card.name}>
          <header><button type="button" className={styles.groupTitle} onClick={() => onGroup(card.id)}><AppstoreOutlined aria-hidden="true" /><h2>{card.name}</h2></button>
            {card.group && <button type="button" className={taskStyles.icon} aria-label={'重命名分组 ' + card.name} onClick={e => {
              setName(card.name); setError(''); setEditor({ group: card.group, trigger: e.currentTarget });
            }}><EditOutlined aria-hidden="true" /></button>}</header>
          <p className={styles.workspace} title={workspaceName}><FolderOutlined aria-hidden="true" />{workspaceName}</p>
          <div className={styles.summary}><span>{card.tasks.length - done} 待处理</span><span><CheckCircleOutlined aria-hidden="true" />{done} / {card.tasks.length} 已完成</span></div>
          <progress className={styles.progress} value={done} max={card.tasks.length || 1} aria-label={card.name + '完成进度'} />
          <ul className={styles.preview} aria-label={card.name + '待办预览'}>{preview.map(task => <li key={task.id}>
            <button type="button" onClick={() => onTask(task.id)} aria-label={'查看待办 ' + task.title} aria-describedby={'task-preview-status-' + task.id}>
              <span className={styles.taskTitle} title={task.title}>{task.title}</span>
              <span id={'task-preview-status-' + task.id} className={styles.status} data-done={task.done || undefined}>{task.requirement ? taskRequirementStatus(task.requirement) : task.done ? '已完成' : '待处理'}</span>
            </button></li>)}</ul>
          {!card.tasks.length && <p className={styles.empty}>暂无待办，进入分组后添加或导入</p>}
          <button type="button" className={styles.open} onClick={() => onGroup(card.id)} aria-label={'查看分组 ' + card.name + ' 的全部待办'}>
            <span>{card.tasks.length > taskGroupPreviewLimit ? '还有 ' + (card.tasks.length - taskGroupPreviewLimit) + ' 项 · ' : ''}查看全部 {card.tasks.length} 项</span><RightOutlined aria-hidden="true" /></button>
        </article>;
      })}
    </div>
    {!matching.length && <p className={taskStyles.empty}>没有匹配的分组或待办</p>}
    {editor && <MarkdownToolDialog title={editor.group ? '重命名分组' : '新建分组'} icon={<AppstoreOutlined aria-hidden="true" />} trigger={editor.trigger} onDismiss={() => setEditor(undefined)}>
      {dismiss => <form className={taskStyles.form} onSubmit={e => { e.preventDefault(); void save(dismiss); }}>
        <p className={taskStyles.hint}>所属工作区：{workspaceName}</p>
        <label>分组名称<input data-md-initial="" value={name} disabled={busy} maxLength={120} onChange={e => setName(e.target.value)} /></label>
        {error && <p className={taskStyles.error} role="alert">{error}</p>}
        <footer><button type="submit" className={taskStyles.primary} disabled={busy || !name.trim()}>{busy ? '保存中…' : '保存分组'}</button></footer>
      </form>}
    </MarkdownToolDialog>}
  </>;
}
