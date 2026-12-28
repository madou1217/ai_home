import { useCallback, useEffect, useRef, useState } from 'react';
import { Button, Drawer, Input } from 'antd';
import { ReloadOutlined, SendOutlined } from '@ant-design/icons';
import { useDeviceOperationScope } from '@/hooks/use-device-operation-scope';
import type { SessionProtocolCapability } from '@/services/api';
import { entryRoleClass, formatTime, type SessionItem } from './session-window';
import {
  readProtocolTarget,
  sendProtocolMessage,
  type ProtocolDeliveryRecord,
  type ProtocolReceiptStatus,
} from './window-messages';

interface Props {
  targetKey: string;
  item: SessionItem;
  available: boolean;
  onClose: () => void;
}

function receiptLabel(status: ProtocolReceiptStatus) {
  switch (status) {
    case 'accepted':
      return '已进入会话';
    case 'steered':
      return '已插话接入';
    case 'held':
      return '已入队 · 排队中';
    default:
      return status || '已发送';
  }
}

function stateLabelOf(state?: string) {
  switch (String(state || '').toLowerCase()) {
    case 'working':
    case 'running':
    case 'busy':
      return '运行中';
    case 'waiting':
    case 'waiting_input':
      return '等待输入';
    case 'idle':
      return '空闲';
    case 'starting':
      return '启动中';
    default:
      return state || '在线';
  }
}

function randomRequestId() {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (n) => n.toString(16).padStart(2, '0')).join('');
}

