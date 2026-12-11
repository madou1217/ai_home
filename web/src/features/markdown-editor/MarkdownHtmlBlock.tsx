import { useEffect, useLayoutEffect, useMemo, useRef } from 'react';
import DOMPurify from 'dompurify';
import styles from './EditableMarkdown.module.css';

// HTML 片段在 shadow root 里渲染：样式只作用于本块，脚本、表单和事件处理器一律移除。
// 文档目录内的相对资源（图片、CSS、字体）由桌面端读取后内联，预览不再受
// tauri:// 页面路径影响；缺失资源显示统一的精致占位，而不是浏览器烂图。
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
.md-media-fallback { display: inline-flex; max-width: min(100%, 330px); align-items: center; gap: 7px; margin: .18em 0; padding: 7px 10px 7px 9px; border: 1px solid color-mix(in srgb, var(--md-line, #d8ddd6) 84%, transparent); border-radius: 9px; background: color-mix(in srgb, var(--md-ink, #263b34) 3.2%, var(--md-paper, #fffefa)); color: var(--md-muted, #5c695f); font: 12px/1.4 var(--md-font-ui, sans-serif); vertical-align: middle; }
.md-media-fallback-icon { display: grid; flex: none; place-items: center; width: 17px; height: 17px; color: var(--md-muted, #5c695f); opacity: .72; }
.md-media-fallback-name { min-width: 0; overflow: hidden; color: var(--md-ink, #263b34); opacity: .78; text-overflow: ellipsis; white-space: nowrap; }
.md-media-fallback-note { flex: none; font-size: 11px; opacity: .58; }
`;

const FORBIDDEN_TAGS = ['script', 'iframe', 'frame', 'frameset', 'object', 'embed', 'form', 'input', 'button', 'select', 'textarea', 'link', 'meta', 'base', 'template'];
const FORBIDDEN_ATTRS = ['srcdoc', 'formaction'];
const TRANSPARENT = 'data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///ywAAAAAAQABAAACAUwAOw==';
const XLINK = 'http://www.w3.org/1999/xlink';
const FALLBACK_ICON = '<svg viewBox="0 0 24 24" width="17" height="17" fill="none" aria-hidden="true"><rect x="3.2" y="4.2" width="17.6" height="15.6" rx="3" stroke="currentColor" stroke-width="1.4"/><circle cx="8.6" cy="9.4" r="1.5" stroke="currentColor" stroke-width="1.4"/><path d="m4.6 17.2 4.3-3.6 3.4 2.6 2.8-2 3.8 3" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round"/><path d="M4.6 4.6 19.4 19.4" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" opacity=".5"/></svg>';

export interface MarkdownAsset {
  mime: string;
  base64: string;
}

export type MarkdownAssetResolver = (path: string) => Promise<MarkdownAsset>;

interface StyleBlock {
  css: string;
}

interface LinkBlock {
  href: string;
}

interface Props {
  html: string;
  start?: number;
  end?: number;
  resolveAsset?: MarkdownAssetResolver;
  resolveImage?: (src: string) => Promise<string>;
}

type RefResult = { state: 'keep' } | { state: 'fail' } | { state: 'ok'; url: string };

// DOMPurify 默认会清空 <style> 的内容；先把样式摘出来，标记照常净化，
// 再在 shadow root 里单独注入样式（作用域仍然只限本块）。
function splitFragment(html: string): { markup: string; styles: StyleBlock[]; links: LinkBlock[] } {
  const template = document.createElement('template');
  template.innerHTML = html;
  const styles = Array.from(template.content.querySelectorAll('style')).map(style => ({ css: style.textContent || '' }));
  for (const style of Array.from(template.content.querySelectorAll('style'))) style.remove();
  const links: LinkBlock[] = [];
  for (const link of Array.from(template.content.querySelectorAll('link'))) {
    const rel = (link.getAttribute('rel') || '').toLowerCase().split(/\s+/);
    const href = link.getAttribute('href') || '';
    if (rel.includes('stylesheet') && href) links.push({ href });
    link.remove();
  }
  return { markup: template.innerHTML, styles, links };
}

function hasVisibleContent(html: string): boolean {
  const text = html
    .replace(/<(style|script|template)[\s\S]*?<\/\1>/gi, '')
    .replace(/<!--[\s\S]*?-->/g, '')
    .replace(/<[^>]*>/g, '')
    .trim();
  return Boolean(text) || /<(?:img|svg|canvas|video|audio|picture|table|hr)\b/i.test(html);
}

function isExternal(ref: string): boolean {
  return /^(?:[a-z][a-z0-9+.-]*:|\/\/|#|\/)/i.test(ref.trim());
}

// 把相对引用规范化为相对文档根目录的路径；../ 越界时返回 null。
function resolveRelative(base: string, ref: string): string | null {
  const value = ref.trim();
  if (!value || isExternal(value)) return null;
  const path = value.split(/[?#]/, 1)[0];
  let decoded = path;
  try { decoded = decodeURIComponent(path); } catch { /* 保留原样 */ }
  const parts = [...base.split(/[\\/]/).filter(Boolean), ...decoded.split(/[\\/]/)];
  const out: string[] = [];
  for (const part of parts) {
    if (!part || part === '.') continue;
    if (part === '..') {
      if (!out.length) return null;
      out.pop();
    } else out.push(part);
  }
  return out.join('/');
}

function dirOf(path: string): string {
  const index = path.lastIndexOf('/');
  return index < 0 ? '' : path.slice(0, index);
}

function dataUrl(asset: MarkdownAsset): string {
  return `data:${asset.mime};base64,${asset.base64}`;
}

function decodeText(asset: MarkdownAsset): string {
  const binary = atob(asset.base64);
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
  return new TextDecoder().decode(bytes);
}

function displayName(source: string): string {
  if (!source || source.startsWith('data:')) return '';
  try {
    const url = new URL(source, 'https://aih.local/');
    const name = decodeURIComponent(url.pathname.split('/').filter(Boolean).pop() || '');
    return name || (url.hostname === 'aih.local' ? '' : url.hostname);
  } catch {
    return '';
  }
}

async function inlineCss(css: string, base: string, resolve: MarkdownAssetResolver, depth = 0, seen = new Set<string>()): Promise<string> {
  if (depth > 8) return css;
  let output = css;
  const imports = [...output.matchAll(/@import\s+(?:url\(\s*(['"]?)([^'")]+)\1\s*\)|(['"])([^'"]+)\3)\s*([^;]*);/gi)];
  for (const match of imports) {
    const ref = match[2] || match[4];
    const path = resolveRelative(base, ref);
    if (!path || seen.has(path)) {
      output = output.replace(match[0], '');
      continue;
    }
    try {
      const asset = await resolve(path);
      const imported = await inlineCss(decodeText(asset), dirOf(path), resolve, depth + 1, new Set(seen).add(path));
      output = output.replace(match[0], () => imported);
    } catch {
      output = output.replace(match[0], '');
    }
  }
  const urls = [...output.matchAll(/url\(\s*(['"]?)([^'")]+)\1\s*\)/gi)];
  for (const match of urls) {
    const ref = match[2];
    if (/^(?:data:|https?:|\/\/|#|about:)/i.test(ref.trim())) continue;
    const path = resolveRelative(base, ref);
    if (!path) continue;
    try {
      const asset = await resolve(path);
      output = output.replace(match[0], () => `url("${dataUrl(asset)}")`);
    } catch {
      output = output.replace(match[0], () => `url("${TRANSPARENT}")`);
    }
  }
  return output;
}

async function resolveStyles(styles: StyleBlock[], resolve?: MarkdownAssetResolver): Promise<string> {
  const chunks = await Promise.all(styles.map(({ css }) => resolve
    ? inlineCss(css, '', resolve)
    : Promise.resolve(css.replace(/@import[^;]*;?/gi, ''))));
  return chunks.filter(Boolean).join('\n');
}

async function resolveLinks(links: LinkBlock[], resolve?: MarkdownAssetResolver): Promise<string> {
  if (!resolve) return '';
  const chunks = await Promise.all(links.map(async ({ href }) => {
    const path = resolveRelative('', href);
    if (!path) return '';
    try {
      const asset = await resolve(path);
      return await inlineCss(decodeText(asset), dirOf(path), resolve);
    } catch {
      return '';
    }
  }));
  return chunks.filter(Boolean).join('\n');
}

async function resolveRef(ref: string, resolveAsset?: MarkdownAssetResolver, resolveImage?: (src: string) => Promise<string>): Promise<RefResult> {
  if (isExternal(ref)) return { state: 'keep' };
  const path = resolveRelative('', ref);
  if (!path) return { state: 'fail' };
  try {
    if (resolveAsset) return { state: 'ok', url: dataUrl(await resolveAsset(path)) };
    if (resolveImage) return { state: 'ok', url: await resolveImage(path) };
    return { state: 'keep' };
  } catch {
    return { state: 'fail' };
  }
}

interface SrcsetCandidate {
  url: string;
  descriptor: string;
}

function parseSrcset(value: string): SrcsetCandidate[] {
  return value.split(',').map(part => {
    const trimmed = part.trim();
    if (!trimmed) return null;
    const match = trimmed.match(/^(\S+)(?:\s+(.+))?$/);
    return match ? { url: match[1], descriptor: (match[2] || '').trim() } : null;
  }).filter((item): item is SrcsetCandidate => Boolean(item));
}

async function resolveSrcset(value: string, resolveAsset?: MarkdownAssetResolver, resolveImage?: (src: string) => Promise<string>): Promise<{ value: string; usable: boolean }> {
  if (/data:/i.test(value)) return { value, usable: true };
  const out: SrcsetCandidate[] = [];
  for (const candidate of parseSrcset(value)) {
    const result = await resolveRef(candidate.url, resolveAsset, resolveImage);
    if (result.state === 'ok') out.push({ url: result.url, descriptor: candidate.descriptor });
    else if (result.state === 'keep') out.push(candidate);
  }
  return {
    value: out.map(candidate => candidate.descriptor ? `${candidate.url} ${candidate.descriptor}` : candidate.url).join(', '),
    usable: out.length > 0
  };
}

function replaceWithFallback(element: Element, source: string, kind: string) {
  const doc = element.ownerDocument;
  const span = doc.createElement('span');
  span.className = 'md-media-fallback';
  span.setAttribute('contenteditable', 'false');
  span.title = source ? `${source}\n${kind}无法加载` : `${kind}无法加载`;
  const icon = doc.createElement('span');
  icon.className = 'md-media-fallback-icon';
  icon.innerHTML = FALLBACK_ICON;
  const name = doc.createElement('span');
  name.className = 'md-media-fallback-name';
  name.textContent = element.getAttribute('alt') || displayName(source) || kind;
  const note = doc.createElement('span');
  note.className = 'md-media-fallback-note';
  note.textContent = '无法加载';
  span.append(icon, name, note);
  element.parentNode?.replaceChild(span, element);
}

async function resolveElement(element: Element, resolveAsset?: MarkdownAssetResolver, resolveImage?: (src: string) => Promise<string>) {
  const tag = element.tagName.toLowerCase();
  const source = element.getAttribute('src') || '';
  if (tag === 'img') {
    const srcset = element.getAttribute('srcset') || '';
    let usable = false;
    if (srcset) {
      const result = await resolveSrcset(srcset, resolveAsset, resolveImage);
      if (result.usable) {
        element.setAttribute('srcset', result.value);
        usable = true;
      } else {
        element.removeAttribute('srcset');
      }
    }
    if (source) {
      const result = await resolveRef(source, resolveAsset, resolveImage);
      if (result.state === 'ok') {
        element.setAttribute('src', result.url);
        usable = true;
      } else if (result.state === 'keep') {
        usable = true;
      } else {
        element.removeAttribute('src');
      }
    }
    if (!usable) replaceWithFallback(element, source || srcset, '图片');
    return;
  }
  if (tag === 'source') {
    const srcset = element.getAttribute('srcset') || '';
    let usable = false;
    if (srcset) {
      const result = await resolveSrcset(srcset, resolveAsset, resolveImage);
      if (result.usable) {
        element.setAttribute('srcset', result.value);
        usable = true;
      }
    }
    if (source) {
      const result = await resolveRef(source, resolveAsset, resolveImage);
      if (result.state === 'ok') {
        element.setAttribute('src', result.url);
        usable = true;
      } else if (result.state === 'keep') {
        usable = true;
      }
    }
    if (!usable) element.remove();
    return;
  }
  if (tag === 'video' || tag === 'audio') {
    if (source) {
      const result = await resolveRef(source, resolveAsset, resolveImage);
      if (result.state === 'ok') element.setAttribute('src', result.url);
      else if (result.state === 'fail') {
        element.removeAttribute('src');
        if (!element.querySelector('source')) replaceWithFallback(element, source, tag === 'video' ? '视频' : '音频');
        return;
      }
    }
    if (tag === 'video') {
      const poster = element.getAttribute('poster');
      if (poster) {
        const result = await resolveRef(poster, resolveAsset, resolveImage);
        if (result.state === 'ok') element.setAttribute('poster', result.url);
        else if (result.state === 'fail') element.removeAttribute('poster');
      }
    }
    return;
  }
  if (tag === 'track') {
    if (!source) return;
    const result = await resolveRef(source, resolveAsset, resolveImage);
    if (result.state === 'ok') element.setAttribute('src', result.url);
    else if (result.state === 'fail') element.remove();
    return;
  }
  if (tag === 'image') {
    const href = element.getAttribute('href') || '';
    const xlink = element.getAttributeNS(XLINK, 'href') || '';
    const value = href || xlink;
    if (!value || value.startsWith('#')) return;
    const result = await resolveRef(value, resolveAsset, resolveImage);
    if (result.state === 'ok') {
      if (href) element.setAttribute('href', result.url);
      if (xlink) element.setAttributeNS(XLINK, 'xlink:href', result.url);
    } else if (result.state === 'fail') {
      element.remove();
    }
  }
}

async function resolveMarkup(markup: string, resolveAsset?: MarkdownAssetResolver, resolveImage?: (src: string) => Promise<string>): Promise<string> {
  const template = document.createElement('template');
  template.innerHTML = markup;
  const tasks: Promise<void>[] = [];
  for (const element of Array.from(template.content.querySelectorAll('img, source, video, audio, track, image'))) {
    tasks.push(resolveElement(element, resolveAsset, resolveImage));
  }
  for (const element of Array.from(template.content.querySelectorAll<HTMLElement>('[style]'))) {
    const style = element.getAttribute('style') || '';
    if (!/url\(/i.test(style) || !resolveAsset) continue;
    tasks.push(inlineCss(style, '', resolveAsset).then(next => { element.setAttribute('style', next); }));
  }
  await Promise.all(tasks);
  return template.innerHTML;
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

function paint(root: ShadowRoot, css: string, markup: string) {
  root.replaceChildren();
  const base = document.createElement('style');
  base.textContent = BASE_CSS;
  root.append(base);
  if (css) {
    const style = document.createElement('style');
    style.textContent = css;
    root.append(style);
  }
  const template = document.createElement('template');
  template.innerHTML = markup;
  root.append(template.content);
  for (const style of Array.from(root.querySelectorAll('style'))) rewriteRootSelectors(style);
}

export default function MarkdownHtmlBlock({ html, start, end, resolveAsset, resolveImage }: Props) {
  const host = useRef<HTMLDivElement>(null);
  const { markup, styles: styleBlocks, links } = useMemo(() => splitFragment(html), [html]);
  const visible = useMemo(() => hasVisibleContent(markup), [markup]);
  const canResolve = Boolean(resolveAsset || resolveImage);

  // 没有桌面端资源解析能力时保持同步渲染；有解析能力时等资源内联完再一次性绘制，
  // 避免先闪一帧浏览器烂图。
  useLayoutEffect(() => {
    if (canResolve) return;
    const element = host.current;
    if (!element) return;
    const root = element.shadowRoot ?? element.attachShadow({ mode: 'open' });
    const css = styleBlocks.map(block => block.css.replace(/@import[^;]*;?/gi, '')).join('\n');
    const clean = DOMPurify.sanitize(markup, { FORBID_TAGS: FORBIDDEN_TAGS, FORBID_ATTR: FORBIDDEN_ATTRS });
    paint(root, css, clean);
  }, [markup, styleBlocks, canResolve]);

  useEffect(() => {
    if (!canResolve) return;
    const element = host.current;
    if (!element) return;
    const root = element.shadowRoot ?? element.attachShadow({ mode: 'open' });
    let cancelled = false;
    void (async () => {
      try {
        const [inline, linked] = await Promise.all([
          resolveStyles(styleBlocks, resolveAsset),
          resolveLinks(links, resolveAsset)
        ]);
        let clean = DOMPurify.sanitize(markup, { FORBID_TAGS: FORBIDDEN_TAGS, FORBID_ATTR: FORBIDDEN_ATTRS });
        clean = await resolveMarkup(clean, resolveAsset, resolveImage);
        if (cancelled) return;
        paint(root, [inline, linked].filter(Boolean).join('\n'), clean);
      } catch {
        // 资源解析失败不能把整块内容吞掉；退回无资源的净化结果。
        if (cancelled) return;
        const clean = DOMPurify.sanitize(markup, { FORBID_TAGS: FORBIDDEN_TAGS, FORBID_ATTR: FORBIDDEN_ATTRS });
        paint(root, '', clean);
      }
    })();
    return () => { cancelled = true; };
  }, [markup, styleBlocks, links, canResolve, resolveAsset, resolveImage]);

  // 远程图片或同步渲染里的坏图：在 shadow root 内捕获 error，替换成统一占位。
  useEffect(() => {
    const element = host.current;
    if (!element) return;
    const root = element.shadowRoot ?? element.attachShadow({ mode: 'open' });
    const failed = (event: Event) => {
      const target = event.target;
      if (!(target instanceof HTMLImageElement)) return;
      replaceWithFallback(target, target.getAttribute('src') || target.currentSrc || '', '图片');
    };
    root.addEventListener('error', failed, true);
    return () => root.removeEventListener('error', failed, true);
  }, []);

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
