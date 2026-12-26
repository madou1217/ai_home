import { useEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react';
import { Select, Tooltip, message } from 'antd';
import {
  CheckCircleOutlined,
  CloudServerOutlined,
  CodeOutlined,
  CopyOutlined,
  DeploymentUnitOutlined,
  ExclamationCircleOutlined,
  InfoCircleOutlined,
  ReloadOutlined,
  StopOutlined,
} from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import { remoteTargetsAPI, workspaceConnectorsAPI } from '@/services/api';
import { useWebTerminalManager } from '@/features/web-terminal/web-terminal-context';
import { resolveActiveTransportTarget, subscribeTransportTargetChange } from '@/services/webui-auth-transport';
import type {
  RemoteExecutionTarget,
  RemotePreflightReport,
  RemoteTargetInventory,
  RemoteTargetQuery,
  RemoteTargetStageStatus,
  RemoteWorkspaceFact,
} from './remote-targets-model';
import {
  livePreflightReport,
  modelLabel,
  preflightStatus,
  stageLabel,
  stageReasonLabel,
  stageStatusDescription,
  stageStatusLabel,
  statusDescription,
  statusLabel,
} from './remote-targets-model';
import './remote-targets.css';

type PanelState = 'idle' | 'loading' | 'ready' | 'error';

interface RemoteTargetPanelProps {
  workspaceId?: string;
}

const EMPTY_INVENTORY: RemoteTargetInventory = {
  workspaceCount: 0,
  runnerCount: 0,
  accountCount: 0,
  modelCount: 0,
  workspaces: [],
  runners: [],
  accounts: [],
  models: [],
};

const CONNECTOR_AGENTS = ['codex', 'claude', 'codebuddy', 'codebuddycn'];

function stageIcon(status: RemoteTargetStageStatus) {
  if (status === 'ok') return <CheckCircleOutlined />;
  if (status === 'unsupported') return <StopOutlined />;
  return <ExclamationCircleOutlined />;
}

function errorMessage(error: unknown): string {
  const source = error as { response?: { data?: { message?: string; error?: string } }; message?: string } | null;
  return source?.response?.data?.message
    || source?.response?.data?.error
    || source?.message
    || '远程目标目录暂时不可用';
}

function isLiveStage(name: string): boolean {
  return name.startsWith('live_');
}

function shellQuote(value: string): string {
  return /^[A-Za-z0-9_./:@-]+$/.test(value) ? value : `'${value.replace(/'/g, `'\\''`)}'`;
}

function shortServerId(id: string): string {
  if (!id) return '当前 Server';
  return id.length > 16 ? `${id.slice(0, 10)}…${id.slice(-4)}` : id;
}

function workspaceStateText(state?: string): string {
  switch (String(state || '').toLowerCase()) {
    case 'online': return '在线';
    case 'offline': return '离线';
    case 'revoked': return '已撤销';
    default: return state || '';
  }
}

function workspaceKindLabel(workspace: RemoteWorkspaceFact): string {
  if (workspace.transport === 'connector') {
    const state = workspaceStateText(workspace.state);
    return `本地工作区${state ? ` · ${state}` : ''}`;
  }
  return 'SSH 工作区';
}

function PreflightStages({ report }: { report: RemotePreflightReport }) {
  return (
    <div className="remote-target-preflight-wrap">
      <div className="remote-target-preflight-head">
        <span className="remote-target-preflight-title">预检阶段</span>
        <span className="remote-target-preflight-note">静态能力来自目录；live 项来自实时探测</span>
      </div>
      <ul className="remote-target-preflight" aria-label="远程目标预检阶段">
        {report.stages.map((stage) => {
          const reason = stageReasonLabel(stage);
          return (
            <li
              key={stage.name}
              className="remote-target-stage"
              data-status={stage.status}
              title={stage.detail
                ? `${stageStatusDescription(stage.status)}\n${reason}\n原始信息：${stage.detail}`
                : stageStatusDescription(stage.status)}
            >
              <span className="remote-target-stage-icon" aria-hidden="true">{stageIcon(stage.status)}</span>
              <span className="remote-target-stage-name">{stageLabel(stage.name)}</span>
              {isLiveStage(stage.name) ? <span className="remote-target-chip">live</span> : null}
              <span className="remote-target-stage-status">{stageStatusLabel(stage.status)}</span>
              {reason ? <span className="remote-target-stage-detail">{reason}</span> : null}
            </li>
          );
        })}
      </ul>
    </div>
  );
}

function activeScope() {
  return resolveActiveTransportTarget().scopeKey;
}

export default function RemoteTargetPanel({ workspaceId }: RemoteTargetPanelProps = {}) {
  const scope = useSyncExternalStore(subscribeTransportTargetChange, activeScope, activeScope);
  return <TargetSelector key={JSON.stringify([scope, workspaceId])} scope={scope} workspaceId={workspaceId} />;
}

interface TargetSelectorProps extends RemoteTargetPanelProps {
  scope: string;
}

function TargetSelector({ scope, workspaceId }: TargetSelectorProps) {
  const [inventory, setInventory] = useState<RemoteTargetInventory>(EMPTY_INVENTORY);
  const [serverId, setServerId] = useState('');
  const [state, setState] = useState<PanelState>('idle');
  const [error, setError] = useState('');
  const [refresh, setRefresh] = useState(0);
  const [workspaceSelection, setWorkspaceSelection] = useState(workspaceId || '');
  const [harnessSelection, setHarnessSelection] = useState('');
  const [accountSelection, setAccountSelection] = useState('');
  const [modelSelection, setModelSelection] = useState('');
  const [preflightLoading, setPreflightLoading] = useState(false);
  const [preflightError, setPreflightError] = useState('');
  const [resolved, setResolved] = useState<{ target: RemoteExecutionTarget; report: RemotePreflightReport } | null>(null);
  const [openingTarget, setOpeningTarget] = useState(false);
  const requestSeq = useRef(0);
  const detailRef = useRef<HTMLDivElement | null>(null);
  const manager = useWebTerminalManager();

  useEffect(() => {
    const controller = new AbortController();
    setState('loading');
    setError('');
    remoteTargetsAPI.inventory({ signal: controller.signal }).then((response) => {
      if (controller.signal.aborted) return;
      if (!response.serverId?.trim()) throw new Error('目标目录的 Server 身份缺失');
      setServerId(response.serverId);
      setInventory(response.inventory || EMPTY_INVENTORY);
      setState('ready');
    }).catch((loadError) => {
      if (controller.signal.aborted) return;
      setError(errorMessage(loadError));
      setState('error');
    });
    return () => controller.abort();
  }, [refresh]);

  const allWorkspaces = useMemo<RemoteWorkspaceFact[]>(
    () => (Array.isArray(inventory.workspaces) ? inventory.workspaces : []),
    [inventory.workspaces]
  );
  const hiddenRevokedCount = useMemo(
    () => allWorkspaces.filter((item) => item.transport === 'connector' && String(item.state || '').toLowerCase() === 'revoked').length,
    [allWorkspaces]
  );
  const workspaces = useMemo(
    () => allWorkspaces.filter((item) => !(item.transport === 'connector' && String(item.state || '').toLowerCase() === 'revoked')),
    [allWorkspaces]
  );
  const runners = useMemo(() => (Array.isArray(inventory.runners) ? inventory.runners : []), [inventory.runners]);
  const allAccounts = useMemo(() => (Array.isArray(inventory.accounts) ? inventory.accounts : []), [inventory.accounts]);
  const allModels = useMemo(() => (Array.isArray(inventory.models) ? inventory.models : []), [inventory.models]);
  const effectiveModelTotal = useMemo(() => allModels.filter((item) => item.effective).length, [allModels]);

  const selectedWorkspace = workspaces.find((item) => item.id === workspaceSelection) || null;
  const selectedRunner = runners.find((item) => item.id === harnessSelection) || null;
  const runnerProvider = String(selectedRunner?.provider || '').trim().toLowerCase();
  const accounts = useMemo(
    () => allAccounts.filter((item) => !runnerProvider || String(item.provider || '').trim().toLowerCase() === runnerProvider),
    [allAccounts, runnerProvider]
  );
  const selectedAccount = accounts.find((item) => item.accountRef === accountSelection) || null;
  const accountProvider = String(selectedAccount?.provider || '').trim().toLowerCase();
  const models = useMemo(
    () => allModels.filter((item) => (
      Boolean(selectedAccount)
      && item.accountRef === selectedAccount?.accountRef
      && String(item.provider || '').trim().toLowerCase() === accountProvider
      && item.effective
    )),
    [allModels, accountProvider, selectedAccount]
  );
  const selectedModel = models.find((item) => item.catalogModelId === modelSelection) || null;

  useEffect(() => {
    if (workspaceSelection && !workspaces.some((item) => item.id === workspaceSelection)) {
      setWorkspaceSelection('');
      setResolved(null);
      setPreflightError('');
    }
  }, [workspaceSelection, workspaces]);

  useEffect(() => {
    if (harnessSelection && !runners.some((item) => item.id === harnessSelection)) {
      setHarnessSelection('');
      setAccountSelection('');
      setModelSelection('');
      setResolved(null);
      setPreflightError('');
    }
  }, [harnessSelection, runners]);

  useEffect(() => {
    if (accountSelection && !accounts.some((item) => item.accountRef === accountSelection)) {
      setAccountSelection('');
      setModelSelection('');
      setResolved(null);
      setPreflightError('');
    }
  }, [accountSelection, accounts]);

  useEffect(() => {
    if (modelSelection && !models.some((item) => item.catalogModelId === modelSelection)) {
      setModelSelection('');
      setResolved(null);
      setPreflightError('');
    }
  }, [modelSelection, models]);

  useEffect(() => {
    if (resolved) detailRef.current?.scrollIntoView({ behavior: 'smooth', block: 'nearest' });
  }, [resolved]);

  function invalidatePreflight() {
    requestSeq.current += 1;
    setResolved(null);
    setPreflightError('');
    setPreflightLoading(false);
  }

  function handleWorkspaceChange(value?: string) {
    setWorkspaceSelection(value || '');
    invalidatePreflight();
  }

  function handleHarnessChange(value?: string) {
    const nextHarness = value || '';
    setHarnessSelection(nextHarness);
    const runner = runners.find((item) => item.id === nextHarness);
    const provider = String(runner?.provider || '').trim().toLowerCase();
    if (provider && selectedAccount && String(selectedAccount.provider || '').trim().toLowerCase() !== provider) {
      setAccountSelection('');
      setModelSelection('');
    }
    invalidatePreflight();
  }

  function handleAccountChange(value?: string) {
    setAccountSelection(value || '');
    setModelSelection('');
    invalidatePreflight();
  }

  function handleModelChange(value?: string) {
    setModelSelection(value || '');
    invalidatePreflight();
  }

  function clearSelection() {
    setWorkspaceSelection(workspaceId || '');
    setHarnessSelection('');
    setAccountSelection('');
    setModelSelection('');
    invalidatePreflight();
  }

  function refreshDirectory() {
    invalidatePreflight();
    setRefresh((value) => value + 1);
  }

  const hasAnyInventoryFacts = Boolean(
    workspaces.length > 0 && runners.length > 0 && allAccounts.length > 0 && effectiveModelTotal > 0
  );
  const allSelected = Boolean(selectedWorkspace && selectedRunner && selectedAccount && selectedModel);
  const canPreflight = Boolean(serverId && allSelected && !preflightLoading);
  const hasSelection = Boolean(workspaceSelection || harnessSelection || accountSelection || modelSelection);
  const loadingInitial = (state === 'loading' || state === 'idle') && !serverId;
  const refreshing = state === 'loading' && Boolean(serverId);

  const activeStep = !selectedWorkspace ? 1 : !selectedRunner ? 2 : !selectedAccount ? 3 : !selectedModel ? 4 : 0;

  async function runPreflight() {
    if (!canPreflight || !selectedWorkspace || !selectedRunner || !selectedAccount || !selectedModel) return;
    const sequence = ++requestSeq.current;
    setPreflightLoading(true);
    setPreflightError('');
    const selector: RemoteTargetQuery = {
      serverId,
      workspaceId: selectedWorkspace.id,
      ...(selectedWorkspace.binding ? { workspaceBinding: selectedWorkspace.binding } : {}),
      ...(selectedWorkspace.connectionId ? { connectionId: selectedWorkspace.connectionId } : {}),
      harness: selectedRunner.id,
      provider: selectedAccount.provider,
      accountRef: selectedAccount.accountRef,
      model: selectedModel.catalogModelId,
    };
    try {
      const response = await remoteTargetsAPI.preflight(selector);
      if (sequence !== requestSeq.current) return;
      const target = response.resolution?.target;
      const staticReport = response.resolution?.preflight;
      const expectedTransport = selectedWorkspace.transport || 'ssh';
      if (
        !target || !staticReport
        || target.serverId !== serverId
        || target.workspaceId !== selectedWorkspace.id
        || (target.transport || 'ssh') !== expectedTransport
        || target.harness !== selectedRunner.id
        || target.provider !== selectedAccount.provider
        || target.accountRef !== selectedAccount.accountRef
        || target.catalogModelId !== selectedModel.catalogModelId
        || (selectedWorkspace.binding && target.workspaceBinding !== selectedWorkspace.binding)
      ) {
        throw new Error('Server 返回的目标与当前选择不一致');
      }
      setResolved({ target, report: livePreflightReport(target.transport || 'ssh', staticReport) });
    } catch (preflightFailure) {
      if (sequence !== requestSeq.current) return;
      setResolved(null);
      setPreflightError(errorMessage(preflightFailure));
    } finally {
      if (sequence === requestSeq.current) setPreflightLoading(false);
    }
  }

  async function copySelectedCommand() {
    if (!resolved) return;
    const target = resolved.target;
    const parts = ['aih', 'remote', 'target', 'doctor'];
    parts.push('--workspace', shellQuote(target.workspaceId));
    if (target.workspaceBinding) parts.push('--workspace-binding', shellQuote(target.workspaceBinding));
    if (target.connectionId) parts.push('--connection', shellQuote(target.connectionId));
    parts.push(
      '--harness', shellQuote(target.harness),
      '--provider', shellQuote(target.provider),
      '--account', shellQuote(target.accountRef),
      '--model', shellQuote(target.catalogModelId)
    );
    try {
      await navigator.clipboard.writeText(parts.join(' '));
      message.success('已复制 CLI 预检命令');
    } catch {
      message.error('复制失败，请检查剪贴板权限');
    }
  }

  const connectorWorkspace = resolved
    ? allWorkspaces.find((item) => item.id === resolved.target.workspaceId) || null
    : null;
  const connectorAgentSupported = Boolean(resolved && CONNECTOR_AGENTS.includes(resolved.target.harness));
  const canOpenConnectorTerminal = Boolean(
    resolved
    && resolved.target.transport === 'connector'
    && connectorWorkspace?.connectorId
    && connectorAgentSupported
    && resolved.report.ready
    && !openingTarget
  );

  async function openSelectedConnectorAgent() {
    if (!resolved || !canOpenConnectorTerminal || !connectorWorkspace?.connectorId) return;
    const target = resolved.target;
    const agent = target.harness as 'codex' | 'claude' | 'codebuddy' | 'codebuddycn';
    setOpeningTarget(true);
    try {
      const result = await workspaceConnectorsAPI.openAgentTerminal(connectorWorkspace.id, agent, {
        account: target.accountRef,
        model: target.catalogModelId,
        connectorId: connectorWorkspace.connectorId,
        serverId: target.serverId,
        scope,
      });
      if (
        !result.ok || !result.sessionKey
        || result.workspaceId !== connectorWorkspace.id
        || result.connectorId !== connectorWorkspace.connectorId
        || result.agent !== agent
        || result.account !== target.accountRef
        || result.model !== target.catalogModelId
      ) {
        throw new Error('Server 返回的终端与所选执行目标不一致');
      }
      manager.openTab({
        sessionKey: result.sessionKey,
        serverId: manager.serverId,
        label: result.label || `${connectorWorkspace.label} · ${agent}`,
        cwd: result.rootLabel || connectorWorkspace.rootLabel || '',
        kind: 'shell',
      });
      if (manager.minimized) manager.setMinimized(false);
    } catch (openError) {
      const source = openError as { response?: { data?: { message?: string; error?: string } }; message?: string } | null;
      message.error(`打开 AI 终端失败：${source?.response?.data?.message || source?.response?.data?.error || source?.message || '未知错误'}`);
    } finally {
      setOpeningTarget(false);
    }
  }

  const workspaceHint = selectedWorkspace
    ? (selectedWorkspace.transport === 'connector'
      ? `本地目录：${selectedWorkspace.rootLabel || '未上报'}`
      : `SSH 目录：${selectedWorkspace.remoteRoot || '未配置'}`)
    : '选择要执行任务的目录';
  const harnessHint = selectedRunner
    ? (selectedRunner.supportsRemoteTools
      ? (selectedRunner.provider ? `限定供应商：${selectedRunner.provider}` : '跨供应商，可搭配任意有效账号')
      : '该 Harness 没有可用的远程工具通道')
    : '选择执行 Agent / Harness';
  const accountHint = selectedAccount
    ? `${selectedAccount.provider}${selectedAccount.enabled ? '' : ' · 已禁用'} · ${selectedAccount.effectiveModels} 个有效模型`
    : (harnessSelection ? '选择执行账号' : '请先选择 Harness');
  const modelHint = selectedModel
    ? (selectedModel.cliModelName && selectedModel.cliModelName !== selectedModel.catalogModelId
      ? `CLI 映射：${selectedModel.cliModelName}`
      : `共 ${models.length} 个有效模型可选`)
    : (accountSelection ? `共 ${models.length} 个有效模型可选` : '请先选择账号');

  return (
    <section
      className="remote-targets aih-refresh-surface"
      data-refreshing={refreshing ? 'true' : undefined}
      aria-label="远程执行目标"
    >
      <div className="remote-targets-shell hud-panel hud-panel--sm">
        <header className="remote-targets-header">
          <div className="remote-targets-heading">
            <span className="remote-targets-heading-icon" aria-hidden="true"><DeploymentUnitOutlined /></span>
            <div className="remote-targets-heading-copy">
              <div className="remote-targets-title">
                <strong>执行目标预检</strong>
                <Tooltip
                  title={(
                    <div className="remote-targets-help-tooltip">
                      <strong>什么是执行目标？</strong>
                      <p>将「工作区目录 → Harness → 账号 → 模型」组合为一个可执行目标，点击预检后执行实时连通性、账号健康与工具能力探测。</p>
                    </div>
                  )}
                >
                  <InfoCircleOutlined className="remote-targets-info" aria-label="执行目标说明" />
                </Tooltip>
                {serverId ? (
                  <Tooltip title={`当前 Server ID：${serverId}`}>
                    <span className="remote-target-server-chip">
                      <CloudServerOutlined /> {shortServerId(serverId)}
                    </span>
                  </Tooltip>
                ) : null}
              </div>
              <p className="remote-targets-subtitle">按顺序选定四要素，实时验证连通性、凭据与模型可用性。</p>
            </div>
          </div>

          <div className="remote-targets-header-right">
            {!loadingInitial ? (
              <div className="remote-targets-metrics" aria-label="目录统计">
                <span className="remote-target-metric">工作区 <b>{workspaces.length}</b></span>
                <span className="remote-target-metric">Harness <b>{runners.length}</b></span>
                <span className="remote-target-metric">账号 <b>{allAccounts.length}</b></span>
                <span className="remote-target-metric">模型 <b>{effectiveModelTotal}</b></span>
              </div>
            ) : null}
            <Button
              icon={<ReloadOutlined />}
              loading={state === 'loading'}
              onClick={refreshDirectory}
            >
              刷新
            </Button>
          </div>
        </header>

        {state === 'error' ? (
          <div className="remote-targets-inline-status" data-status="blocked" role="status">
            <ExclamationCircleOutlined aria-hidden="true" />
            <span>{error}</span>
            <Button type="link" size="small" onClick={refreshDirectory}>重试</Button>
          </div>
        ) : null}

        {loadingInitial ? (
          <div className="remote-target-selector-grid remote-target-selector--skeleton" aria-hidden="true">
            {[0, 1, 2, 3].map((item) => (
              <div className="remote-target-step-card" key={item}>
                <span className="remote-targets-skeleton-line remote-targets-skeleton-line--short" />
                <span className="remote-targets-skeleton-line" />
              </div>
            ))}
          </div>
        ) : null}

        {!loadingInitial && state !== 'error' && !hasAnyInventoryFacts ? (
          <div className="remote-targets-empty">
            <span className="remote-targets-empty-icon" aria-hidden="true"><DeploymentUnitOutlined /></span>
            <div className="remote-targets-empty-copy">
              <strong>当前没有可选择的执行目标</strong>
              <span>请至少配置一个工作区、Harness、账号及其有效模型；本地目录可通过 <code>aih workspace connect</code> 登记。</span>
            </div>
          </div>
        ) : null}

        {!loadingInitial && state !== 'error' && hasAnyInventoryFacts ? (
          <>
            <div className="remote-target-selector-grid">
              <div
                className={`remote-target-step-card ${selectedWorkspace ? 'is-done' : ''} ${activeStep === 1 ? 'is-active' : ''}`}
              >
                <label className="remote-target-field-label" htmlFor="remote-target-workspace">
                  <span className="remote-target-step-index">
                    {selectedWorkspace ? <CheckCircleOutlined /> : '01'}
                  </span>
                  <span>工作区目录</span>
                </label>
                <Select
                  id="remote-target-workspace"
                  className="remote-target-select"
                  value={workspaceSelection || undefined}
                  placeholder="选择 SSH 或本地工作区"
                  allowClear
                  showSearch
                  optionFilterProp="label"
                  options={workspaces.map((item) => ({
                    value: item.id,
                    label: `${item.label} · ${workspaceKindLabel(item)}`,
                  }))}
                  onChange={handleWorkspaceChange}
                />
                <span className="remote-target-field-hint" title={workspaceHint}>{workspaceHint}</span>
              </div>

              <div
                className={`remote-target-step-card ${selectedRunner ? 'is-done' : ''} ${activeStep === 2 ? 'is-active' : ''}`}
              >
                <label className="remote-target-field-label" htmlFor="remote-target-harness">
                  <span className="remote-target-step-index">
                    {selectedRunner ? <CheckCircleOutlined /> : '02'}
                  </span>
                  <span>Harness / Agent</span>
                </label>
                <Select
                  id="remote-target-harness"
                  className="remote-target-select"
                  value={harnessSelection || undefined}
                  placeholder="选择执行 Agent"
                  allowClear
                  showSearch
                  optionFilterProp="label"
                  options={runners.map((item) => ({
                    value: item.id,
                    label: `${item.id}${item.provider ? '' : ' · 跨 Provider'}${item.supportsRemoteTools ? '' : ' · 无远程工具'}${item.status && item.status !== 'available' ? ` · ${item.status === 'declared' ? '未检测到' : item.status}` : ''}`,
                  }))}
                  onChange={handleHarnessChange}
                />
                <span className="remote-target-field-hint" title={harnessHint}>{harnessHint}</span>
              </div>

              <div
                className={`remote-target-step-card ${selectedAccount ? 'is-done' : ''} ${activeStep === 3 ? 'is-active' : ''} ${!harnessSelection ? 'is-locked' : ''}`}
              >
                <label className="remote-target-field-label" htmlFor="remote-target-account">
                  <span className="remote-target-step-index">
                    {selectedAccount ? <CheckCircleOutlined /> : '03'}
                  </span>
                  <span>账号</span>
                </label>
                <Select
                  id="remote-target-account"
                  className="remote-target-select"
                  value={accountSelection || undefined}
                  placeholder={harnessSelection ? '选择账号' : '先完成步骤 02'}
                  allowClear
                  showSearch
                  disabled={!harnessSelection}
                  optionFilterProp="label"
                  notFoundContent={harnessSelection ? '该 Harness 没有匹配的账号' : '请先选择 Harness'}
                  options={accounts.map((item) => ({
                    value: item.accountRef,
                    label: `${item.accountRef} · ${item.provider}${item.enabled ? '' : ' · 已禁用'}${item.credentialKnown ? '' : ' · 缺凭据'} · ${item.effectiveModels} 模型`,
                  }))}
                  onChange={handleAccountChange}
                />
                <span className="remote-target-field-hint" title={accountHint}>{accountHint}</span>
              </div>

              <div
                className={`remote-target-step-card ${selectedModel ? 'is-done' : ''} ${activeStep === 4 ? 'is-active' : ''} ${!accountSelection ? 'is-locked' : ''}`}
              >
                <label className="remote-target-field-label" htmlFor="remote-target-model">
                  <span className="remote-target-step-index">
                    {selectedModel ? <CheckCircleOutlined /> : '04'}
                  </span>
                  <span>模型</span>
                </label>
                <Select
                  id="remote-target-model"
                  className="remote-target-select"
                  value={modelSelection || undefined}
                  placeholder={accountSelection ? '搜索并选择模型' : '先完成步骤 03'}
                  allowClear
                  showSearch
                  disabled={!accountSelection}
                  optionFilterProp="label"
                  notFoundContent={accountSelection ? '该账号没有有效模型' : '请先选择账号'}
                  options={models.map((item) => ({
                    value: item.catalogModelId,
                    label: `${modelLabel(item)}${item.catalogAvailable ? '' : ' · 目录不可用'}`,
                  }))}
                  onChange={handleModelChange}
                />
                <span className="remote-target-field-hint" title={modelHint}>{modelHint}</span>
              </div>
            </div>

            <footer className="remote-target-selector-footer">
              <div className="remote-target-selection-summary">
                {allSelected ? (
                  <span className="remote-target-summary-ready">
                    {selectedWorkspace?.label} → {selectedRunner?.id} → {selectedAccount?.accountRef} → {selectedModel ? modelLabel(selectedModel) : ''}
                  </span>
                ) : (
                  <span>
                    {hiddenRevokedCount > 0 ? `已隐藏 ${hiddenRevokedCount} 个已撤销本地工作区 · ` : ''}
                    选齐四项即可开始实时预检
                  </span>
                )}
              </div>
              <div className="remote-target-selector-buttons">
                <Button onClick={clearSelection} disabled={!hasSelection || preflightLoading}>
                  清空选择
                </Button>
                <Button
                  type="primary"
                  icon={<DeploymentUnitOutlined />}
                  loading={preflightLoading}
                  disabled={!canPreflight}
                  onClick={() => void runPreflight()}
                >
                  {resolved ? '重新预检' : '预检目标'}
                </Button>
              </div>
            </footer>
          </>
        ) : null}
      </div>

      {preflightError ? (
        <div className="remote-targets-inline-status" data-status="blocked" role="status">
          <ExclamationCircleOutlined aria-hidden="true" />
          <span>{preflightError}</span>
        </div>
      ) : null}

      {resolved ? (
        <div ref={detailRef} className="remote-target-detail hud-panel hud-panel--sm aih-panel-enter" aria-live="polite">
          <div className="remote-target-detail-head">
            <div className="remote-target-detail-title">
              <span className="remote-target-detail-kicker">预检结果</span>
              <strong>{connectorWorkspace?.label || selectedWorkspace?.label || resolved.target.workspaceId}</strong>
              <span className="remote-target-detail-summary" data-status={preflightStatus(resolved.report)}>
                {statusLabel(preflightStatus(resolved.report))}
              </span>
            </div>
            <div className="remote-target-detail-actions">
              <Button size="small" type="text" icon={<CopyOutlined />} onClick={() => void copySelectedCommand()}>
                复制 CLI 命令
              </Button>
              <Button size="small" type="text" icon={<ReloadOutlined />} onClick={() => void runPreflight()} loading={preflightLoading}>
                重新预检
              </Button>
              {resolved.target.transport === 'connector' && connectorAgentSupported ? (
                <Button
                  size="small"
                  type="primary"
                  icon={<CodeOutlined />}
                  loading={openingTarget}
                  disabled={!canOpenConnectorTerminal}
                  onClick={() => void openSelectedConnectorAgent()}
                >
                  打开 AI 终端
                </Button>
              ) : null}
            </div>
          </div>

          <div className="remote-target-detail-verdict" data-status={preflightStatus(resolved.report)}>
            <strong>{statusLabel(preflightStatus(resolved.report))}</strong>
            <span>{statusDescription(preflightStatus(resolved.report))}</span>
          </div>

          <div className="remote-target-detail-grid">
            <div className="remote-target-detail-field">
              <em>工作区</em>
              <strong title={resolved.target.workspaceRoot || resolved.target.rootLabel || resolved.target.workspaceId}>
                {connectorWorkspace?.label || selectedWorkspace?.label || resolved.target.workspaceId}
              </strong>
            </div>
            <div className="remote-target-detail-field">
              <em>Harness / Agent</em>
              <strong>{resolved.target.harness}</strong>
            </div>
            <div className="remote-target-detail-field">
              <em>账号</em>
              <strong title={resolved.target.accountRef}>{resolved.target.accountRef}</strong>
            </div>
            <div className="remote-target-detail-field">
              <em>模型</em>
              <strong title={resolved.target.catalogModelId}>
                {resolved.target.cliModelName && resolved.target.cliModelName !== resolved.target.catalogModelId
                  ? `${resolved.target.catalogModelId} → ${resolved.target.cliModelName}`
                  : resolved.target.catalogModelId}
              </strong>
            </div>
          </div>

          <PreflightStages report={resolved.report} />
        </div>
      ) : null}
    </section>
  );
}
