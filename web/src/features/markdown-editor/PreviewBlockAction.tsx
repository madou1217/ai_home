import { useEffect, useRef, useState, type CSSProperties, type RefObject } from 'react';
import { createPortal } from 'react-dom';
import { CloseOutlined, DeleteOutlined, EditOutlined } from '@ant-design/icons';
import { blockRemoval, type PreviewEdit } from './markdown-preview-selection';
import styles from './EditableMarkdown.module.css';

const block = '[data-md-block-start]';
const names: Record<string, string> = { P: '段落', LI: '列表项', BLOCKQUOTE: '引用', TABLE: '表格', HR: '分隔线', DIV: '代码块' };

interface HoverItem {
  node: HTMLElement;
  source: string;
  top: number;
  left: number;
  vars: CSSProperties;
}

interface PanelItem {
  start: number;
  end: number;
  source: string;
  left: number;
  top: number;
  editable: boolean;
  label: string;
  vars: CSSProperties;
}

// 浮框 portal 到 body，脱离编辑器的 container-type；主题变量必须显式带过去。
function themeVars(element: HTMLElement | null): CSSProperties {
  if (!element) return {};
  const computed = getComputedStyle(element);
  const names = ['--md-raised', '--md-line', '--md-muted', '--md-accent', '--md-accent-soft', '--md-paper', '--md-ink', '--md-font-ui'];
  const style: Record<string, string> = {};
  for (const name of names) {
    const value = computed.getPropertyValue(name).trim();
    if (value) style[name] = value;
  }
  return style as CSSProperties;
}

