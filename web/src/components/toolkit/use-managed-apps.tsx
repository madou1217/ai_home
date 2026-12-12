import { useCallback, useEffect, useRef, useState } from 'react';
import { message } from 'antd';
import { useDeviceOperationScope } from '@/hooks/use-device-operation-scope';
import { accountsAPI, toolkitAPI } from '@/services/api';
import { useWebUiTaskQueue } from '@/services/webui-task-queue';
import type {
  Account,
  ManagedAppItem,
  ManagedAppsResponse,
  ToolkitLifecycleAction,
  WebUiTask
} from '@/types';
import { getAppUpdateActionPresentation } from '@/features/app-install/app-install-presentation';
import AppActionConfirmContent, { type AppActionProxyOption } from './AppActionConfirmContent';
import { LIFECYCLE_ACTION_LABELS } from './lifecycle-presentation';
import { toolkitRequestError as requestError } from './request-error';

export const APP_CATEGORIES = [
  { label: '全部', value: 'ALL' },
  { label: 'CLI 编程', value: 'CLI Code' },
  { label: '桌面客户端', value: 'Desktop' },
  { label: 'IDE 扩展', value: 'IDE' }
];

type AppAction = ToolkitLifecycleAction;
type PendingAction = { phase: 'planning' | 'submitted'; jobId?: string };

function lifecycleKind(app: ManagedAppItem): 'cli' | 'desktop' {
  return app.type === 'cli' ? 'cli' : 'desktop';
}

const actionLabel = (action: AppAction) => LIFECYCLE_ACTION_LABELS[action];
const actionKey = (app: ManagedAppItem, action: string) => `${app.id}:${action}`;

function sourceMetadata(app: ManagedAppItem, plan: { installMethod?: string; installPath?: string }) {
  if (!plan.installMethod) return [];
  const label = plan.installMethod === app.installMethod ? app.installMethodLabel || plan.installMethod : plan.installMethod;
  const rows = [{ label: '安装方式', value: label }];
  if (plan.installPath) rows.push({ label: '目标程序', value: plan.installPath });
  return rows;
}

/** 候选来源只影响展示文案；选择器值始终是管理面稳定 ID。 */
function proxyOptionLabel(candidate: { name: string; source: string; available: boolean }) {
  const source = candidate.source === 'ssh' ? 'SSH' : candidate.source === 'pool' ? '代理池' : candidate.source;
  return candidate.name + ' · ' + source + (candidate.available ? '' : '（不可用）');
}

/**
 * 应用管理的数据层（桌面面板与移动端共用）：应用清单 + 账号 + 运行中实例轮询、
 * 安装 / 更新 / 卸载计划确认、检查更新、启用即时刷新。
 * 打开 / 结束应用与配置编辑仍由各自界面持有（交互差异较大）。
 */
// 标签页内缓存上一份应用清单与账号：切回工具箱时先显示它，再在后台刷新，
// 不再每次都整页「正在探测应用」转圈（探测要扫磁盘、Windows 上要几秒）。
const managedAppsByDevice = new Map<string, { data?: ManagedAppsResponse; accounts: Account[] }>();

