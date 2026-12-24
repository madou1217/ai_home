import { useEffect, useRef, useState } from 'react';
import { message } from 'antd';
import type { Account } from '@/types';
import { requiresAccountReauth } from './account-state';
import type { AccountRuntimeSettingsTab } from './AccountRuntimeSettingsModal';

type Identity = Pick<Account, 'provider' | 'accountRef'>;

/** Keep the identity, not a stale account object or a provider-family label. */
export function useAccountRuntimeSelection(
  accounts: Account[], target: Identity | null, ready: boolean, search: string,
  showDetail?: (ref: string | null) => void
) {
  const [selection, setSelection] = useState<{ record: Identity; tab: AccountRuntimeSettingsTab }>();
  const handled = useRef('');
  const match = (record: Identity) => accounts.find(item => item.provider === record.provider && item.accountRef === record.accountRef);
  const account = selection && match(selection.record);
  const allowed = account && !requiresAccountReauth(account);
  const limits = new URLSearchParams(search).get('runtime') === 'limits';
  useEffect(() => {
    if (selection && !allowed) setSelection(undefined);
  }, [selection, allowed]);
  useEffect(() => {
    if (!target) {
      handled.current = '';
      return;
    }
    const key = JSON.stringify([target.provider, target.accountRef, limits]);
    if (!ready || handled.current === key) return;
    const record = accounts.find(item => item.provider === target.provider && item.accountRef === target.accountRef);
    handled.current = key;
    setSelection(undefined);
    showDetail?.(null);
    if (!record) {
      message.warning('当前 Server 未找到指定供应商的账号。');
      return;
    }
    const frame = requestAnimationFrame(() => {
      document.querySelector<HTMLElement>(`[data-account-ref="${CSS.escape(record.accountRef)}"]`)
        ?.scrollIntoView({ block: 'center', behavior: 'smooth' });
    });
    if (limits && !requiresAccountReauth(record)) setSelection({ record: target, tab: 'limits' });
    else {
      if (limits) message.info('需要重新登录后才能修改账号上限。');
      showDetail?.(record.accountRef);
    }
    return () => cancelAnimationFrame(frame);
  }, [accounts, limits, ready, target, showDetail]);
  return {
    runtimeSettingsAccount: allowed ? account : null,
    initialTab: selection?.tab || ('egress' as const),
    setRuntimeSettingsAccount: (record: Account | null, tab: AccountRuntimeSettingsTab = 'egress') =>
      setSelection(record && !requiresAccountReauth(record)
        ? { record: { provider: record.provider, accountRef: record.accountRef }, tab }
        : undefined)
  };
}
