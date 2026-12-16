import type { WebUiTransportTarget } from '@/services/webui-auth-transport';
import { useCallback, useEffect, useRef, useState } from 'react';
import { requirementsAPI, type Requirement } from './requirements-api';
import { stageError } from './requirement-stage-types';

export default function useRequirementStageRuns(requirement: Requirement | null | undefined, device: WebUiTransportTarget) {
  const id = requirement?.id || '';
  const enabled = Boolean(requirement?.workflow);
  const [data, setData] = useState<{ id: string; scope: string } & Awaited<ReturnType<typeof requirementsAPI.stageRuns>>>();
  const [loading, setLoading] = useState(false);
  const [failure, setFailure] = useState<{ id: string; scope: string; message: string }>();
  const request = useRef(0);
  const abortRef = useRef<AbortController | null>(null);
  const refresh = useCallback(async () => {
    if (!id || !enabled) return;
    const sequence = ++request.current;
    abortRef.current?.abort();
    const controller = new AbortController();
    abortRef.current = controller;
    setLoading(true);
    try {
      const result = await requirementsAPI.stageRuns(id, device, controller.signal);
      if (request.current === sequence) { setData({ id, scope: device.scopeKey, ...result }); setFailure(undefined); }
    } catch (error) {
      if (request.current === sequence) setFailure({ id, scope: device.scopeKey, message: stageError(error).message });
    } finally {
      if (request.current === sequence) setLoading(false);
    }
  }, [enabled, id, device]);

  useEffect(() => {
    if (enabled) void refresh();
    else { request.current += 1; abortRef.current?.abort(); setData(undefined); setFailure(undefined); setLoading(false); }
    return () => { request.current += 1; abortRef.current?.abort(); };
  }, [enabled, id, refresh, requirement?.updatedAt, requirement?.activeStageRunId]);

  const current = enabled && data?.id === id && data.scope === device.scopeKey ? data : undefined;
  const error = enabled && failure?.id === id && failure.scope === device.scopeKey ? failure.message : '';
  return { runs: current?.runs ?? [], supportsPlanRecovery: current?.supportsPlanRecovery === true, loading, failure: error, refresh };
}
