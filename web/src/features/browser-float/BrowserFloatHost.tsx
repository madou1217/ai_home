import React, { useCallback, useEffect, useRef } from 'react';
import AppButton from '@/components/ui/AppButton';
import { CloseOutlined, CompressOutlined, ExportOutlined, GlobalOutlined } from '@ant-design/icons';
import BrowserView from '@/features/account-browser/BrowserView';
import { moveFloatingWindow } from '@/features/floating-window/geometry';
import { useBrowserFloat, type BrowserFloatState } from './browser-float-context';
import './browser-float.css';

type Manager = NonNullable<ReturnType<typeof useBrowserFloat>>;

function scopeLabel(scope: BrowserFloatState['scope']) {
  if (scope.scope === 'job') return '授权浏览器';
  if (scope.scope === 'account') return '账号浏览器';
  return '浏览器';
}

function popupQuery(scope: BrowserFloatState['scope']) {
  const query = new URLSearchParams({ auto: '1' });
  if (scope.scope) query.set('scope', scope.scope);
  if (scope.provider) query.set('provider', scope.provider);
  if (scope.accountRef) query.set('accountRef', scope.accountRef);
  if (scope.authJob) query.set('authJob', scope.authJob);
  if (scope.initialUrl) query.set('url', scope.initialUrl);
  return query.toString();
}

