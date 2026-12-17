import { useState } from 'react';
import { Button, Dropdown, message, Tooltip } from 'antd';
import { DownOutlined, CheckOutlined } from '@ant-design/icons';
import type { ManagedOpenAIModelItem } from '@/types';
import { modelsAPI } from '@/services/api';
import { notifyAccountModelCatalogChanged } from './account-model-catalog-events';

const labels: Record<string, string> = { none: '无', minimal: '极轻', low: '轻度', medium: '中', high: '高', xhigh: '极高', max: 'Max', ultra: 'Ultra' };
const order = Object.keys(labels);

/** Model capability is separate from the account-specific relay admission policy. */
export function RelayEffortSelect({ model, onSaved }: { model: ManagedOpenAIModelItem; onSaved: () => Promise<void> }) {
  const [saving, setSaving] = useState(false);
  const declared = (model.aih_reasoning_efforts || []).filter((value) => order.includes(value));
  const known = declared.length > 0;
  const options = order.filter((value) => !known || declared.includes(value) || model.relayEfforts?.includes(value));
  const inherited = model.relayEfforts === undefined;
  const selected = model.relayEfforts ?? options;
  const save = async (next: string[] | null) => {
    if (saving) return;
    setSaving(true);
    try {
      await modelsAPI.updateModel({ id: model.id, provider: model.provider, accountRef: model.accountRef, relayEfforts: next });
      notifyAccountModelCatalogChanged(model.accountRef);
      await onSaved();
      message.success('Relay 推理档位已更新');
    } catch (error: unknown) {
      const e = error as { response?: { data?: { message?: string } }; message?: string };
      message.error(e?.response?.data?.message || e?.message || '更新 Relay 推理档位失败');
    } finally { setSaving(false); }
  };
  return <Dropdown trigger={['click']} disabled={saving} menu={{
    items: [
      { key: 'inherit', label: '使用默认设置', icon: inherited ? <CheckOutlined /> : <span style={{ width: 14 }} /> },
      { type: 'divider' },
      ...options.map((value) => ({ key: value, label: <span style={{ display: 'flex', minWidth: 90, justifyContent: 'space-between', gap: 16 }}>{labels[value]}{selected.includes(value) ? <CheckOutlined /> : null}</span> })),
    ],
    onClick: ({ key, domEvent }) => {
      domEvent.stopPropagation();
      void save(key === 'inherit' ? null : options.filter((value) => value === key ? !selected.includes(value) : selected.includes(value)));
    }
  }}>
    <Tooltip title={known ? '仅允许所选 Effort 的 Relay 请求使用此账号模型；默认继承全部。自定义策略排除未声明 Effort 的请求。Ultra 若被客户端映射为 Max，则按实际收到的 Max 判断。' : '模型未声明支持的档位；这里配置的是 Relay 准入策略，不代表上游能力。'}>
      <Button size="small" type="default" loading={saving} aria-label={`配置 ${model.id} 的 Relay Effort`} onClick={(event) => event.stopPropagation()}>
        {inherited ? 'Effort · 默认' : `Effort · 已选择 ${selected.length} 个`} <DownOutlined />
      </Button>
    </Tooltip>
  </Dropdown>;
}
