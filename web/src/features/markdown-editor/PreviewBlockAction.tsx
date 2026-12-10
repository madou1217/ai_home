import { useEffect, useRef, useState, type RefObject } from 'react';
import { DeleteOutlined } from '@ant-design/icons';
import { blockRemoval, type PreviewEdit } from './markdown-preview-selection';
import styles from './EditableMarkdown.module.css';

const block = '[data-md-block-start]';
const names: Record<string, string> = { P: '段落', LI: '列表项', BLOCKQUOTE: '引用', TABLE: '表格', HR: '分隔线', DIV: '代码块' };

export default function PreviewBlockAction({ host, source, apply }: {
  host: RefObject<HTMLDivElement>; source: string; apply: (edit: PreviewEdit) => void;
}) {
  const [item, setItem] = useState<{ node: HTMLElement; source: string; top: number; left: number }>();
  const button = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    const root = host.current;
    const pane = root?.parentElement;
    if (!root || !pane) return;
    const events = new AbortController();
    const options = { signal: events.signal };
    const clear = () => setItem(undefined);
    const show = (event: PointerEvent) => {
      if (event.buttons || !document.getSelection()?.isCollapsed) return clear();
      if (!(event.target instanceof Element) || button.current?.contains(event.target)) return;
      const rect = pane.getBoundingClientRect();
      // Keep the action reachable while moving from the text into the gutter.
      const node = event.target.closest<HTMLElement>('table[data-md-block-start],li[data-md-block-start],blockquote[data-md-block-start]')
        || event.target.closest<HTMLElement>(block);
      if (!node || !root.contains(node) || event.target.closest('[data-md-image-start]')) {
        if (event.target !== root) clear();
        return;
      }
      const bounds = node.getBoundingClientRect();
      const left = Math.max(rect.left + 1, Math.min(bounds.left - 27, bounds.right - 27));
      const top = Math.max(bounds.top, rect.top + 1);
      setItem(current => current?.node === node && current.source === source && current.top === top && current.left === left ? current : { node, source, top, left });
    };
    pane.addEventListener('pointermove', show, options);
    pane.addEventListener('pointerup', e => { if (e.pointerType === 'touch') show(e); }, options);
    pane.addEventListener('pointerdown', e => { if (!button.current?.contains(e.target as Node)) clear(); }, options);
    pane.addEventListener('pointerleave', clear, options);
    pane.addEventListener('scroll', clear, options);
    window.addEventListener('resize', clear, options);
    return () => events.abort();
  }, [host, source]);
  if (!item?.node.isConnected || item.source !== source) return null;
  const label = '删除此' + (item.node.hasAttribute('data-md-html') ? 'HTML 块' : names[item.node.tagName] || '标题');
  return <button type="button" ref={button} className={styles.blockDelete} style={{ top: item.top, left: item.left }}
    aria-label={label} title={label} onMouseDown={event => event.preventDefault()} onClick={() => {
      const node = item.node;
      setItem(undefined);
      if (!host.current?.contains(node)) return;
      apply(blockRemoval(source, node));
    }}><DeleteOutlined /></button>;
}
