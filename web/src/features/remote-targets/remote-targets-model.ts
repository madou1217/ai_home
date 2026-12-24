export type RemoteTargetStageStatus = 'ok' | 'blocked' | 'unsupported' | 'unknown';
export type RemoteTargetOverallStatus = RemoteTargetStageStatus;

export interface RemoteWorkspaceFact {
  id: string;
  binding?: string;
  transport?: 'ssh' | 'connector' | string;
  connectionId?: string;
  connectionLabel?: string;
  host?: string;
  connectorId?: string;
  state?: 'online' | 'offline' | 'revoked' | string;
  label: string;
  remoteRoot?: string;
  rootLabel?: string;
}

export interface RemoteRunnerFact {
  id: string;
  provider?: string;
  kind: string;
  status: string;
  supportsHeadless: boolean;
  supportsRemoteTools: boolean;
  supportsApproval: boolean;
  capabilities?: string[];
  reason?: string;
}

export interface RemoteAccountFact {
  accountRef: string;
  cliAccountId?: string;
  provider: string;
  enabled: boolean;
  credentialKnown: boolean;
  modelCount: number;
  effectiveModels: number;
  modelCatalogKnown: boolean;
}

export interface RemoteModelFact {
  accountRef: string;
  provider: string;
  catalogModelId: string;
  cliModelName?: string;
  effective: boolean;
  catalogAvailable: boolean;
  nativeLaunchAvailable: boolean;
}

export interface RemotePreflightStage {
  name: string;
  status: RemoteTargetStageStatus;
  code?: string;
  detail?: string;
}

export interface RemotePreflightReport {
  ready: boolean;
  stages: RemotePreflightStage[];
  liveChecks?: RemotePreflightStage[];
}

export interface RemoteTargetCandidate {
  id: string;
  serverId: string;
  workspace: RemoteWorkspaceFact;
  runner: RemoteRunnerFact;
  account: RemoteAccountFact;
  model: RemoteModelFact;
  preflight: RemotePreflightReport;
}

export interface RemoteExecutionTarget {
  id: string;
  serverId: string;
  serverProfileId?: string;
  workspaceId: string;
  workspaceBinding?: string;
  connectionId?: string;
  workspaceRoot?: string;
  rootLabel?: string;
  harness: string;
  provider: string;
  accountRef: string;
  catalogModelId: string;
  cliModelName?: string;
  transport: string;
  permissionMode?: string;
}

export interface RemoteTargetResolution {
  target: RemoteExecutionTarget;
  preflight: RemotePreflightReport;
}

export interface RemoteTargetInventory {
  workspaceCount: number;
  runnerCount: number;
  accountCount: number;
  modelCount: number;
  workspaces: RemoteWorkspaceFact[];
  runners: RemoteRunnerFact[];
  accounts: RemoteAccountFact[];
  models: RemoteModelFact[];
}

export interface RemoteTargetListResponse {
  ok: boolean;
  serverId: string;
  inventory: RemoteTargetInventory;
  candidates: RemoteTargetCandidate[];
  totalCandidates?: number;
  limit?: number;
  offset?: number;
  truncated?: boolean;
  warnings?: string[];
}

export interface RemoteTargetResolutionResponse {
  ok: boolean;
  resolution: RemoteTargetResolution;
}

export interface RemoteTargetSelector {
  serverProfileId?: string;
  serverId?: string;
  workspaceId?: string;
  workspaceBinding?: string;
  connectionId?: string;
  harness?: string;
  provider?: string;
  accountRef?: string;
  model?: string;
}

export interface RemoteTargetQuery extends RemoteTargetSelector {
  search?: string;
  limit?: number;
  offset?: number;
  readyOnly?: boolean;
  includeCandidates?: boolean;
  includeInventory?: boolean;
  signal?: AbortSignal;
}

export function workspaceLocation(workspace: RemoteWorkspaceFact): string {
  if (workspace.transport === 'connector') {
    const root = String(workspace.rootLabel || '').trim();
    const state = String(workspace.state || '').trim();
    return [root, state].filter(Boolean).join(' · ') || '本地工作区';
  }
  return String(workspace.remoteRoot || '').trim();
}

export function modelLabel(model: Pick<RemoteModelFact, 'catalogModelId' | 'cliModelName'>): string {
  const catalog = String(model.catalogModelId || '').trim();
  const cli = String(model.cliModelName || '').trim();
  return cli && cli !== catalog ? `${catalog} · CLI ${cli}` : catalog;
}

export function preflightStatus(report?: RemotePreflightReport): RemoteTargetOverallStatus {
  if (!report) return 'unknown';
  if (report.ready) return 'ok';
  if (report.stages.some((stage) => stage.status === 'unsupported')) return 'unsupported';
  return report.stages.some((stage) => stage.status === 'blocked') ? 'blocked' : 'unknown';
}

export function livePreflightReport(transport: string, report: RemotePreflightReport): RemotePreflightReport {
  const normalize = (item: RemotePreflightStage): RemotePreflightStage =>
    item.name === 'live_ssh' && item.status === 'ok' && item.detail?.startsWith('tcp reachable ')
      ? { ...item, status: 'unknown', code: 'ssh_auth_unverified' } : item;
  const stages = report.stages.map(normalize);
  for (const name of [transport === 'connector' ? 'live_connector' : 'live_ssh', 'live_account']) {
    if (!stages.some((stage) => stage.name === name)) {
      stages.push({ name, status: 'unknown', code: 'live_check_unavailable', detail: '当前 Server 未提供此项实时检查' });
    }
  }
  return { ...report, ready: report.ready && stages.every((stage) => stage.status === 'ok'), stages, liveChecks: report.liveChecks?.map(normalize) };
}

