import { useEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react';
import { Button, Input, Select, Switch, Tooltip, message } from 'antd';
import {
  CheckCircleOutlined,
  CloudServerOutlined,
  CodeOutlined,
  CopyOutlined,
  DeploymentUnitOutlined,
  ExclamationCircleOutlined,
  InfoCircleOutlined,
  LeftOutlined,
  ReloadOutlined,
  RightOutlined,
  SearchOutlined,
  StopOutlined
} from '@ant-design/icons';
import { remoteTargetsAPI, workspaceConnectorsAPI } from '@/services/api';
import { useWebTerminalManager } from '@/features/web-terminal/web-terminal-context';
import { resolveActiveTransportTarget, subscribeTransportTargetChange } from '@/services/webui-auth-transport';
import { useTargetPreflight } from './use-target-preflight';
import type {
  RemotePreflightReport,
  RemoteTargetCandidate,
  RemoteTargetInventory,
  RemoteTargetOverallStatus,
  RemoteTargetQuery,
  RemoteTargetStageStatus
} from './remote-targets-model';
import {
  modelLabel,
  preflightStatus,
  stageLabel,
  stageReasonLabel,
  stageStatusDescription,
  stageStatusLabel,
  statusDescription,
  statusLabel,
  workspaceLocation
} from './remote-targets-model';
import './remote-targets.css';

type PanelState = 'idle' | 'loading' | 'ready' | 'error';

const PAGE_LIMIT = 50;

interface RemoteTargetPanelProps {
  workspaceId?: string;
}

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

function PreflightStages({ report }: { report: RemotePreflightReport }) {
  return (
    <div className="remote-target-preflight-wrap">
      <div className="remote-target-preflight-head">
        <span className="remote-target-preflight-title">预检阶段</span>
        <span className="remote-target-preflight-note">静态检查来自 Server 能力目录；live 标记来自点击后的实时探测</span>
      </div>
      <ul className="remote-target-preflight" aria-label="远程目标预检阶段">
        {report.stages.map((stage) => {
          const reason = stageReasonLabel(stage);
          return (
            <li
              key={stage.name}
              className="remote-target-stage"
              data-status={stage.status}
              title={stage.detail ? `${stageStatusDescription(stage.status)}\n${reason}\n原始信息：${stage.detail}` : stageStatusDescription(stage.status)}
            >
              <span className="remote-target-stage-icon" aria-hidden="true">{stageIcon(stage.status)}</span>
              <span className="remote-target-stage-name">{stageLabel(stage.name)}</span>
              {isLiveStage(stage.name) ? (
                <Tooltip title="实时探测阶段：来自点击「选择并预检 / 重新预检」后的 Server 实时检查">
                  <span className="remote-target-chip">live</span>
                </Tooltip>
              ) : null}
              <span className="remote-target-stage-status">{stageStatusLabel(stage.status)}</span>
              <span className="remote-target-stage-detail">{reason}</span>
            </li>
          );
        })}
      </ul>
    </div>
  );
}

const STATUS_ORDER: RemoteTargetOverallStatus[] = ['ok', 'blocked', 'unsupported', 'unknown'];

const EMPTY_INVENTORY: RemoteTargetInventory = {
  workspaceCount: 0,
  runnerCount: 0,
  accountCount: 0,
  modelCount: 0,
  workspaces: [],
  runners: [],
  accounts: [],
  models: []
};

function activeScope() {
  return resolveActiveTransportTarget().scopeKey;
}

export default function RemoteTargetPanel({ workspaceId }: RemoteTargetPanelProps = {}) {
  const scope = useSyncExternalStore(subscribeTransportTargetChange, activeScope, activeScope);
  return <TargetDirectory key={JSON.stringify([scope, workspaceId])} scope={scope} workspaceId={workspaceId} />;
}

function TargetDirectory({ scope, workspaceId }: RemoteTargetPanelProps & { scope: string }) {
  const [candidates, setCandidates] = useState<RemoteTargetCandidate[]>([]);
  const [totalCandidates, setTotalCandidates] = useState(0);
  const [truncated, setTruncated] = useState(false);
  const [offset, setOffset] = useState(0);
  const [readyOnly, setReadyOnly] = useState(false);
  const [harnessFilter, setHarnessFilter] = useState('');
  const [searchText, setSearchText] = useState('');
  const [serverId, setServerId] = useState('');
  const [inventory, setInventory] = useState<RemoteTargetInventory>(EMPTY_INVENTORY);
  const [state, setState] = useState<PanelState>('idle');
  const [error, setError] = useState('');
  const [refresh, setRefresh] = useState(0);
  const [search, setSearch] = useState('');
  const [loadedSearch, setLoadedSearch] = useState('');
  const [openingTarget, setOpeningTarget] = useState(false);
  const detailRef = useRef<HTMLDivElement | null>(null);
  const manager = useWebTerminalManager();
  const preflight = useTargetPreflight(scope, serverId, workspaceId);

  useEffect(() => {
    const next = searchText.trim();
    if (next === search) return undefined;
    const timer = window.setTimeout(() => {
      setOffset(0);
      setSearch(next);
    }, 200);
    return () => window.clearTimeout(timer);
  }, [searchText, search]);

  useEffect(() => {
    const controller = new AbortController();
    const query: RemoteTargetQuery = {
      limit: PAGE_LIMIT, offset, readyOnly, search: search || undefined,
      workspaceId, harness: harnessFilter || undefined, signal: controller.signal
    };
    setState('loading');
    setError('');
    remoteTargetsAPI.list(query).then((response) => {
      if (controller.signal.aborted) return;
      const nextCandidates = response.candidates || [];
      if (!response.serverId?.trim() || nextCandidates.some((item) => item.serverId !== response.serverId)) {
        throw new Error('目标目录的 Server 身份缺失或不一致');
      }
      const total = response.totalCandidates ?? offset + nextCandidates.length;
      if (typeof response.totalCandidates === 'number' && offset > 0 && offset >= total) {
        setOffset(Math.floor(Math.max(0, total - 1) / PAGE_LIMIT) * PAGE_LIMIT);
        return;
      }
      setCandidates(nextCandidates);
      setTotalCandidates(total);
      setTruncated(Boolean(response.truncated));
      setServerId(response.serverId);
      setInventory(response.inventory || EMPTY_INVENTORY);
      setLoadedSearch(search);
      setState('ready');
    }).catch((loadError) => {
      if (controller.signal.aborted) return;
      setCandidates([]);
      setTotalCandidates(0);
      setTruncated(false);
      setInventory(EMPTY_INVENTORY);
      setError(errorMessage(loadError));
      setState('error');
    });
    return () => controller.abort();
  }, [workspaceId, harnessFilter, offset, readyOnly, search, refresh]);

  const harnessOptions = useMemo(() => {
    const runners = Array.isArray(inventory.runners) ? inventory.runners : [];
    return [
      { value: '', label: '全部 Harness' },
      ...runners.map((runner) => ({
        value: runner.id,
        label: runner.supportsRemoteTools ? `${runner.id}` : `${runner.id} (无工具通道)`
      }))
    ];
  }, [inventory.runners]);

  const hasPrev = offset > 0;
  const hasNext = truncated || offset + candidates.length < totalCandidates;
  const pageStart = totalCandidates === 0 ? 0 : offset + 1;
  const pageEnd = offset + candidates.length;
  const showResults = state === 'ready' && loadedSearch === searchText.trim();
  const statusCounts: Record<RemoteTargetOverallStatus, number> = { ok: 0, blocked: 0, unsupported: 0, unknown: 0 };
  for (const candidate of candidates) {
    statusCounts[preflightStatus(candidate.preflight)] += 1;
  }
  const selection = preflight.selected;
  const visibleSelection = selection && candidates.find((item) => item.id === selection.id);
  const location = visibleSelection?.workspace;
  const moved = Boolean(location && selection && (
    location.binding !== selection.selector.workspaceBinding || (location.connectionId || undefined) !== selection.selector.connectionId ||
    (location.transport || 'ssh') !== selection.transport || (location.remoteRoot || '') !== selection.workspaceRoot
  ));
  const report = moved ? undefined : preflight.report;
  const selectionError = moved ? '工作区位置已变更，请重新选择执行目标' : preflight.error;
  const retryPreflight = preflight.retry;
  const selectedAgent = preflight.selected?.selector.harness || '';
  const selectedConnector = Boolean(
    visibleSelection
    && visibleSelection.workspace.transport === 'connector'
    && visibleSelection.workspace.connectorId
  );
  const connectorAgentSupported = ['codex', 'claude', 'codebuddy', 'codebuddycn'].includes(selectedAgent);
  const canOpenConnectorTerminal = Boolean(selectedConnector && connectorAgentSupported && report?.ready && !openingTarget);
  const connectorActionTip = !visibleSelection
    ? '当前候选不在本页结果中，请调整筛选或刷新'
    : !selectedConnector
      ? 'SSH 工作区的 AI 终端入口在「项目工作空间」或 Work'
      : !connectorAgentSupported
        ? '该 Harness 暂不支持从执行目标直接打开 AI 终端'
        : !report?.ready
          ? '目标尚未通过全部预检，无法打开 AI 终端'
          : '按所选工作区、Agent、账号与模型打开 AI 终端';
  useEffect(() => {
    if (moved) retryPreflight();
  }, [moved, retryPreflight]);
  useEffect(() => {
    if (!preflight.selected) return;
    detailRef.current?.scrollIntoView({ behavior: 'smooth', block: 'nearest' });
  }, [preflight.selected?.id]);

  function refreshDirectory() {
    preflight.retry();
    setRefresh((value) => value + 1);
  }

  async function copySelectedCommand() {
    if (!preflight.selected) return;
    const selector = preflight.selected.selector;
    const quote = (value: string) => /^[A-Za-z0-9_./:@-]+$/.test(value) ? value : `'${value.replace(/'/g, `'\\''`)}'`;
    const parts = ['aih', 'remote', 'target', 'doctor'];
    parts.push('--workspace', quote(selector.workspaceId));
    if (selector.workspaceBinding) parts.push('--workspace-binding', quote(selector.workspaceBinding));
    if (selector.connectionId) parts.push('--connection', quote(selector.connectionId));
    parts.push(
      '--harness', quote(selector.harness),
      '--provider', quote(selector.provider),
      '--account', quote(selector.accountRef),
      '--model', quote(selector.model)
    );
    try {
      await navigator.clipboard.writeText(parts.join(' '));
      message.success('已复制 CLI 预检命令');
    } catch {
      message.error('复制失败，请检查剪贴板权限');
    }
  }

  async function openSelectedConnectorAgent() {
    if (!preflight.selected || !visibleSelection || !canOpenConnectorTerminal) return;
    const workspace = visibleSelection.workspace;
    if (workspace.transport !== 'connector' || !workspace.connectorId) return;
    const agent = preflight.selected.selector.harness as 'codex' | 'claude' | 'codebuddy' | 'codebuddycn';
    const selector = preflight.selected.selector;
    setOpeningTarget(true);
    try {
      const result = await workspaceConnectorsAPI.openAgentTerminal(workspace.id, agent, {
        account: selector.accountRef,
        model: selector.model,
        connectorId: workspace.connectorId,
        serverId: selector.serverId,
        scope
      });
      if (
        !result.ok || !result.sessionKey
        || result.workspaceId !== workspace.id
        || result.connectorId !== workspace.connectorId
        || result.agent !== agent
        || result.account !== selector.accountRef
        || result.model !== selector.model
      ) {
        throw new Error('Server 返回的终端与所选执行目标不一致');
      }
      manager.openTab({
        sessionKey: result.sessionKey,
        serverId: manager.serverId,
        label: result.label || `${workspace.label} · ${agent}`,
        cwd: result.rootLabel || workspace.rootLabel || '',
        kind: 'shell'
      });
      if (manager.minimized) manager.setMinimized(false);
    } catch (openError) {
      const source = openError as { response?: { data?: { message?: string; error?: string } }; message?: string } | null;
      message.error(`打开 AI 终端失败：${source?.response?.data?.message || source?.response?.data?.error || source?.message || '未知错误'}`);
    } finally {
      setOpeningTarget(false);
    }
  }

  return (
    <section className="remote-targets" aria-label="远程执行目标">
      <div className="remote-targets-toolbar">
        <div className="remote-targets-heading">
          <span className="remote-targets-heading-icon" aria-hidden="true"><DeploymentUnitOutlined /></span>
          <div className="remote-targets-heading-copy">
            <div className="remote-targets-title">
              <span>执行目标</span>
              <span className="remote-targets-count">
                {totalCandidates > candidates.length ? `${candidates.length}/${totalCandidates}` : totalCandidates}
              </span>
              <Tooltip
                title={(
                  <div className="remote-targets-help-tooltip">
                    <strong>执行目标是什么？</strong>
                    <p>把「工作区目录 × Harness（Agent）× 账号 × 模型」组合成一个可远程执行的目标。</p>
                    <p>列表展示静态预检结果；点击「选择并预检」会真实检查 SSH / Connector 连通性、账号状态与工具能力。</p>
                    <p>预检就绪后：本地工作区（connector）可直接打开 AI 终端；也可复制 CLI 命令在终端复现同一目标。</p>
                  </div>
                )}
              >
                <InfoCircleOutlined className="remote-targets-info" aria-label="执行目标说明" />
              </Tooltip>
            </div>
            <div className="remote-targets-origin">
              <CloudServerOutlined aria-hidden="true" />
              <span>{serverId ? `Server ${serverId}` : '当前 Server'}</span>
              <span className="remote-targets-origin-note">工作区目录 × Harness（Agent）× 账号 × 模型 → 可执行候选；选择后做真实连通性与账号健康预检</span>
            </div>
          </div>
        </div>
        <Button
          size="small"
          icon={<ReloadOutlined />}
          loading={state === 'loading'}
          onClick={refreshDirectory}
        >
          刷新
        </Button>
      </div>

      <div className="remote-targets-filters">
        <Input
          size="small"
          allowClear
          prefix={<SearchOutlined />}
          aria-label="搜索远程目标"
          placeholder="搜索模型 / 账号 / 工作区"
          value={searchText}
          onChange={(event) => setSearchText(event.target.value)}
        />
        <Select
          size="small"
          aria-label="按 Harness 筛选"
          value={harnessFilter}
          options={harnessOptions}
          onChange={(value: string) => {
            setHarnessFilter(value);
            setOffset(0);
          }}
        />
        <label className="remote-targets-toggle">
          <Switch
            size="small"
            checked={readyOnly}
            onChange={(checked) => {
              setReadyOnly(checked);
              setOffset(0);
            }}
          />
          <span>仅就绪</span>
        </label>
      </div>

      {showResults && candidates.length > 0 ? (
        <div className="remote-targets-legend" aria-label="状态说明">
          {STATUS_ORDER.map((status) => (
            <Tooltip key={status} title={statusDescription(status)}>
              <span className="remote-targets-legend-item" data-status={status}>
                <span className="remote-targets-legend-dot" aria-hidden="true" />
                <span>{statusLabel(status)}</span>
                <em>{statusCounts[status]}</em>
              </span>
            </Tooltip>
          ))}
          <span className="remote-targets-legend-note">悬停查看状态含义 · 状态由所有预检阶段共同决定</span>
        </div>
      ) : null}

      {preflight.selected ? (
        <div ref={detailRef} className="remote-target-detail hud-panel hud-panel--sm" aria-live="polite">
          <div className="remote-target-detail-head">
            <div className="remote-target-detail-title">
              <span className="remote-target-detail-kicker">当前目标</span>
              <strong>{visibleSelection?.workspace.label || preflight.selected.id}</strong>
              {report ? (
                <span className="remote-target-detail-summary" data-status={preflightStatus(report)}>
                  {statusLabel(preflightStatus(report))}
                </span>
              ) : null}
            </div>
            <span className="remote-target-detail-actions">
              <Tooltip title="复制可在 CLI 复现同一目标的 aih remote target doctor 命令">
                <Button size="small" type="text" icon={<CopyOutlined />} onClick={() => void copySelectedCommand()}>
                  复制 CLI 命令
                </Button>
              </Tooltip>
              <Button size="small" type="text" icon={<ReloadOutlined />} onClick={preflight.retry} loading={preflight.loading}>
                重新预检
              </Button>
              <Button size="small" type="text" onClick={() => preflight.choose(null)}>清除选择</Button>
            </span>
          </div>
          {report ? (
            <div className="remote-target-detail-verdict" data-status={preflightStatus(report)}>
              <strong>{statusLabel(preflightStatus(report))}</strong>
              <span>{statusDescription(preflightStatus(report))}</span>
            </div>
          ) : (
            <div className="remote-target-detail-verdict" data-status="unknown">
              <strong>{preflight.loading ? '预检中' : '尚未完成预检'}</strong>
              <span>{preflight.loading ? '正在执行实时连通性与账号健康检查…' : '正在等待预检结果，请稍候或点击「重新预检」。'}</span>
            </div>
          )}
          <div className="remote-target-detail-grid">
            <div className="remote-target-detail-field">
              <em>工作区</em>
              <strong title={visibleSelection?.workspace.remoteRoot || visibleSelection?.workspace.rootLabel || preflight.selected.selector.workspaceId}>
                {visibleSelection?.workspace.label || preflight.selected.selector.workspaceId}
              </strong>
            </div>
            <div className="remote-target-detail-field">
              <em>Harness / Agent</em>
              <strong>{preflight.selected.selector.harness}</strong>
            </div>
            <div className="remote-target-detail-field">
              <em>账号</em>
              <strong title={preflight.selected.selector.accountRef}>{preflight.selected.selector.accountRef}</strong>
            </div>
            <div className="remote-target-detail-field">
              <em>模型</em>
              <strong title={visibleSelection ? modelLabel(visibleSelection.model) : preflight.selected.selector.model}>
                {visibleSelection ? modelLabel(visibleSelection.model) : preflight.selected.selector.model}
              </strong>
            </div>
          </div>
          <div className="remote-target-detail-summary-row">
            <span className="remote-target-detail-hint">
              {selectedConnector
                ? '该组合属于本地工作区（Connector），可直接按所选 Agent / 账号 / 模型打开 AI 终端。'
                : visibleSelection
                  ? '该组合属于 SSH 工作区；AI 终端入口在「项目工作空间」或 Work。'
                  : '当前候选不在本页结果中，请调整筛选或刷新后再操作。'}
            </span>
            <span className="remote-target-detail-actions">
              {selectedConnector ? (
                <Tooltip title={connectorActionTip}>
                  <span className="remote-target-action-tooltip">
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
                  </span>
                </Tooltip>
              ) : null}
            </span>
          </div>
          {!preflight.selected.selector.workspaceBinding ? (
            <div className="remote-target-detail-note">当前 Server 仅支持本次选择，刷新后请重新选择。</div>
          ) : null}
          {selectionError ? (
            <div className="remote-targets-inline-status" data-status="blocked" role="status">{selectionError}</div>
          ) : null}
          {report ? <PreflightStages report={report} /> : null}
        </div>
      ) : null}

      {state === 'error' ? (
        <div className="remote-targets-inline-status" data-status="blocked" role="status">
          <ExclamationCircleOutlined aria-hidden="true" />
          <span>{error}</span>
          <Button type="link" size="small" onClick={refreshDirectory}>重试</Button>
        </div>
      ) : null}

      {state === 'loading' && candidates.length === 0 ? (
        <div className="remote-targets-list" aria-hidden="true">
          {[0, 1, 2].map((item) => (
            <div className="remote-target-card remote-targets-skeleton" key={item}>
              <span className="remote-targets-skeleton-line remote-targets-skeleton-line--title" />
              <span className="remote-targets-skeleton-line" />
              <span className="remote-targets-skeleton-line remote-targets-skeleton-line--short" />
            </div>
          ))}
        </div>
      ) : null}

      {showResults && candidates.length === 0 ? (
        <div className="remote-targets-empty hud-panel hud-panel--sm">
          <span className="remote-targets-empty-icon" aria-hidden="true"><DeploymentUnitOutlined /></span>
          <div className="remote-targets-empty-copy">
            <strong>{searchText.trim() || readyOnly || harnessFilter ? '没有匹配当前筛选条件的候选' : '当前没有可执行的远程目标'}</strong>
            <span>请先确认远端账号模型目录和 Harness 能力都已登记；本地目录可用 aih workspace connect 登记。</span>
            <div className="remote-targets-empty-inventory">
              <span className="remote-target-chip">Workspace {inventory.workspaceCount}</span>
              <span className="remote-target-chip">Harness {inventory.runnerCount}</span>
              <span className="remote-target-chip">Account {inventory.accountCount}</span>
              <span className="remote-target-chip">Model {inventory.modelCount}</span>
            </div>
          </div>
        </div>
      ) : null}

      {showResults && candidates.length > 0 ? (
        <ul className="remote-targets-list">
          {candidates.map((candidate) => {
            const selected = selection?.id === candidate.id && !moved;
            const effectiveReport = selected && report ? report : candidate.preflight;
            const status = preflightStatus(effectiveReport);
            const failingStages = effectiveReport.stages.filter((stage) => stage.status !== 'ok');
            const statusTooltip = (
              <div className="remote-target-status-tooltip">
                <strong>{statusLabel(status)}</strong>
                <span>{statusDescription(status)}</span>
                {failingStages.length > 0 ? (
                  <span>
                    主要原因：{failingStages.slice(0, 3).map((stage) => `${stageLabel(stage.name)}（${stageReasonLabel(stage)}）`).join('；')}
                    {failingStages.length > 3 ? ` 等 ${failingStages.length} 项` : ''}
                  </span>
                ) : null}
              </div>
            );
            return (
              <li
                key={candidate.id}
                className="remote-target-card hud-panel hud-panel--sm hud-card-lift"
                data-selected={selected || undefined}
              >
                <div className="remote-target-card-head">
                  <span className="remote-target-card-icon" aria-hidden="true"><CloudServerOutlined /></span>
                  <div className="remote-target-card-title">
                    <strong title={candidate.workspace.label}>{candidate.workspace.label}</strong>
                    <div className="remote-target-card-chips">
                      <span className="remote-target-chip">{candidate.runner.id}</span>
                      <span className="remote-target-chip">{candidate.model.provider}</span>
                      {candidate.workspace.transport === 'connector' ? (
                        <span className="remote-target-chip">connector</span>
                      ) : null}
                    </div>
                  </div>
                  <Tooltip title={statusTooltip}>
                    <span className="remote-target-status" data-status={status}>{statusLabel(status)}</span>
                  </Tooltip>
                </div>
                <div className="remote-target-card-meta">
                  <div className="remote-target-card-meta-row">
                    <span className="remote-target-meta-label">账号</span>
                    <span className="remote-target-meta-value" title={candidate.account.accountRef}>{candidate.account.accountRef}</span>
                  </div>
                  <div className="remote-target-card-meta-row">
                    <span className="remote-target-meta-label">模型</span>
                    <span className="remote-target-meta-value" title={modelLabel(candidate.model)}>{modelLabel(candidate.model)}</span>
                  </div>
                  <div className="remote-target-card-meta-row">
                    <span className="remote-target-meta-label">位置</span>
                    <span className="remote-target-meta-value" title={workspaceLocation(candidate.workspace)}>{workspaceLocation(candidate.workspace)}</span>
                  </div>
                </div>
                <div className="remote-target-card-reasons">
                  {failingStages.length > 0 ? failingStages.slice(0, 3).map((stage, index) => (
                    <Tooltip
                      key={`${stage.name}-${index}`}
                      title={`${stageStatusDescription(stage.status)}\n${stageReasonLabel(stage)}${stage.detail ? `\n原始信息：${stage.detail}` : ''}`}
                    >
                      <span className="remote-target-reason" data-status={stage.status}>
                        <span className="remote-target-reason-dot" aria-hidden="true" />
                        <span className="remote-target-reason-status">{stageStatusLabel(stage.status)}</span>
                        <span className="remote-target-reason-name">{stageLabel(stage.name)}</span>
                      </span>
                    </Tooltip>
                  )) : (
                    <span className="remote-target-reason" data-status="ok">
                      <span className="remote-target-reason-dot" aria-hidden="true" />
                      全部 {effectiveReport.stages.length} 项预检通过
                    </span>
                  )}
                  {failingStages.length > 3 ? (
                    <span className="remote-target-reason-more">+{failingStages.length - 3} 项</span>
                  ) : null}
                </div>
                <div className="remote-target-card-footer">
                  <code className="remote-target-card-id" title={candidate.id}>{candidate.id}</code>
                  <Tooltip title={selected ? '重新执行实时连通性与账号健康预检' : '执行实时连通性与账号健康预检'}> 
                    <Button
                      size="small"
                      type={selected ? 'primary' : 'default'}
                      icon={<DeploymentUnitOutlined />}
                      loading={preflight.loading && preflight.selected?.id === candidate.id}
                      onClick={() => preflight.choose(candidate)}
                    >
                      {selected ? '已选定 · 重新预检' : '选择并预检'}
                    </Button>
                  </Tooltip>
                </div>
              </li>
            );
          })}
        </ul>
      ) : null}

      {showResults && (totalCandidates > PAGE_LIMIT || offset > 0 || truncated) ? (
        <div className="remote-targets-pager" aria-label="远程目标分页">
          <span className="remote-targets-pager-meta">
            显示 {pageStart}-{pageEnd} / {totalCandidates}
          </span>
          <span className="remote-targets-pager-actions">
            <Button
              type="text"
              size="small"
              icon={<LeftOutlined />}
              disabled={!hasPrev}
              onClick={() => setOffset((current) => Math.max(0, current - PAGE_LIMIT))}
            >
              上一页
            </Button>
            <Button
              type="text"
              size="small"
              icon={<RightOutlined />}
              disabled={!hasNext}
              onClick={() => setOffset((current) => current + PAGE_LIMIT)}
            >
              下一页
            </Button>
          </span>
        </div>
      ) : null}
    </section>
  );
}
