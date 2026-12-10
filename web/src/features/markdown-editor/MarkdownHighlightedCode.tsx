import { useEffect, useMemo, useState } from 'react';
import type { HLJSApi } from 'highlight.js';
import { loadHighlighter, normalizeLanguage } from './markdown-highlight';

const MAX_HIGHLIGHT = 120_000;
const MAX_AUTO = 10_000;
const CACHE_LIMIT = 240;
const cache = new Map<string, string | null>();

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
  useEffect(() => {
    let live = true;
    loadHighlighter().then(api => { if (live) setHljs(api); }).catch(() => {});
    return () => { live = false; };
  }, []);
  const html = useMemo(() => {
    if (!hljs || body.length > MAX_HIGHLIGHT) return null;
    const key = language + '\u0000' + body;
    const cached = cache.get(key);
    if (cached !== undefined) return cached;
    let result: string | null = null;
    try {
      result = highlight(hljs, body, language);
    } catch {
      result = null;
    }
    // 编辑过程中同一批代码块会被反复渲染；只缓存中小体积正文，避免复制大文档。
    if (body.length <= 20_000) {
      if (cache.size >= CACHE_LIMIT) {
        const oldest = cache.keys().next().value;
        if (oldest !== undefined) cache.delete(oldest);
      }
      cache.set(key, result);
    }
    return result;
  }, [hljs, body, language]);
  return <span className="md-highlight" {...(html === null ? { children: body } : { dangerouslySetInnerHTML: { __html: html } })} />;
}
