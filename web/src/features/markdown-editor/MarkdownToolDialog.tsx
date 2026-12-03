import { useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { CloseOutlined } from '@ant-design/icons';
import styles from './MarkdownTools.module.css';

interface ToolDialogProps {
  title: string;
  icon: ReactNode;
  onDismiss: () => void;
  trigger: HTMLButtonElement | null;
  children: (dismiss: () => boolean) => ReactNode;
}

export default function MarkdownToolDialog({ title, icon, trigger, onDismiss, children }: ToolDialogProps) {
  const dialog = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  const dismissed = useRef(false);
  const [closing, setClosing] = useState(false);
  useEffect(() => {
    const element = dialog.current;
    element?.showModal();
    element?.querySelector<HTMLElement>('[data-md-initial]')?.focus({ preventScroll: true });
    return () => {
      element?.close();
      if (trigger?.isConnected && !trigger.closest('[inert]')) trigger.focus({ preventScroll: true });
    };
  }, [trigger]);
  useEffect(() => {
    if (!closing) return;
    const timer = window.setTimeout(onDismiss, 145);
    return () => window.clearTimeout(timer);
  }, [closing, onDismiss]);
  const dismiss = () => {
    if (dismissed.current) return false;
    dismissed.current = true;
    if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) onDismiss();
    else setClosing(true);
    return true;
  };
  return <dialog ref={dialog} className={styles.dialog} aria-labelledby={titleId} data-closing={closing || undefined}
    onCancel={(event) => { event.preventDefault(); dismiss(); }}
    onClickCapture={(event) => { if (dismissed.current) { event.preventDefault(); event.stopPropagation(); } }}
    onClick={(event) => {
      if (event.target !== dialog.current || !dialog.current) return;
      const rect = dialog.current.getBoundingClientRect();
      if (event.clientX < rect.left || event.clientX > rect.right || event.clientY < rect.top || event.clientY > rect.bottom) dismiss();
    }}
    onKeyDownCapture={(event) => { if (dismissed.current) { event.preventDefault(); event.stopPropagation(); } }}
    onKeyDown={(event) => {
      if (event.nativeEvent.isComposing || event.altKey || event.ctrlKey || event.metaKey || closing) return;
      const target = event.target as HTMLElement;
      const search = target.matches('input[type="search"]');
      const row = target.closest<HTMLButtonElement>('[data-md-result]');
      if (!search && !row) return;
      const options = Array.from(event.currentTarget.querySelectorAll<HTMLButtonElement>('[data-md-result]:not(:disabled)'));
      if (!options.length) return;
      if (search && event.key === 'Enter') { event.preventDefault(); options[0].click(); return; }
      if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return;
      event.preventDefault();
      const index = row ? options.indexOf(row) : -1;
      if (event.key === 'ArrowUp' && index === 0) {
        event.currentTarget.querySelector<HTMLInputElement>('input[type="search"]')?.focus();
      } else {
        const next = event.key === 'ArrowDown' ? Math.min(index + 1, options.length - 1) : index < 0 ? options.length - 1 : index - 1;
        options[next]?.focus();
      }
    }}>
    <header className={styles.dialogHeader}>
      <span className={styles.dialogMark} aria-hidden="true">{icon}</span>
      <h2 id={titleId}>{title}</h2>
      <button type="button" className={styles.close} onClick={dismiss} aria-label="关闭" title="关闭 (Esc)"><CloseOutlined aria-hidden="true" /></button>
    </header>
    {children(dismiss)}
  </dialog>;
}
