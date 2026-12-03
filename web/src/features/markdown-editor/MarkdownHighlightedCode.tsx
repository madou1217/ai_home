import { useMemo } from 'react';
import hljs from 'highlight.js/lib/common';

export default function MarkdownHighlightedCode({ body, language }: { body: string; language: string }) {
  const html = useMemo(() => language && body.length < 100_000 && hljs.getLanguage(language)
    ? hljs.highlight(body, { language, ignoreIllegals: true }).value : null, [body, language]);
  return <span className="md-highlight" {...(html === null ? { children: body } : { dangerouslySetInnerHTML: { __html: html } })} />;
}
