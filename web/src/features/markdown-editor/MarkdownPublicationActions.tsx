import { useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { BookOutlined, CloseOutlined, DownloadOutlined, FileMarkdownOutlined, FilePdfOutlined, FileTextOutlined, GlobalOutlined, ReadOutlined } from '@ant-design/icons';
import type { desktopMarkdown } from '../../../../markdown-desktop/bridge';
import type { Format } from './markdown-publication';
import { examples } from './markdown-examples';
import { coverForExample } from './studio-visuals';
import styles from './MarkdownPublicationActions.module.css';

function Sheet({ title, children, close, wide = false }: { title: string; children: ReactNode; close: () => void; wide?: boolean }) {
  const ref = useRef<HTMLDialogElement>(null);
  const id = useId();
  useEffect(() => {
    const node = ref.current!;
    const opener = document.activeElement as HTMLElement | null;
    node.showModal();
    return () => { node.close(); if (opener?.isConnected) opener.focus({ preventScroll: true }); };
  }, []);
  return <dialog ref={ref} aria-labelledby={id} className={wide ? `${styles.sheet} ${styles.sheetWide}` : styles.sheet}
    onCancel={e => { e.preventDefault(); close(); }}>
    <header><h2 id={id}>{title}</h2><button type="button" aria-label="关闭" onClick={close}><CloseOutlined aria-hidden="true" /></button></header>
    <div className={wide ? styles.gallery : styles.rows}>{children}</div>
  </dialog>;
}

export function MarkdownExampleSheet({ create, close }: { create: (doc: { fileName: string; content: string }) => Promise<void>; close: () => void }) {
  return <Sheet title="从示例新建" wide close={close}>
    {examples.map(example => <button type="button" key={example.name} className={styles.templateCard} onClick={() => {
      close(); void create({ fileName: example.name + '.md', content: example.text + '\n' });
    }}>
      <span className={styles.templateThumb}>
        <img src={coverForExample(example.name)} alt="" draggable={false} loading="lazy" />
      </span>
      <span className={styles.templateMeta}>
        <strong>{example.name}</strong>
        <small>{example.features}</small>
      </span>
    </button>)}
  </Sheet>;
}

export function MarkdownExamples({ create }: { create: (doc: { fileName: string; content: string }) => Promise<void> }) {
  const [open, setOpen] = useState(false);
  return <div className={styles.examples}>
    <button type="button" className={styles.sampleTrigger} onClick={() => setOpen(true)}><BookOutlined aria-hidden="true" />从示例新建</button>
    {open && <MarkdownExampleSheet create={create} close={() => setOpen(false)} />}
  </div>;
}

const formats = [
  ['html', '网页', 'HTML，图表与公式随文档保存', <GlobalOutlined aria-hidden="true" />],
  ['epub', '电子书', 'EPUB，含章节目录', <ReadOutlined aria-hidden="true" />],
  ['txt', '纯文本', 'TXT，保留段落和清单', <FileTextOutlined aria-hidden="true" />],
  ['md', 'Markdown', 'MD，保留源文', <FileMarkdownOutlined aria-hidden="true" />],
  ['print', '打印或存为 PDF', '使用系统打印窗口', <FilePdfOutlined aria-hidden="true" />],
] as const;

export function MarkdownExport(props: { name: string; source: string; path: string; id: string; desktop?: typeof desktopMarkdown }) {
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  async function run(format: Format) {
    setBusy(true); setError('');
    try {
      const { publish } = await import('./markdown-publication');
      await publish(props, format);
      setOpen(false);
    } catch (e) { setError(e instanceof Error ? e.message : String(e)); }
    finally { setBusy(false); }
  }
  return <>
    <button type="button" className={styles.export} aria-label="导出文档" title="导出文档" onClick={() => { setError(''); setOpen(true); }}><DownloadOutlined aria-hidden="true" /></button>
    {open && <Sheet title="导出文档" close={() => { if (!busy) setOpen(false); }}>
      {formats.map(([format, title, detail, icon]) => <button type="button" key={format} disabled={busy} onClick={() => void run(format)}>
        {icon}<span>{title}<small>{detail}</small></span>
      </button>)}
      {busy && <p role="status">正在准备文档…</p>}{error && <p role="alert">{error}</p>}
    </Sheet>}
  </>;
}
