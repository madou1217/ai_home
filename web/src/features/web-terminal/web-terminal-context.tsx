import React, { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react';
import type { TerminalDirectorySession } from '@/services/api';
import { resolveActiveTransportTarget, subscribeTransportTargetChange } from '@/services/webui-auth-transport';
import { updateTerminalScope } from './web-terminal-scope';
import { isRunningNativeTmux, type useTerminalDirectory } from './use-terminal-directory';
import { useTerminalAvailability } from './use-terminal-availability';
import {
  isFloatingHostTab,
  isFloatingViewerVisible,
  normalizeTabOrigin,
  promoteTabOrigin,
  shouldPollTerminalDirectory,
  type WebTerminalTabOrigin,
} from './web-terminal-lifecycle';
import { useTerminalOverviewOwnership } from './web-terminal-route-ownership';

export type WebTerminalTabKind = 'account-cli' | 'shell';

export interface WebTerminalTab {
  id: string;
  sessionKey: string;
  label: string;
  cwd: string;
  serverId: string;
  kind: WebTerminalTabKind;
  origin?: WebTerminalTabOrigin;
  harness?: string;
  model?: string;
  nativeSessionId?: string;
  /** One-shot command typed into a freshly opened shell (resume/attach helper). */
  initialCommand?: string;
}
interface WebTerminalLayoutState {
  tabs: WebTerminalTab[];
  activeTabId: string;
  minimized: boolean;
  layout: 'tabs' | 'sidebar' | 'gallery';
  position: { x: number; y: number; width: number; height: number };
}
interface StoredState {
  version: 1;
  servers: Record<string, WebTerminalLayoutState>;
}

export interface OpenWebTerminalTabInput {
  sessionKey: string;
  label: string;
  cwd?: string;
  serverId?: string;
  kind?: WebTerminalTabKind;
  origin?: WebTerminalTabOrigin;
  harness?: string;
  model?: string;
  nativeSessionId?: string;
  initialCommand?: string;
}

interface WebTerminalManagerValue extends WebTerminalLayoutState {
  serverId: string;
  overviewVisible: boolean;
  floatingOpen: boolean;
  floatingTabs: WebTerminalTab[];
  focusRequestSeq: number;
  setOverviewVisible: (visible: boolean) => void;
  openTab: (input: OpenWebTerminalTabInput) => void;
  isScopeLive: () => boolean;
  openVerifiedNativeTab: (session: TerminalDirectorySession) => boolean;
  adoptSessions: (inputs: OpenWebTerminalTabInput[]) => void;
  unavailableTabs: WebTerminalTab[];
  /** 连续两次目录快照都确认服务端已不存在的 project-shell 会话键。 */
  goneShellKeys: ReadonlySet<string>;
  directory: ReturnType<typeof useTerminalDirectory>;
  closeTab: (id: string, dormantTab?: WebTerminalTab) => void;
  closeAll: () => void;
  setActiveTab: (id: string) => void;
  setMinimized: (value: boolean) => void;
  setLayout: (layout: WebTerminalLayoutState['layout']) => void;
  setPosition: (position: Partial<WebTerminalLayoutState['position']>) => void;
}

const STORAGE_KEY = 'aih:web-terminal-global:v1';
const DEFAULT_WIDTH = 900;
const DEFAULT_STATE: WebTerminalLayoutState = {
  tabs: [],
  activeTabId: '',
  minimized: true,
  layout: 'gallery',
  position: { x: 0, y: 0, width: DEFAULT_WIDTH, height: 420 }
};

const WebTerminalManagerContext = createContext<WebTerminalManagerValue | null>(null);

function currentTerminalScope() {
  const { serverId, scopeKey } = resolveActiveTransportTarget();
  return { serverId: serverId.trim() || 'local', scopeKey };
}

function normalizeTab(value: unknown, serverId: string): WebTerminalTab | null {
  if (!value || typeof value !== 'object') return null;
  const item = value as Partial<WebTerminalTab>;
  const sessionKey = String(item.sessionKey || '').trim();
  if (!sessionKey) return null;
  return {
    id: String(item.id || sessionKey).trim() || sessionKey,
    sessionKey,
    label: String(item.label || 'Web Terminal').trim() || 'Web Terminal',
    cwd: String(item.cwd || ''),
    serverId: String(item.serverId || serverId).trim() || serverId,
    kind: item.kind === 'account-cli' ? 'account-cli' : 'shell',
    origin: normalizeTabOrigin(item.origin),
    harness: String(item.harness || '').trim() || undefined,
    model: String(item.model || '').trim() || undefined,
    nativeSessionId: String(item.nativeSessionId || '').trim() || undefined
  };
}

function normalizeState(value: unknown, serverId: string): WebTerminalLayoutState {
  if (!value || typeof value !== 'object') return { ...DEFAULT_STATE, position: { ...DEFAULT_STATE.position } };
  const item = value as Partial<WebTerminalLayoutState>;
  const tabs = Array.isArray(item.tabs)
    ? item.tabs.map((tab) => normalizeTab(tab, serverId)).filter((tab): tab is WebTerminalTab => Boolean(tab))
    : [];
  const activeTabId = tabs.some((tab) => tab.id === item.activeTabId)
    ? String(item.activeTabId)
    : (tabs[0]?.id || '');
  const sourcePosition = item.position && typeof item.position === 'object' ? item.position : {};
  const x = Number((sourcePosition as { x?: number }).x);
  const y = Number((sourcePosition as { y?: number }).y);
  const width = Number((sourcePosition as { width?: number }).width);
  const height = Number((sourcePosition as { height?: number }).height);
  return {
    tabs,
    activeTabId,
    minimized: item.minimized !== false,
    layout: item.layout === 'sidebar' || item.layout === 'tabs' ? item.layout : 'gallery',
    position: {
      x: Number.isFinite(x) ? x : 0,
      y: Number.isFinite(y) ? y : 0,
      width: Number.isFinite(width) && width > 0 ? width : DEFAULT_WIDTH,
      height: Number.isFinite(height) && height > 0 ? height : 420
    }
  };
}

function readStoredState(serverId: string): WebTerminalLayoutState {
  if (typeof window === 'undefined') return { ...DEFAULT_STATE, position: { ...DEFAULT_STATE.position } };
  try {
    const parsed = JSON.parse(window.localStorage.getItem(STORAGE_KEY) || 'null') as StoredState | null;
    if (parsed?.version === 1 && parsed.servers) return normalizeState(parsed.servers[serverId], serverId);
    // One-time migration from the old account-only single launch record.
    const legacy = JSON.parse(window.localStorage.getItem('aih:account-web-terminal:v1') || 'null');
    const migrated = normalizeTab(legacy, serverId);
    if (migrated) {
      const accountTab = { ...migrated, kind: 'account-cli' as const, origin: 'explicit' as const };
      return { ...DEFAULT_STATE, tabs: [accountTab], activeTabId: accountTab.id, position: { ...DEFAULT_STATE.position } };
    }
  } catch (_error) {
    // Browser storage can be disabled or contain an interrupted write.
  }
  return { ...DEFAULT_STATE, position: { ...DEFAULT_STATE.position } };
}

function persistState(serverId: string, state: WebTerminalLayoutState): void {
  if (typeof window === 'undefined') return;
  try {
    const parsed = JSON.parse(window.localStorage.getItem(STORAGE_KEY) || 'null') as Partial<StoredState> | null;
    const stored: StoredState = {
      version: 1,
      servers: parsed?.version === 1 && parsed.servers ? parsed.servers : {}
    };
    stored.servers[serverId] = state;
    window.localStorage.setItem(STORAGE_KEY, JSON.stringify(stored));
    window.localStorage.removeItem('aih:account-web-terminal:v1');
  } catch (_error) {
    // Keep PTY operation usable when localStorage is unavailable.
  }
}

function makeTabId(sessionKey: string): string {
  return `web-terminal:${sessionKey}`;
}

export function WebTerminalManagerProvider({ children }: { children: React.ReactNode }) {
  const { overviewVisible, setOverviewVisible, isOverviewVisible } = useTerminalOverviewOwnership();
  const [{ serverId, scopeKey, serverGeneration, state }, setScopedState] = useState(() => {
    const scope = currentTerminalScope();
    return { ...scope, serverGeneration: 1, state: readStoredState(scope.serverId) };
  });
  // Transient explicit user intent for the global floating viewer, fenced by
  // both serverId and monotonic serverGeneration (rejects stale A -> B and A -> B -> A).
  const [floatingIntent, setFloatingIntent] = useState<{
    open: boolean;
    serverId: string;
    serverGeneration: number;
    focusSeq: number;
    // A window card wakes only its own viewer, not the entire saved layout.
    viewerKeys?: ReadonlySet<string>;
  }>({ open: false, serverId: '', serverGeneration: 0, focusSeq: 0 });

  const liveServerScopeRef = useRef({ serverId, scopeKey, generation: serverGeneration });
  // Close over the issuing generation, not just the active profile ID. A profile
  // can change endpoint in place or switch away and back before React renders.
  const isScopeLive = useCallback(() => {
    const current = currentTerminalScope();
    return liveServerScopeRef.current.generation === serverGeneration
      && current.serverId === serverId && current.scopeKey === scopeKey;
  }, [scopeKey, serverGeneration, serverId]);

  const floatingOpenForServer = (
    floatingIntent.open
    && floatingIntent.serverId === serverId
    && floatingIntent.serverGeneration === serverGeneration
  );
  const viewerKeys = floatingOpenForServer ? floatingIntent.viewerKeys : undefined;
  const viewerTabs = useMemo(() => viewerKeys
    ? state.tabs.filter((tab) => viewerKeys.has(tab.sessionKey))
    : state.tabs, [state.tabs, viewerKeys]);
  const directoryEnabled = shouldPollTerminalDirectory({
    overviewVisible,
    floatingOpen: floatingOpenForServer,
    tabs: viewerTabs,
  });

  const { directory, interactiveTabs, unavailableTabs, isUnavailable, goneShellKeys, admitNativeSessions } = useTerminalAvailability(
    serverId,
    state.tabs,
    directoryEnabled,
    serverGeneration,
    viewerKeys,
  );

  const floatingTabs = useMemo(() => viewerKeys
    ? interactiveTabs.filter((tab) => viewerKeys.has(tab.sessionKey))
    : interactiveTabs, [interactiveTabs, viewerKeys]);
  const mountedTabsRef = useRef(floatingTabs);
  mountedTabsRef.current = floatingTabs;
  const hasStoredFloatingTabs = viewerTabs.some((tab) => tab.serverId === serverId && isFloatingHostTab(tab));
  const hasInteractiveFloatingTabs = floatingTabs.some((tab) => tab.serverId === serverId && isFloatingHostTab(tab));

  // Showing an embedded viewer, switching servers, or closing the last explicit
  // floating tab clears transient floating viewer intent so navigating away
  // never wakes the global host unprompted.
  useEffect(() => {
    setFloatingIntent((prev) => {
      if (!prev.open) return prev;
      if (
        overviewVisible
        || prev.serverId !== serverId
        || prev.serverGeneration !== serverGeneration
        || !hasStoredFloatingTabs
      ) {
        return { ...prev, open: false, serverId: '', serverGeneration: 0 };
      }
      return prev;
    });
  }, [hasStoredFloatingTabs, overviewVisible, serverGeneration, serverId]);

  // Server selection can change without remounting the application shell. Swap
  // to that server's persisted terminal layout and bump monotonic serverGeneration
  // synchronously so stale async callbacks from A (even after A -> B -> A) are fenced.
  useEffect(() => {
    const syncScope = () => {
      const next = currentTerminalScope();
      const previous = liveServerScopeRef.current;
      if (previous.serverId === next.serverId && previous.scopeKey === next.scopeKey) return;
      const nextServerId = next.serverId;
      const nextGeneration = previous.generation + 1;
      liveServerScopeRef.current = { ...next, generation: nextGeneration };
      setScopedState((current) => (current.serverId === nextServerId && current.serverGeneration === nextGeneration
        ? current
        : { ...next, serverGeneration: nextGeneration, state: readStoredState(nextServerId) }));
      setFloatingIntent((prev) => (prev.open && (prev.serverId !== nextServerId || prev.serverGeneration !== nextGeneration)
        ? { ...prev, open: false, serverId: '', serverGeneration: 0 }
        : prev));
    };
    syncScope();
    return subscribeTransportTargetChange(syncScope);
  }, []);

  const update = useCallback((next: WebTerminalLayoutState | ((current: WebTerminalLayoutState) => WebTerminalLayoutState)) => {
    setScopedState((current) => {
      const change = typeof next === 'function' ? next : () => next;
      const updated = updateTerminalScope(current, serverId, change, readStoredState, persistState);
      return updated === current ? current : { ...current, state: updated.state };
    });
  }, [serverId]);

  const openTab = useCallback((input: OpenWebTerminalTabInput, fromWindow = false) => {
    const sessionKey = String(input.sessionKey || '').trim();
    if (!sessionKey) return;
    const issuedServerId = serverId;
    const issuedGeneration = serverGeneration;
    const targetServerId = String(input.serverId || issuedServerId).trim() || issuedServerId;
    const native = sessionKey.startsWith('native:');
    if (native && (targetServerId !== issuedServerId || !isScopeLive())) return;
    const openingInOverview = isOverviewVisible();
    const requestedOrigin: WebTerminalTabOrigin = input.origin || (openingInOverview ? 'adopted' : 'explicit');
    const canActivateFloating = (
      !openingInOverview
      && requestedOrigin === 'explicit'
      && targetServerId === issuedServerId
      && isScopeLive()
    );
    const tab: WebTerminalTab = {
      id: makeTabId(sessionKey),
      sessionKey,
      label: String(input.label || 'Web Terminal').trim() || 'Web Terminal',
      cwd: String(input.cwd || ''),
      serverId: targetServerId,
      kind: native ? 'account-cli' : input.kind || 'account-cli',
      origin: requestedOrigin,
      harness: String(input.harness || '').trim() || undefined,
      model: String(input.model || '').trim() || undefined,
      nativeSessionId: String(input.nativeSessionId || '').trim() || undefined,
      initialCommand: native ? undefined : String(input.initialCommand || '').trim() || undefined
    };
    setScopedState((current) => {
      // A verified viewer is not a background launch. Never persist a late
      // result into either device's layout, even on a batched A -> B -> A.
      if (native && (current.serverGeneration !== issuedGeneration || !isScopeLive())) return current;
      // Other launches may finish after a switch; preserve the originating layout.
      const updated = updateTerminalScope(current, targetServerId, (targetState) => {
        // Include dormant/adopted tabs and keep their original (possibly legacy) IDs.
        const existing = targetState.tabs.findIndex((item) => native
          ? item.serverId === targetServerId && item.sessionKey === sessionKey
          : item.id === tab.id);
        const previous = targetState.tabs[existing];
        const origin = promoteTabOrigin(previous?.origin, requestedOrigin);
        let tabs = targetState.tabs;
        if (!previous) {
          tabs = [...tabs, tab];
        } else if (!native || previous.origin !== origin || previous.kind !== 'account-cli' || previous.initialCommand) {
          // Focusing an existing tmux viewer must not overwrite its label/model
          // or replay a legacy shell command. Keep the tab list stable on refocus.
          tabs = tabs.slice();
          tabs[existing] = native
            ? { ...previous, origin, kind: 'account-cli', initialCommand: undefined }
            : { ...previous, ...tab, origin };
        }
        const activeTabId = previous?.id ?? tab.id;
        const minimized = canActivateFloating ? false : targetState.minimized;
        if (tabs === targetState.tabs && activeTabId === targetState.activeTabId && minimized === targetState.minimized) {
          return targetState;
        }
        return { ...targetState, tabs, activeTabId, minimized };
      }, readStoredState, persistState);
      return updated === current ? current : { ...current, state: updated.state };
    });
    if (canActivateFloating) {
      // Keep existing viewers, but do not wake a dormant sibling on the next poll.
      const mounted = mountedTabsRef.current;
      setFloatingIntent((prev) => {
        const alreadyOpen = prev.open && prev.serverId === issuedServerId && prev.serverGeneration === issuedGeneration;
        let keys = alreadyOpen ? prev.viewerKeys : undefined;
        if (fromWindow && !keys) {
          keys = new Set(alreadyOpen ? mounted.filter(isFloatingHostTab).map((item) => item.sessionKey) : []);
        }
        return {
          open: true,
          serverId: issuedServerId,
          serverGeneration: issuedGeneration,
          focusSeq: prev.focusSeq + 1,
          viewerKeys: keys && !keys.has(sessionKey) ? new Set(keys).add(sessionKey) : keys,
        };
      });
    }
  }, [isOverviewVisible, isScopeLive, serverGeneration, serverId]);

  const openVerifiedNativeTab = useCallback((session: TerminalDirectorySession): boolean => {
    if (!isScopeLive() || isOverviewVisible() || !isRunningNativeTmux(session)) return false;
    // Admit and activate in the same render. Otherwise a dormant tab can miss
    // its focus request while the next directory poll is still pending.
    admitNativeSessions([session]);
    openTab({
      serverId, sessionKey: session.sessionKey, kind: 'account-cli', origin: 'explicit',
      label: session.label, cwd: session.cwd, harness: session.provider, nativeSessionId: session.nativeSessionId,
    }, true);
    return true;
  }, [admitNativeSessions, isOverviewVisible, isScopeLive, openTab, serverId]);

  const closeTab = useCallback((id: string, dormantTab?: WebTerminalTab) => {
    if (!isScopeLive()) return;
    update((current) => {
      const selected = current.tabs.find((tab) => tab.id === id);
      if (!selected || selected.serverId !== serverId || !isScopeLive()) return current;
      // A delayed local-only dismissal must never remove a restored/replaced tab.
      if (dormantTab ? selected !== dormantTab || !isUnavailable(selected.sessionKey) : isUnavailable(selected.sessionKey)) return current;
      const tabs = current.tabs.filter((tab) => tab.id !== id);
      return { ...current, tabs, activeTabId: current.activeTabId === id ? (tabs[tabs.length - 1]?.id || '') : current.activeTabId };
    });
  }, [isScopeLive, isUnavailable, serverId, update]);

  // 连续两次目录快照都确认服务端已不存在该 shell：直接移除，不留失效标签。
  useEffect(() => {
    if (!goneShellKeys.size) return;
    update((current) => {
      const tabs = current.tabs.filter((tab) => !goneShellKeys.has(tab.sessionKey));
      if (tabs.length === current.tabs.length) return current;
      const activeTabId = tabs.some((tab) => tab.id === current.activeTabId)
        ? current.activeTabId
        : (tabs[tabs.length - 1]?.id || '');
      return { ...current, tabs, activeTabId };
    });
  }, [goneShellKeys, update]);

  const adoptSessions = useCallback((inputs: OpenWebTerminalTabInput[]) => {
    update((current) => {
      const tabs = current.tabs.slice();
      let changed = false;
      for (const input of inputs) {
        if (!input.sessionKey) continue;
        const existing = tabs.findIndex((tab) => tab.sessionKey === input.sessionKey);
        if (existing >= 0) {
          if (!tabs[existing].nativeSessionId && input.nativeSessionId) {
            tabs[existing] = { ...tabs[existing], nativeSessionId: input.nativeSessionId };
            changed = true;
          }
          continue;
        }
        tabs.push({
          id: makeTabId(input.sessionKey),
          sessionKey: input.sessionKey,
          serverId,
          label: input.label,
          cwd: input.cwd || '',
          kind: input.kind || 'account-cli',
          origin: 'adopted',
          harness: input.harness,
          nativeSessionId: input.nativeSessionId,
          initialCommand: input.initialCommand,
        });
        changed = true;
      }
      return changed ? { ...current, tabs, activeTabId: current.activeTabId || tabs[0]?.id || '' } : current;
    });
  }, [serverId, update]);

  const closeAll = useCallback(() => {
    const closed = new Set(interactiveTabs.map((tab) => tab.id));
    update((current) => {
      const tabs = current.tabs.filter((tab) => !closed.has(tab.id) || isUnavailable(tab.sessionKey));
      return { ...current, tabs, activeTabId: tabs.some((tab) => tab.id === current.activeTabId) ? current.activeTabId : tabs[0]?.id || '' };
    });
  }, [interactiveTabs, isUnavailable, update]);

  const setActiveTab = useCallback((id: string) => {
    const issuedServerId = serverId;
    const issuedGeneration = serverGeneration;
    if (!isScopeLive()) return;
    const outsideOverview = !isOverviewVisible();
    update((current) => {
      const idx = current.tabs.findIndex((tab) => tab.id === id);
      if (idx < 0) return current;
      const targetTab = current.tabs[idx];
      if (!outsideOverview || targetTab.origin === 'explicit') {
        return current.activeTabId === id ? current : { ...current, activeTabId: id };
      }
      const tabs = current.tabs.slice();
      tabs[idx] = { ...targetTab, origin: 'explicit' };
      return { ...current, tabs, activeTabId: id };
    });
    if (outsideOverview) {
      const key = state.tabs.find((tab) => tab.id === id)?.sessionKey;
      setFloatingIntent((prev) => {
        if (!prev.open || prev.serverId !== issuedServerId || prev.serverGeneration !== issuedGeneration) return prev;
        const keys = prev.viewerKeys;
        return { ...prev, focusSeq: prev.focusSeq + 1, viewerKeys: keys && key && !keys.has(key) ? new Set(keys).add(key) : keys };
      });
    }
  }, [isOverviewVisible, isScopeLive, serverGeneration, serverId, state.tabs, update]);

  const setMinimized = useCallback((value: boolean) => {
    const issuedServerId = serverId;
    const issuedGeneration = serverGeneration;
    if (!isScopeLive()) return;
    update((current) => (current.minimized === value ? current : { ...current, minimized: value }));
    if (value) {
      setFloatingIntent((prev) => (prev.open ? { ...prev, open: false, serverId: '', serverGeneration: 0 } : prev));
      return;
    }
    if (!isOverviewVisible()) {
      setFloatingIntent((prev) => ({
        open: true,
        serverId: issuedServerId,
        serverGeneration: issuedGeneration,
        focusSeq: prev.focusSeq + 1,
      }));
    }
  }, [isOverviewVisible, isScopeLive, serverGeneration, serverId, update]);

  const setLayout = useCallback((layout: WebTerminalLayoutState['layout']) => update((current) => ({ ...current, layout })), [update]);
  const setPosition = useCallback((position: Partial<WebTerminalLayoutState['position']>) => update((current) => ({
    ...current,
    position: { ...current.position, ...position }
  })), [update]);

  const floatingVisible = isFloatingViewerVisible({
    floatingOpen: floatingIntent.open,
    floatingServerId: floatingIntent.serverId,
    floatingServerGeneration: floatingIntent.serverGeneration,
    currentServerId: serverId,
    currentServerGeneration: serverGeneration,
    overviewVisible,
    hasFloatingTabs: hasInteractiveFloatingTabs,
  });

  const value = useMemo<WebTerminalManagerValue>(() => ({
    ...state,
    minimized: !floatingVisible,
    tabs: interactiveTabs,
    unavailableTabs: viewerKeys ? unavailableTabs.filter((tab) => viewerKeys.has(tab.sessionKey)) : unavailableTabs,
    goneShellKeys,
    activeTabId: interactiveTabs.some((tab) => tab.id === state.activeTabId) ? state.activeTabId : interactiveTabs[0]?.id || '',
    serverId,
    overviewVisible,
    floatingOpen: floatingOpenForServer,
    floatingTabs,
    focusRequestSeq: floatingIntent.focusSeq,
    setOverviewVisible,
    openTab,
    isScopeLive,
    openVerifiedNativeTab,
    adoptSessions,
    directory,
    closeTab,
    closeAll,
    setActiveTab,
    setMinimized,
    setLayout,
    setPosition
  }), [adoptSessions, closeAll, closeTab, directory, floatingIntent.focusSeq, floatingOpenForServer, floatingTabs, floatingVisible, goneShellKeys, interactiveTabs, isScopeLive, openTab, openVerifiedNativeTab, overviewVisible, serverId, setActiveTab, setLayout, setMinimized, setOverviewVisible, setPosition, state, unavailableTabs, viewerKeys]);
  return <WebTerminalManagerContext.Provider value={value}>{children}</WebTerminalManagerContext.Provider>;
}

export function useWebTerminalManager(): WebTerminalManagerValue {
  const value = useContext(WebTerminalManagerContext);
  if (!value) throw new Error('useWebTerminalManager must be used inside WebTerminalManagerProvider');
  return value;
}
