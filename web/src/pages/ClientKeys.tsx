import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { Form, Input, InputNumber, Modal, Select, Space, Switch, Table, Tag, Tooltip, message } from 'antd';
import type { DefaultOptionType } from 'antd/es/select';
import type { ColumnsType } from 'antd/es/table';
import { CopyOutlined, DeleteOutlined, EditOutlined, PlusOutlined, ReloadOutlined, SyncOutlined } from '@ant-design/icons';
import type { ClientKeyRow } from '@/types';
import { clientKeysAPI } from '@/services/api';
import { confirmAction } from '@/utils/confirm-action';
import { useActiveDeviceScope, useDeviceOperationScope } from '@/hooks/use-device-operation-scope';
import { writeClipboardText } from '@/utils/clipboard';
import Button from '@/components/ui/AppButton';
import SettingSection, { SettingRow } from '@/components/ui/SettingSection';
import SettingStatusTag, { type SettingStatusState } from '@/components/ui/SettingStatusTag';
import SaveActionBar from '@/components/ui/SaveActionBar';
import {
  EMPTY_CLIENT_KEY_FORM,
  ORPHAN_MODEL_GROUP_KEY,
  buildAccountPoolSelectOptions,
  buildAllowedModelGroups,
  buildClientKeyLimitsPayload,
  clientKeyFormsEqual,
  extractApiErrorMessage,
  formatCompactLimitText,
  formatLimitText,
  formatPersistedModelPool,
  formatPersistedProviderPool,
  getClientKeyModelLabel,
  normalizeClientKeyForm,
  normalizeStringList,
  readClientKeyFormValues,
  summarizeModelPool,
  summarizeProviderPool,
  type AllowedModelGroup,
  type ClientKeyFormValues,
  type PoolCellSummary
} from '@/features/client-keys/client-key-presentation';
import { useClientKeyModelCatalog } from '@/features/client-keys/use-client-key-catalog';
import '@/components/settings/gateway-settings.css';
import './ClientKeys.css';

type InlineFeedback = {
  tone: 'success' | 'error';
  text: string;
};

const NAME_RULES = [
  { required: true, message: '请输入名称' },
  {
    validator: (_: unknown, value: unknown) => {
      const trimmed = String(value || '').trim();
      if (!trimmed) return Promise.reject(new Error('名称不能为空白字符'));
      if (trimmed.length > 80) return Promise.reject(new Error('名称最多 80 个字符'));
      return Promise.resolve();
    }
  }
];

function renderPoolTooltip(summary: PoolCellSummary) {
  return (
    <div className="client-keys-tooltip-list">
      <div className="client-keys-tooltip-title">{summary.tooltipTitle}</div>
      {summary.tooltipItems.map((item, index) => (
        <div key={`${item}-${index}`} className="client-keys-tooltip-item">
          {item}
        </div>
      ))}
    </div>
  );
}

function renderPoolCell(summary: PoolCellSummary, mono = false) {
  return (
    <Tooltip title={renderPoolTooltip(summary)}>
      <div className="client-keys-pool-cell">
        {summary.restricted ? (
          <>
            <Tag
              bordered={false}
              className={`client-keys-pool-tag${mono ? ' client-keys-pool-tag--mono' : ''}`}
            >
              {summary.primaryLabel}
            </Tag>
            {summary.overflowCount > 0 ? (
              <span className="client-keys-pool-count">+{summary.overflowCount}</span>
            ) : null}
          </>
        ) : (
          <span className="client-keys-pool-unrestricted">{summary.primaryLabel}</span>
        )}
      </div>
    </Tooltip>
  );
}

function renderModelOptionGroups(
  groups: readonly AllowedModelGroup[],
  modelLabels: Record<string, Record<string, string>>
) {
  return groups.map((group) => (
    <Select.OptGroup key={group.provider} label={group.label}>
      {group.models.map((model) => {
        const displayLabel = group.provider === ORPHAN_MODEL_GROUP_KEY
          ? ''
          : getClientKeyModelLabel(modelLabels, group.provider, model);
        const searchTitle = displayLabel && displayLabel !== model
          ? `${model} — ${displayLabel} (${group.label})`
          : `${model} (${group.label})`;
        return (
          <Select.Option
            key={`${group.provider}:${model}`}
            value={model}
            label={model}
            title={searchTitle}
          >
            <div className="client-keys-model-option">
              <span className="client-keys-model-option-id">{model}</span>
              {displayLabel && displayLabel !== model ? (
                <span className="client-keys-model-option-label">— {displayLabel}</span>
              ) : null}
            </div>
          </Select.Option>
        );
      })}
    </Select.OptGroup>
  ));
}

