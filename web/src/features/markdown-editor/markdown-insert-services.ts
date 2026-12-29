import { clipboardAPI, extractClipboardErrorMessage } from '@/features/clipboard/clipboard-api';
import { loadTranslationBootstrap, resolveTranslationRoutesForRequest } from '@/features/translation/translation-settings-store';
import { buildLanguageOptions, exceedsInputLimit, resolveTranslationSelection } from '@/features/translation/translation-utils';
import { translationAPI } from '@/services/api';
import type { TranslationRoutePreference } from '@/types';
import { buildAppHref } from '@/services/app-navigation';
import { resolveActiveTransportTarget, subscribeTransportTargetChange } from '@/services/webui-auth-transport';
import { markdownAttachment, markdownFileLinks } from './markdown-insert';
import type { MarkdownClip, MarkdownToolServices } from './markdown-insert-contract';

function waitForSource(signal: AbortSignal): Promise<void> {
  return new Promise((resolve, reject) => {
    signal.throwIfAborted();
    const abort = () => {
      window.clearTimeout(timer);
      reject(new DOMException('已取消', 'AbortError'));
    };
    const timer = window.setTimeout(() => {
      signal.removeEventListener('abort', abort);
      resolve();
    }, 800);
    signal.addEventListener('abort', abort, { once: true });
  });
}

async function readClip(item: MarkdownClip, signal: AbortSignal): Promise<string> {
  try {
    const deadline = Date.now() + 30_000;
    while (item.materialized === false) {
      const response = await clipboardAPI.materialize(item.id, signal);
      if (response.state === 'ready') { item = response.item; break; }
      if (Date.now() >= deadline) throw new Error('源设备尚未传回剪贴板内容，请稍后重试');
      await waitForSource(signal);
    }
    if (item.kind === 'file') {
      const paths = item.files?.length ? item.files : (await clipboardAPI.getItemContentText(item.id, signal)).split(/\r?\n/).filter(Boolean);
      return markdownFileLinks(paths);
    }
    if (item.kind === 'image') {
      const { blob, contentType } = await clipboardAPI.getItemContentBlob(item.id, signal);
      const ext = (contentType.match(/^image\/([a-z0-9-]+)$/i)?.[1] || 'bin').replace(/^jpeg$/, 'jpg');
      return markdownAttachment(blob, 'clipboard-' + item.id + '.' + ext, signal);
    }
    return await clipboardAPI.getItemContentText(item.id, signal);
  } catch (error) {
    signal.throwIfAborted();
    throw new Error(extractClipboardErrorMessage(error, '剪贴板内容读取失败'));
  }
}

const markdownToolServices: MarkdownToolServices = {
  listClips: clipboardAPI.listItems,
  readClip,
  async translationOptions(signal) {
    const { settings, languages, models } = await loadTranslationBootstrap();
    signal.throwIfAborted();
    return {
      target: settings.target,
      languages: buildLanguageOptions(languages, { includeAuto: false }),
      models: models.map(({ id, provider }) => ({ id, provider }))
    };
  },
  async translate(text, target, signal, onProgress, model) {
    if (exceedsInputLimit(text)) throw new Error('一次最多翻译 40,000 个字符，请缩短选区');
    const { settings, models, autoModel, autoProvider, defaultModel, defaultProvider } = await loadTranslationBootstrap();
    signal.throwIfAborted();
    const selection = resolveTranslationSelection(settings, models, {
      model: defaultModel || autoModel, provider: defaultProvider || autoProvider
    });
    const routes: TranslationRoutePreference[] = model ? [{
      id: `aih-gateway:${model.id}:${model.provider}`,
      provider: 'aih-gateway', model: model.id, modelProvider: model.provider,
      enabled: true, priority: 0, operations: ['selection']
    }] : resolveTranslationRoutesForRequest(settings.routes, {
      configuredModel: settings.model, configuredProvider: selection.provider, fallback: selection.fallback
    });
    let partial = '';
    let result = '';
    let errorMessage = '';
    await translationAPI.stream({
      text, source: settings.source, target, targetPolicy: 'explicit', operation: 'selection',
      ...(routes.length ? { routes } : { model: selection.model, provider: selection.provider }),
      cache: settings.cacheEnabled, cacheDays: settings.cacheDays
    }, { signal, onEvent(event) {
      if (signal.aborted) return;
      if (event.type === 'attempt_start') { partial = ''; onProgress(''); }
      if (event.type === 'delta') { partial += event.content; onProgress(partial); }
      if (event.type === 'done') result = event.text;
      if (event.type === 'error') errorMessage = event.message || event.code;
    } });
    signal.throwIfAborted();
    if (errorMessage || !result.trim()) throw new Error(errorMessage || '翻译服务未返回完整译文');
    return result;
  },
  openClipboard() {
    window.open(buildAppHref('/clipboard'), '_blank', 'noopener,noreferrer');
  },
  subscribeScope(listener) {
    let scope = resolveActiveTransportTarget().scopeKey;
    return subscribeTransportTargetChange(() => {
      const next = resolveActiveTransportTarget().scopeKey;
      if (next !== scope) { scope = next; listener(); }
    });
  }
};

export default markdownToolServices;
