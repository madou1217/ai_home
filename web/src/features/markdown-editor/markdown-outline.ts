import type { Root, RootContent } from 'mdast';

export interface MarkdownHeading { title: string; depth: number; line: number; offset: number }

function headingText(node: RootContent): string {
  if ('children' in node) return node.children.map(headingText).join('');
  if (node.type === 'image' || node.type === 'imageReference') return node.alt || '';
  return 'value' in node && node.type !== 'html' ? node.value : '';
}

// Capture the parser's headings before local preview crops the document.
// Reuses the same parse for the rail, the menu and the rendered anchors.
export function collectOutline() {
  let headings: MarkdownHeading[] | undefined;
  return {
    plugin: () => (tree: Root) => {
      if (headings) return;
      const result: MarkdownHeading[] = [];
      function visit(node: Root | RootContent) {
        if (node.type === 'heading' && node.position?.start.offset !== undefined) {
          const { line, offset } = node.position.start;
          result.push({ line, offset, depth: node.depth, title: headingText(node).replace(/\s+/g, ' ').trim() || '标题' });
        } else if ('children' in node) node.children.forEach(visit);
      }
      visit(tree);
      headings = result;
    },
    get headings() { return headings; },
  };
}

export function headingAt(headings: MarkdownHeading[], value: number, by: 'line' | 'offset') {
  let low = 0;
  let high = headings.length;
  while (low < high) {
    const mid = (low + high) >>> 1;
    if (headings[mid][by] <= value) low = mid + 1;
    else high = mid;
  }
  return headings[Math.max(0, low - 1)];
}
