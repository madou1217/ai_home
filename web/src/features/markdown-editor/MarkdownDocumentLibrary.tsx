import { useEffect, useState } from 'react';
import { FileAddOutlined, FileMarkdownOutlined, FolderOpenOutlined, LinkOutlined, SearchOutlined } from '@ant-design/icons';
import { listLibrary, subscribeLibrary, type LibraryItem } from './markdown-library';
import styles from './MarkdownDocumentLibrary.module.css';

export default function MarkdownDocumentLibrary({ workspace, active, create, open, select, busy }: {
  workspace: string; active: string; create: () => void; open: () => void; select: (key: string) => void; busy: boolean;
}) {
  const [query, setQuery] = useState('');
  const [limit, setLimit] = useState(40);
  const [result, setResult] = useState<{ rows: LibraryItem[]; more: boolean }>({ rows: [], more: false });
  const [error, setError] = useState('');
  useEffect(() => {
    let ticket = 0;
    const load = () => {
      const id = ++ticket;
      void listLibrary(limit, query, workspace).then((page) => { if (ticket === id) { setResult(page); setError(''); } })
        .catch((e) => { if (ticket === id) setError(String(e)); });
    };
    load();
    let timer: number | undefined;
    const stop = subscribeLibrary(() => {
      if (timer === undefined) timer = window.setTimeout(() => { timer = undefined; load(); }, 100);
    });
    return () => { ticket++; stop(); window.clearTimeout(timer); };
  }, [limit, query, workspace]);
  return <nav className={styles.library} aria-label="文档库">
    <header><h2>文档库</h2><button type="button" onClick={open} disabled={busy} title="打开文件" aria-label="打开文件"><FolderOpenOutlined /></button>
      <button type="button" onClick={create} disabled={busy} title="新建文档" aria-label="新建文档"><FileAddOutlined /></button></header>
    <label className={styles.search}><SearchOutlined /><input aria-label="搜索文档库" placeholder="搜索文档" value={query}
      onChange={(e) => { setQuery(e.target.value); setLimit(40); }} /></label>
    <div className={styles.list}>
      {result.rows.map((row) => <button key={row.key} type="button" aria-current={row.key === active ? 'page' : undefined}
        title={row.path || row.name} aria-label={row.name} disabled={busy} onClick={() => select(row.key)}>{row.aliasOf ? <LinkOutlined /> : <FileMarkdownOutlined />}
        <span>{row.name}</span></button>)}
      {result.more && <button type="button" onClick={() => setLimit((n) => n + 40)}>显示更多文档</button>}
      {query && !result.rows.length && <small>没有匹配的文档</small>}
      {error && <small role="alert">{error}</small>}
    </div>
  </nav>;
}
