import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { DownloadOutlined, ExportOutlined, FileAddOutlined, FolderOpenOutlined, FullscreenExitOutlined, FullscreenOutlined, SaveOutlined } from '@ant-design/icons';
import { Button, Segmented, message } from 'antd';
import PageHeaderActions from '@/components/ui/PageHeaderActions';
import { fsAPI, parseFileRequestError, type FileRequestError, type FileTrustScope } from '@/services/api';
import { fetchAuthorizedWebUiResource } from '@/services/webui-auth-transport';
import type { desktopMarkdown, DesktopMarkdownDocument } from '../../../../markdown-desktop/bridge';
import EditableMarkdown from './EditableMarkdown';
import MarkdownSourceEditor, { type SourceEditor } from './MarkdownSourceEditor';
import MarkdownTools from './MarkdownTools';
import { emptyDraft, openDraftWindow, readDraft, writeDraft, type Draft, type EditorMode } from './markdown-drafts';
import type { MarkdownToolServices } from './markdown-insert-contract';
import { markdownOutline } from './markdown-outline';
import { useMarkdownBuffer } from './use-markdown-buffer';
import styles from './MarkdownEditorPanel.module.css';

interface Props {
  desktop?: typeof desktopMarkdown;
  services?: MarkdownToolServices;
  openLauncher?: () => Promise<void>;
}
function download(content: string, name: string) {
  const url = URL.createObjectURL(new Blob([content], { type: 'text/markdown;charset=utf-8' }));
  const a = document.createElement('a');
  a.href = url;
  a.download = name.trim() || 'untitled.md';
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}
function explain(error: unknown) { message.error(error instanceof Error ? error.message : String(error)); }
async function showWebLauncher() {
  const res = await fetchAuthorizedWebUiResource('/v1/management/launcher/show', { method: 'POST' });
  if (!res.ok) throw new Error('当前 AIH 服务无法打开启动器（HTTP ' + res.status + '）');
}
const formats = [
  ['标题', '## ', '标题', ''], ['粗体', '**', '文字', '**'], ['斜体', '*', '文字', '*'],
  ['删除线', '~~', '文字', '~~'], ['引用', '> ', '引用', ''], ['无序列表', '- ', '条目', ''],
  ['有序列表', '1. ', '条目', ''], ['任务', '- [ ] ', '任务', ''], ['行内代码', '`', '代码', '`'],
  ['代码块', '```\n', '代码', '\n```'], ['链接', '[', '链接文字', '](https://)'],
  ['表格', '| ', '列名', ' |\n| --- |\n| 内容 |']
];

