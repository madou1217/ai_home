import { useState, useEffect, useMemo, useRef } from 'react';
import { history } from '@umijs/max';
import {
  PlusOutlined, FolderOpenOutlined, InboxOutlined, ReloadOutlined, FolderOutlined, LoadingOutlined
} from '@ant-design/icons';
import { getPinnedSessionIds, setPinnedSessionId } from '../chat/pin-session-state';
import { crossTabSync } from '@/services/cross-tab-session-sync';
import SessionRelativeTime from '../chat/SessionRelativeTime';
import type {
  AggregatedProject,
  Provider,
  ProviderSessionLifecycleCapability,
  Session
} from '@/types';
import { sessionsAPI } from '@/services/api';
import ProviderIcon from '../chat/ProviderIcon';
import MobileBackButton from './MobileBackButton';
import {
  getRunningProviders,
  getSessionRunKey,
  getVisibleProjectSessions,
  isSameSession,
  isSessionRunning,
} from '../chat/project-runtime-state.js';
import { getProviderLabel } from '../chat/provider-registry';
import { resolveArchiveAction } from '../chat/session-lifecycle-policy.js';
import { isRuntimeOnlyWork } from '@/features/chat-runtime/work-runtime-identity';
import './mobile-sessions.css';

interface Props {
  projects: AggregatedProject[];
  loading: boolean;
  hydratingProjectPaths?: Set<string>;
  runningSessionKeys: Set<string>;
  selectedSession: Session | null;
  expandedProjects: Set<string>; // kept for API compat; accordion state is owned locally (see openPath)
  onToggleProject: (project: AggregatedProject) => void;
  onSelectSession: (session: Session) => void;
  onCreateSession: () => void;
  onOpenProject: () => void;
  onOpenArchived: () => void;
  onRefresh: () => void;
  canCreate: boolean;
  lifecycleCapabilities: Partial<Record<Provider, ProviderSessionLifecycleCapability>>;
  onRequestArchiveSession: (session: Session) => void;
  onRequestRemoveProject: (project: AggregatedProject) => void;
}

const COLLAPSED_LIMIT = 10;
const LONG_PRESS_MS = 500;

interface ActiveRankTracker {
  ranks: Map<string, number>;
  seq: number;
}

interface ProjectOrderTracker {
  activeRanks: Map<string, number>;
  seenRanks: Map<string, number>;
  activeSeq: number;
  seenSeq: number;
}

function getSessionStableKey(session: Session): string {
  return `${session.provider}:${session.id}`;
}

function getProjectStableKey(project: AggregatedProject): string {
  return project.path || project.id;
}

function hasActiveRunPrefix(prefix: string, runningSessionKeys: Set<string>): boolean {
  for (const key of runningSessionKeys) {
    if (String(key || '').startsWith(prefix)) return true;
  }
  return false;
}

function pruneStaleSessionRanks(tracker: ActiveRankTracker, runningSessionKeys: Set<string>): void {
  for (const key of Array.from(tracker.ranks.keys())) {
    if (!hasActiveRunPrefix(`${key}:`, runningSessionKeys)) {
      tracker.ranks.delete(key);
    }
  }
}

function isSessionPinned(session: Session, pinnedSessionIds: Set<string>): boolean {
  if (pinnedSessionIds.size === 0) return false;
  return pinnedSessionIds.has(session.id) || pinnedSessionIds.has(getSessionRunKey(session));
}

function sortSessionSliceStably(
  sessions: readonly Session[],
  runningSessionKeys: Set<string>,
  tracker: ActiveRankTracker,
  pinnedSessionIds: Set<string>,
): Session[] {
  for (const session of sessions) {
    const key = getSessionStableKey(session);
    if (isSessionRunning(session, runningSessionKeys)) {
      if (!tracker.ranks.has(key)) {
        tracker.seq += 1;
        tracker.ranks.set(key, tracker.seq);
      }
    } else {
      tracker.ranks.delete(key);
    }
  }

  const getBucket = (session: Session, active: boolean): number => {
    const pinned = isSessionPinned(session, pinnedSessionIds);
    if (pinned && active) return 0;
    if (pinned) return 1;
    if (active) return 2;
    return 3;
  };

  return [...sessions].sort((a, b) => {
    const aActive = isSessionRunning(a, runningSessionKeys);
    const bActive = isSessionRunning(b, runningSessionKeys);
    const aBucket = getBucket(a, aActive);
    const bBucket = getBucket(b, bActive);
    if (aBucket !== bBucket) return aBucket - bBucket;

    if (aActive && bActive) {
      const aRank = tracker.ranks.get(getSessionStableKey(a)) ?? Number.MAX_SAFE_INTEGER;
      const bRank = tracker.ranks.get(getSessionStableKey(b)) ?? Number.MAX_SAFE_INTEGER;
      return aRank - bRank;
    }

    return (Number(b.updatedAt) || 0) - (Number(a.updatedAt) || 0);
  });
}

