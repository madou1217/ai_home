import { useEffect, useId, useLayoutEffect, useRef, useState, type CSSProperties, type KeyboardEvent } from 'react';
import { CloseOutlined, UnorderedListOutlined } from '@ant-design/icons';
import type { MarkdownHeading } from './markdown-outline';
import MarkdownOutlineRail from './MarkdownOutlineRail';
import styles from './MarkdownOutlineAnchor.module.css';

interface Props {
  headings: MarkdownHeading[];
  current: MarkdownHeading;
  go: (heading: MarkdownHeading) => void;
}

export default function MarkdownOutlineAnchor({ headings, current, go }: Props) {
  const [phase, setPhase] = useState<'rail' | 'menu' | 'closing'>('rail');
  const open = phase === 'menu';
  const menu = useRef<HTMLDivElement>(null);
  const focusMenu = useRef(false);
  const id = useId();

  useLayoutEffect(() => {
    if (!open) return;
    const list = menu.current;
    const row = list?.querySelector<HTMLButtonElement>('[aria-current="location"]');
    if (!list || !row) return;
    const top = row.offsetTop;
    const bottom = top + row.offsetHeight;
    if (top < list.scrollTop || bottom > list.scrollTop + list.clientHeight) {
      list.scrollTop = top - (list.clientHeight - row.offsetHeight) / 2;
    }
    if (focusMenu.current) {
      row.focus({ preventScroll: true });
      focusMenu.current = false;
    }
  }, [open, current.line]);

  useEffect(() => {
    if (phase !== 'closing') return;
    const timer = window.setTimeout(() => setPhase('rail'), matchMedia('(prefers-reduced-motion: reduce)').matches ? 0 : 250);
    return () => window.clearTimeout(timer);
  }, [phase]);

  function toggle(expand: boolean) {
    focusMenu.current = expand;
    setPhase(expand ? 'menu' : 'closing');
  }
  function navigate(event: KeyboardEvent<HTMLDivElement>) {
    const list = event.currentTarget;
    const row = event.target;
    if (!(row instanceof HTMLButtonElement)) return;
    let target: Element | null;
    switch (event.key) {
      case 'ArrowDown': target = row.nextElementSibling; break;
      case 'ArrowUp': target = row.previousElementSibling; break;
      case 'Home': target = list.firstElementChild; break;
      case 'End': target = list.lastElementChild; break;
      default: return;
    }
    event.preventDefault();
    if (target instanceof HTMLButtonElement) target.focus();
  }

  return <nav className={styles.outline} aria-label="文档大纲" data-expanded={open}
    onKeyDown={event => {
      if (open && event.key === 'Escape') { event.stopPropagation(); event.preventDefault(); toggle(false); }
    }}>
    <MarkdownOutlineRail headings={headings} current={current} open={open} menuId={id}
      pick={heading => { go(heading); toggle(true); }} />
    <div className={styles.drawerClip}>
      <div className={styles.drawer} id={id} aria-hidden={!open} ref={node => { if (node) node.inert = !open; }}>
        <header><span><UnorderedListOutlined aria-hidden />文档大纲</span>
          <button type="button" onClick={() => toggle(false)} aria-label="收起大纲" title="收起大纲"><CloseOutlined /></button>
        </header>
        <div className={styles.items} ref={menu} onKeyDown={navigate}>
          {phase !== 'rail' && headings.map(h => <button type="button" key={h.line} title={h.title}
            aria-current={h.line === current.line ? 'location' : undefined} tabIndex={h.line === current.line ? 0 : -1}
            style={{ '--depth': h.depth } as CSSProperties} onClick={() => go(h)}>{h.title}</button>)}
        </div>
      </div>
    </div>
  </nav>;
}
