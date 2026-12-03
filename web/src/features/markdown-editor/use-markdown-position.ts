import { useLayoutEffect, useRef, type RefObject } from 'react';

interface Position { top: number; start: number; end: number }
const zero: Position = { top: 0, start: 0, end: 0 };
function read(key: string): Position {
  try { return JSON.parse(localStorage.getItem(key) || 'null') || zero; } catch { return zero; }
}

export function useMarkdownPosition(key: string, preview: RefObject<HTMLDivElement>,
  selection: { start: number; end: number }, select: (start: number, end: number) => void) {
  const pending = useRef<(range: typeof selection) => void>();
  useLayoutEffect(() => {
    const node = preview.current;
    if (!key || !node) return;
    const positionKey = 'aih.markdown-position.' + key;
    const initial = read(positionKey);
    let position = { ...initial };
    let timer: number | undefined;
    let changed = false;
    const flush = () => {
      window.clearTimeout(timer);
      if (changed) { localStorage.setItem(positionKey, JSON.stringify(position)); changed = false; }
    };
    const queue = () => { changed = true; window.clearTimeout(timer); timer = window.setTimeout(flush, 160); };
    node.scrollTop = initial.top;
    const restore = requestAnimationFrame(() => { if (!changed) node.scrollTop = initial.top; });
    select(initial.start, initial.end);
    const scroll = () => {
      if (position.top === node.scrollTop) return;
      position.top = node.scrollTop; queue();
    };
    pending.current = range => {
      if (position.start !== range.start || position.end !== range.end) {
        position = { ...position, ...range }; queue();
      }
    };
    node.addEventListener('scroll', scroll, { passive: true });
    window.addEventListener('pagehide', flush);
    return () => {
      cancelAnimationFrame(restore); flush(); pending.current = undefined;
      node.removeEventListener('scroll', scroll); window.removeEventListener('pagehide', flush);
    };
  }, [key, preview, select]);
  useLayoutEffect(() => { pending.current?.(selection); }, [selection]);
}
