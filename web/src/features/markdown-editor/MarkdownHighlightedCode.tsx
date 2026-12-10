import { useEffect, useMemo, useState } from 'react';
import type { HLJSApi } from 'highlight.js';
import { loadHighlighter, normalizeLanguage } from './markdown-highlight';

const MAX_HIGHLIGHT = 120_000;
const MAX_AUTO = 10_000;
const CACHE_LIMIT = 240;
const MAX_CACHE_BYTES = 2 * 1024 * 1024;
const cache = new Map<string, string | null>();
let cacheBytes = 0;

function cacheEntryBytes(key: string, value: string | null): number {
  return (key.length + (value?.length || 0)) * 2 + 128;
}

function highlight(hljs: HLJSApi, body: string, raw: string): string | null {
  const language = normalizeLanguage(raw);
  if (!body || language === 'text') return null;
  if (language) {
    if (!hljs.getLanguage(language)) return null;
    return hljs.highlight(body, { language, ignoreIllegals: true }).value;
  }
  // 未标注语言的围栏按内容自动识别；命中度过低时保持纯文本，避免把散文染色。
  if (body.length > MAX_AUTO) return null;
  const detected = hljs.highlightAuto(body);
  return detected.relevance >= 5 ? detected.value : null;
}

export default function MarkdownHighlightedCode({ body, language }: { body: string; language: string }) {
  const [hljs, setHljs] = useState<HLJSApi | null>(null);
  const normalizedLanguage = normalizeLanguage(language);
  const needsHighlight = Boolean(body) && normalizedLanguage !== 'text'
    && body.length <= MAX_HIGHLIGHT && (Boolean(normalizedLanguage) || body.length <= MAX_AUTO);
  useEffect(() => {
    if (!needsHighlight) return;
    let live = true;
    loadHighlighter().then(api => { if (live) setHljs(api); }).catch(() => {});
    return () => { live = false; };
  }, [needsHighlight]);
  const html = useMemo(() => {
    if (!hljs || !needsHighlight) return null;
    const key = language + '\u0000' + body;
    const cached = cache.get(key);
    if (cached !== undefined) return cached;
    let result: string | null = null;
    try {
      result = highlight(hljs, body, language);
    } catch {
      result = null;
    }
    // 正文 key 和高亮 HTML 都计入预算，限制编辑不同文档后保留的字符串体量。
    const entryBytes = cacheEntryBytes(key, result);
    if (body.length <= 20_000 && entryBytes <= MAX_CACHE_BYTES) {
      while (cache.size >= CACHE_LIMIT || cacheBytes + entryBytes > MAX_CACHE_BYTES) {
        const oldest = cache.keys().next().value;
        if (oldest === undefined) break;
        cacheBytes -= cacheEntryBytes(oldest, cache.get(oldest) ?? null);
        cache.delete(oldest);
      }
      cache.set(key, result);
      cacheBytes += entryBytes;
    }
    return result;
  }, [hljs, needsHighlight, body, language]);
  return <span className="md-highlight" {...(html === null ? { children: body } : { dangerouslySetInnerHTML: { __html: html } })} />;
}
