import { useCallback, useEffect, useRef, useState, type FormEvent } from 'react';
import {
  ArrowUpOutlined, BranchesOutlined, CheckCircleOutlined, CheckOutlined, FormOutlined,
  LinkOutlined, LoadingOutlined, PlusOutlined, SearchOutlined, UnorderedListOutlined,
} from '@ant-design/icons';
import MarkdownToolDialog from './MarkdownToolDialog';
import { createTask, linkTaskDocument, subscribeTasks, tasksForDocument, type MarkdownTask } from './markdown-tasks';
import { markdownTaskReference } from './markdown-task-links';
import styles from './MarkdownTaskReferences.module.css';

interface ReferenceProps {
  documentKey: string;
  workspace: string;
  selectedText: string;
  tasks: MarkdownTask[];
  ensureDocument: () => Promise<string>;
  capture: () => (text: string) => boolean | void;
  onOpenTask: (id: string, promote?: boolean, documentKey?: string) => void;
}

function message(error: unknown) { return error instanceof Error ? error.message : String(error); }

interface Capture { text: string; documentKey: string; workspace: string; insert: (text: string) => boolean | void }
type Tab = 'pick' | 'create';

function ReferencePicker({ reference, linked, tasks, workspace, ensureDocument, trigger, close, onOpenTask, loadError, documentKey }: {
  reference: Capture;
  linked: MarkdownTask[];
  trigger: HTMLButtonElement | null;
  close: () => void;
  loadError: string;
} & Pick<ReferenceProps, 'tasks' | 'workspace' | 'ensureDocument' | 'onOpenTask' | 'documentKey'>) {
  const [tab, setTab] = useState<Tab>(reference.text ? 'create' : 'pick');
  const [title, setTitle] = useState(reference.text.replace(/\s+/g, ' ').trim());
  const [query, setQuery] = useState('');
  const [selected, setSelected] = useState('');
  const [limit, setLimit] = useState(40);
  const [insert, setInsert] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const submitting = useRef(false);
  const openAfter = useRef<() => void>();
  const afterClose = useCallback(() => { close(); openAfter.current?.(); }, [close]);
  const linkedIds = new Set(linked.map(task => task.id));
  const explicitIds = new Set(linked.filter(task => (task.explicitDocumentKeys ?? task.documentKeys).includes(documentKey)).map(task => task.id));
  const candidates = [...linked, ...tasks.filter(task => !linkedIds.has(task.id))];
  const results = candidates.filter(task => task.title.toLocaleLowerCase().includes(query.trim().toLocaleLowerCase()));
  const task = results.find(row => row.id === selected);
  const alreadyLinked = !!task && explicitIds.has(task.id);
  const ready = !busy && (tab === 'create' ? !!title.trim() : !!task && (insert || !alreadyLinked));
  async function submit(dismiss: () => boolean, promote = false) {
    if (!ready || submitting.current) return;
    submitting.current = true;
    setBusy(true);
    setError('');
    try {
      if ((reference.documentKey && reference.documentKey !== documentKey) || reference.workspace !== workspace) {
        throw new Error('当前文档已切换，请重新打开关联窗口');
      }
      const key = await ensureDocument();
      let row = task;
      if (tab === 'create') {
        row = await createTask({ title, workspace, documentKeys: !insert || promote ? [key] : [] });
      } else if (row && !insert) {
        row = await linkTaskDocument(row.id, key);
      }
      if (!row) return;
      if (insert && reference.insert(markdownTaskReference(row, reference.text || row.title)) === false) {
        if (tab === 'create') {
          await linkTaskDocument(row.id, key);
          setTab('pick'); setQuery(''); setSelected(row.id); setInsert(false);
          setError('待办已创建并关联。请关闭窗口重新选择正文位置，再插入链接。');
        } else {
          setError('正文已更改，请关闭窗口重新选择插入位置。');
        }
        return;
      }
      const taskId = row.id;
      if (promote) openAfter.current = () => onOpenTask(taskId, true, key);
      dismiss();
    } catch (e) { setError(message(e)); }
    finally { submitting.current = false; setBusy(false); }
  }
  const chooseTab = (next: Tab) => { setTab(next); setError(''); };
  const selectResult = (row: MarkdownTask) => {
    setSelected(row.id);
    if (explicitIds.has(row.id)) setInsert(true);
  };
  return <MarkdownToolDialog title="关联待办" icon={<LinkOutlined />} trigger={trigger} onDismiss={afterClose}>
    {dismiss => <form className={styles.body} onSubmit={(event: FormEvent) => { event.preventDefault(); void submit(dismiss); }}>
      <div className={styles.tabs} aria-label="关联方式">
        <button type="button" disabled={busy} aria-pressed={tab === 'pick'} onClick={() => chooseTab('pick')}><UnorderedListOutlined />已有待办</button>
        <button type="button" disabled={busy} aria-pressed={tab === 'create'} onClick={() => chooseTab('create')}><PlusOutlined />新建待办</button>
      </div>
      {tab === 'pick' ? <>
        <label className={styles.input}><SearchOutlined aria-hidden="true" /><input type="search" data-md-initial="" placeholder="搜索待办" aria-label="搜索待办" value={query}
          onChange={e => { setQuery(e.target.value); setLimit(40); }} /></label>
        <div className={styles.results} aria-label="待办列表">
          {results.slice(0, limit).map((row, index) => {
            const related = linkedIds.has(row.id);
            return <div key={row.id}>
              {(index === 0 || related !== linkedIds.has(results[index - 1].id)) && <h3>{related ? '此文档已关联' : '当前工作区'}</h3>}
              <div className={styles.item} data-selected={row.id === selected || undefined}>
                <button type="button" data-md-result="" className={styles.option} aria-pressed={row.id === selected} disabled={busy} onClick={() => selectResult(row)}>
                  <span className={styles.statusMark} data-done={row.done || undefined}>{row.done ? <CheckCircleOutlined /> : <FormOutlined />}</span>
                  <span className={styles.summary}><strong>{row.title}</strong><small>{row.done ? '已完成' : '待处理'}{row.requirement && ' · AIH 需求'}{related && !explicitIds.has(row.id) && ' · 正文链接'}</small></span>
                  {row.id === selected && <CheckOutlined className={styles.selected} />}
                </button>
                {related && <button type="button" className={styles.jump} title={'打开待办 · ' + row.title} aria-label={'打开待办 · ' + row.title}
                  disabled={busy} onClick={() => { openAfter.current = () => onOpenTask(row.id, false, documentKey); dismiss(); }}><ArrowUpOutlined rotate={45} /></button>}
              </div>
            </div>;
          })}
          {results.length > limit && <button type="button" className={styles.more} onClick={() => setLimit(n => n + 40)}>显示更多待办</button>}
          {!results.length && <p className={styles.empty}>{query ? '没有匹配的待办' : '工作区还没有待办'}</p>}
        </div>
      </> : <label className={styles.newTitle}>待办名称
        <input data-md-initial="" value={title} disabled={busy} onChange={e => setTitle(e.target.value)} placeholder="写下要完成的事" />
      </label>}
      <label className={styles.insert}><input type="checkbox" checked={insert} disabled={busy} onChange={e => setInsert(e.target.checked)} />在正文插入待办链接</label>
      {(error || loadError) && <p role="alert" className={styles.error}>{error || loadError}</p>}
      <footer className={styles.footer}>
        {tab === 'create' && <button type="button" className={styles.secondary} disabled={!ready} onClick={() => void submit(dismiss, true)}><BranchesOutlined />创建 AIH 需求</button>}
        <button type="submit" className={styles.primary} disabled={!ready}>{busy ? <LoadingOutlined /> : insert ? <LinkOutlined /> : <CheckOutlined />}
          {tab === 'create' ? (insert ? '新建并插入' : '新建并关联') : insert ? '插入引用' : alreadyLinked ? '已关联' : '仅关联'}</button>
      </footer>
    </form>}
  </MarkdownToolDialog>;
}

