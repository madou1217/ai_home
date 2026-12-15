import { checkWebUiAuthFailure } from '@/services/api';
import { fetchAuthorizedWebUiResource, isTransportTargetStillValid, resolveActiveTransportTarget, type WebUiTransportTarget } from '@/services/webui-auth-transport';
import type { Requirement, RequirementInput, RequirementPatch, RequirementSnapshot, WorkWorkspaceOption } from './requirements-api';

const base = '/v0/webui/requirements';
const unconfirmed = '无法确认操作结果，请在原设备刷新核对，勿重复提交。';
export class RequirementEditConflict extends Error {}

// Bind before validation, not in an interceptor that resolves the active device
// later. A lost response is not permission to replay a write on either device.
async function request(target: WebUiTransportTarget, method: 'GET' | 'POST' | 'PATCH' | 'DELETE', suffix = '', body?: unknown) {
  const checkDevice = () => {
    if (!isTransportTargetStillValid(target) || resolveActiveTransportTarget().scopeKey !== target.scopeKey) {
      throw new Error('设备已切换，请在原设备核对需求。');
    }
  };
  checkDevice();
  const failure = method === 'GET' ? '无法读取需求，请刷新看板。' : unconfirmed;
  const response = await fetchAuthorizedWebUiResource(base + suffix, {
    method, mode: 'same-origin', cache: 'no-store', redirect: 'error', signal: AbortSignal.timeout(30000),
    ...(body ? { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) } : {})
  }, target).catch(() => { throw new Error(failure); });
  const data = await response.json().catch(() => null);
  checkDevice();
  if (!response.ok) {
    checkWebUiAuthFailure(response.status, data, target.isRemote ? target.serverId : '');
    if (response.status === 404 || (response.status === 409 && data?.error === 'requirements_edit_conflict')) {
      throw new RequirementEditConflict('需求已变更或删除，请刷新核对。');
    }
    throw new Error(typeof data?.message === 'string' ? data.message : `操作失败（HTTP ${response.status}）`);
  }
  if (data?.ok !== true) throw new Error(failure);
  return data;
}

function version(item: Requirement) {
  if (!Number.isSafeInteger(item.updatedAt) || item.updatedAt <= 0) throw new RequirementEditConflict('需求缺少版本，请刷新核对。');
  return item.updatedAt;
}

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
