import { useCallback, useEffect, useId, useRef, useState } from 'react';
import { LinkOutlined, PaperClipOutlined, SnippetsOutlined, TranslationOutlined } from '@ant-design/icons';
import MarkdownClipboardPicker from './MarkdownClipboardPicker';
import MarkdownTranslation from './MarkdownTranslation';
import { markdownAttachment, markdownFileLinks } from './markdown-insert';
import type { MarkdownToolServices } from './markdown-insert-contract';
import markdownToolServices from './markdown-insert-services';
import styles from './MarkdownTools.module.css';

type Tool = 'clipboard' | 'path' | 'translate';
const titles: Record<Tool, string> = { clipboard: '从剪贴板插入', path: '插入文件地址', translate: '翻译' };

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
  const dialog = useRef<HTMLDialogElement>(null);
  const fileInput = useRef<HTMLInputElement>(null);
  const fileRequest = useRef<AbortController | null>(null);
  const titleId = useId();

  const close = useCallback(() => setTool(null), []);
  useEffect(() => {
    if (!tool) return;
    const current = dialog.current;
    current?.showModal();
    return () => current?.close();
  }, [tool]);
  useEffect(() => services.subscribeScope?.(close), [services, close]);
  useEffect(() => () => fileRequest.current?.abort(), []);

  function capture() {
    insertAt.current = captureInsertion ? captureInsertion() : onInsert;
    setError('');
  }
  function open(next: Tool) {
    capture();
    setSelection(selectedText);
    setPaths('');
    setTool(next);
  }
  function insert(text: string) {
    insertAt.current(text);
    close();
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

  return <div className={styles.tools} role="group" aria-label="Markdown 插入工具">
    <button type="button" onMouseDown={(e) => e.preventDefault()} onClick={() => open('clipboard')}><SnippetsOutlined /> 剪贴板</button>
    <button type="button" disabled={fileBusy} onMouseDown={(e) => e.preventDefault()} onClick={() => { capture(); fileInput.current?.click(); }}>
      <PaperClipOutlined /> {fileBusy ? '读取中…' : '附件 / 图片'}
    </button>
    <button type="button" onMouseDown={(e) => e.preventDefault()} onClick={() => open('path')}><LinkOutlined /> 文件地址</button>
    <button type="button" onMouseDown={(e) => e.preventDefault()} onClick={() => open('translate')}><TranslationOutlined /> 翻译</button>
    <input ref={fileInput} type="file" multiple hidden aria-label="选择要插入的附件或图片" onChange={(event) => {
      const files = Array.from(event.target.files || []);
      event.target.value = '';
      void addFiles(files);
    }} />
    {error && !tool && <span role="alert" className={styles.error}>{error}</span>}
    {tool && <dialog ref={dialog} className={styles.dialog} aria-labelledby={titleId} onCancel={close}>
      <header><h2 id={titleId}>{titles[tool]}</h2><button type="button" onClick={close} aria-label="关闭">关闭</button></header>
      {tool === 'clipboard' && <MarkdownClipboardPicker services={services} onInsert={insert} />}
      {tool === 'translate' && <MarkdownTranslation services={services} selection={selection} onInsert={insert} />}
      {tool === 'path' && <>
        <label>文件路径<textarea autoFocus spellCheck={false} placeholder="粘贴文件路径，每行一个" value={paths} onChange={(event) => setPaths(event.target.value)} /></label>
        <div className={styles.actions}><button type="button" disabled={!paths.trim()} onClick={() => {
          const lines = paths.split(/\r?\n/).map((line) => line.trim()).filter(Boolean);
          try { insert(markdownFileLinks(lines)); }
          catch { setError('文件地址格式无效，请检查后重试'); }
        }}>插入文件链接</button></div>
        {error && <p role="alert" className={styles.error}>{error}</p>}
      </>}
    </dialog>}
  </div>;
}

export { MarkdownTools };
