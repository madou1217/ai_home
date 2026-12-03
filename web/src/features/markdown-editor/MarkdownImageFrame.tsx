import { useRef, useState, type ReactNode } from 'react';
import { CheckOutlined, DeleteOutlined, EditOutlined } from '@ant-design/icons';
import styles from './EditableMarkdown.module.css';

function focusTextAt(root: Element | null | undefined, offset: number) {
  if (!root?.isConnected) return;
  const fields = Array.from(root.querySelectorAll<HTMLElement>('[contenteditable][data-source-start]'));
  const field = fields.find(el => Number(el.dataset.sourceStart) + (el.textContent?.length || 0) >= offset) || fields.at(-1);
  if (!field) return;
  field.focus({ preventScroll: true });
  const text = field.firstChild;
  document.getSelection()?.collapse(text || field, Math.max(0, Math.min(text?.textContent?.length || 0, offset - Number(field.dataset.sourceStart))));
}

export default function MarkdownImageFrame({ alt, children, start, end, select, remove, rename, edit }: {
  alt: string; children: ReactNode; start: number; end: number;
  select: () => void; remove: () => void; rename?: (name: string) => void; edit?: ReactNode;
}) {
  const picture = useRef<HTMLButtonElement>(null);
  const [editing, setEditing] = useState(false);
  const [name, setName] = useState('');
  const discard = () => {
    const root = picture.current?.closest('[data-md-prose]');
    remove();
    requestAnimationFrame(() => focusTextAt(root, start));
  };
  return <span className={styles.image} data-md-image-start={start} data-md-image-end={end}>
    <button type="button" ref={picture} className={styles.picture} aria-label={'选中图片 ' + (alt || '图片')}
      title="选中图片，按退格或 Delete 删除" onFocus={select}
      onClick={event => { event.currentTarget.focus({ preventScroll: true }); select(); }}
      onKeyDown={event => {
        if ((event.key === 'Backspace' || event.key === 'Delete') && !event.nativeEvent.isComposing) {
          event.preventDefault(); event.stopPropagation(); discard();
        }
      }}>{children}</button>
    <span className={styles.imageActions}>
      {rename && <button type="button" aria-label="编辑图片说明" title="编辑图片说明" onClick={() => { setName(alt); setEditing(true); }}><EditOutlined /></button>}
      {edit}
      <button type="button" aria-label="删除图片" title="删除图片" onClick={discard}><DeleteOutlined /></button>
    </span>
    {editing && <span className={styles.imageCaption}>
      <input type="text" autoFocus aria-label="图片说明" value={name} onChange={e => setName(e.target.value)}
        onKeyDown={e => {
          if (e.nativeEvent.isComposing) return;
          if (e.key === 'Enter') { e.preventDefault(); rename?.(name); setEditing(false); }
          if (e.key === 'Escape') { setEditing(false); picture.current?.focus(); }
        }} />
      <button type="button" aria-label="保存图片说明" onClick={() => { rename?.(name); setEditing(false); }}><CheckOutlined /></button>
    </span>}
  </span>;
}
