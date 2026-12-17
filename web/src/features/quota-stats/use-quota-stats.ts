import { useCallback, useEffect, useRef, useState } from 'react';

import { accountsAPI } from '@/services/api';
import type { AccountQuotaStatsResponse, QuotaStatsGranularity } from '@/types';

export interface UseQuotaStatsOptions {
  provider: string;
  accountRef: string;
  windowMinutes: number;
  scopeKey: string;
  rangeDays: number;
  /** 空字符串 = 由服务端按账号能力自动选（有窗口明细看窗口，否则给日统计）。 */
  granularity: QuotaStatsGranularity | '';
}

export interface UseQuotaStatsResult {
  data: AccountQuotaStatsResponse | null;
  loading: boolean;
  error: string | null;
  reload: () => Promise<void>;
}

function readErrorMessage(error: unknown) {
  const response = (error as { response?: { status?: number; data?: { error?: string } } })?.response;
  if (response?.data?.error === 'account_not_found') return '当前 Server 未找到该账号，请返回账号列表重新选择。';
  if (response?.status === 401) return '当前 Server 授权已失效，请重新连接。';
  if (response?.status === 404) return '当前 Server 不支持额度统计，请更新 Server。';
  if (response?.status === 400) return '统计范围或窗口已失效，请重新选择。';
  if (response?.status) return `额度统计服务异常（HTTP ${response.status}），请重试。`;
  return '未收到有效的额度统计，请检查连接后重试。';
}

// Do not render an earlier range under the next filter, even for the render
// before useEffect starts its read. Only refreshes of the same query may reuse it.
export function useQuotaStats(options: UseQuotaStatsOptions): UseQuotaStatsResult {
  const { provider, accountRef, windowMinutes, scopeKey, rangeDays, granularity } = options;
  const key = JSON.stringify([provider, accountRef, windowMinutes, scopeKey, rangeDays, granularity]);
  const [snapshot, setSnapshot] = useState<{
    key: string;
    data: AccountQuotaStatsResponse | null;
    error: string | null;
    loading: boolean;
  }>();
  const sequenceRef = useRef(0);

  const reload = useCallback(async () => {
    if (!provider || !accountRef) return;
    const sequence = ++sequenceRef.current;
    setSnapshot(prev => ({ key, data: prev?.key === key ? prev.data : null, loading: true, error: null }));
    try {
      const data = await accountsAPI.getQuotaStats(provider, accountRef, {
        window: windowMinutes || undefined,
        scope: scopeKey || undefined,
        rangeDays,
        granularity: granularity || undefined
      });
      if (sequenceRef.current !== sequence) return;
      // The API also accepts numeric references and returns their canonical ID.
      if (!data?.ok || data.provider !== provider || (accountRef.startsWith('acct_') && data.accountRef !== accountRef)
        || !data.range || !Array.isArray(data.dimensions) || !Array.isArray(data.windows)
        || !Array.isArray(data.usageBuckets) || (data.granularity === 'window' ? !data.summary : !data.usageSummary)) {
        throw new Error('invalid_quota_snapshot');
      }
      setSnapshot({ key, data, loading: false, error: null });
    } catch (error) {
      if (sequenceRef.current !== sequence) return;
      setSnapshot({ key, data: null, loading: false, error: readErrorMessage(error) });
    }
  }, [accountRef, granularity, key, provider, rangeDays, scopeKey, windowMinutes]);

  useEffect(() => {
    void reload();
    return () => { sequenceRef.current += 1; };
  }, [reload]);

  const current = snapshot?.key === key ? snapshot : null;
  return {
    data: current?.data ?? null,
    loading: current?.loading ?? Boolean(provider && accountRef),
    error: current?.error ?? null,
    reload
  };
}
