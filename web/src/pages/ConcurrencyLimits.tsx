import { useCallback, useEffect, useMemo, useState } from 'react';
import { Form, InputNumber, Space } from 'antd';
import { ReloadOutlined } from '@ant-design/icons';
import HudStateView from '@/components/hud/HudStateView';
import type { GatewayConcurrencyConfig } from '@/types';
import { clientKeysAPI, configAPI } from '@/services/api';
import { useDeviceOperationScope } from '@/hooks/use-device-operation-scope';
import { getProviderLabel, providerIds } from '@/providers/catalog';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import SettingSection, { SettingRow } from '@/components/ui/SettingSection';
import SettingStatusTag, { type SettingStatusState } from '@/components/ui/SettingStatusTag';
import SaveActionBar from '@/components/ui/SaveActionBar';
import ConcurrencyPreview from '@/features/settings/ConcurrencyPreview';
import '@/components/settings/gateway-settings.css';

type GlobalFormValues = GatewayConcurrencyConfig;
type InlineFeedback = { tone: 'success' | 'error'; text: string };

function normalizeGlobalConfig(
  values: Partial<GlobalFormValues> | undefined,
  providerKeys: string[]
): GatewayConcurrencyConfig {
  const providerDefaults: Record<string, number> = {};
  providerKeys.forEach((provider) => {
    const raw = Number(values?.providerDefaults?.[provider] || 0);
    if (raw > 0) providerDefaults[provider] = raw;
  });
  return {
    systemMax: Number(values?.systemMax || 0),
    queueLimit: Number(values?.queueLimit || 0),
    queueWaitTimeoutMs: Number(values?.queueWaitTimeoutMs || 0),
    retryAfterSeconds: Number(values?.retryAfterSeconds || 0),
    accountDefault: Number(values?.accountDefault || 0),
    providerDefaults
  };
}

function globalConfigsEqual(
  left: GatewayConcurrencyConfig,
  right: GatewayConcurrencyConfig,
  providerKeys: string[]
) {
  if (
    left.systemMax !== right.systemMax
    || left.queueLimit !== right.queueLimit
    || left.queueWaitTimeoutMs !== right.queueWaitTimeoutMs
    || left.retryAfterSeconds !== right.retryAfterSeconds
    || left.accountDefault !== right.accountDefault
  ) {
    return false;
  }
  return providerKeys.every(
    (provider) => Number(left.providerDefaults?.[provider] || 0) === Number(right.providerDefaults?.[provider] || 0)
  );
}

export default function ConcurrencyLimitsPanel() {
  const { target, isCurrent } = useDeviceOperationScope();
  const [config, setConfig] = useState<GlobalFormValues>();
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const load = useCallback(async () => {
    if (!isCurrent()) return;
    setLoading(true);
    setError('');
    try {
      const live = await clientKeysAPI.effectiveConcurrency({}, target);
      if (isCurrent()) setConfig(live.config);
    } catch (err) {
      if (isCurrent()) setError(err instanceof Error ? err.message : '读取网关上限失败');
    } finally {
      if (isCurrent()) setLoading(false);
    }
  }, [isCurrent, target]);
  useEffect(() => { void load(); }, [load]);
  if (loading && !config) return <HudStateView variant="loading" compact title="正在读取限流与并发配置…" />;
  if (error || !config) return <InlineNote tone="error" action={<Button onClick={load}>重试</Button>}>{error || '未收到网关配置'}</InlineNote>;
  return <GatewayLimits initial={config} load={load} />;
}

