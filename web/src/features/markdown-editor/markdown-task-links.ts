import type { MarkdownTask } from './markdown-task-types';

const uuid = '[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}';
const taskLink = new RegExp('^aih-markdown://todo/(' + uuid + ')\\?workspace=(personal|' + uuid + ')$', 'i');

export function taskFromHref(href: string): { id: string; workspace: string } | undefined {
  const match = taskLink.exec(href);
  return match ? { id: match[1].toLowerCase(), workspace: match[2].toLowerCase() } : undefined;
}

export function taskHref(task: Pick<MarkdownTask, 'id' | 'workspace'>): string {
  return 'aih-markdown://todo/' + task.id + '?workspace=' + task.workspace;
}

export function markdownTaskReference(task: MarkdownTask, label = task.title): string {
  const text = (label.trim() || task.title).replace(/[\r\n]+/g, ' ').replace(/[\\[\]_*~`<>!&|]/g, '\\$&');
  return '[' + text + '](' + taskHref(task) + ')';
}
