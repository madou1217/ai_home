import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { Input, Popconfirm, Select, Space, Tag } from 'antd';
import { BlockOutlined, DeleteOutlined, DesktopOutlined, ExportOutlined, GlobalOutlined, PlusOutlined, ReloadOutlined } from '@ant-design/icons';
import AppButton from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import PageScaffold from '@/components/ui/PageScaffold';
import SettingStatusTag from '@/components/ui/SettingStatusTag';
import HudStateView from '@/components/hud/HudStateView';
import HudSkeleton from '@/components/ui/HudSkeleton';
import { useBrowserFloat } from '@/features/browser-float/browser-float-context';
import { useActiveDeviceScope } from '@/hooks/use-device-operation-scope';
import { useFlipReorder } from '@/hooks/use-flip-reorder';
import { readRouteSnapshot, writeRouteSnapshot } from '@/services/route-data-cache';
import { deleteBrowserSession, readBrowserSessions, type BrowserSessionSummary, type BrowserSurfaceScope } from '@/features/account-browser/browser-view-client';
import { browserViewErrorMessage } from '@/features/account-browser/browser-view-errors';
import styles from './browser-sessions.module.css';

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
  const deviceScope = useActiveDeviceScope();
  const initialSessions = useRef<BrowserSessionSummary[] | undefined>(
    readRouteSnapshot<BrowserSessionSummary[]>(deviceScope, 'browser-sessions')
  ).current;
  const [sessions, setSessions] = useState<BrowserSessionSummary[]>(() => initialSessions ?? []);
  const [initialLoading, setInitialLoading] = useState(() => !initialSessions);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState('');
  const [query, setQuery] = useState('');
  const [kind, setKind] = useState('');
  const [deleting, setDeleting] = useState('');
  const inFlight = useRef<AbortController | null>(null);
  const hasLoadedOnceRef = useRef(Boolean(initialSessions));
  const sessionsRef = useRef<BrowserSessionSummary[]>(initialSessions ?? []);
  sessionsRef.current = sessions;

  const load = useCallback(async (manual = false) => {
    if (inFlight.current) return;
    if (manual) setRefreshing(true);
    const controller = new AbortController();
    inFlight.current = controller;
    try {
      const rows = await readBrowserSessions(controller.signal);
      if (controller.signal.aborted) return;
      hasLoadedOnceRef.current = true;
      setSessions((prev) => {
        if (prev.length !== rows.length) return rows;
        let changed = false;
        const merged = rows.map((row, index) => {
          const old = prev[index];
          if (old && JSON.stringify(old) === JSON.stringify(row)) return old;
          changed = true;
          return row;
        });
        return changed ? merged : prev;
      });
      writeRouteSnapshot(deviceScope, 'browser-sessions', rows);
      setError('');
    } catch (_error) {
      if (!controller.signal.aborted) {
        if (!hasLoadedOnceRef.current) {
          setSessions([]);
          setError('暂时无法读取浏览器会话，请刷新重试');
        } else {
          setError(
            sessionsRef.current.length > 0
              ? '状态同步暂时受阻，当前保持上次快照，可重试刷新'
              : '暂时无法读取浏览器会话，请刷新重试'
          );
        }
      }
    } finally {
      if (inFlight.current === controller) {
        inFlight.current = null;
        setInitialLoading(false);
        setRefreshing(false);
      }
    }
  }, [deviceScope]);

  // 禁止 setInterval 轮询 API：只在挂载、窗口重新可见或窗口重新聚焦时同步快照，且复用未变化行的引用避免闪烁。
  useEffect(() => {
    void load();
    const onActive = () => { if (!document.hidden) void load(); };
    document.addEventListener('visibilitychange', onActive);
    window.addEventListener('focus', onActive);
    return () => {
      inFlight.current?.abort();
      inFlight.current = null;
      document.removeEventListener('visibilitychange', onActive);
      window.removeEventListener('focus', onActive);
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

  const flipSignature = filtered.map((session) => sessionKey(session)).join('\n');
  const gridRef = useFlipReorder<HTMLElement>(flipSignature);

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

  const runningCount = sessions.filter((session) => session.running).length;

  return (
    <PageScaffold
      ghost
      code="BROWSER"
      title="指纹浏览器"
      subTitle="每个会话是独立的浏览器资料与指纹；打开后只渲染网页视口，原生浏览器在 Server 上可见运行。"
      extra={(
        <Space size={8} wrap>
          <AppButton icon={<ReloadOutlined />} loading={refreshing} onClick={() => { void load(true); }}>
            刷新
          </AppButton>
          <AppButton type="primary" icon={<PlusOutlined />} onClick={createSession}>
            新建浏览器会话
          </AppButton>
        </Space>
      )}
    >
      <section className={`${styles.toolbar} hud-panel hud-panel--sm`} aria-label="浏览器会话筛选">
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
        </div>
        <div className={styles.metrics} aria-label="浏览器会话统计">
          <span className={styles.metric}>会话 <strong>{sessions.length}</strong></span>
          <span className={styles.metric}>
            运行中 <strong className={runningCount > 0 ? styles.metricLive : undefined}>{runningCount}</strong>
          </span>
        </div>
      </section>

      {error ? (
        <InlineNote
          tone="error"
          className={styles.inlineError}
          action={<AppButton size="small" onClick={() => { void load(true); }}>重试</AppButton>}
        >
          {error}
        </InlineNote>
      ) : null}

      {initialLoading && filtered.length === 0 && !error ? (
        <HudSkeleton variant="session-cards" count={6} label="正在读取浏览器会话" />
      ) : (
      <section ref={gridRef} className={styles.grid} aria-label="浏览器会话">
        {filtered.length === 0 && !error ? (
          <div className={`${styles.empty} hud-panel hud-panel--sm`}>
            <HudStateView
              compact
              variant="empty"
              code={sessions.length ? 'NO_MATCH' : 'NO_SESSIONS'}
              title={sessions.length ? '没有匹配的会话' : '还没有浏览器会话'}
              description={sessions.length ? '调整关键词或会话类型筛选后重试。' : '点击右上角“新建浏览器会话”创建独立的指纹资料。'}
              extra={sessions.length ? (
                <AppButton onClick={() => { setQuery(''); setKind(''); }}>重置筛选</AppButton>
              ) : (
                <AppButton type="primary" icon={<PlusOutlined />} onClick={createSession}>新建浏览器会话</AppButton>
              )}
            />
          </div>
        ) : null}
        {filtered.map((session) => (
          <article
            key={sessionKey(session)}
            data-flip-key={sessionKey(session)}
            className={`${styles.card} hud-panel hud-panel--sm ${session.running ? styles.cardRunning : styles.cardIdle}`}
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
                <span className={styles.cardTitle} title={session.title}>{session.title}</span>
                <span className={styles.cardMeta} title={session.browser || ''}>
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
              <AppButton size="small" type="primary" icon={<DesktopOutlined />} onClick={() => navigate(openPath(session))}>打开</AppButton>
              <AppButton size="small" icon={<BlockOutlined />} onClick={() => openFloat(session)}>浮窗</AppButton>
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
      )}
    </PageScaffold>
  );
}
