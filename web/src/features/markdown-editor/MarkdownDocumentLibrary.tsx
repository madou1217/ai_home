import { useEffect, useMemo, useState } from 'react';
import { Dropdown, message } from 'antd';
import {
  CopyOutlined, DeleteOutlined, FileAddOutlined, FileMarkdownOutlined, FolderOpenOutlined, FolderOutlined,
  HistoryOutlined, LinkOutlined, SearchOutlined,
} from '@ant-design/icons';
import { writeClipboardText } from '@/utils/clipboard';
import { forgetHistory, listHistory, listLibrary, subscribeLibrary, type HistoryEntry, type LibraryItem } from './markdown-library';
import SmartTime from './SmartTime';
import styles from './MarkdownDocumentLibrary.module.css';

type View = 'library' | 'history';

function folderOf(path: string) {
  const parts = path.split(/[\\/]/);
  parts.pop();
  return parts.join('/') || '/';
}

function folderName(folder: string) {
  if (!folder) return '文档库';
  if (folder === '/') return '根目录';
  const parts = folder.split('/').filter(Boolean);
  return parts[parts.length - 1] || '文档库';
}

function folderHint(folder: string) {
  return folder.split('/').filter(Boolean).slice(-2).join(' · ');
}

export default function MarkdownDocumentLibrary({ workspace, active, activePath, create, open, select, openPath, remove, busy }: {
  workspace: string; active: string; activePath?: string; create: () => void; open: () => void;
  select: (key: string) => void; openPath: (path: string) => void; remove: (key: string) => void; busy: boolean;
}) {
  const [view, setView] = useState<View>('library');
  const [query, setQuery] = useState('');
  const [limit, setLimit] = useState(40);
  const [result, setResult] = useState<{ rows: LibraryItem[]; more: boolean }>({ rows: [], more: false });
  const [history, setHistory] = useState<HistoryEntry[]>([]);
  const [error, setError] = useState('');
  const [collapsed, setCollapsed] = useState<Set<string>>(new Set());

  useEffect(() => {
    let ticket = 0;
    const load = () => {
      const id = ++ticket;
      if (view === 'history') {
        void listHistory(limit, query).then((rows) => { if (ticket === id) { setHistory(rows); setError(''); } })
          .catch((e) => { if (ticket === id) setError(String(e)); });
      } else {
        void listLibrary(limit, query, workspace).then((page) => { if (ticket === id) { setResult(page); setError(''); } })
          .catch((e) => { if (ticket === id) setError(String(e)); });
      }
    };
    load();
    let timer: number | undefined;
    const stop = subscribeLibrary(() => {
      if (timer === undefined) timer = window.setTimeout(() => { timer = undefined; load(); }, 100);
    });
    return () => { ticket++; stop(); window.clearTimeout(timer); };
  }, [limit, query, workspace, view]);

  const groups = useMemo(() => {
    const map = new Map<string, LibraryItem[]>();
    for (const row of result.rows) {
      const folder = row.path ? folderOf(row.path) : '';
      const rows = map.get(folder);
      if (rows) rows.push(row); else map.set(folder, [row]);
    }
    const raw = [...map.entries()]
      .map(([folder, rows]) => ({ folder, rows, updated: Math.max(...rows.map((row) => row.updatedAt)) }));
    const names = new Map<string, number>();
    for (const group of raw) {
      const name = folderName(group.folder);
      names.set(name, (names.get(name) || 0) + 1);
    }
    return raw.map((group) => {
      const name = folderName(group.folder);
      return { ...group, label: (names.get(name) || 0) > 1 ? folderHint(group.folder) : name };
    }).sort((a, b) => b.updated - a.updated);
  }, [result.rows]);

  const toggle = (folder: string) => setCollapsed((current) => {
    const next = new Set(current);
    if (next.has(folder)) next.delete(folder); else next.add(folder);
    return next;
  });

  const copyPath = async (path: string) => {
    if (!path) return;
    try { await writeClipboardText(path); message.success('路径已复制', 1); }
    catch { message.error('复制路径失败'); }
  };

  const forget = async (path: string) => {
    try { await forgetHistory(path); message.success('已移除记录', 1); }
    catch { message.error('移除记录失败'); }
  };
  const menu = (path: string, options?: { key?: string; history?: boolean }) => ({
    items: [
      { key: 'copy', label: '复制路径', icon: <CopyOutlined />, disabled: !path },
      ...(options?.key ? [{ type: 'divider' as const }, { key: 'remove', label: '从文档库移除', icon: <DeleteOutlined />, danger: true }] : []),
      ...(options?.history ? [{ type: 'divider' as const }, { key: 'forget', label: '移除记录', icon: <DeleteOutlined /> }] : [])
    ],
    onClick: ({ key: action }: { key: string }) => {
      if (action === 'copy') void copyPath(path);
      if (action === 'remove' && options?.key) remove(options.key);
      if (action === 'forget') void forget(path);
    }
  });

  return <nav className={styles.library} aria-label={view === 'history' ? '打开历史' : '文档库'}>
    <header>
      <h2>{view === 'history' ? '打开历史' : '文档库'}</h2>
      <button type="button" onClick={() => { setView(view === 'history' ? 'library' : 'history'); setQuery(''); setLimit(40); }}
        disabled={busy} aria-pressed={view === 'history'} title={view === 'history' ? '返回文档库' : '查看打开历史'}
        aria-label={view === 'history' ? '返回文档库' : '查看打开历史'}><HistoryOutlined /></button>
      <button type="button" onClick={open} disabled={busy} title="打开文件" aria-label="打开文件"><FolderOpenOutlined /></button>
      {view === 'library' && <button type="button" onClick={create} disabled={busy} title="新建文档" aria-label="新建文档"><FileAddOutlined /></button>}
    </header>
    <label className={styles.search}><SearchOutlined /><input aria-label={view === 'history' ? '搜索历史' : '搜索文档库'}
      placeholder={view === 'history' ? '搜索历史' : '搜索文档'} value={query}
      onChange={(e) => { setQuery(e.target.value); setLimit(40); }} /></label>
    <div className={styles.list}>
      {view === 'library' ? groups.map((group) => <div key={group.folder || 'library'} className={styles.group}>
        <button type="button" className={styles.groupHeader} aria-expanded={!collapsed.has(group.folder)}
          onClick={() => toggle(group.folder)} title={group.folder || '文档库'}>
          <span className={styles.chevron} data-open={!collapsed.has(group.folder)} aria-hidden="true">
            <svg viewBox="0 0 12 12" width="11" height="11" fill="none">
              <path d="M4.5 2.5 8 6l-3.5 3.5" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" />
            </svg>
          </span>
          <FolderOutlined />
          <span className={styles.groupLabel}>{group.label}</span>
          <b className={styles.groupCount}>{group.rows.length}</b>
        </button>
        <div className={styles.groupBody} data-open={!collapsed.has(group.folder)}>
          <div className={styles.groupBodyInner}>
            <div className={styles.groupRows}>
              {group.rows.map((row) => <Dropdown key={row.key} trigger={['contextMenu']} menu={menu(row.path, { key: row.key })} overlayClassName={styles.contextMenu}>
                <button type="button" aria-current={row.key === active ? 'page' : undefined}
                  title={row.path || row.name} aria-label={row.name} disabled={busy} onClick={() => select(row.key)}>
                  {row.aliasOf ? <LinkOutlined /> : <FileMarkdownOutlined />}
                  <span>{row.name}</span>
                </button>
              </Dropdown>)}
            </div>
          </div>
        </div>
      </div>) : history.map((entry) => <Dropdown key={entry.path} trigger={['contextMenu']} menu={menu(entry.path, { history: true })} overlayClassName={styles.contextMenu}>
        <div className={styles.historyRow} role="button" tabIndex={0} title={entry.path} data-active={entry.path === activePath || undefined} aria-disabled={busy || undefined}
          onClick={() => { if (!busy) openPath(entry.path); }}
          onKeyDown={(event) => {
            if (!busy && (event.key === 'Enter' || event.key === ' ')) { event.preventDefault(); openPath(entry.path); }
          }}>
          <FileMarkdownOutlined />
          <span className={styles.historyName}>{entry.name}</span>
          <SmartTime className={styles.historyTime} value={entry.openedAt} />
          <span className={styles.historyFolder}>{folderName(folderOf(entry.path))}</span>
        </div>
      </Dropdown>)}
      {view === 'library' && result.more && <button type="button" onClick={() => setLimit((n) => n + 40)}>显示更多文档</button>}
      {view === 'library' && !query && groups.length === 0 && !error && (
        <div className={styles.emptyLibrary}>
          <span className={styles.emptyPrism} aria-hidden="true">
            <svg viewBox="0 0 24 24" width="16" height="16" fill="none">
              <path d="M12 3 20 8v8l-8 5-8-5V8l8-5Z" stroke="currentColor" strokeWidth="1.5" strokeLinejoin="round" />
              <path d="M12 3v18M4 8l8 5 8-5" stroke="currentColor" strokeWidth="1.2" opacity=".6" />
            </svg>
          </span>
          <strong>文档库空置</strong>
          <p>从右侧视觉模板开始，或新建空白笔记。</p>
          <div className={styles.emptyActions}>
            <button type="button" className={styles.emptyPrimary} disabled={busy} onClick={create}>
              <FileAddOutlined />新建空白文档
            </button>
            <button type="button" className={styles.emptySecondary} disabled={busy} onClick={open}>
              <FolderOpenOutlined />打开本地文件
            </button>
          </div>
        </div>
      )}
      {view === 'library' && query && !result.rows.length && <small>没有匹配的文档</small>}
      {view === 'history' && !history.length && <small>{query ? '没有匹配的历史' : '还没有打开记录'}</small>}
      {error && <small role="alert">{error}</small>}
    </div>
  </nav>;
}
