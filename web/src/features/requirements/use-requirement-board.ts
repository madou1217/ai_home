import { useCallback, useEffect, useRef, useState } from 'react';
import type { WebUiTransportTarget } from '@/services/webui-auth-transport';
import { readRouteSnapshot, writeRouteSnapshot } from '@/services/route-data-cache';
import { requirementsAPI, type RequirementSnapshot } from './requirements-api';

// Both transports deliver a complete board. Do not merge individual rows: counts,
// reservations, dependencies and deletions belong to the same observation.
function regresses(current: RequirementSnapshot, next: RequirementSnapshot) {
  if (next.settings.updatedAt < current.settings.updatedAt) return true;
  if (next.settings.updatedAt === current.settings.updatedAt && next.generatedAt < current.generatedAt) return true;
  // generatedAt is stamped after projection. A slower projection can still
  // contain a previous revision of a card that the other transport delivered.
  const versions = new Map(current.requirements.map(item => [item.id, item.updatedAt]));
  return next.requirements.some(item => item.updatedAt < (versions.get(item.id) ?? 0));
}

export default function useRequirementBoard(target: WebUiTransportTarget, isCurrent: () => boolean) {
  const initialSnapshot = useRef<RequirementSnapshot | undefined>(
    readRouteSnapshot<RequirementSnapshot>(target.scopeKey, 'requirements')
  ).current;
  const [snapshot, setSnapshot] = useState<RequirementSnapshot | null>(() => initialSnapshot ?? null);
  const [loading, setLoading] = useState(() => !initialSnapshot);
  const [error, setError] = useState('');
  const [live, setLive] = useState(false);
  const request = useRef(0);
  const latest = useRef<RequirementSnapshot | null>(initialSnapshot ?? null);
  const apply = useCallback((next: RequirementSnapshot) => {
    if (latest.current && regresses(latest.current, next)) return false;
    latest.current = next;
    setSnapshot(next);
    writeRouteSnapshot(target.scopeKey, 'requirements', next);
    setError('');
    return true;
  }, [target.scopeKey]);
  const refresh = useCallback(async (options?: { silent?: boolean }) => {
    if (!isCurrent()) return;
    const sequence = ++request.current;
    const before = latest.current;
    const current = () => request.current === sequence && isCurrent();
    if (!options?.silent) setLoading(true);
    try {
      const next = await requirementsAPI.load(target);
      // A newer stream frame may add or remove rows. Row timestamps alone
      // cannot identify those changes in a GET that started before the frame.
      if (current() && before === latest.current) apply(next);
    } catch (cause) {
      if (current() && before === latest.current) setError(cause instanceof Error ? cause.message : '需求数据加载失败');
    } finally {
      if (current()) setLoading(false);
    }
  }, [apply, isCurrent, target]);

  useEffect(() => {
    let closed = false;
    let retry: number | undefined;
    let attempts = 0;
    const active = () => !closed && isCurrent();
    const recover = () => {
      if (!active()) return;
      setLive(false);
      // A failed projection is also sent as an SSE error, but the connection
      // can stay open with heartbeats. Bound fallback reads per outage.
      if (retry !== undefined || attempts >= 3) return;
      retry = window.setTimeout(() => {
        retry = undefined;
        if (active()) void refresh({ silent: true });
      }, 2000 * 2 ** attempts++);
    };
    void refresh();
    const source = requirementsAPI.watch({
      onSnapshot: next => {
        if (!active()) return;
        if (!apply(next)) { recover(); return; }
        window.clearTimeout(retry);
        retry = undefined;
        attempts = 0;
        setLive(true);
      },
      onError: recover
    }, target);
    return () => {
      closed = true;
      request.current += 1;
      window.clearTimeout(retry);
      source.close();
    };
  }, [apply, isCurrent, refresh, target]);

  return { snapshot, loading, error, live, refresh };
}
