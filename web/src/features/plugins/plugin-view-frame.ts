import { readThemeMode, subscribeThemeMode } from '@/services/theme-mode';
import { byteLength, maxCallBytes, randomId, ViewError } from './plugin-view-api';

// Only fixed bootstrap code and fresh hex nonces go into srcdoc. The inner
// frame inherits its embedder's frame-src restriction, so even a navigation
// of the plugin's own browsing context cannot load a network document.
function sandboxDocument(nonce: string, challenge: string) {
  const policy = `default-src 'none'; base-uri 'none'; connect-src 'none'; form-action 'none'; object-src 'none'; worker-src 'none'; script-src 'nonce-${nonce}'; style-src 'nonce-${nonce}'`;
  const inner = `<!doctype html><html><head><meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="${policy}; frame-src 'none'">
<meta name="referrer" content="no-referrer">
<style nonce="${nonce}">
  :root { color-scheme: light; font: 14px system-ui, sans-serif; }
  :root[data-theme="dark"] { color-scheme: dark; }
  body { margin: 0; } #root { min-height: 100vh; }
</style></head><body><div id="root"></div><script nonce="${nonce}">
(() => {
  'use strict';
  const channel = new MessageChannel();
  const port = channel.port1;
  const pending = new Map();
  let sequence = 0;
  let mounted = false;
  function call(action, params = {}) {
    return new Promise((resolve, reject) => {
      if (typeof action !== 'string' || !params || typeof params !== 'object' || Array.isArray(params)) {
        throw new Error('需要动作名和 JSON 对象参数');
      }
      if (pending.size >= 8) throw new Error('界面请求过多，请稍后重试');
      const json = JSON.stringify(params);
      if (!json || json[0] !== '{' || json.length > 262144) throw new Error('无效或过大的请求参数');
      const id = ++sequence;
      port.postMessage({ v: 1, kind: 'call', id, action, json });
      pending.set(id, { resolve, reject });
    });
  }
  Object.defineProperty(window, 'aih', { value: Object.freeze({ call }) });
  function theme(mode) {
    document.documentElement.dataset.theme = mode === 'dark' ? 'dark' : 'light';
  }
  port.onmessage = ({ data }) => {
    if (data.v !== 1) return;
    if (data.kind === 'theme') theme(data.theme);
    if (data.kind === 'mount' && !mounted) {
      mounted = true;
      theme(data.theme);
      if (data.css) {
        const style = document.createElement('style');
        style.nonce = '${nonce}';
        style.textContent = data.css;
        document.head.append(style);
      }
      const script = document.createElement('script');
      script.nonce = '${nonce}';
      // Lock down script and style sources before the first plugin statement.
      const lock = document.createElement('meta');
      lock.httpEquiv = 'Content-Security-Policy';
      lock.content = "script-src 'none'; style-src 'none'";
      script.addEventListener('aih-start', () => document.head.append(lock), { once: true });
      script.textContent = 'document.currentScript.dispatchEvent(new Event("aih-start"));\\n' + data.js;
      const failed = () => port.postMessage({ v: 1, kind: 'failed' });
      window.addEventListener('error', failed, { once: true });
      document.body.append(script);
      window.removeEventListener('error', failed);
      script.remove();
      port.postMessage({ v: 1, kind: lock.isConnected ? 'ready' : 'failed' });
    }
    if (data.kind === 'result') {
      const request = pending.get(data.id);
      if (!request) return;
      pending.delete(data.id);
      if (data.error) request.reject(Object.assign(new Error(data.error.message), { code: data.error.code }));
      else request.resolve(data.value);
    }
  };
  window.addEventListener('pagehide', () => port.postMessage({ v: 1, kind: 'leave' }), { once: true });
  window.addEventListener('click', event => {
    if (event.target.closest?.('a[href],area[href]')) event.preventDefault();
  }, true);
  window.addEventListener('load', () => {
    parent.parent.postMessage({ v: 1, kind: 'aih.view', challenge: '${challenge}' }, '*', [channel.port2]);
  }, { once: true });
})();
</script></body></html>`;
  const escaped = inner.replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;');
  return `<!doctype html><html><head><meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="${policy}; frame-src about:">
<meta name="referrer" content="no-referrer">
<style nonce="${nonce}">body { margin:0 } iframe { display:block; width:100%; height:100vh; border:0 }</style></head>
<body><iframe title="插件内容" sandbox="allow-scripts" referrerpolicy="no-referrer" srcdoc="${escaped}"></iframe>
<script nonce="${nonce}">
  // A second inner load must also tear down the outer browsing context,
  // even if the old document could not send its pagehide notification.
  window.addEventListener('load', () => {
    document.querySelector('iframe').addEventListener('load', () => location.replace('about:blank'), { once: true });
  }, { once: true });
</script></body></html>`;
}

