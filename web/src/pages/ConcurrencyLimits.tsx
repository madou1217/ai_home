import { useCallback, useEffect, useMemo, useState } from 'react';
import { Form, InputNumber, Segmented, Tooltip } from 'antd';
import { CloseCircleOutlined, ReloadOutlined } from '@ant-design/icons';
import HudSkeleton from '@/components/ui/HudSkeleton';
import ProviderIcon from '@/components/chat/ProviderIcon';
import type { GatewayConcurrencyConfig } from '@/types';
import { clientKeysAPI, configAPI } from '@/services/api';
import { readRouteSnapshot, writeRouteSnapshot } from '@/services/route-data-cache';
import { useDeviceOperationScope } from '@/hooks/use-device-operation-scope';
import { getProviderLabel, providerIds } from '@/providers/catalog';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import SettingSection from '@/components/ui/SettingSection';
import SettingStatusTag, { type SettingStatusState } from '@/components/ui/SettingStatusTag';
import SaveActionBar from '@/components/ui/SaveActionBar';
import ConcurrencyPreview from '@/features/settings/ConcurrencyPreview';
import '@/components/settings/gateway-settings.css';

type GlobalFormValues = GatewayConcurrencyConfig;
type InlineFeedback = { tone: 'success' | 'error'; text: string };
type ProviderFilter = 'all' | 'override';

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
  const initialCache = useMemo(
    () => readRouteSnapshot<GlobalFormValues>(target.scopeKey, 'concurrency-limits'),
    [target.scopeKey]
  );
  const [config, setConfig] = useState<GlobalFormValues | undefined>(initialCache);
  const [loading, setLoading] = useState(() => !initialCache);
  const [error, setError] = useState('');
  const load = useCallback(async () => {
    if (!isCurrent()) return;
    setLoading(true);
    setError('');
    try {
      const live = await clientKeysAPI.effectiveConcurrency({}, target);
      if (isCurrent()) {
        setConfig(live.config);
        writeRouteSnapshot(target.scopeKey, 'concurrency-limits', live.config);
      }
    } catch (err) {
      if (isCurrent()) setError(err instanceof Error ? err.message : '读取网关上限失败');
    } finally {
      if (isCurrent()) setLoading(false);
    }
  }, [isCurrent, target]);
  useEffect(() => { void load(); }, [load]);
  if (loading && !config) return <HudSkeleton variant="split" label="正在读取限流与并发配置" />;
  if (error || !config) return <InlineNote tone="error" action={<Button onClick={load}>重试</Button>}>{error || '未收到网关配置'}</InlineNote>;
  return <GatewayLimits initial={config} loading={loading} load={load} />;
}

