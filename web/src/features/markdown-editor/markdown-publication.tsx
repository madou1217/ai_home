import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import Markdown, { defaultUrlTransform } from 'react-markdown';
import remarkGfm from 'remark-gfm';
import remarkMath from 'remark-math';
import { taskFromHref } from './markdown-task-links';
import { remarkCallouts } from './markdown-callouts';
import { remarkRawMermaid } from './markdown-raw-mermaid';
import { buildMarkdownImageSource, getFileParentPath } from '@/components/chat/file-preview-utils';
import { fetchAuthorizedWebUiBlob } from '@/services/webui-auth-transport';
import type { desktopMarkdown } from '../../../../markdown-desktop/bridge';

export type Format = 'html' | 'epub' | 'md' | 'txt' | 'print';
interface Publication {
  source: string;
  name: string;
  path: string;
  id: string;
  desktop?: typeof desktopMarkdown;
}
const css = 'body{max-width:50rem;margin:3rem auto;padding:0 1.2rem;font:16px/1.7 system-ui,sans-serif;color:#25332b}h1,h2{font-family:Georgia,serif;line-height:1.3}table{border-collapse:collapse}td,th{padding:.4em .7em;border:1px solid #cbd3cc}pre{white-space:pre-wrap;background:#f1f4ef;padding:1em;border-radius:.5em}svg,img{max-width:100%;height:auto}blockquote{margin:1em 0;padding:.6em 1em;background:#f1f4ef}a{color:#235a49}math[display=block]{margin:1em auto}';
const xml = (text: string) => text.replace(/[&<>"']/g, char => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&apos;' })[char]!);
const raster = /^data:image\/(?:png|jpe?g|gif|webp|avif|bmp|x-icon)(?:;|,)/i;

function dataURL(blob: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result));
    reader.onerror = () => reject(reader.error);
    reader.readAsDataURL(blob);
  });
}
async function article(doc: Publication, rich: boolean) {
  const main = document.createElement('article');
  main.innerHTML = renderToStaticMarkup(createElement(Markdown, {
    skipHtml: true, remarkPlugins: [remarkGfm, remarkMath, remarkCallouts, remarkRawMermaid(doc.source)],
    urlTransform: (url, key) => (key === 'src' && raster.test(url)) || (key === 'href' && taskFromHref(url)) ? url : defaultUrlTransform(url),
    children: doc.source,
  }));
  for (const box of main.querySelectorAll<HTMLInputElement>('input[type=checkbox]')) box.replaceWith(box.checked ? '☑' : '☐');
  if (!rich) return main;
  for (const code of main.querySelectorAll<HTMLElement>('code.language-math, code.language-mermaid')) {
    if (code.classList.contains('language-math')) {
      const katex = (await import('katex')).default;
      const block = code.parentElement?.tagName === 'PRE';
      const math = document.createElement(block ? 'div' : 'span');
      math.innerHTML = katex.renderToString(code.textContent || '', { output: 'mathml', displayMode: block, trust: false, maxSize: 20, throwOnError: false });
      (block ? code.parentElement! : code).replaceWith(math);
    } else {
      const diagram = document.createElement('figure');
      const { renderMermaid } = await import('@/components/chat/MermaidBlock');
      diagram.innerHTML = await renderMermaid(code.textContent || '', false);
      (code.parentElement || code).replaceWith(diagram);
    }
  }
  for (const img of main.querySelectorAll('img')) {
    const src = img.getAttribute('src') || '';
    if (!src || raster.test(src) || /^(?:https?:)?\/\//i.test(src)) continue;
    if (doc.desktop && doc.id) img.src = await doc.desktop.image(doc.id, src);
    else if (doc.path) {
      const base = getFileParentPath(doc.path);
      const url = buildMarkdownImageSource(src, { baseDirectory: base, projectPath: base });
      if (url.startsWith('/v0/webui/')) img.src = await dataURL(await fetchAuthorizedWebUiBlob(url));
    }
  }
  return main;
}

function plainText(main: HTMLElement) {
  for (const row of main.querySelectorAll('tr')) row.replaceWith(Array.from(row.cells, c => c.textContent).join('\t') + '\n');
  for (const li of main.querySelectorAll('li')) li.prepend(li.parentElement?.tagName === 'OL' ? String(Array.from(li.parentElement.children).indexOf(li) + 1) + '. ' : '• ');
  for (const img of main.querySelectorAll('img')) img.replaceWith(img.alt);
  for (const br of main.querySelectorAll('br')) br.replaceWith('\n');
  for (const block of main.querySelectorAll('h1,h2,h3,h4,h5,h6,p,pre,blockquote,li,table')) block.append('\n');
  return (main.textContent || '').replace(/\n{3,}/g, '\n\n').trim() + '\n';
}

async function ebook(main: HTMLElement, title: string) {
  const { zipSync, strToU8 } = await import('fflate');
  const files: Record<string, Uint8Array | [Uint8Array, { level: 0 }]> = {
    mimetype: [strToU8('application/epub+zip'), { level: 0 }],
    'META-INF/container.xml': strToU8('<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="book/package.opf" media-type="application/oebps-package+xml"/></rootfiles></container>'),
  };
  const manifest = [];
  let index = 0;
  for (const img of main.querySelectorAll('img')) {
    if (!raster.test(img.src)) continue;
    const comma = img.src.indexOf(',');
    const meta = img.src.slice(5, comma);
    const type = meta.split(';')[0].toLowerCase();
    const payload = img.src.slice(comma + 1);
    const raw = /;base64$/i.test(meta) ? atob(payload) : payload.replace(/%([a-f\d]{2})/gi, (_, n) => String.fromCharCode(parseInt(n, 16)));
    const id = 'img' + (++index);
    const name = id + '.' + type.split('/')[1];
    files['book/' + name] = Uint8Array.from(raw, c => c.charCodeAt(0));
    manifest.push(`<item id="${id}" href="${xml(name)}" media-type="${xml(type)}"/>`);
    img.setAttribute('src', name);
  }
  const headings = Array.from(main.querySelectorAll<HTMLElement>('h1,h2,h3,h4,h5,h6'));
  const toc = headings.map((h, i) => {
    h.id ||= 'section-' + i;
    return '<li><a href="document.xhtml#' + xml(h.id) + '">' + xml(h.textContent || title) + '</a></li>';
  }).join('');
  const props = [main.querySelector('svg') && 'svg', main.querySelector('math') && 'mathml',
    Array.from(main.querySelectorAll('img')).some(i => /^https?:/i.test(i.getAttribute('src') || '')) && 'remote-resources'].filter(Boolean).join(' ');
  const xhtml = 'http://www.w3.org/1999/xhtml';
  files['book/document.xhtml'] = strToU8(`<html xmlns="${xhtml}" lang="zh-CN"><head><title>${xml(title)}</title><link rel="stylesheet" href="book.css"/></head><body>${new XMLSerializer().serializeToString(main)}</body></html>`);
  files['book/nav.xhtml'] = strToU8(`<html xmlns="${xhtml}" xmlns:epub="http://www.idpf.org/2007/ops"><head><title>目录</title></head><body><nav epub:type="toc"><h1>目录</h1><ol>${toc || '<li><a href="document.xhtml">' + xml(title) + '</a></li>'}</ol></nav></body></html>`);
  files['book/book.css'] = strToU8(css);
  files['book/package.opf'] = strToU8(`<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="book-id"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>${xml(title)}</dc:title><dc:language>zh-CN</dc:language><dc:identifier id="book-id">urn:uuid:${crypto.randomUUID()}</dc:identifier><meta property="dcterms:modified">${new Date().toISOString().replace(/\.\d{3}Z$/, 'Z')}</meta></metadata><manifest><item id="doc" href="document.xhtml" media-type="application/xhtml+xml"${props ? ' properties="' + props + '"' : ''}/><item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/><item id="css" href="book.css" media-type="text/css"/>${manifest.join('')}</manifest><spine><itemref idref="doc"/></spine></package>`);
  return zipSync(files, { level: 1 });
}

async function printArticle(main: HTMLElement, desktop: Publication['desktop']) {
  document.querySelector('[data-md-print]')?.remove();
  const sheet = document.createElement('section');
  sheet.dataset.mdPrint = '';
  const style = document.createElement('style');
  style.textContent = '[data-md-print]{display:none}@media print{html,body{height:auto!important;overflow:visible!important}body>*:not([data-md-print]){display:none!important}[data-md-print]{display:block;color:#111;background:white;font:12pt/1.5 serif} [data-md-print] img,[data-md-print] svg{max-width:100%}[data-md-print] pre{white-space:pre-wrap}[data-md-print] td,[data-md-print] th{padding:3pt;border:1px solid #ccc}[data-md-print] table{border-collapse:collapse}}';
  sheet.append(style, main);
  document.body.append(sheet);
  const cleanup = () => sheet.remove();
  window.addEventListener('afterprint', cleanup, { once: true });
  try {
    if (desktop) await desktop.printDocument();
    else window.print();
  } catch (error) {
    window.removeEventListener('afterprint', cleanup);
    cleanup();
    throw error;
  }
}

export async function publish(doc: Publication, format: Format) {
  const title = doc.name.replace(/\.(md|markdown|mdown|mkd)$/i, '') || '文档';
  const encoder = new TextEncoder();
  let bytes: Uint8Array;
  if (format === 'md') bytes = encoder.encode(doc.source);
  else {
    const main = await article(doc, format !== 'txt');
    if (format === 'print') { await printArticle(main, doc.desktop); return; }
    if (format === 'txt') bytes = encoder.encode(plainText(main));
    else if (format === 'epub') bytes = await ebook(main, title);
    else bytes = encoder.encode(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>${xml(title)}</title><style>${css}</style></head><body>${main.outerHTML}</body></html>`);
  }
  const name = title + '.' + format;
  if (doc.desktop) { await doc.desktop.exportDocument(name, format, bytes); return; }
  const mime = { md: 'text/markdown', html: 'text/html', epub: 'application/epub+zip', txt: 'text/plain' }[format];
  const url = URL.createObjectURL(new Blob([bytes as BlobPart], { type: mime }));
  const link = document.createElement('a');
  link.href = url; link.download = name; link.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}
