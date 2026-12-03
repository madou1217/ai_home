import { useEffect, useRef, useState } from 'react';
import { ArrowRightOutlined, FileMarkdownOutlined, DisconnectOutlined, PlusOutlined, SearchOutlined } from '@ant-design/icons';
import { listLibrary, subscribeLibrary, type LibraryItem } from './markdown-library';
import { listWorkspaces, subscribeWorkspaces, type MarkdownWorkspace } from './markdown-workspaces';
import { linkTaskDocument, unlinkTaskDocument, type MarkdownTask } from './markdown-tasks';
import MarkdownToolDialog from './MarkdownToolDialog';
import styles from './MarkdownTaskList.module.css';

function DocumentPicker({ task, close, trigger }: { task: MarkdownTask; close: () => void; trigger: HTMLButtonElement | null }) {
  const [query, setQuery] = useState('');
  const [scope, setScope] = useState(task.workspace);
  const [workspaces, setWorkspaces] = useState<MarkdownWorkspace[]>([]);
  const [limit, setLimit] = useState(40);
  const [page, setPage] = useState<{ rows: LibraryItem[]; more: boolean }>({ rows: [], more: false });
  const [busy, setBusy] = useState(false);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  useEffect(() => {
    let live = true;
    const load = () => { void listWorkspaces().then(rows => { if (live) setWorkspaces(rows); }).catch(e => { if (live) setError(String(e)); }); };
    load(); const stop = subscribeWorkspaces(load);
    return () => { live = false; stop(); };
  }, []);
  useEffect(() => {
    let sequence = 0;
    const load = () => {
      const ticket = ++sequence;
      setLoading(true);
      void listLibrary(limit, query, scope).then(rows => {
        if (ticket === sequence) { setPage(rows); setLoading(false); }
      }).catch(e => { if (ticket === sequence) { setError(String(e)); setLoading(false); } });
    };
    load(); const stop = subscribeLibrary(load);
    return () => { sequence++; stop(); };
  }, [limit, query, scope]);
  async function choose(key: string, dismiss: () => boolean) {
    setBusy(true);
    try { await linkTaskDocument(task.id, key); dismiss(); }
    catch (e) { setError(e instanceof Error ? e.message : String(e)); }
    finally { setBusy(false); }
  }
  return <MarkdownToolDialog title="引用 Markdown 文档" icon={<FileMarkdownOutlined aria-hidden="true" />} trigger={trigger} onDismiss={close}>
    {dismiss => <div className={styles.form}>
      <div className={styles.pickerControls}>
        <label className={styles.search}><SearchOutlined aria-hidden="true" /><input type="search" data-md-initial="" aria-label="搜索引用文档" value={query}
          placeholder="搜索名称或路径" onChange={e => { setQuery(e.target.value); setLimit(40); }} /></label>
        {workspaces.length > 1 && <select aria-label="文档所在工作区" value={scope} onChange={e => { setScope(e.target.value); setLimit(40); }}>
          {workspaces.map(space => <option key={space.id} value={space.id}>{space.name}</option>)}</select>}
      </div>
      <div className={styles.docResults} aria-label="可引用文档" aria-busy={loading}>
        {page.rows.map(row => {
          const selected = task.documentKeys.includes(row.aliasOf || row.key);
          return <button type="button" data-md-result="" key={row.key} disabled={busy || loading || selected} onClick={() => void choose(row.key, dismiss)}>
            <FileMarkdownOutlined aria-hidden="true" /><span><strong>{row.name}</strong>{row.path && <small>{row.path}</small>}</span>
            {selected ? <small>已引用</small> : <PlusOutlined aria-hidden="true" />}</button>;
        })}
        {!page.rows.length && !loading && <p className={styles.muted}>{query.trim() ? '没有匹配的文档' : '此工作区还没有文档'}</p>}
        {page.more && <button type="button" onClick={() => setLimit(n => n + 40)}>显示更多文档</button>}
      </div>
      {error && <small role="alert">{error}</small>}
    </div>}
  </MarkdownToolDialog>;
}

export default function MarkdownTaskDocuments({ task, docs, open, report }: {
  task: MarkdownTask; docs: LibraryItem[]; open: (key: string) => void; report: (error: string) => void;
}) {
  const [picking, setPicking] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  return <section className={styles.references} aria-label="引用文档">
    <header><h3><FileMarkdownOutlined aria-hidden="true" />引用文档</h3>
      <button type="button" ref={trigger} className={styles.textButton} onClick={() => setPicking(true)}><PlusOutlined aria-hidden="true" />添加引用</button></header>
    {docs.length === 0 ? <p className={styles.muted}>尚未引用文档</p> :
      <ul>{docs.map(doc => {
        const inline = task.inlineDocumentKeys?.includes(doc.key);
        const explicit = task.explicitDocumentKeys?.includes(doc.key) ?? !inline;
        return <li key={doc.key}><button type="button" className={styles.docLink} title={doc.path || doc.name} onClick={() => open(doc.key)}>
          <FileMarkdownOutlined aria-hidden="true" /><span>{doc.name}</span><ArrowRightOutlined aria-hidden="true" /></button>
          {inline && <small className={styles.inlineSource} title="可在文档正文中移除此链接">正文链接</small>}
          {explicit && <button type="button" className={styles.unlink} title={'解除对 ' + doc.name + ' 的引用'} aria-label={'解除对 ' + doc.name + ' 的引用'}
            onClick={() => void unlinkTaskDocument(task.id, doc.key).catch(e => report(String(e)))}><DisconnectOutlined aria-hidden="true" /></button>}</li>;
      })}</ul>}
    {picking && <DocumentPicker task={task} close={() => setPicking(false)} trigger={trigger.current} />}
  </section>;
}
