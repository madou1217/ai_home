import type { Blockquote, Root, RootContent } from 'mdast';

const kinds = { note: '说明', tip: '提示', important: '重要', warning: '注意', caution: '小心' } as const;

// Keep the marker's literal source position so editing the text after it is lossless.
export function remarkCallouts() {
  function decorate(quote: Blockquote) {
    const start = quote.children[0];
    if (start?.type !== 'paragraph') return;
    const first = start.children[0];
    if (first?.type !== 'text') return;
    const marker = /^\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\](?=\s|$)/i.exec(first.value);
    if (!marker) return;
    const kind = marker[1].toLowerCase() as keyof typeof kinds;
    quote.data = { ...quote.data, hProperties: { 'data-md-callout': kind } };
    first.value = first.value.slice(marker[0].length);
    if (first.position) {
      const { start: point, end } = first.position;
      first.position = { start: { ...point, column: point.column + marker[0].length,
        offset: point.offset === undefined ? undefined : point.offset + marker[0].length }, end };
    }
    start.children.unshift({ type: 'strong', data: { hProperties: { 'data-md-callout-label': true } },
      children: [{ type: 'text', value: kinds[kind] }] });
  }
  function visit(node: Root | RootContent) {
    if (node.type === 'blockquote') decorate(node);
    if ('children' in node) for (const child of node.children) visit(child);
  }
  return (tree: Root) => { visit(tree); };
}
