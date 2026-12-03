import { unified } from 'unified';
import remarkParse from 'remark-parse';
import remarkGfm from 'remark-gfm';
import remarkMath from 'remark-math';

const parser = unified().use(remarkParse).use(remarkGfm).use(remarkMath);
const glyph = '\uFFFC'; // Monaco stores one object replacement character per inline image.
const imageData = /data:image\/([\w.+-]+);base64,([A-Za-z0-9+/]+={0,2})/gi;
type Node = ReturnType<typeof parser.parse>['children'][number];
interface Span { start: number; end: number; at: number }
export interface ImageAtom extends Span { label: string; hiddenLines: number }
export interface SourceProjection {
  source: string; text: string; images: ImageAtom[];
  toRaw: (offset: number) => number;
  toView: (offset: number, right?: boolean) => number;
}

// Replace long payloads before parsing the Markdown structure. Positions in the
// small syntax tree still map exactly to the original file, including titles.
function inlineImages(source: string) {
  if (!/data:image\//i.test(source)) return [];
  const payloads: Span[] = [];
  let removed = 0;
  const syntax = source.replace(imageData, (url, _mime: string, data: string, offset: number) => {
    const start = offset + url.length - data.length;
    payloads.push({ start, end: start + data.length, at: start - removed });
    removed += data.length - 1;
    return url.slice(0, -data.length) + 'A';
  });
  if (!payloads.length) return [];
  const ranges: Array<{start: number; end: number; label: string}> = [];
  function record(node: Node, url: string, name: string) {
    const match = /^data:image\/([\w.+-]+);base64,A$/i.exec(url);
    const pos = node.position;
    if (!match || pos?.start.offset === undefined || pos.end.offset === undefined) return;
    const payload = previous(payloads, pos.end.offset, 'at');
    if (!payload || payload.at < pos.start.offset) return;
    const padding = source[payload.end - 1] === '=' ? (source[payload.end - 2] === '=' ? 2 : 1) : 0;
    const bytes = Math.max(0, Math.floor((payload.end - payload.start) * .75) - padding);
    const size = bytes < 1024 ? bytes + ' B' : bytes < 1048576 ? Math.round(bytes / 1024) + ' KB' : (bytes / 1048576).toFixed(1) + ' MB';
    const title = (name.trim() || match[1].toUpperCase() + ' 图片').replace(/\s+/g, ' ');
    ranges.push({ start: rawOffset(payloads, pos.start.offset), end: rawOffset(payloads, pos.end.offset),
      label: (title.length > 35 ? title.slice(0, 34) + '…' : title) + ' · ' + size });
  }
  function visit(node: Node) {
    if (node.type === 'image') record(node, node.url, node.alt || '');
    // Keep the data definition compact even after its last reference is removed.
    else if (node.type === 'definition') record(node, node.url, node.label || node.identifier);
    if ('children' in node) node.children.forEach(visit);
  }
  parser.parse(syntax).children.forEach(visit);
  return ranges.sort((a, b) => a.start - b.start);
}

function previous(spans: Span[], position: number, key: 'at' | 'start') {
  let lo = 0, hi = spans.length;
  while (lo < hi) {
    const mid = (lo + hi) >>> 1;
    if (spans[mid][key] < position) lo = mid + 1;
    else hi = mid;
  }
  return spans[lo - 1];
}
function rawOffset(spans: Span[], offset: number) {
  const span = previous(spans, offset, 'at');
  return span ? span.end + offset - span.at - 1 : offset;
}

type ImageRange = Pick<ImageAtom, 'start' | 'end' | 'label'>;

function projectRanges(source: string, ranges: ImageRange[]): SourceProjection {
  const spans: Span[] = [];
  const images: ImageAtom[] = [];
  const chunks: string[] = [];
  let last = 0, removed = 0;
  // Monaco edits LF text. Preserve original line endings in the canonical file.
  function plain(end: number) {
    const text = source.slice(last, end);
    for (const crlf of text.matchAll(/\r\n/g)) {
      const start = last + crlf.index!;
      spans.push({ start, end: start + 2, at: start - removed });
      removed++;
    }
    chunks.push(text.replace(/\r\n?/g, '\n'));
  }
  for (const image of ranges) {
    plain(image.start);
    const hiddenLines = source.slice(image.start, image.end).match(/\r\n?|\n/g)?.length || 0;
    const atom = { ...image, at: image.start - removed, hiddenLines };
    images.push(atom); spans.push(atom);
    removed += image.end - image.start - 1;
    chunks.push(glyph);
    last = image.end;
  }
  plain(source.length);
  return { source, text: chunks.join(''), images,
    toRaw: offset => rawOffset(spans, offset),
    toView(offset, right = false) {
      const span = previous(spans, offset, 'start');
      if (!span) return offset;
      return offset < span.end ? span.at + Number(right) : span.at + 1 + offset - span.end;
    } };
}

export function projectSource(source: string): SourceProjection {
  return projectRanges(source, inlineImages(source));
}

// Advance by exactly one Monaco event. Its model may already contain more edits
// from the same IME operation. Until those arrive, keep all unaffected atoms at
// their current visible positions, even if the surrounding Markdown changed.
export function applySourceChanges(view: SourceProjection, changes: readonly {rangeOffset: number; rangeLength: number; text: string}[]) {
  const newline = view.source.includes('\r\n') ? '\r\n' : '\n';
  const edits = changes.map(change => ({ start: view.toRaw(change.rangeOffset),
    end: view.toRaw(change.rangeOffset + change.rangeLength), text: change.text.replace(/\r\n?|\n/g, newline) }))
    .sort((a, b) => a.start - b.start || a.end - b.end);
  const kept: ImageRange[] = [];
  const chunks: string[] = [];
  let last = 0, shift = 0, index = 0;
  for (const edit of edits) {
    while (index < view.images.length && view.images[index].end <= edit.start) {
      const image = view.images[index++];
      kept.push({ start: image.start + shift, end: image.end + shift, label: image.label });
    }
    while (index < view.images.length && view.images[index].start < edit.end) index++;
    chunks.push(view.source.slice(last, edit.start), edit.text);
    shift += edit.text.length - (edit.end - edit.start);
    last = edit.end;
  }
  for (const image of view.images.slice(index)) kept.push({ start: image.start + shift, end: image.end + shift, label: image.label });
  chunks.push(view.source.slice(last));
  return projectRanges(chunks.join(''), kept);
}

// Share one projection between the visible editor and document statistics, and
// release the previous file when this window moves on.
export function sourceProjector() {
  let last: SourceProjection | undefined;
  return (source: string) => {
    if (!last || last.source !== source) last = projectSource(source);
    return last;
  };
}
