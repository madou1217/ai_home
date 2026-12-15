import type { WebUiTransportTarget } from '@/services/webui-auth-transport';
import type { Requirement, RequirementInput, RequirementPatch, RequirementSnapshot, WorkWorkspaceOption } from './requirements-api';
import { request, unconfirmed, version } from './requirement-request';

export async function loadBoard(target: WebUiTransportTarget): Promise<RequirementSnapshot> {
  const { snapshot } = await request(target, 'GET');
  if (!Array.isArray(snapshot?.requirements)) throw new Error('看板数据无效，请刷新核对。');
  return snapshot;
}

export async function createRequirement(input: RequirementInput, target: WebUiTransportTarget): Promise<Requirement> {
  const { requirement } = await request(target, 'POST', '', input);
  if (!requirement?.id || !Number.isSafeInteger(requirement.updatedAt)) throw new Error(unconfirmed);
  return requirement;
}

export async function updateRequirement(item: Requirement, patch: RequirementPatch, target: WebUiTransportTarget): Promise<Requirement> {
  const expectedUpdatedAt = version(item);
  const { requirement } = await request(target, 'PATCH', `/${encodeURIComponent(item.id)}`, { ...patch, expectedUpdatedAt });
  return checkedEdit(item, requirement);
}

export async function refineRequirement(item: Requirement, workspace: WorkWorkspaceOption | undefined, target: WebUiTransportTarget): Promise<Requirement> {
  const { requirement } = await request(target, 'POST', `/${encodeURIComponent(item.id)}/refine`, {
    expectedUpdatedAt: version(item), workspacePath: workspace?.path || '',
    workspaceLabel: workspace?.label || '', workspaceKind: workspace?.kind || ''
  });
  return checkedEdit(item, requirement);
}

export async function dispatchRequirement(item: Requirement, snapshot: RequirementSnapshot, target: WebUiTransportTarget): Promise<Requirement> {
  if (!snapshot.supportsVersionedDispatch) throw new Error('请先升级需求服务以支持派发版本校验。');
  const expectedUpdatedAt = version(item);
  const expectedSettingsUpdatedAt = snapshot.settings.updatedAt;
  if (!item.workflow && (!Number.isSafeInteger(expectedSettingsUpdatedAt) || expectedSettingsUpdatedAt <= 0)) {
    throw new Error('请先保存调度配置，刷新并核对执行账号。');
  }
  const { requirement } = await request(target, 'POST', `/${encodeURIComponent(item.id)}/dispatch`, {
    expectedUpdatedAt, expectedSettingsUpdatedAt: item.workflow ? undefined : expectedSettingsUpdatedAt
  });
  const result = checkedEdit(item, requirement);
  if (result.workspacePath !== item.workspacePath || result.workspaceKind !== item.workspaceKind ||
      (item.workflow ? !result.activeStageRunId || result.activeStageRunId === item.activeStageRunId : !result.sessionId)) {
    throw new Error(unconfirmed);
  }
  return result;
}

function checkedEdit(item: Requirement, requirement: Requirement) {
  if (requirement?.id !== item.id || !Number.isSafeInteger(requirement.updatedAt) || requirement.updatedAt <= item.updatedAt) {
    throw new Error(unconfirmed);
  }
  return requirement;
}

export async function removeRequirement(item: Requirement, target: WebUiTransportTarget): Promise<void> {
  await request(target, 'DELETE', `/${encodeURIComponent(item.id)}?expectedUpdatedAt=${version(item)}`);
}
