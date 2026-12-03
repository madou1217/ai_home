import { useEffect, useId, useRef, useState, type RefObject } from 'react';
import { CloseOutlined } from '@ant-design/icons';
import type { markdownOutline } from './markdown-outline';
import styles from './MarkdownOutlineAnchor.module.css';

interface Props {
  headings: ReturnType<typeof markdownOutline>;
  selected?: number;
  preview: RefObject<HTMLDivElement>;
  local: boolean;
  go: (line: number) => void;
}

export default function MarkdownOutlineAnchor({ headings, selected, preview, local, go }: Props) {
  const [open, setOpen] = useState(false);
  const [reading, setReading] = useState(0);
  const nav = useRef<HTMLElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const id = useId();
  const current = local ? selected : reading;
  // Editing the words in a heading updates the menu immediately. Its scroll
  // anchors only change when a heading moves, appears, or disappears.
  const headingLines = headings.map(heading => heading.line).join(',');
  useEffect(() => {
    const viewport = preview.current;
    if (!viewport || local || !headingLines) return;
    const getAnchors = () => Array.from(viewport.querySelectorAll<HTMLElement>('[data-md-heading-line]'));
    let anchors = getAnchors();
    let frame = 0;
    const firstVisible = () => {
      frame = 0;
      if (!anchors.length || !anchors[0].isConnected || !anchors[anchors.length - 1].isConnected) anchors = getAnchors();
      if (!anchors.length) return;
      const boundary = viewport.getBoundingClientRect().top + 36;
      let lo = 0;
      let hi = anchors.length;
      while (lo < hi) {
        const mid = (lo + hi) >>> 1;
        if (!anchors[mid].isConnected) { anchors = getAnchors(); schedule(); return; }
        if (anchors[mid].getBoundingClientRect().top <= boundary) lo = mid + 1;
        else hi = mid;
      }
      setReading(Number(anchors[Math.max(0, lo - 1)].dataset.mdHeadingLine));
    };
    const schedule = () => { if (!frame) frame = requestAnimationFrame(firstVisible); };
    viewport.addEventListener('scroll', schedule, { passive: true });
    const resize = new ResizeObserver(schedule);
    resize.observe(viewport);
    schedule();
    return () => { cancelAnimationFrame(frame); resize.disconnect(); viewport.removeEventListener('scroll', schedule); };
  }, [headingLines, local, preview]);
  useEffect(() => {
    if (!open) return;
    const outside = (event: PointerEvent) => {
      if (!nav.current?.contains(event.target as Node)) setOpen(false);
    };
    const escape = (event: KeyboardEvent) => {
      if (event.key === 'Escape') { setOpen(false); trigger.current?.focus({ preventScroll: true }); }
    };
    document.addEventListener('pointerdown', outside);
    document.addEventListener('keydown', escape);
    return () => { document.removeEventListener('pointerdown', outside); document.removeEventListener('keydown', escape); };
  }, [open]);
  if (!headings.length) return null;
  const activeIndex = Math.max(0, headings.findIndex(h => h.line === current));
  const bars = Math.min(12, headings.length);
  return <nav className={styles.anchor} ref={nav} aria-label="文档大纲" data-open={open || undefined}>
    <button type="button" className={styles.trigger} ref={trigger} aria-expanded={open} aria-controls={id}
      aria-label="文档大纲" title="文档大纲" onClick={() => setOpen(!open)}>
      {Array.from({ length: bars }, (_, n) => <i key={n} data-current={n === Math.min(bars - 1, Math.floor(activeIndex * bars / headings.length)) || undefined} />)}
    </button>
    {open && <div className={styles.popover} id={id}>
      <header>文档大纲<button type="button" aria-label="收起大纲" onClick={() => { setOpen(false); trigger.current?.focus(); }}><CloseOutlined /></button></header>
      <div className={styles.items}>{headings.map(h => <button type="button" key={h.line} aria-current={current === h.line ? 'location' : undefined}
        style={{ paddingInlineStart: 12 + Math.min(h.depth - 1, 4) * 10 }}
        onClick={() => { setOpen(false); go(h.line); }}>{h.title}</button>)}</div>
    </div>}
  </nav>;
}
