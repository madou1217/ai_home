import { useId, useLayoutEffect, useRef, useState, type CSSProperties, type KeyboardEvent } from 'react';
import { CloseOutlined, UnorderedListOutlined } from '@ant-design/icons';
import type { MarkdownHeading } from './markdown-outline';
import styles from './MarkdownOutlineAnchor.module.css';

interface Props {
  headings: MarkdownHeading[];
  current: MarkdownHeading;
  go: (heading: MarkdownHeading) => void;
}

export default function MarkdownOutlineAnchor({ headings, current, go }: Props) {
  const [open, setOpen] = useState(false);
  const rail = useRef<HTMLDivElement | null>(null);
  const menu = useRef<HTMLDivElement>(null);
  const returnFocus = useRef(false);
  const id = useId();

  useLayoutEffect(() => {
    const list = (open ? menu : rail).current;
    const row = list?.querySelector<HTMLButtonElement>('[aria-current="location"]');
    if (!list || !row) return;
    const top = row.offsetTop;
    const bottom = top + row.offsetHeight;
    if (top < list.scrollTop || bottom > list.scrollTop + list.clientHeight) {
      list.scrollTop = top - (list.clientHeight - row.offsetHeight) / 2;
    }
    if (returnFocus.current) {
      row.focus({ preventScroll: true });
      returnFocus.current = false;
    }
  }, [open, current.line]);

  function toggle(expand: boolean) {
    returnFocus.current = true;
    setOpen(expand);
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
    <div className={styles.rail} ref={node => { rail.current = node; if (node) node.inert = open; }}
      aria-hidden={open} onKeyDown={navigate}>
      {headings.map(h => <button type="button" key={h.line} title={h.title} aria-label={h.title}
        aria-expanded={open} aria-controls={id} aria-current={h.line === current.line ? 'location' : undefined}
        tabIndex={h.line === current.line ? 0 : -1} style={{ '--depth': h.depth } as CSSProperties}
        onClick={() => { go(h); toggle(true); }}><i aria-hidden="true" /></button>)}
    </div>
    <div className={styles.drawer} id={id} aria-hidden={!open} ref={node => { if (node) node.inert = !open; }}>
      <header><span><UnorderedListOutlined aria-hidden />文档大纲</span>
        <button type="button" onClick={() => toggle(false)} aria-label="收起大纲" title="收起大纲"><CloseOutlined /></button>
      </header>
      <div className={styles.items} ref={menu} onKeyDown={navigate}>
        {headings.map(h => <button type="button" key={h.line} title={h.title}
          aria-current={h.line === current.line ? 'location' : undefined} tabIndex={h.line === current.line ? 0 : -1}
          style={{ '--depth': h.depth } as CSSProperties} onClick={() => go(h)}>{h.title}</button>)}
      </div>
    </div>
  </nav>;
}
