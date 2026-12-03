import { useEffect, useRef, useState } from 'react';
import { AppstoreOutlined, DesktopOutlined, EnterOutlined, LoadingOutlined, ReloadOutlined, SearchOutlined } from '@ant-design/icons';
import { resolveActiveTransportTarget, subscribeTransportTargetChange } from '@/services/webui-auth-transport';
import markdownLauncher, { type MarkdownLauncherApp, type MarkdownLauncherServices } from './markdown-launcher';
import { MarkdownToolDialog } from './MarkdownTools';
import styles from './MarkdownTools.module.css';

function errorMessage(error: unknown, fallback: string) {
  if (error instanceof Error && error.message) return error.message;
  return typeof error === 'string' && error ? error : fallback;
}

function LauncherDialog({ services, close, trigger }: { services: MarkdownLauncherServices; close: () => void; trigger: HTMLButtonElement | null }) {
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
    live.current = true;
    return () => { live.current = false; };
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

  async function open(app: MarkdownLauncherApp, dismiss: () => void) {
    if (opening) return;
    setOpening(app.id); setActionError('');
    try { await services.open(app.id); if (live.current) dismiss(); }
    catch (error) { if (live.current) setActionError(errorMessage(error, '无法打开 ' + app.name)); }
    finally { if (live.current) setOpening(''); }
  }
  async function showDesktop() {
    setShowing(true); setActionError('');
    try { await services.show(); }
    catch (error) { if (live.current) setActionError(errorMessage(error, '桌面启动器无法打开')); }
    finally { if (live.current) setShowing(false); }
  }

  return <MarkdownToolDialog title="启动器" icon={<AppstoreOutlined aria-hidden="true" />} onDismiss={close} trigger={trigger}>
    {(dismiss) => <>
      <div className={styles.filters}><label className={styles.searchInput}><SearchOutlined aria-hidden="true" />
        <input type="search" data-md-initial="" maxLength={256} aria-label="搜索应用" placeholder="搜索应用" value={query}
          onChange={(event) => setQuery(event.target.value)} />
      </label></div>
      <div className={styles.results} role="group" aria-label="应用列表" aria-busy={loading}>
        {apps.map((app) => <button key={app.id} type="button" data-md-result="" className={styles.clip} disabled={Boolean(opening)} onClick={() => void open(app, dismiss)}>
          <span className={styles.resultMark} aria-hidden="true"><AppstoreOutlined aria-hidden="true" /></span>
          <span className={styles.description}><span>{app.name}</span></span>
          <span className={styles.insert} aria-label={opening === app.id ? '打开中' : '打开'}>{opening === app.id ? <LoadingOutlined aria-hidden="true" /> : <EnterOutlined aria-hidden="true" />}</span>
        </button>)}
        {loading && <p className={styles.status} role="status"><LoadingOutlined aria-hidden="true" />正在读取应用…</p>}
        {!loading && !searchError && !apps.length && <p className={styles.status} role="status"><SearchOutlined aria-hidden="true" />没有找到应用</p>}
      </div>
      {searchError && <p className={styles.error} role="alert">{searchError} <button className={styles.secondary} type="button" onClick={() => setAttempt(n => n + 1)}><ReloadOutlined aria-hidden="true" />重试</button></p>}
      {actionError && <p className={styles.error} role="alert">{actionError}</p>}
      <footer className={styles.actions}><button className={styles.secondary} type="button" disabled={showing} onClick={() => void showDesktop()}>
        {showing ? <LoadingOutlined aria-hidden="true" /> : <DesktopOutlined aria-hidden="true" />}{showing ? '正在调起桌面面板…' : '打开桌面启动器'}
      </button>{apps.length > 0 && <span className={styles.keyHint}><kbd>↑</kbd><kbd>↓</kbd>选择 <kbd>↵</kbd>打开</span>}</footer>
    </>}
  </MarkdownToolDialog>;
}

export default function MarkdownLauncher({ services = markdownLauncher }: { services?: MarkdownLauncherServices }) {
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (!open || services !== markdownLauncher) return;
    const scope = resolveActiveTransportTarget().scopeKey;
    return subscribeTransportTargetChange(() => {
      if (scope !== resolveActiveTransportTarget().scopeKey) setOpen(false);
    });
  }, [open, services]);
  return <div className={styles.tools} data-md-launcher="">
    <button type="button" className={styles.tool} ref={trigger} aria-haspopup="dialog" aria-expanded={open} onClick={() => setOpen(true)}><AppstoreOutlined aria-hidden="true" className={styles.toolIcon} /><span>启动器</span></button>
    {open && <LauncherDialog services={services} close={() => setOpen(false)} trigger={trigger.current} />}
  </div>;
}
