import { useEffect, useRef, useState, type CSSProperties } from 'react';
import {
  BranchesOutlined, CheckOutlined, CloseOutlined, CopyOutlined, FileMarkdownOutlined, ImportOutlined,
  LoadingOutlined, PlusOutlined, ReloadOutlined, RightOutlined, SearchOutlined, UnorderedListOutlined,
} from '@ant-design/icons';
import { createTasks, setTaskDone, type MarkdownTask } from './markdown-tasks';
import { parseTaskChecklist } from './markdown-task-exchange';
import type { TaskRequirementSync } from './use-task-requirement-sync';
import MarkdownTaskDetail, { type TaskRequirementIntent } from './MarkdownTaskDetail';
import MarkdownTaskExchange from './MarkdownTaskExchange';
import { taskRequirementStatus } from './task-requirement-status';
import styles from './MarkdownTaskList.module.css';

interface Props {
  workspace: string;
  selectedTaskId?: string;
  onSelectTask?: (id: string) => void;
  onOpenDocument: (key: string) => void;
  sync: TaskRequirementSync;
  requirementIntent?: TaskRequirementIntent;
}
const filters = [{ id: 'open', name: '待处理' }, { id: 'done', name: '已完成' }, { id: 'all', name: '全部' }] as const;
type Filter = typeof filters[number]['id'];

