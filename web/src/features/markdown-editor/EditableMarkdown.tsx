import { lazy, Suspense, memo, Children, createContext, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import ReactMarkdown, { defaultUrlTransform, type Components, type ExtraProps } from 'react-markdown';
import remarkGfm from 'remark-gfm';
import remarkMath from 'remark-math';
import { collectOutline, type MarkdownHeading } from './markdown-outline';
import { remarkCallouts } from './markdown-callouts';
import { isTextTreeParagraph } from './markdown-text-tree';
import { remarkRawMermaid } from './markdown-raw-mermaid';
import type { Element as HastElement, ElementContent } from 'hast';
import MermaidBlock from '@/components/chat/MermaidBlock';
import CodeBlock from '@/components/chat/CodeBlock';

import AuthorizedMarkdownImage from '@/components/chat/AuthorizedMarkdownImage';
import { buildMarkdownImageSource, getFileParentPath } from '@/components/chat/file-preview-utils';
import prose from '@/components/chat/message-bubble.module.css';
import { editableProjection, nodeRange, type SourceRange } from './markdown-source';
import styles from './EditableMarkdown.module.css';
import MarkdownImageFrame from './MarkdownImageFrame';
import MarkdownLinkPopover from './MarkdownLinkPopover';
import { DownloadOutlined, ExportOutlined } from '@ant-design/icons';
import { compactPreviewImages } from './markdown-preview-images';
import PreviewBlockAction from './PreviewBlockAction';
import MarkdownHtmlBlock, { type MarkdownAssetResolver } from './MarkdownHtmlBlock';
import { usePreviewEditing } from './use-preview-editing';
import InlineTaskReference from './InlineTaskReference';
import { taskFromHref } from './markdown-task-links';
import { applicationId, markdownClipboardPath } from './markdown-clipboard-path';

const Formula = lazy(() => import('./MarkdownMath'));
const HighlightedCode = lazy(() => import('./MarkdownHighlightedCode'));
const markdownPlugins = [remarkGfm, remarkMath, remarkCallouts];

interface Props {
  source: string;
  onChange: (source: string) => void;
  onHistory: (redo: boolean) => void;
  cursorLine?: number;
  onOutline?: (headings: MarkdownHeading[]) => void;
  onSelectRange?: (start: number, end: number, focus?: number) => void;
  documentPath?: string;
  resolveImage?: (src: string) => Promise<string>;
  resolveAsset?: MarkdownAssetResolver;
}

interface Editing {
  source: string;
  last: string;
  range: SourceRange;
  cursorLine?: number;
}

interface EditorContext {
  source: string;
  newline: string;
  begin: (range: SourceRange) => void;
  end: () => void;
  replace: (range: SourceRange, raw: string) => void;
  remove: (range: SourceRange) => void;
  current: (range: SourceRange) => string;
  select?: Props['onSelectRange'];
  documentPath?: string;
  resolveImage?: Props['resolveImage'];
  resolveAsset?: Props['resolveAsset'];
}

const Context = createContext<EditorContext | null>(null);
function useEditor() {
  const editor = useContext(Context);
  if (!editor) throw new Error('Markdown editor context is missing');
  return editor;
}

const rasterData = /^data:image\/(?:png|jpeg|gif|webp|avif|bmp|x-icon|vnd\.microsoft\.icon);base64,/i;
const downloadData = /^data:application\/octet-stream;base64,[A-Za-z0-9+/=]*$/i;

function urlTransform(url: string, key: string) {
  if (key === 'src' && rasterData.test(url)) return url;
  if (key === 'href' && (downloadData.test(url) || applicationId(url) || taskFromHref(url))) return url;
  if (/^file:\/\//i.test(url)) return url;
  return defaultUrlTransform(url);
}

function TextField({ range, displayed, append, leading = '' }: { range: SourceRange; displayed: string; append?: boolean; leading?: string }) {
  const editor = useEditor();
  let prefix = leading;
  if (append && editor.source.trim() && !editor.source.endsWith(editor.newline + editor.newline)) {
    prefix = editor.source.endsWith(editor.newline) ? editor.newline : editor.newline + editor.newline;
  }
  return <span className={styles.text} data-source-start={range.start} data-source-end={range.end}
    data-prefix={prefix || undefined} data-placeholder={append ? '输入 Markdown…' : undefined}>{displayed}</span>;
}

function TaskField({ range, checked }: { range: SourceRange; checked: boolean }) {
  const editor = useEditor();
  return <span className={styles.task} contentEditable={false} data-md-atom="" data-source-start={range.start - 1} data-source-end={range.end + 1}>
    <button type="button" role="checkbox" aria-checked={checked} aria-label="任务状态"
      onClick={() => { editor.replace(range, checked ? ' ' : 'x'); editor.select?.(range.end, range.end); }}>
      {checked ? '☑' : '☐'}
    </button>
  </span>;
}

function SourceEditor({ range, label, autoFocus }: { range: SourceRange; label: string; autoFocus?: boolean }) {
  const editor = useEditor();
  const value = editor.current(range);
  return <textarea autoFocus={autoFocus} aria-label={label} className={styles.source} value={value} rows={Math.min(12, Math.max(2, value.split('\n').length))}
    onFocus={() => editor.begin(range)} onBlur={editor.end}
    onSelect={(event) => {
      const input = event.currentTarget;
      const normalized = value.replace(/\r\n/g, '\n');
      const offset = (index: number) => index + (value.includes('\r\n') ? normalized.slice(0, index).split('\n').length - 1 : 0);
      editor.select?.(range.start + offset(input.selectionStart), range.start + offset(input.selectionEnd));
    }}
    onChange={(event) => editor.replace(range, editor.newline === '\r\n' ? event.target.value.replace(/\n/g, '\r\n') : event.target.value)} />;
}

function EditSource({ range, label }: { range: SourceRange; label: string }) {
  const [open, setOpen] = useState(false);
  return <span className={styles.sourceTools} contentEditable={false}>
    <button type="button" className={styles.sourceButton} aria-expanded={open} aria-label={label} title={label} onClick={() => setOpen(!open)}>✎</button>
    {open && <SourceEditor range={range} label={label} />}
  </span>;
}

function ImageView({ src, alt = '', node }: ExtraProps & { src?: string; alt?: string }) {
  const editor = useEditor();
  const resolve = editor.resolveImage;
  const original = src || '';
  const native = Boolean(resolve && original && !/^(?:https?:\/\/|\/\/|data:)/i.test(original));
  const [resolved, setResolved] = useState('');
  const [failure, setFailure] = useState('');
  useEffect(() => {
    if (!native || !resolve) return;
    let active = true;
    setResolved(''); setFailure('');
    resolve(original).then((url) => { if (active) setResolved(url); }).catch((e: unknown) => {
      if (active) setFailure(e instanceof Error ? e.message : typeof e === 'string' && e ? e : '图片无法读取');
    });
    return () => { active = false; };
  }, [native, original, resolve]);
  const base = getFileParentPath(editor.documentPath || '');
  const url = native ? resolved : buildMarkdownImageSource(original, { baseDirectory: base, projectPath: base });
  const range = nodeRange(node);
  const image = url ? (url.startsWith('/v0/webui/fs/media?') ? <AuthorizedMarkdownImage source={url} alt={alt} /> : <img src={url} alt={alt} loading="lazy" />)
    : <span>{failure || alt || (native ? '读取图片…' : '图片')}</span>;
  if (!range) return image;
  const embedded = rasterData.test(original);
  // Change only the alt text of an inline image. Reference labels can also identify a definition.
  const markup = editor.source.slice(range.start, range.end);
  let destination = -1;
  if (embedded && markup.startsWith('![')) {
    let depth = 1;
    for (let i = 2; i < markup.length; i++) {
      if (markup[i] === '\\') i++;
      else if (markup[i] === '[') depth++;
      else if (markup[i] === ']' && --depth === 0) {
        if (markup[i + 1] === '(') destination = i;
        break;
      }
    }
  }
  return <MarkdownImageFrame alt={alt} start={range.start} end={range.end}
    select={() => editor.select?.(range.start, range.end)}
    remove={() => editor.remove(range)}
    rename={destination < 0 ? undefined : name => {
      const escaped = name.replace(/[\\[\]]/g, '\\$&').replace(/[\r\n]+/g, ' ');
      editor.replace(range, '![' + escaped + markup.slice(destination));
    }}
    edit={!embedded && <EditSource range={range} label="编辑图片说明和地址" />}>{image}</MarkdownImageFrame>;
}

function RawHtmlBlock({ html, range }: { html: string; range?: SourceRange }) {
  const editor = useEditor();
  return <MarkdownHtmlBlock html={html} start={range?.start} end={range?.end}
    resolveAsset={editor.resolveAsset} resolveImage={editor.resolveImage} />;
}

function BlockEditor({ range, label }: { range: SourceRange; label: string }) {
  const [open, setOpen] = useState(false);
  useEffect(() => {
    const receive = (event: Event) => {
      const detail = (event as CustomEvent<{ start: number; end: number }>).detail;
      if (detail && detail.start === range.start && detail.end === range.end) setOpen(true);
    };
    window.addEventListener('aih-markdown-edit-block', receive);
    return () => window.removeEventListener('aih-markdown-edit-block', receive);
  }, [range.start, range.end]);
  if (!open) return null;
  return <div className={styles.blockEditor} onKeyDown={(event) => { if (event.key === 'Escape') setOpen(false); }}>
    <div className={styles.blockEditorBar}>
      <span>编辑源码</span>
      <button type="button" onClick={() => setOpen(false)}>完成</button>
    </div>
    <SourceEditor autoFocus range={range} label={label} />
  </div>;
}

function CodeView({ node }: ExtraProps) {
  const editor = useEditor();
  const range = nodeRange(node);
  if (!node || !range) return null;
  const child = node.children[0];
  const text = child?.type === 'element' ? child.children[0] : undefined;
  const language = child?.type === 'element' && Array.isArray(child.properties.className)
    ? String(child.properties.className[0] || '').replace(/^language-/, '') : '';
  const value = editor.current(range);
  const parsed = text?.type === 'text' ? text.value.replace(/\n$/, '') : '';
  const lines = value.split(/\r\n|\r|\n/);
  const marker = /^\s*(`{3,}|~{3,})/.exec(lines[0])?.[1];
  const body = value === editor.source.slice(range.start, range.end) || !marker ? parsed :
    lines.slice(1, new RegExp(`^\\s*${marker[0]}{${marker.length},}\\s*$`).test(lines[lines.length - 1]) ? -1 : undefined).join('\n');
  const isMath = language === 'math';
  return <div className={styles.code} contentEditable={false} data-md-atom="" data-md-kind={language || 'code'}
    data-source-start={range.start} data-source-end={range.end} data-md-block-start={range.start} data-md-block-end={range.end}>
    {language === 'mermaid' ? <MermaidBlock code={body} variant="document" /> : <Suspense fallback={<pre><code>{body}</code></pre>}>{isMath ? <Formula formula={body} block /> : language === 'html'
      ? <MarkdownHtmlBlock html={body} resolveAsset={editor.resolveAsset} resolveImage={editor.resolveImage} />
      : <CodeBlock code={body} language={language} variant="document"><HighlightedCode body={body} language={language} /></CodeBlock>}</Suspense>}
    {language !== 'html' && <BlockEditor range={range} label={language === 'mermaid' ? '流程图源码' : isMath ? '公式源码' : '代码块源码'} />}
  </div>;
}

function tableCells(node: HastElement) {
  return node.children.filter((item): item is HastElement => item.type === 'element' && (item.tagName === 'td' || item.tagName === 'th'));
}

function cellText(node: ElementContent): string {
  if (node.type === 'text') return node.value;
  return node.type === 'element' ? node.children.map(cellText).join('') : '';
}

function isTaskNode(node?: ElementContent) {
  return node?.type === 'element' && Boolean(node.properties['data-task']);
}

const components: Components = {
  p({ node, children, ...rest }) {
    const tree = node ? isTextTreeParagraph(node.children.map(cellText).join('')) : false;
    const className = tree ? [rest.className, styles.textTree].filter(Boolean).join(' ') : rest.className;
    return <p {...rest} className={className}>{children}</p>;
  },
  table({ node, children, ...rest }) {
    const rows = node?.children.flatMap(section => section.type === 'element' ? section.children.filter(
      (row): row is HastElement => row.type === 'element' && row.tagName === 'tr'
    ) : []) || [];
    const cells = rows.map(tableCells).filter(row => row.length);
    const first = cells[0] || [];
    if (first.length < 5) return <table {...rest}>{children}</table>;
    const header = first[0]?.tagName === 'th' ? first : [];
    const data = header.length ? cells.slice(1) : cells;
    const columns = first.map((_, index) => {
      if (/^(#|ID|序号|编号|No\.?)$/i.test(header[index] ? cellText(header[index]).trim() : '')) return 49;
      if (data.some(row => row[index]?.children.some(isTaskNode))) return 164;
      if (data.length && data.every(row => !row[index] || !cellText(row[index]).trim())) return 124;
      return undefined;
    });
    const minWidth = columns.reduce<number>((total, width) => total + (width || 210), 0);
    return <div className={styles.tableScroll} role="region" aria-label="可横向滚动的 Markdown 表格" tabIndex={0}>
      <table {...rest} style={{ ...rest.style, minWidth }}><colgroup>{columns.map((width, index) =>
        <col key={index} style={width ? { width } : undefined} />)}</colgroup>{children}</table>
    </div>;
  },
  td({ node, children, ...rest }) {
    if (!node?.children.some(isTaskNode)) return <td {...rest}>{children}</td>;
    const parts = Children.toArray(children);
    if (parts.length !== node.children.length) return <td {...rest}>{children}</td>;
    return <td {...rest} className={styles.optionCell}>{parts.map((child, index) => {
      const next = node.children[index + 1];
      const pair = isTaskNode(node.children[index]) && next && !isTaskNode(next) && cellText(next).length <= 16;
      if (pair) return <span key={index} className={styles.optionPair}>{child}{parts[index + 1]}</span>;
      if (isTaskNode(node.children[index - 1]) && !isTaskNode(node.children[index]) && cellText(node.children[index]).length <= 16) return null;
      return child;
    })}</td>;
  },
  span({ node, children, ...rest }) {
    const props = node?.properties;
    if (!props || props['data-start'] === undefined) return <span {...rest}>{children}</span>;
    const range = { start: Number(props['data-start']), end: Number(props['data-end']) };
    const text = node?.children[0];
    const displayed = text?.type === 'text' ? text.value : '';
    if (props['data-task']) return <TaskField range={range} checked={displayed.toLowerCase() === 'x'} />;
    return <TextField range={range} displayed={displayed} append={Boolean(props['data-append'])} leading={String(props['data-prefix'] || '')} />;
  },
  code({ node, children, ...rest }) {
    const range = nodeRange(node);
    if (range && Array.isArray(node?.properties.className) && node.properties.className.includes('math-inline')) {
      const formula = node.children[0]?.type === 'text' ? node.children[0].value : '';
      return <span contentEditable={false} data-md-atom="" data-source-start={range.start} data-source-end={range.end}><Suspense fallback={formula}><Formula formula={formula} /></Suspense><EditSource range={range} label="编辑公式" /></span>;
    }
    return <code {...rest}>{children}</code>;
  },
  div({ node, children, ...rest }) {
    const html = node?.properties?.['data-html-source'];
    if (typeof html === 'string') return <RawHtmlBlock html={html} range={nodeRange(node)} />;
    return <div {...rest}>{children}</div>;
  },
  pre: CodeView,
  img: ImageView,
  a({ node, href, children }) {
    const range = nodeRange(node);
    const label = node?.children.flatMap(c => c.type === 'text' ? [c.value] : c.type === 'element' && c.children[0]?.type === 'text' ? [c.children[0].value] : []).join('') || '附件';
    const task = href && taskFromHref(href);
    if (task && href) return <MarkdownLinkPopover atomic range={range} label="编辑引用"
      editor={range && <SourceEditor autoFocus range={range} label="编辑引用" />}>
      <InlineTaskReference id={task.id} workspace={task.workspace} href={href} label={label} />
    </MarkdownLinkPopover>;
    const embedded = Boolean(href && downloadData.test(href));
    const object = href && (applicationId(href) ? 'application' : markdownClipboardPath(href) ? 'document' : undefined);
    const action = href && (embedded
      ? <a href={href} download={label} aria-label={`下载 ${label}`}><DownloadOutlined />下载</a>
      : <a href={href} data-md-object={object} target={object ? undefined : '_blank'} rel="noopener noreferrer"
        aria-label={`打开 ${label}`}><ExportOutlined />打开</a>);
    return <MarkdownLinkPopover range={range} label="编辑链接" action={action}
      editor={range && <SourceEditor autoFocus range={range} label="编辑链接" />}>{children}</MarkdownLinkPopover>;
  }
};

function EditableMarkdown({ source, onChange, onHistory, cursorLine, onOutline, onSelectRange, documentPath, resolveImage, resolveAsset }: Props) {
  const host = useRef<HTMLDivElement>(null);
  const active = useRef<Editing | null>(null);
  const [, refresh] = useState(0);
  const session = active.current;
  // Keep the AST and the browser's text node stable across composition/typing.
  // An independent source change (undo, a toolbar command, reopening a file)
  // invalidates the edit, so stale offsets can never overwrite the new document.
  const ownsSource = session && session.last === source;
  const renderSource = ownsSource ? session.source : source;
  const renderLine = ownsSource ? session.cursorLine : cursorLine;
  const plugins = useMemo(() => [editableProjection(renderSource, renderLine)], [renderSource, renderLine]);
  const input = useMemo(() => ({ ...compactPreviewImages(renderSource), outline: collectOutline() }), [renderSource]);
  const rawMermaid = useMemo(() => remarkRawMermaid(renderSource), [renderSource]);
  const remarkPlugins = useMemo(() => [...(input.plugin ? [input.plugin] : []), ...markdownPlugins, rawMermaid, input.outline.plugin], [input, rawMermaid]);
  useLayoutEffect(() => { if (input.outline.headings) onOutline?.(input.outline.headings); }, [input, onOutline]);
  const { revision, apply } = usePreviewEditing({ host, source, whole: cursorLine === undefined, change: onChange, history: onHistory, select: onSelectRange });
  const view = useMemo(() => <ReactMarkdown key={revision} remarkPlugins={remarkPlugins} rehypePlugins={plugins} components={components} urlTransform={urlTransform}>{input.text}</ReactMarkdown>, [input, remarkPlugins, plugins, revision]);
  useLayoutEffect(() => {
    if (!active.current || active.current.last === source) return;
    active.current = null;
    const field = document.activeElement;
    if (field instanceof HTMLElement && host.current?.contains(field)) field.blur();
    refresh(n => n + 1);
  }, [source]);
  const latestSource = useRef(source);
  latestSource.current = source;
  const newline = useMemo(() => renderSource.includes('\r\n') ? '\r\n' : '\n', [renderSource]);
  const context = useMemo<EditorContext>(() => ({
    source: renderSource, newline, select: onSelectRange, documentPath, resolveImage, resolveAsset,
    begin(range) { active.current = { source: renderSource, last: latestSource.current, range, cursorLine: renderLine }; },
    remove(range) { apply({ ...range, insert: '', caret: range.start }); },
    end() { if (active.current) { active.current = null; refresh(n => n + 1); } },
    current(range) {
      const editing = active.current;
      if (!editing || source !== editing.last || range.start > editing.range.start || range.end < editing.range.end) return renderSource.slice(range.start, range.end);
      return source.slice(range.start, range.end + source.length - renderSource.length);
    },
    replace(range, raw) {
      const next = renderSource.slice(0, range.start) + raw + renderSource.slice(range.end);
      if (active.current) active.current.last = next;
      if (next !== latestSource.current) onChange(next);
    }
  }), [renderSource, source, renderLine, newline, onSelectRange, documentPath, resolveImage, resolveAsset, onChange, apply]);
  return <Context.Provider value={context}><div ref={host} contentEditable suppressContentEditableWarning role="textbox" aria-multiline="true" data-md-prose="" data-empty={!source || undefined} className={`${prose.messageMarkdown} ${styles.document}`} aria-label={cursorLine === undefined ? '可编辑 Markdown 预览' : '可编辑 Markdown 局部预览'}>{view}</div>
    {cursorLine === undefined && <PreviewBlockAction host={host} source={source} apply={apply} />}
  </Context.Provider>;
}

export default memo(EditableMarkdown);
