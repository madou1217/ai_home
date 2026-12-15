import type { ExtraProps } from 'react-markdown';
import { isTextTreeParagraph } from './markdown-text-tree';

type Element = NonNullable<ExtraProps['node']>;
// rehype 在 allowDangerousHtml 下会保留 raw 节点；hast 的 ElementContent 类型不含它。
type RawNode = { type: 'raw'; value: string; position?: Element['position'] };
type Child = Element['children'][number] | RawNode;
type Parent = { children: Child[]; tagName?: string };
export interface SourceRange { start: number; end: number }

export function nodeRange(node?: Element): SourceRange | undefined {
  const start = node?.position?.start.offset;
  const end = node?.position?.end.offset;
  return start !== undefined && end !== undefined ? { start, end } : undefined;
}

function field(start: number, end: number, text: string, task = false): Element {
  return {
    type: 'element', tagName: 'span',
    properties: { 'data-start': start, 'data-end': end, ...(task ? { 'data-task': true } : {}) },
    children: [{ type: 'text', value: text }]
  };
}

interface LineWindow { first: number; last: number }

// Use the parser's fence positions. Tildes, long delimiters, nested quotes and
// unfinished blocks all have source positions without another Markdown parser.
function findFence(parent: Parent, line: number): Element | undefined {
  for (const child of parent.children) {
    if (child.type !== 'element') continue;
    const pos = child.position;
    if (pos && (pos.start.line > line || pos.end.line < line)) continue;
    if (child.tagName === 'pre') return child;
    const nested = findFence(child, line);
    if (nested) return nested;
  }
}

function editableLine(start: number, raw: string, displayed: string): Child[] {
  if (raw !== displayed || !raw.includes('[')) return [field(start, start + raw.length, displayed)];
  const children: Child[] = [];
  let offset = 0;
  for (const match of raw.matchAll(/\[[ xX]\]/g)) {
    const index = match.index!;
    if (index > offset) children.push(field(start + offset, start + index, raw.slice(offset, index)));
    children.push(field(start + index + 1, start + index + 2, match[0][1], true));
    offset = index + 3;
  }
  if (offset < raw.length) children.push(field(start + offset, start + raw.length, displayed.slice(offset)));
  return children;
}

function textFields(node: Extract<Child, { type: 'text' }>, source: string, window: LineWindow | undefined, preserveIndent = false): Child[] {
  const pos = node.position;
  if (pos?.start.offset === undefined || pos.end.offset === undefined) return [node];
  const raw = source.slice(pos.start.offset, pos.end.offset);
  // Block quotes and indented list continuations can carry a Markdown prefix
  // on every line. Each line owns only its text, leaving those prefixes intact.
  const lines = raw.match(/[^\r\n]*(?:\r\n|\r|\n|$)/g) || [];
  const visible = node.value.split(/\r\n|\r|\n/);
  const output: Child[] = [];
  let offset = pos.start.offset;
  for (let i = 0; i < visible.length && i < lines.length; i++) {
    const line = pos.start.line + i;
    const lineStart = offset;
    const lineText = lines[i].replace(/[\r\n]+$/, '');
    offset += lines[i].length;
    if (window && (line < window.first || line > window.last)) continue;
    const value = visible[i];
    const prefix = i && lineText.endsWith(value) ? lineText.length - value.length : 0;
    if (output.length) output.push({ type: 'text', value: '\n' });
    // 层级树依赖续行缩进对齐；CommonMark 会剥掉行首空格，这里按源码原文保留。
    if (preserveIndent) {
      const quote = /^[ \t]*(?:>[ \t]?)+/.exec(lineText)?.[0].length || 0;
      const text = lineText.slice(quote);
      output.push(...editableLine(lineStart + quote, text, text));
    } else {
      output.push(...editableLine(lineStart + prefix, lineText.slice(prefix), value));
    }
  }
  return output;
}

