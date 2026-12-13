import { useEffect, useState } from 'react';
import { Button, Select } from 'antd';
import { ReloadOutlined } from '@ant-design/icons';
import { accountsAPI } from '@/services/api';
import { getAccountIdentityLabel } from '@/utils/account-labels';
import styles from './requirement-stages.module.css';

interface AccountOption {
  value: string;
  label: string;
  disabled: boolean;
}

// Discovery never waits on a model catalog. Keep the last labels on failure,
// but never treat a stale selection as permission to reuse a catalog.
export function useStageAccounts(enabled: boolean, accountRef: string) {
  const [options, setOptions] = useState<AccountOption[]>([]);
  const [loading, setLoading] = useState(true);
  const [failed, setFailed] = useState(false);
  const [reload, setReload] = useState(0);

  useEffect(() => {
    if (!enabled) { setOptions([]); return; }
    let active = true;
    setLoading(true);
    setFailed(false);
    void accountsAPI.list().then(({ accounts }) => {
      if (!active) return;
      setOptions(accounts.filter((account) => account.provider === 'codex' && !account.gateway && account.accountRef?.startsWith('acct_'))
        .map((account) => {
          const disabled = !account.configured || ('enabled' in account ? account.enabled !== true : account.status !== 'up');
          const id = account.displayId ? `#${account.displayId}` : account.accountRef;
          return { value: account.accountRef, label: `${id} · ${getAccountIdentityLabel(account)}${disabled ? '（不可用）' : ''}`, disabled };
        }).sort((a, b) => a.label.localeCompare(b.label, 'zh-CN', { numeric: true })));
    }).catch(() => { if (active) setFailed(true); })
      .finally(() => { if (active) setLoading(false); });
    return () => { active = false; };
  }, [enabled, reload]);

  const selected = enabled && !loading && !failed ? options.find((option) => option.value === accountRef && !option.disabled) : undefined;
  const problem = loading ? '' : failed ? '账号列表读取失败，请刷新后重试。' : !options.length ? '尚无本地 Codex 账号。'
    : accountRef && !selected ? '当前账号不可用，请选择其他账号或恢复后刷新。' : '';
  return { accountRef, options, selected, loading, problem, refresh: () => { setLoading(true); setReload((n) => n + 1); } };
}

export default function RequirementStageAccount({ accounts, previousRef, onSelect, onRefresh }: {
  accounts: ReturnType<typeof useStageAccounts>;
  previousRef?: string;
  onSelect: (ref: string) => void;
  onRefresh: () => void;
}) {
  const { options, accountRef, loading, problem } = accounts;
  const previous = options.find((option) => option.value === previousRef);
  return <div className={styles.accountLine}>
    <strong>本地 Codex 账号</strong>
    <Select aria-label="阶段执行账号" showSearch optionFilterProp="label" style={{ width: 320, maxWidth: '100%' }}
      placeholder="选择 Plan、Do 和 Review 的账号" value={accountRef || undefined} options={options}
      loading={loading} disabled={loading} onChange={onSelect} />
    <Button size="small" icon={<ReloadOutlined />} loading={loading} onClick={onRefresh}>刷新账号与模型</Button>
    {previousRef && previousRef !== accountRef ? <span className={styles.muted}>原账号：{previous?.label || previousRef}</span> : null}
    {problem ? <span role="status" className={styles.muted}>{problem}</span> : null}
  </div>;
}
