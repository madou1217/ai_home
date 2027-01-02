import { useEffect, useState } from 'react';
import { subscribeTasks } from './markdown-task-db';
import { listTaskGroups, type MarkdownTaskGroup } from './markdown-task-groups';
import { listWorkspaces, subscribeWorkspaces } from './markdown-workspaces';

export function useTaskGroups(workspace: string) {
  const [groups, setGroups] = useState<MarkdownTaskGroup[]>([]);
  const [workspaceName, setWorkspaceName] = useState(workspace);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    let revision = 0;
    let active = true;
    const load = () => {
      const ticket = ++revision;
      void Promise.all([listTaskGroups(workspace), listWorkspaces()]).then(([rows, spaces]) => {
        if (!active || ticket !== revision) return;
        setGroups(rows); setWorkspaceName(spaces.find(space => space.id === workspace)?.name || workspace);
        setError(''); setLoading(false);
      }).catch(e => { if (active && ticket === revision) { setError(String(e)); setLoading(false); } });
    };
    load();
    const stopTasks = subscribeTasks(load);
    const stopWorkspaces = subscribeWorkspaces(load);
    return () => { active = false; stopTasks(); stopWorkspaces(); };
  }, [workspace, attempt]);
  return { groups, workspaceName, loading, error, refresh: () => setAttempt(n => n + 1) };
}
