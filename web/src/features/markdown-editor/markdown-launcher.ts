import { fetchAuthorizedWebUiResource } from '@/services/webui-auth-transport';

export interface MarkdownLauncherApp {
  id: string;
  name: string;
}

export interface MarkdownLauncherServices {
  search(q: string, signal: AbortSignal): Promise<MarkdownLauncherApp[]>;
  open(id: string): Promise<void>;
  show(): Promise<void>;
}

async function request(path: string, init: RequestInit, action: string) {
  const response = await fetchAuthorizedWebUiResource('/v1/management/launcher/' + path, init);
  if (!response.ok) {
    const body = await response.json().catch(() => null);
    throw new Error(typeof body?.message === 'string' ? body.message : `${action}失败（HTTP ${response.status}）`);
  }
  return response;
}

const markdownLauncher: MarkdownLauncherServices = {
  async search(q, signal) {
    const params = new URLSearchParams({ q: q.trim(), limit: '40' });
    const response = await request('apps?' + params, { signal }, '读取应用列表');
    const body = await response.json();
    if (!Array.isArray(body.apps)) throw new Error('启动器返回的应用列表格式无效');
    return body.apps.filter((app: MarkdownLauncherApp | null) =>
      typeof app?.id === 'string' && app.id && typeof app.name === 'string' && app.name
    ).map(({ id, name }: MarkdownLauncherApp) => ({ id, name }));
  },
  async open(id) {
    await request('open', {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ id })
    }, '打开应用');
  },
  async show() {
    const controller = new AbortController();
    const timer = window.setTimeout(() => controller.abort(), 15000);
    try {
      await request('show', { method: 'POST', signal: controller.signal }, '打开桌面启动器');
    } catch (error) {
      if (controller.signal.aborted) throw new Error('桌面启动器响应超时，可在此列表继续打开应用');
      throw error;
    } finally { window.clearTimeout(timer); }
  }
};

export default markdownLauncher;
