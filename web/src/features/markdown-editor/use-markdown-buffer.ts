import { useCallback, useRef, useState } from 'react';

interface Edit { start: number; removed: string; added: string }
const MAX_HISTORY_UNITS = 8 * 1024 * 1024;
function units(edit: Edit) { return edit.removed.length + edit.added.length; }

function diff(previous: string, next: string): Edit {
  let start = 0;
  let before = previous.length;
  let after = next.length;
  while (start < before && start < after && previous[start] === next[start]) start++;
  while (before > start && after > start && previous[before - 1] === next[after - 1]) { before--; after--; }
  return { start, removed: previous.slice(start, before), added: next.slice(start, after) };
}
export function useMarkdownBuffer() {
  const [content, setContent] = useState('');
  const [selection, setSelection] = useState({ start: 0, end: 0 });
  const state = useRef({ text: '', version: 0, id: 0, start: 0, end: 0, pastUnits: 0, past: [] as Edit[], future: [] as Edit[] });
  const select = useCallback((start: number, end: number) => {
    const s = state.current;
    start = Math.min(s.text.length, Math.max(start, 0));
    end = Math.min(s.text.length, Math.max(end, start));
    if (s.start === start && s.end === end) return;
    s.start = start;
    s.end = end;
    setSelection({ start, end });
  }, []);
  const publish = useCallback((next: string) => {
    state.current.version++;
    state.current.text = next;
    setContent(next);
  }, []);
  const change = useCallback((next: string) => {
    const s = state.current;
    if (s.text === next) return;
    const edit = diff(s.text, next);
    s.past.push(edit);
    s.pastUnits += units(edit);
    // Retain one undo even after a large paste, without accumulating hundreds of large revisions.
    while (s.past.length > 1 && (s.past.length > 500 || s.pastUnits > MAX_HISTORY_UNITS)) {
      s.pastUnits -= units(s.past.shift()!);
    }
    s.future.length = 0;
    publish(next);
  }, [publish]);
  const reset = useCallback((next: string) => {
    const s = state.current;
    s.id++;
    s.past = [];
    s.pastUnits = 0;
    s.future = [];
    publish(next);
    select(0, 0);
  }, [publish, select]);
  const step = useCallback((redo: boolean) => {
    const s = state.current;
    const edit = (redo ? s.future : s.past).pop();
    if (!edit) return;
    (redo ? s.past : s.future).push(edit);
    s.pastUnits += redo ? units(edit) : -units(edit);
    const remove = redo ? edit.removed : edit.added;
    const insert = redo ? edit.added : edit.removed;
    publish(s.text.slice(0, edit.start) + insert + s.text.slice(edit.start + remove.length));
    select(edit.start, edit.start + insert.length);
  }, [publish, select]);
  return { state, content, selection, select, change, reset, step };
}
