import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { Input, Popconfirm, Select, Tag } from 'antd';
import { DeleteOutlined, GlobalOutlined, ExportOutlined, PlusOutlined, ReloadOutlined } from '@ant-design/icons';
import AppButton from '@/components/ui/AppButton';
import SettingStatusTag from '@/components/ui/SettingStatusTag';
import { useBrowserFloat } from '@/features/browser-float/browser-float-context';
import { deleteBrowserSession, readBrowserSessions, type BrowserSessionSummary, type BrowserSurfaceScope } from '@/features/account-browser/browser-view-client';
import { browserViewErrorMessage } from '@/features/account-browser/browser-view-errors';
import styles from './browser-sessions.module.css';

const POLL_MS = 4000;

function randomInstance() {
  try {
    if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') return crypto.randomUUID();
  } catch (_error) {
    // fall through
  }
  return `i${Math.random().toString(16).slice(2)}${Date.now().toString(16)}`.slice(0, 32);
}

function sessionScope(session: BrowserSessionSummary): BrowserSurfaceScope {
  if (session.kind === 'account' && session.provider && session.accountRef) {
    return { scope: 'account', provider: session.provider, accountRef: session.accountRef };
  }
  if (session.kind === 'job' && (session.authJob || session.id)) {
    return { scope: 'job', authJob: session.authJob || session.id };
  }
  return session.id
    ? { scope: 'task', instance: session.id }
    : { scope: 'task' };
}

function openPath(session: BrowserSessionSummary) {
  const query = new URLSearchParams();
  if (session.kind === 'account' && session.provider && session.accountRef) {
    query.set('provider', session.provider);
    query.set('accountRef', session.accountRef);
  } else if (session.kind === 'job' && (session.authJob || session.id)) {
    query.set('scope', 'job');
    query.set('authJob', session.authJob || session.id);
  } else if (session.id) {
    query.set('scope', 'task');
    query.set('instance', session.id);
  }
  const suffix = query.toString();
  return suffix ? `/browser?${suffix}` : '/browser';
}

function sessionKey(session: BrowserSessionSummary) {
  return `${session.kind}:${session.id || 'default'}`;
}

function kindLabel(kind: BrowserSessionSummary['kind']) {
  if (kind === 'job') return '授权任务';
  if (kind === 'account') return '账号资料';
  return '独立资料';
}

