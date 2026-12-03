import type { ExtraProps } from 'react-markdown';

type Element = NonNullable<ExtraProps['node']>;
type Child = Element['children'][number];
type Parent = Pick<Element, 'children'>;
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

function textFields(node: Extract<Child, { type: 'text' }>, source: string, window: LineWindow | undefined): Child[] {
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
    output.push(...editableLine(lineStart + prefix, lineText.slice(prefix), value));
  }
  return output;
}

function project(parent: Parent, source: string, window?: LineWindow, taskStart?: number): void {
  parent.children = parent.children.flatMap((child): Child[] => {
    const pos = child.position;
    if (window && pos && (pos.start.line > window.last || pos.end.line < window.first)) return [];
    if (child.type === 'text') return textFields(child, source, window);
    if (child.type === 'raw' && pos?.start.offset !== undefined && pos.end.offset !== undefined) {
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
      project(child, source, window, task);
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