function GatewayLimits({
  initial,
  loading,
  load,
}: {
  initial: GlobalFormValues;
  loading: boolean;
  load: () => Promise<void>;
}) {
  const { target, isCurrent } = useDeviceOperationScope();
  const [globalForm] = Form.useForm<GlobalFormValues>();
  const [globalConfig, setGlobalConfig] = useState(initial);
  const [savingGlobal, setSavingGlobal] = useState(false);
  const [globalFeedback, setGlobalFeedback] = useState<InlineFeedback | null>(null);
  const [providerFilter, setProviderFilter] = useState<ProviderFilter>('all');
  const watchedGlobal = Form.useWatch([], globalForm);
  const providerKeys = useMemo(
    () => [...new Set([...providerIds, ...Object.keys(initial.providerDefaults)])].sort(),
    [initial]
  );
  const providerOptions = useMemo(
    () => providerKeys.map((value) => ({ value, label: getProviderLabel(value), fullLabel: `${getProviderLabel(value)} (${value})` })),
    [providerKeys]
  );
  const applyConfig = (saved: GlobalFormValues) => {
    setGlobalConfig(saved);
    globalForm.setFieldsValue({
      ...saved,
      providerDefaults: Object.fromEntries(providerKeys.map((id) => [id, saved.providerDefaults[id]])),
    });
  };
  const normalizedDraft = normalizeGlobalConfig(watchedGlobal ?? initial, providerKeys);
  const normalizedPersistedGlobal = normalizeGlobalConfig(globalConfig, providerKeys);
  const globalDirty = !globalConfigsEqual(normalizedDraft, normalizedPersistedGlobal, providerKeys);
  const globalStatus: SettingStatusState = savingGlobal
    ? 'saving'
    : globalFeedback?.tone === 'error'
      ? 'error'
      : globalDirty
        ? 'dirty'
        : 'applied';

  const overrideCount = useMemo(
    () => providerKeys.filter((key) => Number(normalizedPersistedGlobal.providerDefaults?.[key] || 0) > 0).length,
    [normalizedPersistedGlobal.providerDefaults, providerKeys]
  );
  const draftOverrideCount = useMemo(
    () => providerKeys.filter((key) => Number(normalizedDraft.providerDefaults?.[key] || 0) > 0).length,
    [normalizedDraft.providerDefaults, providerKeys]
  );
  const visibleProviders = useMemo(
    () => (providerFilter === 'override'
      ? providerOptions.filter((option) => Number(normalizedDraft.providerDefaults?.[option.value] || 0) > 0)
      : providerOptions),
    [normalizedDraft.providerDefaults, providerFilter, providerOptions]
  );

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
        || Object.keys(current.config.providerDefaults).some((key) => !providerKeys.includes(key))) {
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
    <div className="settings-form gateway-settings-stack aih-refresh-surface" data-refreshing={loading && !savingGlobal ? 'true' : undefined}>
      {/* 顶部 HUD 遥测总览条 */}
      <div className="gateway-kpi-rail hud-panel hud-panel--sm" aria-label="当前并发策略概览">
        <div className="gateway-kpi-cell">
          <span className="gateway-kpi-label">系统总并发</span>
          <strong className="gateway-kpi-value">{normalizedPersistedGlobal.systemMax || '不限'}</strong>
          <span className="gateway-kpi-sub">全局在途请求上限</span>
        </div>
        <div className="gateway-kpi-cell">
          <span className="gateway-kpi-label">排队与等待</span>
          <strong className="gateway-kpi-value">
            {normalizedPersistedGlobal.queueLimit}
            <span className="gateway-kpi-unit"> / {Math.round(normalizedPersistedGlobal.queueWaitTimeoutMs / 1000)}s</span>
          </strong>
          <span className="gateway-kpi-sub">Retry-After {normalizedPersistedGlobal.retryAfterSeconds}s</span>
        </div>
        <div className="gateway-kpi-cell">
          <span className="gateway-kpi-label">账号默认并发</span>
          <strong className="gateway-kpi-value">{normalizedPersistedGlobal.accountDefault || '不限'}</strong>
          <span className="gateway-kpi-sub">未覆盖时兜底值</span>
        </div>
        <div className="gateway-kpi-cell gateway-kpi-cell--accent">
          <span className="gateway-kpi-label">供应商覆盖</span>
          <strong className="gateway-kpi-value">
            {overrideCount}
            <span className="gateway-kpi-unit"> / {providerOptions.length}</span>
          </strong>
          <span className="gateway-kpi-sub">其余继承账号默认</span>
        </div>
      </div>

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
          description="调整整个网关与各供应商的默认上限；单个账号/模型限制请在「账号 → 运行设置」中维护。"
          status={<SettingStatusTag status={globalStatus} compact />}
          extra={(
            <Button icon={<ReloadOutlined />} loading={loading} disabled={savingGlobal || globalDirty} onClick={() => void load()}>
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
          {/* 核心上限 2 列 */}
          <div className="gateway-core-grid">
            <div className="gateway-limit-card">
              <div className="gateway-limit-card-head">
                <strong>系统最大并发</strong>
                <span className="gateway-limit-persisted">已应用：{normalizedPersistedGlobal.systemMax || '不限'}</span>
              </div>
              <p className="gateway-limit-desc">整个网关同时在途请求上限，填 0 表示不限制。</p>
              <Form.Item name="systemMax" rules={[{ required: true, message: '请填写系统上限' }]}>
                <InputNumber precision={0} min={0} max={10000} style={{ width: '100%' }} addonAfter="req" />
              </Form.Item>
            </div>

            <div className="gateway-limit-card">
              <div className="gateway-limit-card-head">
                <strong>账号默认并发</strong>
                <span className="gateway-limit-persisted">已应用：{normalizedPersistedGlobal.accountDefault || '不限'}</span>
              </div>
              <p className="gateway-limit-desc">未设置供应商或账号覆盖时的单账号兜底并发上限。</p>
              <Form.Item name="accountDefault" rules={[{ required: true, message: '请填写账号默认并发' }]}>
                <InputNumber precision={0} min={0} max={1024} style={{ width: '100%' }} addonAfter="req" />
              </Form.Item>
            </div>
          </div>

          {/* 排队参数 3 列 */}
          <div className="gateway-queue-grid">
            <div className="gateway-limit-card">
              <div className="gateway-limit-card-head">
                <strong>队列长度</strong>
                <span className="gateway-limit-persisted">当前 {normalizedPersistedGlobal.queueLimit}</span>
              </div>
              <p className="gateway-limit-desc">并发满载时最多允许排队的等待请求数。</p>
              <Form.Item name="queueLimit" rules={[{ required: true, message: '请填写队列长度' }]}>
                <InputNumber precision={0} min={1} max={100000} style={{ width: '100%' }} addonAfter="条" />
              </Form.Item>
            </div>

            <div className="gateway-limit-card">
              <div className="gateway-limit-card-head">
                <strong>排队等待</strong>
                <span className="gateway-limit-persisted">当前 {normalizedPersistedGlobal.queueWaitTimeoutMs}ms</span>
              </div>
              <p className="gateway-limit-desc">单个请求在队列内允许等待的最长时间。</p>
              <Form.Item name="queueWaitTimeoutMs" rules={[{ required: true, message: '请填写等待时长' }]}>
                <InputNumber precision={0} min={1} max={600000} style={{ width: '100%' }} addonAfter="ms" />
              </Form.Item>
            </div>

            <div className="gateway-limit-card">
              <div className="gateway-limit-card-head">
                <strong>Retry-After</strong>
                <span className="gateway-limit-persisted">当前 {normalizedPersistedGlobal.retryAfterSeconds}s</span>
              </div>
              <p className="gateway-limit-desc">返回 429 响应时向客户端建议的重试间隔。</p>
              <Form.Item name="retryAfterSeconds" rules={[{ required: true, message: '请填写重试时长' }]}>
                <InputNumber precision={0} min={1} max={3600} style={{ width: '100%' }} addonAfter="s" />
              </Form.Item>
            </div>
          </div>

          {/* Provider 专属默认并发 */}
          <div className="gateway-provider-section">
            <div className="gateway-provider-section-head">
              <div>
                <strong className="gateway-provider-section-title">Provider 默认并发</strong>
                <span className="gateway-provider-section-desc">留空或填 0 表示继承「账号默认并发」</span>
              </div>
              <Segmented
                size="small"
                value={providerFilter}
                onChange={(val) => setProviderFilter(val as ProviderFilter)}
                options={[
                  { label: `全部 ${providerOptions.length}`, value: 'all' },
                  { label: `已覆盖 ${draftOverrideCount}`, value: 'override' },
                ]}
              />
            </div>

            {visibleProviders.length === 0 ? (
              <div className="gateway-provider-empty">当前没有单独覆盖的供应商，全部继承账号默认并发。</div>
            ) : (
              <div className="gateway-provider-grid">
                {visibleProviders.map((option) => {
                  const val = Number(normalizedDraft.providerDefaults?.[option.value] || 0);
                  const isOverride = val > 0;
                  return (
                    <div
                      key={option.value}
                      className={`gateway-provider-field ${isOverride ? 'gateway-provider-field--override' : ''}`}
                    >
                      <div className="gateway-provider-field-head">
                        <span className="gateway-provider-field-identity" title={option.fullLabel}>
                          <ProviderIcon provider={option.value} size={15} />
                          <span className="gateway-provider-field-label">{option.label}</span>
                        </span>
                        <span className="gateway-provider-field-meta">
                          {isOverride ? (
                            <>
                              <span className="gateway-override-chip">覆盖</span>
                              <Tooltip title="清除覆盖，恢复继承默认">
                                <button
                                  type="button"
                                  className="gateway-clear-override-btn"
                                  aria-label={`清除 ${option.label} 覆盖`}
                                  onClick={() => {
                                    globalForm.setFieldValue(['providerDefaults', option.value], undefined);
                                    if (globalFeedback) setGlobalFeedback(null);
                                  }}
                                >
                                  <CloseCircleOutlined />
                                </button>
                              </Tooltip>
                            </>
                          ) : (
                            <span className="gateway-provider-field-id">{option.value}</span>
                          )}
                        </span>
                      </div>
                      <Form.Item name={['providerDefaults', option.value]}>
                        <InputNumber
                          aria-label={`${option.fullLabel} 默认并发`}
                          precision={0}
                          min={0}
                          max={1024}
                          style={{ width: '100%' }}
                          placeholder="继承默认"
                        />
                      </Form.Item>
                    </div>
                  );
                })}
              </div>
            )}
          </div>
        </SettingSection>
      </Form>
      <ConcurrencyPreview
        providerOptions={providerOptions.map((item) => ({ value: item.value, label: item.fullLabel }))}
        config={globalConfig}
      />
    </div>
  );
}
