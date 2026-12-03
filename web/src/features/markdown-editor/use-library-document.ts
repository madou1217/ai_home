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
  const begin = useCallback((existing?: LibraryDocument, workspace = existing ? existing.workspace || defaultWorkspace : scopeRef.current) => {
    const session = new LibrarySession(existing, (row) => {
      if (active.current !== session) return;
      setKey(row.key);
      forkRef.current(row);
    }, workspace);
    active.current = session;
    revision.current++;
    setKey(session.key);
    setDurable(!!existing);
    return session;
  }, []);
  const clear = useCallback(() => { active.current = null; revision.current++; setKey(''); setDurable(false); }, []);
  const write = useCallback(async (draft: LibraryDraft) => {
    const session = active.current ?? begin();
    const version = ++revision.current;
    setDurable(false);
    await session.write(draft);
    if (active.current !== session || revision.current !== version) return;
    setDurable(true);
    localStorage.setItem(recentDocumentKey(session.workspace), session.key);
  }, [begin]);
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