export function statusLabel(status: RemoteTargetOverallStatus): string {
  switch (status) {
    case 'ok': return '就绪';
    case 'blocked': return '被阻断';
    case 'unsupported': return '未支持';
    default: return '未知';
  }
}

export function stageLabel(name: string): string {
  const labels: Record<string, string> = {
    server: 'Server 身份',
    workspace: '工作区',
    runner: 'Harness（Agent）',
    provider: 'Provider（提供方）',
    account: '账号',
    model: '模型',
    tools: '远程工具',
    launch: '启动能力',
    live_connector: 'Connector 活性',
    live_ssh: 'SSH 连通性',
    live_account: '账号健康'
  };
  return labels[name] || name;
}

export function stageStatusLabel(status: RemoteTargetStageStatus): string {
  switch (status) {
    case 'ok': return '通过';
    case 'blocked': return '阻断';
    case 'unsupported': return '未支持';
    default: return '未知';
  }
}

export function statusDescription(status: RemoteTargetOverallStatus): string {
  switch (status) {
    case 'ok':
      return '就绪：所有预检阶段均通过，当前组合可直接使用。';
    case 'blocked':
      return '被阻断：存在可以修复的阻断项（如工作区离线、账号不可用、连接失败）；处理后重新预检即可。';
    case 'unsupported':
      return '未支持：当前 Harness / 模型 / 传输方式缺少所需能力（如未验证原生启动、传输不受支持），不是重试能解决的阻断。';
    default:
      return '未知：缺少足够的实时检查结果（如仅确认 TCP 可达、Server 未提供实时探针），暂时无法判断是否可用。';
  }
}

export function stageStatusDescription(status: RemoteTargetStageStatus): string {
  switch (status) {
    case 'ok': return '通过：该阶段检查正常。';
    case 'blocked': return '阻断：该阶段暂时不可用，通常可以修复（离线、账号、连接或配置问题）。';
    case 'unsupported': return '未支持：当前能力组合不提供该能力或路径，重试不会恢复。';
    default: return '未知：没有拿到足够的检查结果，无法判定该阶段。';
  }
}

const STAGE_REASON_LABELS: Record<string, string> = {
  server_identity_missing: 'Server 身份缺失',
  workspace_unavailable: '工作区未选择或目录不可用',
  workspace_connector_revoked: '本地工作区已撤销',
  workspace_connector_offline: '本地工作区离线，Connector 未连接',
  workspace_transport_unsupported: '工作区传输方式不受支持',
  runner_unavailable: 'Harness / Agent 不可用',
  provider_unavailable: 'Provider 未选择',
  account_unavailable: '账号被禁用或缺少凭据证据',
  model_unavailable: '模型不在有效目录中',
  remote_tools_unsupported: '该 Harness 没有可验证的远程工具通道',
  native_launch_unavailable: '未验证该 Harness / 模型的原生启动能力',
  live_check_unavailable: 'Server 未提供这项实时检查',
  ssh_auth_unverified: 'SSH 仅确认 TCP 可达，尚未验证身份认证',
  ssh_probe_unavailable: 'SSH 连接源不可用',
  ssh_connection_read_failed: '读取 SSH 连接失败',
  ssh_connection_missing: 'SSH 连接主机未配置',
  ssh_route_cycle: 'SSH 跳板指向自身',
  ssh_jump_missing: 'SSH 跳板不可用',
  ssh_route_unverified: '多跳 SSH 路由需要端到端验证',
  ssh_destination_unverified: '跳板可达，但目标 SSH 尚未探测',
  ssh_tcp_unreachable: 'SSH TCP 不可达',
  target_workspace_changed: '工作区位置已变化，需要重新选择',
  account_probe_unavailable: '账号详情读取不可用',
  account_ref_invalid: '账号引用格式无效',
  account_not_found: '账号不存在',
  account_disabled: '账号已禁用',
  account_credential_missing: '账号没有可用凭据',
  account_policy_unavailable: '账号路由策略读取不可用',
  account_blocks_unavailable: '无法检查账号运行时封禁',
  account_runtime_blocked: '账号处于运行时封禁或冷却',
  account_exclusions_unavailable: '无法检查账号路由排除',
  account_routing_excluded: '账号被路由排除',
  account_quota_exhausted: '账号额度已耗尽',
  connector_session_offline: 'Connector 会话离线',
  connector_probe_failed: '读取 Connector 状态失败',
  connector_probe_unavailable: 'Connector 实时状态探针不可用'
};

export function stageReasonLabel(stage: Pick<RemotePreflightStage, 'code' | 'detail' | 'status'>): string {
  const code = String(stage.code || '').trim();
  if (code && STAGE_REASON_LABELS[code]) return STAGE_REASON_LABELS[code];
  if (!code && stage.detail && /[\u4e00-\u9fff]/.test(stage.detail)) return stage.detail;
  if (stage.detail) return stage.detail;
  return stage.status === 'ok' ? '' : stageStatusDescription(stage.status);
}
