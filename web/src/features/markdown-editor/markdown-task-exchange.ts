import type { MarkdownTask } from './markdown-tasks';

// A pasted excerpt may contain prose, fences and nested list items. Only
// actual Markdown task markers outside code fences become independent tasks.
export function parseTaskChecklist(markdown: string) {
  const items: { title: string; done: boolean }[] = [];
  let fence = '';
  for (const line of markdown.replace(/^\uFEFF/, '').split(/\r\n?|\n/)) {
    const marker = /^\s*(`{3,}|~{3,})(.*)$/.exec(line);
    if (marker && (!fence || (marker[1][0] === fence[0] && marker[1].length >= fence.length && !marker[2].trim()))) {
      fence = fence ? '' : marker[1];
      continue;
    }
    if (fence) continue;
    const match = /^\s*(?:[-+*]|\d+[.)])\s+\[([ xX])\]\s+(.+?)\s*$/.exec(line);
    if (match && match[2].trim()) items.push({ title: match[2].trim(), done: match[1] !== ' ' });
  }
  return items;
}
export function formatTaskChecklist(tasks: readonly MarkdownTask[]) {
  return tasks.map(task => '- [' + (task.done ? 'x' : ' ') + '] ' + task.title.replace(/[\r\n]+/g, ' ')).join('\n');
}
