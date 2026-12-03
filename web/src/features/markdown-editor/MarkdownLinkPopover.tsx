import { useRef, useState, type ReactNode } from 'react';
import { Popover } from 'antd';
import { CheckOutlined, EditOutlined } from '@ant-design/icons';
import type { SourceRange } from './markdown-source';
import styles from './EditableMarkdown.module.css';

interface Props {
  children: ReactNode;
  action?: ReactNode;
  editor?: ReactNode;
  label: string;
  range?: SourceRange;
  atomic?: boolean;
}

export default function MarkdownLinkPopover({ children, action, editor, label, range, atomic }: Props) {
  const [open, setOpen] = useState(false);
  const [editing, setEditing] = useState(false);
  const anchor = useRef<HTMLSpanElement>(null);
  const tools = useRef<HTMLDivElement>(null);
  const close = () => {
    setOpen(false);
    setEditing(false);
  };
  const focusControl = () => requestAnimationFrame(() => tools.current?.querySelector<HTMLElement>('a,button')?.focus());
  const content = <div ref={tools} role="dialog" aria-label="链接操作" className={styles.linkTools} onKeyDown={e => {
    if (e.key === 'Escape') {
      e.preventDefault();
      anchor.current?.focus({ preventScroll: true });
      close();
    }
  }}>
    {editing ? <>{editor}<button type="button" aria-label="完成编辑" onClick={() => { anchor.current?.focus(); close(); }}><CheckOutlined /></button></>
      : <>{action}{editor && <button type="button" aria-label={label} onClick={() => setEditing(true)}><EditOutlined />{label}</button>}</>}
  </div>;
  return <Popover open={open} onOpenChange={next => next ? setOpen(true) : close()}
    trigger={editing ? ['click'] : ['hover', 'click']} placement="top" arrow={false}
    mouseEnterDelay={0.12} mouseLeaveDelay={0.22} destroyOnHidden
    getPopupContainer={node => node.closest<HTMLElement>('section[aria-label="Markdown 编辑器"]') || document.body}
    classNames={{ root: styles.linkPopover }} content={content}>
    <span ref={anchor} className={styles.link} tabIndex={atomic ? undefined : 0} aria-haspopup="dialog"
      contentEditable={atomic ? false : undefined} data-md-atom={atomic ? '' : undefined}
      data-source-start={atomic ? range?.start : undefined} data-source-end={atomic ? range?.end : undefined}
      data-md-mark-start={atomic ? undefined : range?.start} data-md-mark-end={atomic ? undefined : range?.end}
      onFocus={e => { if (e.target.matches(':focus-visible')) setOpen(true); }}
      onBlur={e => { if (!tools.current?.contains(e.relatedTarget as Node) && !e.currentTarget.contains(e.relatedTarget as Node)) close(); }}
      onKeyDown={e => {
        if (e.key === 'Escape') { close(); return; }
        if ((e.key === 'ArrowDown' && (e.altKey || e.target === anchor.current)) || (e.key === 'Enter' && e.target === anchor.current)) {
          e.preventDefault(); setOpen(true); focusControl();
        }
      }}>{children}</span>
  </Popover>;
}
