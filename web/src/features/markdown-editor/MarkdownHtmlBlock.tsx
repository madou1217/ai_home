import { useCallback, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import DOMPurify from 'dompurify';
import styles from './EditableMarkdown.module.css';

// 预览里的 HTML 片段与文档共享一套排版变量，但必须隔离：样式只作用于本块，
// 脚本、表单、外链样式和事件处理器一律移除。shadow root 同时挡住外部 CSS 泄漏。
const BASE_CSS = `
:host { display: block; padding: 14px 16px; color: var(--md-ink, #263b34); font: 14px/1.72 var(--md-font-ui, -apple-system, sans-serif); overflow-wrap: anywhere; }
:host * { box-sizing: border-box; }
:host > :first-child { margin-top: 0; }
:host > :last-child { margin-bottom: 0; }
h1, h2, h3, h4, h5, h6 { margin: 1em 0 .5em; color: var(--md-ink, #263b34); font-family: var(--md-font-ui, sans-serif); font-weight: 650; line-height: 1.35; }
h1 { font-size: 1.55em; }
h2 { font-size: 1.32em; }
h3 { font-size: 1.15em; }
h4, h5, h6 { font-size: 1em; }
p { margin: .7em 0; }
a { color: var(--md-accent, #29644f); text-underline-offset: 3px; }
ul, ol { margin: .7em 0; padding-inline-start: 1.5em; }
li + li { margin-top: .2em; }
blockquote { margin: .8em 0; padding: 6px 12px; border: 1px solid var(--md-line, #d8ddd6); border-radius: 8px; color: var(--md-muted, #5c695f); }
blockquote > :last-child { margin-bottom: 0; }
code { padding: .12em .32em; border-radius: 4px; background: var(--md-accent-soft, #e4eee6); color: var(--md-accent, #29644f); font: .92em var(--md-font-mono, ui-monospace, monospace); }
pre { margin: .8em 0; padding: 12px 14px; overflow-x: auto; border: 1px solid var(--md-line, #d8ddd6); border-radius: 8px; background: color-mix(in srgb, var(--md-ink, #263b34) 5%, var(--md-paper, #fffefa)); }
pre code { padding: 0; background: transparent; color: var(--md-ink, #263b34); }
table { width: 100%; margin: .8em 0; border-collapse: collapse; font-size: .95em; }
th, td { padding: 6px 9px; border: 1px solid var(--md-line, #d8ddd6); text-align: start; }
th { background: color-mix(in srgb, var(--md-ink, #263b34) 4%, var(--md-paper, #fffefa)); font-weight: 650; }
img, svg, video { max-width: 100%; height: auto; }
hr { height: 1px; margin: 1.2em 0; border: 0; background: var(--md-line, #d8ddd6); }
mark { background: light-dark(#f6e6a8, #4a4326); color: inherit; }
`;

const VOID_TAGS = new Set(['area', 'base', 'br', 'col', 'embed', 'hr', 'img', 'input', 'link', 'meta', 'param', 'source', 'track', 'wbr']);
const RAW_TEXT_TAGS = new Set(['script', 'style', 'textarea', 'title']);
const FORBIDDEN_TAGS = ['script', 'iframe', 'frame', 'frameset', 'object', 'embed', 'form', 'input', 'button', 'select', 'textarea', 'link', 'meta', 'base', 'template'];
const FORBIDDEN_ATTRS = ['srcdoc', 'formaction', 'xlink:href'];
const STRIPPED_HINT = /<(?:script|iframe|object|embed|form|link|meta|base|template)\b|\son[a-z]+\s*=/i;

// DOMPurify 默认会清空 <style> 的内容；先把样式摘出来，标记照常净化，
// 再在 shadow root 里单独注入样式（作用域仍然只限本块）。
function splitFragment(html: string): { markup: string; css: string } {
  const template = document.createElement('template');
  template.innerHTML = html;
  const styles = Array.from(template.content.querySelectorAll('style'));
  const css = styles.map(style => style.textContent || '').join('\n').replace(/@import[^;]*;?/gi, '');
  for (const style of styles) style.remove();
  return { markup: template.innerHTML, css };
}

function sanitizeFragment(html: string): string {
  return DOMPurify.sanitize(splitFragment(html).markup, {
    FORBID_TAGS: FORBIDDEN_TAGS,
    FORBID_ATTR: FORBIDDEN_ATTRS
  });
}

// 浏览器会自动补全不完整的标签；这里只判断片段自身是否配平，用于提示而不是阻止渲染。
function unbalancedFragment(html: string): boolean {
  const stack: string[] = [];
  const pattern = /<!--[\s\S]*?-->|<!\[CDATA\[[\s\S]*?\]\]>|<![^>]*>|<\/\s*([a-zA-Z][\w:-]*)\s*>|<([a-zA-Z][\w:-]*)(?:\s[^>]*?)?\/?>/g;
  let broken = false;
  let match: RegExpExecArray | null;
  while ((match = pattern.exec(html))) {
    const closing = match[1]?.toLowerCase();
    const opening = match[2]?.toLowerCase();
    if (closing) {
      if (VOID_TAGS.has(closing) || stack.length === 0) {
        broken = true;
        continue;
      }
      const index = stack.lastIndexOf(closing);
      if (index < 0) {
        broken = true;
        continue;
      }
      if (index !== stack.length - 1) broken = true;
      stack.length = index;
      continue;
    }
    if (!opening || VOID_TAGS.has(opening) || /\/\s*>$/.test(match[0])) continue;
    stack.push(opening);
    if (RAW_TEXT_TAGS.has(opening)) {
      const close = new RegExp('</' + opening + '[^>]*>', 'i');
      const rest = html.slice(pattern.lastIndex);
      const found = close.exec(rest);
      if (!found) {
        broken = true;
        break;
      }
      pattern.lastIndex += found.index + found[0].length;
      stack.pop();
    }
  }
  return broken || stack.length > 0;
}

function hasVisibleContent(html: string): boolean {
  const text = html
    .replace(/<(style|script|template)[\s\S]*?<\/\1>/gi, '')
    .replace(/<!--[\s\S]*?-->/g, '')
    .replace(/<[^>]*>/g, '')
    .trim();
  return Boolean(text) || /<(?:img|svg|canvas|video|audio|picture|table|hr)\b/i.test(html);
}

// 独立片段常把样式写在 body / html 选择器里；在 shadow root 中映射到 :host。
function rewriteRootSelectors(style: HTMLStyleElement) {
  const sheet = style.sheet;
  if (!sheet) return;
  const rewrite = (rules: CSSRuleList) => {
    for (const rule of Array.from(rules)) {
      if (rule instanceof CSSStyleRule) {
        const next = rule.selectorText
          .replace(/(^|[\s,>+~(])(?:html|body|:root)(?=$|[\s,>+~.#:[)])/gi, '$1:host')
          .replace(/:host(?:\s*[>+~]\s*|\s+):host/g, ':host');
        if (next !== rule.selectorText) {
          try { rule.selectorText = next; } catch { /* 保留原选择器 */ }
        }
      } else if ('cssRules' in rule) {
        rewrite((rule as CSSGroupingRule).cssRules);
      }
    }
  };
  rewrite(sheet.cssRules);
}

interface Props {
  html: string;
  source?: ReactNode;
  editor?: ReactNode;
  start?: number;
  end?: number;
}

export default function MarkdownHtmlBlock({ html, source, editor, start, end }: Props) {
  const host = useRef<HTMLDivElement>(null);
  const [mode, setMode] = useState<'preview' | 'source'>(() => hasVisibleContent(sanitizeFragment(html)) ? 'preview' : 'source');
  const [hints, setHints] = useState({ incomplete: false, stripped: false, styleOnly: false });
  const report = useCallback((incomplete: boolean, stripped: boolean, styleOnly: boolean) => {
    setHints(current => current.incomplete === incomplete && current.stripped === stripped && current.styleOnly === styleOnly
      ? current : { incomplete, stripped, styleOnly });
  }, []);
  useLayoutEffect(() => {
    const element = host.current;
    if (!element) return;
    const root = element.shadowRoot ?? element.attachShadow({ mode: 'open' });
    const { markup, css } = splitFragment(html);
    const clean = DOMPurify.sanitize(markup, { FORBID_TAGS: FORBIDDEN_TAGS, FORBID_ATTR: FORBIDDEN_ATTRS });
    root.innerHTML = '<style>' + BASE_CSS + '</style>' + (css ? '<style>' + css + '</style>' : '') + clean;
    for (const style of Array.from(root.querySelectorAll('style'))) rewriteRootSelectors(style as HTMLStyleElement);
    report(unbalancedFragment(html), STRIPPED_HINT.test(html), !hasVisibleContent(clean) && Boolean(css));
  }, [html, report]);
  // 预览里的链接不能让整个 WebUI 跳走；只放行 http(s)/mailto，并在新窗口打开。
  useEffect(() => {
    const element = host.current;
    if (!element) return;
    const follow = (event: MouseEvent) => {
      const anchor = event.composedPath().find((item): item is HTMLAnchorElement => item instanceof HTMLAnchorElement);
      if (!anchor) return;
      event.preventDefault();
      const href = anchor.getAttribute('href') || '';
      if (/^(https?:|mailto:)/i.test(href)) window.open(href, '_blank', 'noopener,noreferrer');
    };
    element.addEventListener('click', follow);
    return () => element.removeEventListener('click', follow);
  }, []);
  const atom = start !== undefined && end !== undefined;
  return <div className={styles.htmlBlock} data-md-html="" {...(atom ? {
    contentEditable: false, 'data-md-atom': '', 'data-source-start': start, 'data-source-end': end,
    'data-md-block-start': start, 'data-md-block-end': end
  } : {})}>
    <div className={styles.htmlHeader}>
      <span className={styles.htmlLabel}>HTML</span>
      {hints.incomplete && <span className={styles.htmlHint}>片段不完整 · 已容错渲染</span>}
      {hints.stripped && <span className={styles.htmlHint}>已移除脚本/表单/外链</span>}
      {hints.styleOnly && <span className={styles.htmlHint}>样式需与标记同块才生效</span>}
      <div className={styles.htmlTabs} role="group" aria-label="HTML 显示方式">
        <button type="button" className={styles.htmlTab} aria-pressed={mode === 'preview'} onClick={() => setMode('preview')}>预览</button>
        <button type="button" className={styles.htmlTab} aria-pressed={mode === 'source'} onClick={() => setMode('source')}>源码</button>
      </div>
    </div>
    <div ref={host} className={styles.htmlShadow} hidden={mode !== 'preview'} data-md-html-preview="" />
    {mode === 'source' && (source ?? <pre className={styles.htmlSource}><code>{html}</code></pre>)}
    {editor}
  </div>;
}
