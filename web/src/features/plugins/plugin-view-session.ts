import { isPluginTargetCurrent } from '@/services/plugin-control-client';
import { subscribeTransportTargetChange, type WebUiTransportTarget } from '@/services/webui-auth-transport';
import { byteLength, expiredView, pluginViewAPI, randomId, sameView, ViewError, type View, type ViewAction } from './plugin-view-api';
import { loadViewAssets } from './plugin-view-assets';
import { mountViewFrame } from './plugin-view-frame';

export interface ViewPrompt {
  action: ViewAction;
  summary: string;
  decide: (accepted: boolean) => void;
}

interface SessionUI {
  ready: () => void;
  fail: (message: string) => void;
  prompt: (prompt: ViewPrompt | null) => void;
}

const idleLimit = 15 * 60 * 1000;
const ticketLimit = 2 * 60 * 1000;

// One lifetime per explicit open. No handle, ticket or transport details cross
// the port, and no failed request is replayed when a new generation appears.
export function startViewSession(container: HTMLElement, target: WebUiTransportTarget, view: View, ui: SessionUI) {
  const api = pluginViewAPI(target);
  const controller = new AbortController();
  const { signal } = controller;
  let handle = '';
  let disposeFrame: (() => void) | undefined;
  let cancelPrompt: (() => void) | undefined;
  let checking = false;
  let idleUntil = Date.now() + idleLimit;
  const unsubscribe = subscribeTransportTargetChange(() => {
    if (!isPluginTargetCurrent(target)) fail('操作设备已切换。');
  });
  const watcher = window.setInterval(checkView, 8000);
  const pageHide = () => fail('页面已离开，请重新打开插件界面。');
  window.addEventListener('pagehide', pageHide);
  document.addEventListener('visibilitychange', checkView);

  function close() {
    if (signal.aborted) return;
    controller.abort();
    unsubscribe();
    clearInterval(watcher);
    window.removeEventListener('pagehide', pageHide);
    document.removeEventListener('visibilitychange', checkView);
    disposeFrame?.();
    cancelPrompt?.();
    if (handle) void api.close(handle).catch(() => {});
    handle = '';
  }

  function fail(message: string) {
    if (signal.aborted) return;
    close();
    ui.fail(message);
  }

  function assertLive() {
    signal.throwIfAborted();
    if (!isPluginTargetCurrent(target) || Date.now() >= idleUntil) throw expiredView();
  }

  async function checkView() {
    if (checking || !disposeFrame || signal.aborted) return;
    checking = true;
    try {
      assertLive();
      const views = await api.list(signal);
      if (!views.some(item => sameView(view, item))) throw expiredView();
    } catch (error) {
      fail(error instanceof ViewError ? error.message : '无法核对当前插件界面，请重新打开。');
    } finally {
      checking = false;
    }
  }

  function ask(action: ViewAction, summary: string, expires: number) {
    if (cancelPrompt) throw new ViewError('plugin_ui_busy', '请先处理当前确认。');
    return new Promise<void>((resolve, reject) => {
      const decide = (accepted: boolean) => {
        if (cancelPrompt !== cancel) return;
        clearTimeout(timer);
        cancelPrompt = undefined;
        if (!signal.aborted) ui.prompt(null);
        if (Date.now() >= expires) reject(new ViewError('plugin_ui_confirmation_invalid', '确认已超时，请重新预览。'));
        else if (!accepted) reject(new ViewError('plugin_ui_cancelled', '已取消操作。'));
        else resolve();
      };
      const cancel = () => decide(false);
      const timer = window.setTimeout(cancel, expires - Date.now());
      cancelPrompt = cancel;
      ui.prompt({ action, summary, decide });
    });
  }

  async function call(name: string, params: object) {
    try {
      assertLive();
      const action = view.actions.find(item => item.name === name);
      if (!action) throw new ViewError('plugin_ui_invalid', '该界面未声明此动作。');
      if (action.mode === 'confirm' && cancelPrompt) throw new ViewError('plugin_ui_busy', '请先处理当前确认。');
      const request = { handle, requestId: randomId(), action: action.name, params };
      const started = Date.now();
      idleUntil = started + idleLimit;
      let response = await api.call(request, signal);
      assertLive();
      if (action.mode === 'confirm') {
        if (!('confirmation' in response) || 'value' in response) throw expiredView();
        const { ticket, summary } = response.confirmation;
        if (!ticket || typeof ticket !== 'string' || typeof summary !== 'string' || !summary.trim() || byteLength(summary) > 64 * 1024) {
          throw new ViewError('plugin_ui_preview_invalid', '无法核实操作预览。');
        }
        const expires = started + ticketLimit;
        await ask(action, summary, expires);
        assertLive();
        if (Date.now() >= expires) throw new ViewError('plugin_ui_confirmation_invalid', '确认已超时，请重新预览。');
        // Reuse the exact preview request (including its ID and JSON params).
        idleUntil = Date.now() + idleLimit;
        response = await api.call({ ...request, ticket }, signal);
        assertLive();
      }
      if (!('value' in response) || 'confirmation' in response) throw expiredView();
      return response.value;
    } catch (error) {
      if (error instanceof ViewError && error.fatal) fail(error.message);
      throw error;
    }
  }

  async function open() {
    try {
      // Let an already dispatched open finish even if this component unmounts:
      // its late handle must be closed rather than delivered to another frame.
      const opened = await api.open(view.id);
      if (typeof opened.handle !== 'string' || !opened.handle) throw expiredView();
      if (signal.aborted) {
        void api.close(opened.handle).catch(() => {});
        return;
      }
      handle = opened.handle;
      if (!sameView(view, opened.view)) throw expiredView();
      const bundle = await loadViewAssets(api, handle, opened.assets, signal);
      // Asset verification may have outlived a reload or publisher revocation.
      const views = await api.list(signal);
      if (!views.some(item => sameView(view, item))) throw expiredView();
      assertLive();
      disposeFrame = mountViewFrame(container, bundle, { ready: ui.ready, fail, call });
    } catch (error) {
      fail(error instanceof ViewError ? error.message : '加载插件界面失败，请检查设备连接。');
    }
  }

  queueMicrotask(() => {
    if (!signal.aborted) void open();
  });
  return close;
}
