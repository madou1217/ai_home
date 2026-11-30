import type { TranslationStreamEvent } from '@/types';

type SSECore = { consume: (url: string, init: RequestInit, options: {
  signal?: AbortSignal;
  check: (response: Response) => Promise<void>;
  onData: (data: string) => boolean;
}) => Promise<void> };

// Load the exact classic-script artifact used by Lingua. Passing it through
// Umi's JS Babel pipeline can emit Node-only require() helpers.
let pending: Promise<SSECore> | null = null;
function loadCore(): Promise<SSECore> {
  const current = () => (globalThis as unknown as { LinguaSSE?: SSECore }).LinguaSSE;
  if (current()?.consume) return Promise.resolve(current()!);
  if (pending) return pending;
  if (typeof document === 'undefined') return Promise.reject(Error('翻译协议资源未加载'));
  pending = new Promise<SSECore>((resolve, reject) => {
    const script = document.createElement('script');
    script.src = '/ui/lingua/sse-core.js?v=0.13.0';
    script.async = true;
    const timer = window.setTimeout(() => fail(), 10000);
    function fail() {
      window.clearTimeout(timer); script.remove();
      reject(Error('翻译协议资源加载失败，请刷新页面'));
    }
    script.onerror = fail;
    script.onload = () => {
      window.clearTimeout(timer); script.remove();
      const core = current();
      if (core?.consume) resolve(core); else fail();
    };
    document.head.appendChild(script);
  }).catch(error => { pending = null; throw error; });
  return pending;
}

export async function consumeTranslationSSE(
  url: string, init: RequestInit, check: (response: Response) => Promise<void>,
  onEvent?: (event: TranslationStreamEvent) => void,
) {
  const core = await loadCore();
  if (init.signal?.aborted) throw new DOMException('Cancelled', 'AbortError');
  let size = 0;
  await core.consume(url, init, { signal: init.signal || undefined, check, onData(data) {
    // A WebUI response must terminate in the typed done/error event, not a raw OpenAI sentinel.
    if (data.trim() === '[DONE]') throw Error('翻译响应缺少最终结果');
    const event = JSON.parse(data) as TranslationStreamEvent;
    if (!event || typeof event.type !== 'string') throw Error('无效翻译事件');
    if (event.type === 'delta') {
      if (typeof event.content !== 'string') throw Error('无效译文分片');
      size += event.content.length;
      if (size > 1000000) throw Error('译文过长');
    }
    if (event.type === 'done' && (typeof event.text !== 'string' || !event.text.trim())) throw Error('服务未返回完整译文');
    onEvent?.(event);
    return event.type === 'done' || event.type === 'error';
  } });
}
