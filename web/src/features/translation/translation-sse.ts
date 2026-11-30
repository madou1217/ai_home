import '../../../public/lingua/sse-core.js';
import type { TranslationStreamEvent } from '@/types';

type SSECore = { consume: (url: string, init: RequestInit, options: {
  signal?: AbortSignal;
  check: (response: Response) => Promise<void>;
  onData: (data: string) => boolean;
}) => Promise<void> };

export async function consumeTranslationSSE(
  url: string, init: RequestInit, check: (response: Response) => Promise<void>,
  onEvent?: (event: TranslationStreamEvent) => void,
) {
  const core = (globalThis as unknown as { LinguaSSE: SSECore }).LinguaSSE;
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
