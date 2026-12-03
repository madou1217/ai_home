import { useCallback, useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { CloseOutlined, EnterOutlined, LinkOutlined, LoadingOutlined, PaperClipOutlined, SnippetsOutlined, TranslationOutlined } from '@ant-design/icons';
import MarkdownClipboardPicker from './MarkdownClipboardPicker';
import MarkdownTranslation from './MarkdownTranslation';
import { markdownAttachment, markdownFileLinks } from './markdown-insert';
import type { MarkdownToolServices } from './markdown-insert-contract';
import markdownToolServices from './markdown-insert-services';
import styles from './MarkdownTools.module.css';

type Tool = 'clipboard' | 'path' | 'translate';
const titles: Record<Tool, string> = { clipboard: '从剪贴板插入', path: '插入文件地址', translate: '翻译' };

interface ToolDialogProps {
  title: string;
  icon: ReactNode;
  onDismiss: () => void;
  trigger: HTMLButtonElement | null;
  children: (dismiss: () => boolean) => ReactNode;
}

export function MarkdownToolDialog({ title, icon, trigger, onDismiss, children }: ToolDialogProps) {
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

interface MarkdownToolsProps {
  selectedText: string;
  onInsert: (markdown: string) => void;
  captureInsertion?: () => (markdown: string) => void;
  services?: MarkdownToolServices;
}

export default function MarkdownTools({ selectedText, onInsert, captureInsertion, services = markdownToolServices }: MarkdownToolsProps) {
  const [tool, setTool] = useState<Tool | null>(null);
  const [selection, setSelection] = useState('');
  const [paths, setPaths] = useState('');
  const [fileBusy, setFileBusy] = useState(false);
  const [error, setError] = useState('');
  const insertAt = useRef(onInsert);
  const fileInput = useRef<HTMLInputElement>(null);
  const trigger = useRef<HTMLButtonElement | null>(null);
  const fileRequest = useRef<AbortController | null>(null);

  const close = useCallback(() => setTool(null), []);
  useEffect(() => services.subscribeScope?.(close), [services, close]);
  useEffect(() => () => fileRequest.current?.abort(), []);

  function capture() {
    insertAt.current = captureInsertion ? captureInsertion() : onInsert;
    setError('');
  }
  function open(next: Tool, button: HTMLButtonElement) {
    capture();
    trigger.current = button;
    setSelection(selectedText);
    setPaths('');
    setTool(next);
  }
  async function addFiles(files: File[]) {
    if (!files.length) return;
    const at = insertAt.current;
    const controller = new AbortController();
    fileRequest.current?.abort();
    fileRequest.current = controller;
    setFileBusy(true);
    try {
      const parts: string[] = [];
      for (const file of files) parts.push(await markdownAttachment(file, file.name, controller.signal));
      if (!controller.signal.aborted) at(parts.join('\n\n'));
    } catch (err) {
      if (!controller.signal.aborted) setError(err instanceof Error ? err.message : '附件读取失败');
    } finally {
      if (!controller.signal.aborted) setFileBusy(false);
    }
  }

  return <div className={styles.tools} role="group" aria-label="Markdown 插入工具" data-md-tools="">
    <button type="button" className={styles.tool} aria-haspopup="dialog" aria-expanded={tool === 'clipboard'}
      onMouseDown={(e) => e.preventDefault()} onClick={(event) => open('clipboard', event.currentTarget)}>
      <SnippetsOutlined aria-hidden="true" className={styles.toolIcon} /><span>剪贴板</span>
    </button>
    <button type="button" className={styles.tool} disabled={fileBusy} onMouseDown={(e) => e.preventDefault()} onClick={() => { capture(); fileInput.current?.click(); }}>
      {fileBusy ? <LoadingOutlined aria-hidden="true" className={styles.toolIcon} /> : <PaperClipOutlined aria-hidden="true" className={styles.toolIcon} />}<span>{fileBusy ? '读取中…' : '附件 / 图片'}</span>
    </button>
    <button type="button" className={styles.tool} aria-haspopup="dialog" aria-expanded={tool === 'path'}
      onMouseDown={(e) => e.preventDefault()} onClick={(event) => open('path', event.currentTarget)}>
      <LinkOutlined aria-hidden="true" className={styles.toolIcon} /><span>文件地址</span>
    </button>
    <button type="button" className={styles.tool} aria-haspopup="dialog" aria-expanded={tool === 'translate'}
      onMouseDown={(e) => e.preventDefault()} onClick={(event) => open('translate', event.currentTarget)}>
      <TranslationOutlined aria-hidden="true" className={styles.toolIcon} /><span>翻译</span>
    </button>
    <input ref={fileInput} type="file" multiple hidden aria-label="选择要插入的附件或图片" onChange={(event) => {
      const files = Array.from(event.target.files || []);
      event.target.value = '';
      void addFiles(files);
    }} />
    {error && !tool && <span role="alert" className={styles.error}>{error}</span>}
    {tool && <MarkdownToolDialog title={titles[tool]} onDismiss={close} trigger={trigger.current}
      icon={tool === 'clipboard' ? <SnippetsOutlined aria-hidden="true" /> : tool === 'translate' ? <TranslationOutlined aria-hidden="true" /> : <LinkOutlined aria-hidden="true" />}>
      {(dismiss) => {
        const insert = (text: string) => { if (dismiss()) insertAt.current(text); };
        if (tool === 'clipboard') return <MarkdownClipboardPicker services={services} onInsert={insert} />;
        if (tool === 'translate') return <MarkdownTranslation services={services} selection={selection} onInsert={insert} />;
        return <>
          <div className={styles.formBody}><label className={styles.field}>文件路径
            <textarea data-md-initial="" spellCheck={false} placeholder="粘贴文件路径，每行一个" value={paths} onChange={(event) => setPaths(event.target.value)} />
          </label>{error && <p role="alert" className={styles.error}>{error}</p>}</div>
          <footer className={styles.actions}><button className={styles.primary} type="button" disabled={!paths.trim()} onClick={() => {
            const lines = paths.split(/\r?\n/).map((line) => line.trim()).filter(Boolean);
            try { insert(markdownFileLinks(lines)); }
            catch { setError('文件地址格式无效，请检查后重试'); }
          }}><EnterOutlined aria-hidden="true" />插入文件链接</button></footer>
        </>;
      }}
    </MarkdownToolDialog>}
  </div>;
}

export { MarkdownTools };
