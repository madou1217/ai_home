import { useEffect, useLayoutEffect, useMemo, useRef } from 'react';
import DOMPurify from 'dompurify';
import styles from './EditableMarkdown.module.css';

// HTML 片段在 shadow root 里渲染：样式只作用于本块，脚本、表单、外链样式和
// 事件处理器一律移除。预览不再提供任何卡片外壳，HTML 直接融入正文排版。
const BASE_CSS = `
:host { display: block; color: var(--md-ink, #263b34); font: inherit; line-height: inherit; overflow-wrap: anywhere; }
:host * { box-sizing: border-box; }
:host > :first-child { margin-top: 0; }
:host > :last-child { margin-bottom: 0; }
h1, h2, h3, h4, h5, h6 { color: var(--md-ink, #263b34); font-weight: 650; line-height: 1.35; }
h1 { margin: 1.2em 0 .6em; font-family: var(--reading-serif, "Iowan Old Style", "Charter", "Songti SC", Georgia, serif); font-size: 1.75em; letter-spacing: -.03em; }
h2 { margin: 1.3em 0 .55em; font-family: var(--reading-serif, "Iowan Old Style", "Charter", "Songti SC", Georgia, serif); font-size: 1.4em; letter-spacing: -.02em; }
h3 { margin: 1.25em 0 .45em; font-size: 1.12em; }
h4, h5, h6 { margin: 1.1em 0 .4em; font-size: 1em; }
p { margin: 0 0 .9em; }
a { color: var(--md-accent, #29644f); text-decoration: underline; text-decoration-thickness: 1px; text-underline-offset: 3px; }
ul, ol { margin: .6em 0 1em; padding-inline-start: 1.55em; }
li + li { margin-top: .28em; }
blockquote { margin: 1.1em 0; padding: 10px 17px; border: 1px solid var(--md-line, #d8ddd6); border-radius: 9px; color: var(--md-muted, #5c695f); background: color-mix(in srgb, var(--md-accent, #29644f) 5%, var(--md-paper, #fffefa)); }
blockquote > :last-child { margin-bottom: 0; }
hr { height: 1px; margin: 1.6em 0; border: 0; background: var(--md-line, #d8ddd6); }
code { padding: .12em .32em; border-radius: 4px; color: var(--md-accent, #29644f); background: color-mix(in srgb, var(--md-accent, #29644f) 6%, var(--md-paper, #fffefa)); font: .89em/1.5 var(--md-font-mono, ui-monospace, monospace); }
pre { margin: 1em 0; padding: 14px 16px; overflow-x: auto; border: 1px solid var(--md-line, #d8ddd6); border-radius: 10px; background: color-mix(in srgb, var(--md-ink, #263b34) 4%, var(--md-paper, #fffefa)); font: 12.5px/1.7 var(--md-font-mono, ui-monospace, monospace); }
pre code { padding: 0; background: transparent; color: var(--md-ink, #263b34); font: inherit; }
table { width: 100%; margin: 1em 0 1.4em; border: 1px solid var(--md-line, #d8ddd6); border-radius: 9px; border-collapse: separate; border-spacing: 0; background: var(--md-paper, #fffefa); font-size: 13px; line-height: 1.65; }
th, td { padding: 8px 11px; border-bottom: 1px solid var(--md-line, #d8ddd6); text-align: start; }
tr:last-child td { border-bottom: 0; }
th { background: color-mix(in srgb, var(--md-accent, #29644f) 5%, var(--md-paper, #fffefa)); color: var(--md-muted, #5c695f); font-weight: 650; }
img, svg, video, canvas { max-width: 100%; height: auto; }
img { border-radius: 7px; }
figure { margin: 1em 0; }
figcaption { color: var(--md-muted, #5c695f); font-size: 12px; text-align: center; }
mark { background: light-dark(#f6e6a8, #4a4326); color: inherit; }
kbd { padding: .12em .35em; border: 1px solid var(--md-line, #d8ddd6); border-bottom-width: 2px; border-radius: 5px; background: var(--md-raised, #ffffff); font: .82em var(--md-font-mono, ui-monospace, monospace); }
summary { cursor: pointer; color: var(--md-accent, #29644f); }
`;

const FORBIDDEN_TAGS = ['script', 'iframe', 'frame', 'frameset', 'object', 'embed', 'form', 'input', 'button', 'select', 'textarea', 'link', 'meta', 'base', 'template'];
const FORBIDDEN_ATTRS = ['srcdoc', 'formaction', 'xlink:href'];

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
  start?: number;
  end?: number;
}

export default function MarkdownHtmlBlock({ html, start, end }: Props) {
  const host = useRef<HTMLDivElement>(null);
  const { markup, css } = useMemo(() => splitFragment(html), [html]);
  const visible = useMemo(() => hasVisibleContent(markup), [markup]);
  useLayoutEffect(() => {
    const element = host.current;
    if (!element) return;
    const root = element.shadowRoot ?? element.attachShadow({ mode: 'open' });
    const clean = DOMPurify.sanitize(markup, { FORBID_TAGS: FORBIDDEN_TAGS, FORBID_ATTR: FORBIDDEN_ATTRS });
    root.innerHTML = '<style>' + BASE_CSS + '</style>' + (css ? '<style>' + css + '</style>' : '') + clean;
    for (const style of Array.from(root.querySelectorAll('style'))) rewriteRootSelectors(style as HTMLStyleElement);
  }, [markup, css]);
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
  if (!visible) return null;
  const atom = start !== undefined && end !== undefined;
  return <div ref={host} className={styles.htmlEmbed} data-md-html="" {...(atom ? {
    contentEditable: false, 'data-md-atom': '', 'data-source-start': start, 'data-source-end': end,
    'data-md-block-start': start, 'data-md-block-end': end
  } : {})} />;
}
