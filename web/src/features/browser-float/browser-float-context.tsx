import React, { createContext, useCallback, useContext, useEffect, useMemo, useState } from 'react';
import type { BrowserSurfaceScope } from '@/features/account-browser/browser-view-client';

const STORAGE_KEY = 'aih:browser-float:v1';
const DEFAULT_SIZE = { width: 720, height: 560 };

export interface BrowserFloatState {
  open: boolean;
  minimized: boolean;
  scope: BrowserSurfaceScope;
  position: { x: number; y: number; width: number; height: number };
}

interface BrowserFloatContextValue {
  state: BrowserFloatState;
  open: (scope: BrowserSurfaceScope) => void;
  close: () => void;
  minimize: (minimized: boolean) => void;
  setPosition: (position: Partial<BrowserFloatState['position']>) => void;
}

const BrowserFloatContext = createContext<BrowserFloatContextValue | null>(null);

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
    scope: { scope: 'task' },
    position: { x: 0, y: 0, ...DEFAULT_SIZE },
  };
  if (typeof window === 'undefined') return fallback;
  try {
    const raw = window.localStorage.getItem(STORAGE_KEY);
    if (!raw) return fallback;
    const parsed = JSON.parse(raw) as Partial<BrowserFloatState>;
    const scope = parsed.scope && typeof parsed.scope === 'object' ? parsed.scope : fallback.scope;
    return {
      open: parsed.open === true,
      minimized: parsed.minimized === true,
      scope,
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
    setState((current) => ({
      ...current,
      open: true,
      minimized: false,
      scope,
      position: clampPosition(current.position),
    }));
  }, []);
  const close = useCallback(() => {
    setState((current) => ({ ...current, open: false, minimized: false }));
  }, []);
  const minimize = useCallback((minimized: boolean) => {
    setState((current) => ({ ...current, minimized }));
  }, []);
  const setPosition = useCallback((position: Partial<BrowserFloatState['position']>) => {
    setState((current) => ({ ...current, position: clampPosition({ ...current.position, ...position }) }));
  }, []);

  const value = useMemo(() => ({ state, open, close, minimize, setPosition }), [state, open, close, minimize, setPosition]);
  return <BrowserFloatContext.Provider value={value}>{children}</BrowserFloatContext.Provider>;
}

// Returns null outside the app shell (for example the detached window), so
// callers can fall back to a plain route instead of breaking the page.
export function useBrowserFloat(): BrowserFloatContextValue | null {
  return useContext(BrowserFloatContext);
}
