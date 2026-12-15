import type { WebUiTransportTarget } from '@/services/webui-auth-transport';
import { useCallback, useEffect, useRef, useState } from 'react';
import { requirementsAPI, type Requirement } from './requirements-api';
import { stageError, type RequirementStageRun } from './requirement-stage-types';

export default function useRequirementStageRuns(requirement: Requirement | null | undefined, device: WebUiTransportTarget) {
  const id = requirement?.id || '';
  const enabled = Boolean(requirement?.workflow);
  const [data, setData] = useState<{ id: string; runs: RequirementStageRun[] }>({ id: '', runs: [] });
  const [loading, setLoading] = useState(false);
  const [failure, setFailure] = useState('');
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
      const runs = await requirementsAPI.stageRuns(id, device, controller.signal);
      if (request.current === sequence) { setData({ id, runs }); setFailure(''); }
    } catch (error) {
      if (request.current === sequence) setFailure(stageError(error).message);
    } finally {
      if (request.current === sequence) setLoading(false);
    }
  }, [enabled, id, device]);

  useEffect(() => {
    if (enabled) void refresh();
    else { request.current += 1; abortRef.current?.abort(); setData({ id, runs: [] }); setFailure(''); setLoading(false); }
    return () => { request.current += 1; abortRef.current?.abort(); };
  }, [enabled, id, refresh, requirement?.updatedAt, requirement?.activeStageRunId]);

  return { runs: data.id === id && enabled ? data.runs : [], loading, failure, refresh };
}
