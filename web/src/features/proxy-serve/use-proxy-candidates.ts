import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useDeviceOperationScope } from '@/hooks/use-device-operation-scope';
import { toolkitAPI, watchEgressUpstreams, type ToolkitProxyCandidate } from '@/services/api';

// Selection is a reference, never a cached node object or the label of a
// previous candidate. Legacy IDs can have an explicit selector from Server.
export function useProxyCandidates() {
  const { target, isCurrent } = useDeviceOperationScope();
  const generation = useRef(0);
  const [candidates, setCandidates] = useState<ToolkitProxyCandidate[]>([]);
  const [problem, setProblem] = useState('');
  const [loaded, setLoaded] = useState(false);
  const refresh = useCallback(async () => {
    if (!isCurrent()) return;
    const token = ++generation.current;
    try {
      const rows = await toolkitAPI.listProxyCandidates(target);
      if (token !== generation.current || !isCurrent()) return;
      setCandidates(rows);
      setLoaded(true);
      setProblem('');
    } catch {
      if (token === generation.current && isCurrent()) setProblem('暂时无法核实节点状态，请刷新后重试');
    }
  }, [target, isCurrent]);

  useEffect(() => {
    const source = watchEgressUpstreams();
    const onChange = () => {
      if (document.visibilityState === 'visible') void refresh();
    };
    source.onmessage = onChange;
    // Availability also depends on SSH and local listener lifetimes, which
    // may change independently of the node catalog.
    const timer = window.setInterval(onChange, 30000);
    document.addEventListener('visibilitychange', onChange);
    void refresh();
    return () => {
      ++generation.current;
      source.close();
      window.clearInterval(timer);
      document.removeEventListener('visibilitychange', onChange);
    };
  }, [refresh]);

  const bySelector = useMemo(() => new Map(candidates.map(row => [row.selector || row.id, row])), [candidates]);
  const options = useMemo(() => [
    { value: 'auto', label: '自动选择 · 可用出口', disabled: !candidates.some(item => item.available) },
    ...Array.from(bySelector, ([value, item]) => ({
      value,
      label: `${item.name || item.id} · ${item.source === 'ssh' ? 'SSH' : '出口池'} · ${item.id}${item.available ? '' : `（${item.error || '不可用'}）`}`,
      disabled: !item.available
    }))
  ], [bySelector, candidates]);
  const issue = (value: string, allowQuery = false) => {
    const key = value.trim();
    if (!key) return '';
    const item = bySelector.get(key);
    if (allowQuery && !item && !/^(?:auto$|pool$|node_|id:|ssh:)/i.test(key)) return '';
    if (problem) return problem;
    if (!loaded) return '正在核实出口';
    if (key === 'auto') return options[0].disabled ? '没有可用出口' : '';
    if (!item) return '所选出口已不存在或尚未启动，请重新选择';
    if (item.available) return '';
    return item.error ? `所选出口暂不可用：${item.error}` : '所选出口暂不可用，请恢复或重新选择';
  };
  const label = (value?: string) => value && (bySelector.get(value)?.name || value);
  return { options, bySelector, issue, label, refresh, problem };
}