export function useManagedApps() {
  const { target, isCurrent, confirm } = useDeviceOperationScope();
  const cached = managedAppsByDevice.get(target.scopeKey);
  const [data, setData] = useState<ManagedAppsResponse | null>(() => cached?.data || null);
  const [accounts, setAccounts] = useState<Account[]>(() => cached?.accounts || []);
  const [runningAccountPids, setRunningAccountPids] = useState<Record<string, number[]>>({});
  const [runningCliAccountPids, setRunningCliAccountPids] = useState<Record<string, number[]>>({});
  const [loading, setLoading] = useState(() => !cached?.data);
  const [error, setError] = useState('');
  const [installingHooks, setInstallingHooks] = useState(false);
  const [pendingActions, setPendingActions] = useState<Record<string, PendingAction>>({});
  const { tasks } = useWebUiTaskQueue();
  const [checkingUpdates, setCheckingUpdates] = useState<Record<string, boolean>>({});
  const runningRefreshRef = useRef<Promise<void> | null>(null);
  const inventoryRequest = useRef(0);
  const pluginStatusRetries = useRef(0);

  const refreshRunningApps = useCallback(() => {
    if (runningRefreshRef.current) return runningRefreshRef.current;
    const request = (async () => {
      try {
        const response = await accountsAPI.listAppEntries({}, target);
        if (!isCurrent()) return;
        setRunningAccountPids(response.runningAccountPids);
        setRunningCliAccountPids(response.runningCliAccountPids);
      } catch (_error) {
        // 运行态是辅助信息，扫描失败不阻断应用清单。
      }
    })();
    runningRefreshRef.current = request;
    void request.then(() => {
      if (runningRefreshRef.current === request) runningRefreshRef.current = null;
    });
    return request;
  }, []);

  const fetchApps = useCallback(async (options: { showLoading?: boolean; refresh?: boolean } = {}) => {
    const revision = ++inventoryRequest.current;
    if (options.showLoading !== false) setLoading(true);
    setError('');
    try {
      const response = await toolkitAPI.listApps(options.refresh, target);
      if (revision !== inventoryRequest.current || !isCurrent()) return;
      if (!response.ok) throw new Error('应用接口未返回可用结果');
      const nextAccounts = managedAppsByDevice.get(target.scopeKey)?.accounts || [];
      managedAppsByDevice.set(target.scopeKey, { data: response, accounts: nextAccounts });
      setData(response);
      void refreshRunningApps();
    } catch (requestFailure: unknown) {
      if (!isCurrent()) return;
      if (revision === inventoryRequest.current) setError(requestError(requestFailure, '读取应用列表失败'));
    } finally {
      if (revision === inventoryRequest.current) setLoading(false);
    }
  }, [refreshRunningApps]);

  useEffect(() => {
    void fetchApps();
    // Account hydration and process inspection are auxiliary. Slow providers
    // must not hide an already available plugin application inventory.
    void accountsAPI.list({}, target).then(response => {
      if (!isCurrent()) return;
      const nextAccounts = response.accounts || [];
      const cached = managedAppsByDevice.get(target.scopeKey);
      managedAppsByDevice.set(target.scopeKey, { ...cached, accounts: nextAccounts });
      setAccounts(nextAccounts);
    }).catch(() => {});
    return () => { inventoryRequest.current++; };
  }, [fetchApps, isCurrent, target]);

  useEffect(() => {
    if (!data) return undefined;
    const versionPending = data.apps.some(app => app.version === '探测中');
    const pluginPending = data.apps.some(app => app.source === 'plugin' && app.version === '待确认');
    if (!pluginPending) pluginStatusRetries.current = 0;
    if (!versionPending && (!pluginPending || pluginStatusRetries.current >= 5)) return undefined;
    if (pluginPending) pluginStatusRetries.current++;
    const timer = window.setTimeout(() => { void fetchApps({ showLoading: false }); }, versionPending ? 500 : 1500);
    return () => window.clearTimeout(timer);
  }, [data, fetchApps]);

  useEffect(() => {
    const handleTaskCompleted = (event: Event) => {
      const task = (event as CustomEvent<WebUiTask>).detail;
      if (task?.source !== 'app-install' || !task.appId) return;
      setPendingActions((current) => {
        const next = { ...current };
        Object.entries(current).forEach(([key, pending]) => {
          if (pending.jobId === task.id || key.startsWith(`${task.appId}:`)) delete next[key];
        });
        return next;
      });
      void fetchApps();
    };
    window.addEventListener('aih:webui-task-completed', handleTaskCompleted);
    return () => window.removeEventListener('aih:webui-task-completed', handleTaskCompleted);
  }, [fetchApps]);

  const hookReadyCount = data?.apps.filter((app) => app.installed && app.hookSupported && app.hookInstalled).length || 0;
  const hookSupportedCount = data?.apps.filter((app) => app.installed && app.hookSupported).length || 0;

  const activeAppTasks = tasks.filter((task) => task.source === 'app-install');
  const activeTaskFor = (app: ManagedAppItem) => activeAppTasks.find((task) => (
    task.appId === app.id || (!task.appId && task.provider === app.provider)
  ));

  /** 当前应用正在进行的生命周期动作：本地待提交 / 已提交优先，其次后台队列里的任务。 */
  const busyActionFor = (app: ManagedAppItem): AppAction | undefined => (
    pendingActions[actionKey(app, 'install')]
      ? 'install'
      : pendingActions[actionKey(app, 'update')]
        ? 'update'
        : pendingActions[actionKey(app, 'uninstall')]
          ? 'uninstall'
          : (activeTaskFor(app)?.action as AppAction | undefined)
  );

  const submitAppAction = async (app: ManagedAppItem, action: AppAction, key: string, proxy: string, expected: { installMethod?: string; installPath?: string }) => {
    try {
      const response = await toolkitAPI.executeAppAction(app.id, action, lifecycleKind(app), proxy, expected, target);
      if (!response.ok || !response.job) {
        throw new Error(response.error || '应用任务未创建');
      }
      setPendingActions((current) => ({ ...current, [key]: { phase: 'submitted', jobId: response.job?.id } }));
      message.info(`${app.name}${actionLabel(action)}任务已提交`);
    } catch (requestFailure: unknown) {
      if (!isCurrent()) return;
      setPendingActions((current) => {
        const next = { ...current };
        delete next[key];
        return next;
      });
      message.error(requestError(requestFailure, `${app.name}${actionLabel(action)}失败`));
    }
  };

  const checkAppUpdate = async (app: ManagedAppItem) => {
    if (checkingUpdates[app.id]) return;
    setCheckingUpdates((current) => ({ ...current, [app.id]: true }));
    try {
      const response = await toolkitAPI.checkAppUpdate(app.id, target);
      setData((current) => current ? {
        ...current,
        apps: current.apps.map((item) => item.id === app.id
          ? {
              ...item,
              version: response.currentVersion || (item.version === '探测中' ? '未探测到' : item.version),
              latestVersion: response.latestVersion,
              updateAvailable: response.updateAvailable,
              updateStatus: response.status
            }
          : item)
      } : current);
      const presentation = getAppUpdateActionPresentation(app.name, response);
      if (!presentation.shouldExecute) {
        message.success(presentation.notice);
        return;
      }
      const key = actionKey(app, 'update');
      const [plan, proxyOptions] = await Promise.all([
        toolkitAPI.planAppAction(app.id, 'update', lifecycleKind(app), undefined, target),
        loadProxyOptions()
      ]);
      if (!plan.ok) throw new Error(plan.message || plan.error || '无法生成更新计划');
      const proxyChoice = { value: '' };
      confirm({
        title: presentation.title,
        content: (
          <AppActionConfirmContent
            summary={presentation.summary}
            plans={plan.plans || []}
            metadata={[...sourceMetadata(app, plan), ...presentation.metadata]}
            proxy={{
              options: proxyOptions,
              value: '',
              onChange: (value) => { proxyChoice.value = value; }
            }}
          />
        ),
        okText: '确认更新',
        cancelText: '稍后',
        onOk: () => { void submitAppAction(app, 'update', key, proxyChoice.value, plan); }
      });
    } catch (requestFailure: unknown) {
      if (!isCurrent()) return;
      message.error(requestError(requestFailure, `${app.name} 更新准备失败`));
    } finally {
      setCheckingUpdates((current) => {
        const next = { ...current };
        delete next[app.id];
        return next;
      });
    }
  };

  const loadProxyOptions = useCallback(async (): Promise<AppActionProxyOption[]> => {
    try {
      const candidates = await toolkitAPI.listProxyCandidates(target);
      return candidates.map((candidate) => ({
        value: candidate.id,
        label: proxyOptionLabel(candidate),
        disabled: !candidate.available
      }));
    } catch (_error) {
      // 候选读取失败不阻断安装：至少保留继承环境与自定义 URL。
      return [];
    }
  }, []);

  const runAppAction = async (app: ManagedAppItem, action: AppAction) => {
    const key = actionKey(app, action);
    if (activeTaskFor(app) || pendingActions[key]) return;
    setPendingActions((current) => ({ ...current, [key]: { phase: 'planning' } }));
    try {
      const [plan, proxyOptions] = await Promise.all([
        toolkitAPI.planAppAction(app.id, action, lifecycleKind(app), undefined, target),
        loadProxyOptions()
      ]);
      if (!plan.ok) throw new Error(plan.message || plan.error || '无法生成应用操作计划');
      const proxyChoice = { value: '' };
      confirm({
        title: `${actionLabel(action)} ${app.name}`,
        content: (
          <AppActionConfirmContent
            summary={`确认后将创建 ${app.name}${actionLabel(action)}任务，进度显示在后台任务队列。`}
            plans={plan.plans || []}
            metadata={sourceMetadata(app, plan)}
            proxy={action === 'uninstall' ? undefined : {
              options: proxyOptions,
              value: '',
              onChange: (value) => { proxyChoice.value = value; }
            }}
          />
        ),
        okText: '确认执行',
        cancelText: '取消',
        okButtonProps: action === 'uninstall' ? { danger: true } : undefined,
        onOk: () => { void submitAppAction(app, action, key, proxyChoice.value, plan); },
        onCancel: () => setPendingActions((current) => {
          const next = { ...current };
          delete next[key];
          return next;
        })
      });
    } catch (requestFailure: unknown) {
      if (!isCurrent()) return;
      setPendingActions((current) => {
        const next = { ...current };
        delete next[key];
        return next;
      });
      message.error(requestError(requestFailure, `${app.name}${actionLabel(action)}计划生成失败`));
    }
  };

  const installHooks = async (providers?: string[]) => {
    if (!data) return;
    const targets = providers || data.apps
      .filter((app) => app.installed && app.hookSupported && !app.hookInstalled)
      .map((app) => app.provider);
    if (!targets.length) {
      message.info('没有待启用的即时刷新');
      return;
    }

    setInstallingHooks(true);
    try {
      const response = await toolkitAPI.installHooks(targets, target);
      const failed = (response.results || []).filter((result) => !result.ok);
      if (!response.ok || failed.length) {
        throw new Error(failed.map((result) => `${result.provider}: ${result.error || result.reason || '验证失败'}`).join('；') || '即时刷新未通过验证');
      }
      message.success('即时刷新已启用并验证');
      await fetchApps();
    } catch (requestFailure: unknown) {
      if (!isCurrent()) return;
      message.error(requestError(requestFailure, '即时刷新配置失败'));
    } finally {
      setInstallingHooks(false);
    }
  };

  const uninstallHooks = async (providers?: string[]) => {
    if (!data) return;
    const targets = providers || data.apps
      .filter((app) => app.hookSupported && app.hookInstalled)
      .map((app) => app.provider);
    if (!targets.length) {
      message.info('没有需要停用的即时刷新');
      return;
    }

    setInstallingHooks(true);
    try {
      const response = await toolkitAPI.uninstallHooks(targets, target);
      const failed = (response.results || []).filter((result) => !result.ok);
      if (!response.ok || failed.length) {
        throw new Error(
          failed.map((result) => `${result.provider}: ${result.error || result.reason || '验证失败'}`).join('；')
          || '即时刷新停用未通过验证'
        );
      }
      message.success('即时刷新已停用');
      await fetchApps();
    } catch (requestFailure: unknown) {
      if (!isCurrent()) return;
      message.error(requestError(requestFailure, '即时刷新停用失败'));
    } finally {
      setInstallingHooks(false);
    }
  };

  return {
    target,
    data,
    accounts,
    runningAccountPids,
    runningCliAccountPids,
    loading,
    error,
    installingHooks,
    checkingUpdates,
    hookReadyCount,
    hookSupportedCount,
    fetchApps,
    refreshRunningApps,
    activeTaskFor,
    busyActionFor,
    checkAppUpdate,
    runAppAction,
    installHooks,
    uninstallHooks
  };
}
