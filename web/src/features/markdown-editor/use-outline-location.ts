import { useCallback, useLayoutEffect, useRef, useState, type RefObject } from 'react';
import { headingAt, type MarkdownHeading } from './markdown-outline';
import type { EditorMode } from './markdown-drafts';

type Pane = 'source' | 'preview';

function revealHeading(viewport: HTMLElement, line: number, animate: boolean) {
  const node = viewport.querySelector<HTMLElement>(`[data-md-heading-line="${line}"]`);
  if (!node || !viewport.clientHeight) return;
  const distance = node.getBoundingClientRect().top - viewport.getBoundingClientRect().top - 16;
  const smooth = animate && Math.abs(distance) < viewport.clientHeight && !matchMedia('(prefers-reduced-motion: reduce)').matches;
  viewport.scrollTo({ top: viewport.scrollTop + distance, behavior: smooth ? 'smooth' : 'instant' });
}

export function useOutlineLocation(headings: MarkdownHeading[], preview: RefObject<HTMLDivElement>, mode: EditorMode,
  documentId: number, saved: RefObject<{ end: number }>) {
  const [position, setPosition] = useState<{ by: 'line' | 'offset'; value: number }>({ by: 'offset', value: 0 });
  const scrolling = useRef<Pane>();
  const destination = useRef<number>();
  const readPreview = useRef<() => void>();
  const track = useCallback((by: 'line' | 'offset', value: number) => {
    setPosition(old => old.by === by && old.value === value ? old : { by, value });
  }, []);
  const point = useCallback((by: 'line' | 'offset', value: number) => {
    scrolling.current = undefined;
    destination.current = undefined;
    track(by, value);
  }, [track]);
  useLayoutEffect(() => {
    const viewport = preview.current;
    if (!viewport) return;
    let frame = 0;
    let anchors: HTMLElement[] = [];
    const read = () => {
      frame = 0;
      if (scrolling.current !== 'preview' || mode === 'editor') return;
      if (!anchors.length || !anchors[0].isConnected || !anchors[anchors.length - 1].isConnected) {
        anchors = Array.from(viewport.querySelectorAll<HTMLElement>('[data-md-heading-line]'));
      }
      if (!anchors.length) return;
      const boundary = viewport.getBoundingClientRect().top + 36;
      let lo = 0;
      let hi = anchors.length;
      while (lo < hi) {
        const mid = (lo + hi) >>> 1;
        if (!anchors[mid].isConnected) { anchors = []; schedule(); return; }
        if (anchors[mid].getBoundingClientRect().top <= boundary) lo = mid + 1;
        else hi = mid;
      }
      const end = viewport.scrollTop > 0 && viewport.scrollTop + viewport.clientHeight >= viewport.scrollHeight - 1;
      track('line', Number(anchors[end ? anchors.length - 1 : Math.max(0, lo - 1)].dataset.mdHeadingLine));
    };
    const schedule = () => { if (scrolling.current === 'preview' && !frame) frame = requestAnimationFrame(read); };
    // The document can reflow while the right panel slides in. Keep the chosen
    // heading aligned until the reader scrolls or places a caret elsewhere.
    const resize = new ResizeObserver(() => {
      if (destination.current !== undefined) revealHeading(viewport, destination.current, false);
    });
    resize.observe(viewport);
    readPreview.current = schedule;
    viewport.addEventListener('scroll', schedule, { passive: true });
    schedule();
    return () => { resize.disconnect(); readPreview.current = undefined; viewport.removeEventListener('scroll', schedule); cancelAnimationFrame(frame); };
  }, [headings, mode, preview, track]);
  useLayoutEffect(() => {
    point('offset', saved.current?.end ?? 0);
    if (mode !== 'editor' && preview.current?.scrollTop) {
      scrolling.current = 'preview';
      readPreview.current?.();
    }
  }, [documentId, mode, point, preview, saved]);
  return {
    current: headingAt(headings, position.value, position.by),
    point,
    jump(heading: MarkdownHeading) {
      point('offset', heading.offset);
      if (preview.current && mode !== 'editor') {
        destination.current = heading.line;
        revealHeading(preview.current, heading.line, true);
      }
    },
    beginScroll(pane: Pane) { destination.current = undefined; scrolling.current = pane; },
    sourceScroll(line: number) { if (scrolling.current === 'source') track('line', line); },
  };
}