export default function PreviewBlockAction({ host, source, apply }: {
  host: RefObject<HTMLDivElement>; source: string; apply: (edit: PreviewEdit) => void;
}) {
  const [hover, setHover] = useState<HoverItem>();
  const [panel, setPanel] = useState<PanelItem>();
  const hoverButton = useRef<HTMLButtonElement>(null);
  const panelRef = useRef<HTMLDivElement>(null);
  const panelOpen = useRef(false);
  panelOpen.current = Boolean(panel);

  useEffect(() => {
    const root = host.current;
    const pane = root?.parentElement;
    if (!root || !pane) return;
    const events = new AbortController();
    const options = { signal: events.signal };
    const closePanel = () => setPanel(undefined);
    setPanel(undefined);
    const showHover = (event: PointerEvent) => {
      if (event.buttons || !document.getSelection()?.isCollapsed) { setHover(undefined); return; }
      if (!(event.target instanceof Element) || hoverButton.current?.contains(event.target) || panelRef.current?.contains(event.target)) return;
      const node = event.target.closest<HTMLElement>('table[data-md-block-start],li[data-md-block-start],blockquote[data-md-block-start]')
        || event.target.closest<HTMLElement>(block);
      // 原子块（代码/流程图/公式）改用点击浮框，不再跟随鼠标。
      if (!node || !root.contains(node) || event.target.closest('[data-md-image-start]') || node.hasAttribute('data-md-atom')) {
        setHover(undefined);
        return;
      }
      const bounds = node.getBoundingClientRect();
      const left = Math.max(8, Math.min(bounds.left - 27, window.innerWidth - 33));
      const top = Math.max(8, Math.min(bounds.top, window.innerHeight - 33));
      setHover(current => current?.node === node && current.source === source && current.top === top && current.left === left
        ? current : { node, source, top, left, vars: themeVars(root) });
    };
    const down = (event: PointerEvent) => {
      if (!panelRef.current?.contains(event.target as Node) && !hoverButton.current?.contains(event.target as Node)) closePanel();
    };
    const context = (event: MouseEvent) => {
      if (!(event.target instanceof Element) || panelRef.current?.contains(event.target)) return;
      const atom = event.target.closest<HTMLElement>('[data-md-atom][data-md-block-start]');
      if (!atom || !root.contains(atom)) {
        if (panelOpen.current) {
          event.preventDefault();
          closePanel();
        }
        return;
      }
      event.preventDefault();
      const blockStart = Number(atom.dataset.sourceStart ?? atom.dataset.mdBlockStart);
      const blockEnd = Number(atom.dataset.sourceEnd ?? atom.dataset.mdBlockEnd);
      if (!Number.isFinite(blockStart) || !Number.isFinite(blockEnd)) return;
      const kind = atom.dataset.mdKind || '';
      const editable = atom.tagName === 'DIV' && Boolean(kind) && !atom.hasAttribute('data-md-html');
      const label = kind === 'mermaid' ? '流程图' : kind === 'math' ? '公式'
        : atom.hasAttribute('data-md-html') ? 'HTML 块' : '代码块';
      const width = editable ? 100 : 72;
      const height = 38;
      const margin = 8;
      const left = Math.min(Math.max(event.clientX + 2, margin), Math.max(margin, window.innerWidth - width - margin));
      const top = Math.min(Math.max(event.clientY + 2, margin), Math.max(margin, window.innerHeight - height - margin));
      setHover(undefined);
      setPanel({ start: blockStart, end: blockEnd, source, left, top, editable, label, vars: themeVars(root) });
    };
    const key = (event: KeyboardEvent) => { if (event.key === 'Escape') closePanel(); };
    const hide = () => { setHover(undefined); closePanel(); };
    pane.addEventListener('pointermove', showHover, options);
    pane.addEventListener('pointerleave', () => setHover(undefined), options);
    pane.addEventListener('pointerdown', down, options);
    pane.addEventListener('contextmenu', context, options);
    pane.addEventListener('scroll', hide, options);
    document.addEventListener('keydown', key, options);
    window.addEventListener('resize', hide, options);
    return () => events.abort();
  }, [host, source]);

  const removeNode = (node: HTMLElement) => {
    setPanel(undefined);
    setHover(undefined);
    if (!host.current?.contains(node)) return;
    apply(blockRemoval(source, node));
  };
  const removeAt = (start: number) => {
    setPanel(undefined);
    setHover(undefined);
    const node = host.current?.querySelector<HTMLElement>(`[data-md-block-start="${start}"]`);
    if (!node) return;
    apply(blockRemoval(source, node));
  };
  const edit = (start: number, end: number) => {
    window.dispatchEvent(new CustomEvent('aih-markdown-edit-block', { detail: { start, end } }));
    setPanel(undefined);
  };

  return createPortal(<>
    {hover?.node.isConnected && hover.source === source && <button type="button" ref={hoverButton}
      className={styles.blockDelete} style={{ ...hover.vars, top: hover.top, left: hover.left }}
      aria-label={'删除此' + (names[hover.node.tagName] || '标题')} title={'删除此' + (names[hover.node.tagName] || '标题')}
      onMouseDown={event => event.preventDefault()} onClick={() => removeNode(hover.node)}><DeleteOutlined /></button>}
    {panel && panel.source === source && <div ref={panelRef} className={styles.blockPanel}
      style={{ ...panel.vars, top: panel.top, left: panel.left }} role="toolbar" aria-label={panel.label + '操作'}>
      {panel.editable && <button type="button" className={styles.blockAction} onMouseDown={event => event.preventDefault()}
        onClick={() => edit(panel.start, panel.end)} aria-label={'编辑' + panel.label + '源码'} title="编辑源码"><EditOutlined /></button>}
      <button type="button" className={styles.blockAction} data-danger onMouseDown={event => event.preventDefault()}
        onClick={() => removeAt(panel.start)} aria-label={'删除此' + panel.label} title={'删除此' + panel.label}><DeleteOutlined /></button>
      <button type="button" className={styles.blockAction} data-close onMouseDown={event => event.preventDefault()}
        onClick={() => setPanel(undefined)} aria-label="关闭" title="关闭"><CloseOutlined /></button>
    </div>}
  </>, document.body);
}
