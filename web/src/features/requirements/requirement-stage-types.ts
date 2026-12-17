export type RequirementStage = 'plan' | 'do' | 'review';
export type RequirementStageStatus = 'queued' | 'running' | 'paused' | 'blocked' | 'completed' | 'failed' | 'cancelled' | 'outcome_unknown';

export function outcomePending(item: { activeStageStatus?: RequirementStageStatus }): boolean {
  return item.activeStageStatus === 'outcome_unknown';
}

export interface StageAgentSpec {
  name: string;
  description?: string;
  developerInstructions?: string;
  provider: string;
  accountRef: string;
  model: string;
  reasoningEffort: string;
  serviceTier: string;
}

export interface RequirementWorkflow {
  plan: StageAgentSpec;
  do: StageAgentSpec;
  review: StageAgentSpec;
}

export interface StageIdentity {
  provider?: string;
  accountRef?: string;
  model?: string;
  reasoningEffort?: string;
  serviceTier?: string;
  evidenceSource?: string;
  sandbox?: 'readOnly' | 'workspaceWrite';
  approvalPolicy?: string;
  networkAccess?: boolean;
}

export interface StageSubagent {
  parentThreadId: string;
  threadId: string;
  role?: string;
  status?: string;
  model?: string;
  reasoningEffort?: string;
}

export interface RequirementStageRun {
  id: string;
  stage: RequirementStage;
  revision: number;
  attempt: number;
  generation?: number;
  status: RequirementStageStatus;
  recovery?: StageRecoveryEvidence & { nativeTurnId: string; treeSha: string; at: number; effectsReviewed: boolean };
  cursor?: number;
  boundaryTurnId?: string;
  boundarySha?: string;
  boundaryParent?: string;
  inputBoundarySha?: string;
  inputBoundaryParent?: string;
  unconfirmed?: { eventId: string; runId: string; seq: number; kind: string; at: number; nativeThreadId?: string };
  parentRunId?: string;
  candidateSha?: string;
  requested: StageAgentSpec;
  resolved?: StageIdentity;
  observed?: StageIdentity;
  sessionId?: string;
  turnId?: string;
  nativeThreadId?: string;
  outputSummary?: string;
  instruction?: string;
  currentAction?: string;
  nextAction?: string;
  lastActivityAt?: number;
  verdict?: 'approve' | 'changes_requested';
  blockedReason?: string;
  stepBlockage?: string;
  controlIntent?: unknown;
  deferredLoopId?: string;
  createdAt: number;
  updatedAt: number;
  subagents?: StageSubagent[];
}

export interface RequirementStageCatalog {
  provider: string;
  accountRef: string;
  models: Array<{ id: string; label: string; supportedEfforts: string[]; defaultEffort?: string }>;
  serviceTiers: string[];
  source: string;
}

export interface StageToolEvidence {
  requirementId: string;
  stageRunId: string;
  revision: number;
  turnId: string;
  cursor: number;
  unknownCount: number;
  firstUnknownSeq: number;
  pending: boolean;
  terminalUnknown: boolean;
  modelCheck?: 'matched' | 'mismatch' | 'unavailable';
  shellComparison?: {
    nativeCompleted: number;
    missing: number;
    missingAfterTerminal: number;
  };
}

interface StageProjection {
  nativeCommands: number;
  missingCommands: number;
  nativeCalls: number;
  completedAt: number;
  digest: string;
}

export interface StageRecoveryEvidence {
  failedCommands: number;
  projection?: StageProjection;
  mixedExit?: StageProjection & { nonzeroExits: number };
  interactive?: StageProjection & { terminalWrites: number; nonzeroExits: number; failedHooks: number };
  discardedPlan?: StageProjection & { draftSha256?: string; nonzeroExits: number; sandboxDenials: number; webSearches: number; discoveries: number };
}

