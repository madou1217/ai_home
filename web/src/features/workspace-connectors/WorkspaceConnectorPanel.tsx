import { useCallback, useEffect, useRef, useState, useSyncExternalStore } from 'react';
import { Button, Input, Popconfirm, Popover, Select, Tooltip } from 'antd';
import {
  CodeOutlined,
  CopyOutlined,
  DeleteOutlined,
  FileOutlined,
  FolderOpenOutlined,
  FolderOutlined,
  InfoCircleOutlined,
  LaptopOutlined,
  LinkOutlined,
  PlusOutlined,
  ReloadOutlined,
  RightOutlined
} from '@ant-design/icons';
import { remoteExecutionAPI, remoteTargetsAPI, workspaceConnectorsAPI } from '@/services/api';
import type { RemoteAccountFact, RemoteModelFact, RemoteTargetInventory } from '@/features/remote-targets/remote-targets-model';
import { resolveActiveTransportTarget, subscribeTransportTargetChange } from '@/services/webui-auth-transport';
import { useWebTerminalManager } from '@/features/web-terminal/web-terminal-context';
import type {
  RemoteExecutionSession,
  WorkspaceApproval,
  WorkspaceConnector,
  WorkspaceConnectorEnrollment,
  WorkspaceDirectoryEntry
} from './workspace-connectors-model';
import {
  approvalModeLabel,
  connectorLocation,
  connectorStateLabel,
  joinWorkspacePath,
  parentWorkspacePath
} from './workspace-connectors-model';
import './workspace-connectors.css';

function errorMessage(error: unknown): string {
  const source = error as { response?: { data?: { message?: string; error?: string } }; message?: string } | null;
  return source?.response?.data?.message
    || source?.response?.data?.error
    || source?.message
    || '本地工作区服务暂时不可用';
}

function formatMoment(value?: number): string {
  if (!value) return '';
  try { return new Date(value).toLocaleString(); } catch { return ''; }
}

function formatShortMoment(value?: number): string {
  if (!value) return '';
  try {
    return new Date(value).toLocaleString([], {
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      hour12: false
    });
  } catch { return ''; }
}

function formatTokens(value?: number): string {
  if (!value || value <= 0) return '';
  if (value < 1000) return `${value} tok`;
  if (value < 1000000) return `${(value / 1000).toFixed(1)}k tok`;
  return `${(value / 1000000).toFixed(2)}M tok`;
}

function formatSize(value?: number): string {
  if (!value || value <= 0) return '';
  if (value < 1024) return `${value} B`;
  if (value < 1024 * 1024) return `${(value / 1024).toFixed(1)} KB`;
  return `${(value / (1024 * 1024)).toFixed(1)} MB`;
}

type ConnectorAgent = 'codex' | 'claude' | 'codebuddy' | 'codebuddycn';

const CONNECTOR_AGENT_OPTIONS = [
  { value: 'codex', label: 'Codex' },
  { value: 'claude', label: 'Claude' },
  { value: 'codebuddy', label: 'CodeBuddy' },
  { value: 'codebuddycn', label: 'CodeBuddy CN' }
];


function accountOptionLabel(account: RemoteAccountFact): string {
  const alias = account.cliAccountId ? `#${account.cliAccountId}` : account.accountRef.slice(-6);
  return `${alias} · ${account.effectiveModels} models`;
}

function modelOptionLabel(model: RemoteModelFact): string {
  return model.cliModelName && model.cliModelName !== model.catalogModelId
    ? `${model.catalogModelId} · CLI ${model.cliModelName}`
    : model.catalogModelId;
}

function modelOptionValue(model: RemoteModelFact): string {
  return model.catalogModelId;
}

function entryIcon(entry: WorkspaceDirectoryEntry) {
  if (entry.type === 'dir') return <FolderOutlined />;
  if (entry.type === 'symlink') return <LinkOutlined />;
  return <FileOutlined />;
}

const activeScope = () => resolveActiveTransportTarget().scopeKey;

export default function WorkspaceConnectorPanel() {
  const scope = useSyncExternalStore(subscribeTransportTargetChange, activeScope, activeScope);
  return <ConnectorDirectory key={scope} scope={scope} />;
}

