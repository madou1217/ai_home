import { MARKDOWN_STUDIO_PATH } from './markdown-route';
import { desktopMarkdown } from '../../../../markdown-desktop/bridge';
import { buildAppHref } from '../../services/app-navigation';
import { taskHref } from './markdown-task-links';

function taskParams(id: string, workspace: string) {
  const params = new URLSearchParams({ markdownView: 'tasks', markdownWorkspace: workspace });
  if (id) params.set('markdownTask', id);
  return params;
}

export function shareTaskUrl(id: string, workspace: string) {
  return desktopMarkdown ? taskHref({ id, workspace }) :
    new URL(buildAppHref(MARKDOWN_STUDIO_PATH, taskParams(id, workspace).toString()), location.origin).href;
}

export function openTaskWindow(id: string, workspace: string) {
  if (desktopMarkdown) return desktopMarkdown.newTaskWindow(id, workspace);
  const url = new URL(location.href);
  for (const key of ['markdownPath', 'markdownWindow', 'markdownTask']) url.searchParams.delete(key);
  taskParams(id, workspace).forEach((value, key) => url.searchParams.set(key, value));
  const child = window.open(url, '_blank', 'popup,width=1160,height=820');
  if (!child) return Promise.reject(new Error('请允许此页面打开新窗口'));
  child.opener = null;
  return Promise.resolve();
}

// Keep the visible workspace/task and the reload target aligned without pushing
// history entries for every task selection. Never rewrite desktop deep links.
export function rememberTaskLocation(id: string, workspace: string) {
  if (desktopMarkdown) return;
  const url = new URL(location.href);
  for (const key of ['markdownPath', 'markdownTask']) url.searchParams.delete(key);
  taskParams(id, workspace).forEach((value, key) => url.searchParams.set(key, value));
  history.replaceState(history.state, '', url.href);
}

export function rememberTaskWorkspace(workspace: string) {
  if (desktopMarkdown) return;
  const url = new URL(location.href);
  url.searchParams.set('markdownWorkspace', workspace);
  for (const key of ['markdownTask', 'markdownPath']) url.searchParams.delete(key);
  history.replaceState(history.state, '', url.href);
}
