import { listServers, runScheduler, updateScheduler } from './requirement-scheduler-request';
import { request, unconfirmed } from './requirement-request';
import { getPublication, prepareReviewSnapshot, publishSource, submitReview } from './requirement-delivery-request';
import { createRequirement, dispatchRequirement, loadBoard, refineRequirement, removeRequirement, updateRequirement } from './requirement-editor-request';
import { runBoundCommand } from '@/services/bound-command';
import { fetchAuthorizedWebUiResource, isTransportTargetStillValid, resolveActiveTransportTarget, type WebUiTransportTarget } from '@/services/webui-auth-transport';
import type { RequirementEventsPage, RequirementEventsQuery } from './requirement-timeline-types';
import { watchRequirementSnapshots } from './requirement-snapshot-stream';
import type { StageToolEvidence, StageFailurePreview, RequirementStage, RequirementStageCatalog, RequirementStageControlInput, RequirementStageRun, RequirementStageStatus, RequirementWorkflow } from './requirement-stage-types';

export type RequirementStatus =
  | 'idea'
  | 'ready'
  | 'queued'
  | 'running'
  | 'waiting'
  | 'paused'
  | 'completed'
  | 'review'
  | 'done'
  | 'blocked'
  | 'archived';

export type RequirementMode = 'plan' | 'goal' | 'loop';

export interface RequirementStep {
  id?: string;
  index?: number;
  text: string;
  status: 'pending' | 'running' | 'done' | 'blocked';
  startedAt?: number;
  completedAt?: number;
  inputSummary?: string;
  outputSummary?: string;
  blockedReason?: string;
  reportStageRunId?: string;
}

export type RequirementInterventionType = 'clarify' | 'correct' | 'rework';

export interface RequirementIntervention {
  id?: string;
  requestId?: string;
  previousSteps?: RequirementStep[];
  type: RequirementInterventionType;
  message: string;
  targetStepIndex: number;
  revision?: number;
  at?: number;
  createdAt?: number;
  actor?: string;
  status?: string;
  appliedAt?: number;
  fromRevision?: number;
  toRevision?: number;
  author?: string;
}

export interface RequirementInterventionInput {
  requestId: string;
  type: RequirementInterventionType;
  message: string;
  targetStepIndex: number;
}

export interface RequirementReviewSnapshot {
  commitSha: string;
  treeSha: string;
  baseSha: string;
  message: string;
  mode: string;
  revision: number;
  createdAt: number;
  files: Array<{ status: string; path: string }>;
  totalFiles: number;
  filesTruncated: boolean;
}

export interface SourcePublication {
  sourceRef: string;
  sourceCommit: string;
  sourceTree: string;
  candidateSha: string;
  revision: number;
  operationId: string;
  receiptRef: string;
  publishedAt: number;
}

export interface Requirement {
  id: string;
  title: string;
  description: string;
  status: RequirementStatus;
  priority: number;
  position: number;
  /** /ui/work（Work）里的项目路径或远程工作区影子路径。 */
	workspacePath: string;
	workspaceLabel: string;
	workspaceKind: string;
	assignedProvider: string;
	assignedHarness: string;
	assignedExecution: string;
	assignedServerProfileId: string;
	assignedServerLabel: string;
	assignedAccountRef: string;
	assignedModel: string;
	assignedEffort: string;
  assignedServiceTier?: string;
	assignedAt: number;
	mode: RequirementMode;
  parallel: boolean;
  steps: RequirementStep[];
  refinedAt: number;
  progress: number;
  progressNote: string;
  sessionId: string;
  turnId: string;
  loopCount: number;
  lastError: string;
  source: string;
  createdAt: number;
  updatedAt: number;
  startedAt: number;
  completedAt: number;
  commitSha: string;
  commitMessage: string;
  commitMode: string;
  commitError: string;
  submittedAt: number;
  reviewSummary?: string;
  reviewedAt?: number;
  reviewedRevision?: number;
  reviewedCommitSha?: string;
  reviewedCommitMode?: string;
  reviewSnapshot?: RequirementReviewSnapshot;
  publication?: SourcePublication;
  currentStepIndex?: number;
  currentAction?: string;
  nextAction?: string;
  executionRevision?: number;
  interventions?: RequirementIntervention[];
  dependsOn?: string[];
  requirePublishedDependencies?: boolean;
  workflow?: RequirementWorkflow | null;
  activeStageRunId?: string;
  activeStage?: RequirementStage;
  activeStageStatus?: RequirementStageStatus;
  reviewVerdict?: 'approve' | 'changes_requested';
  workspaceBlockedBy?: string;
  stageAccountIssue?: string;
}

