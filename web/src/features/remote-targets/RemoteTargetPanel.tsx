import { useCallback, useEffect, useMemo, useState } from 'react';
import { Button, Input, Select, Switch, Tooltip } from 'antd';
import {
  CheckCircleOutlined,
  CloudServerOutlined,
  DeploymentUnitOutlined,
  ExclamationCircleOutlined,
  LeftOutlined,
  ReloadOutlined,
  RightOutlined,
  StopOutlined
} from '@ant-design/icons';
import { remoteTargetsAPI } from '@/services/api';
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

function targetSelector(candidate: RemoteTargetCandidate): RemoteTargetQuery {
  return {
    serverId: candidate.serverId,
    workspaceId: candidate.workspace.id,
    connectionId: candidate.workspace.connectionId,
    harness: candidate.runner.id,
    provider: candidate.model.provider,
    accountRef: candidate.account.accountRef,
    model: candidate.model.catalogModelId
  };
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

export default function RemoteTargetPanel({ workspaceId }: RemoteTargetPanelProps = {}) {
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
  const [selectedId, setSelectedId] = useState('');
  const [selectedReport, setSelectedReport] = useState<RemotePreflightReport | null>(null);
  const [preflightLoading, setPreflightLoading] = useState(false);

  const query = useMemo<RemoteTargetQuery>(() => {
    const next: RemoteTargetQuery = {
      limit: PAGE_LIMIT,
      offset,
      readyOnly
    };
    if (workspaceId) next.workspaceId = workspaceId;
    if (harnessFilter) next.harness = harnessFilter;
    return next;
  }, [workspaceId, harnessFilter, offset, readyOnly]);

  const load = useCallback(async () => {
    setState('loading');
    setError('');
    try {
      const response = await remoteTargetsAPI.list(query);
      const nextCandidates = Array.isArray(response.candidates) ? response.candidates : [];
      setCandidates(nextCandidates);
      setTotalCandidates(typeof response.totalCandidates === 'number' ? response.totalCandidates : nextCandidates.length);
      setTruncated(Boolean(response.truncated));
      setServerId(String(response.serverId || ''));
      setInventory(response.inventory || EMPTY_INVENTORY);
      setState('ready');
    } catch (loadError) {
      setCandidates([]);
      setTotalCandidates(0);
      setTruncated(false);
      setServerId('');
      setInventory(EMPTY_INVENTORY);
      setError(errorMessage(loadError));
      setState('error');
    }
  }, [query]);

  useEffect(() => { void load(); }, [load]);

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

  const visibleCandidates = useMemo(() => {
    const needle = searchText.trim().toLowerCase();
    if (!needle) return candidates;
    return candidates.filter((candidate) => [
      candidate.id,
      candidate.workspace.label,
      candidate.workspace.id,
      candidate.runner.id,
      candidate.model.provider,
      candidate.account.accountRef,
      candidate.model.catalogModelId,
      candidate.model.cliModelName || '',
      workspaceLocation(candidate.workspace)
    ].join(' ').toLowerCase().includes(needle));
  }, [candidates, searchText]);

  const selectedCandidate = visibleCandidates.find((candidate) => candidate.id === selectedId)
    || candidates.find((candidate) => candidate.id === selectedId)
    || null;

  const runPreflight = useCallback(async (candidate: RemoteTargetCandidate) => {
    setSelectedId(candidate.id);
    setPreflightLoading(true);
    setError('');
    try {
      const response = await remoteTargetsAPI.preflight(targetSelector(candidate));
      setSelectedReport(response.resolution?.preflight || candidate.preflight);
    } catch (preflightError) {
      setSelectedReport(candidate.preflight);
      setError(errorMessage(preflightError));
    } finally {
      setPreflightLoading(false);
    }
  }, []);

  const hasPrev = offset > 0;
  const hasNext = truncated || offset + candidates.length < totalCandidates;
  const pageStart = totalCandidates === 0 ? 0 : offset + 1;
  const pageEnd = offset + candidates.length;

  return (
    <section className="remote-targets" aria-label="远程执行目标">
      <div className="remote-targets-head">
        <div className="remote-targets-title">
          <DeploymentUnitOutlined aria-hidden="true" />
          <span>远程执行目标</span>
          <span className="remote-targets-count">
            {totalCandidates > candidates.length ? `${candidates.length}/${totalCandidates}` : totalCandidates}
          </span>
        </div>
        <Button
          type="text"
          size="small"
          icon={<ReloadOutlined />}
          aria-label="刷新远程执行目标"
          title="从当前 AIH Server 刷新"
          loading={state === 'loading'}
          onClick={() => void load()}
        />
      </div>
      <div className="remote-targets-origin">
        <CloudServerOutlined aria-hidden="true" />
        <span>{serverId ? `Server ${serverId}` : '当前 Server'}</span>
        <span className="remote-targets-origin-note">只读取远端目录；失败不会回退到本机模型</span>
      </div>

      <div className="remote-targets-filters">
        <Input
          size="small"
          allowClear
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
          <Button type="link" size="small" onClick={() => void load()}>重试</Button>
        </div>
      ) : null}

      {state === 'ready' && visibleCandidates.length === 0 ? (
        <div className="remote-targets-empty">
          <span>{searchText.trim() || readyOnly || harnessFilter ? '没有匹配当前筛选条件的候选。' : '当前没有可执行候选。'}</span>
          <span className="remote-targets-inventory">Workspace {inventory.workspaceCount} · Harness {inventory.runnerCount} · Account {inventory.accountCount} · Model {inventory.modelCount}</span>
          <span>请先确认远端账号模型目录和 Harness 能力都已登记；本地目录用 aih workspace connect 登记。</span>
        </div>
      ) : null}

      {visibleCandidates.length > 0 ? (
        <ul className="remote-targets-list">
          {visibleCandidates.map((candidate) => {
            const status = preflightStatus(candidate.preflight);
            return (
              <li key={candidate.id} className="remote-target-row" data-selected={selectedId === candidate.id || undefined}>
                <div className="remote-target-row-main">
                  <span className="remote-target-row-icon" aria-hidden="true"><CloudServerOutlined /></span>
                  <span className="remote-target-row-copy">
                    <span className="remote-target-row-primary">
                      <strong>{candidate.workspace.label}</strong>
                      <span className="remote-target-chip">{candidate.runner.id}</span>
                      <span className="remote-target-chip">{candidate.model.provider}</span>
                      {candidate.workspace.transport === 'connector' ? (
                        <span className="remote-target-chip">connector</span>
                      ) : null}
                    </span>
                    <span className="remote-target-row-secondary">
                      {candidate.account.accountRef} · {modelLabel(candidate.model)} · {workspaceLocation(candidate.workspace)}
                    </span>
                  </span>
                  <span className="remote-target-status" data-status={status}>{statusLabel(status)}</span>
                </div>
                <div className="remote-target-row-actions">
                  <Tooltip title="执行实时连通性与账号健康预检">
                    <Button
                      type="text"
                      size="small"
                      icon={<DeploymentUnitOutlined />}
                      loading={preflightLoading && selectedId === candidate.id}
                      onClick={() => void runPreflight(candidate)}
                    >
                      预检
                    </Button>
                  </Tooltip>
                </div>
              </li>
            );
          })}
        </ul>
      ) : null}

      {totalCandidates > PAGE_LIMIT || offset > 0 ? (
        <div className="remote-targets-pager" aria-label="远程目标分页">
          <span className="remote-targets-pager-meta">
            显示 {pageStart}-{pageEnd} / {totalCandidates}
          </span>
          <span className="remote-targets-pager-actions">
            <Button
              type="text"
              size="small"
              icon={<LeftOutlined />}
              disabled={!hasPrev || state === 'loading'}
              onClick={() => setOffset((current) => Math.max(0, current - PAGE_LIMIT))}
            >
              上一页
            </Button>
            <Button
              type="text"
              size="small"
              icon={<RightOutlined />}
              disabled={!hasNext || state === 'loading'}
              onClick={() => setOffset((current) => current + PAGE_LIMIT)}
            >
              下一页
            </Button>
          </span>
        </div>
      ) : null}

      {selectedCandidate && selectedReport ? (
        <div className="remote-target-detail" aria-live="polite">
          <div className="remote-target-detail-head">
            <span>
              目标 {selectedCandidate.id}
              {selectedReport.liveChecks && selectedReport.liveChecks.length > 0 ? ' · 已实时探测' : ''}
            </span>
            <span
              className="remote-target-detail-summary"
              data-status={preflightStatus(selectedReport)}
            >
              {statusLabel(preflightStatus(selectedReport))}
            </span>
          </div>
          <PreflightStages report={selectedReport} />
        </div>
      ) : null}

      {error && state !== 'error' ? (
        <div className="remote-targets-inline-status" data-status="blocked" role="status">
          <ExclamationCircleOutlined aria-hidden="true" />
          <span>{error}</span>
        </div>
      ) : null}
    </section>
  );
}
