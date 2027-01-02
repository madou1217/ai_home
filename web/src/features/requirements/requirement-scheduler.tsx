import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { ExclamationCircleOutlined, RobotOutlined, SettingOutlined, ThunderboltOutlined } from '@ant-design/icons';
import { Form, Input, InputNumber, Modal, Segmented, Select, Space, Switch, Tag, message } from 'antd';
import Button from '@/components/ui/AppButton';
import { accountsAPI, modelsAPI } from '@/services/api';
import { useDeviceOperationScope } from '@/hooks/use-device-operation-scope';
import type { WebUiTransportTarget } from '@/services/webui-auth-transport';
import { chatRuntimeProviders } from '@/features/chat-runtime/runtime-provider-registry';
import { buildEmbeddedEffortMap, cloneProfile, validateProfileClient } from '@/features/toolkit/codex-agents/codex-agents-utils';
import type { CodexAgentsGlobalResponse } from '@/types';
import {
  requirementsAPI,
  type RequirementSchedulerOrchestration as SchedulerOrchestrationConfig,
  type RequirementSchedulerSettings,
  type RequirementSnapshot,
  type ServerProfileView
} from './requirements-api';
import RequirementSchedulerOrchestration, { buildOrchestrationFromGlobal } from './requirement-scheduler-orchestration';
import styles from './requirements.module.css';

function effortFromModel(model: string): string {
  const match = /-(low|medium|high|xhigh)$/.exec(String(model || '').toLowerCase());
  return match ? match[1] : '';
}

interface Props {
  snapshot: RequirementSnapshot | null;
  device: WebUiTransportTarget;
  live: boolean;
  onChange: () => Promise<void>;
}