export function recoverySummary({ projection, mixedExit, interactive, failedCommands, discardedPlan: plan }: StageRecoveryEvidence): string {
  if (plan) {
    return `原规划于 ${stageTime(plan.completedAt)} 结束，管理端写入失败，不采用原计划。执行和轮询共 ${plan.nativeCalls} 次，含 ${plan.sandboxDenials} 次沙箱拒绝（无进程回执）。取得 ${plan.nativeCommands} 条进程回执，其中 ${plan.nonzeroExits} 条非零退出，${plan.missingCommands} 条未写入管理端。另有 ${plan.webSearches} 次网页检索、${plan.discoveries} 次工具发现。`;
  }
  if (interactive) {
    return `管理端写入失败，原生轮次于 ${stageTime(interactive.completedAt)} 结束。核对了 ${interactive.nativeCalls} 次工具调用，含 ${interactive.terminalWrites} 次非空终端输入调用。${interactive.nativeCommands} 条命令中 ${interactive.nonzeroExits} 条非零退出，${interactive.missingCommands} 条缺少管理端退出回执。另有 ${interactive.failedHooks} 次前置钩子失败。请核对输入、进程和钩子的实际影响。`;
  }
  if (mixedExit) {
    return `管理端写入失败，原生轮次于 ${stageTime(mixedExit.completedAt)} 结束。执行和空轮询共 ${mixedExit.nativeCalls} 次。${mixedExit.nativeCommands} 条命令中 ${mixedExit.nonzeroExits} 条非零退出，${mixedExit.missingCommands} 条缺少管理端退出回执。请逐条核对实际影响。`;
  }
  if (!projection) return `已核实 ${failedCommands} 条迟到的失败回执。`;
  return `管理端写入失败，原生轮次于 ${stageTime(projection.completedAt)} 结束。已核对 ${projection.nativeCalls} 次工具调用，${projection.nativeCommands} 条命令均正常退出，其中 ${projection.missingCommands} 条未写入本轮时间线。`;
}

export interface StageFailurePreview extends StageRecoveryEvidence {
  eventId: string;
  treeSha: string;
  changedFiles: number;
}

export interface RequirementStageControlInput {
  recovery?: { expectedEventId: string; expectedTreeSha: string; expectedProjectionDigest?: string; effectsReviewed: true };
  expectedRevision: number;
  requestId: string;
  instruction?: string;
}

export function stageRequestId(): string {
  if (typeof crypto.randomUUID === 'function') return crypto.randomUUID();
  return 'stage-' + Array.from(crypto.getRandomValues(new Uint8Array(16)), (value) => value.toString(16).padStart(2, '0')).join('');
}

export const REQUIREMENT_STAGES: RequirementStage[] = ['plan', 'do', 'review'];
export const STAGE_NAME: Record<RequirementStage, string> = { plan: 'Plan · 规划', do: 'Do · 实施', review: 'Review · 独立审查' };
export const STAGE_STATUS: Record<RequirementStageStatus, string> = {
  queued: '等待执行', running: '执行中', paused: '已暂停', blocked: '受阻',
  completed: '阶段完成', failed: '执行失败', cancelled: '已取消', outcome_unknown: '结果待核对'
};
export const STAGE_COLOR: Record<RequirementStageStatus, string> = {
  queued: 'gold', running: 'processing', paused: 'warning', blocked: 'error',
  completed: 'success', failed: 'error', cancelled: 'default', outcome_unknown: 'orange'
};

export function stageError(error: unknown): { status?: number; message: string } {
  const value = error as { response?: { status?: number; data?: { error?: string | { message?: string }; message?: string } }; status?: number };
  const detail = value?.response?.data;
  const serverMessage = typeof detail?.error === 'string' ? detail.error : detail?.error?.message;
  return {
    status: value?.response?.status || value?.status,
    message: detail?.message || serverMessage || (error instanceof Error ? error.message : '请求失败，请重试读取当前状态')
  };
}

export function stageTime(value?: number): string {
  return value ? new Date(value).toLocaleString('zh-CN', { hour12: false }) : '尚未记录';
}
