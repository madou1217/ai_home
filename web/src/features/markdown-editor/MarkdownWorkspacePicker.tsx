import { useEffect, useRef, useState } from 'react';
import { AppstoreOutlined, CheckOutlined, CloseOutlined, DownOutlined, EditOutlined, FolderOpenOutlined, FolderOutlined, PlusOutlined, SwapOutlined } from '@ant-design/icons';
import { listWorkspaces, saveWorkspace, subscribeWorkspaces, type MarkdownWorkspace } from './markdown-workspaces';
import styles from './MarkdownWorkspacePicker.module.css';

export default function MarkdownWorkspacePicker({ active, disabled, documentName, select, move }: {
  active: string; disabled: boolean; documentName?: string;
  select: (id: string) => Promise<void>; move: (id: string) => Promise<void>;
}) {
  const [rows, setRows] = useState<MarkdownWorkspace[]>([]);
  const [view, setView] = useState<'switch' | 'create' | 'rename' | 'move' | null>(null);
  const [name, setName] = useState('');
  const [error, setError] = useState('');
  const [pending, setPending] = useState(false);
  const dialog = useRef<HTMLDialogElement>(null);
  const input = useRef<HTMLInputElement>(null);
  const current = rows.find(w => w.id === active)?.name || '个人工作区';
  useEffect(() => {
    let live = true;
    const refresh = () => { void listWorkspaces().then(list => { if (live) setRows(list); }).catch(e => { if (live) setError(String(e)); }); };
    refresh();
    const stop = subscribeWorkspaces(refresh);
    return () => { live = false; stop(); };
  }, []);
  const open = view !== null;
  useEffect(() => {
    const node = dialog.current;
    if (open) node?.showModal();
    return () => { if (node?.open) node.close(); };
  }, [open]);
  useEffect(() => { if (view === 'create' || view === 'rename') input.current?.select(); }, [view]);
  async function run(action: () => Promise<void>) {
    if (pending) return;
    setPending(true);
    try { await action(); setView(null); }
    catch (e) { setError(e instanceof Error ? e.message : String(e)); }
    finally { setPending(false); }
  }
  function show(next: typeof view) {
    setError(''); setName(next === 'rename' ? current : ''); setView(next);
  }
  const editing = view === 'create' || view === 'rename';
  const title = view === 'create' ? '新建工作区' : view === 'rename' ? '重命名工作区' : view === 'move' ? '移动文档到工作区' : '切换工作区';
  return <div className={styles.switcher}>
    <button type="button" className={styles.trigger} aria-label={'切换工作区，' + current} disabled={disabled} onClick={() => show('switch')}>
      <AppstoreOutlined aria-hidden="true" /><span>{current}</span><DownOutlined aria-hidden="true" />
    </button>
    {open && <dialog ref={dialog} aria-label={title} className={styles.dialog} onCancel={e => { e.preventDefault(); if (!pending) setView(null); }}>
      <header><h2>{title}</h2><button aria-label="关闭" onClick={() => setView(null)} disabled={pending}><CloseOutlined aria-hidden="true" /></button></header>
      {editing ? <form onSubmit={e => { e.preventDefault(); void run(async () => {
        const workspace = await saveWorkspace(name, view === 'rename' ? active : undefined);
        if (workspace.id !== active) await select(workspace.id);
      }); }}>
        <label>工作区名称<input ref={input} value={name} maxLength={100} onChange={e => setName(e.target.value)} autoFocus /></label>
        <button className={styles.primary} disabled={pending || !name.trim()}>{view === 'create' ? '创建工作区' : '保存名称'}</button>
      </form> : <>
        {view === 'move' && <p>{documentName}</p>}
        <div className={styles.spaces}>{rows.filter(w => view !== 'move' || w.id !== active).map(w => <button type="button" key={w.id} disabled={pending}
          aria-current={w.id === active ? 'true' : undefined} onClick={() => void run(() => view === 'move' ? move(w.id) : select(w.id))}>
          {w.id === active ? <FolderOpenOutlined aria-hidden="true" /> : <FolderOutlined aria-hidden="true" />}<span>{w.name}</span>{w.id === active && <CheckOutlined aria-hidden="true" />}
        </button>)}</div>
        {view === 'switch' && <footer>
          <button onClick={() => show('create')}><PlusOutlined aria-hidden="true" />新建工作区</button>
          <button onClick={() => show('rename')}><EditOutlined aria-hidden="true" />重命名工作区</button>
          {documentName && rows.length > 1 && <button onClick={() => show('move')}><SwapOutlined aria-hidden="true" />移动当前文档</button>}
        </footer>}
      </>}
      {error && <p role="alert">{error}</p>}
    </dialog>}
  </div>;
}
