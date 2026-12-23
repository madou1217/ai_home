import React, { useCallback, useEffect, useRef } from 'react';
import AppButton from '@/components/ui/AppButton';
import { CloseOutlined, CompressOutlined, ExportOutlined, GlobalOutlined, PlusOutlined } from '@ant-design/icons';
import BrowserView from '@/features/account-browser/BrowserView';
import { moveFloatingWindow } from '@/features/floating-window/geometry';
import { useBrowserFloat, type BrowserFloatTab } from './browser-float-context';
import './browser-float.css';

type Manager = NonNullable<ReturnType<typeof useBrowserFloat>>;

function popupQuery(scope: BrowserFloatTab['scope']) {
  const query = new URLSearchParams({ auto: '1' });
  if (scope.scope) query.set('scope', scope.scope);
  if (scope.provider) query.set('provider', scope.provider);
  if (scope.accountRef) query.set('accountRef', scope.accountRef);
  if (scope.authJob) query.set('authJob', scope.authJob);
  if (scope.instance) query.set('instance', scope.instance);
  if (scope.initialUrl) query.set('url', scope.initialUrl);
  return query.toString();
}

function BrowserFloatWindow({ manager }: { manager: Manager }) {
  const { state, open, close, minimize, setPosition, closeTab, activateTab } = manager;
  const { open: isOpen, minimized, tabs, activeTabId, position } = state;
  const activeTab = tabs.find((tab) => tab.id === activeTabId) || tabs[0] || null;
  const panelRef = useRef<HTMLDivElement>(null);
  const dragRef = useRef<{ pointerId: number; startX: number; startY: number; x: number; y: number } | null>(null);
  const saveTimerRef = useRef<number | null>(null);

  useEffect(() => {
    if (!isOpen || minimized) return undefined;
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
  }, [isOpen, minimized, setPosition]);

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
    if (!activeTab) return;
    const url = `/ui/browser-window?${popupQuery(activeTab.scope)}`;
    const popup = window.open(
      url,
      `aih-browser-window-${activeTab.id}`,
      `popup=yes,width=${Math.round(position.width)},height=${Math.round(position.height)}`,
    );
    if (!popup) return;
    // The detached window becomes the sole controller for its profile.
    closeTab(activeTab.id);
  }, [activeTab, closeTab, position.height, position.width]);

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

  if (!isOpen) return null;

  return (
    <>
      {minimized ? (
        <div className="browser-float-dock">
          <button type="button" className="browser-float-restore" onClick={() => minimize(false)} title="恢复指纹浏览器浮窗">
            <GlobalOutlined aria-hidden="true" />
            <span>指纹</span>
          </button>
        </div>
      ) : null}
      <div
        ref={panelRef}
        className="browser-float-window"
        style={{
          left: position.x,
          top: position.y,
          width: position.width,
          height: position.height,
          display: minimized ? 'none' : 'flex',
        }}
        aria-label="指纹浏览器浮窗"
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
          {activeTab?.title || '指纹浏览器'}
        </span>
        <span className="browser-float-actions">
          <AppButton size="small" type="text" icon={<CompressOutlined />} title="最小化" onClick={() => minimize(true)} />
          <AppButton size="small" type="text" icon={<ExportOutlined />} title="分离当前标签为独立窗口" onClick={detach} />
          <AppButton size="small" type="text" icon={<CloseOutlined />} title="关闭浮窗并休眠所有标签" onClick={close} />
        </span>
      </div>
      <div className="browser-float-tabs" role="tablist">
        {tabs.map((tab) => (
          <span
            key={tab.id}
            className={`browser-float-tab${tab.id === activeTab?.id ? ' is-active' : ''}`}
            role="tab"
            aria-selected={tab.id === activeTab?.id}
            data-browser-tab={tab.id}
            onClick={() => activateTab(tab.id)}
          >
            <span className="browser-float-tab-title">{tab.title}</span>
            <button
              type="button"
              className="browser-float-tab-close"
              title="关闭此标签"
              onClick={(event) => { event.stopPropagation(); closeTab(tab.id); }}
            >
              <CloseOutlined />
            </button>
          </span>
        ))}
        <button
          type="button"
          className="browser-float-tab-add"
          title="新建浏览器标签（独立资料）"
          onClick={() => open({ scope: 'task' })}
        >
          <PlusOutlined />
        </button>
      </div>
      <div className="browser-float-content">
        {tabs.map((tab) => (
          <div
            key={tab.id}
            className="browser-float-tab-pane"
            style={{ display: tab.id === activeTab?.id ? 'flex' : 'none' }}
          >
            <BrowserView
              scope={tab.scope}
              initialUrl={tab.scope.initialUrl}
              embedded
              active={!minimized && tab.id === activeTab?.id}
            />
          </div>
        ))}
      </div>
      <span
        className="browser-float-resize"
        role="separator"
        aria-label="调整指纹浏览器浮窗大小"
        onPointerDown={onResizePointerDown}
        onPointerMove={onResizePointerMove}
        onPointerUp={onResizePointerUp}
        onPointerCancel={onResizePointerUp}
      />
      </div>
    </>
  );
}

export default function BrowserFloatHost() {
  const manager = useBrowserFloat();
  if (!manager) return null;
  return <BrowserFloatWindow manager={manager} />;
}
