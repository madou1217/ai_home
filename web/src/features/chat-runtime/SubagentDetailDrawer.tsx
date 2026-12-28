import { memo, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { Drawer, Tooltip, message as toast } from 'antd';
import { CopyOutlined, ReloadOutlined, RobotOutlined } from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import { InlineNote } from '@/components/ui/InlineNote';
import { HudSkeleton } from '@/components/ui/HudSkeleton';
import { HudStateView } from '@/components/hud/HudStateView';
import { StatusBadge, type EventStatus } from '@/components/chat/EventBlock';
import MessageBubble from '@/components/chat/MessageBubble';
import MessageMarkdown from '@/components/chat/MessageMarkdown';
import chatStyles from '@/components/chat/message-area.module.css';
import { sessionsAPI } from '@/services/api';
import { writeClipboardText } from '@/utils/clipboard';
import type { ChatMessage, Provider } from '@/types';
import { formatShortAgentId } from './subagent-presentation';
import styles from './SubagentTimelineCard.module.css';

const PAGE_LIMIT = 30;

export interface SubagentDetailDrawerProps {
  readonly open: boolean;
  readonly onClose: () => void;
  readonly provider: Provider;
  readonly projectPath: string;
  readonly accountRef?: string;
  readonly threadId: string;
  readonly nickname?: string;
  readonly role?: string;
  readonly callId: string;
  readonly toolTitle: string;
  readonly entryStatus?: EventStatus;
  readonly inlineReport?: string;
  readonly prompt?: string;
  readonly mobile?: boolean;
}

function SubagentDetailDrawer({
  open,
  onClose,
  provider,
  projectPath,
  accountRef,
  threadId,
  nickname,
  role,
  callId,
  toolTitle,
  entryStatus,
  inlineReport,
  prompt,
  mobile = false,
}: SubagentDetailDrawerProps) {
  const [messages, setMessages] = useState<ChatMessage[]>([]);
  const [cursor, setCursor] = useState<number | undefined>(undefined);
  const [total, setTotal] = useState(0);
  const [hasMore, setHasMore] = useState(false);
  const [loading, setLoading] = useState(false);
  const [loadingEarlier, setLoadingEarlier] = useState(false);
  const [error, setError] = useState('');
  const requestVersionRef = useRef(0);
  const scrollRef = useRef<HTMLDivElement>(null);
  const stickBottomRef = useRef(false);
  const anchorRef = useRef<{ height: number; top: number } | null>(null);

  const loadMessages = useCallback(async (before?: number): Promise<void> => {
    if (!threadId) return;
    const version = ++requestVersionRef.current;
    if (before === undefined) {
      setLoading(true);
      setError('');
    } else {
      setLoadingEarlier(true);
    }
    try {
      const bundle = await sessionsAPI.getSessionMessagesBundle(
        provider,
        threadId,
        undefined,
        {
          ...(before === undefined ? {} : { before }),
          limit: PAGE_LIMIT,
          ...(accountRef ? { accountRef } : {}),
        },
      );
      if (requestVersionRef.current !== version) return;
      if (before === undefined) {
        stickBottomRef.current = true;
        setMessages(bundle.messages);
      } else {
        setMessages((current) => [...bundle.messages, ...current]);
      }
      setCursor(bundle.start);
      setTotal(bundle.total);
      setHasMore(bundle.hasMore);
      setError('');
    } catch (loadError) {
      if (requestVersionRef.current !== version) return;
      setError(loadError instanceof Error ? loadError.message : '读取子代理会话失败');
    } finally {
      if (requestVersionRef.current === version) {
        setLoading(false);
        setLoadingEarlier(false);
      }
    }
  }, [accountRef, provider, threadId]);

  useEffect(() => {
    if (!open || !threadId) return;
    setMessages([]);
    setCursor(undefined);
    setTotal(0);
    setHasMore(false);
    setError('');
    void loadMessages();
    return () => {
      requestVersionRef.current += 1;
    };
  }, [loadMessages, open, threadId]);

  useLayoutEffect(() => {
    const container = scrollRef.current;
    if (!container) return;
    if (stickBottomRef.current && messages.length > 0) {
      stickBottomRef.current = false;
      container.scrollTop = container.scrollHeight;
      return;
    }
    const anchor = anchorRef.current;
    if (anchor) {
      anchorRef.current = null;
      container.scrollTop = anchor.top + (container.scrollHeight - anchor.height);
    }
  }, [messages]);

  const handleLoadEarlier = useCallback(() => {
    const container = scrollRef.current;
    if (!hasMore || loadingEarlier || loading || cursor === undefined || !container) return;
    anchorRef.current = { height: container.scrollHeight, top: container.scrollTop };
    void loadMessages(cursor);
  }, [cursor, hasMore, loadMessages, loading, loadingEarlier]);

  const copyId = useCallback((label: string, value: string) => {
    void writeClipboardText(value).then(
      () => toast.success(`已复制${label}`),
      (err) => toast.error(err instanceof Error ? err.message : `复制${label}失败`),
    );
  }, []);

  const detectedModel = useMemo(
    () => messages.find((entry) => Boolean(entry.model))?.model || '',
    [messages],
  );
  const shortThreadId = formatShortAgentId(threadId);
  const shortCallId = formatShortAgentId(callId);
  const displayName = nickname || `子代理 #${shortThreadId}`;

  return (
    <Drawer
      open={open}
      onClose={onClose}
      width={mobile ? '100%' : 'min(860px, 90vw)'}
      destroyOnClose
      rootClassName={styles.drawerRoot}
      title={(
        <span className={styles.drawerTitle}>
          <RobotOutlined className={styles.targetIcon} />
          <span>{displayName}</span>
          {role ? <span className={styles.metaChip}>{role}</span> : null}
          {entryStatus ? <StatusBadge {...entryStatus} /> : null}
        </span>
      )}
      extra={(
        <Button
          size="small"
          icon={<ReloadOutlined />}
          loading={loading}
          onClick={() => void loadMessages()}
        >
          刷新
        </Button>
      )}
    >
      <div className={styles.drawerMeta}>
        <span className={styles.codePill}>{toolTitle}</span>
        {detectedModel ? <span className={styles.metaChip}>{detectedModel}</span> : null}
        <Tooltip title={`点击复制完整线程 ID：${threadId}`}>
          <button
            type="button"
            className={styles.idButton}
            onClick={() => copyId('线程 ID', threadId)}
          >
            <span>#{shortThreadId}</span>
            <CopyOutlined />
          </button>
        </Tooltip>
        {callId ? (
          <Tooltip title={`点击复制调用 ID：${callId}`}>
            <button
              type="button"
              className={styles.idButton}
              onClick={() => copyId('调用 ID', callId)}
            >
              <span>{shortCallId}</span>
              <CopyOutlined />
            </button>
          </Tooltip>
        ) : null}
        <span className={styles.drawerMetaCount}>
          {total > 0 ? `已加载 ${messages.length} / ${total} 条` : messages.length > 0 ? `${messages.length} 条消息` : '等待加载'}
        </span>
      </div>

      <div
        ref={scrollRef}
        className={`${styles.drawerScroll} ${chatStyles.messageSurface} ${mobile ? chatStyles.messageSurfaceMobile : ''}`}
      >
        {loading && messages.length === 0 ? (
          <HudSkeleton variant="list" count={4} label="正在加载子代理会话记录" />
        ) : error ? (
          <div>
            <InlineNote
              tone="error"
              description={error}
              action={(
                <Button type="link" size="small" onClick={() => void loadMessages()}>
                  重试
                </Button>
              )}
            >
              子代理完整会话加载失败
            </InlineNote>
            {inlineReport ? (
              <div className={styles.drawerFallbackCard}>
                <div className={styles.promptHead}>
                  <span className={styles.promptLabel}>回执报告摘要</span>
                </div>
                <div className={styles.targetBody}>
                  <MessageMarkdown value={inlineReport} forceMarkdown />
                </div>
              </div>
            ) : null}
          </div>
        ) : messages.length === 0 ? (
          <div>
            {prompt ? (
              <div className={styles.promptCard}>
                <div className={styles.promptHead}>
                  <span className={styles.promptLabel}>派发指令</span>
                </div>
                <div className={styles.promptBody}>
                  <MessageMarkdown value={prompt} forceMarkdown />
                </div>
              </div>
            ) : null}
            <HudStateView
              compact
              code="SUBAGENT // EMPTY"
              title="该子代理暂无可显示消息"
            />
          </div>
        ) : (
          <>
            {hasMore ? (
              <div className={styles.loadEarlier}>
                <Button size="small" loading={loadingEarlier} onClick={handleLoadEarlier}>
                  {loadingEarlier ? '正在加载更早记录' : '加载更早记录'}
                </Button>
              </div>
            ) : null}
            {messages.map((entry, index) => (
              <MessageBubble
                key={`${entry.timestamp || ''}-${index}`}
                message={entry}
                provider={provider}
                showProviderMetadata={Boolean(projectPath)}
                session={projectPath ? { projectPath } : null}
                mobile={mobile}
              />
            ))}
          </>
        )}
      </div>
    </Drawer>
  );
}

export default memo(SubagentDetailDrawer);
