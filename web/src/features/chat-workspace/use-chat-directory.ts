import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react';
import { message } from 'antd';
import { sessionsAPI } from '@/services/api';
import { useChatDevice } from './use-chat-device';
import type { Session } from '@/types';

interface ChatRows {
  readonly sessions: Session[];
  readonly loading: boolean;
  readonly failed: boolean;
}

export interface ChatDirectory extends ChatRows {
  readonly refresh: () => Promise<void>;
  /** A confirmation belongs to the directory that opened it, not the current device at click time. */
  readonly currentSignal: () => AbortSignal | undefined;
  readonly remove: (sessionId: string) => Promise<boolean>;
}

// The sidebar can remount as the breakpoint settles. Own its list above both
// layouts so a deep link and the visible rows always use the same response.
export function useChatDirectory(enabled: boolean): ChatDirectory {
  const binding = useChatDevice(enabled);
  const [snapshot, setSnapshot] = useState<ChatRows & { binding: typeof binding }>();
  const active = useRef<{ binding: typeof binding; signal: AbortSignal }>();
  const request = useRef<AbortController>();

  useLayoutEffect(() => {
    if (!enabled) return;
    const lifetime = new AbortController();
    active.current = { binding, signal: lifetime.signal };
    return () => {
      lifetime.abort();
      request.current?.abort();
      active.current = undefined;
    };
  }, [binding, enabled]);

  const currentSignal = useCallback(() => (
    active.current?.binding === binding && binding.matches() ? active.current.signal : undefined
  ), [binding]);
  const refresh = useCallback(async () => {
    // Reject old callbacks before they can abort a newer device's request (even A → B → A).
    if (!currentSignal()) return;
    request.current?.abort();
    const controller = new AbortController();
    request.current = controller;
    const current = () => request.current === controller && !controller.signal.aborted && !!currentSignal();
    setSnapshot((old) => ({ binding, loading: true, failed: false, sessions: old?.binding === binding ? old.sessions : [] }));
    try {
      const sessions = await sessionsAPI.getChatSessions({
        boundTarget: binding.target, signal: controller.signal, verifyScope: current,
      });
      if (current()) setSnapshot({ binding, sessions, loading: false, failed: false });
    } catch {
      if (current()) setSnapshot((old) => old?.binding === binding ? { ...old, loading: false, failed: true } : old);
    }
  }, [binding, currentSignal]);

  const remove = useCallback(async (sessionId: string) => {
    const signal = currentSignal();
    if (!signal) return false;
    const deleted = await sessionsAPI.deleteChatSession(sessionId, {
      boundTarget: binding.target, signal, verifyScope: () => currentSignal() === signal,
    });
    if (signal.aborted || currentSignal() !== signal) return false;
    void refresh();
    return deleted;
  }, [binding, currentSignal, refresh]);

  useEffect(() => {
    if (!enabled) return;
    void refresh();
    window.addEventListener('aih:chat-sessions-changed', refresh);
    return () => window.removeEventListener('aih:chat-sessions-changed', refresh);
  }, [enabled, refresh]);

  const current = enabled && snapshot?.binding === binding ? snapshot : undefined;
  return {
    sessions: current?.sessions ?? [], loading: enabled && (current?.loading ?? true), failed: !!current?.failed,
    refresh, currentSignal, remove,
  };
}

// Both layouts may outlive a confirmation or a slow delete. Only replace the
// selected conversation if it is still the one the user just removed.
export function useChatSessionRemoval(directory: ChatDirectory, selected: Session | null, onCreate: () => void) {
  const latest = useRef({ selected, onCreate });
  useLayoutEffect(() => { latest.current = { selected, onCreate }; }, [selected, onCreate]);
  const { currentSignal, remove } = directory;
  return useCallback(async (id: string) => {
    if (!currentSignal()) return;
    try {
      const deleted = await remove(id);
      if (!currentSignal()) return;
      if (!deleted) {
        message.warning('该对话已不在会话列表中');
        return;
      }
      message.success('已删除会话');
      const current = latest.current.selected;
      if (current?.id === id && !current.projectPath) latest.current.onCreate();
    } catch (error) {
      if (!currentSignal()) return;
      const code = (error as { response?: { data?: { error?: string } } })?.response?.data?.error;
      message.error(code === 'chat_session_busy' ? '会话正在运行，请先停止再删除' : '删除会话失败');
    }
  }, [currentSignal, remove]);
}