function GatewayLimits({ initial, load }: { initial: GlobalFormValues; load: () => Promise<void> }) {
  const { target, isCurrent } = useDeviceOperationScope();
  const [globalForm] = Form.useForm<GlobalFormValues>();
  const [globalConfig, setGlobalConfig] = useState(initial);
  const [savingGlobal, setSavingGlobal] = useState(false);
  const [globalFeedback, setGlobalFeedback] = useState<InlineFeedback | null>(null);
  const watchedGlobal = Form.useWatch([], globalForm);
  const providerKeys = useMemo(() => [...new Set([...providerIds, ...Object.keys(initial.providerDefaults)])].sort(), [initial]);
  const providerOptions = providerKeys.map(value => ({ value, label: `${getProviderLabel(value)} (${value})` }));
  const applyConfig = (saved: GlobalFormValues) => {
    setGlobalConfig(saved);
    // setFieldsValue merges objects; clear overrides absent from the fresh snapshot.
    globalForm.setFieldsValue({ ...saved, providerDefaults: Object.fromEntries(
      providerKeys.map(id => [id, saved.providerDefaults[id]])
    ) });
  };
  const normalizedPersistedGlobal = normalizeGlobalConfig(globalConfig, providerKeys);
  const globalDirty = !globalConfigsEqual(normalizeGlobalConfig(watchedGlobal ?? initial, providerKeys), normalizedPersistedGlobal, providerKeys);
  const globalStatus: SettingStatusState = savingGlobal ? 'saving' : globalFeedback?.tone === 'error' ? 'error' : globalDirty ? 'dirty' : 'applied';
  const saveGlobal = async () => {
    if (!isCurrent() || !globalDirty || savingGlobal) return;
    const values = await globalForm.validateFields().catch(() => null);
    if (!values || !isCurrent()) return;
    setSavingGlobal(true);
    setGlobalFeedback(null);
    try {
      const payload = normalizeGlobalConfig(values, providerKeys);
      const current = await clientKeysAPI.effectiveConcurrency({}, target);
      if (!isCurrent()) return;
      if (!globalConfigsEqual(current.config, normalizedPersistedGlobal, providerKeys)
        || Object.keys(current.config.providerDefaults).some(key => !providerKeys.includes(key))) {
        throw new Error('网关上限已变更。请记录草稿后放弃修改并刷新。');
      }
      await configAPI.updateServer({ concurrency: payload }, { boundTarget: target });
      const live = await clientKeysAPI.effectiveConcurrency({}, target);
      if (!isCurrent()) return;
      applyConfig(live.config);
      setGlobalFeedback(globalConfigsEqual(live.config, payload, providerKeys)
        ? { tone: 'success', text: '已核对运行中网关的上限' }
        : { tone: 'error', text: '写入后生效值与草稿不同，已显示网关实际值。' });
    } catch (err) {
      if (isCurrent()) setGlobalFeedback({ tone: 'error', text: err instanceof Error ? err.message : '无法确认生效值，请重新读取' });
    } finally {
      if (isCurrent()) setSavingGlobal(false);
    }
  };
  return (
    <div className="settings-form gateway-settings-stack">
      <Form
        form={globalForm}
        initialValues={initial}
        disabled={savingGlobal}
        layout="vertical"
        onValuesChange={() => {
          if (globalFeedback) setGlobalFeedback(null);
        }}
      >
        <SettingSection
          title="全局并发与排队"
          description="调整整个网关和各供应商的默认上限。单个账号和模型的限制在「账号 → 运行设置 → 限流与并发」中管理。"
          status={<SettingStatusTag status={globalStatus} compact />}
          extra={(
            <Button icon={<ReloadOutlined />} disabled={savingGlobal || globalDirty} onClick={() => void load()}>
              刷新
            </Button>
          )}
          footer={(
            <SaveActionBar
              dirty={globalDirty}
              saving={savingGlobal}
              status={globalStatus}
              saveLabel="保存全局配置"
              cleanSaveLabel="已应用"
              effectSummary="保存后立即作用于网关准入与排队，无需重启"
              feedback={globalFeedback?.text}
              feedbackTone={globalFeedback?.tone ?? 'muted'}
              onSave={() => void saveGlobal()}
              onReset={() => { applyConfig(globalConfig); setGlobalFeedback(null); }}
            />
          )}
        >
          <SettingRow
            title="系统最大并发"
            description="整个网关同时在途请求上限，0 表示不限。"
            persistedValue={`已应用：${normalizedPersistedGlobal.systemMax || '不限'}`}
            control={(
              <Form.Item name="systemMax" rules={[{ required: true, message: '请填写系统上限' }]}>
                <InputNumber precision={0} min={0} max={10000} style={{ width: 160 }} />
              </Form.Item>
            )}
          />
          <SettingRow
            title="排队上限与等待"
            description="并发满载时最多排队的请求数、最大等待时长与 429 重试建议。"
            persistedValue={`已应用：队列 ${normalizedPersistedGlobal.queueLimit} · 等待 ${normalizedPersistedGlobal.queueWaitTimeoutMs}ms · Retry-After ${normalizedPersistedGlobal.retryAfterSeconds}s`}
            layout="stacked"
            control={(
              <Space size={12} wrap>
                <Form.Item name="queueLimit" label="队列长度" rules={[{ required: true, message: '请填写队列长度' }]}>
                  <InputNumber precision={0} min={1} max={100000} style={{ width: 150 }} />
                </Form.Item>
                <Form.Item name="queueWaitTimeoutMs" label="排队等待 (ms)" rules={[{ required: true, message: '请填写等待时长' }]}>
                  <InputNumber precision={0} min={1} max={600000} style={{ width: 160 }} />
                </Form.Item>
                <Form.Item name="retryAfterSeconds" label="Retry-After (s)" rules={[{ required: true, message: '请填写重试时长' }]}>
                  <InputNumber precision={0} min={1} max={3600} style={{ width: 150 }} />
                </Form.Item>
              </Space>
            )}
          />
          <SettingRow
            title="账号默认并发"
            description="未设置 Provider 默认或账号覆盖时的兜底单账号并发。"
            persistedValue={`已应用：${normalizedPersistedGlobal.accountDefault || '不限'}`}
            control={(
              <Form.Item name="accountDefault" rules={[{ required: true, message: '请填写账号默认并发' }]}>
                <InputNumber precision={0} min={0} max={1024} style={{ width: 160 }} />
              </Form.Item>
            )}
          />
          <SettingRow
            title="Provider 默认并发"
            description="按供应商覆盖单账号默认并发，填 0 表示回落到账号默认并发。"
            layout="stacked"
            control={(
              <div className="gateway-provider-grid">
                {providerOptions.map((option) => (
                  <div key={option.value} className="gateway-provider-field">
                    <span className="gateway-provider-field-label" title={option.label}>
                      {option.label}
                    </span>
                    <Form.Item name={['providerDefaults', option.value]}>
                      <InputNumber aria-label={`${option.label} 默认并发`} precision={0} min={0} max={1024} style={{ width: '100%' }} placeholder="回落默认" />
                    </Form.Item>
                  </div>
                ))}
              </div>
            )}
          />
        </SettingSection>
      </Form>
      <ConcurrencyPreview providerOptions={providerOptions} config={globalConfig} />
    </div>
  );
}