// CommonMark 会在 </style>、</script> 等结束标签处切断 HTML 块，紧跟的标记会变成
// 第二个 raw 节点。没有空行分隔时把它们并回一段，样式才能和标记进入同一个预览。
function mergeAdjacentRaw(children: Child[], source: string): Child[] {
  const output: Child[] = [];
  let pendingRaw: RawNode | null = null;
  let pendingGap = '';
  const flush = () => {
    if (pendingRaw) {
      output.push(pendingRaw);
      pendingRaw = null;
    }
    if (pendingGap) {
      output.push({ type: 'text', value: pendingGap });
      pendingGap = '';
    }
  };
  for (const child of children) {
    // hast 在 HTML 块之间插入只含换行的 text 节点；先挂起，确认下一块仍是 HTML 再合并。
    if (child.type === 'text' && !child.value.trim()) {
      if (pendingRaw) {
        pendingGap += child.value;
        continue;
      }
      output.push(child);
      continue;
    }
    if (child.type === 'raw') {
      if (pendingRaw && pendingRaw.position && child.position) {
        const start = pendingRaw.position.end.offset;
        const end = child.position.start.offset;
        const gap = start !== undefined && end !== undefined ? source.slice(start, end) : '';
        const lines = gap.split(String.fromCharCode(13)).join('').split(String.fromCharCode(10));
        if (lines.length <= 2) {
          const previous: RawNode = pendingRaw;
          const position = previous.position!;
          pendingRaw = {
            type: 'raw',
            value: previous.value + pendingGap + child.value,
            position: { start: position.start, end: child.position.end }
          };
          pendingGap = '';
          continue;
        }
      }
      flush();
      pendingRaw = child;
      continue;
    }
    flush();
    output.push(child);
  }
  flush();
  return output;
}

