import { requestPluginControlJson } from '@/services/plugin-control-client';
import { isSameServerOrigin, type WebUiTransportTarget } from '@/services/webui-auth-transport';

export const eventNames = { completed: '回合完成', failed: '回合失败', waiting: '等待输入' };
export const statusNames = {
  queued: '排队中', sending: '发送中', accepted: '邮件服务器已接收',
  failed: '发送失败', unknown: '结果待核对', cancelled: '已取消'
};

export interface Account {
  id: string;
  name: string;
  host: string;
  port: number;
  security: 'tls' | 'starttls';
  from: string;
  username: string;
}

export interface Template {
  id: string;
  name: string;
  subject: string;
  body: string;
}

export interface Hook {
  events: (keyof typeof eventNames)[];
  to: string;
  accountId: string;
  templateId: string;
}

export interface Config {
  revision: number;
  enabled: boolean;
  accounts: Account[];
  templates: Template[];
  hook: Hook;
}

export interface Receipt {
  id: string;
  at: number;
  status: keyof typeof statusNames;
  detail?: string;
  event: keyof typeof eventNames | 'manual';
  accountId: string;
}

export interface Snapshot {
  config: Config;
  receipts: Receipt[];
  dropped: number;
}

export interface Letter {
  accountId: string;
  to: string;
  subject: string;
  body: string;
}

export function newId() {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, '0')).join('');
}

export const pending = (row: Receipt) => row.status === 'queued' || row.status === 'sending';

export function mailAPI(target: WebUiTransportTarget) {
  async function request<T>(suffix: string, body?: unknown) {
    const headers = new Headers();
    if (target.isRemote) {
      if (!target.remoteEndpoint) throw new Error('无法核对远端设备地址，请重新选择 Server');
      if (isSameServerOrigin(target.remoteEndpoint, window.location.origin)) {
        throw new Error('邮箱不支持同一入口地址的不同子路径，请使用独立的 Server 地址');
      }
      headers.set('x-aih-expected-endpoint', target.remoteEndpoint);
    }
    const init: RequestInit = { headers, redirect: 'error' };
    if (body !== undefined) {
      headers.set('Content-Type', 'application/json');
      init.method = 'POST';
      init.body = JSON.stringify(body);
    }
    const response = await requestPluginControlJson<{ data: T }>(`/v1/management/webui/plugins/mail${suffix}`, init, target);
    if (!response.data) throw new Error('当前 Server 尚未提供邮箱插件，请检查运行版本');
    return response.data;
  }
  return {
    read: () => request<Snapshot>(''),
    save: (config: Config, passwords?: Record<string, string>) => request<Snapshot>('/config', { ...config, passwords }),
    send: (letter: Letter, revision: number, requestId: string) => request<Receipt>('/send', { ...letter, revision, requestId })
  };
}
