import { useEffect, useMemo, useState } from 'react';
import type { HLJSApi } from 'highlight.js';
import {
  highlightCodeHtml,
  loadHighlighter,
  shouldHighlight,
} from './highlight-engine';
import './syntax-skins.css';

export type SyntaxSkin = 'hud' | 'document';

interface Props {
  body: string;
  language: string;
  skin?: SyntaxSkin;
  className?: string;
}

/** 全站唯一代码高亮原语：懒加载 highlight.js，通过 data-syntax-skin 切皮肤。 */
export default function HighlightedCode({
  body,
  language,
  skin = 'hud',
  className,
}: Props) {
  const [hljs, setHljs] = useState<HLJSApi | null>(null);
  const needsHighlight = shouldHighlight(body, language);

  useEffect(() => {
    if (!needsHighlight) return;
    let live = true;
    loadHighlighter()
      .then((api) => {
        if (live) setHljs(api);
      })
      .catch(() => {});
    return () => {
      live = false;
    };
  }, [needsHighlight]);

  const html = useMemo(() => {
    if (!hljs || !needsHighlight) return null;
    return highlightCodeHtml(hljs, body, language);
  }, [hljs, needsHighlight, body, language]);

  const cls = ['aih-syntax', 'md-highlight', className].filter(Boolean).join(' ');
  return (
    <span
      className={cls}
      data-syntax-skin={skin}
      {...(html === null ? { children: body } : { dangerouslySetInnerHTML: { __html: html } })}
    />
  );
}
