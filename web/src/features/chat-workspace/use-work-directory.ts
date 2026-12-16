import { useCallback, useMemo, useState } from 'react';
import type { WorkspaceMode } from '@/components/chat/ModeSelector';
import type { ProjectCatalog } from './use-project-catalog';
import type { PersistedChatSelection } from './runtime-types';

export type WorkScope = 'local' | 'remote';
const STORAGE_KEY_WORK_SCOPE = 'aih_chat_work_scope';

function savedScope(): WorkScope {
  try {
    return window.localStorage.getItem(STORAGE_KEY_WORK_SCOPE) === 'remote' ? 'remote' : 'local';
  } catch {
    return 'local';
  }
}

export function useWorkDirectory(
  catalog: ProjectCatalog,
  mode: WorkspaceMode,
  desktopSidebar: boolean,
  initial: PersistedChatSelection,
) {
  const [preference] = useState(savedScope);
  const [choice, setChoice] = useState<WorkScope>();
  const [linkedPath] = useState(() => typeof window === 'undefined'
    ? null : new URLSearchParams(window.location.search).get('projectPath'));
  // Trust the server's workspace descriptor, not a local path suffix. An explicit
  // tab click wins even when the project snapshot arrives after the click.
  const desktopWork = mode === 'work' && desktopSidebar;
  const linked = linkedPath && catalog.displayProjects.find((project) => project.path === linkedPath);
  const workScope = choice ?? (desktopWork && linked ? (linked.remote ? 'remote' : 'local') : preference);
  const handleWorkScopeChange = useCallback((scope: WorkScope) => {
    setChoice(scope);
    try { window.localStorage.setItem(STORAGE_KEY_WORK_SCOPE, scope); } catch { /* in-memory choice */ }
  }, []);

  // The SSH sidebar has its own inventory. Only the open workbench consumes
  // project sessions here. Keep exact session lookup independent of this list.
  const path = catalog.selectedSession?.projectPath || catalog.selectedProject?.path || initial.projectPath;
  const pendingLink = !choice && linkedPath && !linked && catalog.loadingProjects;
  const scoped = desktopWork && (workScope === 'remote' || pendingLink)
    && (Boolean(path) || !initial.sessionId);
  const legacyLookup = Boolean(initial.sessionId && !initial.projectPath && !catalog.selectedSession);
  const directoryProjects = useMemo(() => {
    // Pure Chat has its own list. Only a missed pathless restore needs to
    // search Work, or the open Work session needs to survive a mode change.
    if (mode === 'chat' && !legacyLookup && !catalog.selectedSession?.projectPath && !initial.projectPath) return [];
    if (scoped || (mode === 'chat' && !legacyLookup)) {
      return catalog.displayProjects.filter((project) => project.path === path);
    }
    return catalog.displayProjects;
  }, [catalog.displayProjects, catalog.selectedSession?.projectPath, initial.projectPath,
    legacyLookup, mode, path, scoped]);
  return { workScope, handleWorkScopeChange, directoryProjects };
}