export default function RequirementScheduler({ snapshot, device, live, onChange }: Props) {
  const { isCurrent } = useDeviceOperationScope(device);
  const scheduler = snapshot?.scheduler;
  const [draft, setDraft] = useState<RequirementSchedulerSettings | null>(null);
  const [busy, setBusy] = useState(false);
  const writing = useRef(false);
  const [unconfirmed, setUnconfirmed] = useState(false);
  const [accountRequired, setAccountRequired] = useState(false);
  const supported = snapshot?.supportsVersionedScheduler === true;
  const supportsDynamic = snapshot?.supportsDynamicParallel === true;
  const supportsOrchestration = snapshot?.supportsSchedulerOrchestration === true;
  const stale = Boolean(draft && (draft.updatedAt !== snapshot?.settings.updatedAt || unconfirmed));
  const catalogGeneration = useRef(0);
  const orchCatalogGeneration = useRef(0);
  const [modalTab, setModalTab] = useState<'orchestration' | 'execution'>('orchestration');
  const [orchestrationDraft, setOrchestrationDraft] = useState<SchedulerOrchestrationConfig | null>(null);
  const [orchCatalogData, setOrchCatalogData] = useState<CodexAgentsGlobalResponse | null>(null);
  const [orchCatalogLoading, setOrchCatalogLoading] = useState(false);
  const [orchCatalogError, setOrchCatalogError] = useState('');
  const [schedulerProviders, setSchedulerProviders] = useState<string[]>([]);
  const [schedulerModels, setSchedulerModels] = useState<Record<string, string[]>>({});
  const [schedulerLabels, setSchedulerLabels] = useState<Record<string, Record<string, string>>>({});
  const [schedulerAccounts, setSchedulerAccounts] = useState<Array<{ provider: string; accountRef: string; label: string; status: string }>>([]);
  const [schedulerOptionsLoading, setSchedulerOptionsLoading] = useState(false);
  const [schedulerOptionsError, setSchedulerOptionsError] = useState('');
  const [serverProfiles, setServerProfiles] = useState<ServerProfileView[]>([]);
  const [schedulerForm] = Form.useForm<{ enabled: boolean; serverProfileId?: string; serverLabel?: string; provider: string; model: string; accountRef?: string; reasoningEffort?: string; serviceTier?: string; dynamicParallel?: boolean; maxParallel?: number }>();
  const limits = useRef({ fixed: 2, dynamic: 10 });
  const dynamic = Form.useWatch('dynamicParallel', schedulerForm) && supportsDynamic;
  const schedulerProvider = Form.useWatch('provider', schedulerForm);
  const schedulerModel = Form.useWatch('model', schedulerForm);
  const schedulerAccountRef = Form.useWatch('accountRef', schedulerForm);
  const schedulerServerProfileId = Form.useWatch('serverProfileId', schedulerForm) || '';
  const [catalogProfile, setCatalogProfile] = useState<string | null>(null);
  const currentProfile = catalogProfile === schedulerServerProfileId;
  useEffect(() => {
    void requirementsAPI.listServers(device).then(rows => { if (isCurrent()) setServerProfiles(rows); })
      .catch(() => { if (isCurrent()) setServerProfiles([]); });
  }, [device, isCurrent]);

  const loadSchedulerOptions = useCallback(async (serverProfileId = '') => {
    const generation = ++catalogGeneration.current;
    const current = () => generation === catalogGeneration.current && isCurrent();
    setCatalogProfile(null);
    setSchedulerProviders([]);
    setSchedulerModels({});
    setSchedulerLabels({});
    setSchedulerAccounts([]);
    setSchedulerOptionsLoading(true);
    setSchedulerOptionsError('');
    try {
      const [accountResult, catalog] = await Promise.all([
        accountsAPI.list({ serverProfileId }),
        modelsAPI.listCatalog({ serverProfileId })
      ]);
      if (!current()) return;
      const available = new Set(chatRuntimeProviders.providers().map(String));
      const providers = new Set<string>();
      const accounts: Array<{ provider: string; accountRef: string; label: string; status: string }> = [];
      for (const account of accountResult.accounts || []) {
        const provider = String(account.provider || '');
        const accountRef = String(account.accountRef || '');
        if (!provider || !accountRef || !available.has(provider)) continue;
        if ((account as { gateway?: boolean }).gateway) continue;
        providers.add(provider);
        const record = account as { label?: string; displayName?: string; email?: string; status?: string };
        accounts.push({
          provider,
          accountRef,
          label: record.label || record.displayName || record.email || accountRef,
          status: String(record.status || '')
        });
      }
      setSchedulerProviders(Array.from(providers).sort());
      setSchedulerModels(catalog.models || {});
      setSchedulerLabels(catalog.labels || {});
      setSchedulerAccounts(accounts.sort((left, right) => left.label.localeCompare(right.label)));
      setCatalogProfile(serverProfileId);
    } catch (optionError) {
      if (!current()) return;
      setSchedulerOptionsError(optionError instanceof Error ? optionError.message : '无法读取可用 Provider / 模型目录');
      setSchedulerProviders([]);
      setSchedulerModels({});
      setSchedulerLabels({});
      setSchedulerAccounts([]);
    } finally {
      if (current()) setSchedulerOptionsLoading(false);
    }
  }, [isCurrent]);

  const schedulerProviderOptions = useMemo(() => {
    const providers = new Set(schedulerProviders);
    const current = draft?.serverProfileId === schedulerServerProfileId && draft.provider;
    if (current) providers.add(current);
    return Array.from(providers).sort().map((provider) => ({ label: provider, value: provider }));
  }, [schedulerProviders, draft, schedulerServerProfileId]);

  const schedulerServerOptions = useMemo(() => {
    const currentOrigin = typeof window !== 'undefined' ? window.location.origin : '';
    const remoteProfiles = serverProfiles.filter((profile) => {
      try { return new URL(profile.endpoint).origin !== currentOrigin; } catch { return true; }
    });
    return [
      { label: '本地（当前 Server）', value: '' },
      ...remoteProfiles.map((profile) => ({
        label: `${profile.label} · ${profile.endpoint}`,
        value: profile.id
      }))
    ];
  }, [serverProfiles]);

  const schedulerModelOptions = useMemo(() => {
    const provider = String(schedulerProvider || '');
    const models = new Set(schedulerModels[provider] || []);
    const current = draft?.serverProfileId === schedulerServerProfileId && draft.model;
    if (provider && provider === draft?.provider && current) models.add(current);
    return Array.from(models).sort().map((model) => ({
      label: schedulerLabels[provider]?.[model] || model,
      value: model
    }));
  }, [schedulerLabels, schedulerModels, schedulerProvider, draft, schedulerServerProfileId]);

  const derivedSchedulerEffort = effortFromModel(String(schedulerModel || ''));
  const schedulerIndependentEffort = schedulerProvider === 'codex';
  const schedulerEffortDisabled = Boolean(derivedSchedulerEffort) || schedulerProvider === 'agy' || !schedulerIndependentEffort;
  const schedulerEffortOptions = useMemo(() => {
    if (derivedSchedulerEffort) return [{ label: `${derivedSchedulerEffort}（由模型决定）`, value: derivedSchedulerEffort }];
    if (!schedulerIndependentEffort) return [{ label: schedulerProvider === 'agy' ? '默认（由模型变体决定）' : '默认（由 Provider 决定）', value: '' }];
    return ['low', 'medium', 'high', 'xhigh', 'max'].map((effort) => ({ label: effort, value: effort }));
  }, [derivedSchedulerEffort, schedulerIndependentEffort, schedulerProvider]);

  const schedulerAccountOptions = useMemo(() => {
    const options: Array<{ label: string; value: string }> = [{ label: '自动选号（推荐）', value: '' }];
    if (schedulerProvider === 'codex') {
      options.push({ label: '网关池化（Codex Work 推荐）', value: 'gateway' });
    }
    let hasCurrent = schedulerAccountRef === 'gateway';
    for (const account of schedulerAccounts) {
      if (account.provider !== schedulerProvider) continue;
      if (account.accountRef === schedulerAccountRef) hasCurrent = true;
      options.push({
        label: `${account.label}${account.status ? ` · ${account.status}` : ''}`,
        value: account.accountRef
      });
    }
    if (schedulerAccountRef && !hasCurrent) {
      options.push({ label: `${schedulerAccountRef}（当前配置）`, value: schedulerAccountRef });
    }
    return options;
  }, [schedulerAccountRef, schedulerAccounts, schedulerProvider]);

  const schedulerProviderAvailable = schedulerOptionsLoading || !schedulerProvider
    ? true
    : schedulerProviders.includes(schedulerProvider);

  function effectiveSchedulerEffort(provider: string | undefined, model: string, fallback?: string): string {
    const derived = effortFromModel(model);
    if (derived) return derived;
    if (provider !== 'codex') return '';
    return fallback || 'xhigh';
  }

  function handleSchedulerProviderChange(provider: string): void {
    setAccountRequired(true);
    const firstModel = (schedulerModels[provider] || [])[0] || '';
    schedulerForm.setFieldsValue({
      provider,
      model: firstModel,
      reasoningEffort: effectiveSchedulerEffort(provider, firstModel, ''),
      accountRef: undefined,
      serviceTier: ''
    });
  }

  function handleSchedulerModelChange(model: string): void {
    schedulerForm.setFieldsValue({
      model,
      reasoningEffort: effectiveSchedulerEffort(schedulerProvider, model, schedulerForm.getFieldValue('reasoningEffort'))
    });
  }

  async function perform(action: () => Promise<string>) {
    if (writing.current || !isCurrent()) return;
    writing.current = true;
    setBusy(true);
    try {
      const result = await action();
      if (isCurrent()) message.success(result);
    } catch (error) {
      if (isCurrent() && error instanceof Error) message.error(error.message);
    } finally {
      if (isCurrent()) await onChange();
      writing.current = false;
      setBusy(false);
    }
  }

  function runScheduler() {
    return perform(async () => {
      const result = await requirementsAPI.runScheduler(device);
      return result.enabled ? '调度器已执行一轮' : '调度已暂停，仅核对执行状态';
    });
  }
  function toggleScheduler(enabled: boolean) {
    if (!supported || !snapshot) return;
    if (enabled && (!snapshot.settings.provider || !snapshot.settings.model)) {
      message.warning('请先在调度配置中核对执行端、账号和模型。');
      return;
    }
    return perform(async () => {
      await requirementsAPI.updateScheduler({ ...snapshot.settings, enabled }, device);
      return enabled ? '调度器已启用' : '调度器已暂停';
    });
  }
  function handleSchedulerServerChange(serverProfileId?: string) {
    setAccountRequired(true);
    const selected = serverProfiles.find((profile) => profile.id === serverProfileId);
    schedulerForm.setFieldsValue({
      serverLabel: selected?.label || '',
      provider: undefined,
      model: undefined,
      accountRef: undefined,
      serviceTier: '',
      reasoningEffort: ''
    });
    void loadSchedulerOptions(serverProfileId || '');
  }
  const loadOrchestrationCatalog = useCallback(async () => {
    const generation = ++orchCatalogGeneration.current;
    const current = () => generation === orchCatalogGeneration.current && isCurrent();
    setOrchCatalogLoading(true);
    setOrchCatalogError('');
    try {
      const data = await requirementsAPI.getOrchestrationCatalog(device);
      if (!current()) return;
      setOrchCatalogData(data);
      setOrchDraftIfMissing(data);
    } catch (err) {
      if (!current()) return;
      setOrchCatalogError(err instanceof Error ? err.message : '无法读取 Codex Agents 模型目录与预设');
    } finally {
      if (current()) setOrchCatalogLoading(false);
    }
  }, [device, isCurrent]);

  function setOrchDraftIfMissing(data: CodexAgentsGlobalResponse) {
    setOrchestrationDraft((prev) => prev || buildOrchestrationFromGlobal(data, 'single'));
  }

  const orchEmbeddedEfforts = useMemo(() => buildEmbeddedEffortMap(orchCatalogData?.catalog), [orchCatalogData?.catalog]);

  const orchestrationIssues = useMemo(() => {
    if (!orchestrationDraft || orchestrationDraft.mode !== 'custom') return [];
    return [
      ...validateProfileClient(orchestrationDraft.profiles.aih_server, 'aih_server', false, orchEmbeddedEfforts),
      ...validateProfileClient(orchestrationDraft.profiles.oauth, 'oauth', false, orchEmbeddedEfforts)
    ];
  }, [orchestrationDraft, orchEmbeddedEfforts]);

  function closeSettings() {
    catalogGeneration.current++;
    orchCatalogGeneration.current++;
    setDraft(null);
    setOrchestrationDraft(null);
  }
  function openSchedulerSettings() {
    if (!snapshot || !isCurrent() || writing.current) return;
    const settings = snapshot.settings;
    limits.current = settings.dynamicParallel
      ? { fixed: 4, dynamic: settings.maxParallel }
      : { fixed: settings.maxParallel, dynamic: 10 };
    setUnconfirmed(false);
    setAccountRequired(false);
    setModalTab(supportsOrchestration ? 'orchestration' : 'execution');
    if (settings.orchestration) {
      setOrchestrationDraft({
        mode: settings.orchestration.mode,
        driveMode: settings.orchestration.driveMode || 'aih_server',
        profiles: {
          aih_server: cloneProfile(settings.orchestration.profiles.aih_server),
          oauth: cloneProfile(settings.orchestration.profiles.oauth)
        }
      });
    } else {
      setOrchestrationDraft(null);
    }
    setDraft(settings);
    const provider = settings?.provider || '';
    const model = settings?.model || '';
    schedulerForm.setFieldsValue({
      enabled: settings?.enabled ?? true,
      serverProfileId: settings?.serverProfileId || '',
      serverLabel: settings?.serverLabel || '',
      provider: provider || undefined,
      model: model || undefined,
      accountRef: settings?.accountRef || '',
      reasoningEffort: effectiveSchedulerEffort(provider, model, settings?.reasoningEffort || ''),
      serviceTier: settings?.serviceTier || '',
      dynamicParallel: settings.dynamicParallel === true,
      maxParallel: settings.maxParallel || 2
    });
    void loadSchedulerOptions(settings.serverProfileId);
    void loadOrchestrationCatalog();
  }
  function saveSchedulerSettings() {
    if (!draft || stale || !supported || !currentProfile) return;
    if (orchestrationIssues.length > 0) {
      setModalTab('orchestration');
      message.warning(`多 Agent 编排存在 ${orchestrationIssues.length} 项约束冲突，请修正后再保存`);
      return;
    }
    const generation = catalogGeneration.current;
    return perform(async () => {
      const values = await schedulerForm.validateFields();
      const profile = values.serverProfileId || '';
      if (!isCurrent() || generation !== catalogGeneration.current || profile !== catalogProfile) throw new Error('执行端已变更，请重新核对。');
      const selected = serverProfiles.find(row => row.id === profile);
      if (profile && !selected) throw new Error('原执行端不可用，请重新核对。');
      if (accountRequired || values.accountRef === undefined) throw new Error('请选择执行账号，或明确选择自动选号。');

      let model = values.model || '';
      let reasoningEffort = values.reasoningEffort || '';
      let serviceTier = values.provider === 'codex' ? values.serviceTier || '' : '';
      if (orchestrationDraft?.mode === 'custom' && values.provider === 'codex') {
        const activeProf = orchestrationDraft.profiles[orchestrationDraft.driveMode || 'aih_server'];
        const orch = activeProf?.agents?.orchestrator;
        if (orch?.enabled) {
          if (!model && orch.model) {
            model = orch.model;
            if (!reasoningEffort) reasoningEffort = orch.effort || '';
          }
          if (!serviceTier && activeProf.scheduler.speed === 'fast') {
            serviceTier = 'fast';
          }
        }
      }

      const changed = profile !== draft.serverProfileId || (values.provider || '') !== draft.provider || model !== draft.model;
      if ((changed || values.enabled) && (!values.provider || !model)) {
        setModalTab('execution');
        throw new Error('请先核对执行端并选择 Provider 和模型。');
      }
      // Do not adopt settings from a newer SSE snapshot while editing an old form.
      try {
        await requirementsAPI.updateScheduler({
          updatedAt: draft.updatedAt, enabled: values.enabled, serverProfileId: profile, serverLabel: selected?.label || '',
          provider: values.provider || '', model, accountRef: values.accountRef,
          reasoningEffort, serviceTier,
          dynamicParallel: supportsDynamic ? values.dynamicParallel === true : undefined,
          maxParallel: values.maxParallel ?? draft.maxParallel,
          orchestration: supportsOrchestration && orchestrationDraft ? orchestrationDraft : undefined
        }, device);
      } catch (error) {
        setUnconfirmed(true);
        throw error;
      }
      closeSettings();
      return '调度器编排配置已保存';
    });
  }

  const orchMode = scheduler?.orchestrationMode || snapshot?.settings?.orchestration?.mode || 'single';
  const orchRoles = scheduler?.orchestrationEnabledRoles || [];
  const orchRoleModels = scheduler?.orchestrationRoleModels || {};
  const orchDrive = scheduler?.orchestrationDriveMode || snapshot?.settings?.orchestration?.driveMode || 'aih_server';
  const orchRoleSummary = orchRoles.map((role) => `${role}: ${orchRoleModels[role] || '默认'}`).join('；');

  const schedulerTooltip = [
    orchMode === 'custom'
      ? `独立多 Agent 编排（${orchDrive === 'oauth' ? 'OAuth 直连' : 'AIH Server'} · ${orchRoles.length}/8 角色）`
      : orchMode === 'inherit_codex'
        ? `继承 Codex 全局 Agents（${orchDrive === 'oauth' ? 'OAuth 直连' : 'AIH Server'} · ${orchRoles.length}/8 角色）`
        : '单执行器模式（可在「编排配置」启用多 Agent 编排）',
    orchRoleSummary ? `角色：${orchRoleSummary}` : '',
    `运行中 ${scheduler?.running ?? '—'}`,
    scheduler?.queued ? `已领取 ${scheduler.queued}` : '',
    scheduler?.unconfirmed ? `保留名额 ${scheduler.unconfirmed}` : '',
    scheduler?.pendingAcceptance ? `待验收 ${scheduler.pendingAcceptance}` : '',
    scheduler?.pendingPublication ? `待发分支 ${scheduler.pendingPublication}` : '',
    scheduler?.workspaceBlocked ? `工作区阻塞 ${scheduler.workspaceBlocked}` : '',
    scheduler?.dynamicParallel
      ? `动态并行 ${scheduler.effectiveParallel ?? '—'} / ${scheduler.maxParallel}`
      : `并行上限 ${scheduler?.maxParallel ?? 2}`,
    `上次执行 ${scheduler?.lastRun ? new Date(scheduler.lastRun).toLocaleTimeString('zh-CN', { hour12: false }) : '—'}`
  ].filter(Boolean).join(' · ');

  return <>
    <div className={styles.schedulerBar}>
      <span className={styles.schedulerTitle}><RobotOutlined /> 调度器</span>
      <Switch
        size="small"
        disabled={!supported || busy}
        checked={Boolean(snapshot?.settings?.enabled)}
        aria-label="自动调度开关"
        onChange={(checked) => void toggleScheduler(checked)}
      />
      <span className={styles.liveDot} data-live={live ? 'on' : 'off'}>{live ? '实时' : '断开'}</span>
      <div className={styles.schedulerMeta}>
        <Tag color="purple" style={{ marginInlineEnd: 0 }}>{scheduler?.serverLabel || '本地'}</Tag>
        {orchMode === 'custom' ? (
          <>
            <Tag color="cyan" style={{ marginInlineEnd: 0 }}>多 Agent · {orchRoles.length}/8</Tag>
            <Tag color="geekblue" style={{ marginInlineEnd: 0 }}>{orchDrive === 'oauth' ? 'OAuth' : 'AIH Server'}</Tag>
            {scheduler?.model ? <Tag style={{ marginInlineEnd: 0 }}>{scheduler.model}</Tag> : null}
          </>
        ) : orchMode === 'inherit_codex' ? (
          <>
            <Tag color="cyan" style={{ marginInlineEnd: 0 }}>继承 Agents · {orchRoles.length}/8</Tag>
            <Tag color="geekblue" style={{ marginInlineEnd: 0 }}>{orchDrive === 'oauth' ? 'OAuth' : 'AIH Server'}</Tag>
          </>
        ) : (
          <>
            <Tag color="geekblue" style={{ marginInlineEnd: 0 }}>{scheduler?.provider || '未配置'}</Tag>
            <Tag color="cyan" style={{ marginInlineEnd: 0 }}>{scheduler?.model || '未配置'}</Tag>
            {scheduler?.reasoningEffort ? <Tag style={{ marginInlineEnd: 0 }}>{scheduler.reasoningEffort}</Tag> : null}
          </>
        )}
        {scheduler?.serviceTier ? <Tag color="gold" style={{ marginInlineEnd: 0 }}>{scheduler.serviceTier}</Tag> : null}
      </div>
      <span className={styles.schedulerStat} title={schedulerTooltip}>
        运行 {scheduler?.running ?? '—'} · {scheduler?.dynamicParallel
          ? `并行 ${scheduler.effectiveParallel ?? '—'}/${scheduler.maxParallel}`
          : `并行 ${scheduler?.maxParallel ?? 2}`}
      </span>
      <Space size={4}>
        <Button size="small" icon={<ThunderboltOutlined />} disabled={busy || !snapshot} onClick={() => void runScheduler()}>运行</Button>
        <Button size="small" icon={<SettingOutlined />} disabled={busy || !snapshot} onClick={openSchedulerSettings}>编排配置</Button>
      </Space>
    </div>
    <Modal
      open={Boolean(draft)}
      title="调度器与多 Agent 编排配置"
      onCancel={() => { if (!writing.current) closeSettings(); }}
      confirmLoading={busy}
      okButtonProps={{ disabled: stale || !supported || !currentProfile || accountRequired || orchestrationIssues.length > 0 }}
      onOk={() => void saveSchedulerSettings()}
      okText="保存"
      width={1020}
      style={{ top: 24, maxWidth: 'calc(100vw - 32px)' }}
      styles={{ body: { maxHeight: 'calc(100dvh - 200px)', overflowY: 'auto', paddingRight: 4 } }}
      destroyOnClose
    >
      {stale ? <p role="status">配置已变化或保存结果待核对。请保留草稿，刷新后重新打开核对账号。</p> : null}
      {!supported ? <p role="status">请先升级需求服务再修改调度配置。</p> : null}
      <div className={styles.schedulerModalBar}>
        <Segmented
          size="small"
          value={modalTab}
          onChange={(val) => setModalTab(val as 'orchestration' | 'execution')}
          options={[
            { label: '多 Agent 编排', value: 'orchestration' },
            { label: '执行端与并行控制', value: 'execution' }
          ]}
        />
        <div className={styles.schedulerModalMeta}>
          <Tag bordered={false} color={snapshot?.settings?.enabled ? 'success' : 'default'} style={{ marginInlineEnd: 0 }}>
            {snapshot?.settings?.enabled ? '自动调度已启用' : '自动调度已暂停'}
          </Tag>
          <Tag bordered={false} style={{ marginInlineEnd: 0 }}>
            {schedulerServerOptions.find((o) => o.value === schedulerServerProfileId)?.label.split(' · ')[0] || '本地'}
          </Tag>
          <Tag bordered={false} style={{ marginInlineEnd: 0 }}>
            {schedulerProvider || '未选 Provider'}{schedulerModel ? ` / ${schedulerModel}` : ''}
          </Tag>
        </div>
      </div>

      {supportsOrchestration ? (
        <div style={{ display: modalTab === 'orchestration' ? 'block' : 'none' }}>
          <RequirementSchedulerOrchestration
            value={orchestrationDraft}
            onChange={setOrchestrationDraft}
            catalogData={orchCatalogData}
            loading={orchCatalogLoading}
            error={orchCatalogError}
            onReloadCatalog={() => void loadOrchestrationCatalog()}
            disabled={busy}
          />
        </div>
      ) : modalTab === 'orchestration' ? (
        <div className={styles.inlineNote} role="status">
          <ExclamationCircleOutlined /> 当前需求服务版本暂不支持多 Agent 编排配置，请先升级服务后使用。
        </div>
      ) : null}

      <div style={{ display: modalTab === 'execution' ? 'block' : 'none' }}>
      <Form form={schedulerForm} layout="vertical" disabled={busy}>
        {schedulerProvider && !schedulerOptionsLoading && !schedulerProviderAvailable ? (
          <div className={styles.inlineError} role="status">
            <ExclamationCircleOutlined /> 当前 Provider「{schedulerProvider}」在此服务器没有可用账号；请重新选择，或先在账号管理里添加账号。
          </div>
        ) : null}
        {!schedulerProvider && !schedulerOptionsLoading ? (
          <div className={styles.inlineNote} role="status"><ExclamationCircleOutlined /> 尚未选择 Provider/Model；保存前请从可用账号中选择。</div>
        ) : null}
        <Form.Item name="enabled" label="自动调度" valuePropName="checked"><Switch checkedChildren="启用" unCheckedChildren="暂停" /></Form.Item>
        <Form.Item name="serverProfileId" label="执行 Server" extra="留空在当前 Server 执行；选择远端 Server 时，工作区、账号与模型目录都按目标 Server 加载。">
          <Select options={schedulerServerOptions} onChange={handleSchedulerServerChange} placeholder="本地（当前 Server）" />
        </Form.Item>
        <Form.Item name="serverLabel" hidden><Input /></Form.Item>
        {schedulerOptionsError ? <div className={styles.inlineError} role="status"><ExclamationCircleOutlined /> {schedulerOptionsError}</div> : null}
        <div className={styles.formRow}>
          <Form.Item name="provider" label="Provider">
            <Select loading={schedulerOptionsLoading} options={schedulerProviderOptions} onChange={handleSchedulerProviderChange} showSearch placeholder="选择有可用账号的 Provider" />
          </Form.Item>
          <Form.Item name="model" label="Model">
            <Select loading={schedulerOptionsLoading} options={schedulerModelOptions} onChange={handleSchedulerModelChange} showSearch placeholder="选择该 Provider 的模型" />
          </Form.Item>
        </div>
        <div className={styles.formRow}>
          <Form.Item
            name="accountRef"
            label="执行账号"
            extra="切换执行端或 Provider 后须重新选择账号；Codex 自动选号使用网关池化。"
          >
            <Select
              loading={schedulerOptionsLoading}
              options={schedulerAccountOptions}
              showSearch
              onChange={() => setAccountRequired(false)}
              placeholder="请选择账号或自动选号"
            />
          </Form.Item>
          <Form.Item
            name="reasoningEffort"
            label="思考强度"
            extra={derivedSchedulerEffort
              ? '该模型的思考强度由模型 ID 决定'
              : schedulerIndependentEffort
                ? 'Codex 原生会话会消费这个 effort'
                : schedulerProvider === 'agy'
                  ? 'AGY 不提供独立 effort，模型变体即强度'
                  : '该 Provider 暂不暴露独立 effort，使用默认值'}
          >
            <Select disabled={schedulerEffortDisabled} options={schedulerEffortOptions} />
          </Form.Item>
        </div>
        <Form.Item name="serviceTier" label="服务模式" extra="Codex 执行时传入此模式；保存后用于后续新调度，不改变正在运行的会话。">
          <Select disabled={schedulerProvider !== 'codex'} options={[{ label: '标准模式', value: '' }, { label: 'fast · 快速模式', value: 'fast' }]} />
        </Form.Item>
        <div className={styles.formRow}>
          {supportsDynamic ? (
            <Form.Item name="dynamicParallel" label="动态并行" valuePropName="checked" extra="从 4 个名额起，按可执行任务逐步扩容；空闲或异常时回落，不中断已有会话。">
              <Switch onChange={(checked) => {
                const value = schedulerForm.getFieldValue('maxParallel');
                if (Number.isInteger(value)) limits.current[checked ? 'fixed' : 'dynamic'] = value;
                schedulerForm.setFieldValue('maxParallel', limits.current[checked ? 'dynamic' : 'fixed']);
              }} />
            </Form.Item>
          ) : null}
          <Form.Item name="maxParallel" label={dynamic ? '动态上限（4–10）' : '全局最大并行数'}
            rules={[{ required: true, type: 'integer', min: dynamic ? 4 : 1, max: supportsDynamic ? 10 : 8, message: '请输入范围内的整数' }]}>
            <InputNumber min={dynamic ? 4 : 1} max={supportsDynamic ? 10 : 8} precision={0} style={{ width: '100%' }} />
          </Form.Item>
        </div>
        <div className={styles.muted}>Provider / 模型 / 执行账号均来自当前服务器的可用账号与模型目录；执行账号留空即自动选号。AGY 的思考强度编码在模型变体（如 -low / -high / -xhigh）中，选中模型即选中强度。</div>
      </Form>
      </div>
    </Modal>
  </>;
}
