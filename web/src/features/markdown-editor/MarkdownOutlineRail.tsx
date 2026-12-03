import { useCallback, useEffect, useId, useLayoutEffect, useRef, useState, type CSSProperties, type KeyboardEvent } from 'react';
import type { MarkdownHeading } from './markdown-outline';
import styles from './MarkdownOutlineAnchor.module.css';

const capacity = 10;
const clamp = (n: number, low: number, high: number) => Math.max(low, Math.min(high, n));
interface Props {
  headings: MarkdownHeading[];
  current: MarkdownHeading;
  open: boolean;
  menuId: string;
  pick: (heading: MarkdownHeading) => void;
}

export default function MarkdownOutlineRail({ headings, current, open, menuId, pick }: Props) {
  const list = useRef<HTMLDivElement>(null);
  const previousOpen = useRef(false);
  const pendingFocus = useRef<number>();
  const tipId = useId();
  const [step, setStep] = useState(() => matchMedia('(pointer: coarse)').matches ? 26 : 18);
  const [height, setHeight] = useState(0);
  const [top, setTop] = useState(0);
  const [pointerY, setPointerY] = useState<number>();
  const [keyboardIndex, setKeyboardIndex] = useState<number>();
  const count = Math.min(capacity, headings.length);
  const active = headings.indexOf(current);
  // A mark sits at the middle of its row. Swap it as its midpoint passes the edge.
  const first = clamp(Math.round(top / step), 0, headings.length - count);
  const last = first + count - 1;
  const tabStop = clamp(active, first, last);
  const underPointer = pointerY === undefined ? undefined : clamp(Math.floor((top + pointerY) / step), first, last);
  const tip = open ? undefined : underPointer ?? keyboardIndex;
  const edge = Math.min(step * 1.25, height / 3);
  let direction = 0;
  if (!open && pointerY !== undefined && headings.length * step > height) {
    if (pointerY < edge) direction = -1;
    else if (pointerY > height - edge) direction = 1;
  }

  useLayoutEffect(() => {
    const viewport = list.current!;
    const resize = new ResizeObserver(() => { setHeight(viewport.clientHeight); setTop(viewport.scrollTop); });
    resize.observe(viewport);
    const media = matchMedia('(pointer: coarse)');
    const update = () => setStep(media.matches ? 26 : 18);
    media.addEventListener('change', update);
    return () => { resize.disconnect(); media.removeEventListener('change', update); };
  }, []);

  const reveal = useCallback((index: number, focus = false) => {
    const viewport = list.current!;
    if (index * step < viewport.scrollTop || (index + 1) * step > viewport.scrollTop + viewport.clientHeight) {
      viewport.scrollTop = (index + .5) * step - viewport.clientHeight / 2;
    }
    setTop(viewport.scrollTop);
    if (focus) pendingFocus.current = index;
  }, [step]);
  useLayoutEffect(() => {
    if (!open) reveal(active, previousOpen.current);
    else { setPointerY(undefined); setKeyboardIndex(undefined); }
    previousOpen.current = open;
    // Only reposition when the editor changes section or the viewport changes size.
  }, [active, open, reveal, height, headings.length]);
  useEffect(() => {
    if (open) return;
    const workspace = list.current?.closest('nav')?.parentElement?.querySelector('[data-md-workspace]');
    if (!workspace) return;
    // Browsing the rail leaves the document in place. Resume tracking even
    // when the reader returns to the same section they were already editing.
    const resume = () => reveal(active);
    workspace.addEventListener('pointerdown', resume, true);
    workspace.addEventListener('focusin', resume);
    workspace.addEventListener('wheel', resume, { passive: true });
    return () => {
      workspace.removeEventListener('pointerdown', resume, true);
      workspace.removeEventListener('focusin', resume);
      workspace.removeEventListener('wheel', resume);
    };
  }, [open, active, reveal]);
  useLayoutEffect(() => {
    const index = pendingFocus.current;
    if (index === undefined || open) return;
    const target = list.current?.querySelector<HTMLButtonElement>(`[data-outline-index="${index}"]`);
    if (target) { pendingFocus.current = undefined; target.focus({ preventScroll: true }); }
  });

  useEffect(() => {
    if (!direction) return;
    const viewport = list.current!;
    // Allow a brief stop to read or click the edge title before advancing.
    const advance = () => {
      const before = viewport.scrollTop;
      viewport.scrollTop += direction * step;
      if (viewport.scrollTop !== before) timer = window.setTimeout(advance, 265);
    };
    let timer = window.setTimeout(advance, 520);
    return () => window.clearTimeout(timer);
  }, [direction, step, headings.length]);

  function navigate(event: KeyboardEvent<HTMLDivElement>) {
    if (event.key === 'Escape') { setPointerY(undefined); setKeyboardIndex(undefined); return; }
    const row = (event.target as HTMLElement).closest<HTMLButtonElement>('button');
    if (!row) return;
    const index = Number(row.dataset.outlineIndex);
    let next: number;
    switch (event.key) {
      case 'ArrowDown': next = index + 1; break;
      case 'ArrowUp': next = index - 1; break;
      case 'Home': next = 0; break;
      case 'End': next = headings.length - 1; break;
      default: return;
    }
    event.preventDefault();
    next = clamp(next, 0, headings.length - 1);
    setPointerY(undefined);
    setKeyboardIndex(next);
    reveal(next, true);
  }

  return <div className={styles.railFrame} aria-hidden={open} ref={node => { if (node) node.inert = open; }}
    style={{ '--outline-step': step + 'px' } as CSSProperties}>
    <div ref={list} className={styles.rail} style={{ height: count * step }}
      onScroll={e => setTop(e.currentTarget.scrollTop)}
      onPointerMove={e => {
        if (e.pointerType === 'touch' || e.buttons) return;
        setKeyboardIndex(undefined);
        setPointerY(e.clientY - e.currentTarget.getBoundingClientRect().top);
      }}
      onPointerLeave={() => setPointerY(undefined)} onPointerCancel={() => setPointerY(undefined)}
      onPointerDown={() => { setPointerY(undefined); setKeyboardIndex(undefined); }}
      onBlur={e => { if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setKeyboardIndex(undefined); }}
      onKeyDown={navigate}>
      <div className={styles.track} style={{ height: headings.length * step }}>
        <div className={styles.marks} style={{ top: first * step }}>
          {headings.slice(first, last + 1).map((heading, slot) => {
            const index = first + slot;
            return <button key={heading.line} type="button" data-outline-index={index} aria-label={heading.title}
              aria-expanded={open} aria-controls={menuId} aria-describedby={tip === index ? tipId : undefined}
              aria-current={index === active ? 'location' : undefined} tabIndex={index === tabStop ? 0 : -1}
              style={{ '--depth': heading.depth } as CSSProperties}
              onFocus={e => { if (e.currentTarget.matches(':focus-visible')) setKeyboardIndex(index); }}
              onClick={() => pick(heading)}><i aria-hidden="true" /></button>;
          })}
        </div>
      </div>
    </div>
    {tip !== undefined && tip >= first && tip <= last && <div id={tipId} role="tooltip" className={styles.railTip}
      style={{ top: clamp((tip + .5) * step - top, step / 2, height - step / 2) }}>{headings[tip].title}</div>}
  </div>;
}
