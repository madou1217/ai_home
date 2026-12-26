import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { Input, Select, Space } from 'antd';
import { ReloadOutlined } from '@ant-design/icons';
import AnimatedValue from '@/components/ui/AnimatedValue';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import PageScaffold from '@/components/ui/PageScaffold';
import SettingStatusTag from '@/components/ui/SettingStatusTag';
import HudStateView from '@/components/hud/HudStateView';
import { useOpenSessionTerminal } from '@/features/web-terminal/use-open-session-terminal';
import { useDeviceOperationScope, useActiveDeviceScope } from '@/hooks/use-device-operation-scope';
import { useFlipReorder } from '@/hooks/use-flip-reorder';
import { globalSessionsAPI } from '@/services/api';
import { readRouteSnapshot, writeRouteSnapshot } from '@/services/route-data-cache';
import SessionWindowCard, { type SessionUpdateSignal } from './SessionWindowCard';
import WindowConversation from './WindowConversation';
import {
  compareSessionItems,
  isLiveWindow,
  matchesWindow,
  sessionPreviewSignature,
  toItem,
  type SessionItem,
  type SessionState,
} from './session-window';
import './SessionWindows.css';

const POLL_MS = 4000;

interface SessionSnapshot {
  state: SessionState;
  title: string;
  lastActive: number;
  previewSig: string;
  accountLabel: string;
  projectPath: string;
  nativeId: string;
  socket: string;
  terminalKey: string;
  protocolKey: string;
  protocolState: string;
  protocolLabel: string;
}

function prefersReducedMotion(): boolean {
  if (typeof window === 'undefined') return true;
  try {
    return window.matchMedia('(prefers-reduced-motion: reduce)').matches;
  } catch {
    return false;
  }
}

function formatSyncTime(ms: number): string {
  if (!ms) return '--:--:--';
  const date = new Date(ms);
  const pad = (value: number) => String(value).padStart(2, '0');
  return `${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`;
}

function snapshotOf(item: SessionItem): SessionSnapshot {
  return {
    state: item.state,
    title: item.title,
    lastActive: item.lastActive,
    previewSig: sessionPreviewSignature(item),
    accountLabel: item.accountLabel,
    projectPath: item.projectPath,
    nativeId: String(item.NativeID || ''),
    socket: String(item.Socket || ''),
    terminalKey: String(item.TerminalSessionKey || ''),
    protocolKey: String(item.Protocol?.targetKey || ''),
    protocolState: String(item.Protocol?.state || ''),
    protocolLabel: String(item.Protocol?.label || ''),
  };
}

function isSameSnapshot(prev: SessionSnapshot, next: SessionSnapshot): boolean {
  return prev.state === next.state
    && prev.title === next.title
    && prev.lastActive === next.lastActive
    && prev.previewSig === next.previewSig
    && prev.accountLabel === next.accountLabel
    && prev.projectPath === next.projectPath
    && prev.nativeId === next.nativeId
    && prev.socket === next.socket
    && prev.terminalKey === next.terminalKey
    && prev.protocolKey === next.protocolKey
    && prev.protocolState === next.protocolState
    && prev.protocolLabel === next.protocolLabel;
}

