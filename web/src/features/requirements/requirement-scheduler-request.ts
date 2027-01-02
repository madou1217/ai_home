import type { WebUiTransportTarget } from '@/services/webui-auth-transport';
import { request, unconfirmed } from './requirement-request';
import type { RequirementSchedulerSettings, RequirementSchedulerStatus, ServerProfileView } from './requirements-api';

export async function listServers(target: WebUiTransportTarget): Promise<ServerProfileView[]> {
  const { servers } = await request(target, 'GET', '/servers');
  if (!Array.isArray(servers)) throw new Error('无法读取执行服务器列表');
  return servers;
}

export async function updateScheduler(settings: RequirementSchedulerSettings, target: WebUiTransportTarget): Promise<RequirementSchedulerSettings> {
  if (!Number.isSafeInteger(settings.updatedAt) || settings.updatedAt < 0) throw new Error('请刷新调度配置');
  const { settings: saved } = await request(target, 'PATCH', '/scheduler', settings);
  if (!Number.isSafeInteger(saved?.updatedAt) || saved.updatedAt <= settings.updatedAt
    || saved.enabled !== settings.enabled || saved.serverProfileId !== settings.serverProfileId
    || saved.provider !== settings.provider || saved.model !== settings.model || saved.accountRef !== settings.accountRef
    || (settings.dynamicParallel === undefined ? saved.dynamicParallel === true : saved.dynamicParallel !== settings.dynamicParallel)
    || saved.maxParallel !== settings.maxParallel
    || (settings.orchestration && (saved.orchestration?.mode !== settings.orchestration.mode || saved.orchestration?.driveMode !== settings.orchestration.driveMode))) {
    throw new Error(unconfirmed);
  }
  return saved;
}

export async function runScheduler(target: WebUiTransportTarget): Promise<RequirementSchedulerStatus> {
  const { summary, status, statusUnavailable } = await request(target, 'POST', '/scheduler/run', {}, { timeoutMs: 120000 });
  if (!Number.isSafeInteger(summary?.lastRun) || summary.lastRun < 0) throw new Error(unconfirmed);
  if (statusUnavailable === true) {
    const outcome = summary.lastRun ? '调度已返回' : '调度器已在运行，未启动新一轮';
    throw new Error(`${outcome}，暂时无法读取最新状态。请刷新看板核对，勿重复运行。`);
  }
  if (!summary.lastRun) throw new Error('调度器已在运行，未启动新一轮。');
  if (typeof status?.enabled !== 'boolean') throw new Error(unconfirmed);
  return status;
}