export type RequirementAgentRoleId =
  | 'orchestrator'
  | 'planner'
  | 'backend'
  | 'executor'
  | 'frontend'
  | 'reviewer'
  | 'tester'
  | 'explorer';

export interface RequirementAgentEntry {
  enabled: boolean;
  model: string;
  effort: string;
  description?: string;
  instructions?: string;
}

export interface RequirementOrchestrationSchedulerPolicy {
  minEffort: string;
  maxEffort: string;
  defaultEffort: string;
  maxParallelAgents: number;
  dynamicEffort: boolean;
  skipPlannerForSimpleTasks: boolean;
  requireReviewForCriticalTasks: boolean;
  requireTests: boolean;
  speed: 'standard' | 'fast';
}

export interface RequirementDynamicEffortRule {
  complexity: string;
  label: string;
  planner: string;
  executor: string;
  reviewer: string;
}

export interface RequirementOrchestrationProfile {
  agents: Record<RequirementAgentRoleId, RequirementAgentEntry>;
  scheduler: RequirementOrchestrationSchedulerPolicy;
  dynamicEffortMatrix: RequirementDynamicEffortRule[];
}

export type RequirementOrchestrationMode = 'single' | 'custom';

export interface RequirementSchedulerOrchestration {
  mode: RequirementOrchestrationMode;
  profile: RequirementOrchestrationProfile;
}

export interface RequirementOrchestrationRoleMeta {
  id: RequirementAgentRoleId;
  label: string;
  title: string;
  duty: string;
  isPrimary?: boolean;
  defaultDescription: string;
  defaultInstructions: string;
}

export interface RequirementOrchestrationModelOption {
  id: string;
  providers: string[];
  routable: boolean;
  isAlias?: boolean;
  supportedEfforts: string[];
  effortDeclared: boolean;
  embeddedEffort?: string;
}

export interface RequirementOrchestrationCatalog {
  models: RequirementOrchestrationModelOption[];
  allEfforts: string[];
}

export interface RequirementOrchestrationPresets {
  recommended: RequirementOrchestrationProfile;
  default: RequirementOrchestrationProfile;
  roles: RequirementOrchestrationRoleMeta[];
}

export interface RequirementOrchestrationCatalogResponse {
  ok: boolean;
  catalog: RequirementOrchestrationCatalog;
  presets: RequirementOrchestrationPresets;
}

export interface RequirementSchedulerSettings {
  enabled: boolean;
  serverProfileId: string;
  serverLabel: string;
  provider: string;
  model: string;
	accountRef: string;
	reasoningEffort: string;
  serviceTier?: string;
  dynamicParallel?: boolean;
  maxParallel: number;
  orchestration?: RequirementSchedulerOrchestration;
	updatedAt: number;
}

export interface RequirementSchedulerStatus {
  enabled: boolean;
  serverProfileId: string;
  serverLabel: string;
  provider: string;
  model: string;
	accountRef: string;
	reasoningEffort: string;
  serviceTier?: string;
  dynamicParallel?: boolean;
  maxParallel: number;
  effectiveParallel?: number;
  running: number;
  unconfirmed?: number;
  queued: number;
  ready: number;
  pendingAcceptance?: number;
  pendingPublication?: number;
  pendingRework?: number;
  workspaceBlocked?: number;
  orchestrationMode?: RequirementOrchestrationMode;
  orchestrationEnabledRoles?: string[];
  orchestrationRoleModels?: Record<string, string>;
  lastRun: number;
  lastError: string;
}

export interface ServerProfileView {
  id: string;
  label: string;
  endpoint: string;
  active: boolean;
}

export interface RequirementSnapshot {
  supportsPublishedDependencies?: boolean;
  supportsVersionedEdits?: boolean;
  supportsVersionedDispatch?: boolean;
  supportsVersionedScheduler?: boolean;
  supportsDynamicParallel?: boolean;
  supportsAtomicReview?: boolean;
  supportsSchedulerOrchestration?: boolean;
  supportsDeliveryClosure?: boolean;
  requirements: Requirement[];
  settings: RequirementSchedulerSettings;
  scheduler: RequirementSchedulerStatus;
  generatedAt: number;
}

