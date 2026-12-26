import { memo, useEffect, useMemo, useRef, useState } from 'react';
import { message, Tooltip } from 'antd';
import { CheckOutlined, CodeOutlined, CopyOutlined, FolderOutlined, SendOutlined, SnippetsOutlined } from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import ProviderIcon from '@/components/chat/ProviderIcon';
import { writeClipboardText } from '@/utils/clipboard';
import {
  entryCommand,
  entryRoleClass,
  findUpdatedLineIndices,
  formatTime,
  providerAccent,
  sessionPreviewLines,
  type SessionItem,
} from './session-window';

export interface SessionUpdateSignal {
  seq: number;
  kind: 'state' | 'stream' | 'new';
}

interface Props {
  item: SessionItem;
  isFocus: boolean;
  opening: boolean;
  updateSignal?: SessionUpdateSignal;
  onDiscuss: (item: SessionItem) => void;
  onOpen: (key: string) => void;
}

function prefersReducedMotion(): boolean {
  if (typeof window === 'undefined') return true;
  try {
    return window.matchMedia('(prefers-reduced-motion: reduce)').matches;
  } catch {
    return false;
  }
}

const SessionWindowCard = memo(function SessionWindowCard({
  item,
  isFocus,
  opening,
  updateSignal,
  onDiscuss,
  onOpen,
}: Props) {
  const [copiedKey, setCopiedKey] = useState('');
  const copyTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const auraRef = useRef<HTMLSpanElement | null>(null);
  const beamRef = useRef<HTMLSpanElement | null>(null);
  const screenScanRef = useRef<HTMLSpanElement | null>(null);
  const statusRef = useRef<HTMLSpanElement | null>(null);
  const timeRef = useRef<HTMLSpanElement | null>(null);
  const screenBodyRef = useRef<HTMLDivElement | null>(null);
  const animsRef = useRef<Animation[]>([]);
  const lastHandledSeqRef = useRef(0);

  const preview = useMemo(() => item.preview.slice(-9), [item.preview]);
  const currentLines = useMemo(() => sessionPreviewLines(item, 9), [item]);
  const prevLinesRef = useRef<string[]>(currentLines);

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
    for (const animation of animsRef.current) animation.cancel();
    animsRef.current = [];
  }, []);

  useEffect(() => {
    const seq = updateSignal?.seq ?? 0;
    const kind = updateSignal?.kind;
    const prevLines = prevLinesRef.current;
    prevLinesRef.current = currentLines;

    if (!seq || !kind || seq === lastHandledSeqRef.current) return;
    lastHandledSeqRef.current = seq;
    if (prefersReducedMotion()) return;

    for (const animation of animsRef.current) animation.cancel();
    animsRef.current = [];

    const play = (
      node: HTMLElement | null,
      keyframes: Keyframe[],
      options: KeyframeAnimationOptions
    ) => {
      if (!node || typeof node.animate !== 'function') return;
      animsRef.current.push(node.animate(keyframes, options));
    };

    if (kind === 'state' || kind === 'new') {
      play(
        beamRef.current,
        [
          { opacity: 0, transform: 'translate3d(-115%, 0, 0)' },
          { opacity: 1, offset: 0.2 },
          { opacity: 0.9, offset: 0.78 },
          { opacity: 0, transform: 'translate3d(230%, 0, 0)' },
        ],
        { duration: 760, easing: 'cubic-bezier(0.22, 1, 0.36, 1)' }
      );
      play(
        auraRef.current,
        [
          { opacity: 0 },
          { opacity: 0.85, offset: 0.22 },
          { opacity: 0 },
        ],
        { duration: 920, easing: 'ease-out' }
      );
      play(
        statusRef.current,
        [
          { transform: 'scale(0.95)' },
          { transform: 'scale(1.06)', offset: 0.45 },
          { transform: 'scale(1)' },
        ],
        { duration: 360, easing: 'cubic-bezier(0.22, 1, 0.36, 1)' }
      );
      play(
        timeRef.current,
        [
          { color: 'var(--session-telemetry)', opacity: 1 },
          { color: 'var(--session-telemetry)', opacity: 0.88, offset: 0.35 },
          { color: 'var(--color-faint)', opacity: 1 },
        ],
        { duration: 640, easing: 'ease-out' }
      );
    } else {
      play(
        screenScanRef.current,
        [
          { opacity: 0, transform: 'translate3d(-115%, 0, 0)' },
          { opacity: 0.95, offset: 0.18 },
          { opacity: 0.85, offset: 0.8 },
          { opacity: 0, transform: 'translate3d(245%, 0, 0)' },
        ],
        { duration: 660, easing: 'cubic-bezier(0.22, 1, 0.36, 1)' }
      );
      play(
        beamRef.current,
        [
          { opacity: 0, transform: 'translate3d(-115%, 0, 0)' },
          { opacity: 0.65, offset: 0.25 },
          { opacity: 0, transform: 'translate3d(230%, 0, 0)' },
        ],
        { duration: 620, easing: 'cubic-bezier(0.22, 1, 0.36, 1)' }
      );
      play(
        timeRef.current,
        [
          { color: 'var(--session-telemetry)' },
          { color: 'var(--color-faint)' },
        ],
        { duration: 560, easing: 'ease-out' }
      );
    }

    const changedIndices = findUpdatedLineIndices(prevLines, currentLines);
    const bodyEl = screenBodyRef.current;
    if (bodyEl && changedIndices.size > 0) {
      changedIndices.forEach((lineIdx) => {
        const lineEl = bodyEl.querySelector<HTMLElement>(`[data-line-index="${lineIdx}"]`);
        play(
          lineEl,
          [
            { transform: 'translate3d(0, 3px, 0)', backgroundColor: 'var(--session-line-flash)' },
            { transform: 'translate3d(0, 0, 0)', backgroundColor: 'transparent' },
          ],
          { duration: 480, easing: 'cubic-bezier(0.22, 1, 0.36, 1)' }
        );
      });
    }
  }, [currentLines, updateSignal?.kind, updateSignal?.seq]);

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
      data-flip-key={item.key}
      data-state={item.state}
      style={{ ['--provider-accent' as string]: providerAccent(item.Provider) }}
    >
      <span className="session-card-aura" ref={auraRef} aria-hidden="true" />
      <span className="session-card-beam" aria-hidden="true">
        <span className="session-card-beam-bolt" ref={beamRef} />
      </span>

      <header className="session-card-head">
        <span className="session-card-provider">
          <ProviderIcon provider={item.Provider} size={18} />
          <span>{item.Provider || 'unknown'}</span>
        </span>
        <span ref={statusRef} className={`session-card-status session-card-status--${item.state}`}>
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
        <span className="session-card-screen-scan" ref={screenScanRef} aria-hidden="true" />
        <div className="session-card-screen-head">
          <span className="session-card-screen-label">
            {sourceLabel || '实时内容'}
            {item.state === 'working' ? <i className="session-card-live" aria-label="正在输出" /> : null}
          </span>
          <span ref={timeRef} className="session-card-screen-time">{formatTime(item.lastActive)}</span>
        </div>
        <div ref={screenBodyRef} className="session-card-screen-body">
          {preview.length === 0 ? (
            <span className="session-card-screen-empty">
              暂无实时内容
            </span>
          ) : (
            preview.map((entry, index) => (
              <div
                key={`${item.key}-line-${index}`}
                data-line-index={index}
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
});

export default SessionWindowCard;
