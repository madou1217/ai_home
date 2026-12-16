import { useCallback, useEffect, useMemo, useState } from 'react';
import { message } from 'antd';
import type { WorkspaceMode } from '@/components/chat/ModeSelector';
import { useChatSessionRemoval, type ChatDirectory } from '@/features/chat-workspace/use-chat-directory';
import {
  getPinnedSessionIds,
  setPinnedSessionId,
  togglePinnedSessionId,
} from '@/components/chat/pin-session-state';
import { isSessionRunning } from '@/components/chat/project-runtime-state.js';
import { resolveArchiveAction } from '@/components/chat/session-lifecycle-policy.js';
import { isRuntimeOnlyWork } from '@/features/chat-runtime/work-runtime-identity';
import type { ArchiveActionState } from '@/components/chat/session-lifecycle-policy.js';
import {
  lifecycleErrorMessage,
  useSessionLifecycleCapabilities,
} from '@/components/chat/useSessionLifecycle';
import { crossTabSync } from '@/services/cross-tab-session-sync';
import { sessionsAPI } from '@/services/api';
import type { AggregatedProject, Session } from '@/types';
import { confirmAction } from '@/utils/confirm-action';

interface Options {
  readonly mode: WorkspaceMode;
  readonly chatDirectory: ChatDirectory;
  readonly selectedSession: Session | null;
  readonly runningSessionKeys: Set<string>;
  /** Work 模式目录刷新（与桌面 ProjectList 的 onRefresh 相同：refreshProjectList） */
  readonly onRefreshDirectory: () => void;
  readonly onCreateSession: () => void;
  readonly onProjectRemoved: (project: AggregatedProject) => void;
}

/**
 * 移动端会话列表的数据与操作：与桌面 ProjectList 使用同一组真实 API
 * （getChatSessions / deleteChatSession / archiveSession / removeProject / lifecycle-capabilities）、
 * 同一份置顶存储（pin-session-state + 跨 Tab SESSION_PINNED）与同样的提示文案。
 * 桌面用 Popconfirm 的地方这里统一用 confirmAction（底部多边形确认框）。
 */
export function useMobileChatSessions({
  mode,
  chatDirectory,
  selectedSession,
  runningSessionKeys,
  onRefreshDirectory,
  onCreateSession,
  onProjectRemoved,
}: Options) {
  const { capabilities } = useSessionLifecycleCapabilities(mode === 'work');
  const { sessions: chatSessions, loading: loadingChatSessions, failed: chatSessionsFailed, refresh: fetchChatSessions } = chatDirectory;
  const [pinnedSessionIds, setPinnedSessionIds] = useState<Set<string>>(() => getPinnedSessionIds());

  // 其他 Tab 的置顶变更：幂等写入并刷新（不回播，避免回环）。
  useEffect(() => crossTabSync.subscribe('SESSION_PINNED', (event) => {
    const sessionId = String(event?.payload?.sessionId || '');
    if (!sessionId) return;
    setPinnedSessionIds(setPinnedSessionId(sessionId, Boolean(event.payload.pinned)));
  }), []);

  const sortedChatSessions = useMemo(() => [...chatSessions].sort((a, b) => {
    const aPinned = pinnedSessionIds.has(a.id);
    const bPinned = pinnedSessionIds.has(b.id);
    if (aPinned && !bPinned) return -1;
    if (!aPinned && bPinned) return 1;
    return (b.updatedAt || 0) - (a.updatedAt || 0);
  }), [chatSessions, pinnedSessionIds]);

  const togglePin = useCallback((sessionId: string) => {
    const next = togglePinnedSessionId(sessionId);
    setPinnedSessionIds(next);
    crossTabSync.broadcast('SESSION_PINNED', { sessionId, pinned: next.has(sessionId) });
  }, []);

  const removeChat = useChatSessionRemoval(chatDirectory, selectedSession, onCreateSession);
  const { currentSignal } = chatDirectory;
  const deleteChatSession = useCallback(async (session: Session) => {
    const signal = currentSignal();
    if (!signal) return;
    const ok = await confirmAction({ title: '删除该对话？', okText: '确定', danger: true, signal });
    if (ok && !signal.aborted) await removeChat(session.id);
  }, [currentSignal, removeChat]);

  const archiveAction = useCallback((session: Session): ArchiveActionState => {
    const action = resolveArchiveAction(capabilities, isRuntimeOnlyWork(session) ? undefined : session.provider);
    if (isSessionRunning(session, runningSessionKeys) && action.visible) {
      return { ...action, disabled: true, reason: 'session_lifecycle_active' };
    }
    return action;
  }, [capabilities, runningSessionKeys]);

  const archiveSession = useCallback(async (session: Session) => {
    const ok = await confirmAction({
      title: '归档此会话？',
      content: '将通过 provider 原生协议归档',
      okText: '确定',
    });
    if (!ok) return;
    try {
      await sessionsAPI.archiveSession(session.provider, session.id);
      message.success('已归档');
      onRefreshDirectory();
    } catch (error) {
      message.error(lifecycleErrorMessage(error, '归档失败'));
    }
  }, [onRefreshDirectory]);

  const removeProject = useCallback(async (project: AggregatedProject) => {
    const ok = await confirmAction({
      title: '移除此项目？',
      content: '仅从 Web UI 项目列表中隐藏，不会删除磁盘文件。',
      okText: '确定',
      danger: true,
    });
    if (!ok) return;
    try {
      await sessionsAPI.removeProject(project.path);
      message.success('项目已移除');
      onProjectRemoved(project);
      onRefreshDirectory();
    } catch {
      message.error('移除项目失败');
    }
  }, [onProjectRemoved, onRefreshDirectory]);

  return {
    chatSessions: sortedChatSessions,
    loadingChatSessions,
    chatSessionsFailed,
    fetchChatSessions,
    pinnedSessionIds,
    togglePin,
    deleteChatSession,
    archiveAction,
    archiveSession,
    removeProject,
  };
}

export type MobileChatSessions = ReturnType<typeof useMobileChatSessions>;
