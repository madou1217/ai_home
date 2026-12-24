import { useEffect, useMemo, useState, useSyncExternalStore } from 'react';
import { Button, Input, Select, Switch, Tooltip } from 'antd';
import {
  CheckCircleOutlined,
  CloudServerOutlined,
  DeploymentUnitOutlined,
  ExclamationCircleOutlined,
  LeftOutlined,
  ReloadOutlined,
  RightOutlined,
  SearchOutlined,
  StopOutlined
} from '@ant-design/icons';
import { remoteTargetsAPI } from '@/services/api';
import { resolveActiveTransportTarget, subscribeTransportTargetChange } from '@/services/webui-auth-transport';
import { useTargetPreflight } from './use-target-preflight';
import type {
  RemotePreflightReport,
  RemoteTargetCandidate,
  RemoteTargetInventory,
  RemoteTargetQuery,
  RemoteTargetStageStatus
} from './remote-targets-model';
import {
  modelLabel,
  preflightStatus,
  stageLabel,
  stageStatusLabel,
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
    <ul className="remote-target-preflight" aria-label="远程目标预检阶段">
      {report.stages.map((stage) => (
        <li key={stage.name} className="remote-target-stage" data-status={stage.status}>
          <span className="remote-target-stage-icon" aria-hidden="true">{stageIcon(stage.status)}</span>
          <span className="remote-target-stage-name">{stageLabel(stage.name)}</span>
          {isLiveStage(stage.name) ? <span className="remote-target-chip">live</span> : null}
          <span className="remote-target-stage-status">{stageStatusLabel(stage.status)}</span>
          {stage.detail ? (
            <span className="remote-target-stage-detail" title={stage.detail}>{stage.detail}</span>
          ) : null}
        </li>
      ))}
    </ul>
  );
}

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
  useEffect(() => {
    if (moved) retryPreflight();
  }, [moved, retryPreflight]);

  function refreshDirectory() {
    preflight.retry();
    setRefresh((value) => value + 1);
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
            </div>
            <div className="remote-targets-origin">
              <CloudServerOutlined aria-hidden="true" />
              <span>{serverId ? `Server ${serverId}` : '当前 Server'}</span>
              <span className="remote-targets-origin-note">候选来自当前 Server 的工作区、Harness、账号与模型目录</span>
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
            const status = preflightStatus(candidate.preflight);
            const selected = selection?.id === candidate.id && !moved;
            return (
              <li
                key={candidate.id}
                className="remote-target-card hud-panel hud-panel--sm"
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
                  <span className="remote-target-status" data-status={status}>{statusLabel(status)}</span>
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
                <div className="remote-target-card-footer">
                  <code className="remote-target-card-id" title={candidate.id}>{candidate.id}</code>
                  <Tooltip title="执行实时连通性与账号健康预检">
                    <Button
                      size="small"
                      icon={<DeploymentUnitOutlined />}
                      loading={preflight.loading && preflight.selected?.id === candidate.id}
                      onClick={() => preflight.choose(candidate)}
                    >
                      选择并预检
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

      {preflight.selected ? (
        <div className="remote-target-detail hud-panel hud-panel--sm" aria-live="polite">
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
              <Button size="small" type="text" onClick={preflight.retry} loading={preflight.loading}>重新预检</Button>
              <Button size="small" type="text" onClick={() => preflight.choose(null)}>清除选择</Button>
            </span>
          </div>
          <div className="remote-target-detail-meta">
            <span className="remote-target-chip">{preflight.selected.selector.harness}</span>
            <span className="remote-target-chip">{preflight.selected.selector.model}</span>
            <code title={preflight.selected.selector.workspaceId}>{preflight.selected.selector.workspaceId}</code>
            <code title={preflight.selected.selector.accountRef}>{preflight.selected.selector.accountRef}</code>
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
    </section>
  );
}
