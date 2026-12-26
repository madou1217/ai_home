import { useEffect, useRef, useState } from 'react';
import { message, Tooltip } from 'antd';
import { CheckOutlined, CodeOutlined, CopyOutlined, FolderOutlined, SendOutlined, SnippetsOutlined } from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import ProviderIcon from '@/components/chat/ProviderIcon';
import { writeClipboardText } from '@/utils/clipboard';
import { entryCommand, entryRoleClass, formatTime, providerAccent, type SessionItem } from './session-window';

interface Props {
  item: SessionItem;
  isFocus: boolean;
  opening: boolean;
  onDiscuss: (item: SessionItem) => void;
  onOpen: (key: string) => void;
}

export default function SessionWindowCard({ item, isFocus, opening, onDiscuss, onOpen }: Props) {
  const [copiedKey, setCopiedKey] = useState('');
  const copyTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const preview = item.preview.slice(-9);
  const sourceLabel = item.previewSource === 'tmux' ? '终端画面' : item.previewSource === 'transcript' ? '实时对话' : '';
  const command = entryCommand(item);
  // The native (provider/harness) session id is the only id a user can resume
  // with. The tmux name is already reachable through the `aih ss` command copy,
  // so it is not presented as a session id.
  const nativeId = String(item.NativeID || '').trim();
  const terminalKey = item.Socket ? item.TerminalSessionKey : undefined;
  const protocolCap = item.Protocol?.targetKey ? item.Protocol : undefined;
  const runtimeLabel = item.Socket ? 'tmux' : protocolCap ? protocolCap.label : '原生会话';

  useEffect(() => () => {
    if (copyTimerRef.current !== null) clearTimeout(copyTimerRef.current);
  }, []);

  async function handleCopy(key: string, value: string, label: string) {
    try {
      await writeClipboardText(value);
      setCopiedKey(key);
      message.success(label);
      if (copyTimerRef.current !== null) clearTimeout(copyTimerRef.current);
      copyTimerRef.current = setTimeout(() => setCopiedKey(''), 1600);
    } catch {
      message.error('复制失败');
    }
  }

  return (
    <article
      className={`session-card hud-panel hud-panel--sm hud-card-lift${isFocus ? ' is-focus' : ''}`}
      data-state={item.state}
      style={{ ['--provider-accent' as string]: providerAccent(item.Provider) }}
    >
      <header className="session-card-head">
        <span className="session-card-provider">
          <ProviderIcon provider={item.Provider} size={18} />
          <span>{item.Provider || 'unknown'}</span>
        </span>
        <span className={`session-card-status session-card-status--${item.state}`}>
          <i className={`status-dot status-dot--${item.state}`} aria-hidden="true" />
          {item.stateLabel}
        </span>
      </header>

      <h2 className="session-card-title" title={item.title}>{item.title}</h2>

      <div className="session-card-meta">
        <span className="session-card-project" title={item.projectPath || '未指定目录'}>
          <FolderOutlined />
          {item.projectName}
        </span>
        <span>{item.accountLabel}</span>
        <span>{runtimeLabel}</span>
        {item.Socket && protocolCap ? <span className="session-card-protocol">{protocolCap.label}</span> : null}
      </div>

      <div className="session-card-screen" aria-label={sourceLabel || '实时内容'}>
        <div className="session-card-screen-head">
          <span className="session-card-screen-label">
            {sourceLabel || '实时内容'}
            {item.state === 'working' ? <i className="session-card-live" aria-label="正在输出" /> : null}
          </span>
          <span className="session-card-screen-time">{formatTime(item.lastActive)}</span>
        </div>
        <div className="session-card-screen-body">
          {preview.length === 0 ? (
            <span className="session-card-screen-empty">
              暂无实时内容
            </span>
          ) : (
            preview.map((entry, index) => (
              <div
                key={`${item.key}-${index}-${entry.AtMS || 0}`}
                className={`session-card-line ${entryRoleClass(entry)}`}
              >
                <span className="session-card-line-role">{entry.Role || '·'}</span>
                <span className="session-card-line-text" title={entry.Text}>{entry.Text}</span>
              </div>
            ))
          )}
        </div>
      </div>

      <footer className="session-card-foot">
        <span
          className={`session-card-id${nativeId ? '' : ' is-missing'}`}
          title={nativeId ? `原生会话 ID：${nativeId}` : '该会话没有上报 Provider/Harness 原生会话 ID'}
        >
          {nativeId || '无原生会话 ID'}
        </span>
        <div className="session-card-actions">
          {nativeId && (
            <Tooltip title="复制原生会话 ID">
              <Button
                size="small"
                type="text"
                aria-label="复制原生会话 ID"
                icon={copiedKey === `id:${item.key}` ? <CheckOutlined /> : <CopyOutlined />}
                onClick={() => void handleCopy(`id:${item.key}`, nativeId, '原生会话 ID 已复制')}
              />
            </Tooltip>
          )}
          {command && <Tooltip title={`复制进入命令：${command}`}>
            <Button
              size="small"
              type="text"
              aria-label="复制进入命令"
              icon={copiedKey === `cmd:${item.key}` ? <CheckOutlined /> : <SnippetsOutlined />}
              onClick={() => void handleCopy(`cmd:${item.key}`, command, '进入命令已复制')}
            />
          </Tooltip>}
        </div>
      </footer>
      {protocolCap || terminalKey ? (
        <div className="session-window-actions">
          {protocolCap && (
            <Tooltip title={`通过 ${protocolCap.label} 直接介入会话`}>
              <Button icon={<SendOutlined />} onClick={() => onDiscuss(item)}>协议介入</Button>
            </Tooltip>
          )}
          {terminalKey && (
            <Tooltip title="连接原 tmux 窗口，关闭视图不会结束任务">
              <Button type="primary" icon={<CodeOutlined />} loading={opening} onClick={() => onOpen(terminalKey)}>
                打开终端
              </Button>
            </Tooltip>
          )}
        </div>
      ) : (
        <span className="session-window-preview-only">
          {item.Socket ? '仅预览 · 当前服务未提供终端连接' : '仅预览 · 无原生协议端点'}
        </span>
      )}
    </article>
  );
}
