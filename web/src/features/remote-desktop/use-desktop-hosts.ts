import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { createRemoteDesktopAPI, RemoteDesktopBridgeStatus, RemoteDesktopHost } from './remote-desktop-api';

const platforms: Record<string, string> = { windows: 'Windows', darwin: 'macOS', linux: 'Linux' };

function hostOptions(hosts: RemoteDesktopHost[]) {
  const counts = new Map<string, number>();
  const labels = hosts.map(host => platforms[host.platform] || host.platform || '远端主机');
  labels.forEach(label => counts.set(label, (counts.get(label) || 0) + 1));
  const names = hosts.map((host, i) => counts.get(labels[i]) === 1 || !host.name
    ? labels[i]
    : `${labels[i]} · ${host.name}`);
  return hosts.map((host, i) => {
    const label = names.indexOf(names[i]) === names.lastIndexOf(names[i])
      ? names[i]
      : `${names[i]} · ${host.id.slice(-6)}`;
    return { value: host.id, label: host.online ? label : `${label}（桌面服务未运行）`, disabled: !host.online };
  });
}

export function useDesktopHosts(api: ReturnType<typeof createRemoteDesktopAPI>, bridge?: RemoteDesktopBridgeStatus) {
  const [hosts, setHosts] = useState<RemoteDesktopHost[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [selected, select] = useState('');
  const revision = useRef(0);
  const refresh = useCallback(async () => {
    const request = ++revision.current;
    setLoading(true);
    setError('');
    try {
      const next = await api.getHosts();
      if (revision.current === request) setHosts(next);
    } catch (err) {
      if (revision.current === request) setError(err instanceof Error ? err.message : '读取远端主机失败');
    } finally {
      if (revision.current === request) setLoading(false);
    }
  }, [api]);

  useEffect(() => {
    void refresh();
    return () => { revision.current += 1; };
  }, [refresh]);

  // Keep the active computer selected across polling and route changes. Never
  // select a different machine just because the old one disappeared.
  const connected = bridge?.state === 'connected';
  const activeId = connected ? bridge.hostId : '';
  useEffect(() => {
    if (activeId) select(activeId);
  }, [activeId]);
  const options = useMemo(() => {
    // Discovery may time out while a healthy existing bridge is still usable.
    if (!activeId || !bridge?.remoteHostInfo || hosts.some(h => h.id === activeId && h.online)) {
      return hostOptions(hosts);
    }
    const { platform, hostName } = bridge.remoteHostInfo;
    return hostOptions([
      ...hosts.filter(h => h.id !== activeId),
      { id: activeId, platform, name: hostName || '', online: true }
    ]);
  }, [hosts, activeId, bridge?.remoteHostInfo]);
  const id = connected ? activeId : selected;
  const hostId = options.find(o => o.value === id && !o.disabled)?.value || '';
  return { options, hostId, select, loading, error, refresh };
}
