import type {
  Dispatch,
  MutableRefObject,
  SetStateAction,
} from 'react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { message } from 'antd';
import { sessionsAPI } from '@/services/api';
import {
  CHAT_PROJECT_LIST_LOAD_MESSAGE_KEY,
  clearLoadFailureMessage,
  showLoadFailureMessage,
} from '@/services/load-failure-message.js';
import type { AggregatedProject } from '@/types';
import { readCachedProjects } from './chat-cache';
import type { PersistedChatSelection } from './runtime-types';

type ProjectWatch = ReturnType<typeof sessionsAPI.watchProjects>;
type ApplyProjectSnapshot = (
  projects: AggregatedProject[],
  selection?: PersistedChatSelection,
) => AggregatedProject[];

interface ProjectCatalogTransportOptions {
  readonly enabled: boolean;
  readonly activeRef: MutableRefObject<boolean>;
  readonly initialSelection: PersistedChatSelection;
  readonly applyProjectSnapshot: ApplyProjectSnapshot;
  readonly setLoadingProjects: Dispatch<SetStateAction<boolean>>;
  readonly setPassiveRunningSessionKeys: Dispatch<SetStateAction<Set<string>>>;
}

export interface ProjectCatalogTransport {
  readonly hasFreshSnapshot: boolean;
  readonly loadProjects: (selection?: PersistedChatSelection) => Promise<void>;
  readonly cancelPendingSelection: () => void;
  readonly pauseProjectWatch: () => void;
  readonly resumeProjectWatch: () => void;
}

