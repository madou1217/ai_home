import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { egressUpstreamAPI } from './egress-upstream-api';
import { watchEgressUpstreams } from '@/services/api';
import type { EgressUpstream, EgressUpstreamAccount, EgressUpstreamView } from './types';

export interface AccountEgressEntry {
  account: EgressUpstreamAccount;
  upstream: Pick<EgressUpstream, 'id' | 'host' | 'official'>;
}

// 绑定改动后由调用方或服务端事件刷新，晚到的旧视图不能覆盖新绑定。

/**
 * 账号列表的出口摘要：accountRef → 该账号的出口 / 车道 / 当前网络判定 + 所属上游。
 * 数据与「上游地区策略」面板同源（GET /v0/webui/egress-upstreams），读失败时返回空表（徽标不显示）。
 */
export function useAccountEgressSummary() {
  const [view, setView] = useState<EgressUpstreamView | null>(null);
  const request = useRef(0);

  const reload = useCallback(async () => {
    const id = ++request.current;
    try {
      const next = await egressUpstreamAPI.view();
      if (id === request.current) setView(next);
    } catch {
      /* 可选信息：失败不打扰账号列表 */
    }
  }, []);

  useEffect(() => {
    void reload();
    const source = watchEgressUpstreams();
    source.onmessage = () => { void reload(); };
    return () => { request.current++; source.close(); };
  }, [reload]);

  const byAccount = useMemo(() => {
    const map = new Map<string, AccountEgressEntry>();
    (view?.upstreams || []).forEach((upstream) => {
      upstream.accounts.forEach((account) => {
        map.set(account.accountRef, { account, upstream: { id: upstream.id, host: upstream.host, official: upstream.official } });
      });
    });
    return map;
  }, [view]);

  return { view, byAccount, reload };
}