export interface RequirementEvent {
  id: string;
  sequence?: number;
  requirementId: string;
  kind: string;
  message: string;
  at: number;
  stepIndex?: number;
  stepStatus?: RequirementStep['status'];
  progress?: number;
  revision?: number;
  actor?: string;
  actorSource?: string;
  reviewRunId?: string;
  stage?: RequirementStage;
  stageRunId?: string;
  turnId?: string;
}

export interface RequirementInput {
  requirePublishedDependencies?: boolean;
  title: string;
  description?: string;
  status?: RequirementStatus;
  priority?: number;
  workspacePath?: string;
  workspaceLabel?: string;
  workspaceKind?: string;
  mode?: RequirementMode;
  parallel?: boolean;
  steps?: RequirementStep[];
  dependsOn?: string[];
  workflow?: RequirementWorkflow | null;
}

export interface RequirementPatch {
  requirePublishedDependencies?: boolean;
  title?: string;
  description?: string;
  status?: RequirementStatus;
  priority?: number;
  position?: number;
  workspacePath?: string;
  workspaceLabel?: string;
  workspaceKind?: string;
  mode?: RequirementMode;
  parallel?: boolean;
  steps?: RequirementStep[];
  dependsOn?: string[];
  workflow?: RequirementWorkflow | null;
}

export interface RequirementImportInput {
  format: string;
  content: string;
  workspacePath?: string;
  workspaceLabel?: string;
  workspaceKind?: string;
}

/** 与 /ui/work（Work）同源的工作区选项。 */
export interface WorkWorkspaceOption {
  path: string;
  label: string;
  kind: 'local' | 'ssh' | 'connector';
  detail?: string;
}

const BASE = '/webui/requirements';

function snapshotFrom(payload: any): RequirementSnapshot {
  const data = payload?.snapshot || payload || {};
  return {
    supportsPublishedDependencies: data.supportsPublishedDependencies === true,
    supportsVersionedEdits: data.supportsVersionedEdits === true,
    supportsVersionedDispatch: data.supportsVersionedDispatch === true,
    supportsVersionedScheduler: data.supportsVersionedScheduler === true && Number.isSafeInteger(data.settings?.updatedAt) && data.settings.updatedAt >= 0,
    supportsDynamicParallel: data.supportsDynamicParallel === true,
    supportsAtomicReview: data.supportsAtomicReview === true,
    supportsSchedulerOrchestration: data.supportsSchedulerOrchestration === true,
    supportsDeliveryClosure: data.supportsDeliveryClosure === true,
    requirements: Array.isArray(data.requirements) ? data.requirements : [],
		settings: data.settings || { enabled: true, serverProfileId: '', serverLabel: '', provider: '', model: '', accountRef: '', reasoningEffort: '', maxParallel: 2, updatedAt: 0 },
		scheduler: data.scheduler || { enabled: true, serverProfileId: '', serverLabel: '', provider: '', model: '', accountRef: '', reasoningEffort: '', maxParallel: 2, running: 0, queued: 0, ready: 0, lastRun: 0, lastError: '' },
    generatedAt: Number(data.generatedAt) || Date.now()
  };
}

// A receipt describes the completed command, not the whole live card. The
// board reloads the authoritative snapshot rather than applying a stale copy.
interface StageReceipt {
  requirement: Pick<Requirement, 'id' | 'executionRevision'>;
  run: Pick<RequirementStageRun, 'id' | 'status'>;
}