function filterProviderOption(input: string, option?: DefaultOptionType) {
  const needle = input.trim().toLowerCase();
  if (!needle) return true;
  const label = typeof option?.label === 'string' ? option.label.toLowerCase() : '';
  const value = String(option?.value || '').toLowerCase();
  return label.includes(needle) || value.includes(needle);
}

function formatCompactMetric(value: number): string {
  const num = Number.isFinite(value) ? value : 0;
  if (num >= 1_000_000_000) return `${(num / 1_000_000_000).toFixed(2)}B`;
  if (num >= 1_000_000) return `${(num / 1_000_000).toFixed(2)}M`;
  if (num >= 10_000) return `${(num / 1_000).toFixed(1)}K`;
  return Math.round(num).toLocaleString('zh-CN');
}

function filterModelOption(input: string, option?: DefaultOptionType) {
  const needle = input.trim().toLowerCase();
  if (!needle) return true;
  const title = typeof option?.title === 'string' ? option.title.toLowerCase() : '';
  const value = String(option?.value || '').toLowerCase();
  return title.includes(needle) || value.includes(needle);
}

/**
 * 客户端 API Key 管理。
 *
 * - 总 key（master）由 server 配置提供，这里只展示与统计；
 * - 托管 Key 可创建/编辑（名称、供应商池、模型池与四项数值限额）/停用/轮换/删除，支持显式复制已保存的密钥。
 */
