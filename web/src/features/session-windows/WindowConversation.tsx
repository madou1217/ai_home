import { useCallback, useEffect, useRef, useState } from 'react';
import { Button, Drawer, Input, Popconfirm } from 'antd';
import { ReloadOutlined, SendOutlined } from '@ant-design/icons';
import { useDeviceOperationScope } from '@/hooks/use-device-operation-scope';
import { formatTime, type SessionItem } from './session-window';
import { readConversation, sendNote, type WindowMessage } from './window-messages';
import { pendingNote, readPending, replacePending } from './window-pending';

interface Props {
  sessionKey: string;
  item: SessionItem;
  available: boolean;
  onClose: () => void;
}

const storageError = '无法核对浏览器中的投递记录，已暂停发送，请刷新重试。';

export default function WindowConversation({ sessionKey, item, available, onClose }: Props) {
  const { target, isCurrent } = useDeviceOperationScope();
  const [messages, setMessages] = useState<WindowMessage[]>();
  const [draft, setDraft] = useState('');
  const [sending, setSending] = useState(false);
  const [readError, setReadError] = useState('');
  const [sendError, setSendError] = useState('');
  const pending = useRef<AbortController>();
  const writing = useRef(false);
  const storageKey = `aih:pending-note:${target.scopeKey}:${sessionKey}`;
  const [retry, setRetry] = useState<string | null>(null);
  const body = draft.trim();
  const retryID = retry?.match(/^([a-f0-9]{32}):[a-f0-9]{64}$/)?.[1];
  const retryError = retry === null ? '' : !retryID
    ? '旧记录无法核对原文，请核对最近消息后放弃重试。'
    : body && pendingNote(storageKey, retryID, body) !== retry
      ? '重试内容与原文不符，请输入原文或先放弃重试。' : '';
  const canSend = available && Boolean(body && messages) && !readError && !retryError;

  const forgetRequest = useCallback((record: string) => {
    if (!replacePending(storageKey, record, null)) {
      setReadError(storageError);
      return false;
    }
    setRetry(null);
    return true;
  }, [storageKey]);

  const refresh = useCallback(async () => {
    if (!isCurrent() || !available || pending.current || writing.current) return;
    const request = new AbortController();
    pending.current = request;
    const timeout = window.setTimeout(() => request.abort(), 12000);
    try {
      const rows = await readConversation(target, sessionKey, request.signal);
      if (pending.current !== request || !isCurrent()) return;
      setMessages(rows);
      const record = readPending(storageKey);
      if (record === undefined) {
        setReadError(storageError);
        return;
      }
      setReadError('');
      // A missing entry must not silently discard a known, unconfirmed POST.
      if (record === null) return;
      setRetry(record);
      // Legacy ID-only records can be reconciled, never retried.
      const [id] = record.split(':', 1);
      const delivered = rows.find((entry) => entry.from === 'webui' && entry.requestId === id);
      if (delivered && (record === id || record === pendingNote(storageKey, id, delivered.body))
        && forgetRequest(record)) {
        setDraft((current) => current.trim() === delivered.body ? '' : current);
        setSendError('已核对上一条消息的投递记录');
      }
    } catch {
      if (pending.current === request && isCurrent()) setReadError('无法读取协作消息，请刷新重试');
    } finally {
      window.clearTimeout(timeout);
      if (pending.current === request) pending.current = undefined;
    }
  }, [available, forgetRequest, isCurrent, sessionKey, storageKey, target]);

  useEffect(() => {
    if (!available) return;
    void refresh();
    const timer = window.setInterval(() => { if (!document.hidden) void refresh(); }, 4000);
    return () => {
      window.clearInterval(timer);
      pending.current?.abort();
      pending.current = undefined;
    };
  }, [available, refresh]);

  async function submit() {
    if (!canSend || !isCurrent() || writing.current) return;
    const id = retryID || Array.from(crypto.getRandomValues(new Uint8Array(16)), (n) => n.toString(16).padStart(2, '0')).join('');
    const record = retry ?? pendingNote(storageKey, id, body);
    if (!replacePending(storageKey, retry, record)) {
      setReadError(storageError);
      return;
    }
    setRetry(record);
    writing.current = true;
    pending.current?.abort();
    pending.current = undefined;
    setSending(true);
    setSendError('');
    try {
      const sent = await sendNote(target, sessionKey, body, id);
      if (!isCurrent()) return;
      forgetRequest(record);
      setDraft('');
      setMessages((rows) => [sent, ...(rows || []).filter((row) => row.id !== sent.id)].slice(0, 50));
    } catch {
      if (isCurrent()) setSendError('未确认投递结果，请核对最近消息后用原文重试。');
    } finally {
      writing.current = false;
      if (isCurrent()) { setSending(false); void refresh(); }
    }
  }

  return (
    <Drawer open title="窗口协作" width={458} onClose={onClose} maskClosable={!sending} keyboard={!sending} closable={!sending}>
      <div className="window-conversation">
        <strong>{item.title}</strong>
        <span>{item.Provider} · {item.accountLabel} · {item.Name}</span>
        <p>消息只进入这个窗口的收件箱，不会输入终端或启动任务。请在目标窗口内用 <code>aih collab inbox</code> 收取，<code>aih collab reply 消息ID '回复内容'</code> 回复并确认。池化 Codex 后端执行的命令不能代窗口查收。</p>
        <Input.TextArea
          aria-label="协作消息" value={draft} rows={3} maxLength={4000}
          placeholder="发送给这个窗口…" disabled={sending}
          onChange={(event) => setDraft(event.target.value)}
        />
        <div className="session-window-actions">
          <Button icon={<ReloadOutlined />} disabled={!available || sending} onClick={() => void refresh()}>刷新</Button>
          {retry !== null && !sending && (
            <Popconfirm key={retry} title="放弃重试？原消息可能已经投递。" onConfirm={() => {
              if (!isCurrent() || writing.current || !forgetRequest(retry)) return;
              setSendError('');
              setDraft('');
            }}>
              <Button type="text">放弃重试</Button>
            </Popconfirm>
          )}
          <Button type="primary" icon={<SendOutlined />} loading={sending}
            disabled={!canSend} onClick={() => void submit()}>{retry !== null && !sending ? '用原文重试' : '发送消息'}</Button>
        </div>
        <span role="status">{!available ? '窗口已离线或暂时不可用，已停止投递' : readError || retryError || sendError || (retry !== null && !sending ? '上次发送结果未确认，请先核对最近消息。' : '')}</span>
        <strong>最近消息</strong>
        {messages?.length === 0 && <span>暂无消息</span>}
        {messages?.map((entry) => {
          const sent = entry.from === 'webui';
          const original = entry.replyTo && messages.find((row) => row.id === entry.replyTo);
          return (
            <article key={entry.id} className="window-message">
              <header>
                <span>{sent ? '管理端' : '窗口回复'} · {formatTime(Date.parse(entry.createdAt))}</span>
                {sent && <span>{entry.acknowledgedAt ? '窗口已确认' : '已投递 · 待确认'}</span>}
              </header>
              {entry.replyTo && <small>回复：{original ? original.body : entry.replyTo}</small>}
              <div>{entry.body}</div>
            </article>
          );
        })}
      </div>
    </Drawer>
  );
}
