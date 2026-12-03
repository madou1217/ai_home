import type { MarkdownClip, MarkdownToolServices, TranslationOptions } from '@/features/markdown-editor/markdown-insert-contract';
import type { MarkdownLauncherServices } from '@/features/markdown-editor/markdown-launcher';
import { markdownFileLinks } from '@/features/markdown-editor/markdown-insert';

interface Channel<T> { onmessage: (item: T) => void }
interface Core {
  invoke<T>(command: string, args?: Record<string, unknown>): Promise<T>;
  Channel: new <T>() => Channel<T>;
}
const core = (window as Window & { __TAURI__?: { core: Core } }).__TAURI__?.core;
async function call<T>(command: string, args: Record<string, unknown>, signal?: AbortSignal): Promise<T> {
  signal?.throwIfAborted();
  if (!core) throw new Error('请在 AIH Markdown 桌面应用内打开');
  try {
    const value = await core.invoke<T>(command, args);
    signal?.throwIfAborted();
    return value;
  } catch (error) {
    signal?.throwIfAborted();
    throw error instanceof Error ? error : new Error(String(error));
  }
}

export const launcher: MarkdownLauncherServices = {
  search: (q, signal) => call<{id: string; name: string}[]>('launcher_apps', { q }, signal),
  open: (id) => call<void>('launcher_open', { id }),
  show: () => call<void>('open_companion', { target: 'launcher' })
};
export const services: MarkdownToolServices = {
  listClips: (query, signal) => call<MarkdownClip[]>('clipboard_list', { query }, signal),
  async readClip(item, signal) {
    const until = Date.now() + 30_000;
    while (item.materialized === false) {
      const result = await call<{ state: string; item: MarkdownClip }>('clipboard_materialize', { id: item.id }, signal);
      if (result.state === 'ready') { item = result.item; break; }
      if (Date.now() > until) throw new Error('源设备尚未传回剪贴板内容，请稍后重试');
      await new Promise((resolve) => setTimeout(resolve, 800));
    }
    if (item.kind === 'file' && item.files?.length) return markdownFileLinks(item.files);
    if (item.kind === 'image') {
      const data = await call<string>('clipboard_image', { id: item.id }, signal);
      return '![' + item.id + '](' + data + ')';
    }
    const content = await call<string>('clipboard_text', { id: item.id }, signal);
    return item.kind === 'file' ? markdownFileLinks(content.split(/\r?\n/).filter(Boolean)) : content;
  },
  translationOptions: (signal) => call<TranslationOptions>('translation_options', {}, signal),
  async translate(text, target, signal, onProgress, model) {
    if (!core) throw new Error('桌面服务未连接');
    const progress = new core.Channel<string>();
    let partial = '';
    progress.onmessage = (delta) => {
      if (!signal.aborted) { partial += delta; onProgress(partial); }
    };
    return call<string>('translate_selection', { text, target, progress, model: model || null }, signal);
  },
  openClipboard: () => call<void>('open_companion', { target: 'clipboard' })
};
