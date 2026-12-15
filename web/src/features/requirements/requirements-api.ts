import api from '@/services/api';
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

export interface RequirementSchedulerSettings {
  enabled: boolean;
  serverProfileId: string;
  serverLabel: string;
  provider: string;
  model: string;
	accountRef: string;
	reasoningEffort: string;
  serviceTier?: string;
	maxParallel: number;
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
	maxParallel: number;
	running: number;
  unconfirmed?: number;
  queued: number;
  ready: number;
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

export interface RequirementSubmitInput {
  message: string;
  reviewSummary: string;
  expectedRevision: number;
  expectedSnapshotSha: string;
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

async function inspectStageFailure(id: string, run: RequirementStageRun, requestId: string, target: WebUiTransportTarget) {
  const path = `/v0${BASE}/${encodeURIComponent(id)}/stage-runs/${encodeURIComponent(run.id)}/inspect-failure`;
  const result = await runBoundCommand<StageReceipt & { inspection: StageFailurePreview }>(path, 'requirement_stage', {
    expectedRevision: run.revision, requestId, recovery: { expectedEventId: run.unconfirmed?.eventId }
  }, target);
  const fact = result.inspection;
  if (result.requirement?.id !== id || result.requirement.executionRevision !== run.revision || result.run?.id !== run.id
    || result.run.status !== 'outcome_unknown' || !fact || !fact.eventId || fact.eventId !== run.unconfirmed?.eventId
    || !/^(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(fact.treeSha) || !Number.isSafeInteger(fact.failedCommands) || fact.failedCommands < 1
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
  stageRuns: async (id: string, signal?: AbortSignal): Promise<RequirementStageRun[]> => {
    const response = await api.get(`${BASE}/${encodeURIComponent(id)}/stage-runs`, { signal });
    return Array.isArray(response.data?.runs) ? response.data.runs : [];
  },
  controlStage: (id: string, runId: string, action: 'pause' | 'resume' | 'cancel', input: RequirementStageControlInput, target: WebUiTransportTarget) =>
    submitStage(id, runId, action, input, target),
  inspectStageFailure,
  retryReview: (id: string, runId: string, input: Pick<RequirementStageControlInput, 'expectedRevision' | 'requestId'> & { expectedSnapshotSha: string }, target: WebUiTransportTarget) =>
    submitStage(id, runId, 'retry-review', input, target),
  replanStage: (id: string, runId: string, input: RequirementStageControlInput & { instruction: string; targetStepIndex: number; workflow?: RequirementWorkflow }, target: WebUiTransportTarget) =>
    submitStage(id, runId, 'replan', input, target),
  load: async (): Promise<RequirementSnapshot> => {
    const response = await api.get(BASE);
    return snapshotFrom(response.data);
  },
  listServers: async (): Promise<ServerProfileView[]> => {
    const response = await api.get(`${BASE}/servers`);
    return Array.isArray(response.data?.servers) ? response.data.servers : [];
  },
  create: async (input: RequirementInput): Promise<Requirement> => {
    const response = await api.post(BASE, input);
    return response.data.requirement as Requirement;
  },
  update: async (id: string, patch: RequirementPatch): Promise<Requirement> => {
    const response = await api.patch(`${BASE}/${encodeURIComponent(id)}`, patch);
    return response.data.requirement as Requirement;
  },
  remove: async (id: string): Promise<void> => {
    await api.delete(`${BASE}/${encodeURIComponent(id)}`);
  },
  refine: async (id: string, workspace?: WorkWorkspaceOption): Promise<Requirement> => {
    const response = await api.post(`${BASE}/${encodeURIComponent(id)}/refine`, {
      workspacePath: workspace?.path || '',
      workspaceLabel: workspace?.label || '',
      workspaceKind: workspace?.kind || ''
    });
    return response.data.requirement as Requirement;
  },
  dispatch: async (id: string, workspace?: WorkWorkspaceOption): Promise<Requirement> => {
    const response = await api.post(`${BASE}/${encodeURIComponent(id)}/dispatch`, {
      workspacePath: workspace?.path || '',
      workspaceLabel: workspace?.label || '',
      workspaceKind: workspace?.kind || ''
    });
    return response.data.requirement as Requirement;
  },
  cancel: async (id: string): Promise<Requirement> => {
    const response = await api.post(`${BASE}/${encodeURIComponent(id)}/cancel`, {});
    return response.data.requirement as Requirement;
  },
  pause: async (id: string): Promise<Requirement> => {
    const response = await api.post(`${BASE}/${encodeURIComponent(id)}/pause`, {});
    return response.data.requirement as Requirement;
  },
  resume: async (id: string): Promise<Requirement> => {
    const response = await api.post(`${BASE}/${encodeURIComponent(id)}/resume`, {});
    return response.data.requirement as Requirement;
  },
  intervene: async (id: string, input: RequirementInterventionInput): Promise<Requirement> => {
    const response = await api.post(`${BASE}/${encodeURIComponent(id)}/interventions`, input);
    return response.data.requirement as Requirement;
  },
  prepareReviewSnapshot: async (id: string, input: { expectedRevision: number; message?: string }): Promise<Requirement> => {
    const response = await api.post(`${BASE}/${encodeURIComponent(id)}/review-snapshot`, input);
    return response.data.requirement as Requirement;
  },
  submit: async (id: string, input: RequirementSubmitInput): Promise<Requirement> => {
    const response = await api.post(`${BASE}/${encodeURIComponent(id)}/submit`, input);
    return response.data.requirement as Requirement;
  },
  getPublication: async (id: string): Promise<{ publication: SourcePublication; existing: boolean }> => {
    const response = await api.get(`${BASE}/${encodeURIComponent(id)}/publication`);
    return { publication: response.data.publication as SourcePublication, existing: Boolean(response.data.existing) };
  },
  publishSource: async (id: string, input: { expectedRevision: number; expectedSnapshotSha: string }): Promise<Requirement> => {
    const response = await api.post(`${BASE}/${encodeURIComponent(id)}/publication`, input);
    return response.data.requirement as Requirement;
  },
  eventPage: async (id: string, query: RequirementEventsQuery, signal?: AbortSignal): Promise<{ events: RequirementEvent[]; page: RequirementEventsPage }> => {
    const response = await api.get(`${BASE}/${encodeURIComponent(id)}/events`, { params: query, signal });
    return response.data;
  },
  events: async (id: string): Promise<RequirementEvent[]> => {
    const response = await api.get(`${BASE}/${encodeURIComponent(id)}/events`);
    return Array.isArray(response.data.events) ? response.data.events : [];
  },
  import: async (input: RequirementImportInput): Promise<{ count: number; requirements: Requirement[] }> => {
    const response = await api.post(`${BASE}/import`, input);
    return { count: Number(response.data.count) || 0, requirements: response.data.requirements || [] };
  },
  reorder: async (ids: string[]): Promise<RequirementSnapshot> => {
    const response = await api.post(`${BASE}/reorder`, { ids });
    return snapshotFrom(response.data);
  },
  updateScheduler: async (settings: Partial<RequirementSchedulerSettings>): Promise<RequirementSchedulerSettings> => {
    const response = await api.patch(`${BASE}/scheduler`, settings);
    return response.data.settings as RequirementSchedulerSettings;
  },
  runScheduler: async (): Promise<RequirementSchedulerStatus> => {
    const response = await api.post(`${BASE}/scheduler/run`, {});
    return response.data.status as RequirementSchedulerStatus;
  },
  watch: (handlers: {
    onSnapshot?: (snapshot: RequirementSnapshot) => void;
    onConnected?: () => void;
    onError?: () => void;
  }) => {
    const source = watchRequirementSnapshots(value => handlers.onSnapshot?.(snapshotFrom(value)), () => handlers.onError?.());
    source.onopen = () => handlers.onConnected?.();
    return source;
  }
};
