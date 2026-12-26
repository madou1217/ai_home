import { useEffect, useRef, useState } from 'react';
import { Input, Select } from 'antd';
import { CalculatorOutlined } from '@ant-design/icons';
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
  const [catalogLoading, setCatalogLoading] = useState(true);
  const [query, setQuery] = useState({ provider: '', account: '', model: '', key: '' });
  const [preview, setPreview] = useState<EffectiveConcurrency>();
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(false);
  const request = useRef(0);

  // 自动加载账号与 Key 目录，无需先点击按钮才展开筛选栏。
  useEffect(() => {
    let active = true;
    setCatalogLoading(true);
    Promise.all([accountsAPI.list({}, target), clientKeysAPI.list()])
      .then(([list, keys]) => {
        if (!active || !isCurrent()) return;
        if (Array.isArray(list.accounts)) {
          setCatalog({ accounts: list.accounts, keys: Array.isArray(keys) ? keys : [] });
        }
      })
      .catch(() => {
        // 静默回退：用户仍可点计算按钮重试。
      })
      .finally(() => {
        if (active && isCurrent()) setCatalogLoading(false);
      });
    return () => { active = false; };
  }, [isCurrent, target]);

  useEffect(() => {
    request.current++;
    setPreview(undefined);
    setError('');
    setLoading(false);
  }, [config, query]);

  const compute = async () => {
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
        if (!Array.isArray(list.accounts) || (list.hydrating && !list.accounts.length)) {
          throw new Error('账号目录未就绪，请稍后重试。');
        }
        setCatalog({ accounts: list.accounts, keys: Array.isArray(keys) ? keys : [] });
      }
      const result = await clientKeysAPI.effectiveConcurrency(query, target);
      if (current()) setPreview(result);
    } catch (err) {
      if (current()) setError(err instanceof Error ? err.message : '读取并发上限失败');
    } finally {
      if (current()) setLoading(false);
    }
  };

  const selected = catalog?.accounts.find((row) => row.accountRef === query.account);

  return (
    <SettingSection
      title="生效上限预览"
      description="读取当前运行中网关的实际生效值（不含未保存草稿）。各层同时生效，取最小非零上限。"
      extra={(
        <Link
          to={selected && !requiresAccountReauth(selected)
            ? `${accountReturnRoute(selected.provider, selected.accountRef)}&runtime=limits`
            : scopedRoute('/accounts')}
        >
          {selected && !requiresAccountReauth(selected) ? '设置此账号上限' : '前往账号管理'}
        </Link>
      )}
    >
      <div className="gateway-preview-grid">
        <div className="gateway-preview-field">
          <span className="gateway-preview-label">供应商</span>
          <Select
            aria-label="预览供应商"
            allowClear
            loading={catalogLoading}
            style={{ width: '100%' }}
            options={providerOptions}
            placeholder="全部供应商"
            value={query.provider || undefined}
            onChange={(value) => setQuery({ ...query, provider: value || '', account: '', model: '' })}
          />
        </div>
        <div className="gateway-preview-field">
          <span className="gateway-preview-label">账号</span>
          <Select
            aria-label="预览账号"
            allowClear
            showSearch
            loading={catalogLoading}
            optionFilterProp="label"
            style={{ width: '100%' }}
            placeholder="任意账号"
            value={query.account || undefined}
            onChange={(value) => setQuery({ ...query, account: value || '', model: '' })}
            options={(catalog?.accounts || [])
              .filter((row) => !query.provider || row.provider === query.provider)
              .map((row) => ({
                value: row.accountRef,
                label: `${row.provider} · ${row.displayName || row.email || row.accountRef}`,
              }))}
          />
        </div>
        <div className="gateway-preview-field">
          <span className="gateway-preview-label">模型 ID</span>
          <Input
            aria-label="预览模型"
            allowClear
            disabled={!selected}
            placeholder={selected ? '可选模型 ID' : '先指定账号'}
            value={query.model}
            onChange={(event) => setQuery({ ...query, model: event.target.value })}
          />
        </div>
        <div className="gateway-preview-field">
          <span className="gateway-preview-label">客户端 Key</span>
          <Select
            aria-label="预览客户端 Key"
            allowClear
            loading={catalogLoading}
            style={{ width: '100%' }}
            placeholder="总 Key"
            value={query.key || undefined}
            options={(catalog?.keys || [])
              .filter((key) => !key.master && key.enabled)
              .map((key) => ({ value: key.id, label: `${key.name} (${key.prefix})` }))}
            onChange={(value) => setQuery({ ...query, key: value || '' })}
          />
        </div>
        <div className="gateway-preview-action">
          <Button type="primary" icon={<CalculatorOutlined />} loading={loading} onClick={() => void compute()}>
            计算生效值
          </Button>
        </div>
      </div>

      {error ? <InlineNote tone="error" style={{ marginTop: 12 }}>{error}</InlineNote> : null}

      {preview ? (
        <div className="gateway-preview-matrix aih-panel-enter" role="status">
          <div className="gateway-preview-final">
            <span className="gateway-preview-final-label">最终生效并发</span>
            <strong className="gateway-preview-final-val">{preview.effective || '不限'}</strong>
          </div>
          <div className="gateway-preview-cells">
            <div className="gateway-preview-cell"><em>系统上限</em><strong>{preview.systemMax || '不限'}</strong></div>
            <div className="gateway-preview-cell"><em>供应商默认</em><strong>{preview.providerDefault || '继承'}</strong></div>
            <div className="gateway-preview-cell"><em>账号默认</em><strong>{preview.accountDefault || '不限'}</strong></div>
            <div className="gateway-preview-cell"><em>账号上限</em><strong>{preview.accountMax || '不限'}</strong></div>
            {query.model ? <div className="gateway-preview-cell"><em>模型上限</em><strong>{preview.modelMax || '不限'}</strong></div> : null}
            <div className="gateway-preview-cell"><em>Key 上限</em><strong>{preview.keyMax || '不限'}</strong></div>
            {selected ? (
              <div className="gateway-preview-cell">
                <em>账号 RPM / TPM</em>
                <strong>{preview.accountRpmLimit || '不限'} / {preview.accountTpmLimit || '不限'}</strong>
              </div>
            ) : null}
            {query.key ? (
              <div className="gateway-preview-cell">
                <em>Key RPM / TPM / 日</em>
                <strong>{preview.keyRpmLimit || '不限'} / {preview.keyTpmLimit || '不限'} / {preview.keyDailyTokenLimit || '不限'}</strong>
              </div>
            ) : null}
          </div>
        </div>
      ) : null}
    </SettingSection>
  );
}