function ConnectorDirectory({ scope }: { scope: string }) {
  const [directoryServerId, setDirectoryServerId] = useState('');
  const currentServerId = useRef('');
  const manager = useWebTerminalManager();
  const [workspaces, setWorkspaces] = useState<WorkspaceConnector[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [enrollOpen, setEnrollOpen] = useState(false);
  const [enrollLabel, setEnrollLabel] = useState('');
  const [enrolling, setEnrolling] = useState(false);
  const [enrollment, setEnrollment] = useState<WorkspaceConnectorEnrollment | null>(null);
  const [copied, setCopied] = useState(false);
  const [selectedId, setSelectedId] = useState('');
  const [entriesPath, setEntriesPath] = useState('');
  const [entries, setEntries] = useState<WorkspaceDirectoryEntry[]>([]);
  const [entriesLoading, setEntriesLoading] = useState(false);
  const [entriesTruncated, setEntriesTruncated] = useState(false);
  const [agentOpening, setAgentOpening] = useState('');
  const [pickerWorkspace, setPickerWorkspace] = useState<WorkspaceConnector | null>(null);
  const [pickerAgent, setPickerAgent] = useState<ConnectorAgent>('codex');
  const [pickerAccount, setPickerAccount] = useState('');
  const [pickerModel, setPickerModel] = useState('');
  const [pickerError, setPickerError] = useState('');
  const [catalogSnapshot, setCatalogSnapshot] = useState<{ serverId: string; inventory: RemoteTargetInventory } | null>(null);
  const catalog = catalogSnapshot?.serverId === directoryServerId ? catalogSnapshot.inventory : null;
  const [catalogLoading, setCatalogLoading] = useState(false);
  const [approvals, setApprovals] = useState<Record<string, WorkspaceApproval[]>>({});
  const [approvalModes, setApprovalModes] = useState<Record<string, string>>({});
  const [decidingId, setDecidingId] = useState('');
  const [sessions, setSessions] = useState<RemoteExecutionSession[]>([]);
  const [stoppingSession, setStoppingSession] = useState('');
  const [purgingRevoked, setPurgingRevoked] = useState(false);

  const load = useCallback(async () => {
    setLoading(true);
    setError('');
    try {
      const response = await workspaceConnectorsAPI.list();
      const nextWorkspaces = Array.isArray(response.workspaces) ? response.workspaces : [];
      currentServerId.current = response.serverId || '';
      setDirectoryServerId(currentServerId.current);
      setWorkspaces(nextWorkspaces);
      const nextApprovals: Record<string, WorkspaceApproval[]> = {};
      const nextModes: Record<string, string> = {};
      await Promise.all(
        nextWorkspaces.filter((workspace) => workspace.online).map(async (workspace) => {
          try {
            const result = await workspaceConnectorsAPI.listApprovals(workspace.id);
            nextApprovals[workspace.id] = Array.isArray(result.approvals) ? result.approvals : [];
            nextModes[workspace.id] = result.mode || '';
          } catch {
            nextApprovals[workspace.id] = [];
          }
        })
      );
      setApprovals(nextApprovals);
      setApprovalModes(nextModes);
      try {
        const execution = await remoteExecutionAPI.listSessions();
        setSessions(Array.isArray(execution.sessions) ? execution.sessions : []);
      } catch {
        setSessions([]);
      }
    } catch (loadError) {
      setDirectoryServerId('');
      setWorkspaces([]);
      setApprovals({});
      setApprovalModes({});
      setError(errorMessage(loadError));
    } finally {
      setLoading(false);
    }
  }, []);

  const stopSession = useCallback(async (sessionId: string) => {
    setStoppingSession(sessionId);
    setError('');
    try {
      await remoteExecutionAPI.stopSession(sessionId);
    } catch (stopError) {
      setError(errorMessage(stopError));
    } finally {
      setStoppingSession('');
    }
    await load();
  }, [load]);

  const decideApproval = useCallback(async (workspaceId: string, approvalId: string, approve: boolean) => {
    setDecidingId(approvalId);
    setError('');
    try {
      await workspaceConnectorsAPI.decideApproval(workspaceId, approvalId, approve);
    } catch (decisionError) {
      setError(errorMessage(decisionError));
    } finally {
      setDecidingId('');
    }
    await load();
  }, [load]);

  const refreshApprovals = useCallback(async (targetWorkspaces: WorkspaceConnector[]) => {
    const online = targetWorkspaces.filter((workspace) => workspace.online);
    if (online.length === 0) {
      setApprovals({});
      setApprovalModes({});
      return;
    }
    const nextApprovals: Record<string, WorkspaceApproval[]> = {};
    const nextModes: Record<string, string> = {};
    await Promise.all(
      online.map(async (workspace) => {
        try {
          const result = await workspaceConnectorsAPI.listApprovals(workspace.id);
          nextApprovals[workspace.id] = Array.isArray(result.approvals) ? result.approvals : [];
          nextModes[workspace.id] = result.mode || '';
        } catch {
          nextApprovals[workspace.id] = [];
        }
      })
    );
    setApprovals(nextApprovals);
    setApprovalModes(nextModes);
  }, []);

  useEffect(() => { void load(); }, [load]);

  // 禁止 setInterval 轮询审批：挂载/手动刷新/审批决策后均通过 load() 刷新审批，后台仅在聚焦或重新可见时轻量同步。
  useEffect(() => {
    if (!workspaces.some((workspace) => workspace.online)) return undefined;
    const onActive = () => {
      if (document.visibilityState === 'visible' && !decidingId) {
        void refreshApprovals(workspaces);
      }
    };
    document.addEventListener('visibilitychange', onActive);
    window.addEventListener('focus', onActive);
    return () => {
      document.removeEventListener('visibilitychange', onActive);
      window.removeEventListener('focus', onActive);
    };
  }, [decidingId, refreshApprovals, workspaces]);

  const openEntries = useCallback(async (workspaceId: string, path: string) => {
    setSelectedId(workspaceId);
    setEntriesPath(path);
    setEntriesLoading(true);
    setError('');
    try {
      const response = await workspaceConnectorsAPI.entries(workspaceId, path);
      setEntries(Array.isArray(response.directory?.entries) ? response.directory.entries : []);
      setEntriesTruncated(Boolean(response.directory?.truncated));
    } catch (entriesError) {
      setEntries([]);
      setEntriesTruncated(false);
      setError(errorMessage(entriesError));
    } finally {
      setEntriesLoading(false);
    }
  }, []);

  const submitEnrollment = async () => {
    setEnrolling(true);
    setError('');
    setCopied(false);
    try {
      const response = await workspaceConnectorsAPI.enroll(enrollLabel.trim());
      setEnrollment(response.enrollment);
      setEnrollOpen(false);
      setEnrollLabel('');
    } catch (enrollError) {
      setError(errorMessage(enrollError));
    } finally {
      setEnrolling(false);
    }
  };

  const copyCode = async () => {
    if (!enrollment?.code) return;
    try {
      await navigator.clipboard.writeText(enrollment.code);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1600);
    } catch {
      setCopied(false);
    }
  };

  const openAgent = async (
    workspace: WorkspaceConnector,
    agent: ConnectorAgent,
    account: string,
    model: string
  ) => {
    setAgentOpening(workspace.id);
    setError('');
    try {
      const result = await workspaceConnectorsAPI.openAgentTerminal(workspace.id, agent, {
        account, model, connectorId: workspace.connectorId, serverId: directoryServerId, scope
      });
      if (activeScope() !== scope || currentServerId.current !== directoryServerId) return;
      if (!result.ok || !result.sessionKey || result.workspaceId !== workspace.id || result.connectorId !== workspace.connectorId ||
          result.agent !== agent || result.account !== account || result.model !== model) {
        setError('Server 返回的终端与所选工作区、账号或模型不一致');
        return;
      }
      manager.openTab({
        sessionKey: result.sessionKey,
        serverId: manager.serverId,
        label: result.label || `${workspace.label} · ${agent}`,
        cwd: result.rootLabel || workspace.rootLabel || '',
        kind: 'shell'
      });
      if (manager.minimized) manager.setMinimized(false);
    } catch (agentError) {
      setError(errorMessage(agentError));
    } finally {
      setAgentOpening('');
    }
  };

  const applyPickerDefaults = useCallback((inventory: RemoteTargetInventory | null, agent: ConnectorAgent) => {
    const accounts = (inventory?.accounts || []).filter(
      (item) => item.enabled && item.provider === agent
    );
    const account = accounts.find((item) => item.effectiveModels > 0) || accounts[0];
    setPickerAccount(account?.accountRef || '');
    const targetProvider = account?.provider || agent;
    const models = (inventory?.models || []).filter(
      (item) => item.provider === targetProvider && item.accountRef === account?.accountRef && item.effective
    );
    const preferred = models[0];
    setPickerModel(preferred ? modelOptionValue(preferred) : '');
  }, []);

  const openPicker = useCallback(async (workspace: WorkspaceConnector) => {
    setPickerWorkspace(workspace);
    setPickerError('');
    if (catalog) { applyPickerDefaults(catalog, pickerAgent); return; }
    setCatalogLoading(true);
    try {
      const response = await remoteTargetsAPI.inventory();
      if (!directoryServerId || response.serverId !== directoryServerId || currentServerId.current !== directoryServerId) {
        throw new Error('Server 已切换，请刷新工作区');
      }
      setCatalogSnapshot({ serverId: response.serverId, inventory: response.inventory });
      applyPickerDefaults(response.inventory, pickerAgent);
    } catch (catalogError) {
      setPickerError(errorMessage(catalogError));
    } finally {
      setCatalogLoading(false);
    }
  }, [applyPickerDefaults, catalog, directoryServerId, pickerAgent]);

  const revoke = async (workspaceId: string) => {
    setError('');
    try {
      await workspaceConnectorsAPI.revoke(workspaceId);
      if (selectedId === workspaceId) {
        setSelectedId('');
        setEntries([]);
        setEntriesPath('');
      }
      await load();
    } catch (revokeError) {
      setError(errorMessage(revokeError));
    }
  };

  const purgeRevoked = async (revokedIds: string[]) => {
    if (revokedIds.length === 0) return;
    setPurgingRevoked(true);
    setError('');
    try {
      for (const workspaceId of revokedIds) {
        await workspaceConnectorsAPI.purge(workspaceId);
        if (selectedId === workspaceId) {
          setSelectedId('');
          setEntries([]);
          setEntriesPath('');
        }
      }
      await load();
    } catch (purgeError) {
      setError(errorMessage(purgeError));
    } finally {
      setPurgingRevoked(false);
    }
  };

  const pickerAccounts = (catalog?.accounts || []).filter(
    (item) => item.enabled && item.provider === pickerAgent
  );
  const pickerAccountFact = pickerAccounts.find((item) => item.accountRef === pickerAccount);
  const pickerModels = (catalog?.models || []).filter(
    (item) => item.provider === (pickerAccountFact?.provider || pickerAgent) && item.accountRef === pickerAccountFact?.accountRef && item.effective
  );

  const activeWorkspaces = workspaces.filter((workspace) => workspace.state !== 'revoked');
  const revokedWorkspaces = workspaces.filter((workspace) => workspace.state === 'revoked');
  const activeSessions = sessions.filter((session) => session.status === 'running');
  const historicalSessionCount = sessions.length - activeSessions.length;
  const onlineCount = activeWorkspaces.filter((workspace) => workspace.state === 'online').length;

  return (
    <section className="ws-connector" aria-label="本地工作区 Connector">
      <div className="ws-connector-toolbar">
        <div className="ws-connector-heading">
          <span className="ws-connector-heading-icon" aria-hidden="true"><LaptopOutlined /></span>
          <div className="ws-connector-heading-copy">
            <div className="ws-connector-title">
              <span>本地工作区</span>
              <span className="ws-connector-count">{activeWorkspaces.length}</span>
              {onlineCount > 0 ? <span className="ws-connector-online">{onlineCount} 在线</span> : null}
              <Tooltip
                title={(
                  <div className="ws-connector-help-tooltip">
                    <strong>本地工作区是什么？</strong>
                    <p>把本机项目目录接入当前 AIH Server 的 Workspace Connector。</p>
                    <p>登记后，Server 上的 Agent（Codex / Claude / CodeBuddy）可通过 Connector 读取、修改该目录，并按能力与审批策略执行命令；Provider 凭据仍只保存在 Server。</p>
                    <p>「打开 AI 终端」会用所选 Agent / 账号 / 模型启动会话；只有运行中的会话才显示「停止」。</p>
                  </div>
                )}
              >
                <InfoCircleOutlined className="ws-connector-info" aria-label="本地工作区说明" />
              </Tooltip>
            </div>
            <span className="ws-connector-subtitle">登记本机项目目录 → Server 上的 Agent 通过 Connector 读写/执行；Provider 凭据只在 Server</span>
          </div>
        </div>
        <span className="ws-connector-actions">
          {revokedWorkspaces.length > 0 ? (
            <Popconfirm
              title={`永久清理 ${revokedWorkspaces.length} 个已撤销工作区？`}
              description="只删除 Server 侧登记记录和关联会话，不会删除本机项目文件。"
              okText="清理"
              cancelText="取消"
              onConfirm={() => void purgeRevoked(revokedWorkspaces.map((workspace) => workspace.id))}
            >
              <Button
                size="small"
                danger
                icon={<DeleteOutlined />}
                loading={purgingRevoked}
                title="已撤销工作区不再显示在列表中；点击永久清理这些记录"
              >
                清理已撤销 ({revokedWorkspaces.length})
              </Button>
            </Popconfirm>
          ) : null}
          <Tooltip title="生成一次性 code，在本地目录运行 aih workspace connect">
            <Button
              size="small"
              type={enrollOpen ? 'default' : 'primary'}
              icon={<PlusOutlined />}
              onClick={() => setEnrollOpen((value) => !value)}
            >
              登记目录
            </Button>
          </Tooltip>
          <Tooltip title="刷新本地工作区状态">
            <Button
              size="small"
              icon={<ReloadOutlined />}
              aria-label="刷新本地工作区"
              loading={loading}
              onClick={() => void load()}
            />
          </Tooltip>
        </span>
      </div>

      {enrollOpen ? (
        <div className="ws-connector-enroll">
          <Input
            size="small"
            value={enrollLabel}
            placeholder="项目名（可选）"
            maxLength={64}
            onChange={(event) => setEnrollLabel(event.target.value)}
            onPressEnter={() => void submitEnrollment()}
          />
          <Button type="primary" size="small" loading={enrolling} onClick={() => void submitEnrollment()}>
            生成 code
          </Button>
        </div>
      ) : null}

      {enrollment ? (
        <div className="ws-connector-code" role="status">
          <span className="ws-connector-code-label"><CodeOutlined aria-hidden="true" /> 一次性登记码</span>
          <code title={enrollment.code}>{enrollment.code}</code>
          <Tooltip title={copied ? '已复制' : '复制 code'}>
            <Button
              type="text"
              size="small"
              icon={<CopyOutlined />}
              aria-label="复制 enrollment code"
              onClick={() => void copyCode()}
            />
          </Tooltip>
          <span className="ws-connector-code-note">
            在目标目录运行 <code>aih workspace connect --root . --code &lt;code&gt;</code> · {formatMoment(enrollment.expiresAt)} 前有效
          </span>
        </div>
      ) : null}

      {error ? (
        <div className="ws-connector-inline-status" data-status="blocked" role="status">
          <span>{error}</span>
          <Button type="link" size="small" onClick={() => void load()}>重试</Button>
        </div>
      ) : null}

      {activeSessions.length > 0 ? (
        <div className="ws-connector-section">
          <div className="ws-connector-section-head">
            <span className="ws-connector-section-title">运行中的 AI 终端会话</span>
            <span className="ws-connector-section-count">{activeSessions.length}</span>
            <Tooltip title="由工作区卡片的「打开 AI 终端」启动的 Agent 会话。这里只显示仍在运行的会话；「停止」只结束对应终端，不会撤销工作区或删除本机文件。">
              <InfoCircleOutlined className="ws-connector-section-info" aria-label="AI 终端会话说明" />
            </Tooltip>
            {historicalSessionCount > 0 ? (
              <span className="ws-connector-section-note">已隐藏 {historicalSessionCount} 条已结束记录</span>
            ) : null}
          </div>
          <div className="ws-connector-sessions">
            {activeSessions.slice(0, 6).map((session) => {
              const workspaceLabel = workspaces.find((workspace) => workspace.id === session.workspaceId)?.label
                || session.workspaceId;
              const tokens = formatTokens(session.usage?.totalTokens);
              const accountLabel = session.account
                ? (session.account === 'gateway' ? '账号 网关自动选号' : `账号 ${session.account}`)
                : '';
              const modelLabel = session.model ? `模型 ${session.model}` : '';
              return (
                <div className="ws-connector-session" key={session.id}>
                  <span className="ws-connector-session-main">
                    <span className="ws-connector-session-title">
                      <span className="ws-connector-session-agent">{session.agent}</span>
                      {accountLabel ? ` · ${accountLabel}` : ''}
                      {modelLabel ? ` · ${modelLabel}` : ''}
                    </span>
                    <span className="ws-connector-meta" title={session.workspaceId}>
                      {[
                        '运行中',
                        workspaceLabel,
                        formatShortMoment(session.createdAt) ? `开始 ${formatShortMoment(session.createdAt)}` : '',
                        tokens
                      ].filter(Boolean).join(' · ')}
                    </span>
                  </span>
                  <Tooltip title="结束这个正在运行的 AI 终端会话（不影响工作区登记或本机文件）">
                    <Button size="small" loading={stoppingSession === session.id} onClick={() => void stopSession(session.id)}>
                      停止
                    </Button>
                  </Tooltip>
                </div>
              );
            })}
          </div>
        </div>
      ) : null}

      {Object.values(approvals).some((items) => items.some((item) => item.state === 'pending')) ? (
        <div className="ws-connector-approvals">
          {Object.entries(approvals).flatMap(([workspaceId, items]) =>
            items.filter((item) => item.state === 'pending').map((item) => (
              <div className="ws-connector-approval" key={item.id}>
                <div className="ws-connector-approval-main">
                  <span className="ws-connector-approval-title">
                    {workspaces.find((workspace) => workspace.id === workspaceId)?.label || workspaceId} · 等待审批
                  </span>
                  <code className="ws-connector-approval-command">{item.command}</code>
                  <span className="ws-connector-meta">
                    cwd: {item.cwd} · {formatMoment(item.expiresAt)} 过期
                  </span>
                </div>
                <span className="ws-connector-row-actions">
                  <Button
                    size="small"
                    type="primary"
                    loading={decidingId === item.id}
                    onClick={() => void decideApproval(workspaceId, item.id, true)}
                  >
                    批准
                  </Button>
                  <Button
                    size="small"
                    danger
                    loading={decidingId === item.id}
                    onClick={() => void decideApproval(workspaceId, item.id, false)}
                  >
                    拒绝
                  </Button>
                </span>
              </div>
            ))
          )}
        </div>
      ) : null}

      {activeWorkspaces.length === 0 && loading ? (
        <div className="ws-connector-list" aria-hidden="true">
          {[0, 1, 2].map((item) => (
            <div className="ws-connector-card ws-connector-card--skeleton" key={item}>
              <span className="ws-connector-skeleton-line ws-connector-skeleton-line--title" />
              <span className="ws-connector-skeleton-line" />
              <span className="ws-connector-skeleton-line ws-connector-skeleton-line--short" />
            </div>
          ))}
        </div>
      ) : null}

      {activeWorkspaces.length === 0 && !loading ? (
        <div className="ws-connector-empty-state hud-panel hud-panel--sm">
          <span className="ws-connector-empty-icon" aria-hidden="true"><LaptopOutlined /></span>
          <div className="ws-connector-empty-copy">
            <strong>{revokedWorkspaces.length > 0 ? '当前没有活跃的本地工作区' : '还没有本地工作区'}</strong>
            <span>登记一个本机项目目录后，Server 上的 Agent 可通过 Connector 读取、修改并按策略执行它；Provider 凭据始终留在 Server。</span>
            <code className="ws-connector-empty-command">aih workspace connect --root .</code>
          </div>
          <Button size="small" type="primary" icon={<PlusOutlined />} onClick={() => setEnrollOpen(true)}>
            登记目录
          </Button>
        </div>
      ) : null}

      {activeWorkspaces.length > 0 ? (
        <ul className="ws-connector-list">
          {activeWorkspaces.map((workspace) => (
            <li key={workspace.id} className="ws-connector-card hud-panel hud-panel--sm hud-card-lift" data-state={workspace.state}>
              <div className="ws-connector-card-head">
                <div className="ws-connector-card-title">
                  <span className="ws-connector-state" data-state={workspace.state}>
                    <span className="ws-connector-state-dot" aria-hidden="true" />
                    {connectorStateLabel(workspace.state)}
                  </span>
                  <span className="ws-connector-label" title={workspace.label}>{workspace.label}</span>
                </div>
                <span className="ws-connector-row-actions">
                  <Tooltip title="浏览该目录（只读）">
                    <Button
                      type="text"
                      size="small"
                      icon={selectedId === workspace.id ? <FolderOpenOutlined /> : <FolderOutlined />}
                      aria-label="浏览本地目录"
                      disabled={workspace.state !== 'online'}
                      onClick={() => {
                        if (selectedId === workspace.id) {
                          setSelectedId('');
                          setEntries([]);
                          setEntriesPath('');
                          return;
                        }
                        void openEntries(workspace.id, '');
                      }}
                    />
                  </Tooltip>
                  <Popover
                    trigger="click"
                    open={pickerWorkspace?.id === workspace.id}
                    onOpenChange={(open) => {
                      if (open) {
                        void openPicker(workspace);
                      } else {
                        setPickerWorkspace(null);
                      }
                    }}
                    content={(
                      <div className="ws-connector-picker">
                        <span className="ws-connector-picker-label">Agent</span>
                        <Select
                          size="small"
                          value={pickerAgent}
                          disabled={catalogLoading}
                          options={[...CONNECTOR_AGENT_OPTIONS]}
                          onChange={(value: ConnectorAgent) => {
                            setPickerAgent(value);
                            applyPickerDefaults(catalog, value);
                          }}
                        />
                        <span className="ws-connector-picker-label">账号</span>
                        <Select
                          size="small"
                          value={pickerAccount || undefined}
                          loading={catalogLoading}
                          placeholder="选择账号"
                          options={pickerAccounts.map((account) => ({
                            value: account.accountRef,
                            label: accountOptionLabel(account)
                          }))}
                          onChange={(value: string) => {
                            setPickerAccount(value);
                            const fact = pickerAccounts.find((item) => item.accountRef === value);
                            const targetProvider = fact?.provider || pickerAgent;
                            const models = (catalog?.models || []).filter(
                              (item) => item.provider === targetProvider && item.accountRef === fact?.accountRef && item.effective
                            );
                            const preferred = models[0];
                            setPickerModel(preferred ? modelOptionValue(preferred) : '');
                          }}
                        />
                        <span className="ws-connector-picker-label">模型</span>
                        <Select
                          size="small"
                          value={pickerModel || undefined}
                          placeholder="选择模型"
                          options={pickerModels.map((model) => ({
                            value: modelOptionValue(model),
                            label: modelOptionLabel(model)
                          }))}
                          onChange={setPickerModel}
                        />
                        <span>Linux 原生挂载请使用 <code>aih workspace native</code>。</span>
                        {pickerError ? <span className="ws-connector-picker-error">{pickerError}</span> : null}
                        <Button
                          type="primary"
                          size="small"
                          block
                          disabled={!directoryServerId || !pickerAccountFact || !pickerModels.some((item) => modelOptionValue(item) === pickerModel)}
                          loading={agentOpening === workspace.id}
                          onClick={() => void openAgent(workspace, pickerAgent, pickerAccount, pickerModel)}
                        >
                          打开终端
                        </Button>
                      </div>
                    )}
                  >
                    <Button
                      type="text"
                      size="small"
                      icon={<CodeOutlined />}
                      aria-label="打开 AI 终端"
                      title="选择账号和模型后打开 Codex/Claude/CodeBuddy（工具经 Workspace Connector）"
                      loading={agentOpening === workspace.id}
                      disabled={workspace.state !== 'online'}
                    />
                  </Popover>
                  <Popconfirm
                    title="撤销这个本地工作区？"
                    description="撤销后 Agent 不能再用这个目录；记录会移到「清理已撤销」，需要时重新登记。"
                    okText="撤销"
                    cancelText="取消"
                    onConfirm={() => void revoke(workspace.id)}
                  >
                    <Button
                      type="text"
                      size="small"
                      danger
                      icon={<DeleteOutlined />}
                      aria-label="撤销本地工作区"
                      disabled={workspace.state === 'revoked'}
                    />
                  </Popconfirm>
                </span>
              </div>

              <code className="ws-connector-location" title={connectorLocation(workspace)}>
                {workspace.rootLabel || '未上报目录'}
              </code>

              <div className="ws-connector-card-meta">
                {workspace.platform ? (
                  <span className="ws-connector-meta-chip">{workspace.platform}</span>
                ) : null}
                {workspace.state === 'online' ? (
                  <span className="ws-connector-meta-chip">
                    命令执行 {workspace.capabilities?.runCommand ? '已开启' : '已关闭'}
                  </span>
                ) : null}
                {approvalModes[workspace.id] ? (
                  <span className="ws-connector-meta-chip">审批 {approvalModeLabel(approvalModes[workspace.id])}</span>
                ) : null}
                {workspace.liveLastSeenAt || workspace.lastSeenAt ? (
                  <span className="ws-connector-meta-chip">
                    心跳 {formatMoment(workspace.liveLastSeenAt || workspace.lastSeenAt)}
                  </span>
                ) : null}
              </div>

              {selectedId === workspace.id ? (
                <div className="ws-connector-entries" aria-label="本地目录内容">
                  <div className="ws-connector-entries-head">
                    <Button
                      type="text"
                      size="small"
                      icon={<RightOutlined rotate={180} />}
                      disabled={!entriesPath || entriesLoading}
                      onClick={() => void openEntries(workspace.id, parentWorkspacePath(entriesPath))}
                    >
                      上一级
                    </Button>
                    <span className="ws-connector-path">/{entriesPath}</span>
                    <Button
                      type="text"
                      size="small"
                      icon={<ReloadOutlined />}
                      aria-label="刷新目录"
                      loading={entriesLoading}
                      onClick={() => void openEntries(workspace.id, entriesPath)}
                    />
                  </div>
                  {entries.length === 0 && !entriesLoading ? (
                    <p className="ws-connector-empty">目录为空或没有可见条目。</p>
                  ) : (
                    <ul className="ws-connector-entry-list">
                      {entries.map((entry) => (
                        <li key={entry.name}>
                          {entry.type === 'dir' ? (
                            <button
                              type="button"
                              className="ws-connector-entry"
                              onClick={() => void openEntries(workspace.id, joinWorkspacePath(entriesPath, entry.name))}
                            >
                              {entryIcon(entry)}
                              <span>{entry.name}</span>
                            </button>
                          ) : (
                            <span className="ws-connector-entry" data-type={entry.type}>
                              {entryIcon(entry)}
                              <span>{entry.name}</span>
                              <span className="ws-connector-entry-size">{formatSize(entry.size)}</span>
                            </span>
                          )}
                        </li>
                      ))}
                    </ul>
                  )}
                  {entriesTruncated ? <p className="ws-connector-empty">条目过多，只显示前一部分。</p> : null}
                </div>
              ) : null}
            </li>
          ))}
        </ul>
      ) : null}
    </section>
  );
}
