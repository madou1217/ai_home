import { useEffect, useRef, useState } from 'react';
import { Input, Select, Space } from 'antd';
import { Link } from 'react-router-dom';
import type { Account, ClientKeyRow, EffectiveConcurrency, GatewayConcurrencyConfig } from '@/types';
import { accountsAPI, clientKeysAPI } from '@/services/api';
import { accountReturnRoute, scopedRoute } from '@/services/app-navigation';
import { useDeviceOperationScope } from '@/hooks/use-device-operation-scope';
import { requiresAccountReauth } from '@/features/accounts/account-state';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import SettingSection from '@/components/ui/SettingSection';

interface Props {
  providerOptions: { value: string; label: string }[];
  config: GatewayConcurrencyConfig;
}

export default function ConcurrencyPreview({ providerOptions, config }: Props) {
  const { target, isCurrent } = useDeviceOperationScope();
  const [catalog, setCatalog] = useState<{ accounts: Account[]; keys: ClientKeyRow[] }>();
  const [query, setQuery] = useState({ provider: '', account: '', model: '', key: '' });
  const [preview, setPreview] = useState<EffectiveConcurrency>();
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(false);
  const request = useRef(0);
  useEffect(() => {
    request.current++;
    setPreview(undefined);
    setError('');
    setLoading(false);
  }, [config, query]);

  const load = async () => {
    if (!isCurrent() || loading) return;
    const id = ++request.current;
    const current = () => id === request.current && isCurrent();
    setError('');
    setPreview(undefined);
    setLoading(true);
    try {
      if (!catalog) {
        const [list, keys] = await Promise.all([accountsAPI.list({}, target), clientKeysAPI.list()]);
        if (!current()) return;
        if (!Array.isArray(list.accounts) || list.hydrating && !list.accounts.length) throw new Error('账号目录未就绪，请稍后重试。');
        setCatalog({ accounts: list.accounts, keys });
      } else {
        const result = await clientKeysAPI.effectiveConcurrency(query, target);
        if (current()) setPreview(result);
      }
    } catch (err) {
      if (current()) setError(err instanceof Error ? err.message : '读取并发上限失败');
    } finally {
      if (current()) setLoading(false);
    }
  };
  const selected = catalog?.accounts.find(row => row.accountRef === query.account);
  return (
    <SettingSection title="生效上限预览" description="只读取当前生效值，不包含未保存的草稿。各层同时生效，取最小的非零上限。"
      extra={<Link to={selected && !requiresAccountReauth(selected)
        ? `${accountReturnRoute(selected.provider, selected.accountRef)}&runtime=limits` : scopedRoute('/accounts')}>
        {selected && !requiresAccountReauth(selected) ? '设置此账号上限' : '前往账号管理'}
      </Link>}>
      <Space wrap>
        {catalog && <>
          <Select aria-label="预览供应商" allowClear style={{ width: 176 }} options={providerOptions} placeholder="全部供应商"
            value={query.provider || undefined} onChange={value => setQuery({ ...query, provider: value || '', account: '', model: '' })} />
          <Select aria-label="预览账号" allowClear showSearch optionFilterProp="label" style={{ width: 205 }} placeholder="任意账号"
            value={query.account || undefined} onChange={value => setQuery({ ...query, account: value || '', model: '' })}
            options={catalog.accounts.filter(row => !query.provider || row.provider === query.provider).map(row => ({
              value: row.accountRef, label: `${row.provider} · ${row.displayName || row.email || row.accountRef}`
            }))} />
          <Input aria-label="预览模型" allowClear style={{ width: 176 }} disabled={!selected} placeholder="指定账号后可填模型 ID"
            value={query.model} onChange={e => setQuery({ ...query, model: e.target.value })} />
          <Select aria-label="预览客户端 Key" allowClear style={{ width: 176 }} placeholder="总 Key" value={query.key || undefined}
            options={catalog.keys.filter(key => !key.master && key.enabled).map(key => ({ value: key.id, label: `${key.name} (${key.prefix})` }))}
            onChange={value => setQuery({ ...query, key: value || '' })} />
        </>}
        <Button loading={loading} onClick={load}>{catalog ? '计算生效值' : '选择账号与客户端 Key'}</Button>
      </Space>
      {error && <InlineNote tone="error">{error}</InlineNote>}
      {preview && <div className="gateway-preview-result" role="status">
        <span className="gateway-preview-metric">最终生效：<strong>{preview.effective || '不限'}</strong></span>
        <span>系统：{preview.systemMax || '不限'}</span>
        <span>账号：{preview.accountMax || '不限'}</span>
        {query.model && <span>模型：{preview.modelMax || '不限'}</span>}
        <span>Key：{preview.keyMax || '不限'}</span>
        <span>供应商默认：{preview.providerDefault || '继承账号默认'}</span>
        <span>账号默认：{preview.accountDefault || '不限'}</span>
        {selected && <span>账号 RPM / TPM：{preview.accountRpmLimit || '不限'} / {preview.accountTpmLimit || '不限'}</span>}
        {query.key && <span>Key RPM / TPM / 日 Tokens：{preview.keyRpmLimit || '不限'} / {preview.keyTpmLimit || '不限'} / {preview.keyDailyTokenLimit || '不限'}</span>}
      </div>}
    </SettingSection>
  );
}