interface FrameOptions {
  ready: () => void;
  fail: (message: string) => void;
  call: (action: string, params: object) => Promise<unknown>;
}

export function mountViewFrame(container: HTMLElement, bundle: { js: string; css: string }, options: FrameOptions) {
  const frame = document.createElement('iframe');
  frame.title = '插件界面';
  frame.className = 'plugin-view-frame';
  frame.sandbox.add('allow-scripts');
  frame.referrerPolicy = 'no-referrer';
  const challenge = randomId();
  let port: MessagePort | undefined;
  let loaded = false;
  let lastId = 0;
  let inFlight = 0;
  const timeout = window.setTimeout(() => options.fail('插件界面启动超时。'), 10000);
  const disconnect = () => options.fail('插件界面连接已断开。');
  const unsubscribe = subscribeThemeMode(theme => port?.postMessage({ v: 1, kind: 'theme', theme }));

  async function invoke(id: number, action: string, json: string) {
    inFlight++;
    try {
      if (inFlight > 8 || json.length > maxCallBytes || byteLength(json) > maxCallBytes || json[0] !== '{') {
        throw new ViewError('plugin_ui_invalid', '界面请求过多或参数无效。');
      }
      const value = await options.call(action, JSON.parse(json));
      port?.postMessage({ v: 1, kind: 'result', id, value });
    } catch (err) {
      const { code, message } = err instanceof ViewError ? err : new ViewError('plugin_ui_error', '请求未完成，请核对操作结果。');
      port?.postMessage({ v: 1, kind: 'result', id, error: { code, message } });
    } finally {
      inFlight--;
    }
  }

  function handshake(event: MessageEvent) {
    const shell = frame.contentWindow;
    if (!shell || shell.length !== 1 || event.source !== shell.frames[0]) return;
    const { data, ports } = event;
    if (event.origin !== 'null' || data?.kind !== 'aih.view' || data.v !== 1 || data.challenge !== challenge || ports.length !== 1) {
      disconnect();
      return;
    }
    window.removeEventListener('message', handshake);
    port = ports[0];
    port.onmessageerror = disconnect;
    port.onmessage = ({ data: msg }) => {
      if (msg?.v !== 1) return disconnect();
      if (msg.kind === 'ready') {
        clearTimeout(timeout);
        options.ready();
      } else if (msg.kind === 'call' && Number.isSafeInteger(msg.id) && msg.id > lastId
          && typeof msg.action === 'string' && typeof msg.json === 'string') {
        lastId = msg.id;
        void invoke(msg.id, msg.action, msg.json);
      } else {
        disconnect();
      }
    };
    port.postMessage({ v: 1, kind: 'mount', ...bundle, theme: readThemeMode() });
  }

  frame.onload = () => {
    if (loaded) disconnect();
    loaded = true;
  };
  frame.onerror = disconnect;
  function dispose() {
    clearTimeout(timeout);
    unsubscribe();
    window.removeEventListener('message', handshake);
    if (port) {
      port.onmessage = port.onmessageerror = null;
      port.close();
      port = undefined;
    }
    frame.onload = frame.onerror = null;
    frame.remove();
  }
  try {
    window.addEventListener('message', handshake);
    frame.srcdoc = sandboxDocument(randomId(), challenge);
    container.replaceChildren(frame);
    return dispose;
  } catch (error) {
    dispose();
    throw error;
  }
}