export default function MarkdownEditorPanel({ desktop, services, openLauncher = showWebLauncher }: Props) {
  const { state, content, selection, select, change, reset, step } = useMarkdownBuffer();
  const [meta, setMeta] = useState({ name: emptyDraft.fileName, path: '', id: '', savedAt: '' });
  const [baseline, setBaseline] = useState({ text: '', name: emptyDraft.fileName, inherited: false });
  const [mode, setMode] = useState<EditorMode>('split');
  const [cursorLine, setCursorLine] = useState(1);
  const [pathInput, setPathInput] = useState('');
  const [pathLoading, setPathLoading] = useState(false);
  const [pathError, setPathError] = useState<FileRequestError | null>(null);
  const [fullscreen, setFullscreen] = useState(false);
  const [saving, setSaving] = useState(false);
  const busy = useRef(false);
  const loading = useRef(0);
  const nativePickerOpen = useRef(false);
  const panel = useRef<HTMLElement>(null);
  const picker = useRef<HTMLInputElement>(null);
  const editor = useRef<SourceEditor | null>(null);
  const pendingEditorAction = useRef<((instance: SourceEditor) => void) | null>(null);
  const headings = useMemo(() => markdownOutline(content), [content]);
  const dirty = baseline.inherited || content !== baseline.text || meta.name !== baseline.name;
  const dirtyRef = useRef(false);
  dirtyRef.current = dirty;
  const accept = useCallback((draft: Draft, id = '') => {
    reset(draft.content);
    setMeta({ name: draft.fileName, path: draft.documentPath || '', id, savedAt: draft.savedAt });
    setBaseline({ text: draft.content, name: draft.fileName, inherited: !!draft.dirty });
    if (draft.mode) setMode(draft.mode);
    setPathInput(draft.documentPath || '');
    setPathError(null);
    setCursorLine(1);
  }, [reset]);
  const acceptNative = useCallback((doc: DesktopMarkdownDocument) => {
    accept({ content: doc.content, fileName: doc.name, documentPath: doc.path, savedAt: '', dirty: doc.dirty }, doc.id);
  }, [accept]);
  useEffect(() => {
    let live = true;
    let stop: (() => void) | undefined;
    const version = state.current.version;
    if (desktop) {
      void desktop.onOpen((doc) => { if (live) acceptNative(doc); }, (error) => { if (live) explain(error); })
        .then((dispose) => { if (live) stop = dispose; else dispose(); }).catch(explain);
    } else {
      void readDraft().then((draft) => {
        if (!live || version !== state.current.version) return;
        accept(draft);
        const linkedPath = new URLSearchParams(location.search).get('markdownPath');
        if (linkedPath) setPathInput(linkedPath);
      }).catch(explain);
    }
    return () => { live = false; stop?.(); };
  }, [accept, acceptNative, desktop, state]);
  useEffect(() => {
    if (desktop) {
      document.title = (dirty ? '● ' : '') + meta.name + ' — AIH Markdown';
      void desktop.setDirty(dirty).catch(explain);
      return;
    }
    if (!dirty) return;
    const protect = (event: BeforeUnloadEvent) => { event.preventDefault(); event.returnValue = ''; };
    window.addEventListener('beforeunload', protect);
    return () => window.removeEventListener('beforeunload', protect);
  }, [desktop, dirty, meta.name]);
  useEffect(() => {
    const sync = () => setFullscreen(document.fullscreenElement === panel.current);
    document.addEventListener('fullscreenchange', sync);
    return () => document.removeEventListener('fullscreenchange', sync);
  }, []);
  const confirmReplace = () => !dirtyRef.current || window.confirm('当前文档有未保存修改，仍要替换吗？');
  const snapshot = (): Draft => ({ content: state.current.text, fileName: meta.name, documentPath: meta.path, mode, savedAt: meta.savedAt, dirty });
  const save = async (as = false) => {
    if (busy.current) return;
    if (as && !desktop) { download(content, meta.name); return; }
    busy.current = true;
    setSaving(true);
    const draft = snapshot();
    const identity = state.current.id;
    try {
      const savedAt = new Date().toISOString();
      let next = { ...meta, savedAt };
      if (desktop) {
        const doc = !as && meta.id ? await desktop.save(meta.id, draft.content) : await desktop.saveAs(meta.name, draft.content);
        if (!doc) return;
        next = { name: doc.name, path: doc.path, id: doc.id, savedAt };
      } else await writeDraft({ ...draft, dirty: false, savedAt });
      if (state.current.id !== identity) return;
      setMeta((current) => ({ ...next, name: current.name === draft.fileName ? next.name : current.name }));
      setBaseline({ text: draft.content, name: next.name, inherited: false });
      if (desktop) setPathInput(next.path);
      message.success(desktop ? '文件已保存' : '浏览器草稿已保存', 1);
    } catch (error) { explain(error); }
    finally { busy.current = false; setSaving(false); }
  };
  const open = async (target?: string, file?: File, trust?: FileTrustScope) => {
    if (busy.current || nativePickerOpen.current) return;
    const ticket = ++loading.current;
    setPathLoading(true);
    setPathError(null);
    try {
      if (desktop) {
        if (!confirmReplace()) return;
        nativePickerOpen.current = true;
        if (panel.current) panel.current.inert = true;
        const doc = await desktop.open(target);
        if (doc) acceptNative(doc);
      } else {
        let draft: Draft;
        if (file) draft = { ...emptyDraft, fileName: file.name, content: await file.text() };
        else {
          if (!target) return;
          if (trust) await fsAPI.trust(target, trust);
          const result = await fsAPI.read(target);
          const path = result.path || target;
          draft = { ...emptyDraft, fileName: path.split(/[\\/]/).pop() || emptyDraft.fileName, documentPath: path, content: result.content };
        }
        if (ticket === loading.current && confirmReplace()) accept(draft);
      }
    } catch (error) {
      if (ticket !== loading.current) return;
      if (!desktop && target) setPathError(parseFileRequestError(error));
      else explain(error);
    } finally {
      if (desktop) {
        nativePickerOpen.current = false;
        if (panel.current) panel.current.inert = false;
      }
      if (ticket === loading.current) setPathLoading(false);
    }
  };
  const newDoc = () => { if (!busy.current && confirmReplace()) { loading.current++; setPathLoading(false); accept(emptyDraft); } };
  const browse = () => { if (desktop) void open(); else picker.current?.click(); };
  const newWindow = () => {
    const next = desktop ? desktop.newWindow({ name: meta.name, content, id: meta.id || undefined, dirty }) : openDraftWindow(snapshot());
    void next.catch(explain);
  };
  const toggleFullscreen = async () => {
    try {
      if (desktop) setFullscreen(await desktop.toggleFullscreen());
      else if (document.fullscreenElement) await document.exitFullscreen();
      else await panel.current?.requestFullscreen();
    } catch (error) { explain(error); }
  };
  const capture = () => {
    const { id, version, start, end } = state.current;
    return (text: string) => {
      const s = state.current;
      if (s.id !== id || s.version !== version) { message.warning('文档已更改，请重新选择插入位置'); return; }
      change(s.text.slice(0, start) + text + s.text.slice(end));
      select(start + text.length, start + text.length);
    };
  };
  const withSourceEditor = (act: (instance: SourceEditor) => void) => {
    if (editor.current && mode !== 'preview') act(editor.current);
    else { pendingEditorAction.current = act; setMode('split'); }
  };
  const find = (replace = false) => withSourceEditor((instance) => {
    instance.focus();
    instance.trigger('markdown', replace ? 'editor.action.startFindReplaceAction' : 'actions.find', {});
  });
  const goToHeading = (lineNumber: number) => withSourceEditor((instance) => {
    instance.focus();
    instance.setPosition({ lineNumber, column: 1 });
    instance.revealLineInCenter(lineNumber);
    setCursorLine(lineNumber);
  });
  const keyboard = useRef<(event: KeyboardEvent) => void>(() => {});
  keyboard.current = (event) => {
    if (nativePickerOpen.current || !(event.ctrlKey || event.metaKey) || event.altKey || document.querySelector('dialog[open]')) return;
    const key = event.key.toLowerCase();
    const target = event.target as Element | null;
    if (['z','y','f','h','b','i'].includes(key) && target?.closest('input,textarea,select') && !target.closest('.monaco-editor,[data-source-start]')) return;
    switch (key) {
      case 's': void save(event.shiftKey); break;
      case 'o': browse(); break;
      case 'n': newDoc(); break;
      case 'f': find(); break;
      case 'h': find(true); break;
      case 'b':
      case 'i': {
        const marker = key === 'b' ? '**' : '*';
        capture()(marker + (content.slice(selection.start, selection.end) || '文字') + marker);
        break;
      }
      case 'z': step(event.shiftKey); break;
      case 'y': step(true); break;
      default: return;
    }
    event.preventDefault();
    event.stopPropagation();
  };
  useEffect(() => {
    const listener = (e: KeyboardEvent) => keyboard.current(e);
    window.addEventListener('keydown', listener, true);
    return () => window.removeEventListener('keydown', listener, true);
  }, []);
  const nativeImage = useCallback((src: string) => desktop!.image(meta.id, src), [desktop, meta.id]);
  const actions = [
    { key: 'open', label: '打开文件', icon: <FolderOpenOutlined />, onClick: browse },
    { key: 'save', label: desktop ? '保存文件' : '保存草稿', icon: <SaveOutlined />, primary: true, loading: saving, onClick: () => void save() },
    { key: 'export', label: desktop ? '另存为' : '导出 Markdown', icon: <DownloadOutlined />, onClick: () => void save(true) },
    { key: 'new', label: '新建', icon: <FileAddOutlined />, onClick: newDoc },
    { key: 'fullscreen', label: fullscreen ? '退出全屏' : '全屏编辑', icon: fullscreen ? <FullscreenExitOutlined /> : <FullscreenOutlined />, onClick: () => void toggleFullscreen() },
    { key: 'new-window', label: '新窗口打开', icon: <ExportOutlined />, onClick: newWindow }
  ];
  return <section ref={panel} className={styles.panel} aria-label="Markdown 编辑器">
    <div className={styles.toolbar}>
      <PageHeaderActions actions={actions} />
      <Segmented value={mode} onChange={(value) => setMode(value as EditorMode)}
        options={[{ label: '全文预览', value: 'preview' }, { label: '编辑 + 预览', value: 'split' }, { label: '局部渲染', value: 'editor' }]} />
    </div>
    <div className={styles.pathBar}>
      <label className={styles.pathField}><span>路径</span><input aria-label="Markdown 文件绝对路径" value={pathInput}
        onChange={(e) => { setPathInput(e.target.value); setPathError(null); }} onKeyDown={(e) => { if (e.key === 'Enter' && pathInput.trim()) void open(pathInput.trim()); }}
        placeholder="粘贴文件绝对路径，按回车打开" spellCheck={false} /></label>
      <Button size="small" disabled={!pathInput.trim()} loading={pathLoading} onClick={() => void open(pathInput.trim())}>打开路径</Button>
    </div>
    {pathError && <div className={styles.pathError} role="status">{pathError.message}
      {pathError.authorization?.candidates.map((c) => <Button size="small" key={c.scope} onClick={() => void open(pathInput.trim(), undefined, c.scope)}>{c.label}</Button>)}</div>}
    <div className={styles.fileBar}>
      <label className={styles.fileNameField}>文件<input aria-label="文件名" readOnly={!!(desktop && meta.id)} value={meta.name} onChange={(e) => setMeta({ ...meta, name: e.target.value })} /></label>
      <span className={styles.statusText} data-dirty={dirty || undefined}>{dirty ? '有未保存修改' : meta.savedAt ? '已保存 ' + new Date(meta.savedAt).toLocaleTimeString() : ''}</span>
      <span className={styles.modeText}>{content.split(/\r\n?|\n/).length} 行</span>
    </div>
    <div className={styles.tools}>
      <select aria-label="Markdown 格式" value="" onChange={(e) => {
        const format = formats.find(([name]) => name === e.target.value);
        if (format) capture()(format[1] + (content.slice(selection.start, selection.end) || format[2]) + format[3]);
      }}><option value="">格式</option>{formats.map(([name]) => <option key={name}>{name}</option>)}</select>
      <button type="button" disabled={!state.current.past.length} onClick={() => step(false)}>撤销</button>
      <button type="button" disabled={!state.current.future.length} onClick={() => step(true)}>重做</button>
      <button type="button" onClick={() => find(true)}>查找 / 替换</button>
      {headings.length > 0 && <select aria-label="文档大纲" value="" onChange={(e) => goToHeading(Number(e.target.value))}>
        <option value="">大纲</option>{headings.map((h) => <option key={h.line} value={h.line}>{'　'.repeat(h.depth - 1) + h.title}</option>)}
      </select>}
      <MarkdownTools selectedText={content.slice(selection.start, selection.end)} onInsert={(text) => capture()(text)} captureInsertion={capture} services={services} />
      <button type="button" onClick={() => void openLauncher().catch(explain)}>启动器</button>
    </div>
    <div className={[styles.workspace, mode === 'preview' ? styles.workspacePreview : styles.workspaceSplit].join(' ')}>
      {mode !== 'preview' && <div className={styles.surface}>
        <div className={styles.surfaceHeader}>Markdown 源码</div>
        <div className={styles.editorFrame}><MarkdownSourceEditor content={content} change={change} select={select} cursor={setCursorLine} ready={(instance) => {
          editor.current = instance;
          if (instance && pendingEditorAction.current) { pendingEditorAction.current(instance); pendingEditorAction.current = null; }
        }} /></div>
      </div>}
      <div className={styles.surface}>
        <div className={styles.surfaceHeader}><span>{mode === 'editor' ? '局部渲染' : '实时预览'}</span><span>点击正文编辑</span></div>
        <div className={styles.previewSurface}><EditableMarkdown key={state.current.id} source={content} onChange={change} cursorLine={mode === 'editor' ? cursorLine : undefined}
          onSelectRange={select} documentPath={meta.path} resolveImage={desktop && meta.id ? nativeImage : undefined} /></div>
      </div>
    </div>
    <input ref={picker} type="file" accept=".md,.markdown,.mdown,.mkd,text/markdown,text/plain" hidden aria-label="选择 Markdown 文件" onChange={(e) => {
      const file = e.target.files?.[0]; e.target.value = ''; if (file) void open(undefined, file);
    }} />
  </section>;
}
