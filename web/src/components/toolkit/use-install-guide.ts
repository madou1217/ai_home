import { useCallback, useEffect, useRef, useState } from 'react';
import { toolkitAPI } from '@/services/api';
import type { ClientPlatform, EnvironmentGuideResponse } from '@/types';
import { toolkitRequestError } from './request-error';

export function useInstallGuide() {
  const [data, setData] = useState<EnvironmentGuideResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [platform, setPlatform] = useState<ClientPlatform | ''>('');
  const sequence = useRef(0);
  const load = useCallback(async (requested?: ClientPlatform) => {
    const id = ++sequence.current;
    if (requested) setPlatform(requested);
    setData(previous => previous?.platform === requested ? previous : null);
    setLoading(true);
    setError('');
    try {
      const result = await toolkitAPI.getEnvironmentGuide(requested);
      if (sequence.current !== id) return;
      if (!result.ok || (requested && result.platform !== requested)) throw new Error('安装指南与目标系统不匹配');
      setData(result);
      setPlatform(result.platform);
    } catch (err) {
      if (sequence.current === id) setError(toolkitRequestError(err, '读取安装指南失败'));
    } finally {
      if (sequence.current === id) setLoading(false);
    }
  }, []);
  useEffect(() => {
    void load();
    return () => { sequence.current++; };
  }, [load]);
  return { platform, data, load, error, loading };
}
