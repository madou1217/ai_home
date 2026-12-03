import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { listTasks, setTaskRequirement, subscribeTasks, tasksForDocument, type MarkdownTask } from './markdown-tasks';
import { watchTaskRequirements } from './markdown-requirements';

interface Snapshot { workspace: string; documentKey?: string; tasks: MarkdownTask[]; observed: MarkdownTask[] }
const emptyTasks: MarkdownTask[] = [];

export function useTaskRequirementSync(workspace: string, documentKey?: string) {
  const [snapshot, setSnapshot] = useState<Snapshot>({ workspace: '', tasks: [], observed: [] });
  const [storageError, setStorageError] = useState('');
  const [networkError, setNetworkError] = useState('');
  const [notice, setNotice] = useState('');
  const [attempt, setAttempt] = useState(0);
  const [refreshing, setRefreshing] = useState(false);
  const refresh = useCallback(() => setAttempt(n => n + 1), []);

  useEffect(() => {
    let revision = 0;
    let active = true;
    const load = () => {
      const request = ++revision;
      void Promise.all([listTasks(workspace), documentKey ? tasksForDocument(documentKey) : emptyTasks]).then(([tasks, backlinks]) => {
        if (!active || request !== revision) return;
        // A moved or cross-workspace document keeps its references to the original task.
        const observed = tasks.concat(backlinks.filter(task => task.workspace !== workspace));
        setSnapshot({ workspace, documentKey, tasks, observed });
        setStorageError('');
      }).catch(e => { if (active && request === revision) setStorageError(String(e)); });
    };
    setNotice('');
    setStorageError('');
    load();
    const stop = subscribeTasks(load);
    return () => { active = false; stop(); };
  }, [workspace, documentKey, attempt]);

  const current = snapshot.workspace === workspace && snapshot.documentKey === documentKey;
  const observed = current ? snapshot.observed : emptyTasks;
  const tasksById = useMemo(() => new Map(observed.map(task => [task.id, task] as const)), [observed]);
  const lookup = useMemo(() => new Map(observed.flatMap(task => task.requirement ?
    [[JSON.stringify([task.requirement.server, task.requirement.id]), task] as const] : [])), [observed]);
  const latest = useRef(lookup);
  latest.current = lookup;
  const bindings = useMemo(() => JSON.stringify(Array.from(lookup.keys()).sort()), [lookup]);
  useEffect(() => {
    let active = true;
    setNetworkError('');
    const links = Array.from(latest.current.values()).map(task => task.requirement!);
    setRefreshing(links.length > 0);
    if (!links.length) return;
    const stop = watchTaskRequirements(links, updates => {
      if (!active) return;
      setNetworkError('');
      setRefreshing(false);
      void Promise.all(updates.map(async update => {
        const task = latest.current.get(JSON.stringify([update.server, update.id]));
        if (!task) return '';
        // The transaction arbitrates version/timestamp ties between windows.
        const saved = await setTaskRequirement(task.id, update);
        if (saved.done === task.done) return '';
        return saved.done ? '需求已验收，待办「' + saved.title + '」已完成' : '需求已更新，待办「' + saved.title + '」已重新打开';
      })).then(messages => {
        const changes = messages.filter(Boolean);
        if (active && changes.length) setNotice(changes.length === 1 ? changes[0] : changes.length + ' 项待办已同步需求状态');
      }).catch(error => { if (active) setNetworkError(String(error)); });
    }, error => {
      if (active) { setRefreshing(false); setNetworkError(error.message); }
    });
    return () => { active = false; stop(); };
  }, [workspace, documentKey, bindings, attempt]);
  useEffect(() => {
    if (!notice) return;
    const timer = window.setTimeout(() => setNotice(''), 6500);
    return () => window.clearTimeout(timer);
  }, [notice]);
  return { tasksById, tasks: snapshot.workspace === workspace ? snapshot.tasks : emptyTasks,
    loading: snapshot.workspace !== workspace && !storageError, error: storageError || networkError, refreshing, refresh, notice };
}

export type TaskRequirementSync = ReturnType<typeof useTaskRequirementSync>;