// A discarded Plan can contain both nonzero exits and denied calls.
// Never interpret it as Do's all-success command ledger or vice versa.
function validFailureEvidence(fact: StageFailurePreview, run: RequirementStageRun): boolean {
  const plan = fact.discardedPlan;
  if (run.stage === 'plan') {
    const bounded = (n: number) => Number.isSafeInteger(n) && n >= 0 && n <= 32768;
    if (!plan || fact.projection !== undefined || fact.changedFiles !== 0 || !run.cursor
      || !bounded(plan.nonzeroExits) || plan.nonzeroExits > plan.nativeCommands
      || !bounded(plan.sandboxDenials) || plan.sandboxDenials > 1 || !bounded(plan.webSearches) || !bounded(plan.discoveries)
      || !bounded(plan.nativeCalls) || plan.nativeCalls < plan.nativeCommands + plan.sandboxDenials
      || plan.nativeCommands - plan.missingCommands > run.cursor) return false;
  } else if (run.stage !== 'do' || plan !== undefined) return false;
  const terminal = fact.interactive;
  if (terminal !== undefined && (!terminal || plan !== undefined || fact.projection !== undefined || !run.cursor
    || !Number.isSafeInteger(terminal.terminalWrites) || terminal.terminalWrites < 1 || terminal.failedHooks !== 1
    || !Number.isSafeInteger(terminal.nonzeroExits) || terminal.nonzeroExits < 0 || terminal.nonzeroExits >= terminal.nativeCommands
    || terminal.nativeCalls > 32768 || terminal.terminalWrites > terminal.nativeCalls - terminal.nativeCommands
    || terminal.nativeCommands - terminal.missingCommands > run.cursor)) return false;
  const mixed = fact.mixedExit;
  if (mixed !== undefined && (!mixed || plan !== undefined || terminal !== undefined || fact.projection !== undefined
    || !Number.isSafeInteger(run.attempt) || run.attempt < 2 || run.generation !== run.attempt
    || typeof run.parentRunId !== 'string' || !run.parentRunId.trim()
    || typeof run.inputBoundaryParent !== 'string' || !/^(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(run.inputBoundaryParent)
    || !run.cursor || !Number.isSafeInteger(run.cursor) || mixed.nativeCommands - mixed.missingCommands > run.cursor
    || mixed.nativeCalls > 32768 || mixed.completedAt > Date.now()
    || !Number.isSafeInteger(mixed.nonzeroExits) || mixed.nonzeroExits < 1 || mixed.nonzeroExits >= mixed.nativeCommands)) return false;
  const p = plan ?? terminal ?? mixed ?? fact.projection;
  if (p === undefined) return Boolean(run.inputBoundaryParent) && fact.failedCommands > 0;
  const heldAt = run.unconfirmed?.at;
  if (!p || typeof p !== 'object' || !heldAt || !Number.isSafeInteger(heldAt) || heldAt <= 0) return false;
  if (plan?.draftSha256 !== undefined) {
    if (typeof plan.draftSha256 !== 'string' || !/^[0-9a-f]{64}$/.test(plan.draftSha256)
      || p.missingCommands !== 0 || p.nativeCalls !== p.nativeCommands || plan.webSearches !== 0
      || plan.nonzeroExits !== 0 || plan.sandboxDenials !== 0 || !Number.isSafeInteger(run.createdAt)
      || run.createdAt <= 0 || p.completedAt < run.createdAt || p.completedAt >= heldAt) return false;
  } else if (p.missingCommands <= 0 || p.completedAt <= heldAt || 'draftSha256' in p) return false;
  return Boolean(fact.failedCommands === 0
    && Number.isSafeInteger(p.nativeCalls) && Number.isSafeInteger(p.nativeCommands) && Number.isSafeInteger(p.missingCommands)
    && p.nativeCalls >= p.nativeCommands && p.nativeCommands > p.missingCommands
    && Number.isSafeInteger(p.completedAt)
    && typeof p.digest === 'string' && /^[0-9a-f]{64}$/.test(p.digest));
}

async function inspectStageFailure(id: string, run: RequirementStageRun, requestId: string, target: WebUiTransportTarget) {
  const path = `/v0${BASE}/${encodeURIComponent(id)}/stage-runs/${encodeURIComponent(run.id)}/inspect-failure`;
  const result = await runBoundCommand<StageReceipt & { inspection: StageFailurePreview }>(path, 'requirement_stage', {
    expectedRevision: run.revision, requestId, recovery: { expectedEventId: run.unconfirmed?.eventId }
  }, target);
  const fact = result.inspection;
  if (result.requirement?.id !== id || result.requirement.executionRevision !== run.revision || result.run?.id !== run.id
    || result.run.status !== 'outcome_unknown' || !fact || !fact.eventId || fact.eventId !== run.unconfirmed?.eventId
    || !/^(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(fact.treeSha) || !Number.isSafeInteger(fact.failedCommands) || !validFailureEvidence(fact, run)
    || !Number.isSafeInteger(fact.changedFiles) || fact.changedFiles < 0) {
    throw new Error('核对回执不匹配，请刷新原阶段记录');
  }
  return fact;
}

async function submitStage(id: string, runId: string, action: 'pause' | 'cancel' | 'resume' | 'retry-review' | 'replan', input: RequirementStageControlInput, target: WebUiTransportTarget) {
  const path = `/v0${BASE}/${encodeURIComponent(id)}/stage-runs/${encodeURIComponent(runId)}/${action}`;
  const result = await runBoundCommand<StageReceipt>(path, 'requirement_stage', input, target);
  if (result.requirement?.id !== id || !result.run?.id || !result.run.status
      || (action !== 'resume' && action !== 'retry-review' && result.run.id !== runId)
      || (input.recovery && result.run.status !== 'failed')
      || (action === 'replan' && result.requirement.executionRevision !== input.expectedRevision + 1)) {
    throw new Error('阶段操作回执与目标不一致，请刷新阶段记录核对');
  }
  return result;
}

async function readStageCatalog(accountRef: string, target: WebUiTransportTarget, signal: AbortSignal) {
  const query = new URLSearchParams({ provider: 'codex', accountRef });
  const path = `/v0${BASE}/stage-catalog?${query}`;
  const deadline = AbortSignal.any([signal, AbortSignal.timeout(35000)]);
  // Switching A → B → A cancels polling, not the original native read. Only
  // retry an explicitly rejected catalog GET, never a stage command.
  for (let attempt = 0; ; attempt++) {
    deadline.throwIfAborted();
    try {
      return await runBoundCommand<RequirementStageCatalog>(path, 'requirement_catalog', undefined, target, fetch, deadline);
    } catch (error) {
      const response = (error as { response?: { status: number; data?: { error?: string } } })?.response;
      if (response?.status !== 429 || response.data?.error !== 'stage_busy' || attempt >= 8) throw error;
      await new Promise(resolve => setTimeout(resolve, Math.min(125 * 2 ** attempt, 1000)));
    }
  }
}

async function historicalTools(id: string, run: RequirementStageRun, target: WebUiTransportTarget, signal: AbortSignal): Promise<StageToolEvidence> {
  const sameDevice = () => isTransportTargetStillValid(target) && resolveActiveTransportTarget().scopeKey === target.scopeKey;
  if (!sameDevice()) throw new Error('设备已切换');
  if (!Number.isSafeInteger(run.cursor) || (run.cursor ?? 0) < 1) throw new Error('原始回执游标无效');
  const deadline = AbortSignal.any([signal, AbortSignal.timeout(10000)]);
  const path = `/v0${BASE}/${encodeURIComponent(id)}/stage-runs/${encodeURIComponent(run.id)}/tool-evidence`;
  const response = await fetchAuthorizedWebUiResource(path, { signal: deadline, mode: 'same-origin', cache: 'no-store', redirect: 'error' }, target);
  if (!response.ok) throw new Error('无法读取原始回执');
  const data = await response.json();
  const value = data?.evidence;
  const shell = value?.shellComparison;
  if (shell !== undefined && (!shell || !run.observed?.model || run.status !== 'failed' || value.terminalUnknown !== true
    || !Number.isSafeInteger(shell.nativeCompleted) || shell.nativeCompleted < 1 || shell.nativeCompleted > 32768
    || !Number.isSafeInteger(shell.missing) || shell.missing < 0 || shell.missing > shell.nativeCompleted
    || !Number.isSafeInteger(shell.missingAfterTerminal) || shell.missingAfterTerminal < 0 || shell.missingAfterTerminal > shell.missing)) {
    throw new Error('终端命令核对结果无效');
  }
  if (deadline.aborted || !sameDevice() || data?.ok !== true || !value || value.requirementId !== id || value.stageRunId !== run.id
    || value.revision !== run.revision || value.turnId !== run.turnId || value.cursor !== run.cursor
    || typeof value.pending !== 'boolean' || typeof value.terminalUnknown !== 'boolean'
    || (value.modelCheck !== undefined && (run.observed?.model || !['matched', 'mismatch', 'unavailable'].includes(value.modelCheck)))
    || !Number.isSafeInteger(value.unknownCount) || value.unknownCount < 0 || value.unknownCount >= value.cursor
    || !Number.isSafeInteger(value.firstUnknownSeq) || value.firstUnknownSeq < 0 || value.firstUnknownSeq >= value.cursor
    || (value.unknownCount === 0) !== (value.firstUnknownSeq === 0)) throw new Error('原始回执与选中记录不匹配');
  return value;
}

export const requirementsAPI = {
  historicalTools,
  stageCatalog: readStageCatalog,
  stageRuns: async (id: string, device: WebUiTransportTarget, signal: AbortSignal): Promise<{ runs: RequirementStageRun[]; supportsPlanRecovery: boolean }> => {
    const { runs, supportsPlanRecovery } = await request(device, 'GET', `/${encodeURIComponent(id)}/stage-runs`, undefined, { signal });
    if (!Array.isArray(runs)) throw new Error('未取得阶段记录，请在原设备刷新。');
    return { runs, supportsPlanRecovery: supportsPlanRecovery === true };
  },
  controlStage: (id: string, runId: string, action: 'pause' | 'resume' | 'cancel', input: RequirementStageControlInput, target: WebUiTransportTarget) =>
    submitStage(id, runId, action, input, target),
  inspectStageFailure,
  retryReview: (id: string, runId: string, input: Pick<RequirementStageControlInput, 'expectedRevision' | 'requestId'> & { expectedSnapshotSha: string }, target: WebUiTransportTarget) =>
    submitStage(id, runId, 'retry-review', input, target),
  replanStage: (id: string, runId: string, input: RequirementStageControlInput & { instruction: string; targetStepIndex: number; workflow?: RequirementWorkflow }, target: WebUiTransportTarget) =>
    submitStage(id, runId, 'replan', input, target),
  load: async (target: WebUiTransportTarget): Promise<RequirementSnapshot> => snapshotFrom(await loadBoard(target)),
  listServers,
  create: createRequirement,
  update: updateRequirement,
  remove: removeRequirement,
  refine: refineRequirement,
  dispatch: dispatchRequirement,
  controlExecution: async (item: Requirement, action: 'pause' | 'resume' | 'cancel', device: WebUiTransportTarget): Promise<void> => {
    const { requirement } = await request(device, 'POST', `/${encodeURIComponent(item.id)}/${action}`, {}, { timeoutMs: 120000 });
    if (requirement?.id !== item.id || requirement.workflow || requirement.workspacePath !== item.workspacePath
      || (item.sessionId && requirement.sessionId !== item.sessionId)
      || (action === 'cancel' && requirement.status !== 'idea') || (action === 'pause' && requirement.status !== 'paused')) {
      throw new Error(unconfirmed);
    }
  },
  intervene: async (item: Requirement, input: RequirementInterventionInput, device: WebUiTransportTarget): Promise<Requirement> => {
    const { requirement } = await request(device, 'POST', `/${encodeURIComponent(item.id)}/interventions`, input);
    const receipt = requirement?.interventions?.find((entry: RequirementIntervention) => entry.requestId === input.requestId);
    if (requirement?.id !== item.id || requirement.sessionId !== item.sessionId || !receipt
      || receipt.type !== input.type || receipt.message !== input.message.trim() || receipt.targetStepIndex !== input.targetStepIndex
      || receipt.fromRevision !== (item.executionRevision || 1) || receipt.toRevision !== requirement.executionRevision) throw new Error(unconfirmed);
    return requirement;
  },
  prepareReviewSnapshot,
  submit: submitReview,
  getPublication,
  publishSource,
  eventPage: async (id: string, query: RequirementEventsQuery, device: WebUiTransportTarget, signal: AbortSignal): Promise<{ events: RequirementEvent[]; page: RequirementEventsPage }> => {
    const params = new URLSearchParams();
    for (const [key, value] of Object.entries(query)) if (value !== undefined) params.set(key, String(value));
    return request(device, 'GET', `/${encodeURIComponent(id)}/events?${params}`, undefined, { signal });
  },
  import: async (input: RequirementImportInput, device: WebUiTransportTarget): Promise<{ count: number; requirements: Requirement[] }> => {
    const { count, requirements } = await request(device, 'POST', '/import', input);
    if (!Array.isArray(requirements) || count !== requirements.length || requirements.some(item => !item?.id)) throw new Error(unconfirmed);
    return { count, requirements };
  },
  reorder: async (ids: string[], device: WebUiTransportTarget): Promise<void> => {
    const { snapshot } = await request(device, 'POST', '/reorder', { ids });
    if (!Array.isArray(snapshot?.requirements)) throw new Error(unconfirmed);
  },
  updateScheduler,
  runScheduler,
  getOrchestrationCatalog: async (device: WebUiTransportTarget): Promise<RequirementOrchestrationCatalogResponse> => {
    const data = await request(device, 'GET', '/orchestration-catalog', undefined, { timeoutMs: 20000 });
    return data as RequirementOrchestrationCatalogResponse;
  },
  watch: (handlers: {
    onSnapshot?: (snapshot: RequirementSnapshot) => void;
    onConnected?: () => void;
    onError?: () => void;
  }, target: WebUiTransportTarget) => {
    const source = watchRequirementSnapshots(value => handlers.onSnapshot?.(snapshotFrom(value)), () => handlers.onError?.(), target);
    source.onopen = () => handlers.onConnected?.();
    return source;
  }
};