export default function BrowserSessionsPage() {
  const navigate = useNavigate();
  const browserFloat = useBrowserFloat();
  const [sessions, setSessions] = useState<BrowserSessionSummary[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [query, setQuery] = useState('');
  const [kind, setKind] = useState('');
  const [deleting, setDeleting] = useState('');
  const inFlight = useRef<AbortController | null>(null);

  const load = useCallback(async (manual = false) => {
    if (inFlight.current) return;
    if (manual) setLoading(true);
    const controller = new AbortController();
    inFlight.current = controller;
    try {
      const rows = await readBrowserSessions(controller.signal);
      if (controller.signal.aborted) return;
      setSessions(rows);
      setError('');
    } catch (_error) {
      if (!controller.signal.aborted) {
        setSessions([]);
        setError('暂时无法读取浏览器会话，请刷新重试');
      }
    } finally {
      if (inFlight.current === controller) {
        inFlight.current = null;
        setLoading(false);
      }
    }
  }, []);

  useEffect(() => {
    void load();
    const timer = window.setInterval(() => { if (!document.hidden) void load(); }, POLL_MS);
    const onVisible = () => { if (!document.hidden) void load(); };
    document.addEventListener('visibilitychange', onVisible);
    return () => {
      inFlight.current?.abort();
      inFlight.current = null;
      window.clearInterval(timer);
      document.removeEventListener('visibilitychange', onVisible);
    };
  }, [load]);

  const filtered = useMemo(() => {
    const needle = query.trim().toLowerCase();
    return sessions
      .filter((session) => !kind || session.kind === kind)
      .filter((session) => !needle || [
        session.title, session.lastUrl, session.provider, session.accountRef, session.authJob,
        session.browser, session.locale, session.timezone,
      ].join(' ').toLowerCase().includes(needle));
  }, [sessions, query, kind]);

  const createSession = () => {
    const scope: BrowserSurfaceScope = { scope: 'task', instance: randomInstance() };
    if (browserFloat) {
      browserFloat.open(scope);
      return;
    }
    navigate(`/browser?scope=task&instance=${encodeURIComponent(scope.instance!)}`);
  };

  const openFloat = (session: BrowserSessionSummary) => {
    if (browserFloat) {
      browserFloat.open(sessionScope(session));
      return;
    }
    navigate(openPath(session));
  };

  const removeSession = async (session: BrowserSessionSummary) => {
    const key = sessionKey(session);
    setDeleting(key);
    setError('');
    try {
      await deleteBrowserSession(session.kind, session.id || '');
      setSessions((rows) => rows.filter((row) => sessionKey(row) !== key));
    } catch (failure) {
      setError(browserViewErrorMessage(failure));
    } finally {
      setDeleting('');
    }
  };

  const detach = (session: BrowserSessionSummary) => {
    const query = new URLSearchParams({ auto: '1' });
    const scope = sessionScope(session);
    if (scope.scope) query.set('scope', scope.scope);
    if (scope.provider) query.set('provider', scope.provider);
    if (scope.accountRef) query.set('accountRef', scope.accountRef);
    if (scope.authJob) query.set('authJob', scope.authJob);
    if (scope.instance) query.set('instance', scope.instance);
    const popup = window.open(`/ui/browser-window?${query.toString()}`, `aih-browser-window-${session.id || 'default'}`, 'popup=yes,width=1100,height=800');
    if (!popup) setError('浏览器拦截了新窗口，请允许弹窗后重试');
  };

  return (
    <main className={styles.page}>
      <header className={styles.head}>
        <div className={styles.titleBlock}>
          <span className={styles.eyebrow}>AIH // FINGERPRINT BROWSER</span>
          <h1>指纹浏览器</h1>
          <p>每个会话是独立的浏览器资料与指纹；打开后只渲染网页视口，原生浏览器在 Server 上可见运行。</p>
        </div>
        <div className={styles.metrics} aria-label="浏览器会话统计">
          <span className={styles.metric}>会话 {sessions.length}</span>
          <span className={styles.metric}>运行中 {sessions.filter((session) => session.running).length}</span>
        </div>
        <div className={styles.controls}>
          <Input.Search
            aria-label="搜索浏览器会话"
            placeholder="搜索会话、站点、指纹"
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            allowClear
          />
          <Select
            aria-label="筛选会话类型"
            value={kind}
            onChange={setKind}
            options={[
              { value: '', label: '全部类型' },
              { value: 'task', label: '独立资料' },
              { value: 'job', label: '授权任务' },
              { value: 'account', label: '账号资料' },
            ]}
          />
          <AppButton icon={<ReloadOutlined />} loading={loading} onClick={() => { void load(true); }}>
            刷新
          </AppButton>
          <AppButton type="primary" icon={<PlusOutlined />} onClick={createSession}>
            新建浏览器会话
          </AppButton>
        </div>
      </header>

      {error ? <span className={styles.inlineError} role="status">{error}</span> : null}

      <section className={styles.grid} aria-label="浏览器会话">
        {filtered.length === 0 && !error ? (
          <div className={styles.empty}>
            {loading ? '正在读取会话…' : sessions.length ? '没有匹配的会话' : '还没有浏览器会话，点击“新建浏览器会话”开始'}
          </div>
        ) : null}
        {filtered.map((session) => (
          <article
            key={sessionKey(session)}
            className={`${styles.card} ${session.running ? styles.cardRunning : styles.cardIdle}`}
            onClick={() => navigate(openPath(session))}
          >
            <div className={styles.preview}>
              {session.preview ? (
                <img
                  className={styles.previewImage}
                  src={`data:image/jpeg;base64,${session.preview}`}
                  alt=""
                  loading="lazy"
                />
              ) : (
                <span className={styles.previewEmpty}>
                  <GlobalOutlined aria-hidden="true" />
                  {session.running ? '正在连接画面' : '休眠中'}
                </span>
              )}
            </div>
            <div className={styles.cardHead}>
              <div className={styles.cardTitleBlock}>
                <span className={styles.cardTitle}>{session.title}</span>
                <span className={styles.cardMeta}>
                  {kindLabel(session.kind)}
                  {session.browser ? ` · ${session.browser}` : ''}
                  {session.browserVersion ? ` ${String(session.browserVersion).split('.')[0]}` : ''}
                </span>
              </div>
              <SettingStatusTag
                status={session.running ? 'applied' : 'unset'}
                label={session.running ? '运行中' : '已休眠'}
                compact
              />
            </div>
            <p className={styles.cardUrl} title={session.lastUrl || ''}>
              {session.lastUrl || '尚未打开页面'}
            </p>
            <div className={styles.tags}>
              {session.locale ? <Tag>{session.locale}</Tag> : null}
              {session.timezone ? <Tag>{session.timezone}</Tag> : null}
              {session.hardwareConcurrency ? <Tag>{session.hardwareConcurrency} 核</Tag> : null}
              {session.proxyLabel || session.proxySelector ? <Tag>{session.proxyLabel || session.proxySelector}</Tag> : null}
            </div>
            <div className={styles.cardActions} onClick={(event) => event.stopPropagation()}>
              <AppButton size="small" type="primary" onClick={() => navigate(openPath(session))}>打开</AppButton>
              <AppButton size="small" icon={<GlobalOutlined />} onClick={() => openFloat(session)}>浮窗</AppButton>
              <AppButton size="small" icon={<ExportOutlined />} onClick={() => detach(session)}>分离</AppButton>
              <Popconfirm
                title={session.running ? '关闭并删除这个会话？' : '删除这个会话？'}
                description={session.kind === 'account'
                  ? '该账号的浏览器 Cookie、指纹与页面记录会被删除，账号本身不受影响。'
                  : '浏览器 Cookie、指纹与页面记录会被一并删除。'}
                okText="删除"
                cancelText="取消"
                okButtonProps={{ danger: true }}
                onConfirm={() => removeSession(session)}
              >
                <AppButton
                  size="small"
                  danger
                  disableDebounce
                  icon={<DeleteOutlined />}
                  loading={deleting === sessionKey(session)}
                  onClick={(event) => event.stopPropagation()}
                >
                  释放
                </AppButton>
              </Popconfirm>
            </div>
          </article>
        ))}
      </section>
    </main>
  );
}
