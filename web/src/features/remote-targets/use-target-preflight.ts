import { useCallback, useEffect, useState } from 'react';
import { remoteTargetsAPI } from '@/services/api';
import { livePreflightReport } from './remote-targets-model';
import type { RemotePreflightReport, RemoteTargetCandidate, RemoteTargetSelector } from './remote-targets-model';

interface SelectedTarget {
  id: string;
  transport: string;
  workspaceRoot: string;
  selector: Required<Pick<RemoteTargetSelector, 'serverId' | 'workspaceId' | 'harness' | 'provider' | 'accountRef' | 'model'>>
    & Pick<RemoteTargetSelector, 'workspaceBinding' | 'connectionId'>;
}

function readSelection(key: string, serverId: string, workspaceId?: string): SelectedTarget | null {
  try {
    const saved = JSON.parse(localStorage.getItem(key) || 'null');
    const selector = saved?.selector;
    if (typeof saved?.id !== 'string' || typeof saved.transport !== 'string' || typeof saved.workspaceRoot !== 'string' || !selector || selector.serverId !== serverId ||
        (workspaceId && selector.workspaceId !== workspaceId)) return null;
    const { harness, provider, accountRef, model, workspaceBinding, connectionId } = selector;
    if (![selector.workspaceId, workspaceBinding, harness, provider, accountRef, model].every((value) => typeof value === 'string' && value.length)) return null;
    if (connectionId !== undefined && typeof connectionId !== 'string') return null;
    return { id: saved.id, transport: saved.transport, workspaceRoot: saved.workspaceRoot, selector: { serverId, workspaceId: selector.workspaceId, workspaceBinding, connectionId, harness, provider, accountRef, model } };
  } catch {
    return null;
  }
}

export function useTargetPreflight(scope: string, serverId: string, workspaceId?: string) {
  const key = serverId && `aih:remote-target:${encodeURIComponent(scope)}:${encodeURIComponent(serverId)}:${encodeURIComponent(workspaceId || '')}`;
  const [selected, setSelected] = useState<SelectedTarget | null>(null);
  const [result, setResult] = useState<{ selection: SelectedTarget; report?: RemotePreflightReport; error?: string } | null>(null);

  useEffect(() => {
    setSelected(key ? readSelection(key, serverId, workspaceId) : null);
  }, [key, serverId, workspaceId]);

  useEffect(() => {
    if (!selected || selected.selector.serverId !== serverId) return undefined;
    const controller = new AbortController();
    remoteTargetsAPI.preflight({ ...selected.selector, signal: controller.signal }).then(({ resolution }) => {
      if (controller.signal.aborted) return;
      const target = resolution?.target;
      const expected = selected.selector;
      if (target?.id !== selected.id || target.serverId !== expected.serverId || target.workspaceId !== expected.workspaceId ||
          (target.transport || 'ssh') !== selected.transport || (target.workspaceRoot || '') !== selected.workspaceRoot ||
          (target.connectionId || undefined) !== expected.connectionId ||
          (expected.workspaceBinding && target.workspaceBinding !== expected.workspaceBinding) ||
          target.harness !== expected.harness || target.provider !== expected.provider || target.accountRef !== expected.accountRef ||
          target.catalogModelId !== expected.model || !resolution.preflight) throw new Error('Server 返回的目标与选择不一致');
      setResult({ selection: selected, report: livePreflightReport(target.transport, resolution.preflight) });
    }).catch((error) => {
      if (!controller.signal.aborted) {
        const body = error?.response?.data;
        const message = body?.error === 'target_workspace_changed' ? '工作区位置已变更，请重新选择执行目标' :
          body?.message || (typeof body?.error === 'string' && body.error) || error?.message || '目标预检失败';
        setResult({ selection: selected, error: message });
      }
    });
    return () => controller.abort();
  }, [selected, serverId]);

  function choose(candidate: RemoteTargetCandidate | null) {
    const next = candidate && {
      id: candidate.id,
      transport: candidate.workspace.transport || 'ssh',
      workspaceRoot: candidate.workspace.remoteRoot || '',
      selector: {
        serverId: candidate.serverId, workspaceId: candidate.workspace.id, workspaceBinding: candidate.workspace.binding,
        connectionId: candidate.workspace.connectionId || undefined, harness: candidate.runner.id,
        provider: candidate.model.provider, accountRef: candidate.account.accountRef, model: candidate.model.catalogModelId
      }
    };
    setSelected(next);
    if (!key) return;
    try {
      if (next?.selector.workspaceBinding) localStorage.setItem(key, JSON.stringify(next));
      else localStorage.removeItem(key);
    } catch { /* Keep the choice in memory if storage is unavailable. */ }
  }

  const retry = useCallback(() => setSelected((value) => value && { ...value }), []);
  const current = selected?.selector.serverId === serverId ? selected : null;
  const currentResult = result?.selection === current ? result : null;
  return { selected: current, choose, retry, loading: Boolean(current && !currentResult), report: currentResult?.report, error: currentResult?.error };
}
