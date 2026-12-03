import { useEffect, useId, useRef, useState } from 'react';
import { AppstoreOutlined } from '@ant-design/icons';
import { resolveActiveTransportTarget, subscribeTransportTargetChange } from '@/services/webui-auth-transport';
import markdownLauncher, { type MarkdownLauncherApp, type MarkdownLauncherServices } from './markdown-launcher';
import styles from './MarkdownTools.module.css';

function errorMessage(error: unknown, fallback: string) {
  if (error instanceof Error && error.message) return error.message;
  return typeof error === 'string' && error ? error : fallback;
}

function LauncherDialog({ services, close }: { services: MarkdownLauncherServices; close: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  const [query, setQuery] = useState('');
  const [apps, setApps] = useState<MarkdownLauncherApp[]>([]);
  const [loading, setLoading] = useState(true);
  const [searchError, setSearchError] = useState('');
  const [actionError, setActionError] = useState('');
  const [attempt, setAttempt] = useState(0);
  const [opening, setOpening] = useState('');
  const [showing, setShowing] = useState(false);
  const live = useRef(false);
  useEffect(() => {
    const element = dialog.current;
    element?.showModal();
    live.current = true;
    return () => { live.current = false; element?.close(); };
  }, []);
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

  async function open(app: MarkdownLauncherApp) {
    if (opening) return;
    setOpening(app.id); setActionError('');
    try { await services.open(app.id); if (live.current) close(); }
    catch (error) { if (live.current) setActionError(errorMessage(error, '无法打开 ' + app.name)); }
    finally { if (live.current) setOpening(''); }
  }
  async function showDesktop() {
    setShowing(true); setActionError('');
    try { await services.show(); }
    catch (error) { if (live.current) setActionError(errorMessage(error, '桌面启动器无法打开')); }
    finally { if (live.current) setShowing(false); }
  }

  return <dialog ref={dialog} className={styles.dialog} aria-labelledby={titleId} onCancel={close}>
    <header><h2 id={titleId}>启动器</h2><button type="button" onClick={close}>关闭</button></header>
    <div className={styles.filters}><input type="search" autoFocus maxLength={256} aria-label="搜索应用" placeholder="搜索应用" value={query}
      onChange={(event) => setQuery(event.target.value)} /></div>
    <div className={styles.results} aria-label="应用列表" aria-busy={loading}>
      {apps.map((app) => <button key={app.id} type="button" className={styles.clip} disabled={Boolean(opening)} onClick={() => void open(app)}>
        <span className={styles.description}>{app.name}</span><span className={styles.insert}>{opening === app.id ? '打开中…' : '打开'}</span>
      </button>)}
      {loading && <p className={styles.status} role="status">正在读取应用…</p>}
      {!loading && !searchError && !apps.length && <p className={styles.status} role="status">没有找到应用</p>}
    </div>
    {searchError && <p className={styles.error} role="alert">{searchError} <button type="button" onClick={() => setAttempt(n => n + 1)}>重试</button></p>}
    {actionError && <p className={styles.error} role="alert">{actionError}</p>}
    <div className={styles.actions}><button type="button" disabled={showing} onClick={() => void showDesktop()}>{showing ? '正在调起桌面面板…' : '打开桌面启动器'}</button></div>
  </dialog>;
}

export default function MarkdownLauncher({ services = markdownLauncher }: { services?: MarkdownLauncherServices }) {
  const [open, setOpen] = useState(false);
  useEffect(() => {
    if (!open || services !== markdownLauncher) return;
    const scope = resolveActiveTransportTarget().scopeKey;
    return subscribeTransportTargetChange(() => {
      if (scope !== resolveActiveTransportTarget().scopeKey) setOpen(false);
    });
  }, [open, services]);
  return <div className={styles.tools}>
    <button type="button" onClick={() => setOpen(true)}><AppstoreOutlined /> 启动器</button>
    {open && <LauncherDialog services={services} close={() => setOpen(false)} />}
  </div>;
}