export function useProjectCatalogTransport({
  enabled,
  activeRef,
  initialSelection,
  applyProjectSnapshot,
  setLoadingProjects,
  setPassiveRunningSessionKeys,
}: ProjectCatalogTransportOptions): ProjectCatalogTransport {
  const [hasFreshSnapshot, setHasFreshSnapshot] = useState(false);
  const pendingSelectionRef = useRef<PersistedChatSelection>(initialSelection);
  const snapshotReceivedAtRef = useRef(0);
  const httpRequestRef = useRef(0);
  const refreshFallbackTimerRef = useRef<number | null>(null);
  const watchRef = useRef<ProjectWatch | null>(null);
  const watchReconnectTimerRef = useRef<number | null>(null);
  const loadProjectsRef = useRef<ProjectCatalogTransport['loadProjects']>(async () => {});
  const resumeWatchRef = useRef<ProjectCatalogTransport['resumeProjectWatch']>(() => {});

  const clearRefreshFallbackTimer = useCallback((): void => {
    if (refreshFallbackTimerRef.current === null) return;
    window.clearTimeout(refreshFallbackTimerRef.current);
    refreshFallbackTimerRef.current = null;
  }, []);
  // HTTP 兜底和 watch 共用一次性选择。只在收到快照时读取，不能重放请求发起时的旧会话。
  const cancelPendingSelection = useCallback(() => {
    pendingSelectionRef.current = {};
  }, []);
  const applyFreshSnapshot = useCallback((projects: AggregatedProject[]) => {
    const selection = pendingSelectionRef.current;
    const applied = applyProjectSnapshot(projects, selection);
    setHasFreshSnapshot(true);
    // 新登记的远程目录可能晚于第一份快照；只在项目出现或用户另选时消费。
    if (selection.sessionId || !selection.projectPath
      || applied.some((project) => project.path === selection.projectPath)) {
      cancelPendingSelection();
    }
  }, [applyProjectSnapshot, cancelPendingSelection]);
  const loadProjectsFromHttp = useCallback(async (): Promise<void> => {
    clearRefreshFallbackTimer();
    const requestId = ++httpRequestRef.current;
    const snapshotReceivedAt = snapshotReceivedAtRef.current;
    setLoadingProjects(true);
    try {
      const projects = await sessionsAPI.getAllProjects();
      if (requestId !== httpRequestRef.current
        || snapshotReceivedAt !== snapshotReceivedAtRef.current) return;
      snapshotReceivedAtRef.current = Date.now();
      clearLoadFailureMessage(message, CHAT_PROJECT_LIST_LOAD_MESSAGE_KEY);
      applyFreshSnapshot(projects);
    } catch (_error) {
      if (requestId === httpRequestRef.current
        && snapshotReceivedAt === snapshotReceivedAtRef.current) {
        showLoadFailureMessage(message, CHAT_PROJECT_LIST_LOAD_MESSAGE_KEY, '加载项目失败');
      }
    } finally {
      if (requestId === httpRequestRef.current) {
        setLoadingProjects(false);
        clearRefreshFallbackTimer();
      }
    }
  }, [applyFreshSnapshot, clearRefreshFallbackTimer, setLoadingProjects]);
  const loadProjects = useCallback(async (
    selection: PersistedChatSelection = {},
  ): Promise<void> => {
    if (selection.sessionId || selection.projectPath) pendingSelectionRef.current = selection;
    clearRefreshFallbackTimer();
    if (watchRef.current && snapshotReceivedAtRef.current > 0) {
      const previousSnapshotAt = snapshotReceivedAtRef.current;
      setLoadingProjects(true);
      // Arm the fallback before requesting a snapshot: the watch may fail,
      // or deliver the snapshot, before the HTTP acknowledgement returns.
      const fallback = window.setTimeout(() => {
        if (refreshFallbackTimerRef.current === fallback && snapshotReceivedAtRef.current === previousSnapshotAt) {
          void loadProjectsFromHttp();
        }
      }, 2000);
      refreshFallbackTimerRef.current = fallback;
      try {
        await sessionsAPI.requestProjectsSnapshot();
        return;
      } catch {
        if (refreshFallbackTimerRef.current !== fallback) return;
        clearRefreshFallbackTimer();
      }
    }
    await loadProjectsFromHttp();
  }, [clearRefreshFallbackTimer, loadProjectsFromHttp, setLoadingProjects]);
  loadProjectsRef.current = loadProjects;

  const pauseProjectWatch = useCallback((): void => {
    if (watchReconnectTimerRef.current !== null) {
      window.clearTimeout(watchReconnectTimerRef.current);
      watchReconnectTimerRef.current = null;
    }
    clearRefreshFallbackTimer();
    const watch = watchRef.current;
    watchRef.current = null;
    watch?.close();
  }, [clearRefreshFallbackTimer]);
  const resumeProjectWatch = useCallback((): void => {
    if (!enabled || typeof window === 'undefined') return;
    pauseProjectWatch();
    const watch = sessionsAPI.watchProjects({
      onSnapshot: ({ projects }) => {
        if (!activeRef.current || watchRef.current !== watch) return;
        snapshotReceivedAtRef.current = Date.now();
        clearLoadFailureMessage(message, CHAT_PROJECT_LIST_LOAD_MESSAGE_KEY);
        setLoadingProjects(false);
        clearRefreshFallbackTimer();
        applyFreshSnapshot(projects);
      },
      onRuntime: (runningSessionKeys) => {
        if (activeRef.current && watchRef.current === watch) {
          setPassiveRunningSessionKeys(runningSessionKeys);
        }
      },
      onConnected: () => {
        if (!activeRef.current || watchRef.current !== watch) return;
        if (snapshotReceivedAtRef.current === 0) setLoadingProjects(true);
      },
      onError: () => {
        if (!activeRef.current || watchRef.current !== watch) {
          watch.close();
          return;
        }
        watch.close();
        if (watchRef.current === watch) watchRef.current = null;
        if (watchReconnectTimerRef.current !== null) {
          window.clearTimeout(watchReconnectTimerRef.current);
        }
        watchReconnectTimerRef.current = window.setTimeout(() => {
          watchReconnectTimerRef.current = null;
          if (document.visibilityState !== 'hidden') resumeWatchRef.current();
        }, 1500);
        if (snapshotReceivedAtRef.current === 0 || refreshFallbackTimerRef.current !== null) {
          void loadProjectsRef.current(pendingSelectionRef.current);
        }
      },
    });
    watchRef.current = watch;
  }, [
    activeRef,
    applyFreshSnapshot,
    enabled,
    clearRefreshFallbackTimer,
    pauseProjectWatch,
    setLoadingProjects,
    setPassiveRunningSessionKeys,
  ]);
  resumeWatchRef.current = resumeProjectWatch;

  useEffect(() => {
    setHasFreshSnapshot(false);
    if (!enabled) return;
    activeRef.current = true;
    snapshotReceivedAtRef.current = 0;
    const cachedProjects = readCachedProjects();
    if (cachedProjects.length > 0) {
      // Never replay a consumed deep link when switching back from Chat.
      applyProjectSnapshot(cachedProjects, pendingSelectionRef.current);
      setLoadingProjects(false);
    } else {
      setLoadingProjects(true);
    }
    resumeProjectWatch();
    refreshFallbackTimerRef.current = window.setTimeout(() => {
      if (snapshotReceivedAtRef.current === 0) {
        void loadProjectsFromHttp();
      }
    }, cachedProjects.length > 0 ? 800 : 2500);
    return () => {
      activeRef.current = false;
      httpRequestRef.current += 1;
      pauseProjectWatch();
    };
  }, [
    activeRef,
    applyProjectSnapshot,
    enabled,
    loadProjectsFromHttp,
    pauseProjectWatch,
    resumeProjectWatch,
    setLoadingProjects,
  ]);

  return { hasFreshSnapshot: enabled && hasFreshSnapshot, loadProjects, cancelPendingSelection, pauseProjectWatch, resumeProjectWatch };
}
