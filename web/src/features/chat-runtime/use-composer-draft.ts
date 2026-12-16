import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { resolveActiveTransportTarget } from '@/services/webui-auth-transport';
import {
  adoptComposerDraft,
  carryComposerDraftToNextSession,
  clearSubmittedDraft,
  legacyRemoteDraft,
  composerDraftKey,
  readComposerDraft,
  writeComposerDraft,
  type ComposerDraftIdentity,
} from './composer-draft-store';

// A composer is mounted per controller. A new session may acquire its native
// identity while a receipt is in flight without remounting this component.
export function useComposerDraft(sessionId: string, draft?: boolean, projectPath?: string, instance?: string) {
  const [device] = useState(resolveActiveTransportTarget);
  const draftIdentity = useMemo<ComposerDraftIdentity>(
    () => ({ sessionId, draft, projectPath, device }), [sessionId, draft, projectPath, device],
  );
  const key = composerDraftKey(draftIdentity);
  const current = useRef({ key: '', sessionId, draft, projectPath, value: '', revision: '', dirty: false });
  const mounted = useRef(false);
  const [input, setText] = useState('');
  const [hasLegacy, setHasLegacy] = useState(false);
  const setInput = useCallback((value: string) => {
    const slot = current.current;
    slot.value = value;
    slot.revision = `${Date.now()}:${Math.random()}`;
    slot.dirty = true;
    setText(value);
  }, []);
  const flush = useCallback(() => {
    const slot = current.current;
    if (!slot.key || !slot.dirty) return;
    writeComposerDraft(slot.key, slot);
    slot.dirty = false;
  }, []);
  useLayoutEffect(() => {
    mounted.current = true;
    setHasLegacy(Boolean(legacyRemoteDraft(draftIdentity)));
    const previous = current.current;
    if (previous.key && previous.draft && !draft && previous.sessionId === sessionId
        && previous.projectPath === projectPath && previous.value) {
      adoptComposerDraft(previous.key, key, previous);
      previous.key = key;
      previous.draft = draft;
    } else if (previous.key !== key) {
      const saved = readComposerDraft(key, instance);
      current.current = { key, sessionId, draft, projectPath, ...saved, dirty: false };
      setText(saved.value);
    }
    return () => {
      mounted.current = false;
      flush();
    };
  }, [draft, draftIdentity, flush, instance, key, projectPath, sessionId]);
  useEffect(() => {
    const timer = window.setTimeout(flush, 180);
    return () => window.clearTimeout(timer);
  }, [flush, input]);
  const captureSubmission = () => {
    flush();
    const slot = current.current;
    const sent = { value: input, revision: slot.revision };
    return () => {
      // Even if the user navigated away, remove only the revision that was
      // sent. A later edit in either this window or another window wins.
      clearSubmittedDraft(slot.key, sent);
      if (!mounted.current || current.current !== slot || slot.revision !== sent.revision || slot.value !== input) return;
      slot.value = '';
      slot.revision = '';
      setText('');
    };
  };
  const carryDraft = (nextInstance: string) => {
    if (!mounted.current || current.current.key !== key) return;
    flush();
    const { value, revision } = current.current;
    carryComposerDraftToNextSession(draftIdentity, nextInstance, { value, revision });
  };
  const restoreDraft = !input && hasLegacy ? () => {
    if (current.current.key !== key || current.current.value) return;
    const text = legacyRemoteDraft(draftIdentity, true);
    if (text) setInput(text);
    setHasLegacy(false);
  } : undefined;
  return { input, setInput, captureSubmission, carryDraft, restoreDraft };
}