function project(parent: Parent, source: string, window?: LineWindow, taskStart?: number, preserveIndent = false): void {
  const parentTag = parent.tagName?.toLowerCase() || '';
  parent.children = mergeAdjacentRaw(parent.children, source).flatMap((child): Child[] => {
    const pos = child.position;
    if (window && pos && (pos.start.line > window.last || pos.end.line < window.first)) return [];
    if (child.type === 'text') return textFields(child, source, window, preserveIndent);
    if (child.type === 'raw' && pos?.start.offset !== undefined && pos.end.offset !== undefined) {
      // 顶层 / 引用 / 列表项里的 HTML 块交给预览渲染；段落内的行内 HTML 仍按源码显示。
      const onlyComments = !child.value.replace(/<!--[\s\S]*?-->/g, '').trim();
      if (!onlyComments && (!parentTag || parentTag === 'blockquote' || parentTag === 'li')) {
        return [{
          type: 'element', tagName: 'div',
          properties: {
            'data-html-source': child.value,
            'data-md-atom': '', 'data-source-start': pos.start.offset, 'data-source-end': pos.end.offset,
            'data-md-block-start': pos.start.offset, 'data-md-block-end': pos.end.offset,
            contentEditable: 'false'
          },
          children: [], position: child.position
        }];
      }
      return [field(pos.start.offset, pos.end.offset, child.value)];
    }
    if (child.type !== 'element') return [child];
    if (/^h[1-6]$/.test(child.tagName) && pos) child.properties['data-md-heading-line'] = pos.start.line;
    const range = nodeRange(child);
    const complete = !window || !!pos && pos.start.line >= window.first && pos.end.line <= window.last;
    if (complete && range && /^(?:p|h[1-6]|li|blockquote|table|hr)$/.test(child.tagName)) {
      child.properties['data-md-block-start'] = range.start;
      child.properties['data-md-block-end'] = range.end;
    }
    if (complete && range && ['strong', 'em', 'del', 'code'].includes(child.tagName)) {
      child.properties['data-md-mark-start'] = range.start;
      child.properties['data-md-mark-end'] = range.end;
    }
    if (range && child.tagName === 'hr') {
      child.properties['data-md-atom'] = '';
      child.properties['data-source-start'] = range.start;
      child.properties['data-source-end'] = range.end;
      child.properties.contentEditable = 'false';
    }
    if (child.tagName === 'input' && child.properties.type === 'checkbox' && taskStart !== undefined) {
      return [field(taskStart, taskStart + 1, source[taskStart], true)];
    }
    // Pre owns its source, including languages Mermaid needs to render. Inline
    // code owns its content but leaves the opening and closing ticks in place.
    if (child.tagName === 'pre') return [child];
    if (child.tagName === 'code' && Array.isArray(child.properties.className) && child.properties.className.includes('math-inline')) return [child];
    if (child.tagName === 'code' && range) {
      const raw = source.slice(range.start, range.end);
      const ticks = /^`+/.exec(raw)?.[0].length || 0;
      const body = raw.slice(ticks, raw.length - ticks);
      const pad = /^ [\s\S]* $/.test(body) && /[^ ]/.test(body) ? 1 : 0;
      const label = child.children[0];
      child.children = [field(range.start + ticks + pad, range.end - ticks - pad, label?.type === 'text' ? label.value : body)];
      return [child];
    }
    let task = taskStart;
    if (child.tagName === 'li' && range) {
      const firstLine = source.slice(range.start, range.end).split(/\r\n|\r|\n/, 1)[0];
      const match = /^(?:[*+-]|\d+[.)])[ \t]+\[([ xX])\]/.exec(firstLine);
      task = match ? range.start + match[0].length - 2 : undefined;
    }
    if (range && child.children.length === 0 && ['td', 'th', 'p', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6'].includes(child.tagName)) {
      const start = /^h[1-6]$/.test(child.tagName) ? range.end : range.start + (source[range.start] === '|' ? 1 : 0);
      const empty = field(start, start, '');
      if (start === range.end && /#/.test(source[start - 1] || '')) empty.properties['data-prefix'] = ' ';
      child.children = [empty];
    } else {
      // CommonMark omits outer spaces from rendered paragraphs. Keep them addressable while editing.
      const first = child.children[0]?.position?.start.offset;
      const last = child.children.at(-1)?.position?.end.offset;
      const textTree = child.tagName === 'p' && !!range && isTextTreeParagraph(source.slice(range.start, range.end));
      project(child, source, window, task, preserveIndent || textTree);
      if (range && child.tagName === 'p') {
        if (first !== undefined && first > range.start && /^[ \t]+$/.test(source.slice(range.start, first))) {
          child.children.unshift(field(range.start, first, source.slice(range.start, first)));
        }
        if (last !== undefined && last < range.end && /^[ \t]+$/.test(source.slice(last, range.end))) {
          child.children.push(field(last, range.end, source.slice(last, range.end)));
        }
      }
    }
    return [child];
  });
}

export function editableProjection(source: string, cursorLine?: number) {
  return () => (tree: unknown) => {
    const root = tree as Parent;
    let window: LineWindow | undefined;
    let atEnd = true;
    if (cursorLine !== undefined) {
      const lines = source.match(/[^\r\n]*(?:\r\n|\r|\n|$)/g) || [''];
      const lastLine = source.length && !/[\r\n]$/.test(source) ? lines.length - 1 : lines.length;
      const line = Math.max(1, Math.min(cursorLine, lastLine));
      const fence = findFence(root, line)?.position;
      window = { first: Math.max(1, (fence?.start.line ?? line) - 2), last: Math.min(lastLine, (fence?.end.line ?? line) + 2) };
      atEnd = window.last === lastLine;
      if (!fence && line < lastLine && !lines[line - 1].trim() && !root.children.some(child => child.position && child.position.start.line <= line && child.position.end.line >= line)) {
        const offset = lines.slice(0, line - 1).join('').length;
        const after = root.children.findIndex(child => child.position && child.position.start.line > line);
        root.children.splice(after < 0 ? root.children.length : after, 0, { type: 'element', tagName: 'p', properties: {}, children: [field(offset, offset, '')] });
      }
    }
    project(root, source, window);
    if (atEnd) {
      const end = source.length;
      const tail = field(end, end, '');
      tail.properties['data-append'] = true;
      root.children.push({ type: 'element', tagName: 'p', properties: {}, children: [tail] });
    }
    if (window) {
      root.children.unshift({ type: 'element', tagName: 'small', properties: { 'aria-label': '局部渲染范围' }, children: [{ type: 'text', value: `第 ${window.first}–${window.last} 行` }] });
    }
  };
}
