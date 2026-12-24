import type {
  AccountActivityJob, AccountsListResponse, ActivityParamField, ActivityProbeResult,
  ScheduledTask, ScheduledTaskRecordsPage, ScheduledTaskSchedule, ScheduledTaskSchedulePreview,
  ScheduledTasksResponse
} from '@/types';
import { requestPluginControlJson } from './plugin-control-client';
import { isSameServerOrigin, type WebUiTransportTarget } from './webui-auth-transport';

const problems: Record<string, string> = {
  task_not_found: '任务已删除或不在此 Server，请刷新。',
  task_running: '任务仍在运行，结束后再操作。',
  task_changed: '任务已变更，请保留草稿内容，刷新后重新编辑。',
  task_limit_reached: '任务数量已达到上限。',
  scheduled_task_read_failed: '无法读取计划任务文件，请检查配置和权限。',
  schedule_invalid: '请检查触发时间、间隔或 Cron 表达式。',
  schedule_never_runs: '该规则没有可用的下次运行时间。',
  custom_command_missing: '请填写执行命令。'
};

// The profile ID is mutable. Pin all task operations (including activity
// selection and progress) to the endpoint verified when opening the editor.
export function scheduledTasksAPI(target: WebUiTransportTarget) {
  const root = '/v1/management/webui/';
  async function request<T>(path: string, body?: unknown, timeout = 15000): Promise<T> {
    const headers = new Headers();
    if (target.isRemote) {
      if (!target.remoteEndpoint || isSameServerOrigin(target.remoteEndpoint, window.location.origin)) {
        throw new Error('无法确认独立的远端 Server 地址，请重新选择设备。');
      }
      headers.set('x-aih-expected-endpoint', target.remoteEndpoint);
    }
    const init: RequestInit = { headers, redirect: 'error', signal: AbortSignal.timeout(timeout) };
    if (body !== undefined) {
      headers.set('Content-Type', 'application/json');
      init.method = 'POST';
      init.body = JSON.stringify(body);
    }
    try {
      const data = await requestPluginControlJson<T & { ok: boolean }>(root + path, init, target);
      if (!data.ok) throw new Error('Server 未确认操作结果，请刷新核对。');
      return data;
    } catch (error) {
      if (error instanceof Error && Object.prototype.hasOwnProperty.call(problems, error.message)) throw new Error(problems[error.message]);
      throw error;
    }
  }
  const action = (id: string, verb: 'toggle' | 'run' | 'delete', body: object = {}) =>
    request<{ accepted?: boolean; task?: ScheduledTask }>(`scheduled-tasks/${encodeURIComponent(id)}/${verb}`, body);
  return {
    list: () => request<ScheduledTasksResponse & { versionedEdits?: boolean }>('scheduled-tasks'),
    records: (days: number, taskId: string, page: { limit: number; offset: number }) => {
      const query = new URLSearchParams({ days: String(days), limit: String(page.limit), offset: String(page.offset) });
      if (taskId) query.set('taskId', taskId);
      return request<ScheduledTaskRecordsPage>(`scheduled-tasks/records?${query}`);
    },
    preview: (schedule: ScheduledTaskSchedule) => request<ScheduledTaskSchedulePreview>('scheduled-tasks/preview', { schedule }),
    save: async (input: Pick<ScheduledTask, 'name' | 'eventId' | 'eventParams' | 'schedule' | 'enabled'> & { id?: string; expectedUpdatedAt?: number }) => {
      const { task } = await request<{ task: ScheduledTask }>('scheduled-tasks', input);
      if (!task?.id || (input.id && task.id !== input.id)) throw new Error('未收到对应任务，请刷新核对。');
    },
    run: async (id: string) => {
      if (!(await action(id, 'run')).accepted) throw new Error('执行未确认，请刷新后查看记录。');
    },
    toggle: async (id: string, enabled: boolean) => {
      const { task } = await action(id, 'toggle', { enabled });
      if (task?.id !== id || task.enabled !== enabled) throw new Error('状态变更未确认，请刷新核对。');
    },
    remove: (id: string) => action(id, 'delete'),
    accounts: () => request<AccountsListResponse>('accounts/live'),
    params: (provider: string, actionId: string) => request<{ params: ActivityParamField[] }>(
      `account-activity/params?${new URLSearchParams({ provider, actionId })}`),
    probe: (provider: string, actionId: string) => request<ActivityProbeResult>('account-activity/probe', { providers: [provider], actionId }, 150000),
    start: (provider: string, actionId: string, params: Record<string, unknown>) =>
      request<{ job: AccountActivityJob }>('account-activity/run', { providers: [provider], actionId, params }),
    progress: (id: string) => request<{ job: AccountActivityJob }>(`account-activity/jobs/${encodeURIComponent(id)}`)
  };
}
