import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Input, Select } from 'antd';
import type { InputRef } from 'antd/es/input/Input';
import { ReloadOutlined, SearchOutlined } from '@ant-design/icons';
import AnimatedValue from '@/components/ui/AnimatedValue';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import PageScaffold from '@/components/ui/PageScaffold';
import HudStateView from '@/components/hud/HudStateView';
import LiquidSegmented from '@/components/ui/LiquidSegmented';
import HudSkeleton from '@/components/ui/HudSkeleton';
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

type WindowStateFilter = 'all' | 'working' | 'waiting' | 'idle' | 'warning';

function matchesStateFilter(item: SessionItem, filter: WindowStateFilter): boolean {
  switch (filter) {
    case 'working':
      return item.state === 'working';
    case 'waiting':
      return item.state === 'waiting';
    case 'idle':
      return item.state === 'idle' || item.state === 'online';
    case 'warning':
      return item.state === 'failed' || item.state === 'interrupted';
    default:
      return true;
  }
}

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
  const [stateFilter, setStateFilter] = useState<WindowStateFilter>('all');
  const searchInputRef = useRef<InputRef | null>(null);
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
      const hasRealChange = Object.keys(changedSignals).length > 0 || prevItemsMapRef.current.size !== nextItemsMap.size;
      prevItemsMapRef.current = nextItemsMap;
      hasLoadedOnceRef.current = true;

      const syncedAt = Date.now();
      setItems(mergedWindows);
      setProvider((value) => mergedWindows.some((item) => item.Provider === value) ? value : '');
      setLastSyncedAt(syncedAt);
      if (isInitial || hasRealChange) setSyncSeq((seq) => seq + 1);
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

  // 禁止 setInterval 轮询 API：仅在挂载、窗口重新可见或窗口聚焦时同步快照，列表与同步提示在无变化时保持静止。
  useEffect(() => {
    const onVisible = () => { if (!document.hidden) void load(); };
    void load();
    document.addEventListener('visibilitychange', onVisible);
    window.addEventListener('focus', onVisible);
    return () => {
      inFlight.current?.abort();
      inFlight.current = null;
      document.removeEventListener('visibilitychange', onVisible);
      window.removeEventListener('focus', onVisible);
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

  // 按 '/' 聚焦搜索框（输入态 / 组合键 / 富文本内不劫持）
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== '/' || event.metaKey || event.ctrlKey || event.altKey) return;
      const target = event.target as HTMLElement | null;
      if (target && (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA' || target.tagName === 'SELECT' || target.isContentEditable)) return;
      event.preventDefault();
      searchInputRef.current?.focus();
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, []);

  const handleToggleStateFilter = useCallback((next: WindowStateFilter) => {
    setStateFilter((current) => (current === next ? 'all' : next));
  }, []);

  const handleFilterProvider = useCallback((target: string) => {
    if (!target) return;
    setProvider((current) => (current === target ? '' : target));
  }, []);

  const filtered = useMemo(() => {
    const needle = query.trim().toLowerCase();
    return items.filter((item) => matchesStateFilter(item, stateFilter))
      .filter((item) => !provider || item.Provider === provider)
      .filter((item) => !needle || [
        item.title, item.Name, item.NativeID, item.Provider, item.projectPath, item.accountLabel,
        item.AccountRef, item.latestMessage, item.preview.map((entry) => entry.Text).join(' '),
      ].join(' ').toLowerCase().includes(needle))
      .sort((a, b) => compareSessionItems(a, b, focusSessionKey));
  }, [items, provider, query, stateFilter, focusSessionKey]);

  // 「待你处理」队列真实顺位角标（1..N，来自当前排序结果，不虚构未读数）
  const waitingRankMap = useMemo(() => {
    const map = new Map<string, number>();
    for (const item of filtered) {
      if (item.state === 'waiting') map.set(item.key, map.size + 1);
    }
    return map;
  }, [filtered]);

  const flipSignature = filtered.map((item) => item.key).join('\n');
  const gridRef = useFlipReorder<HTMLElement>(flipSignature);

  const providers = [...new Set(items.map((item) => item.Provider).filter(Boolean))].sort();
  const workingCount = items.filter((item) => item.state === 'working').length;
  const waitingCount = items.filter((item) => item.state === 'waiting').length;
  const warningCount = items.filter((item) => item.state === 'failed' || item.state === 'interrupted').length;
  const idleCount = items.length - workingCount - waitingCount - warningCount;

  const segDot = (kind: string) => <i className={'session-seg-dot session-seg-dot--' + kind} aria-hidden="true" />;
  const segLabel = (kind: string, text: string, count: number) => (
    <span className={'session-seg-label session-seg-label--' + kind}>
      {segDot(kind)}
      <span>{text}</span>
      <b className="session-seg-count">{count}</b>
    </span>
  );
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
        <div className="session-attention-bar">
          <div className="session-attention-capsules" role="group" aria-label="注意力概览（点击胶囊快速过滤）">
            <button
              type="button"
              className={`session-attention-pill session-attention-pill--working${stateFilter === 'working' ? ' is-active' : ''}${workingCount === 0 ? ' is-quiet' : ''}`}
              aria-pressed={stateFilter === 'working'}
              onClick={() => handleToggleStateFilter('working')}
            >
              <i className="status-dot status-dot--working" aria-hidden="true" />
              <span>运行中</span>
              <strong>{workingCount}</strong>
            </button>
            <button
              type="button"
              className={`session-attention-pill session-attention-pill--waiting${stateFilter === 'waiting' ? ' is-active' : ''}${waitingCount === 0 ? ' is-quiet' : ''}`}
              aria-pressed={stateFilter === 'waiting'}
              onClick={() => handleToggleStateFilter('waiting')}
            >
              <span className="session-attention-half" aria-hidden="true">◐</span>
              <span>待你处理</span>
              <strong>{waitingCount}</strong>
            </button>
            <button
              type="button"
              className={`session-attention-pill session-attention-pill--idle${stateFilter === 'idle' ? ' is-active' : ''}`}
              aria-pressed={stateFilter === 'idle'}
              onClick={() => handleToggleStateFilter('idle')}
            >
              <span className="session-attention-hollow" aria-hidden="true">○</span>
              <span>空闲</span>
              <strong>{idleCount}</strong>
            </button>
            {warningCount > 0 && (
              <button
                type="button"
                className={`session-attention-pill session-attention-pill--warning${stateFilter === 'warning' ? ' is-active' : ''}`}
                aria-pressed={stateFilter === 'warning'}
                onClick={() => handleToggleStateFilter('warning')}
              >
                <span aria-hidden="true">✕</span>
                <span>异常</span>
                <strong>{warningCount}</strong>
              </button>
            )}
          </div>
          <Button icon={<ReloadOutlined />} loading={refreshing} onClick={() => void load(true)}>
            刷新
          </Button>
        </div>
      )}
    >
      <section className="session-list-toolbar hud-panel hud-panel--sm" aria-label="会话窗口筛选">
        <div className="session-list-toolbar-top">
          <LiquidSegmented<WindowStateFilter>
            ariaLabel="按会话状态筛选"
            value={stateFilter}
            onChange={setStateFilter}
            className="session-state-segmented"
            options={[
              { value: 'all', label: '全部', ariaLabel: `全部会话，共 ${items.length} 个` },
              { value: 'working', label: segLabel('working', '运行中', workingCount), ariaLabel: `运行中，${workingCount} 个` },
              { value: 'waiting', label: segLabel('waiting', '待你处理', waitingCount), ariaLabel: `待你处理，${waitingCount} 个` },
              { value: 'idle', label: segLabel('idle', '空闲', idleCount), ariaLabel: `空闲，${idleCount} 个` },
              { value: 'warning', label: segLabel('warning', '异常', warningCount), ariaLabel: `异常，${warningCount} 个` },
            ]}
          />
          <div className="session-list-metrics" aria-label="窗口统计">
            <span className="session-list-metric">
              显示 <strong><AnimatedValue>{filtered.length}</AnimatedValue></strong> / {items.length}
            </span>
            <span className="session-list-sync" title="挂载、窗口重新可见或聚焦时自动同步；也可点击右上角刷新">
              <i ref={syncDotRef} className="session-list-sync-dot" aria-hidden="true" />
              <span>SYNC {formatSyncTime(lastSyncedAt)}</span>
            </span>
          </div>
        </div>
        <div className="session-list-controls">
          <Input.Search
            ref={searchInputRef}
            aria-label="搜索窗口"
            placeholder="搜索会话、项目、账号或实时内容（按 / 快速聚焦）"
            prefix={<SearchOutlined className="session-search-icon" />}
            suffix={!query ? <kbd className="session-search-kbd" aria-hidden="true">/</kbd> : undefined}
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
          {provider && (
            <Button size="small" onClick={() => setProvider('')} aria-label="清除工具筛选">
              清除 {provider} 筛选
            </Button>
          )}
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

      {initialLoading && filtered.length === 0 && !error ? (
        <HudSkeleton variant="session-cards" count={6} label="正在读取活动窗口" />
      ) : (
      <section ref={gridRef} className="session-card-grid" aria-label="会话窗口">
        {filtered.length === 0 && !error && (
          <div className="session-list-empty hud-panel hud-panel--sm">
            <HudStateView
              compact
              variant="empty"
              code={items.length ? 'NO_MATCH' : 'NO_WINDOWS'}
              title={items.length ? '没有匹配的窗口' : '当前设备没有活动窗口'}
              description={items.length ? '调整搜索关键词或工具筛选后重试。' : '启动 CLI / tmux 或支持原生协议的会话后将在此实时显示。'}
              extra={items.length ? (
                <Button onClick={() => { setQuery(''); setProvider(''); setStateFilter('all'); }}>重置筛选</Button>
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
            onFilterProvider={handleFilterProvider}
            providerFiltered={Boolean(provider) && provider === item.Provider}
            attentionRank={item.state === 'waiting' ? waitingRankMap.get(item.key) : undefined}
          />
        ))}
      </section>
      )}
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