export default function MarkdownTaskReferences(props: ReferenceProps) {
  const { documentKey, capture, selectedText } = props;
  const [reference, setReference] = useState<Capture>();
  const [snapshot, setSnapshot] = useState<{ key: string; rows: MarkdownTask[]; error?: string }>({ key: '', rows: [] });
  const trigger = useRef<HTMLButtonElement>(null);
  const close = useCallback(() => setReference(undefined), []);
  useEffect(() => {
    if (!documentKey) return;
    let revision = 0;
    const refresh = () => {
      const version = ++revision;
      void tasksForDocument(documentKey).then(rows => {
        if (version === revision) setSnapshot({ key: documentKey, rows });
      }).catch(e => { if (version === revision) setSnapshot({ key: documentKey, rows: [], error: message(e) }); });
    };
    refresh();
    const stop = subscribeTasks(refresh);
    return () => { revision++; stop(); };
  }, [documentKey]);
  const linked = snapshot.key === documentKey ? snapshot.rows : [];
  return <>
    <button ref={trigger} type="button" className={styles.trigger} aria-label={'关联待办' + (linked.length ? '（' + linked.length + '）' : '')}
      aria-haspopup="dialog" aria-expanded={!!reference} title="关联待办" onMouseDown={e => e.preventDefault()}
      onClick={() => setReference({ text: selectedText, documentKey, workspace: props.workspace, insert: capture() })}>
      <LinkOutlined aria-hidden="true" /><span>关联待办</span>{linked.length > 0 && <b>{linked.length}</b>}
    </button>
    {reference && <ReferencePicker {...props} reference={reference} linked={linked} loadError={snapshot.key === documentKey ? snapshot.error || '' : ''}
      trigger={trigger.current} close={close} />}
  </>;
}
