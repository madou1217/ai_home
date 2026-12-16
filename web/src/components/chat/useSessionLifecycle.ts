import { useCallback, useEffect, useState } from 'react';
import type { Provider, ProviderSessionLifecycleCapability } from '@/types';
import { sessionsAPI } from '@/services/api';

export type SessionLifecycleCapabilities = Partial<Record<Provider, ProviderSessionLifecycleCapability>>;

export function useSessionLifecycleCapabilities(enabled = true) {
  const [capabilities, setCapabilities] = useState<SessionLifecycleCapabilities>({});
  const [loading, setLoading] = useState(enabled);

  const reload = useCallback(async () => {
    setLoading(true);
    try {
      setCapabilities(await sessionsAPI.getSessionLifecycleCapabilities());
    } catch {
      setCapabilities({});
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (enabled) void reload();
  }, [enabled, reload]);

  return { capabilities, loading, reload };
}

export function lifecycleErrorMessage(error: any, fallback: string) {
  return String(error?.response?.data?.message || error?.message || fallback);
}
