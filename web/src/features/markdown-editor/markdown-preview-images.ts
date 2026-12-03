import type { Root } from 'mdast';
import type { Node } from 'unist';

// Keep multi-megabyte image URLs out of the Markdown tokenizer. Restore the original strings and
// source positions before any rendering plugin sees the tree, including URLs inside literal code.
export function compactPreviewImages(source: string) {
  if (!/data:image\//i.test(source)) return { text: source };
  let prefix = 'aihPreviewPayload';
  while (source.includes(prefix)) prefix += 'X';
  const blobs: { at: number; rawEnd: number; end: number; value: string }[] = [];
  let removed = 0;
  const text = source.replace(/(data:image\/[\w.+-]+;base64,)([a-z\d+/=]{256,})/gi,
    (_url, header: string, value: string, offset: number) => {
      const tag = prefix + blobs.length + 'Z';
      const start = offset + header.length;
      const at = start - removed;
      blobs.push({ at, end: at + tag.length, rawEnd: start + value.length, value });
      removed += value.length - tag.length;
      return header + tag;
    });
  if (!blobs.length) return { text: source };
  const token = new RegExp(prefix + '(\\d+)Z', 'g');
  const offsetOf = (n: number) => {
    let left = 0, right = blobs.length;
    while (left < right) {
      const mid = (left + right) >>> 1;
      if (blobs[mid].end <= n) left = mid + 1; else right = mid;
    }
    const prior = blobs[left - 1];
    return prior ? n + prior.rawEnd - prior.end : n;
  };
  const lineStarts = [0];
  for (const match of text.matchAll(/\r\n|[\r\n]/g)) lineStarts.push(offsetOf(match.index! + match[0].length));
  function restore(node: Node, seen: WeakSet<object>) {
    if (node.position) {
      for (const point of [node.position.start, node.position.end]) {
        if (point.offset === undefined) continue;
        // Some parser nodes share a point object with their parent.
        if (seen.has(point)) continue;
        seen.add(point);
        point.offset = offsetOf(point.offset);
        point.column = point.offset - lineStarts[point.line - 1] + 1;
      }
    }
    for (const [key, value] of Object.entries(node)) {
      if (typeof value === 'string' && value.includes(prefix)) {
        Object.assign(node, { [key]: value.replace(token, (_tag, i: string) => blobs[Number(i)].value) });
      }
    }
    if ('children' in node) (node.children as Node[]).forEach(child => restore(child, seen));
  }
  return { text, plugin: () => (tree: Root) => { restore(tree, new WeakSet()); } };
}
