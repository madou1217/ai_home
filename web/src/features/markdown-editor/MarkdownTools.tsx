import { useCallback, useEffect, useRef, useState, type RefObject } from 'react';
import { AppstoreOutlined, CloseOutlined, FolderOpenOutlined, SnippetsOutlined, TranslationOutlined } from '@ant-design/icons';
import MarkdownClipboardPicker from './MarkdownClipboardPicker';
import ApplicationReferencePicker from './MarkdownLauncher';
import MarkdownToolDialog from './MarkdownToolDialog';
import MarkdownTranslation from './MarkdownTranslation';
import { applicationId, browserClipboardPath, markdownClipboardPath } from './markdown-clipboard-path';
import type { MarkdownToolServices } from './markdown-insert-contract';
import markdownToolServices from './markdown-insert-services';
import markdownLauncher, { type MarkdownLauncherServices } from './markdown-launcher';
import useMarkdownTransfers, { type CaptureInsertion } from './use-markdown-transfers';
import styles from './MarkdownTools.module.css';

type Dialog = 'clipboard' | 'translate' | 'application';

interface Props {
  region: RefObject<HTMLElement>;
  documentPath: string;
  selectedText: string;
  mention?: { query: string; start: number; end: number };
  capture: CaptureInsertion;
  sourceAt: (x: number, y: number) => number | undefined;
  openPath: (path: string) => void;
  readPath?: (interactive?: boolean) => Promise<string | null>;
  services?: MarkdownToolServices;
  launcher?: MarkdownLauncherServices;
}
export default function MarkdownTools(props: Props) {
  const { documentPath, selectedText, mention, capture, sourceAt, region, readPath = browserClipboardPath,
    services = markdownToolServices, launcher = markdownLauncher } = props;
  const [path, setPath] = useState('');
  const [dialog, setDialog] = useState<Dialog | null>(null);
  const [error, setError] = useState('');
  const dismissed = useRef('');
  const source = useRef('');
  const insert = useRef<ReturnType<CaptureInsertion>>();
  const trigger = useRef<HTMLButtonElement | null>(null);
  const close = useCallback(() => setDialog(null), []);
  useEffect(() => services.subscribeScope?.(close), [services, close]);
  const notePath = useCallback((raw: string) => {
    const next = markdownClipboardPath(raw) || '';
    if (next !== dismissed.current) dismissed.current = '';
    setPath(next === dismissed.current ? '' : next);
  }, []);
  useEffect(() => {
    let ticket = 0;
    function sync() {
      const seq = ++ticket;
      if (document.visibilityState !== 'visible' || !document.hasFocus()) return;
      void readPath(false).then(value => { if (seq === ticket) notePath(value || ''); })
        .catch(() => { if (seq === ticket) notePath(''); });
    }
    sync();
    const invalidate = () => { ticket++; };
    window.addEventListener('focus', sync); window.addEventListener('blur', invalidate);
    document.addEventListener('visibilitychange', sync);
    return () => {
      ticket++; window.removeEventListener('focus', sync); window.removeEventListener('blur', invalidate);
      document.removeEventListener('visibilitychange', sync);
    };
  }, [readPath, notePath]);

  function open(next: Dialog, button: HTMLButtonElement | null = null) {
    trigger.current = button;
    source.current = next === 'application' ? mention?.query || '' : selectedText;
    insert.current = next === 'application' && mention ? capture(mention.start, mention.end) : capture();
    setError(''); setDialog(next);
  }
  useMarkdownTransfers({ region, capture, sourceAt, openHistory: () => open('clipboard'), notePath, report: setError });
  function dismissPath() { dismissed.current = path; setPath(''); }
  const actions = useRef({ launcher, openPath: props.openPath });
  actions.current = { launcher, openPath: props.openPath };
  useEffect(() => {
    const element = region.current;
    const follow = (event: MouseEvent) => {
      const link = event.target instanceof Element && event.target.closest<HTMLAnchorElement>('a[data-md-object]');
      if (!link) return;
      const href = link.getAttribute('href') || '';
      event.preventDefault(); event.stopPropagation();
      const id = applicationId(href);
      if (id) {
        setError('');
        void actions.current.launcher.open(id).catch(err => setError(err instanceof Error ? err.message : '应用无法打开'));
      } else {
        const target = markdownClipboardPath(href);
        if (target) actions.current.openPath(target);
      }
    };
    element?.addEventListener('click', follow, true);
    return () => element?.removeEventListener('click', follow, true);
  }, [region]);

  const candidate = path && path !== documentPath;
  const selection = selectedText.trim();
  const selectedPath = selection && markdownClipboardPath(selection);
  return <>
    {(candidate || selection || mention || error) && <div className={styles.context} aria-label="文档上下文">
      {candidate && <span className={styles.candidate}>
        <button type="button" title={path} onClick={() => { dismissPath(); props.openPath(path); }}><FolderOpenOutlined />打开剪贴板中的 {path.split(/[\\/]/).pop()}</button>
        <button type="button" aria-label="忽略此路径" onClick={dismissPath}><CloseOutlined /></button>
      </span>}
      {selectedPath && <button type="button" onMouseDown={e => e.preventDefault()} onClick={() => props.openPath(selectedPath)}><FolderOpenOutlined />打开选中文档</button>}
      {selection && !selectedPath && !mention && <button type="button" onMouseDown={e => e.preventDefault()} onClick={e => open('translate', e.currentTarget)}><TranslationOutlined />翻译选区</button>}
      {mention && <button type="button" onMouseDown={e => e.preventDefault()} onClick={e => open('application', e.currentTarget)}><AppstoreOutlined />引用应用{mention.query && ' · ' + mention.query}</button>}
      {error && <span className={styles.error} role="alert">{error}<button type="button" aria-label="关闭错误提示" onClick={() => setError('')}><CloseOutlined /></button></span>}
    </div>}
    {dialog === 'application' && <ApplicationReferencePicker services={launcher} initialQuery={source.current} close={close} trigger={trigger.current} insert={text => insert.current?.(text)} />}
    {(dialog === 'clipboard' || dialog === 'translate') && <MarkdownToolDialog title={dialog === 'clipboard' ? '从剪贴历史粘贴' : '翻译选区'}
      icon={dialog === 'clipboard' ? <SnippetsOutlined /> : <TranslationOutlined />} onDismiss={close} trigger={trigger.current}>
      {dismiss => {
        const apply = (text: string) => { if (dismiss()) insert.current?.(text); };
        return dialog === 'clipboard' ? <MarkdownClipboardPicker services={services} onInsert={apply} /> :
          <MarkdownTranslation services={services} selection={source.current} onInsert={apply} />;
      }}
    </MarkdownToolDialog>}
  </>;
}
