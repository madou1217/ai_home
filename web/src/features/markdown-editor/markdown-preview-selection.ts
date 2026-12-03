import type { SourceRange } from './markdown-source';

const leafSelector = '[data-source-start][data-source-end]';
const markSelector = '[data-md-mark-start]';
export interface PreviewPoint { field: HTMLElement; offset: number }
export interface PreviewRange { first: PreviewPoint; last: PreviewPoint }

const startOf = (field: HTMLElement) => Number(field.dataset.sourceStart);
const endOf = (field: HTMLElement) => Number(field.dataset.sourceEnd);
export const previewLeaves = (root: Element) => Array.from(root.querySelectorAll<HTMLElement>(leafSelector));
const isAtom = (field: HTMLElement) => field.hasAttribute('data-md-atom');

function rawIndex(field: HTMLElement, source: string, index: number) {
  const start = startOf(field);
  const end = endOf(field);
  const shown = field.textContent || '';
  if (index <= 0) return start;
  if (index >= shown.length) return end;
  if (end - start === shown.length) return start + index;
  const raw = source.slice(start, end);
  // Markdown escapes and character references can occupy more source units than a rendered glyph.
  let visible = 0;
  let pos = 0;
  while (visible < index && pos < raw.length) {
    if (raw[pos] === '\\' && /[!-/:-@[-`{-~]/.test(raw[pos + 1] || ' ')) pos++;
    if (raw[pos] === '&') {
      const ref = /^&(?:#[xX][\da-fA-F]+|#\d+|[a-zA-Z][a-zA-Z0-9]+);/.exec(raw.slice(pos, pos + 40));
      if (ref) {
        const decoder = document.createElement('textarea');
        decoder.innerHTML = ref[0];
        if (decoder.value !== ref[0] && shown.startsWith(decoder.value, visible)) {
          visible += decoder.value.length; pos += ref[0].length; continue;
        }
      }
    }
    pos++; visible++;
  }
  return start + pos;
}

function endpoint(root: HTMLElement, source: string, node: Node, index: number, forward: boolean): PreviewPoint | undefined {
  if (!root.contains(node)) return;
  const el = node instanceof Element ? node : node.parentElement;
  const image = el?.closest('[data-md-image-caret]')?.previousElementSibling;
  if (image instanceof HTMLElement && image.hasAttribute('data-md-image-end')) return { field: image, offset: endOf(image) };
  const field = el?.closest<HTMLElement>(leafSelector);
  if (field) {
    if (isAtom(field)) return { field, offset: forward ? startOf(field) : endOf(field) };
    const before = document.createRange();
    before.selectNodeContents(field); before.setEnd(node, index);
    return { field, offset: rawIndex(field, source, before.toString().length) };
  }
  // Browser selections at block edges often point between elements, including around non-editable images.
  const point = document.createRange();
  point.setStart(node, index); point.collapse(true);
  let previous: HTMLElement | undefined;
  for (const candidate of previewLeaves(root)) {
    const contents = document.createRange();
    contents.selectNode(candidate);
    if (point.compareBoundaryPoints(Range.START_TO_START, contents) <= 0) {
      if (previous && node.contains(previous) && !node.contains(candidate)) return { field: previous, offset: endOf(previous) };
      if (!forward && previous) return { field: previous, offset: endOf(previous) };
      return { field: candidate, offset: startOf(candidate) };
    }
    previous = candidate;
  }
  return previous && { field: previous, offset: endOf(previous) };
}

export function previewRange(root: HTMLElement, source: string, range: AbstractRange): PreviewRange | undefined {
  const first = endpoint(root, source, range.startContainer, range.startOffset, true);
  const last = range.collapsed ? first : endpoint(root, source, range.endContainer, range.endOffset, false);
  if (first && last) return { first, last };
}

// A collapsed range beside a non-editable element has no text box in WebKit or Chromium.
export function focusAfterPreviewImage(image: HTMLElement) {
  const anchor = image.nextElementSibling;
  const root = image.closest<HTMLElement>('[data-md-prose]');
  if (!root || !anchor?.hasAttribute('data-md-image-caret') || !anchor.firstChild) return false;
  root.focus({ preventScroll: true });
  document.getSelection()?.collapse(anchor.firstChild, 0);
  return true;
}

export function focusPreviewAt(root: HTMLElement, source: string, offset: number, preferNext = false) {
  const fields = previewLeaves(root);
  const field = fields.find(f => endOf(f) >= offset && !(preferNext && endOf(f) === offset && startOf(f) < offset)) || fields.at(-1);
  if (!field) return;
  root.focus({ preventScroll: true });
  if (isAtom(field) && field.parentNode) {
    if (offset >= endOf(field) && focusAfterPreviewImage(field)) return;
    const index = Array.prototype.indexOf.call(field.parentNode.childNodes, field) as number;
    document.getSelection()?.collapse(field.parentNode, index + Number(offset >= endOf(field)));
    return;
  }
  const node = field.firstChild;
  let index = Math.max(0, offset - startOf(field));
  if (node?.nodeType === Node.TEXT_NODE && endOf(field) - startOf(field) !== node.textContent!.length) {
    let low = 0, high = node.textContent!.length;
    while (low < high) {
      const mid = (low + high) >>> 1;
      if (rawIndex(field, source, mid) < offset) low = mid + 1; else high = mid;
    }
    index = low;
  }
  document.getSelection()?.collapse(node?.nodeType === Node.TEXT_NODE ? node : field,
    node?.nodeType === Node.TEXT_NODE ? Math.min(index, node.textContent!.length) : 0);
}

function marks(field: HTMLElement) {
  const result: HTMLElement[] = [];
  for (let el = field.parentElement?.closest<HTMLElement>(markSelector); el; el = el.parentElement?.closest<HTMLElement>(markSelector)) result.push(el);
  return result;
}

function edges(mark: HTMLElement) {
  const leaves = previewLeaves(mark);
  const first = leaves[0], last = leaves[leaves.length - 1];
  // Use the outermost child mark as the content edge so nested delimiters are counted exactly once.
  const innerAt = (leaf: HTMLElement) => {
    const parents = marks(leaf);
    return parents[parents.indexOf(mark) - 1];
  };
  return { start: startOf(first), end: endOf(last),
    innerStart: Number(innerAt(first)?.dataset.mdMarkStart ?? startOf(first)),
    innerEnd: Number(innerAt(last)?.dataset.mdMarkEnd ?? endOf(last)) };
}

export function blockRemoval(source: string, block: HTMLElement): PreviewEdit {
  let start = Number(block.dataset.mdBlockStart), end = Number(block.dataset.mdBlockEnd);
  const after = /^(?:[ \t]*(?:\r\n|\r|\n))+/.exec(source.slice(end));
  if (after) end += after[0].length;
  else if (end === source.length) start -= /(?:\r\n|\r|\n)(?:[ \t]*(?:\r\n|\r|\n))*$/.exec(source.slice(0, start))?.[0].length || 0;
  return { start, end, insert: '', caret: start };
}

export interface PreviewEdit extends SourceRange { insert: string; caret: number }
export function replacePreviewRange(source: string, { first, last }: PreviewRange, insert: string): PreviewEdit {
  let start = first.offset, end = last.offset, close = '', open = '';
  if (end > start) {
    const firstCell = first.field.closest('td,th'), lastCell = last.field.closest('td,th');
    if (firstCell && lastCell && firstCell !== lastCell && firstCell.closest('table') === lastCell.closest('table')) {
      const cells = Array.from(firstCell.closest('table')!.querySelectorAll('th,td'));
      const edits = cells.slice(cells.indexOf(firstCell), cells.indexOf(lastCell) + 1).flatMap(cell => {
        const fields = previewLeaves(cell);
        if (!fields.length) return [];
        const from = cell === firstCell ? first : { field: fields[0], offset: startOf(fields[0]) };
        const tail = fields[fields.length - 1];
        const to = cell === lastCell ? last : { field: tail, offset: endOf(tail) };
        return [replacePreviewRange(source, { first: from, last: to }, cell === firstCell ? insert : '')];
      });
      let result = '';
      let pos = edits[0].start;
      for (const edit of edits) { result += source.slice(pos, edit.start) + edit.insert; pos = edit.end; }
      return { start: edits[0].start, end: pos, insert: result, caret: edits[0].caret };
    }
    const block = first.field.closest<HTMLElement>('p[data-md-block-start],h1,h2,h3,h4,h5,h6,li[data-md-block-start]');
    if (!insert && block?.hasAttribute('data-md-block-start') && block.contains(last.field)) {
      const leaves = previewLeaves(block);
      if (first.field === leaves[0] && last.field === leaves.at(-1) && start === startOf(first.field) && end === endOf(last.field)) {
        return blockRemoval(source, block);
      }
    }
    // Keep the formatting of surviving text on either side. Completely selected marks include their delimiters.
    for (const mark of marks(first.field)) {
      const a = Number(mark.dataset.mdMarkStart), z = Number(mark.dataset.mdMarkEnd);
      const span = edges(mark);
      if (first.offset === span.start && end >= span.end && (!insert || !mark.contains(last.field))) {
        start = Math.min(start, a); end = Math.max(end, z);
      } else if (!mark.contains(last.field)) close += source.slice(span.innerEnd, z);
    }
    for (const mark of marks(last.field)) {
      const a = Number(mark.dataset.mdMarkStart), z = Number(mark.dataset.mdMarkEnd);
      const span = edges(mark);
      if (last.offset === span.end && start <= span.start && (!insert || !mark.contains(first.field))) {
        start = Math.min(start, a); end = Math.max(end, z);
      } else if (!mark.contains(first.field)) open = source.slice(a, span.innerStart) + open;
    }
  }
  const prefix = start === end && insert ? first.field.dataset.prefix || '' : '';
  return { start, end, insert: close + prefix + insert + open, caret: start + close.length + prefix.length + insert.length };
}

export function boundaryDelete(root: HTMLElement, source: string, point: PreviewPoint, backwards: boolean): PreviewEdit | undefined {
  const { field, offset } = point;
  if (isAtom(field) && offset === (backwards ? endOf(field) : startOf(field))) {
    return { start: startOf(field), end: endOf(field), insert: '', caret: startOf(field) };
  }
  if (offset !== (backwards ? startOf(field) : endOf(field))) return;
  const fields = previewLeaves(root);
  const neighbour = fields[fields.indexOf(field) + (backwards ? -1 : 1)];
  if (!neighbour) return;
  const from = backwards ? neighbour : field, to = backwards ? field : neighbour;
  const start = endOf(from), end = startOf(to);
  const cell = field.closest('th,td');
  const stop = (caret: number) => ({ start: offset, end: offset, insert: '', caret });
  if (cell !== neighbour.closest('th,td')) return stop(backwards ? start : end);
  if (isAtom(neighbour)) return { start: startOf(neighbour), end: endOf(neighbour), insert: '', caret: startOf(neighbour) };
  if (to.hasAttribute('data-placeholder')) {
    if (end <= start || !/^\s+$/.test(source.slice(start, end))) return stop(start);
    return { start, end, insert: '', caret: start };
  }
  const between = source.slice(start, end);
  if (/[\r\n]/.test(between)) {
    const closing = between.slice(0, between.search(/[\r\n]/));
    const lastMark = marks(to).at(-1);
    const opening = lastMark ? source.slice(Number(lastMark.dataset.mdMarkStart), end) : '';
    return { start, end, insert: closing + opening, caret: start };
  }
  // Same rendered line, different inline style. Delete a grapheme from the neighbouring run.
  const text = neighbour.textContent || '';
  const segmenter = new Intl.Segmenter(undefined, { granularity: 'grapheme' });
  const part = segmenter.segment(text).containing(backwards ? text.length - 1 : 0);
  if (!part) return stop(backwards ? start : end);
  return replacePreviewRange(source, {
    first: { field: neighbour, offset: rawIndex(neighbour, source, part.index) },
    last: { field: neighbour, offset: rawIndex(neighbour, source, part.index + part.segment.length) },
  }, '');
}
