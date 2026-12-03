import { unified } from 'unified';
import remarkParse from 'remark-parse';
import remarkGfm from 'remark-gfm';
import remarkMath from 'remark-math';
import { taskFromHref } from './markdown-task-links';

const parser = unified().use(remarkParse).use(remarkGfm).use(remarkMath);
type Node = ReturnType<typeof parser.parse>['children'][number];

export function inlineTaskIds(markdown: string) {
  if (!/aih-markdown:/i.test(markdown)) return [];
  const urls: string[] = [];
  const references: string[] = [];
  const definitions = new Map<string, string>();
  function visit(node: Node) {
    if (node.type === 'link') urls.push(node.url);
    else if (node.type === 'linkReference') references.push(node.identifier);
    else if (node.type === 'definition' && !definitions.has(node.identifier)) definitions.set(node.identifier, node.url);
    if ('children' in node) node.children.forEach(visit);
  }
  parser.parse(markdown).children.forEach(visit);
  for (const ref of references) {
    const url = definitions.get(ref);
    if (url) urls.push(url);
  }
  return [...new Set(urls.map(taskFromHref).flatMap(task => task ? [task.id] : []))].sort();
}
