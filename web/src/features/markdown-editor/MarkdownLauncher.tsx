import { useEffect, useState } from 'react';
import { AppstoreOutlined, EnterOutlined, LoadingOutlined, ReloadOutlined, SearchOutlined } from '@ant-design/icons';
import type { MarkdownLauncherApp, MarkdownLauncherServices } from './markdown-launcher';
import MarkdownToolDialog from './MarkdownToolDialog';
import styles from './MarkdownTools.module.css';

function applicationLink(app: MarkdownLauncherApp) {
  const label = app.name.replace(/[\\[\]_*`<>]/g, '\\$&');
  const id = encodeURIComponent(app.id).replace(/\(/g, '%28').replace(/\)/g, '%29');
  return '[' + label + '](app:///' + id + ')';
}

function errorMessage(error: unknown, fallback: string) {
  if (error instanceof Error && error.message) return error.message;
  return typeof error === 'string' && error ? error : fallback;
}

export default function ApplicationReferencePicker({ services, initialQuery, insert, close, trigger }: {
  services: MarkdownLauncherServices; initialQuery: string; insert: (markdown: string) => void;
  close: () => void; trigger: HTMLButtonElement | null;
}) {
  const [query, setQuery] = useState(initialQuery);
  const [apps, setApps] = useState<MarkdownLauncherApp[]>([]);
  const [loading, setLoading] = useState(true);
  const [searchError, setSearchError] = useState('');
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    setLoading(true); setSearchError(''); setApps([]);
    const timer = window.setTimeout(() => {
      services.search(query, controller.signal).then((items) => {
        if (!controller.signal.aborted) setApps(items);
      }).catch((error) => {
        if (!controller.signal.aborted) setSearchError(errorMessage(error, '无法读取应用列表'));
      }).finally(() => { if (!controller.signal.aborted) setLoading(false); });
    }, query ? 150 : 0);
    return () => { window.clearTimeout(timer); controller.abort(); };
  }, [services, query, attempt]);

  return <MarkdownToolDialog title="引用本机应用" icon={<AppstoreOutlined aria-hidden="true" />} onDismiss={close} trigger={trigger}>
    {(dismiss) => <>
      <div className={styles.filters}><label className={styles.searchInput}><SearchOutlined aria-hidden="true" />
        <input type="search" data-md-initial="" maxLength={256} aria-label="搜索应用" placeholder="搜索应用" value={query}
          onChange={(event) => setQuery(event.target.value)} />
      </label></div>
      <div className={styles.results} role="group" aria-label="应用列表" aria-busy={loading}>
        {apps.map((app) => <button key={app.id} type="button" data-md-result="" className={styles.clip} onClick={() => { if (dismiss()) insert(applicationLink(app)); }}>
          <span className={styles.resultMark} aria-hidden="true"><AppstoreOutlined aria-hidden="true" /></span>
          <span className={styles.description}><span>{app.name}</span></span>
          <span className={styles.insert} aria-label="插入应用链接"><EnterOutlined aria-hidden="true" /></span>
        </button>)}
        {loading && <p className={styles.status} role="status"><LoadingOutlined aria-hidden="true" />正在读取应用…</p>}
        {!loading && !searchError && !apps.length && <p className={styles.status} role="status"><SearchOutlined aria-hidden="true" />没有找到应用</p>}
      </div>
      {searchError && <p className={styles.error} role="alert">{searchError} <button className={styles.secondary} type="button" onClick={() => setAttempt(n => n + 1)}><ReloadOutlined aria-hidden="true" />重试</button></p>}
      <footer className={styles.actions}><span className={styles.keyHint}><kbd>↑</kbd><kbd>↓</kbd>选择 <kbd>↵</kbd>插入</span></footer>
    </>}
  </MarkdownToolDialog>;
}
