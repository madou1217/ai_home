import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { message } from 'antd';
import { useDeviceOperationScope } from '@/hooks/use-device-operation-scope';
import { readToolkitTarget } from '@/pages/toolkit-url-state';
import { toolkitAPI } from '@/services/api';
import { useWebUiTaskQueue } from '@/services/webui-task-queue';
import type {
  EnvironmentLifecycleAction,
  EnvironmentResourceItem,
  EnvironmentsResponse,
  ToolkitTarget,
  WebUiTask
} from '@/types';
import AppActionConfirmContent from './AppActionConfirmContent';
import {
  isLifecycleAction as isEnvironmentLifecycleAction,
  LIFECYCLE_ACTION_LABELS as ACTION_LABELS,
  LIFECYCLE_ACTIONS as ENVIRONMENT_ACTIONS
} from './lifecycle-presentation';
import { toolkitRequestError as requestError } from './request-error';

type PendingAction = { phase: 'planning' | 'submitted'; jobId?: string };

function taskTarget(task: WebUiTask) {
  return task.target || 'local';
}

function taskTargetsResource(task: WebUiTask, resourceId: string, target: string) {
  return task.source === 'environment'
    && taskTarget(task) === target
    && (task.appId === resourceId || task.provider === resourceId);
}

function actionKey(resource: EnvironmentResourceItem, action: EnvironmentLifecycleAction) {
  return `${resource.id}:${action}`;
}

/**
 * 运行环境（Node / Python 工具链）的数据层（桌面面板与移动端共用）：
 * 探测结果、生命周期计划确认与后台任务跟踪。
 *
 * target：执行目标，'local'（AIH Server 本机）或 'ssh:<连接 ID>'（SSH 开发机）。
 * 同一套目录 / 计划 / 任务队列，只是执行位置不同；切换目标即重新探测该目标。
 */
