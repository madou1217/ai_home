import { useEffect, useMemo, useState } from 'react';
import { accountsAPI } from '@/services/api';
import type { ProviderFingerprintPolicy } from '@/types';

/**
 * 拉取各 OAuth Provider 的客户端指纹策略（精确版本由服务端解析器下发）。
 *
 * 只在页面挂载时取一次；版本变化频率低，不需要轮询。失败时返回空表，
 * 指纹徽标不显示，不影响账号列表。
 */
export function useAccountFingerprints() {
  const [providers, setProviders] = useState<ProviderFingerprintPolicy[]>([]);

  useEffect(() => {
    let cancelled = false;
    accountsAPI
      .fingerprints()
      .then((response) => {
        if (cancelled || !response?.ok) return;
        setProviders(Array.isArray(response.providers) ? response.providers : []);
      })
      .catch(() => {
        /* 可选信息：失败不打扰账号列表 */
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const byProvider = useMemo(
    () => new Map(providers.map((policy) => [policy.provider, policy])),
    [providers]
  );

  return { providers, byProvider };
}
