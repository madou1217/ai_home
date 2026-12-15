import type { Session } from '@/types';

// Work URLs normally carry a provider's native ID. A failed first turn only
// has an AIH ID. Keep its URL/list key out of the provider's identity space.
const RUNTIME_PREFIX = 'aih-runtime:';

export function workRuntimeKey(sessionId: string): string {
  return RUNTIME_PREFIX + sessionId;
}

export function runtimeIdFromWorkKey(key: string): string | undefined {
  return key.startsWith(RUNTIME_PREFIX) ? key.slice(RUNTIME_PREFIX.length) || undefined : undefined;
}

export function isRuntimeOnlyWork(session: Session): boolean {
  return Boolean(session.projectPath && session.runtimeSessionId
    && session.id === workRuntimeKey(session.runtimeSessionId));
}