function getLatestInactiveProjectActivity(
  project: AggregatedProject,
  runningSessionKeys: Set<string>,
): number {
  let latest = Number(project.addedAt) || 0;
  for (const session of project.sessions) {
    if (isSessionRunning(session, runningSessionKeys)) continue;
    const updatedAt = Number(session.updatedAt) || 0;
    if (updatedAt > latest) latest = updatedAt;
  }
  return latest;
}

function orderProjectsStably(
  projects: readonly AggregatedProject[],
  runningSessionKeys: Set<string>,
  projectTracker: ProjectOrderTracker,
  sessionTracker: ActiveRankTracker,
  pinnedSessionIds: Set<string>,
): AggregatedProject[] {
  pruneStaleSessionRanks(sessionTracker, runningSessionKeys);

  if (projects.length > 0) {
    const presentProjectKeys = new Set<string>();
    for (const project of projects) {
      const key = getProjectStableKey(project);
      presentProjectKeys.add(key);
      if (!projectTracker.seenRanks.has(key)) {
        projectTracker.seenSeq += 1;
        projectTracker.seenRanks.set(key, projectTracker.seenSeq);
      }
    }

    for (const key of Array.from(projectTracker.activeRanks.keys())) {
      if (!presentProjectKeys.has(key)) {
        projectTracker.activeRanks.delete(key);
      }
    }
    for (const key of Array.from(projectTracker.seenRanks.keys())) {
      if (!presentProjectKeys.has(key)) {
        projectTracker.seenRanks.delete(key);
      }
    }
  }

  const decorated = projects.map((project) => {
    const key = getProjectStableKey(project);
    const active = project.sessions.some((session) => isSessionRunning(session, runningSessionKeys));
    if (active) {
      if (!projectTracker.activeRanks.has(key)) {
        projectTracker.activeSeq += 1;
        projectTracker.activeRanks.set(key, projectTracker.activeSeq);
      }
    } else {
      projectTracker.activeRanks.delete(key);
    }

    const orderedSessions = sortSessionSliceStably(
      project.sessions,
      runningSessionKeys,
      sessionTracker,
      pinnedSessionIds,
    );

    return {
      project: {
        ...project,
        sessions: orderedSessions,
      },
      active,
      activeRank: projectTracker.activeRanks.get(key) ?? Number.MAX_SAFE_INTEGER,
      inactiveActivity: getLatestInactiveProjectActivity(project, runningSessionKeys),
      seenRank: projectTracker.seenRanks.get(key) ?? Number.MAX_SAFE_INTEGER,
    };
  });

  decorated.sort((a, b) => {
    if (a.active !== b.active) return a.active ? -1 : 1;
    if (a.active && b.active) {
      if (a.activeRank !== b.activeRank) return a.activeRank - b.activeRank;
      return a.seenRank - b.seenRank;
    }
    if (b.inactiveActivity !== a.inactiveActivity) {
      return b.inactiveActivity - a.inactiveActivity;
    }
    return a.seenRank - b.seenRank;
  });

  return decorated.map((entry) => entry.project);
}