export function useEnvironmentResources(target = 'local') {
  const { isCurrent, confirm } = useDeviceOperationScope();
  const current = useCallback(() => isCurrent() && readToolkitTarget() === target, [target, isCurrent]);
  const sequence = useRef(0);
  const [data, setData] = useState<EnvironmentsResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [pendingActions, setPendingActions] = useState<Record<string, PendingAction>>({});
  const { tasks, recentTasks } = useWebUiTaskQueue();

  const load = useCallback(async (options: { showLoading?: boolean; refresh?: boolean } = {}) => {
    if (!current()) return;
    const id = ++sequence.current;
    if (options.showLoading !== false) setLoading(true);
    setError('');
    try {
      if (target === 'invalid') throw new Error('执行目标格式错误，请重新选择，未回退到本机。');
      const response = await toolkitAPI.getEnvironments(target, { refresh: options.refresh });
      if (sequence.current !== id || !current()) return;
      if (!response.ok || (response.target?.id || 'local') !== target) throw new Error('未能确认执行目标，请重新选择。');
      setData(response);
    } catch (requestFailure: unknown) {
      if (sequence.current !== id || !current()) return;
      setData(null);
      setError(requestError(requestFailure, '读取运行环境失败'));
    } finally {
      if (sequence.current === id && current()) setLoading(false);
    }
  }, [target, current]);

  useEffect(() => {
    // 切换目标：先清空旧目标的数据，避免把本机结果当成远端显示。
    setData(null);
    setPendingActions({});
    void load();
    return () => { sequence.current++; };
  }, [load]);

  useEffect(() => {
    const handleTaskCompleted = (event: Event) => {
      const task = (event as CustomEvent<WebUiTask>).detail;
      if (task?.source !== 'environment' || taskTarget(task) !== target) return;
      setPendingActions((current) => {
        const next = { ...current };
        Object.entries(current).forEach(([key, pending]) => {
          if (pending.jobId === task.id || key.startsWith(`${task.appId || task.provider}:`)) delete next[key];
        });
        return next;
      });
      void load({ showLoading: false, refresh: true });
    };
    window.addEventListener('aih:webui-task-completed', handleTaskCompleted);
    return () => window.removeEventListener('aih:webui-task-completed', handleTaskCompleted);
  }, [load, target]);

  useEffect(() => {
    if (!recentTasks.length) return;
    setPendingActions((current) => {
      const next = { ...current };
      let changed = false;
      Object.entries(current).forEach(([key, pending]) => {
        if (!pending.jobId) return;
        const completed = recentTasks.find((task) => task.id === pending.jobId && task.source === 'environment'
          && !['queued', 'running'].includes(String(task.status || '').toLowerCase()));
        if (completed) {
          delete next[key];
          changed = true;
        }
      });
      return changed ? next : current;
    });
  }, [recentTasks]);

  const environmentTasks = useMemo(
    () => tasks.filter((task) => task.source === 'environment' && taskTarget(task) === target),
    [tasks, target]
  );

  const activeTaskFor = (resource: EnvironmentResourceItem) => environmentTasks.find(
    (task) => taskTargetsResource(task, resource.id, target)
  );

  const busyActionFor = (resource: EnvironmentResourceItem) => {
    const pending = ENVIRONMENT_ACTIONS
      .find((action) => pendingActions[actionKey(resource, action)]);
    if (pending) return pending;
    const activeAction = activeTaskFor(resource)?.action;
    return isEnvironmentLifecycleAction(activeAction) ? activeAction : undefined;
  };

  const submitAction = async (
    resource: EnvironmentResourceItem,
    action: EnvironmentLifecycleAction,
    key: string
  ) => {
    try {
      if (!current()) return;
      const response = await toolkitAPI.executeEnvironmentToolAction(resource.id, action, target);
      if (!current()) return;
      if (!response.ok || !response.job) throw new Error(response.error || '运行环境任务未创建');
      setPendingActions((current) => ({
        ...current,
        [key]: { phase: 'submitted', jobId: response.job?.id }
      }));
      message.info(`${resource.name}${ACTION_LABELS[action]}任务已提交`);
    } catch (requestFailure: unknown) {
      if (!current()) return;
      setPendingActions((current) => {
        const next = { ...current };
        delete next[key];
        return next;
      });
      message.error(requestError(requestFailure, `${resource.name}${ACTION_LABELS[action]}失败`));
    }
  };

  const runAction = async (resource: EnvironmentResourceItem, action: EnvironmentLifecycleAction) => {
    const key = actionKey(resource, action);
    if (!current() || !data || target === 'invalid' || busyActionFor(resource)) return;
    setPendingActions((current) => ({ ...current, [key]: { phase: 'planning' } }));
    try {
      const response = await toolkitAPI.planEnvironmentToolAction(resource.id, action, target);
      if (!response.ok) throw new Error(response.error || '无法生成运行环境计划');
      if (!current()) return;
      confirm({
        title: `${ACTION_LABELS[action]} ${resource.name}`,
        content: (
          <AppActionConfirmContent
            summary={target === 'local'
              ? `确认后将创建 ${resource.name}${ACTION_LABELS[action]}任务，进度显示在后台任务队列。`
              : `将在远端机器「${data?.target?.label || target}」上执行（经 SSH，不安装任何 AIH 组件），进度显示在后台任务队列。`}
            plans={(response.plans || []).map((plan) => ({
              id: plan.id,
              label: plan.label,
              command: plan.command,
              args: plan.args
            }))}
          />
        ),
        okText: '确认执行',
        cancelText: '取消',
        okButtonProps: action === 'uninstall' ? { danger: true } : undefined,
        onOk: () => { void submitAction(resource, action, key); },
        onCancel: () => setPendingActions((current) => {
          const next = { ...current };
          delete next[key];
          return next;
        })
      });
    } catch (requestFailure: unknown) {
      if (!current()) return;
      setPendingActions((current) => {
        const next = { ...current };
        delete next[key];
        return next;
      });
      message.error(requestError(requestFailure, `${resource.name}${ACTION_LABELS[action]}计划生成失败`));
    }
  };

  return { data, loading, error, load, activeTaskFor, busyActionFor, runAction };
}

/** 可选执行目标（本机 + SSH 开发机里的连接）。只列清单，不触发远端连接。 */
export function useToolkitTargets() {
  const [targets, setTargets] = useState<ToolkitTarget[]>([{ kind: 'local', id: 'local', label: '本机（AIH Server）' }]);
  useEffect(() => {
    let cancelled = false;
    toolkitAPI.getToolkitTargets()
      .then((list) => { if (!cancelled && list.length) setTargets(list); })
      .catch(() => { /* 旧服务端没有该接口：只显示本机 */ });
    return () => { cancelled = true; };
  }, []);
  return targets;
}
