import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { TerminalDirectorySession } from '@/services/api';
import { resolveLiveActiveServerId } from './live-server-scope';
import { isRunningNativeTmux, useTerminalDirectory } from './use-terminal-directory';
import type { WebTerminalTab } from './web-terminal-context';

// Discovery is read-only. A saved identity is never an instruction to attach,
// create a viewer PTY, or forget the original task when discovery is uncertain.
export function useTerminalAvailability(
  serverId: string,
  tabs: WebTerminalTab[],
  directoryEnabled: boolean,
  serverGeneration = 0,
  viewerKeys?: ReadonlySet<string>,
) {
  const directory = useTerminalDirectory(serverId, directoryEnabled, serverGeneration);
  const scopeSeqRef = useRef(0);
  const scopeKey = `${serverId}:${serverGeneration}`;
  const lastScopeKeyRef = useRef(scopeKey);
  if (lastScopeKeyRef.current !== scopeKey) {
    lastScopeKeyRef.current = scopeKey;
    scopeSeqRef.current += 1;
  }
  const serverScopeSeq = scopeSeqRef.current;

  const [observation, setObservation] = useState(() => ({
    serverScopeSeq,
    admitted: new Set<string>()
  }));

  // A card can supply fresh positive evidence even when background polling is off.
  const admitNativeSessions = useCallback((sessions: TerminalDirectorySession[]) => {
    if (serverScopeSeq !== scopeSeqRef.current || resolveLiveActiveServerId() !== serverId) return;
    const live = sessions.filter(isRunningNativeTmux);
    if (!live.length) return;
    setObservation((current) => {
      const admitted = new Set(current.serverScopeSeq === serverScopeSeq ? current.admitted : []);
      for (const item of live) admitted.add(item.sessionKey);
      if (current.serverScopeSeq === serverScopeSeq && admitted.size === current.admitted.size) return current;
      return { serverScopeSeq, admitted };
    });
  }, [serverId, serverScopeSeq]);

  // Admission belongs to the current viewer, not to the persisted layout.
  // A missing row (even in a successful list) is not an exit. Only an explicit
  // exit revokes a mounted viewer; dormant/closed tabs need fresh admission.
  useEffect(() => {
    const keys = new Set(tabs.filter((tab) => directory.enabled && tab.serverId === serverId
      && (!viewerKeys || viewerKeys.has(tab.sessionKey))).map((tab) => tab.sessionKey));
    const settled = directory.enabled && !directory.loading && !directory.error;
    const sessions = settled ? directory.sessions.filter((item) => keys.has(item.sessionKey)) : [];
    for (const item of sessions) {
      if (item.source === 'native' && item.status === 'exited') keys.delete(item.sessionKey);
    }
    setObservation((current) => {
      if (current.serverScopeSeq !== serverScopeSeq) return current;
      const admitted = new Set([...current.admitted].filter((key) => keys.has(key)));
      return admitted.size === current.admitted.size ? current : { serverScopeSeq, admitted };
    });
    if (settled) admitNativeSessions(sessions);
  }, [admitNativeSessions, directory.enabled, directory.error, directory.loading, directory.sessions, serverId, serverScopeSeq, tabs, viewerKeys]);

  const admitted = observation.serverScopeSeq === serverScopeSeq ? observation.admitted : undefined;
  const unavailableKeys = useMemo(() => new Set(tabs.filter((tab) => tab.serverId === serverId
    && tab.sessionKey.startsWith('native:') && !admitted?.has(tab.sessionKey)).map((tab) => tab.sessionKey)),
  [admitted, serverId, tabs]);
  const unavailableRef = useRef(unavailableKeys);
  unavailableRef.current = unavailableKeys;
  const interactiveTabs = useMemo(() => tabs.filter((tab) => !unavailableKeys.has(tab.sessionKey)), [tabs, unavailableKeys]);
  const unavailableTabs = useMemo(() => tabs.filter((tab) => unavailableKeys.has(tab.sessionKey)), [tabs, unavailableKeys]);
  const isUnavailable = useCallback((key: string) => unavailableRef.current.has(key), []);

  // 项目 shell（非 native 身份）没有「任务」可保：目录成功返回且连续两次快照都查不到它，
  // 就说明服务端该会话确实不存在，保留它只会留下无法接入的失效标签。
  const settledDirectory = directory.enabled && !directory.loading && !directory.error;
  const directoryKeys = useMemo(
    () => new Set(directory.sessions.map((item) => item.sessionKey)),
    [directory.sessions],
  );
  // Opening another viewer can change tabs without a new directory snapshot.
  const firstMissingRef = useRef(new Map<string, ReadonlySet<string>>());
  const goneShellKeys = useMemo(() => {
    const gone = new Set<string>();
    if (!settledDirectory) {
      firstMissingRef.current.clear();
      return gone;
    }
    const shellTabs = tabs.filter(
      (tab) => tab.serverId === serverId && !tab.sessionKey.startsWith('native:') && (!viewerKeys || viewerKeys.has(tab.sessionKey)),
    );
    const missing = new Set(shellTabs.map((tab) => tab.sessionKey).filter((key) => !directoryKeys.has(key)));
    for (const key of firstMissingRef.current.keys()) {
      if (!missing.has(key)) firstMissingRef.current.delete(key);
    }
    for (const key of missing) {
      const first = firstMissingRef.current.get(key);
      if (!first) firstMissingRef.current.set(key, directoryKeys);
      else if (first !== directoryKeys) gone.add(key);
    }
    return gone;
  }, [directoryKeys, serverId, settledDirectory, tabs, viewerKeys]);

  return { directory, interactiveTabs, unavailableTabs, isUnavailable, goneShellKeys, admitNativeSessions };
}