const Chevron = () => (
  <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor"
    strokeWidth="2.4" strokeLinecap="round" strokeLinejoin="round"><path d="M6 9l6 6 6-6" /></svg>
);
const MobileSessions = ({
  projects, loading, hydratingProjectPaths = new Set(), runningSessionKeys, selectedSession,
  onToggleProject, onSelectSession, onCreateSession, onOpenProject, onOpenArchived,
  onRefresh, canCreate, lifecycleCapabilities, onRequestArchiveSession, onRequestRemoveProject
}: Props) => {
  // Accordion state is LOCAL and one-open-at-a-time — decoupled from Chat's
  // `expandedProjects`, whose selection logic re-applies on every SSE snapshot
  // and was auto-expanding groups. This keeps the list stable/no-flash on data ticks.
  //
  // Identity is the project PATH, not `project.id`: the aggregated id from the
  // backend (webui-project-cache) is the *first-encountered provider's* id, so a
  // multi-provider project's id flips between snapshots when provider iteration
  // order changes — that flip was collapsing/remounting the open drawer on every
  // watch tick. `path` is the aggregation map key and is stable across snapshots.
  const [openPath, setOpenPath] = useState<string | null>(null);
  const [showAll, setShowAll] = useState<Set<string>>(new Set());
  const [previews, setPreviews] = useState<Record<string, { model?: string; preview?: string }>>({});
  const fetchedRef = useRef<Set<string>>(new Set());
  const mountedRef = useRef(true);
  const longPressTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const longPressedRef = useRef(false);
  useEffect(() => () => { mountedRef.current = false; }, []);

  // Full-screen list (like the mockup) — hide the global bottom TabBar while mounted.
  useEffect(() => {
    document.body.setAttribute('data-mobile-sessions', '1');
    return () => document.body.removeAttribute('data-mobile-sessions');
  }, []);

  const [pinnedSessionIds, setPinnedSessionIds] = useState<Set<string>>(() => getPinnedSessionIds());
  const projectOrderTrackerRef = useRef<ProjectOrderTracker>({
    activeRanks: new Map(),
    seenRanks: new Map(),
    activeSeq: 0,
    seenSeq: 0,
  });
  const sessionRankTrackerRef = useRef<ActiveRankTracker>({
    ranks: new Map(),
    seq: 0,
  });

  useEffect(() => {
    return crossTabSync.subscribe('SESSION_PINNED', (event) => {
      const sessionId = String(event?.payload?.sessionId || '');
      if (!sessionId) return;
      setPinnedSessionIds(setPinnedSessionId(sessionId, Boolean(event.payload.pinned)));
    });
  }, []);

  const orderedProjects = useMemo(
    () => orderProjectsStably(
      projects,
      runningSessionKeys,
      projectOrderTrackerRef.current,
      sessionRankTrackerRef.current,
      pinnedSessionIds,
    ),
    [projects, runningSessionKeys, pinnedSessionIds],
  );

  const toggleShowAll = (id: string) => {
    setShowAll((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  // Lazy previews for the sessions of the currently-open group only.
  useEffect(() => {
    if (!openPath) return;
    const project = orderedProjects.find((p) => p.path === openPath);
    if (!project) return;
    const visible = getVisibleProjectSessions(
      project.sessions, true, showAll.has(openPath), COLLAPSED_LIMIT, project.sessions.length
    ) as Session[];
    const toFetch = visible
      .filter((session) => !fetchedRef.current.has(getSessionRunKey(session)))
      .map((session) => {
        const key = getSessionRunKey(session);
        fetchedRef.current.add(key);
        return {
          provider: session.provider,
          id: session.id,
          projectDirName: session.projectDirName,
        };
      });
    if (toFetch.length === 0) return;
    sessionsAPI.getSessionPreviews(toFetch)
      .then((items) => {
        if (!mountedRef.current || items.length === 0) return;
        setPreviews((current) => {
          const next = { ...current };
          items.forEach((item) => {
            next[getSessionRunKey(item)] = {
              model: item.model,
              preview: item.preview,
            };
          });
          return next;
        });
      })
      .catch(() => {});
  }, [orderedProjects, openPath, showAll]);

  const goBack = () => {
    try { if (window.history.length > 1) { history.back(); return; } } catch (_e) { /* noop */ }
    history.push('/dashboard');
  };

  const startLongPress = (project: AggregatedProject) => {
    longPressedRef.current = false;
    longPressTimer.current = setTimeout(() => {
      longPressedRef.current = true;
      try { (navigator as any).vibrate?.(12); } catch (_e) { /* noop */ }
      onRequestRemoveProject(project);
    }, LONG_PRESS_MS);
  };
  const cancelLongPress = () => {
    if (longPressTimer.current) { clearTimeout(longPressTimer.current); longPressTimer.current = null; }
  };
  const handleProjectTap = (project: AggregatedProject) => {
    if (longPressedRef.current) { longPressedRef.current = false; return; } // swallow the tap that ended a long-press
    setOpenPath((prev) => (prev === project.path ? null : project.path));
    onToggleProject(project); // selection side-effect (enables + new session)
  };

  return (
    <div className="msx">
      <div className="msx-head">
        <MobileBackButton className="msx-iconbtn back" onClick={goBack} />
        <h1>会话</h1>
        <button className="msx-iconbtn" title="刷新" onClick={onRefresh} disabled={loading}>
          <ReloadOutlined spin={loading} />
        </button>
        <button className="msx-iconbtn" title="已归档" onClick={onOpenArchived}>
          <InboxOutlined />
        </button>
        <button className="msx-iconbtn" title="打开项目" onClick={onOpenProject}>
          <FolderOpenOutlined />
        </button>
        <button className="msx-iconbtn primary" title="新建会话" onClick={onCreateSession} disabled={!canCreate}>
          <PlusOutlined />
        </button>
      </div>

      <div className="msx-list">
        {loading && projects.length === 0 ? (
          <div className="msx-skel">
            {Array.from({ length: 6 }).map((_, i) => <div key={i} className="msx-skel-row" />)}
          </div>
        ) : projects.length === 0 ? (
          <div className="msx-empty">
            <div className="big">📁</div>
            暂无项目 · 点击右上角打开一个项目
          </div>
        ) : (
          orderedProjects.map((project) => {
            const isOpen = openPath === project.path;
            const runningProviders = getRunningProviders(project.sessions, runningSessionKeys);
            const runCount = project.sessions.filter((s) => isSessionRunning(s, runningSessionKeys)).length;
            const isShowAll = showAll.has(project.path);
            const isHydratingSessions = hydratingProjectPaths.has(project.path);
            const visible = getVisibleProjectSessions(
              project.sessions, isOpen, isShowAll, COLLAPSED_LIMIT, project.sessions.length
            );
            const canExpandMore = project.sessions.length > COLLAPSED_LIMIT;

            return (
              <div className="msx-proj" key={project.path}>
                <div
                  className={`msx-phead${isOpen ? ' open' : ''}`}
                  onClick={() => handleProjectTap(project)}
                  onTouchStart={() => startLongPress(project)}
                  onTouchEnd={cancelLongPress}
                  onTouchMove={cancelLongPress}
                  onContextMenu={(e) => { e.preventDefault(); onRequestRemoveProject(project); }}
                >
                  <div className="msx-folder"><FolderOutlined /></div>
                  <div className="msx-pbody">
                    <div className="msx-pname">{project.name}</div>
                    <div className="msx-pmeta">
                      {project.sessionTotal ?? project.sessions.length} 会话
                      {runCount > 0 && <> · <span className="run">{runCount} 运行中</span></>}
                    </div>
                  </div>
                  <div className="msx-avatars">
                    {(project.providers || []).map((p) => (
                      <span key={p} className={`av${runningProviders.has?.(p) ? ' spin' : ''}`}>
                        <ProviderIcon provider={p} size={19} />
                      </span>
                    ))}
                  </div>
                  <span className="msx-chev"><Chevron /></span>
                </div>

                <div className={`msx-drawer${isOpen ? ' open' : ''}`}>
                  <div>
                    <div className="msx-subs">
                      {visible.length === 0 && (
                        <div className="msx-empty-subs">暂无会话，点击右上角 + 新建</div>
                      )}
                      {isHydratingSessions && (
                        <div className="msx-empty-subs"><LoadingOutlined spin /> 加载完整会话列表</div>
                      )}
                      {visible.map((session: Session) => {
                        const running = isSessionRunning(session, runningSessionKeys);
                        const identity = getSessionRunKey(session);
                        const active = isSameSession(selectedSession, session);
                        const meta = previews[identity] || {};
                        const model = meta.model || session.model;
                        const preview = meta.preview || session.preview;
                        const archiveAction = resolveArchiveAction(lifecycleCapabilities, isRuntimeOnlyWork(session) ? undefined : session.provider);
                        const archiveDisabled = running || archiveAction.disabled;
                        return (
                          <div
                            className={`msx-sub${active ? ' active' : ''}${running ? ' running' : ''}`}
                            key={identity}
                            onClick={() => onSelectSession(session)}
                          >
                            <span className={`msx-avi${running ? ' spin' : ''}`}>
                              <ProviderIcon provider={session.provider} size={22} />
                            </span>
                            <div className="msx-sbody">
                              <div className="msx-titrow">
                                <span className={`msx-tit${preview ? '' : ' twoline'}`} title={session.title}>{session.title}</span>
                                <span className={`msx-time${running ? ' run' : ''}`}>
                                  {running ? '进行中' : <SessionRelativeTime timestamp={session.updatedAt} />}
                                </span>
                              </div>
                              <div className="msx-metarow">
                                <span className="msx-provtag">{model || getProviderLabel(session.provider)}</span>
                                {archiveAction.visible ? (
                                  <button
                                    className="msx-subact"
                                    title={archiveDisabled
                                      ? `原生归档不可用：${running ? 'session_lifecycle_active' : archiveAction.reason}`
                                      : '原生归档'}
                                    disabled={archiveDisabled}
                                    onClick={(event) => {
                                      event.stopPropagation();
                                      onRequestArchiveSession(session);
                                    }}
                                  >
                                    <InboxOutlined />
                                  </button>
                                ) : null}
                              </div>
                              {preview ? <div className="msx-prev">{preview}</div> : null}
                            </div>
                          </div>
                        );
                      })}
                      {canExpandMore && (
                        <div className="msx-more" onClick={() => toggleShowAll(project.path)}>
                          {isShowAll ? '收起' : '展开更多'}
                        </div>
                      )}
                    </div>
                  </div>
                </div>
              </div>
            );
          })
        )}
      </div>
    </div>
  );
};

export default MobileSessions;
