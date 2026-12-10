import { useCallback, useEffect, useRef, useState } from 'react';
import { defaultWorkspace, recentDocumentKey } from './markdown-workspaces';
import { LibrarySession, type LibraryDraft, type LibraryDocument } from './markdown-library';

export function useLibraryDocument(scope: string, fork: (row: LibraryDocument) => void) {
  const [key, setKey] = useState('');
  const [durable, setDurable] = useState(false);
  const active = useRef<LibrarySession | null>(null);
  const revision = useRef(0);
  const scopeRef = useRef(scope);
  scopeRef.current = scope;
  const forkRef = useRef(fork);
  forkRef.current = fork;
  const remembered = useRef('');
  const remember = useCallback((session: LibrarySession) => {
    const identity = session.workspace + '/' + session.key;
    if (remembered.current === identity) return;
    localStorage.setItem(recentDocumentKey(session.workspace), session.key);
    remembered.current = identity;
  }, []);
  const begin = useCallback((existing?: LibraryDocument, workspace = existing ? existing.workspace || defaultWorkspace : scopeRef.current, external = existing?.external ?? false) => {
    const session = new LibrarySession(existing, (row) => {
      if (active.current !== session) return;
      setKey(row.key);
      forkRef.current(row);
    }, workspace, external);
    active.current = session;
    revision.current++;
    setKey(session.key);
    setDurable(!!existing);
    if (existing) remember(session);
    return session;
  }, [remember]);
  const clear = useCallback(() => { active.current = null; revision.current++; setKey(''); setDurable(false); }, []);
  const write = useCallback(async (draft: LibraryDraft, deferred = false) => {
    const session = active.current ?? begin();
    const operation = session.write(draft, deferred);
    if (!operation) return;
    const version = ++revision.current;
    setDurable(false);
    await operation;
    if (active.current !== session || revision.current !== version) return;
    setDurable(true);
    remember(session);
  }, [begin, remember]);
  const protect = useRef(false);
  protect.current = !!key && !durable;
  useEffect(() => {
    const onHide = (event: BeforeUnloadEvent) => {
      if (protect.current) { event.preventDefault(); event.returnValue = ''; }
    };
    window.addEventListener('beforeunload', onHide);
    return () => window.removeEventListener('beforeunload', onHide);
  }, []);
  return { key, durable, begin, clear, write, active };
}
