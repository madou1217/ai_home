import type { Rule } from 'antd/es/form';
import type { ManagementRestartEvent, ServerConfig } from '@/types';

export const SERVER_FORM_DEFAULTS: ServerConfig = {
  host: '127.0.0.1',
  port: 9527,
  apiKey: '',
  managementKey: '',
  openNetwork: false,
  proxyUrl: ''
};

export const SERVER_PORT_RULES: Rule[] = [
  { required: true, message: '请输入端口' },
  { type: 'number', min: 1, max: 65535, message: '端口必须在 1-65535 之间' }
];

/**
 * 服务配置提交载荷：开放网络强制 0.0.0.0；API Key 留空不提交（保留当前配置）；
 * Management Key 单独返回，由调用方走密钥轮换流程。
 */
export function buildServerConfigPatch(values: Partial<ServerConfig>): { patch: Partial<ServerConfig>; managementKey: string } {
  const apiKey = String(values.apiKey || '').trim();
  const managementKey = String(values.managementKey || '').trim();
  const hasProxyUrl = Object.prototype.hasOwnProperty.call(values, 'proxyUrl');
  return {
    managementKey,
    patch: {
      host: values.openNetwork ? '0.0.0.0' : (values.host || '127.0.0.1'),
      port: Number(values.port || 9527),
      openNetwork: Boolean(values.openNetwork),
      ...(apiKey ? { apiKey } : {}),
      ...(hasProxyUrl ? { proxyUrl: String(values.proxyUrl || '').trim() } : {})
    }
  };
}

export interface RestartStateNote {
  type: 'error' | 'success' | 'info';
  message: string;
}

/** 重启任务状态 → 行内提示；既无事件也未在重启时返回 null。 */
export function describeRestartState(event: ManagementRestartEvent | null, restarting: boolean): RestartStateNote | null {
  if (!event && !restarting) return null;
  const status = event?.status || 'queued';
  if (status === 'failed') {
    return { type: 'error', message: event?.message || '重启服务失败' };
  }
  if (status === 'started') {
    return {
      type: 'success',
      message: event?.pid ? `服务重启已启动，pid ${event.pid}` : '服务重启已启动'
    };
  }
  return {
    type: 'info',
    message: status === 'starting' ? '服务正在重启' : '服务重启已排队'
  };
}