function BrowserFloatWindow({ manager }: { manager: Manager }) {
  const { state, close, minimize, setPosition } = manager;
  const { open, minimized, scope, position } = state;
  const panelRef = useRef<HTMLDivElement>(null);
  const dragRef = useRef<{ pointerId: number; startX: number; startY: number; x: number; y: number } | null>(null);
  const saveTimerRef = useRef<number | null>(null);

  // Persist CSS resizes without making every intermediate pixel a state update.
  useEffect(() => {
    if (!open || minimized) return undefined;
    const node = panelRef.current;
    if (!node || typeof ResizeObserver === 'undefined') return undefined;
    const observer = new ResizeObserver(() => {
      if (saveTimerRef.current !== null) window.clearTimeout(saveTimerRef.current);
      saveTimerRef.current = window.setTimeout(() => {
        const rect = node.getBoundingClientRect();
        setPosition({ width: Math.round(rect.width), height: Math.round(rect.height) });
      }, 160);
    });
    observer.observe(node);
    return () => {
      observer.disconnect();
      if (saveTimerRef.current !== null) window.clearTimeout(saveTimerRef.current);
      saveTimerRef.current = null;
    };
  }, [open, minimized, setPosition]);

  const onHeaderPointerDown = useCallback((event: React.PointerEvent<HTMLDivElement>) => {
    if (event.button !== 0 || !event.isPrimary) return;
    if ((event.target as HTMLElement).closest('button')) return;
    event.preventDefault();
    dragRef.current = {
      pointerId: event.pointerId,
      startX: event.clientX,
      startY: event.clientY,
      x: position.x,
      y: position.y,
    };
    event.currentTarget.setPointerCapture(event.pointerId);
  }, [position.x, position.y]);

  const onHeaderPointerMove = useCallback((event: React.PointerEvent<HTMLDivElement>) => {
    const drag = dragRef.current;
    const node = panelRef.current;
    if (!drag || drag.pointerId !== event.pointerId || !node) return;
    const next = moveFloatingWindow(
      { x: drag.x, y: drag.y, width: position.width, height: position.height },
      'move',
      event.clientX - drag.startX,
      event.clientY - drag.startY,
      window.innerWidth,
      window.innerHeight,
    );
    node.style.left = `${next.x}px`;
    node.style.top = `${next.y}px`;
  }, [position.width, position.height]);

  const onHeaderPointerUp = useCallback((event: React.PointerEvent<HTMLDivElement>) => {
    const drag = dragRef.current;
    if (!drag || drag.pointerId !== event.pointerId) return;
    dragRef.current = null;
    const node = panelRef.current;
    if (node) {
      const rect = node.getBoundingClientRect();
      setPosition({ x: Math.round(rect.left), y: Math.round(rect.top) });
    }
  }, [setPosition]);

  const detach = useCallback(() => {
    const url = `/ui/browser-window?${popupQuery(scope)}`;
    const popup = window.open(url, 'aih-browser-window', `popup=yes,width=${Math.round(position.width)},height=${Math.round(position.height)}`);
    if (!popup) return;
    // The detached window becomes the sole controller; the server has one slot.
    close();
  }, [close, position.height, position.width, scope]);

  const resizeRef = useRef<{ pointerId: number; startX: number; startY: number; width: number; height: number } | null>(null);
  const onResizePointerDown = useCallback((event: React.PointerEvent<HTMLSpanElement>) => {
    if (event.button !== 0 || !event.isPrimary) return;
    event.preventDefault();
    event.stopPropagation();
    resizeRef.current = {
      pointerId: event.pointerId,
      startX: event.clientX,
      startY: event.clientY,
      width: position.width,
      height: position.height,
    };
    event.currentTarget.setPointerCapture(event.pointerId);
  }, [position.height, position.width]);
  const onResizePointerMove = useCallback((event: React.PointerEvent<HTMLSpanElement>) => {
    const drag = resizeRef.current;
    const node = panelRef.current;
    if (!drag || drag.pointerId !== event.pointerId || !node) return;
    const next = moveFloatingWindow(
      { x: position.x, y: position.y, width: drag.width, height: drag.height },
      'se',
      event.clientX - drag.startX,
      event.clientY - drag.startY,
      window.innerWidth,
      window.innerHeight,
    );
    node.style.width = `${next.width}px`;
    node.style.height = `${next.height}px`;
  }, [position.x, position.y]);
  const onResizePointerUp = useCallback((event: React.PointerEvent<HTMLSpanElement>) => {
    const drag = resizeRef.current;
    if (!drag || drag.pointerId !== event.pointerId) return;
    resizeRef.current = null;
    const node = panelRef.current;
    if (node) {
      const rect = node.getBoundingClientRect();
      setPosition({ width: Math.round(rect.width), height: Math.round(rect.height) });
    }
  }, [setPosition]);

  if (!open) return null;

  if (minimized) {
    return (
      <div className="browser-float-dock">
        <button type="button" className="browser-float-restore" onClick={() => minimize(false)} title="恢复浏览器浮窗">
          <GlobalOutlined aria-hidden="true" />
          <span>浏览器</span>
        </button>
      </div>
    );
  }

  return (
    <div
      ref={panelRef}
      className="browser-float-window"
      style={{ left: position.x, top: position.y, width: position.width, height: position.height }}
      aria-label="浏览器浮窗"
    >
      <div
        className="browser-float-header"
        onPointerDown={onHeaderPointerDown}
        onPointerMove={onHeaderPointerMove}
        onPointerUp={onHeaderPointerUp}
        onPointerCancel={onHeaderPointerUp}
      >
        <span className="browser-float-title">
          <GlobalOutlined aria-hidden="true" />
          {scopeLabel(scope)}
        </span>
        <span className="browser-float-actions">
          <AppButton size="small" type="text" icon={<CompressOutlined />} title="最小化" onClick={() => minimize(true)} />
          <AppButton size="small" type="text" icon={<ExportOutlined />} title="分离为独立窗口" onClick={detach} />
          <AppButton size="small" type="text" icon={<CloseOutlined />} title="关闭并休眠浏览器" onClick={close} />
        </span>
      </div>
      <div className="browser-float-content">
        <BrowserView scope={scope} initialUrl={scope.initialUrl} embedded active />
      </div>
      <span
        className="browser-float-resize"
        role="separator"
        aria-label="调整浏览器浮窗大小"
        onPointerDown={onResizePointerDown}
        onPointerMove={onResizePointerMove}
        onPointerUp={onResizePointerUp}
        onPointerCancel={onResizePointerUp}
      />
    </div>
  );
}

export default function BrowserFloatHost() {
  const manager = useBrowserFloat();
  if (!manager) return null;
  return <BrowserFloatWindow manager={manager} />;
}