export default function SessionWindows({ focusSessionKey = '' }: { focusSessionKey?: string }) {
  const { isCurrent } = useDeviceOperationScope();
  const deviceScope = useActiveDeviceScope();
  const openTerminal = useOpenSessionTerminal();
  const initialCache = useRef<{ items: SessionItem[]; syncedAt: number } | undefined>(
    readRouteSnapshot<{ items: SessionItem[]; syncedAt: number }>(deviceScope, 'session-windows')
  ).current;
  const [items, setItems] = useState<SessionItem[]>(() => initialCache?.items ?? []);
  const [initialLoading, setInitialLoading] = useState(() => !initialCache);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState('');
  const [query, setQuery] = useState('');
  const [provider, setProvider] = useState('');
  const [opening, setOpening] = useState('');
  const [discussion, setDiscussion] = useState<SessionItem>();
  const [lastSyncedAt, setLastSyncedAt] = useState(() => initialCache?.syncedAt ?? 0);
  const [syncSeq, setSyncSeq] = useState(0);
  const [updateSignals, setUpdateSignals] = useState<Record<string, SessionUpdateSignal>>({});

  const inFlight = useRef<AbortController | null>(null);
  const itemsRef = useRef<SessionItem[]>(initialCache?.items ?? []);
  const hasLoadedOnceRef = useRef(Boolean(initialCache));
  const prevSnapshotsRef = useRef<Map<string, SessionSnapshot>>(
    new Map((initialCache?.items ?? []).map((item) => [item.key, snapshotOf(item)]))
  );
  const prevItemsMapRef = useRef<Map<string, SessionItem>>(
    new Map((initialCache?.items ?? []).map((item) => [item.key, item]))
  );
  const signalSeqRef = useRef(0);
  const didInitialRevealRef = useRef(false);
  const syncDotRef = useRef<HTMLElement | null>(null);

  itemsRef.current = items;

  const load = useCallback(async (manual = false) => {
    if (!isCurrent() || inFlight.current) return;
    if (manual) setRefreshing(true);
    const controller = new AbortController();
    inFlight.current = controller;
    try {
      const result = await globalSessionsAPI.list(controller.signal);
      if (!isCurrent() || controller.signal.aborted) return;
      if (!result?.ok || !Array.isArray(result.sessions)) throw new Error();
      const rawWindows = result.sessions.filter(isLiveWindow).map(toItem);

      const nextSnapshots = new Map<string, SessionSnapshot>();
      const nextItemsMap = new Map<string, SessionItem>();
      const mergedWindows: SessionItem[] = [];
      const changedSignals: Record<string, SessionUpdateSignal> = {};
      const activeKeys = new Set<string>();
      const isInitial = !hasLoadedOnceRef.current;

      for (const candidate of rawWindows) {
        activeKeys.add(candidate.key);
        const nextSnap = snapshotOf(candidate);
        const prevSnap = prevSnapshotsRef.current.get(candidate.key);
        const prevItem = prevItemsMapRef.current.get(candidate.key);
        nextSnapshots.set(candidate.key, nextSnap);

        if (prevSnap && prevItem && isSameSnapshot(prevSnap, nextSnap)) {
          mergedWindows.push(prevItem);
          nextItemsMap.set(candidate.key, prevItem);
          continue;
        }

        mergedWindows.push(candidate);
        nextItemsMap.set(candidate.key, candidate);

        if (!isInitial) {
          signalSeqRef.current += 1;
          const kind: SessionUpdateSignal['kind'] = !prevSnap
            ? 'new'
            : prevSnap.state !== nextSnap.state
              ? 'state'
              : 'stream';
          changedSignals[candidate.key] = { seq: signalSeqRef.current, kind };
        }
      }

      prevSnapshotsRef.current = nextSnapshots;
      prevItemsMapRef.current = nextItemsMap;
      hasLoadedOnceRef.current = true;

      const syncedAt = Date.now();
      setItems(mergedWindows);
      setProvider((value) => mergedWindows.some((item) => item.Provider === value) ? value : '');
      setLastSyncedAt(syncedAt);
      setSyncSeq((seq) => seq + 1);
      setError('');
      writeRouteSnapshot(deviceScope, 'session-windows', { items: mergedWindows, syncedAt });

      if (!isInitial) {
        setUpdateSignals((prev) => {
          const changedKeys = Object.keys(changedSignals);
          let needsPrune = false;
          for (const key of Object.keys(prev)) {
            if (!activeKeys.has(key)) {
              needsPrune = true;
              break;
            }
          }
          if (changedKeys.length === 0 && !needsPrune) return prev;
          const next: Record<string, SessionUpdateSignal> = {};
          for (const key of activeKeys) {
            if (changedSignals[key]) {
              next[key] = changedSignals[key];
            } else if (prev[key]) {
              next[key] = prev[key];
            }
          }
          return next;
        });
      }
    } catch {
      if (!controller.signal.aborted && isCurrent()) {
        if (!hasLoadedOnceRef.current) {
          setItems([]);
          setError('暂时无法确认窗口状态，请刷新重试');
        } else {
          setError(
            itemsRef.current.length > 0
              ? '状态同步暂时受阻，当前保持上次快照，可重试刷新'
              : '暂时无法确认窗口状态，请刷新重试'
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
  }, [deviceScope, isCurrent]);

  useEffect(() => {
    const onVisible = () => { if (!document.hidden) void load(); };
    void load();
    const timer = window.setInterval(onVisible, POLL_MS);
    document.addEventListener('visibilitychange', onVisible);
    return () => {
      inFlight.current?.abort();
      inFlight.current = null;
      window.clearInterval(timer);
      document.removeEventListener('visibilitychange', onVisible);
    };
  }, [load]);

  useEffect(() => {
    if (syncSeq <= 1 || prefersReducedMotion()) return;
    const dot = syncDotRef.current;
    if (!dot || typeof dot.animate !== 'function') return;
    const anim = dot.animate(
      [
        { transform: 'scale(1)', opacity: 0.55, boxShadow: '0 0 0 color-mix(in srgb, var(--color-accent) 0%, transparent)' },
        { transform: 'scale(1.45)', opacity: 1, boxShadow: '0 0 8px color-mix(in srgb, var(--color-accent) 75%, transparent)', offset: 0.4 },
        { transform: 'scale(1)', opacity: 0.72, boxShadow: '0 0 0 color-mix(in srgb, var(--color-accent) 0%, transparent)' },
      ],
      { duration: 680, easing: 'cubic-bezier(0.22, 1, 0.36, 1)' }
    );
    return () => anim.cancel();
  }, [syncSeq]);

  const filtered = useMemo(() => {
    const needle = query.trim().toLowerCase();
    return items.filter((item) => !provider || item.Provider === provider)
      .filter((item) => !needle || [
        item.title, item.Name, item.NativeID, item.Provider, item.projectPath, item.accountLabel,
        item.AccountRef, item.latestMessage, item.preview.map((entry) => entry.Text).join(' '),
      ].join(' ').toLowerCase().includes(needle))
      .sort((a, b) => compareSessionItems(a, b, focusSessionKey));
  }, [items, provider, query, focusSessionKey]);

  const flipSignature = filtered.map((item) => item.key).join('\n');
  const gridRef = useFlipReorder<HTMLElement>(flipSignature);

  useLayoutEffect(() => {
    if (didInitialRevealRef.current || filtered.length === 0) return;
    didInitialRevealRef.current = true;
    if (prefersReducedMotion()) return;
    const grid = gridRef.current;
    if (!grid) return;
    const cards = Array.from(grid.querySelectorAll<HTMLElement>('.session-card')).slice(0, 10);
    const animations: Animation[] = [];
    cards.forEach((card, index) => {
      if (typeof card.animate !== 'function') return;
      animations.push(card.animate(
        [
          { opacity: 0.01, transform: 'translate3d(0, 8px, 0)' },
          { opacity: 1, transform: 'translate3d(0, 0, 0)' },
        ],
        {
          duration: 240,
          delay: index * 26,
          easing: 'cubic-bezier(0.22, 1, 0.36, 1)',
          fill: 'backwards',
        }
      ));
    });
    return () => {
      for (const animation of animations) animation.cancel();
    };
  }, [filtered.length, gridRef]);

  const providers = [...new Set(items.map((item) => item.Provider).filter(Boolean))].sort();
  const workingCount = items.filter((item) => item.state === 'working').length;
  const waitingCount = items.filter((item) => item.state === 'waiting').length;
  const warningCount = items.filter((item) => item.state === 'failed' || item.state === 'interrupted').length;
  const focusMissing = focusSessionKey && !items.some((item) => matchesWindow(item, focusSessionKey));
  const currentWindow = discussion && items.find((item) => item.key === discussion.key);

  const open = useCallback(async (key: string) => {
    if (!isCurrent()) return;
    setOpening(key);
    try {
      if (!await openTerminal(key) && isCurrent()) void load();
    } finally {
      setOpening((current) => current === key ? '' : current);
    }
  }, [isCurrent, load, openTerminal]);

  return (
    <PageScaffold
      ghost
      code="WINDOWS"
      className="session-list-page"
      title="会话窗口"
      subTitle="只显示当前设备上仍在运行的会话。支持原生协议的窗口可直接协议介入，tmux 窗口可打开终端。"
      extra={(
        <Space size={8} wrap>
          <SettingStatusTag
            status={workingCount > 0 ? 'applied' : 'unset'}
            label={`运行中 ${workingCount}`}
            compact
            live={workingCount > 0 ? 'auto' : 'off'}
          />
          <SettingStatusTag
            status={waitingCount > 0 ? 'dirty' : 'unset'}
            label={`等待输入 ${waitingCount}`}
            compact
            live="off"
          />
          {warningCount > 0 && (
            <SettingStatusTag status="error" label={`异常 ${warningCount}`} compact live="off" />
          )}
          <Button icon={<ReloadOutlined />} loading={refreshing} onClick={() => void load(true)}>
            刷新
          </Button>
        </Space>
      )}
    >
      <section className="session-list-toolbar hud-panel hud-panel--sm" aria-label="会话窗口筛选">
        <div className="session-list-controls">
          <Input.Search
            aria-label="搜索窗口"
            placeholder="搜索窗口、项目、账号或实时内容"
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            allowClear
          />
          <Select
            aria-label="筛选工具"
            value={provider}
            onChange={setProvider}
            options={[{ value: '', label: '全部工具' }, ...providers.map((value) => ({ value, label: value }))]}
          />
        </div>
        <div className="session-list-metrics" aria-label="窗口统计">
          <span className="session-list-metric">窗口 <strong><AnimatedValue>{items.length}</AnimatedValue></strong></span>
          <span className="session-list-metric"><i className="status-dot status-dot--working" />运行中 <strong><AnimatedValue>{workingCount}</AnimatedValue></strong></span>
          <span className="session-list-metric"><i className="status-dot status-dot--waiting" />等待输入 <strong><AnimatedValue>{waitingCount}</AnimatedValue></strong></span>
          {warningCount > 0 && (
            <span className="session-list-metric"><i className="status-dot status-dot--failed" />异常 <strong><AnimatedValue>{warningCount}</AnimatedValue></strong></span>
          )}
          <span className="session-list-sync" title="每 4 秒自动静默同步">
            <i ref={syncDotRef} className="session-list-sync-dot" aria-hidden="true" />
            <span>SYNC {formatSyncTime(lastSyncedAt)}</span>
          </span>
        </div>
      </section>

      {error ? (
        <InlineNote
          tone="error"
          className="session-list-inline-note"
          action={<Button size="small" onClick={() => void load(true)}>重试</Button>}
        >
          {error}
        </InlineNote>
      ) : !initialLoading && focusMissing ? (
        <InlineNote tone="warning" className="session-list-inline-note">
          当前设备没有这个活动窗口
        </InlineNote>
      ) : null}

      <section ref={gridRef} className="session-card-grid" aria-label="会话窗口">
        {filtered.length === 0 && !error && (
          <div className="session-list-empty hud-panel hud-panel--sm">
            <HudStateView
              compact
              variant={initialLoading ? 'loading' : 'empty'}
              code={initialLoading ? 'SYS // SYNCING' : items.length ? 'NO_MATCH' : 'NO_WINDOWS'}
              title={initialLoading ? '正在读取窗口…' : items.length ? '没有匹配的窗口' : '当前设备没有活动窗口'}
              description={initialLoading ? undefined : items.length ? '调整搜索关键词或工具筛选后重试。' : '启动 CLI / tmux 或支持原生协议的会话后将在此实时显示。'}
              extra={!initialLoading && items.length ? (
                <Button onClick={() => { setQuery(''); setProvider(''); }}>重置筛选</Button>
              ) : undefined}
            />
          </div>
        )}
        {filtered.map((item) => (
          <SessionWindowCard
            key={item.key}
            item={item}
            isFocus={matchesWindow(item, focusSessionKey)}
            opening={opening === item.TerminalSessionKey}
            updateSignal={updateSignals[item.key]}
            onOpen={open}
            onDiscuss={setDiscussion}
          />
        ))}
      </section>
      {discussion?.Protocol?.targetKey && (
        <WindowConversation
          key={discussion.Protocol.targetKey}
          targetKey={discussion.Protocol.targetKey}
          item={currentWindow || discussion}
          available={Boolean(currentWindow?.Protocol?.targetKey)}
          onClose={() => setDiscussion(undefined)}
        />
      )}
    </PageScaffold>
  );
}
