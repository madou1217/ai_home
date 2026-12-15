import { fetchAuthorizedWebUiResource, isTransportTargetStillValid, resolveActiveTransportTarget, type WebUiTransportTarget } from '@/services/webui-auth-transport';
import type { Requirement } from './requirements-api';
import type { RequirementStageRun } from './requirement-stage-types';

export interface StepIssueGroup {
  steps: number[];
  source?: RequirementStageRun;
  field?: string;
}

export interface StageInspection {
  verified: boolean;
  groups: StepIssueGroup[];
  truncated: boolean;
}

// Never infer a contributor from the most recent Do or from a localized error.
function groupIssues(issues: unknown[], requirement: Requirement, runs: RequirementStageRun[]): StepIssueGroup[] {
  const groups = new Map<string, StepIssueGroup>();
  let last = -1;
  for (const issue of issues) {
    if (!issue || typeof issue !== 'object' || Array.isArray(issue)) throw new Error('无效步骤');
    const { stepIndex, stageRunId, field } = issue as { stepIndex: number; stageRunId?: string; field?: string };
    if (!Number.isSafeInteger(stepIndex) || stepIndex <= last || requirement.steps[stepIndex]?.status !== 'done') throw new Error('步骤不匹配');
    last = stepIndex;
    let source: RequirementStageRun | undefined;
    if (stageRunId !== undefined || field !== undefined) {
      const found = runs.filter(run => run.id === stageRunId);
      if (!stageRunId || found.length !== 1 || found[0].stage !== 'do' || found[0].revision > (requirement.executionRevision || 0)
        || typeof field !== 'string' || !/^(?:requested|(?:resolved|observed)\.(?:provider|accountRef|model|reasoningEffort|serviceTier|evidenceSource))$/.test(field)) {
        throw new Error('原实施记录不匹配');
      }
      source = found[0];
    }
    const key = JSON.stringify([stageRunId, field]);
    const group = groups.get(key) || { steps: [] as number[], source, field };
    group.steps.push(stepIndex + 1);
    groups.set(key, group);
  }
  return [...groups.values()];
}

export async function readStageInspection(requirement: Requirement, active: RequirementStageRun, runs: RequirementStageRun[],
  target: WebUiTransportTarget, signal: AbortSignal): Promise<StageInspection> {
  const sameDevice = () => isTransportTargetStillValid(target) && resolveActiveTransportTarget().scopeKey === target.scopeKey;
  if (!sameDevice()) throw new Error('设备已切换');
  const deadline = AbortSignal.any([signal, AbortSignal.timeout(10000)]);
  const path = `/v0/webui/requirements/${encodeURIComponent(requirement.id)}/stage-runs/evidence`;
  const response = await fetchAuthorizedWebUiResource(path, { signal: deadline, mode: 'same-origin', cache: 'no-store', redirect: 'error' }, target);
  const data = await response.json();
  const view = data?.inspection;
  const verified = response.status === 200;
  if (deadline.aborted || !sameDevice() || !view || data.ok !== verified || data.stageIdentitiesVerified !== verified
    || view.requirementId !== requirement.id || view.updatedAt !== requirement.updatedAt || view.executionRevision !== requirement.executionRevision
    || view.stageRunId !== active.id || view.turnId !== active.turnId || view.candidateSha !== active.candidateSha
    || (verified ? data.executionRevision !== view.executionRevision || view.stepIssues !== undefined || view.truncated !== undefined
      : response.status !== 409 || data.error !== 'requirements_conflict')) throw new Error('无法核实当前修订');
  const issues = view.stepIssues === undefined ? [] : view.stepIssues;
  if (!Array.isArray(issues) || issues.length > 32 || (view.truncated !== undefined && (view.truncated !== true || issues.length !== 32))) {
    throw new Error('步骤核对结果无效');
  }
  return { verified, groups: groupIssues(issues, requirement, runs), truncated: view.truncated === true };
}