function TaskList({ workspace, selectedTaskId, onSelectTask, onOpenDocument, sync, requirementIntent }: Props) {
  const [selected, setSelected] = useState(selectedTaskId || '');
  const [filter, setFilter] = useState<Filter>('open');
  const [query, setQuery] = useState('');
  const [searching, setSearching] = useState(false);
  const [title, setTitle] = useState('');
  const [limit, setLimit] = useState(60);
  const [error, setError] = useState('');
  const [feedback, setFeedback] = useState('');
  const [adding, setAdding] = useState(false);
  const [leaving, setLeaving] = useState('');
  const [closingDetail, setClosingDetail] = useState(false);
  const [exchange, setExchange] = useState<{ mode: 'import' | 'copy'; text: string; trigger: HTMLButtonElement | null }>();
  const capture = useRef<HTMLInputElement>(null);
  const search = useRef<HTMLInputElement>(null);
  const searchButton = useRef<HTMLButtonElement>(null);
  const lastRow = useRef<HTMLButtonElement | null>(null);
  const leaveTimer = useRef<number>();
  const closeTimer = useRef<number>();
  const tasks = sync.tasks;
  const done = tasks.filter(task => task.done).length;
  const counts = { open: tasks.length - done, done, all: tasks.length };
  const selectedTask = selected ? tasks.find(task => task.id === selected) : undefined;
  const needle = query.trim().toLocaleLowerCase();
  const visible = tasks.filter(task => (filter === 'all' || task.done === (filter === 'done') || task.id === leaving) &&
    (!needle || (task.title + '\n' + (task.requirement?.title || '')).toLocaleLowerCase().includes(needle)));
  useEffect(() => { setSelected(selectedTaskId || ''); }, [selectedTaskId]);
  useEffect(() => {
    if (requirementIntent) setSelected(requirementIntent.taskId);
  }, [requirementIntent]);
  useEffect(() => {
    if (searching) search.current?.focus();
  }, [searching]);
  useEffect(() => { if (sync.notice) setFeedback(sync.notice); }, [sync.notice]);
  useEffect(() => {
    if (!feedback) return;
    const timer = window.setTimeout(() => setFeedback(''), 6500);
    return () => window.clearTimeout(timer);
  }, [feedback]);
  useEffect(() => () => { window.clearTimeout(leaveTimer.current); window.clearTimeout(closeTimer.current); }, []);
  function select(id: string) {
    window.clearTimeout(closeTimer.current);
    setClosingDetail(false); setSelected(id); onSelectTask?.(id);
  }
  function closeDetail() {
    if (closingDetail) return;
    const finish = () => {
      select('');
      requestAnimationFrame(() => {
        if (lastRow.current?.isConnected) lastRow.current.focus();
        else capture.current?.focus();
      });
    };
    if (matchMedia('(prefers-reduced-motion: reduce)').matches) { finish(); return; }
    setClosingDetail(true);
    closeTimer.current = window.setTimeout(finish, 145);
  }
  async function add() {
    const value = title.trim();
    if (!value || adding) return;
    setAdding(true); setError('');
    try {
      const [item] = parseTaskChecklist(value);
      const [created] = await createTasks(workspace, [item || { title: value, done: false }]);
      setFilter(item?.done ? 'done' : 'open'); setLimit(60); setQuery('');
      setTitle(current => current.trim() === value ? '' : current);
      setFeedback('已添加「' + created.title + '」');
      capture.current?.focus();
    } catch (e) { setError(e instanceof Error ? e.message : String(e)); }
    finally { setAdding(false); }
  }
  async function toggle(task: MarkdownTask) {
    setError('');
    const animate = filter !== 'all' && !matchMedia('(prefers-reduced-motion: reduce)').matches;
    if (animate) {
      window.clearTimeout(leaveTimer.current); setLeaving(task.id);
    }
    try {
      const saved = await setTaskDone(task.id, !task.done);
      setFeedback((saved.done ? '已完成「' : '已重新打开「') + saved.title + '」');
    } catch (e) { setError(e instanceof Error ? e.message : String(e)); }
    finally {
      if (animate) leaveTimer.current = window.setTimeout(() => setLeaving(''), 230);
    }
  }
  const empty = needle ? '没有匹配的待办' : filter === 'done' ? '还没有已完成的待办' : tasks.length ? '当前待办已全部完成' : '还没有待办';
  return <section className={styles.surface} aria-label="工作区待办">
    <div className={styles.layout} data-detail={!!selectedTask || undefined} data-closing={closingDetail || undefined}>
      <div className={styles.listPanel}>
        <div className={styles.listContent}>
          <header className={styles.heading}>
            <div className={styles.progress} role="img" aria-label={done + ' / ' + tasks.length + ' 项已完成'}
              style={{ '--task-progress': tasks.length ? (done * 100 / tasks.length) + '%' : '0%' } as CSSProperties}>
              <UnorderedListOutlined aria-hidden="true" /></div>
            <div><h1>待办清单</h1>{!!tasks.length && <p>{counts.open} 项待处理<span>·</span>{done} 项已完成</p>}</div>
          </header>
          <form className={styles.capture} onSubmit={e => { e.preventDefault(); void add(); }}>
            <PlusOutlined aria-hidden="true" /><input ref={capture} value={title} aria-label="新待办名称" placeholder="添加一项待办…"
              onChange={e => setTitle(e.target.value)} onKeyDown={e => { if (e.key === 'Enter' && e.nativeEvent.isComposing) e.preventDefault(); }}
              onPaste={e => {
                const pasted = e.clipboardData.getData('text/plain');
                if (!/[\n\r]/.test(pasted) || !parseTaskChecklist(pasted).length) return;
                e.preventDefault(); setExchange({ mode: 'import', text: pasted, trigger: null });
              }} />
            <button className={styles.add} disabled={!title.trim() || adding} aria-label="添加待办" title="添加待办 (Enter)">{adding ? <LoadingOutlined aria-hidden="true" /> : <span>添加</span>}</button>
          </form>
          <div className={styles.listTools}>
            <div className={styles.filters} role="group" aria-label="筛选待办">{filters.map(f => <button type="button" key={f.id} aria-pressed={filter === f.id}
              onClick={() => { setFilter(f.id); setLimit(60); }}>{f.name}<span>{counts[f.id]}</span></button>)}</div>
            <div className={styles.actions}>
              <button ref={searchButton} type="button" className={styles.icon} title="搜索待办" aria-label="搜索待办" aria-expanded={searching}
                onClick={() => { setSearching(!searching); if (searching) setQuery(''); }}><SearchOutlined aria-hidden="true" /></button>
              <button type="button" className={styles.icon} title="导入 Markdown 清单" aria-label="导入 Markdown 清单" onClick={e => setExchange({ mode: 'import', text: '', trigger: e.currentTarget })}><ImportOutlined aria-hidden="true" /></button>
              <button type="button" className={styles.icon} disabled={!tasks.length} title="复制 Markdown 清单" aria-label="复制 Markdown 清单" onClick={e => setExchange({ mode: 'copy', text: '', trigger: e.currentTarget })}><CopyOutlined aria-hidden="true" /></button>
            </div>
          </div>
          {searching && <label className={styles.search}><SearchOutlined aria-hidden="true" /><input ref={search} value={query} type="search" aria-label="待办搜索词" placeholder="搜索待办或需求名称"
            onChange={e => { setQuery(e.target.value); setLimit(60); }} onKeyDown={e => { if (e.key === 'Escape') { setSearching(false); setQuery(''); searchButton.current?.focus(); } }} />
            <button type="button" className={styles.icon} aria-label="关闭搜索" onClick={() => { setSearching(false); setQuery(''); searchButton.current?.focus(); }}><CloseOutlined aria-hidden="true" /></button></label>}
          {!sync.loading && visible.length > 0 && <ul className={styles.rows} aria-label="待办列表">
            {visible.slice(0, limit).map(task => <li key={task.id} data-selected={selected === task.id || undefined} data-done={task.done || undefined}
              data-leaving={task.id === leaving && filter !== 'all' && task.done !== (filter === 'done') || undefined}>
              <button type="button" role="checkbox" aria-checked={task.done} aria-label={task.title + '的完成状态'} className={styles.check}
                disabled={!!task.requirementServer || !!task.requirement} title={task.requirement ? '完成状态由关联需求同步' : task.requirementServer ? '等待确认需求关联' : (task.done ? '重新打开' : '标记完成')}
                onClick={() => void toggle(task)}><span>{task.done && <CheckOutlined aria-hidden="true" />}</span></button>
              <button type="button" className={styles.item} aria-label={'查看待办 ' + task.title} aria-current={selected === task.id ? 'true' : undefined}
                onClick={e => { lastRow.current = e.currentTarget; select(task.id); }}>
                <span className={styles.itemTitle}>{task.title}</span><span className={styles.meta}>
                  {task.documentKeys.length > 0 && <span title={task.documentKeys.length + ' 篇引用文档'}><FileMarkdownOutlined aria-hidden="true" />{task.documentKeys.length}</span>}
                  {(task.requirement || task.requirementServer) && <span className={styles.linkState}><BranchesOutlined aria-hidden="true" />{task.requirement ? taskRequirementStatus(task.requirement) : '等待关联'}</span>}</span>
                <RightOutlined aria-hidden="true" className={styles.chevron} /></button>
            </li>)}</ul>}
          {visible.length > limit && <button type="button" className={styles.more} onClick={() => setLimit(n => n + 60)}>显示更多待办</button>}
          {!visible.length && <p className={styles.empty}>{sync.loading ? '正在读取待办…' : empty}</p>}

        </div>
      </div>
      {selectedTask && <MarkdownTaskDetail key={selectedTask.id} task={selectedTask} openDocument={onOpenDocument} close={closeDetail}
        intent={requirementIntent} onCreated={() => setFeedback('需求已创建，可以进入 AIH 需求管理查看')} />}
    </div>
    <div className={styles.statusbar}>
      {(error || sync.error) && <p className={styles.error} role="alert">{error || sync.error}{sync.error && <button type="button" className={styles.textButton}
        disabled={sync.refreshing} onClick={sync.refresh}><ReloadOutlined aria-hidden="true" />重试</button>}</p>}
      <p role="status" aria-live="polite" className={styles.feedback}>{feedback}</p>
    </div>
    {exchange && <MarkdownTaskExchange workspace={workspace} tasks={tasks} initial={exchange.text} mode={exchange.mode} trigger={exchange.trigger}
      close={() => { setExchange(undefined); if (!exchange.trigger) capture.current?.focus(); }}
      imported={n => { setFilter('all'); setQuery(''); setLimit(60); setFeedback('已导入 ' + n + ' 项待办'); }} />}
  </section>;
}
export default function MarkdownTaskList(props: Props) { return <TaskList key={props.workspace} {...props} />; }
