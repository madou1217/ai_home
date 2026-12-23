import React, { createContext, useCallback, useContext, useEffect, useMemo, useState } from 'react';
import type { BrowserSurfaceScope } from '@/features/account-browser/browser-view-client';

const STORAGE_KEY = 'aih:browser-float:v2';
const DEFAULT_SIZE = { width: 720, height: 560 };

export interface BrowserFloatTab {
  id: string;
  title: string;
  scope: BrowserSurfaceScope;
}

export interface BrowserFloatState {
  open: boolean;
  minimized: boolean;
  tabs: BrowserFloatTab[];
  activeTabId: string | null;
  position: { x: number; y: number; width: number; height: number };
}

interface BrowserFloatContextValue {
  state: BrowserFloatState;
  open: (scope: BrowserSurfaceScope) => void;
  close: () => void;
  minimize: (minimized: boolean) => void;
  setPosition: (position: Partial<BrowserFloatState['position']>) => void;
  closeTab: (id: string) => void;
  activateTab: (id: string) => void;
}

const BrowserFloatContext = createContext<BrowserFloatContextValue | null>(null);

function randomInstance() {
  try {
    if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') return crypto.randomUUID();
  } catch (_error) {
    // fall through to the hex fallback
  }
  return `i${Math.random().toString(16).slice(2)}${Date.now().toString(16)}`.slice(0, 32);
}

// Concurrent task tabs need separate profiles; job/account scopes are already
// keyed by their identity.
export function normalizeFloatScope(scope: BrowserSurfaceScope): BrowserSurfaceScope {
  if (scope.scope === 'account' || scope.scope === 'job') return scope;
  return { ...scope, scope: 'task', instance: scope.instance || randomInstance() };
}

export function floatScopeKey(scope: BrowserSurfaceScope) {
  return [scope.scope || 'task', scope.provider || '', scope.accountRef || '', scope.authJob || '', scope.instance || ''].join('\u001f');
}

function defaultTitle(scope: BrowserSurfaceScope, sequence: number) {
  if (scope.scope === 'job') return '授权浏览器';
  if (scope.scope === 'account') return scope.provider ? `账号 ${scope.provider}` : '账号浏览器';
  return `指纹浏览器 ${sequence}`;
}

function clampPosition(position: BrowserFloatState['position']): BrowserFloatState['position'] {
  const width = Math.max(420, Math.min(Number(position.width) || DEFAULT_SIZE.width, 1800));
  const height = Math.max(280, Math.min(Number(position.height) || DEFAULT_SIZE.height, 1200));
  const maxX = typeof window === 'undefined' ? 0 : Math.max(8, window.innerWidth - width - 8);
  const maxY = typeof window === 'undefined' ? 0 : Math.max(8, window.innerHeight - height - 8);
  return {
    width,
    height,
    x: Math.min(Math.max(8, Number(position.x) || 0), maxX || 0),
    y: Math.min(Math.max(8, Number(position.y) || 0), maxY || 0),
  };
}

function loadState(): BrowserFloatState {
  const fallback: BrowserFloatState = {
    open: false,
    minimized: false,
    tabs: [],
    activeTabId: null,
    position: { x: 0, y: 0, ...DEFAULT_SIZE },
  };
  if (typeof window === 'undefined') return fallback;
  try {
    const raw = window.localStorage.getItem(STORAGE_KEY)
      || window.localStorage.getItem('aih:browser-float:v1');
    if (!raw) return fallback;
    const parsed = JSON.parse(raw) as Partial<BrowserFloatState> & { scope?: BrowserSurfaceScope };
    const sourceTabs = Array.isArray(parsed.tabs) && parsed.tabs.length > 0
      ? parsed.tabs
      : parsed.scope
        ? [{ id: 'legacy', title: defaultTitle(parsed.scope, 1), scope: parsed.scope }]
        : [];
    const tabs: BrowserFloatTab[] = sourceTabs
      .filter((tab): tab is BrowserFloatTab => Boolean(tab && typeof tab === 'object' && tab.scope))
      .map((tab, index) => ({
        id: String(tab.id || `tab-${index}`),
        title: String(tab.title || defaultTitle(tab.scope, index + 1)),
        scope: normalizeFloatScope(tab.scope),
      }));
    const activeTabId = tabs.some((tab) => tab.id === parsed.activeTabId)
      ? parsed.activeTabId!
      : tabs[0]?.id || null;
    return {
      open: parsed.open === true && tabs.length > 0,
      minimized: parsed.minimized === true,
      tabs,
      activeTabId,
      position: clampPosition({ ...fallback.position, ...(parsed.position || {}) }),
    };
  } catch (_error) {
    return fallback;
  }
}

function saveState(state: BrowserFloatState) {
  try {
    window.localStorage.setItem(STORAGE_KEY, JSON.stringify(state));
  } catch (_error) {
    // A private window or blocked storage only loses the position hint.
  }
}

export function BrowserFloatProvider({ children }: { children: React.ReactNode }) {
  const [state, setState] = useState<BrowserFloatState>(loadState);
  useEffect(() => { saveState(state); }, [state]);

  const open = useCallback((scope: BrowserSurfaceScope) => {
    const normalized = normalizeFloatScope(scope);
    setState((current) => {
      const key = floatScopeKey(normalized);
      const existing = current.tabs.find((tab) => floatScopeKey(tab.scope) === key);
      if (existing) {
        return { ...current, open: true, minimized: false, activeTabId: existing.id };
      }
      const tab: BrowserFloatTab = {
        id: `tab-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`,
        title: defaultTitle(normalized, current.tabs.length + 1),
        scope: normalized,
      };
      return {
        ...current,
        open: true,
        minimized: false,
        tabs: [...current.tabs, tab],
        activeTabId: tab.id,
        position: clampPosition(current.position),
      };
    });
  }, []);

  const closeTab = useCallback((id: string) => {
    setState((current) => {
      const index = current.tabs.findIndex((tab) => tab.id === id);
      if (index < 0) return current;
      const tabs = current.tabs.filter((tab) => tab.id !== id);
      if (tabs.length === 0) return { ...current, open: false, minimized: false, tabs, activeTabId: null };
      const activeTabId = current.activeTabId === id
        ? tabs[Math.min(index, tabs.length - 1)].id
        : current.activeTabId;
      return { ...current, tabs, activeTabId };
    });
  }, []);

  const activateTab = useCallback((id: string) => {
    setState((current) => current.tabs.some((tab) => tab.id === id)
      ? { ...current, open: true, minimized: false, activeTabId: id }
      : current);
  }, []);

  const close = useCallback(() => {
    setState((current) => ({ ...current, open: false, minimized: false, tabs: [], activeTabId: null }));
  }, []);
  const minimize = useCallback((minimized: boolean) => {
    setState((current) => ({ ...current, minimized }));
  }, []);
  const setPosition = useCallback((position: Partial<BrowserFloatState['position']>) => {
    setState((current) => ({ ...current, position: clampPosition({ ...current.position, ...position }) }));
  }, []);

  const value = useMemo(() => ({
    state, open, close, minimize, setPosition, closeTab, activateTab,
  }), [state, open, close, minimize, setPosition, closeTab, activateTab]);
  return <BrowserFloatContext.Provider value={value}>{children}</BrowserFloatContext.Provider>;
}

// Returns null outside the app shell (for example the detached window), so
// callers can fall back to a plain route instead of breaking the page.
export function useBrowserFloat(): BrowserFloatContextValue | null {
  return useContext(BrowserFloatContext);
}
