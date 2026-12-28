import { useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { useLiquidThumb } from '@/hooks/use-liquid-thumb';
import { handleSegmentedArrowKey } from '@/utils/spring-motion';
import {
  AlignLeftOutlined, BoldOutlined, CloseOutlined, CodeOutlined, ColumnWidthOutlined, DownOutlined,
  EnterOutlined, EyeOutlined, ItalicOutlined, LinkOutlined, LoadingOutlined, MenuFoldOutlined,
  MenuUnfoldOutlined, RedoOutlined, SearchOutlined, SnippetsOutlined, UndoOutlined, UnorderedListOutlined,
} from '@ant-design/icons';
import type { FileRequestError, FileTrustScope } from '@/services/api';
import type { EditorMode } from './markdown-drafts';
import styles from './MarkdownEditorPanel.module.css';

export const commandKey = /Mac|iPhone|iPad/.test(navigator.platform) ? '⌘' : 'Ctrl';
const formats = [
  ['标题', '## ', '标题', ''], ['粗体', '**', '文字', '**'], ['斜体', '*', '文字', '*'],
  ['删除线', '~~', '文字', '~~'], ['引用', '> ', '引用', ''], ['无序列表', '- ', '条目', ''],
  ['有序列表', '1. ', '条目', ''], ['任务', '- [ ] ', '任务', ''], ['行内代码', '`', '代码', '`'],
  ['代码块', '```\n', '代码', '\n```'], ['链接', '[', '链接文字', '](https://)'],
  ['表格', '| ', '列名', ' |\n| --- |\n| 内容 |'],
];
const modes = [
  { value: 'preview', label: '预览', title: '全文预览', icon: <EyeOutlined /> },
  { value: 'split', label: '双栏', title: '编辑 + 预览', icon: <ColumnWidthOutlined /> },
  { value: 'editor', label: '局部', title: '局部渲染', icon: <AlignLeftOutlined /> },
] as const;

export function IconButton({ label, children, onClick, disabled }: {
  label: string; children: ReactNode; onClick: () => void; disabled?: boolean;
}) {
  return <button type="button" className={styles.iconButton} aria-label={label} title={label}
    disabled={disabled} onMouseDown={(event) => event.preventDefault()} onClick={onClick}>{children}</button>;
}

export function SidebarToggle({ open, toggle }: { open: boolean; toggle: () => void }) {
  return <button type="button" data-md-sidebar-toggle="" className={styles.sidebarToggle} aria-label={open ? '收起侧栏' : '展开侧栏'}
    title={open ? '收起侧栏' : '展开侧栏'} aria-expanded={open} onClick={toggle}>
    {open ? <MenuFoldOutlined /> : <MenuUnfoldOutlined />}
  </button>;
}

export function ModeSwitch({ mode, setMode }: { mode: EditorMode; setMode: (mode: EditorMode) => void }) {
  const activeIndex = Math.max(0, modes.findIndex((item) => item.value === mode));
  const { containerRef, thumbRef } = useLiquidThumb(activeIndex);
  return <div ref={containerRef} className={styles.modes} role="group" aria-label="编辑模式"
    onKeyDown={(event) => handleSegmentedArrowKey(event)}>
    <span ref={thumbRef} className={styles.modesThumb} aria-hidden="true" />
    {modes.map((item) => <button key={item.value} type="button" data-liquid-item="" aria-pressed={mode === item.value}
      title={item.title} aria-label={item.title} onClick={() => setMode(item.value)}>
      {item.icon}<span>{item.label}</span>
    </button>)}
  </div>;
}

export function FormattingBar({ insert, undo, redo, canUndo, canRedo, find, findOpen }: {
  insert: (prefix: string, placeholder: string, suffix: string) => void; undo: () => void; redo: () => void;
  canUndo: boolean; canRedo: boolean; find: () => void; findOpen: boolean;
}) {
  function apply(name: string) {
    const format = formats.find(([label]) => label === name);
    if (format) insert(format[1], format[2], format[3]);
  }
  return <div className={styles.formatting} role="group" aria-label="编辑工具">
    <label className={styles.formatMenu} title="Markdown 格式">
      <span aria-hidden="true">Aa</span><DownOutlined />
      <select aria-label="Markdown 格式" value="" onChange={(event) => apply(event.target.value)}>
        <option value="">格式</option>{formats.map(([label]) => <option key={label}>{label}</option>)}
      </select>
    </label>
    <span className={styles.formatGroup}>
      <IconButton label="粗体" onClick={() => apply('粗体')}><BoldOutlined /></IconButton>
      <IconButton label="斜体" onClick={() => apply('斜体')}><ItalicOutlined /></IconButton>
      <IconButton label="链接" onClick={() => apply('链接')}><LinkOutlined /></IconButton>
      <IconButton label="无序列表" onClick={() => apply('无序列表')}><UnorderedListOutlined /></IconButton>
      <IconButton label="行内代码" onClick={() => apply('行内代码')}><CodeOutlined /></IconButton>
    </span>
    <span className={styles.rule} />
    <IconButton label="撤销" disabled={!canUndo} onClick={undo}><UndoOutlined /></IconButton>
    <IconButton label="重做" disabled={!canRedo} onClick={redo}><RedoOutlined /></IconButton>
    <button type="button" className={styles.iconButton} onClick={find} aria-expanded={findOpen}
      title={findOpen ? '关闭查找' : '查找 / 替换'} aria-label={findOpen ? '关闭查找' : '查找 / 替换'}>
      <SearchOutlined />
    </button>
  </div>;
}

export function PathDialog({ value, onChange, open, close, loading, error, readClipboard }: {
  readClipboard: (interactive?: boolean) => Promise<string | null>;
  value: string; onChange: (value: string) => void; open: (scope?: FileTrustScope) => void;
  close: () => void; loading: boolean; error: FileRequestError | null;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const field = useRef<HTMLInputElement>(null);
  const [clipboardNote, setClipboardNote] = useState('');
  const label = useId();
  useEffect(() => {
    const element = dialog.current;
    element?.showModal();
    field.current?.focus();
    field.current?.select();
    return () => element?.close();
  }, []);
  return <dialog className={styles.pathDialog} ref={dialog} aria-labelledby={label}
    onCancel={(event) => { event.preventDefault(); close(); }}
    onClick={(event) => {
      if (event.target !== event.currentTarget) return;
      const { left, right, top, bottom } = event.currentTarget.getBoundingClientRect();
      if (event.clientX < left || event.clientX > right || event.clientY < top || event.clientY > bottom) close();
    }}>
    <header><span className={styles.pathGlyph}><SnippetsOutlined /></span>
      <h2 id={label}>从路径打开</h2><IconButton label="关闭" onClick={close}><CloseOutlined /></IconButton>
    </header>
    <form onSubmit={(event) => { event.preventDefault(); if (value.trim() && !loading) open(); }}>
      <label htmlFor={label + '-path'}>Markdown 文件绝对路径</label>
      <input id={label + '-path'} aria-label="Markdown 文件绝对路径" ref={field}
        spellCheck={false} autoComplete="off" placeholder="粘贴文件路径…" value={value} onChange={(event) => onChange(event.target.value)} />
      <button type="button" className={styles.readClipboard} onClick={() => {
        setClipboardNote('');
        void readClipboard(true).then(path => {
          if (path) { onChange(path); field.current?.focus(); }
          else setClipboardNote('可以直接在上方粘贴 Markdown 文件路径。');
        }).catch(() => setClipboardNote('请在上方输入框内粘贴路径。'));
      }}><SnippetsOutlined />读取当前剪贴板</button>
      {clipboardNote && <small role="status">{clipboardNote}</small>}
      {error && <div className={styles.pathError} role="alert"><p>{error.message}</p>
        {error.authorization?.candidates.map((candidate) => <button type="button" key={candidate.scope}
          disabled={loading} onClick={() => open(candidate.scope)}>{candidate.label}</button>)}</div>}
      <footer><span><kbd>esc</kbd> 关闭</span>
        <button className={styles.save} type="submit" disabled={!value.trim() || loading}>
          {loading ? <LoadingOutlined /> : <EnterOutlined />}打开路径
        </button>
      </footer>
    </form>
  </dialog>;
}

export function SplitHandle({ share, resize }: { share: number; resize: (percent: number) => void }) {
  const handle = useRef<HTMLDivElement>(null);
  const clamp = (value: number) => resize(Math.min(72, Math.max(28, value)));
  return <div ref={handle} className={styles.splitHandle} role="separator" tabIndex={0} aria-label="调整编辑区域大小"
    aria-valuemin={28} aria-valuemax={72} aria-valuenow={share} title="拖动调整大小，双击恢复"
    onDoubleClick={() => resize(48)} onKeyDown={(event) => {
      if (['ArrowLeft', 'ArrowRight', 'ArrowUp', 'ArrowDown', 'Home', 'End'].includes(event.key)) {
        event.preventDefault();
        if (event.key === 'Home') clamp(28);
        else if (event.key === 'End') clamp(72);
        else clamp(share + (['ArrowLeft', 'ArrowUp'].includes(event.key) ? -3 : 3));
      }
    }} onPointerDown={(event) => {
      if (event.button !== 0) return;
      event.preventDefault();
      event.currentTarget.setPointerCapture(event.pointerId);
    }} onPointerMove={(event) => {
      const element = event.currentTarget;
      if (!element.hasPointerCapture(event.pointerId) || !element.parentElement) return;
      const handleRect = element.getBoundingClientRect();
      const box = element.parentElement.getBoundingClientRect();
      const stacked = handleRect.width > handleRect.height;
      clamp(Math.round(100 * (stacked ? (event.clientY - box.top) / box.height : (event.clientX - box.left) / box.width)));
    }} onPointerUp={(event) => {
      if (event.currentTarget.hasPointerCapture(event.pointerId)) event.currentTarget.releasePointerCapture(event.pointerId);
    }} />;
}
