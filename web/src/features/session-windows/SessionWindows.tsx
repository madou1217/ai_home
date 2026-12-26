import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Input, Select, Space } from 'antd';
import { ReloadOutlined } from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import PageScaffold from '@/components/ui/PageScaffold';
import SettingStatusTag from '@/components/ui/SettingStatusTag';
import HudStateView from '@/components/hud/HudStateView';
import { useOpenSessionTerminal } from '@/features/web-terminal/use-open-session-terminal';
import { useDeviceOperationScope } from '@/hooks/use-device-operation-scope';
import { globalSessionsAPI } from '@/services/api';
import SessionWindowCard from './SessionWindowCard';
import WindowConversation from './WindowConversation';
import { isLiveWindow, matchesWindow, toItem, type SessionItem, type SessionState } from './session-window';
import './SessionWindows.css';

const POLL_MS = 4000;
const rank: Record<SessionState, number> = { working: 0, waiting: 1, online: 2, idle: 3 };

export default function SessionWindows({ focusSessionKey = '' }: { focusSessionKey?: string }) {
  const { isCurrent } = useDeviceOperationScope();
  const openTerminal = useOpenSessionTerminal();
  const [items, setItems] = useState<SessionItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [query, setQuery] = useState('');
  const [provider, setProvider] = useState('');
  const [opening, setOpening] = useState('');
  const [discussion, setDiscussion] = useState<SessionItem>();
  const inFlight = useRef<AbortController | null>(null);

  const load = useCallback(async (manual = false) => {
    if (!isCurrent() || inFlight.current) return;
    if (manual) setLoading(true);
    const controller = new AbortController();
    inFlight.current = controller;
    try {
      const result = await globalSessionsAPI.list(controller.signal);
      if (!isCurrent() || controller.signal.aborted) return;
      if (!result?.ok || !Array.isArray(result.sessions)) throw new Error();
      const windows = result.sessions.filter(isLiveWindow).map(toItem);
      setItems(windows);
      setProvider((value) => windows.some((item) => item.Provider === value) ? value : '');
      setError('');
    } catch {
      if (!controller.signal.aborted && isCurrent()) {
        setItems([]);
        setError('暂时无法确认窗口状态，请刷新重试');
      }
    } finally {
      if (inFlight.current === controller) {
        inFlight.current = null;
        setLoading(false);
      }
    }
  }, [isCurrent]);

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

  const filtered = useMemo(() => {
    const needle = query.trim().toLowerCase();
    return items.filter((item) => !provider || item.Provider === provider)
      .filter((item) => !needle || [
        item.title, item.Name, item.NativeID, item.Provider, item.projectPath, item.accountLabel,
        item.AccountRef, item.latestMessage, item.preview.map((entry) => entry.Text).join(' '),
      ].join(' ').toLowerCase().includes(needle))
      .sort((a, b) => Number(matchesWindow(b, focusSessionKey)) - Number(matchesWindow(a, focusSessionKey))
        || rank[a.state] - rank[b.state] || b.lastActive - a.lastActive);
  }, [items, provider, query, focusSessionKey]);
  const providers = [...new Set(items.map((item) => item.Provider).filter(Boolean))].sort();
  const workingCount = items.filter((item) => item.state === 'working').length;
  const waitingCount = items.filter((item) => item.state === 'waiting').length;
  const focusMissing = focusSessionKey && !items.some((item) => matchesWindow(item, focusSessionKey));
  const currentWindow = discussion && items.find((item) => item.key === discussion.key);

  async function open(key: string) {
    if (!isCurrent()) return;
    setOpening(key);
    try {
      if (!await openTerminal(key) && isCurrent()) void load();
    } finally {
      setOpening((current) => current === key ? '' : current);
    }
  }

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
          <Button icon={<ReloadOutlined />} loading={loading} onClick={() => void load(true)}>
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
          <span className="session-list-metric">窗口 <strong>{items.length}</strong></span>
          <span className="session-list-metric"><i className="status-dot status-dot--working" />运行中 <strong>{workingCount}</strong></span>
          <span className="session-list-metric"><i className="status-dot status-dot--waiting" />等待输入 <strong>{waitingCount}</strong></span>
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
      ) : !loading && focusMissing ? (
        <InlineNote tone="warning" className="session-list-inline-note">
          当前设备没有这个活动窗口
        </InlineNote>
      ) : null}

      <section className="session-card-grid aih-stagger" aria-label="会话窗口">
        {filtered.length === 0 && !error && (
          <div className="session-list-empty hud-panel hud-panel--sm">
            <HudStateView
              compact
              variant={loading ? 'loading' : 'empty'}
              code={loading ? 'SYS // SYNCING' : items.length ? 'NO_MATCH' : 'NO_WINDOWS'}
              title={loading ? '正在读取窗口…' : items.length ? '没有匹配的窗口' : '当前设备没有活动窗口'}
              description={loading ? undefined : items.length ? '调整搜索关键词或工具筛选后重试。' : '启动 CLI / tmux 或支持原生协议的会话后将在此实时显示。'}
              extra={!loading && items.length ? (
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