const ClientKeysPanel: React.FC = () => {
  const { isCurrent, confirm } = useDeviceOperationScope();
  const targetCurrent = useCallback(() => {
    if (isCurrent()) return true;
    message.error('Server 已切换，请重新打开客户端密钥管理。');
    return false;
  }, [isCurrent]);

  const [rows, setRows] = useState<ClientKeyRow[]>([]);
  const [loading, setLoading] = useState(true);
  const [panelFeedback, setPanelFeedback] = useState<InlineFeedback | null>(null);
  const [togglingKeyId, setTogglingKeyId] = useState('');

  const [createOpen, setCreateOpen] = useState(false);
  const [creating, setCreating] = useState(false);
  const [createFeedback, setCreateFeedback] = useState<InlineFeedback | null>(null);
  const [secret, setSecret] = useState('');
  const [secretTitle, setSecretTitle] = useState('');
  const [secretCopied, setSecretCopied] = useState(false);

  const [editingKey, setEditingKey] = useState<ClientKeyRow | null>(null);
  const [savingEdit, setSavingEdit] = useState(false);
  const [editFeedback, setEditFeedback] = useState<InlineFeedback | null>(null);

  const [createForm] = Form.useForm<ClientKeyFormValues>();
  const [editForm] = Form.useForm<ClientKeyFormValues>();

  const {
    modelsByProvider,
    providersWithAccounts,
    modelLabels,
    modelsLoading,
    modelsLoaded,
    modelsError,
    refreshModels
  } = useClientKeyModelCatalog();

  const watchedCreateName = Form.useWatch('name', createForm);
  const watchedCreateProviders = Form.useWatch('allowedProviders', createForm);
  const watchedCreateModels = Form.useWatch('allowedModels', createForm);

  const watchedEdit = Form.useWatch([], editForm) as Partial<ClientKeyFormValues> | undefined;

  const load = useCallback(async (quiet = true) => {
    if (!isCurrent()) return;
    setLoading(true);
    try {
      setRows(await clientKeysAPI.list());
      if (!quiet) {
        setPanelFeedback({ tone: 'success', text: '已同步最新 API Key 列表' });
      }
    } catch (error: unknown) {
      setPanelFeedback({
        tone: 'error',
        text: extractApiErrorMessage(error, '读取 API Key 列表失败')
      });
    } finally {
      setLoading(false);
    }
  }, [isCurrent]);

  useEffect(() => {
    void load(true);
  }, [load]);

  const managed = useMemo(() => rows.filter((row) => !row.master), [rows]);

  const createProviders = useMemo(
    () => normalizeStringList(watchedCreateProviders, 'provider'),
    [watchedCreateProviders]
  );
  const createModels = useMemo(
    () => normalizeStringList(watchedCreateModels, 'alpha'),
    [watchedCreateModels]
  );

  const persistedEdit = useMemo(() => readClientKeyFormValues(editingKey), [editingKey]);
  const draftEdit = useMemo(
    () => normalizeClientKeyForm(watchedEdit ?? persistedEdit),
    [persistedEdit, watchedEdit]
  );

  useEffect(() => {
    if (!editingKey) return;
    editForm.setFieldsValue(persistedEdit);
  }, [editingKey, editForm, persistedEdit]);

  const editDirty = Boolean(editingKey) && !clientKeyFormsEqual(draftEdit, persistedEdit);
  const editNameValid = Boolean(draftEdit.name);
  const createDirty = Boolean(String(watchedCreateName || '').trim());

  const createProviderOptions = useMemo(
    () => buildAccountPoolSelectOptions(createProviders, providersWithAccounts),
    [createProviders, providersWithAccounts]
  );
  const editProviderOptions = useMemo(
    () => buildAccountPoolSelectOptions(persistedEdit.allowedProviders, providersWithAccounts),
    [persistedEdit.allowedProviders, providersWithAccounts]
  );

  const createModelGroups = useMemo(
    () => buildAllowedModelGroups(modelsByProvider, createProviders, createModels, modelsLoaded),
    [createModels, createProviders, modelsByProvider, modelsLoaded]
  );
  const editModelGroups = useMemo(
    () => buildAllowedModelGroups(
      modelsByProvider,
      draftEdit.allowedProviders,
      draftEdit.allowedModels,
      modelsLoaded
    ),
    [draftEdit.allowedModels, draftEdit.allowedProviders, modelsByProvider, modelsLoaded]
  );

  const panelStatus: { status: SettingStatusState; label: string } = loading
    ? { status: 'saving', label: '同步中' }
    : panelFeedback?.tone === 'error'
      ? { status: 'error', label: '操作失败' }
      : { status: 'applied', label: `已生效 · ${managed.length} 个托管 Key` };

  const openCreateModal = () => {
    createForm.resetFields();
    createForm.setFieldsValue({
      ...EMPTY_CLIENT_KEY_FORM,
      allowedProviders: [],
      allowedModels: []
    });
    setCreateFeedback(null);
    setCreateOpen(true);
    if (!modelsLoaded && !modelsLoading) {
      void refreshModels();
    }
  };

  const create = async () => {
    let rawValues: ClientKeyFormValues;
    try {
      rawValues = await createForm.validateFields();
    } catch {
      return;
    }
    const finalValues = normalizeClientKeyForm(rawValues);

    if (!targetCurrent()) return;
    setCreating(true);
    setCreateFeedback(null);
    try {
      const result = await clientKeysAPI.create({
        name: finalValues.name,
        limits: buildClientKeyLimitsPayload(finalValues)
      });
      setCreateOpen(false);
      createForm.resetFields();
      setSecretTitle(`已创建 ${result.key.name}`);
      setSecretCopied(false);
      setSecret(result.secret);
      setPanelFeedback({ tone: 'success', text: `已创建 ${result.key.name} 并立即生效` });
      await load(true);
    } catch (error: unknown) {
      setCreateFeedback({
        tone: 'error',
        text: extractApiErrorMessage(error, '创建失败')
      });
    } finally {
      setCreating(false);
    }
  };

  const toggle = useCallback(async (row: ClientKeyRow, enabled: boolean) => {
    if (!targetCurrent()) return;
    setTogglingKeyId(row.id);
    setPanelFeedback(null);
    try {
      await clientKeysAPI.update(row.id, { enabled });
      setPanelFeedback({
        tone: 'success',
        text: `${row.name} 已${enabled ? '启用' : '停用'}并立即生效`
      });
      await load(true);
    } catch (error: unknown) {
      setPanelFeedback({
        tone: 'error',
        text: extractApiErrorMessage(error, `更新 ${row.name} 状态失败`)
      });
    } finally {
      setTogglingKeyId('');
    }
  }, [load, targetCurrent]);

  const openEditModal = useCallback((row: ClientKeyRow) => {
    setEditingKey(row);
    setEditFeedback(null);
    editForm.setFieldsValue(readClientKeyFormValues(row));
    if (!modelsLoaded && !modelsLoading) {
      void refreshModels();
    }
  }, [editForm, modelsLoaded, modelsLoading, refreshModels]);

  const saveEdit = async () => {
    if (!editingKey || !editDirty) return;
    let rawValues: ClientKeyFormValues;
    try {
      rawValues = await editForm.validateFields();
    } catch {
      return;
    }
    const finalValues = normalizeClientKeyForm(rawValues);
    // PATCH replaces the complete limits object. Never send it for a rename:
    // the catalog is a picker, not an authoritative list of grants.
    const limitsChanged = !clientKeyFormsEqual({ ...finalValues, name: persistedEdit.name }, persistedEdit);
    const cleared = [
      persistedEdit.allowedModels.length && !finalValues.allowedModels.length ? '模型' : '',
      persistedEdit.allowedProviders.length && !finalValues.allowedProviders.length ? '供应商' : ''
    ].filter(Boolean);
    if (cleared.length && !await confirmAction({
      title: `解除${cleared.join('和')}限制？`,
      content: '清空白名单表示不限，客户端会获得相应的访问权限。其他限制保持按表单设置。',
      okText: '确认解除限制', danger: true
    })) return;
    if (!targetCurrent()) return;

    setSavingEdit(true);
    setEditFeedback(null);
    try {
      const updated = await clientKeysAPI.update(editingKey.id, {
        ...(finalValues.name !== persistedEdit.name ? { name: finalValues.name } : {}),
        ...(limitsChanged ? { limits: buildClientKeyLimitsPayload(finalValues) } : {})
      });
      const mergedRow = { ...editingKey, ...updated, limits: updated.limits };
      setEditingKey(mergedRow);
      editForm.setFieldsValue(readClientKeyFormValues(mergedRow));
      setEditFeedback({ tone: 'success', text: '配置已保存并立即生效' });
      setPanelFeedback({ tone: 'success', text: `已更新 ${mergedRow.name} 的配置并立即生效` });
      await load(true);
    } catch (error: unknown) {
      setEditFeedback({
        tone: 'error',
        text: extractApiErrorMessage(error, '保存失败')
      });
    } finally {
      setSavingEdit(false);
    }
  };

  const rotate = useCallback((row: ClientKeyRow) => {
    confirm({
      title: `轮换 ${row.name} 的密钥？`,
      content: '只更换密钥内容，Key ID、供应商池、模型池与限额保持不变；旧密钥立即失效，在途请求不受影响。',
      okText: '轮换',
      cancelText: '取消',
      onOk: async () => {
        if (!targetCurrent()) return;
        try {
          const next = await clientKeysAPI.rotate(row.id);
          setSecretTitle(`已轮换 ${row.name}`);
          setSecretCopied(false);
          setSecret(next);
          setPanelFeedback({ tone: 'success', text: `已轮换 ${row.name} 的密钥` });
          await load(true);
        } catch (error: unknown) {
          setPanelFeedback({
            tone: 'error',
            text: extractApiErrorMessage(error, '轮换失败')
          });
        }
      }
    });
  }, [confirm, load, targetCurrent]);

  const remove = useCallback((row: ClientKeyRow) => {
    confirm({
      title: `删除 ${row.name}？`,
      content: '删除后该 Key 立即失效并从列表移除，无法恢复；历史调用统计保留。只想暂时停用请用状态开关。',
      okText: '删除',
      okButtonProps: { danger: true },
      cancelText: '取消',
      onOk: async () => {
        if (!targetCurrent()) return;
        try {
          await clientKeysAPI.deleteKey(row.id);
          setPanelFeedback({ tone: 'success', text: `已删除 ${row.name}` });
          await load(true);
        } catch (error: unknown) {
          setPanelFeedback({
            tone: 'error',
            text: extractApiErrorMessage(error, '删除失败')
          });
        }
      }
    });
  }, [confirm, load, targetCurrent]);

  // 复制失败时保留弹窗，便于手动复制。
  const copySecret = async () => {
    if (!secret) return;
    try {
      await writeClipboardText(secret);
      setSecretCopied(true);
      message.success('密钥已复制');
    } catch {
      message.error('复制失败，请手动选中文本复制');
    }
  };

  const copyKeySecret = useCallback(async (row: ClientKeyRow) => {
    try {
      if (!targetCurrent()) return;
      const value = await clientKeysAPI.secret(row.id);
      if (!targetCurrent()) return;
      await writeClipboardText(value);
      message.success(`已复制 ${row.name} 的密钥`);
    } catch (error: unknown) {
      const detail = extractApiErrorMessage(error, '复制失败');
      message.error(
        detail.includes('secret_unavailable')
          ? '该 Key 创建于旧版本，明文无法取回；轮换后可复制新密钥'
          : '复制失败，请打开轮换弹窗手动复制'
      );
    }
  }, [targetCurrent]);

  const columns = useMemo<ColumnsType<ClientKeyRow>>(() => [
    {
      title: '名称',
      dataIndex: 'name',
      width: 184,
      ellipsis: { showTitle: false },
      render: (value: string, row: ClientKeyRow) => (
        <div className="client-keys-name-cell">
          <Tooltip title={value}>
            <span className="client-keys-name-text">{value}</span>
          </Tooltip>
          {row.master ? (
            <Tag bordered={false} className="client-keys-master-tag">
              总 key
            </Tag>
          ) : null}
        </div>
      )
    },
    {
      title: '状态',
      key: 'enabled',
      width: 102,
      render: (_: unknown, row: ClientKeyRow) =>
        row.master ? (
          <div className="client-keys-status-cell">
            <SettingStatusTag status="applied" label="总 key" compact live="off" />
          </div>
        ) : (
          <div className="client-keys-status-cell">
            <Switch
              size="small"
              loading={togglingKeyId === row.id}
              checked={row.enabled !== false}
              onChange={(next) => void toggle(row, next)}
            />
            <SettingStatusTag
              status={row.enabled === false ? 'unset' : 'applied'}
              label={row.enabled === false ? '停用' : '启用'}
              compact
              live="off"
            />
          </div>
        )
    },
    {
      title: '路由范围',
      key: 'scope',
      width: 112,
      ellipsis: { showTitle: false },
      render: (_: unknown, row: ClientKeyRow) => {
        const providerSummary = summarizeProviderPool(row.limits?.allowedProviders, row.master);
        const modelSummary = summarizeModelPool(row.limits?.allowedModels, modelLabels, row.master);
        return (
          <div className="client-keys-stack-cell">
            <div className="client-keys-scope-row">
              <span className="client-keys-scope-label">供应</span>
              {renderPoolCell(providerSummary, false)}
            </div>
            <div className="client-keys-scope-row">
              <span className="client-keys-scope-label">模型</span>
              {renderPoolCell(modelSummary, true)}
            </div>
          </div>
        );
      }
    },
    {
      title: '已生效限额',
      key: 'limits',
      ellipsis: { showTitle: false },
      render: (_: unknown, row: ClientKeyRow) => {
        const text = formatLimitText(row.limits);
        const compact = formatCompactLimitText(row.limits);
        return (
          <div className="client-keys-limit-cell">
            <Tooltip title={text}>
              <span className={`client-keys-limit-pill${compact.restricted ? ' client-keys-limit-pill--active' : ''}`}>
                {compact.text}
              </span>
            </Tooltip>
          </div>
        );
      }
    },
    {
      title: '实时 (1m)',
      key: 'live',
      width: 146,
      align: 'right',
      render: (_: unknown, row: ClientKeyRow) => {
        const inFlight = row.live?.inFlight ?? 0;
        const rpm = Math.round(row.live?.rpm1m || 0);
        const tpm = Math.round(row.live?.tpm1m || 0);
        return (
          <Tooltip title={`在途：${inFlight} · RPM (1m)：${rpm.toLocaleString('zh-CN')} · TPM (1m)：${tpm.toLocaleString('zh-CN')}`}>
            <div className="client-keys-stack-cell client-keys-stack-cell--right">
              <span className="client-keys-metric-primary">{inFlight} 在途</span>
              <span className="client-keys-metric-secondary">
                RPM {formatCompactMetric(rpm)} · TPM {formatCompactMetric(tpm)}
              </span>
            </div>
          </Tooltip>
        );
      }
    },
    {
      title: '24h 用量',
      key: 'usage',
      width: 184,
      align: 'right',
      render: (_: unknown, row: ClientKeyRow) => {
        const requests = row.totals?.requests ?? 0;
        const tokens = row.totals?.totalTokens ?? 0;
        const lastUsedText = row.lastUsedAtMs
          ? new Date(row.lastUsedAtMs).toLocaleString('zh-CN', {
            month: '2-digit',
            day: '2-digit',
            hour: '2-digit',
            minute: '2-digit'
          })
          : '尚未使用';
        return (
          <Tooltip title={`24h 请求：${requests.toLocaleString('zh-CN')} · Tokens：${tokens.toLocaleString('zh-CN')} · 最后使用：${lastUsedText}`}>
            <div className="client-keys-stack-cell client-keys-stack-cell--right">
              <span className="client-keys-metric-primary">
                {formatCompactMetric(requests)} 次 · {formatCompactMetric(tokens)} tok
              </span>
              <span className="client-keys-metric-secondary">{lastUsedText}</span>
            </div>
          </Tooltip>
        );
      }
    },
    {
      title: '操作',
      key: 'actions',
      width: 232,
      render: (_: unknown, row: ClientKeyRow) =>
        row.master ? null : (
          <div className="client-keys-actions">
            <Button size="small" icon={<EditOutlined />} onClick={() => openEditModal(row)}>
              编辑
            </Button>
            <Button size="small" icon={<SyncOutlined />} onClick={() => rotate(row)}>
              轮换
            </Button>
            <Button size="small" icon={<CopyOutlined />} onClick={() => void copyKeySecret(row)}>
              复制
            </Button>
            <Button size="small" danger icon={<DeleteOutlined />} onClick={() => remove(row)}>
              删除
            </Button>
          </div>
        )
    }
  ], [copyKeySecret, modelLabels, openEditModal, remove, rotate, toggle, togglingKeyId]);

  const tableScrollX = 1080;

  const editStatus: SettingStatusState = savingEdit
    ? 'saving'
    : editFeedback?.tone === 'error'
      ? 'error'
      : editDirty
        ? 'dirty'
        : 'applied';

  const getModelSelectPlaceholder = (
    selectedProviders: readonly string[],
    groups: readonly AllowedModelGroup[]
  ) => {
    if (modelsLoading && groups.length === 0) return '正在加载模型目录…';
    if (groups.length === 0) {
      return selectedProviders.length > 0
        ? '所选供应商池暂无可选模型（留空表示不限制模型）'
        : '暂无目录模型（留空表示不限制模型）';
    }
    return selectedProviders.length > 0
      ? '留空不限（仅限上方已选供应商池的模型）'
      : '留空不限（允许全部可用模型）';
  };

  return (
    <div className="client-keys-panel gateway-settings-stack">
      <SettingSection
        title="客户端 API Key"
        description="管理分发给客户端的独立密钥、供应商池/模型池白名单与限额；可单独停用或轮换，不影响服务主密钥。"
        status={<SettingStatusTag status={panelStatus.status} label={panelStatus.label} compact />}
        extra={(
          <Space size={8} wrap>
            <Button
              icon={<ReloadOutlined />}
              loading={loading || modelsLoading}
              onClick={() => {
                void load(false);
                void refreshModels();
              }}
            >
              刷新
            </Button>
            <Button type="primary" icon={<PlusOutlined />} onClick={openCreateModal}>
              新建 API Key
            </Button>
          </Space>
        )}
      >
        {panelFeedback ? (
          <div
            className={`gateway-inline-feedback gateway-inline-feedback--${panelFeedback.tone}`}
            role={panelFeedback.tone === 'error' ? 'alert' : 'status'}
            aria-live={panelFeedback.tone === 'error' ? 'assertive' : 'polite'}
          >
            <SettingStatusTag
              status={panelFeedback.tone === 'error' ? 'error' : 'applied'}
              label={panelFeedback.tone === 'error' ? '失败' : '已生效'}
              compact
              live="off"
            />
            <span>{panelFeedback.text}</span>
          </div>
        ) : null}

        <Table<ClientKeyRow>
          className="client-keys-table"
          size="small"
          tableLayout="fixed"
          rowKey="id"
          loading={loading}
          pagination={false}
          dataSource={rows}
          columns={columns}
          scroll={{ x: tableScrollX }}
        />

        {managed.length === 0 && !loading ? (
          <p className="gateway-empty-note">暂无托管 API Key；服务总 key 仍可直接鉴权。</p>
        ) : null}
      </SettingSection>

      <Modal
        open={createOpen}
        title="新建客户端 API Key"
        width={600}
        onCancel={() => setCreateOpen(false)}
        footer={null}
        destroyOnClose
      >
        <p className="gateway-modal-hint">
          供应商池与模型池留空表示不限；限额填 0 表示不限。创建后立即生效，请妥善保管密钥。
        </p>
        <Form
          form={createForm}
          layout="vertical"
          onValuesChange={() => {
            if (createFeedback) setCreateFeedback(null);
          }}
        >
          <Form.Item name="name" label="名称" rules={NAME_RULES}>
            <Input placeholder="例如：laptop / build-server" maxLength={80} />
          </Form.Item>

          <Form.Item
            name="allowedProviders"
            label={(
              <span className="client-keys-modal-label">
                <span>供应商池</span>
                <SettingStatusTag
                  status={createProviders.length > 0 ? 'applied' : 'unset'}
                  label={createProviders.length > 0 ? `已限定 ${createProviders.length} 个供应商池` : '不限 · 全部供应商池'}
                  compact
                  live="off"
                />
              </span>
            )}
            extra={(
              <div className="client-keys-field-extra">
                <span>留空表示不限制，可使用全部供应商池；切换只过滤候选项，不会移除已选模型。</span>
              </div>
            )}
          >
            <Select
              mode="multiple"
              allowClear
              showSearch
              maxTagCount="responsive"
              placeholder="留空不限（允许全部供应商池）"
              options={createProviderOptions}
              filterOption={filterProviderOption}
            />
          </Form.Item>

          <Form.Item
            name="allowedModels"
            label={(
              <span className="client-keys-modal-label">
                <span>模型池</span>
                <SettingStatusTag
                  status={createModels.length > 0 ? 'applied' : 'unset'}
                  label={
                    createModels.length > 0
                      ? `已限定 ${createModels.length} 个模型`
                      : createProviders.length > 0
                        ? '不限 · 池内全部模型'
                        : '不限 · 全部模型'
                  }
                  compact
                  live="off"
                />
              </span>
            )}
            extra={(
              <div>
                <div className="client-keys-field-extra">
                  <span>
                    {createProviders.length > 0
                      ? '留空表示不限制模型（仅受上方所选供应商池约束）。'
                      : '留空表示不限制，可请求网关全部可用模型。'}
                  </span>
                  <Button
                    type="text"
                    size="small"
                    icon={<ReloadOutlined />}
                    loading={modelsLoading}
                    onClick={() => void refreshModels()}
                  >
                    刷新目录
                  </Button>
                </div>
                {modelsError ? (
                  <div className="client-keys-catalog-error" role="alert">
                    模型目录加载失败：{modelsError}
                  </div>
                ) : null}
              </div>
            )}
          >
            <Select
              mode="multiple"
              allowClear
              showSearch
              loading={modelsLoading}
              maxTagCount="responsive"
              optionLabelProp="label"
              filterOption={filterModelOption}
              placeholder={getModelSelectPlaceholder(createProviders, createModelGroups)}
            >
              {renderModelOptionGroups(createModelGroups, modelLabels)}
            </Select>
          </Form.Item>

          <div className="client-keys-limit-grid">
            <Form.Item name="maxConcurrency" label="最大并发" initialValue={0}>
              <InputNumber min={0} max={64} style={{ width: '100%' }} />
            </Form.Item>
            <Form.Item name="rpmLimit" label="RPM 上限" initialValue={0}>
              <InputNumber min={0} style={{ width: '100%' }} />
            </Form.Item>
            <Form.Item name="tpmLimit" label="TPM 上限" initialValue={0}>
              <InputNumber min={0} style={{ width: '100%' }} />
            </Form.Item>
            <Form.Item name="dailyTokenLimit" label="每日 Tokens 上限" initialValue={0}>
              <InputNumber min={0} style={{ width: '100%' }} />
            </Form.Item>
          </div>
        </Form>

        <div className="gateway-modal-footer">
          <SaveActionBar
            dirty={createDirty}
            saving={creating}
            status={creating ? 'saving' : createFeedback?.tone === 'error' ? 'error' : createDirty ? 'dirty' : 'unset'}
            statusLabel={createDirty ? '待创建' : '待填写名称'}
            saveLabel="创建 Key"
            cleanSaveLabel="请填写名称"
            effectSummary="创建后立即生效并展示一次性密钥"
            feedback={createFeedback?.text}
            feedbackTone={createFeedback?.tone ?? 'muted'}
            onSave={() => void create()}
            extraActions={(
              <Button disabled={creating} onClick={() => setCreateOpen(false)}>
                取消
              </Button>
            )}
          />
        </div>
      </Modal>

      <Modal
        className="client-keys-edit-modal"
        open={Boolean(editingKey)}
        title={editingKey ? `编辑 API Key · ${editingKey.name}` : '编辑 API Key'}
        width={640}
        onCancel={() => setEditingKey(null)}
        footer={null}
        destroyOnClose
      >
        <p className="gateway-modal-hint">
          供应商池与模型池留空表示不限；数值限额填 0 表示不限。保存后立即作用于鉴权与路由，无需重启。
        </p>
        <Form
          form={editForm}
          layout="vertical"
          onValuesChange={() => {
            if (editFeedback) setEditFeedback(null);
          }}
        >
          <SettingRow
            title="名称"
            description="用于识别该客户端密钥（最多 80 个字符）。"
            persistedValue={`已应用：${persistedEdit.name}`}
            layout="stacked"
            control={(
              <Form.Item name="name" rules={NAME_RULES}>
                <Input placeholder="例如：laptop / build-server" maxLength={80} />
              </Form.Item>
            )}
          />

          <SettingRow
            title="供应商池"
            description="留空表示不限制，可使用全部供应商池；切换只过滤候选项，不会移除已选模型。"
            persistedValue={`已应用：${formatPersistedProviderPool(persistedEdit.allowedProviders)}`}
            status={(
              <SettingStatusTag
                status={draftEdit.allowedProviders.length > 0 ? 'applied' : 'unset'}
                label={
                  draftEdit.allowedProviders.length > 0
                    ? `已限定 ${draftEdit.allowedProviders.length} 个供应商池`
                    : '不限 · 全部供应商池'
                }
                compact
                live="off"
              />
            )}
            layout="stacked"
            control={(
              <Form.Item name="allowedProviders">
                <Select
                  mode="multiple"
                  allowClear
                  showSearch
                  maxTagCount="responsive"
                  placeholder="留空不限（允许全部供应商池）"
                  options={editProviderOptions}
                  filterOption={filterProviderOption}
                />
              </Form.Item>
            )}
          />

          <SettingRow
            title="模型池"
            description={
              draftEdit.allowedProviders.length > 0
                ? '留空表示不限制模型（仅受上方所选供应商池约束）。'
                : '留空表示不限制，可请求网关全部可用模型。'
            }
            persistedValue={`已应用：${formatPersistedModelPool(persistedEdit.allowedModels)}`}
            status={(
              <SettingStatusTag
                status={draftEdit.allowedModels.length > 0 ? 'applied' : 'unset'}
                label={
                  draftEdit.allowedModels.length > 0
                    ? `已限定 ${draftEdit.allowedModels.length} 个模型`
                    : draftEdit.allowedProviders.length > 0
                      ? '不限 · 池内全部模型'
                      : '不限 · 全部模型'
                }
                compact
                live="off"
              />
            )}
            layout="stacked"
            control={(
              <div>
                <Form.Item name="allowedModels">
                  <Select
                    mode="multiple"
                    allowClear
                    showSearch
                    loading={modelsLoading}
                    maxTagCount="responsive"
                    optionLabelProp="label"
                    filterOption={filterModelOption}
                    placeholder={getModelSelectPlaceholder(draftEdit.allowedProviders, editModelGroups)}
                  >
                    {renderModelOptionGroups(editModelGroups, modelLabels)}
                  </Select>
                </Form.Item>
                <div className="client-keys-field-extra">
                  <span role="status">{editModelGroups.some(group => group.provider === ORPHAN_MODEL_GROUP_KEY)
                    ? '部分已选模型不在当前目录，仍保留原授权，请核实后手动调整。'
                    : '按供应商分组展示当前网关模型目录。'}</span>
                  <Button
                    type="text"
                    size="small"
                    icon={<ReloadOutlined />}
                    loading={modelsLoading}
                    onClick={() => void refreshModels()}
                  >
                    刷新目录
                  </Button>
                </div>
                {modelsError ? (
                  <div className="client-keys-catalog-error" role="alert">
                    模型目录加载失败：{modelsError}
                  </div>
                ) : null}
              </div>
            )}
          />

          <SettingRow
            title="最大并发"
            description="0 表示不限。"
            persistedValue={`已应用：${persistedEdit.maxConcurrency || '不限'}`}
            control={(
              <Form.Item name="maxConcurrency" initialValue={0}>
                <InputNumber min={0} max={64} style={{ width: 160 }} />
              </Form.Item>
            )}
          />
          <SettingRow
            title="RPM 上限"
            description="每分钟请求数限制，0 表示不限。"
            persistedValue={`已应用：${persistedEdit.rpmLimit || '不限'}`}
            control={(
              <Form.Item name="rpmLimit" initialValue={0}>
                <InputNumber min={0} style={{ width: 160 }} />
              </Form.Item>
            )}
          />
          <SettingRow
            title="TPM 上限"
            description="每分钟 Tokens 限制，0 表示不限。"
            persistedValue={`已应用：${persistedEdit.tpmLimit || '不限'}`}
            control={(
              <Form.Item name="tpmLimit" initialValue={0}>
                <InputNumber min={0} style={{ width: 160 }} />
              </Form.Item>
            )}
          />
          <SettingRow
            title="每日 Tokens 上限"
            description="自然日累计 Tokens 限制，0 表示不限。"
            persistedValue={`已应用：${persistedEdit.dailyTokenLimit || '不限'}`}
            control={(
              <Form.Item name="dailyTokenLimit" initialValue={0}>
                <InputNumber min={0} style={{ width: 160 }} />
              </Form.Item>
            )}
          />
        </Form>

        <div className="gateway-modal-footer">
          <SaveActionBar
            dirty={editDirty}
            saving={savingEdit}
            disabled={!editNameValid}
            status={editStatus}
            saveLabel={editNameValid ? '保存更改' : '请填写名称'}
            cleanSaveLabel="已应用"
            effectSummary="保存后立即生效，无需重启"
            feedback={editFeedback?.text}
            feedbackTone={editFeedback?.tone ?? 'muted'}
            onSave={() => void saveEdit()}
            onReset={() => {
              editForm.setFieldsValue(persistedEdit);
              setEditFeedback(null);
            }}
            extraActions={(
              <Button disabled={savingEdit} onClick={() => setEditingKey(null)}>
                关闭
              </Button>
            )}
          />
        </div>
      </Modal>

      <Modal
        open={Boolean(secret)}
        title={secretTitle || '一次性密钥'}
        onCancel={() => {
          setSecret('');
          setSecretCopied(false);
        }}
        footer={(
          <Space>
            <Button
              onClick={() => {
                setSecret('');
                setSecretCopied(false);
              }}
            >
              关闭
            </Button>
            <Button type="primary" icon={<CopyOutlined />} onClick={() => void copySecret()}>
              {secretCopied ? '再次复制' : '复制密钥'}
            </Button>
          </Space>
        )}
        destroyOnClose
      >
        <p className="gateway-modal-hint">
          此密钥只显示一次，关闭后无法再次查看，请先复制并妥善保存；复制不会关闭弹窗。
        </p>
        <Input.TextArea
          className="gateway-secret-textarea"
          value={secret}
          readOnly
          autoSize={{ minRows: 2, maxRows: 4 }}
          onFocus={(event) => event.currentTarget.select()}
          onClick={(event) => event.currentTarget.select()}
        />
      </Modal>
    </div>
  );
};

export default function ScopedClientKeys() {
  const scope = useActiveDeviceScope();
  return <ClientKeysPanel key={scope} />;
}
