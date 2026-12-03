import { MARKDOWN_STUDIO_PATH } from './markdown-route';
import { buildAppHref } from '../../services/app-navigation';

const uuid = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const workspaceId = (id: string) => id === 'personal' || uuid.test(id);

export function taskSource(taskId: string, workspace: string, client: 'desktop' | 'web', documentKey?: string) {
  if (!uuid.test(taskId) || !workspaceId(workspace)) throw new Error('待办或工作区标识无效');
  const params = new URLSearchParams({ workspace, client });
  if (documentKey) params.set('document', documentKey);
  return 'aih://todo/' + taskId + '?' + params;
}

export function readTaskSource(source: string, requirementId: string) {
  try {
    const url = new URL(source);
    const taskId = url.pathname.slice(1);
    const workspace = url.searchParams.get('workspace') || '';
    const client = url.searchParams.get('client');
    if (url.protocol === 'aih:' && url.host === 'todo' && !url.username && !url.password && !url.hash
      && uuid.test(taskId) && requirementId === 'req_md_' + taskId && workspaceId(workspace)
      && (client === 'web' || client === 'desktop')) return { taskId, workspace, client };
  } catch { /* Imported and manually created requirements can use plain-text sources. */ }
  return undefined;
}

export function taskBacklink(source: string, requirementId: string) {
  const target = readTaskSource(source, requirementId);
  if (!target) return undefined;
  if (target.client === 'desktop') return 'aih-markdown://todo/' + target.taskId + '?workspace=' + target.workspace;
  return buildAppHref(MARKDOWN_STUDIO_PATH, new URLSearchParams({
    markdownTask: target.taskId, markdownWorkspace: target.workspace,
  }).toString());
}
