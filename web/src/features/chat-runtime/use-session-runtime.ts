import { useCallback, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react';
import {
  ChatRuntimeApiError,
  SessionRuntimeController,
  createBrowserChatRuntimeApiClient,
} from '@/chat-runtime';
import type { ChatRuntimeApi, ChatRuntimeSession } from '@/chat-runtime';
import type {
  SessionRuntimeTarget,
  SessionRuntimeTargetResolution,
  RuntimeTargetBlockReason,
} from './session-surface-policy';
import { resolveActiveTransportTarget, subscribeTransportTargetChange } from '@/services/webui-auth-transport';
import { matchesChatRuntime, sameChatTarget } from './session-surface-policy';
import { sessionOpenCoordinator } from './session-open-coordinator';

export interface RuntimeFailure {
  readonly code: string;
  readonly message: string;
}

export type SessionRuntimeConnection =
  | { readonly phase: 'pending' }
  | { readonly phase: 'blocked'; readonly reason: RuntimeTargetBlockReason }
  | { readonly phase: 'connecting' }
  | { readonly phase: 'ready'; readonly controller: SessionRuntimeController; readonly readOnly?: boolean }
  | { readonly phase: 'error'; readonly failure: RuntimeFailure };

function activeDeviceKey(): string {
  const target = resolveActiveTransportTarget();
  return JSON.stringify([target.scopeKey, target.serverId]);
}

export function useSessionRuntime(
  resolution: SessionRuntimeTargetResolution,
  runtimeInstanceKey: string,
  onSessionResolved?: (session: ChatRuntimeSession) => void,
): SessionRuntimeConnection & { readonly retry: () => void } {
  const [attempt, setAttempt] = useState(0);
  const deviceKey = useSyncExternalStore(subscribeTransportTargetChange, activeDeviceKey, activeDeviceKey);
  // The runtime surface is keyed by selection. A storage event in another
  // tab must not be interpreted as selecting this project/account on B.
  const [owner] = useState(resolveActiveTransportTarget);
  const browserApi = useMemo(() => createBrowserChatRuntimeApiClient(owner), [owner]);
  const switched = deviceKey !== JSON.stringify([owner.scopeKey, owner.serverId]);
  const resolutionKey = `${deviceKey}\u0000${targetKey(resolution, runtimeInstanceKey)}`;
  const resolutionRef = useRef(resolution);
  const onSessionResolvedRef = useRef(onSessionResolved);
  resolutionRef.current = resolution;
  onSessionResolvedRef.current = onSessionResolved;
  const [connected, publish] = useState<{ key: string; connection: SessionRuntimeConnection }>();
  const retry = useCallback(() => setAttempt((current) => current + 1), []);
  const autoRetriesRef = useRef(0);
  // 本轮目标已经创建过的服务端会话：自动重试必须复用它，不能每重试一次就 POST
  // 创建一个新的空会话（外网代理抖动时会连出好几条，且这些空会话谁都不会再引用）。
  const createdSessionRef = useRef<{ key: string; session: ChatRuntimeSession } | null>(null);

  useLayoutEffect(() => {
    const activeResolution = resolutionRef.current;
    const setConnection = (connection: SessionRuntimeConnection) => publish({ key: resolutionKey, connection });
    if (switched) {
      createdSessionRef.current = null;
      setConnection({ phase: 'error', failure: {
        code: 'chat_device_changed', message: '设备已切换，请在当前设备重新选择会话，或切回原设备。',
      } });
      return;
    }
    if (activeResolution.status === 'pending') {
      setConnection({ phase: 'pending' });
      return;
    }
    if (activeResolution.status === 'blocked') {
      setConnection({ phase: 'blocked', reason: activeResolution.reason });
      return;
    }

    let disposed = false;
    let controller: SessionRuntimeController | undefined;
    let stopWatching: (() => void) | undefined;
    let retryTimer: ReturnType<typeof setTimeout> | null = null;
    const scheduleTransientRetry = (error: unknown) => {
      if (autoRetriesRef.current >= 4 || !isTransientRuntimeFailure(error)) return;
      const delays = [1000, 2000, 5000, 10000];
      const delay = delays[Math.min(autoRetriesRef.current, delays.length - 1)];
      autoRetriesRef.current += 1;
      retryTimer = setTimeout(() => {
        if (!disposed) setAttempt((current) => current + 1);
      }, delay);
    };
    setConnection({ phase: 'connecting' });
    // 创建成功后立刻记住会话对象：同一目标的重试直接复用它，一次 HTTP 都不再发。
    // 没有 chatSessionId 的创建不是幂等操作，重试再建只会得到更多谁也不引用的空会话。
    // A Chat restore can be retried with an exact read. Do not reuse an old
    // credential after another tab switched the same session.
    const cached = activeResolution.target.sessionId && !activeResolution.target.projectPath
      ? null : createdSessionRef.current;
    void openSessionRuntime(activeResolution.target, browserApi, {
      deviceKey: !activeResolution.target.sessionId && !activeResolution.target.chatSessionId
        && !activeResolution.target.nativeSessionId ? resolutionKey : deviceKey,
      existingSession: cached && cached.key === resolutionKey ? cached.session : undefined,
      onSessionAcquired: (session) => {
        if (!disposed) createdSessionRef.current = { key: resolutionKey, session };
      },
      onSessionResolved: (session) => {
        if (!disposed) onSessionResolvedRef.current?.(session);
      },
      onStartError: (error) => {
        // 工作区已经先渲染；首屏快照失败时再用错误态替换，避免整屏空等。
        if (!disposed) {
          setConnection({ phase: 'error', failure: runtimeFailure(error) });
          scheduleTransientRetry(error);
        }
      },
    }).then(
      (opened) => {
        controller = opened;
        if (disposed) opened.dispose();
        else {
          setConnection({ phase: 'ready', controller: opened, readOnly: opened.readOnly });
          // Only release the temporary lock for an already verified owner.
          // Explicit observers and credential-conflict fallbacks stay read-only.
          const target = activeResolution.target;
          const session = createdSessionRef.current?.session;
          if (opened.readOnly && !target.readOnly && target.sessionId
            && session?.sessionId === target.sessionId
            && (target.projectPath ? session.executionAccountRef === target.executionAccountRef
              : sameChatTarget(session.executionAccountRef, target.executionAccountRef))
            && isActiveSessionState(session.state)) {
            const releaseWhenIdle = () => {
              const projection = opened.store.getSnapshot();
              if (disposed || projection.connectionState !== 'connected' || projection.state !== 'idle') return;
              stopWatching?.();
              createdSessionRef.current = null;
              retry(); // Re-resolve the owner instead of promoting an observer locally.
            };
            stopWatching = opened.store.subscribe(releaseWhenIdle);
            releaseWhenIdle();
          }
        }
      },
      (error: unknown) => {
        if (!disposed) {
          setConnection({ phase: 'error', failure: runtimeFailure(error) });
          scheduleTransientRetry(error);
        }
      },
    );
    return () => {
      disposed = true;
      if (retryTimer) clearTimeout(retryTimer);
      stopWatching?.();
      controller?.dispose();
    };
  }, [attempt, resolutionKey, retry, deviceKey, browserApi, switched]);

  if (connected?.key !== resolutionKey) return { phase: 'pending', retry };
  return { ...connected.connection, retry };
}

export interface OpenSessionRuntimeOptions {
  readonly deviceKey?: string;
  readonly onSessionResolved?: (session: ChatRuntimeSession) => void;
  readonly onStartError?: (error: unknown) => void;
  /** 会话刚创建（或解析）出来就回调，供调用方在失败重试时复用。 */
  readonly onSessionAcquired?: (session: ChatRuntimeSession) => void;
  /** 已经创建过的会话：重试时直接复用，不再请求服务器。 */
  readonly existingSession?: ChatRuntimeSession;
}

export async function openSessionRuntime(
  target: SessionRuntimeTarget,
  api: ChatRuntimeApi,
  options: OpenSessionRuntimeOptions = {},
): Promise<SessionRuntimeController> {
  let session = options.existingSession;
  let readOnly = Boolean(target.readOnly);
  if (!session) {
    try {
      session = await sessionOpenCoordinator.open(target, api, options.deviceKey);
      if (!target.projectPath && !sameChatTarget(session.executionAccountRef, target.executionAccountRef)) {
        throw new ChatRuntimeApiError('chat_session_account_mismatch', 409);
      }
      options.onSessionAcquired?.(session);
    } catch (error) {
      // A running session may be observed by another WebUI surface. Retry as a
      // read-only attach so the timeline remains available while writes stay locked.
      if (readOnly || !(error instanceof ChatRuntimeApiError)
        || error.code !== 'chat_execution_credential_change_conflict') throw error;
      readOnly = true;
      const observerTarget = { ...target, readOnly: true };
      session = await sessionOpenCoordinator.open(observerTarget, api, options.deviceKey);
      options.onSessionAcquired?.(session);
    }
  }
  // An already-running native turn belongs to the surface that started it.
  // Other surfaces still attach for live preview, but remain read-only until
  // the turn is over.
  if (!target.readOnly && (target.sessionId || target.chatSessionId || target.nativeSessionId)
    && isActiveSessionState(session.state)) {
    readOnly = true;
  }
  const controller = new SessionRuntimeController(session.sessionId, api, {
    visibilitySource: typeof document === 'undefined' ? undefined : document,
    readOnly,
    chatBinding: target.projectPath ? undefined : {
      executionAccountRef: session.executionAccountRef,
      matchesRuntime: (id) => matchesChatRuntime(target, id),
      matchesAccount: (ref) => sameChatTarget(ref, target.executionAccountRef),
    },
  });
  // 先把控制器交给工作区，快照在后台加载：慢快照只让时间线晚到，不会让整页停在
  // 「正在连接原生运行时…」；首屏失败再通过 onStartError 切错误态。
  void controller.start().then(
    () => options.onSessionResolved?.(session),
    (error: unknown) => {
      controller.dispose();
      options.onStartError?.(error);
    },
  );
  return controller;
}

function isActiveSessionState(state: ChatRuntimeSession['state']): boolean {
  return state === 'starting' || state === 'running' || state === 'waiting_input'
    || state === 'interrupting' || state === 'completing' || state === 'recovering';
}

function targetKey(
  resolution: SessionRuntimeTargetResolution,
  runtimeInstanceKey: string,
): string {
  if (resolution.status !== 'ready') return `${resolution.status}:${'reason' in resolution ? resolution.reason : ''}`;
  const target = resolution.target;
  return [
    target.provider, target.executionAccountRef, target.projectPath,
    // RuntimeInstanceIdentity is scoped to the real session id and is stable
    // only for an expected draft -> native adoption, not unrelated sessions.
    runtimeInstanceKey,
    // A bound account may arrive after a read-only deep link was attached.
    target.readOnly ? 'observer' : 'owner',
  ].join('\u0000');
}

function isTransientRuntimeFailure(error: unknown): boolean {
  const code = error instanceof ChatRuntimeApiError
    ? String(error.code || '').toLowerCase()
    : String((error as { code?: string })?.code || '').toLowerCase();
  const message = String((error as Error)?.message || '').toLowerCase();
  if (/credential|auth|account|unsupported|policy|blocked|not_found|permission/.test(code)) return false;
  return /timeout|network|unavailable|closed|connect|socket|econn|502|503/.test(code)
    || /timeout|network|unavailable|connection|socket|econn/.test(message);
}

function runtimeFailure(error: unknown): RuntimeFailure {
  if (error instanceof ChatRuntimeApiError) {
    return { code: error.code, message: error.message };
  }
  if (error instanceof Error) return { code: error.name, message: error.message };
  return { code: 'chat_runtime_failed', message: formatUnknownFailure(error) };
}

function formatUnknownFailure(value: unknown): string {
  if (value === undefined || value === null) return 'Chat Runtime 连接失败';
  if (typeof value === 'string' || typeof value === 'number' || typeof value === 'bigint') return String(value);
  if (typeof value === 'object') {
    const record = value as Record<string, unknown>;
    for (const key of ['message', 'detail', 'error', 'reason']) {
      if (record[key] === undefined) continue;
      const nested = formatUnknownFailure(record[key]);
      if (nested) return nested;
    }
    try {
      const encoded = JSON.stringify(value);
      if (encoded && encoded !== '{}') return encoded;
    } catch (_error) {
      return Object.prototype.toString.call(value);
    }
  }
  return 'Chat Runtime 连接失败';
}