export default function WindowConversation({ targetKey, item, available, onClose }: Props) {
  const { target, isCurrent } = useDeviceOperationScope();
  const [endpoint, setEndpoint] = useState<SessionProtocolCapability | null>(item.Protocol || null);
  const [supported, setSupported] = useState<boolean>(Boolean(item.Protocol?.targetKey));
  const [deliveries, setDeliveries] = useState<ProtocolDeliveryRecord[]>([]);
  const [draft, setDraft] = useState('');
  const [sending, setSending] = useState(false);
  const [readError, setReadError] = useState('');
  const [sendError, setSendError] = useState('');
  const [lastRequest, setLastRequest] = useState<{ body: string; requestId: string } | null>(null);
  const pending = useRef<AbortController>();
  const writing = useRef(false);

  const body = draft.trim();
  const activeCap = endpoint || item.Protocol || null;
  const isSteerNow = Boolean(activeCap?.supportsSteer && String(activeCap?.state || '').toLowerCase() === 'working');
  const canSend = available && supported && Boolean(body && activeCap) && !sending;
  const livePreview = item.preview.slice(-6);

  const refresh = useCallback(async () => {
    if (!isCurrent() || pending.current || writing.current) return;
    const request = new AbortController();
    pending.current = request;
    const timeout = window.setTimeout(() => request.abort(), 12000);
    try {
      const snapshot = await readProtocolTarget(target, targetKey, request.signal);
      if (pending.current !== request || !isCurrent()) return;
      setSupported(snapshot.supported);
      setEndpoint(snapshot.endpoint);
      setDeliveries(snapshot.deliveries);
      setReadError(snapshot.supported ? '' : snapshot.reason || '当前窗口已无可用原生协议端点');
    } catch {
      if (pending.current === request && isCurrent()) {
        setReadError('无法探测目标会话协议状态，请刷新重试');
      }
    } finally {
      window.clearTimeout(timeout);
      if (pending.current === request) pending.current = undefined;
    }
  }, [isCurrent, target, targetKey]);

  // 禁止 setInterval 轮询：挂载、聚焦/重新可见、手动刷新与每次发送完成后刷新；refresh 内已防并发与写入中重叠。
  useEffect(() => {
    void refresh();
    const onActive = () => { if (!document.hidden) void refresh(); };
    document.addEventListener('visibilitychange', onActive);
    window.addEventListener('focus', onActive);
    return () => {
      document.removeEventListener('visibilitychange', onActive);
      window.removeEventListener('focus', onActive);
      pending.current?.abort();
      pending.current = undefined;
    };
  }, [refresh]);

  async function submit() {
    if (!canSend || !isCurrent() || writing.current) return;
    const requestId = lastRequest && lastRequest.body === body ? lastRequest.requestId : randomRequestId();
    setLastRequest({ body, requestId });
    writing.current = true;
    pending.current?.abort();
    pending.current = undefined;
    setSending(true);
    setSendError('');
    try {
      const result = await sendProtocolMessage(target, targetKey, body, requestId, 'auto');
      if (!isCurrent()) return;
      setLastRequest(null);
      setDraft('');
      setDeliveries((rows) => [result.delivery, ...rows.filter((row) => row.id !== result.delivery.id)].slice(0, 50));
    } catch (error) {
      if (isCurrent()) {
        const message = error instanceof Error && error.message ? error.message : '协议发送失败，未收到目标会话确认';
        setSendError(message);
      }
    } finally {
      writing.current = false;
      if (isCurrent()) {
        setSending(false);
        void refresh();
      }
    }
  }

  return (
    <Drawer
      open
      title="协议介入"
      width={468}
      onClose={onClose}
      maskClosable={!sending}
      keyboard={!sending}
      closable={!sending}
    >
      <div className="window-conversation">
        <strong>{item.title}</strong>
        <span>{item.Provider} · {item.accountLabel} · {item.Name}</span>
        {activeCap && (
          <div className="window-protocol-meta">
            <span className="window-protocol-tag">{activeCap.label}</span>
            <span className={`window-protocol-state window-protocol-state--${activeCap.state || 'idle'}`}>
              {stateLabelOf(activeCap.state)}
            </span>
            {activeCap.supportsSteer && <span className="window-protocol-cap">支持运行中插话</span>}
          </div>
        )}
        {livePreview.length > 0 && (
          <div className="window-protocol-preview" aria-label="窗口实时输出">
            {livePreview.map((entry, index) => (
              <div key={`${item.key}-p-${index}-${entry.AtMS || 0}`} className={`session-card-line ${entryRoleClass(entry)}`}>
                <span className="session-card-line-role">{entry.Role || '·'}</span>
                <span className="session-card-line-text" title={entry.Text}>{entry.Text}</span>
              </div>
            ))}
          </div>
        )}
        <Input.TextArea
          aria-label="协议指令"
          value={draft}
          rows={3}
          maxLength={8000}
          placeholder={isSteerNow ? '会话运行中，直接插话发送…' : '输入要通过原生协议发送的指令…'}
          disabled={sending}
          onChange={(event) => setDraft(event.target.value)}
        />
        <div className="session-window-actions">
          <Button icon={<ReloadOutlined />} disabled={sending} onClick={() => void refresh()}>刷新</Button>
          <Button
            type="primary"
            icon={<SendOutlined />}
            loading={sending}
            disabled={!canSend}
            onClick={() => void submit()}
          >
            {isSteerNow ? '插话发送' : '发送指令'}
          </Button>
        </div>
        {(readError || sendError || !available) && (
          <span className="window-protocol-status" role="status">
            {!available ? '会话已离线或协议端点不可用，已暂停发送' : sendError || readError}
          </span>
        )}
        <strong>最近协议投递</strong>
        {deliveries.length === 0 && <span>暂无投递记录</span>}
        {deliveries.map((entry) => (
          <article key={entry.id} className="window-message">
            <header>
              <span>{entry.protocol} · {formatTime(Date.parse(entry.sentAt))}</span>
              <span className={`window-receipt window-receipt--${entry.receiptStatus}`}>
                {receiptLabel(entry.receiptStatus)}
              </span>
            </header>
            {(entry.turnId || entry.protocolMessageId) && (
              <small>
                {entry.turnId ? `turn: ${entry.turnId}` : ''}
                {entry.turnId && entry.protocolMessageId ? ' · ' : ''}
                {entry.protocolMessageId ? `id: ${entry.protocolMessageId}` : ''}
              </small>
            )}
            <div>{entry.body}</div>
            {entry.detail && <small className="window-receipt-detail">{entry.detail}</small>}
          </article>
        ))}
      </div>
    </Drawer>
  );
}
