import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, lazy, Suspense, type CSSProperties } from 'react';
import {
  CheckCircleOutlined, CheckSquareOutlined, CodeOutlined, CopyOutlined, EditOutlined, ExportOutlined,
  FileMarkdownOutlined, FolderOpenOutlined, FolderOutlined, FullscreenExitOutlined, FullscreenOutlined,
  LoadingOutlined, MenuOutlined, SaveOutlined,
} from '@ant-design/icons';
import { message, Modal } from 'antd';
import type { MarkdownLayout } from './markdown-layout';
import { commandKey, FormattingBar, IconButton, ModeSwitch, PathDialog, SidebarToggle, SplitHandle } from './MarkdownWorkbenchControls';
import { fsAPI, parseFileRequestError, type FileRequestError, type FileTrustScope } from '@/services/api';
import { browserClipboardPath, markdownClipboardPath } from './markdown-clipboard-path';
import type { MarkdownLauncherServices } from './markdown-launcher';
import type { desktopMarkdown, DesktopMarkdownDocument } from '../../../../markdown-desktop/bridge';
import EditableMarkdown from './EditableMarkdown';
import { sourceProjector } from './markdown-image-projection';
import type { SourceEditor } from './MarkdownSourceEditor';
import MarkdownOutlineAnchor from './MarkdownOutlineAnchor';
import { MarkdownExamples, MarkdownExport } from './MarkdownPublicationActions';
import MarkdownStudioWelcome from './MarkdownStudioWelcome';
import AnimatedValue from '@/components/ui/AnimatedValue';
import MarkdownTools from './MarkdownTools';
import { draftKey, emptyDraft, openDraftWindow, readDraft, type EditorMode } from './markdown-drafts';
import MarkdownSurfaceSwitch, { type MarkdownSurface } from './MarkdownSurfaceSwitch';
import MarkdownTaskList from './MarkdownTaskList';
import MarkdownTaskReferences from './MarkdownTaskReferences';
import { InlineTasksContext, OpenTaskContext } from './InlineTaskReference';
import { openTaskWindow, rememberTaskLocation, rememberTaskWorkspace } from './markdown-task-navigation';
import { readTask } from './markdown-tasks';
import { useTaskRequirementSync } from './use-task-requirement-sync';
import type { TaskRequirementIntent } from './MarkdownTaskDetail';
import MarkdownDocumentLibrary from './MarkdownDocumentLibrary';
import MarkdownSaveAsDialog from './MarkdownSaveAsDialog';
import { createLibraryDraft, deleteLibrary, findLibraryPath, forgetHistory, listLibrary, migrateLibrary, moveLibraryDocument, readLibrary, recordHistory, storeLibraryAlias, type LibraryDocument, type LibraryDraft } from './markdown-library';
import SmartTime from './SmartTime';
import MarkdownWorkspacePicker from './MarkdownWorkspacePicker';
import { activeWorkspace, defaultWorkspace, recentDocumentKey, rememberWorkspace } from './markdown-workspaces';
import { useLibraryDocument } from './use-library-document';
import type { MarkdownToolServices } from './markdown-insert-contract';
import type { MarkdownHeading } from './markdown-outline';
import { useOutlineLocation } from './use-outline-location';
import { focusAfterPreviewImage, previewRange } from './markdown-preview-selection';
import { useMarkdownPosition } from './use-markdown-position';
import { useMarkdownBuffer } from './use-markdown-buffer';
import styles from './MarkdownEditorPanel.module.css';

const MarkdownSourceEditor = lazy(() => import('./MarkdownSourceEditor'));

interface Props {
  layout: MarkdownLayout;
  releaseControl?: React.ReactNode;
  desktop?: typeof desktopMarkdown;
  services?: MarkdownToolServices;
  launcher?: MarkdownLauncherServices;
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
export default function MarkdownEditorPanel({ desktop, services, launcher, releaseControl, layout }: Props) {
  const { state, content, selection, select, change, reset, step } = useMarkdownBuffer();
  const [meta, setMeta] = useState({ name: emptyDraft.fileName, path: '', id: '', savedAt: '', createdAt: undefined as number | undefined, modifiedAt: undefined as number | undefined });
  const [baseline, setBaseline] = useState({ text: '', name: emptyDraft.fileName, inherited: false });
  const [mode, setMode] = useState<EditorMode>('preview');
  const [cursorLine, setCursorLine] = useState(1);
  const [pathInput, setPathInput] = useState('');
  const [pathOpen, setPathOpen] = useState(false);
  const [linkedPath, setLinkedPath] = useState('');
  const [compact, setCompact] = useState(false);
  const [railChoice, setRailChoice] = useState<boolean | null>(null);
  const [share, setShare] = useState(48);
  const railOpen = railChoice ?? !compact;
  const drawerClose = useRef<HTMLButtonElement>(null);
  const preview = useRef<HTMLDivElement>(null);
  const previousMode = useRef(mode);
  const pastedImage = useRef<{ id: number; version: number; end: number }>();
  const [pathLoading, setPathLoading] = useState(false);
  const [pathError, setPathError] = useState<FileRequestError | null>(null);
  const [fullscreen, setFullscreen] = useState(false);
  const [saving, setSaving] = useState(false);
  const [asDialog, setAsDialog] = useState(false);
  const [diskIssue, setDiskIssue] = useState('');
  const [switching, setSwitching] = useState(false);
  const switchingRef = useRef(false);
  const [workspace, setWorkspace] = useState(activeWorkspace);
  const [surface, setSurface] = useState<MarkdownSurface>(() => sessionStorage.getItem('aih.markdown.view') === 'tasks' ? 'tasks' : 'document');
  const [selectedTask, setSelectedTask] = useState('');
  const [intent, setIntent] = useState<TaskRequirementIntent>();
  const selectSurface = useCallback((next: MarkdownSurface) => {
    setSurface(next);
    sessionStorage.setItem('aih.markdown.view', next);
    setRailChoice(null);
  }, []);
  const taskArrival = useRef<(id: string, workspace?: string) => Promise<void>>(async () => {});
  const scope = useRef(workspace);
  const activate = useCallback((id: string) => {
    scope.current = id; setWorkspace(id); rememberWorkspace(id);
  }, []);
  const library = useLibraryDocument(workspace, (row) => {
    setMeta({ name: row.name, path: '', id: '', savedAt: '', createdAt: row.createdAt, modifiedAt: row.updatedAt });
    setBaseline({ text: '', name: '', inherited: true });
    setDiskIssue('');
    message.info('另一窗口已编辑同一文档，当前内容已保留为冲突副本');
  });
  const taskSync = useTaskRequirementSync(workspace, library.key);
  useMarkdownPosition(library.key, preview, selection, select);
  const busy = useRef(false);
  const loading = useRef(0);
  const nativePickerOpen = useRef(false);
  const panel = useRef<HTMLElement>(null);
  const picker = useRef<HTMLInputElement>(null);
  const editor = useRef<SourceEditor | null>(null);
  const [findOpen, setFindOpen] = useState(false);
  const pendingEditorAction = useRef<((instance: SourceEditor) => void) | null>(null);
  const [headings, setHeadings] = useState<MarkdownHeading[]>([]);
  const outline = useOutlineLocation(headings, preview, mode, state.current.id, state);
  const pointOutline = outline.point;
  const selectPreview = useCallback((start: number, end: number, focus = end) => {
    select(start, end);
    pointOutline('offset', focus);
  }, [select, pointOutline]);
  const dirty = baseline.inherited || content !== baseline.text || meta.name !== baseline.name;
  const accept = useCallback((draft: LibraryDraft, id = '', row?: LibraryDocument, issue = '') => {
    const target = row ? row.workspace || defaultWorkspace : scope.current;
    const external = row ? !!row.external : Boolean(draft.documentPath);
    activate(target);
    library.begin(row, target, external);
    reset(draft.content);
    const savedAt = draft.savedAt ? Date.parse(draft.savedAt) : undefined;
    setMeta({
      name: draft.fileName, path: draft.documentPath || '', id, savedAt: draft.savedAt,
      createdAt: row?.createdAt ?? savedAt ?? Date.now(), modifiedAt: row?.updatedAt ?? savedAt ?? Date.now()
    });
    setBaseline({ text: draft.baseText ?? draft.content, name: draft.baseName ?? draft.fileName, inherited: !!draft.dirty && draft.baseText === undefined });
    setDiskIssue(issue);
    if (draft.mode) setMode(draft.mode);
    setPathInput(draft.documentPath || '');
    setPathError(null);
    setCursorLine(1);
    setPathOpen(false);
    setRailChoice(null);
    if (draft.content) requestAnimationFrame(() => preview.current?.querySelector<HTMLElement>('[data-md-prose]')?.focus({ preventScroll: true }));
  }, [activate, library.begin, reset]);
  const applyDisk = useCallback((doc: DesktopMarkdownDocument, row?: LibraryDocument) => {
    if (row?.draft.dirty && !doc.dirty) {
      const same = doc.content === row.draft.baseText || doc.content === row.draft.content;
      const draft = doc.content === row.draft.content ? { ...row.draft, dirty: false, baseText: doc.content } : row.draft;
      accept(draft, doc.id, row, same ? '' : '磁盘文件已更改，草稿已保留。可另存为独立副本。');
    } else {
      accept({ fileName: doc.name, documentPath: doc.path, content: doc.content, savedAt: row?.draft.savedAt || '',
        mode: row?.draft.mode, dirty: doc.dirty, baseText: doc.dirty ? row?.draft.baseText : doc.content }, doc.id, row);
    }
    setMeta(current => ({
      ...current,
      createdAt: doc.createdAt ?? current.createdAt,
      modifiedAt: doc.modifiedAt ?? current.modifiedAt
    }));
    if (doc.path) {
      if (row ? row.external : true) void recordHistory(doc.path, doc.name).catch(() => {});
      else void forgetHistory(doc.path).catch(() => {});
    }
  }, [accept]);
  const acceptNative = useCallback(async (doc: DesktopMarkdownDocument) => {
    const match = doc.libraryKey || (doc.path && (await findLibraryPath(doc.path))?.key);
    const row = match ? await readLibrary(match) : undefined;
    applyDisk(doc, row);
    selectSurface('document');
  }, [applyDisk, selectSurface]);
  const restore = useCallback(async (row: LibraryDocument) => {
    if (desktop && row.path) {
      try { applyDisk(await desktop.reopenSaved(row.openedVia || row.path), row); }
      catch (error) { accept(row.draft, '', row, String(error)); }
    } else accept(row.draft, '', row);
  }, [accept, applyDisk, desktop]);
  const currentSnapshot = useCallback((): LibraryDraft => ({
    content, fileName: meta.name, documentPath: meta.path, savedAt: meta.savedAt, mode, dirty,
    ...(dirty ? { baseText: baseline.inherited ? undefined : baseline.text, baseName: baseline.name } : {}),
    libraryKey: library.active.current?.key,
  }), [content, meta, mode, dirty, baseline, library.active]);
  const keep = useCallback(async (deferred = false) => {
    if (library.active.current || dirty) await library.write(currentSnapshot(), deferred);
  }, [library.active, library.write, currentSnapshot, dirty]);
  useEffect(() => {
    const warn = () => message.warning('正文已保存，待办反向引用将在重新打开文档时重试');
    window.addEventListener('aih-markdown-task-index-error', warn);
    return () => window.removeEventListener('aih-markdown-task-index-error', warn);
  }, []);
  const keepRef = useRef(keep);
  keepRef.current = keep;
  useEffect(() => { void keep(true).catch(explain); }, [keep]);
  useEffect(() => {
    let live = true;
    let incoming = false;
    let stop: (() => void) | undefined;
    const version = state.current.version;
    async function startup() {
      const migrated = migrateLibrary().catch(explain);
      if (desktop) {
        const dispose = await desktop.onOpen((doc) => {
          incoming = true;
          if (live) void keepRef.current().then(() => acceptNative(doc)).catch(explain);
        }, explain, (id, destination) => {
          incoming = true;
          if (live) void taskArrival.current(id, destination).catch(explain);
        });
        if (!live) { dispose(); return; }
        stop = dispose;
        if (incoming) return;
      }
      await migrated;
      const legacy = await readDraft();
      if (!live || incoming || state.current.version !== version) return;
      const key = legacy.libraryKey && draftKey() !== 'main' ? legacy.libraryKey :
        draftKey() === 'main' ? localStorage.getItem(recentDocumentKey(scope.current)) : '';
      let row = key ? await readLibrary(key) : undefined;
      if (!row && !legacy.libraryKey && scope.current === defaultWorkspace) row = await readLibrary('legacy-' + draftKey());
      if (!row && draftKey() === 'main' && !legacy.content) {
        const first = (await listLibrary(1, '', scope.current)).rows[0];
        if (first) row = await readLibrary(first.key);
      }
      if (!live || incoming || state.current.version !== version) return;
      if (row) await restore(row);
      else if ((scope.current === defaultWorkspace || draftKey() !== 'main') && (legacy.content || legacy.savedAt || legacy.fileName !== emptyDraft.fileName)) accept(legacy);
      if (!desktop) {
        const params = new URLSearchParams(location.search);
        if (params.has('markdownTask') || params.get('markdownView') === 'tasks') {
          await taskArrival.current(params.get('markdownTask') || '', params.get('markdownWorkspace') || undefined);
          return;
        }
      }
      const linked = !desktop && new URLSearchParams(location.search).get('markdownPath')?.trim();
      if (linked) { setPathInput(linked); setLinkedPath(linked); setPathOpen(true); }
    }
    void startup().catch(explain);
    return () => { live = false; stop?.(); };
  }, [accept, acceptNative, restore, desktop, state]);
  const lastWindowState = useRef<{ title: string; protect: boolean }>();
  useEffect(() => {
    if (desktop) {
      const title = (surface === 'tasks' ? '待办清单' : (dirty ? '● ' : '') + meta.name) + ' — AIH Markdown';
      const protect = dirty && !library.durable;
      const previous = lastWindowState.current;
      if (previous?.title === title && previous.protect === protect) return;
      if (document.title !== title) document.title = title;
      lastWindowState.current = { title, protect };
      void desktop.setDirty(protect, previous?.title === title ? undefined : title).catch(explain);
    }
  }, [desktop, dirty, meta.name, library.durable, surface]);
  useEffect(() => {
    if (desktop) {
      let live = true;
      const listening = desktop.onFullscreenChange(value => { if (live) setFullscreen(value); }).catch(explain);
      return () => { live = false; void listening.then(stop => { if (typeof stop === 'function') stop(); }); };
    }
    const sync = () => setFullscreen(document.fullscreenElement === panel.current);
    document.addEventListener('fullscreenchange', sync);
    return () => document.removeEventListener('fullscreenchange', sync);
  }, [desktop]);
  useEffect(() => {
    if (!panel.current) return;
    const observer = new ResizeObserver(([entry]) => {
      setCompact(entry.contentRect.width < 940);
    });
    observer.observe(panel.current);
    return () => observer.disconnect();
  }, []);
  useEffect(() => setRailChoice(null), [compact]);
  useEffect(() => {
    if (compact && railOpen) drawerClose.current?.focus({ preventScroll: true });
  }, [compact, railOpen]);
  const closeDrawer = () => {
    setRailChoice(false);
    requestAnimationFrame(() => panel.current?.querySelector<HTMLButtonElement>('[data-md-sidebar-toggle]')?.focus({ preventScroll: true }));
  };
  useEffect(() => {
    const old = previousMode.current;
    previousMode.current = mode;
    if (old === mode || window.matchMedia('(prefers-reduced-motion: reduce)').matches) return;
    preview.current?.animate([{ opacity: .55, transform: 'translateY(5px)' }, { opacity: 1, transform: 'translateY(0)' }],
      { duration: 260, easing: 'cubic-bezier(.2,.78,.2,1)' });
  }, [mode]);
  const showPath = () => {
    setPathError(null);
    setPathOpen(true);
  };
  const canSave = desktop ? dirty || !!(library.key && !meta.path && !meta.savedAt) : dirty && !library.durable;
  const save = async (as = false, choice?: 'copy' | 'link', automatic = false) => {
    if (busy.current || (!as && !canSave) || (automatic && (!meta.id || diskIssue))) return;
    if (as && !desktop) { download(content, meta.name); return; }
    if (as && desktop && meta.id && !choice) { setAsDialog(true); return; }
    if (!as && diskIssue) { if (!automatic) message.warning(diskIssue); return; }
    busy.current = true;
    setSaving(true);
    const draft = currentSnapshot();
    const originalKey = library.active.current?.key;
    const identity = state.current.id;
    try {
      await keep();
      if (originalKey && library.active.current?.key !== originalKey) return;
      const savedAt = new Date().toISOString();
      let next = { ...meta, savedAt };
      if (desktop) {
        const doc = !as && meta.id ? await desktop.save(meta.id, draft.content) : await desktop.saveAs(meta.name, draft.content, choice || 'copy', meta.id || undefined);
        if (!doc || state.current.id !== identity) return;
        if (as && meta.path && doc.path !== meta.path && !doc.linkedPath) library.begin();
        next = { name: doc.name, path: doc.path, id: doc.id, savedAt, createdAt: doc.createdAt ?? meta.createdAt, modifiedAt: doc.modifiedAt ?? meta.modifiedAt };
        setPathInput(next.path);
        if (doc.path) {
          if (library.active.current?.external) void recordHistory(doc.path, doc.name).catch(() => {});
          else void forgetHistory(doc.path).catch(() => {});
        }
        if (doc.linkedPath) {
          if (library.active.current) await storeLibraryAlias(doc.linkedPath, library.active.current.key);
          message.success('已创建共享文件链接：' + doc.linkedPath);
        }
      }
      if (state.current.id !== identity) return;
      setMeta((current) => ({ ...next, name: current.name === draft.fileName ? next.name : current.name }));
      setBaseline({ text: draft.content, name: next.name, inherited: false });
      setDiskIssue('');
      if (!automatic) message.success(desktop ? '文件已保存' : '草稿已保存', 1);
    } catch (error) {
      if (automatic && state.current.id === identity) setDiskIssue(String(error));
      else explain(error);
    } finally { busy.current = false; setSaving(false); }
  };
  const saveRef = useRef(save);
  saveRef.current = save;
  useEffect(() => {
    if (!desktop || !meta.id || !dirty || !library.durable || saving || diskIssue || switching) return;
    const timer = window.setTimeout(() => void saveRef.current(false, undefined, true), 450);
    return () => window.clearTimeout(timer);
  }, [desktop, meta.id, dirty, content, library.durable, saving, diskIssue, switching]);
  const beforeSwitch = async () => {
    await keep();
    if (desktop && meta.id && dirty && !diskIssue) await save(false, undefined, true);
  };
  const open = async (target?: string, file?: File, trust?: FileTrustScope) => {
    if (busy.current || nativePickerOpen.current || switchingRef.current) return;
    const ticket = ++loading.current;
    setPathLoading(true);
    setPathError(null);
    try {
      await beforeSwitch();
      if (desktop) {
        nativePickerOpen.current = true;
        if (panel.current) panel.current.inert = true;
        const doc = await desktop.open(target);
        if (doc) await acceptNative(doc);
      } else {
        let draft: LibraryDraft;
        if (file) draft = { ...emptyDraft, fileName: file.name, content: await file.text() };
        else {
          if (!target) return;
          if (trust) await fsAPI.trust(target, trust);
          const result = await fsAPI.read(target);
          const path = result.path || target;
          draft = { ...emptyDraft, fileName: path.split(/[\\/]/).pop() || emptyDraft.fileName, documentPath: path, content: result.content };
        }
        if (ticket === loading.current) {
          const match = draft.documentPath && await findLibraryPath(draft.documentPath);
          const row = match ? await readLibrary(match.key) : undefined;
          if (ticket === loading.current) {
            accept(row?.draft.dirty ? row.draft : draft, '', row);
            selectSurface('document');
            if (draft.documentPath && !row) void recordHistory(draft.documentPath, draft.fileName).catch(() => {});
          }
        }
      }
    } catch (error) {
      if (ticket !== loading.current) return;
      if (target) setPathError(typeof error === 'string' ? { code: 'file_request_failed', message: error } : parseFileRequestError(error));
      else explain(error);
    } finally {
      if (desktop) {
        nativePickerOpen.current = false;
        if (panel.current) panel.current.inert = false;
      }
      if (ticket === loading.current) setPathLoading(false);
    }
  };
  const openHistoryPath = async (path: string) => {
    if (!desktop) { void open(path); return; }
    try {
      const doc = await desktop.reopenSaved(path);
      const match = await findLibraryPath(path);
      applyDisk(doc, match ? await readLibrary(match.key) : undefined);
      selectSurface('document');
    } catch {
      void open(path);
    }
  };
  const openRef = useRef(open);
  openRef.current = open;
  useEffect(() => {
    if (!linkedPath) return;
    setLinkedPath('');
    void openRef.current(linkedPath);
  }, [linkedPath]);
  const switchDocument = async (prepare: () => Promise<void>) => {
    if (busy.current || nativePickerOpen.current || switchingRef.current) return;
    switchingRef.current = true;
    setSwitching(true);
    try { await beforeSwitch(); await prepare(); }
    catch (error) { explain(error); }
    finally { switchingRef.current = false; setSwitching(false); }
  };
  const newDoc = (template?: { fileName: string; content: string }) => switchDocument(async () => {
    loading.current++;
    setPathLoading(false);
    const draft = template ? { ...emptyDraft, ...template, dirty: true, baseText: '' } : await createLibraryDraft();
    accept(draft);
    selectSurface('document');
    await library.write(draft);
  });
  const removeDocument = (key: string) => {
    void (async () => {
      const row = await readLibrary(key);
      if (!row) return;
      Modal.confirm({
        title: '从文档库移除',
        content: `「${row.name}」将从文档库移除，磁盘文件不会被删除。`,
        okText: '移除',
        okButtonProps: { danger: true },
        cancelText: '取消',
        onOk: async () => {
          if (key === library.active.current?.key) await newDoc();
          await deleteLibrary(key);
        }
      });
    })();
  };
  const selectDocument = (key: string) => {
    if (key === library.active.current?.key) { selectSurface('document'); return; }
    void switchDocument(async () => {
      const row = await readLibrary(key);
      if (row) { await restore(row); selectSurface('document'); }
      else throw new Error('文档已从当前资料库移除');
    });
  };
  const switchWorkspace = async (id: string, moving = false) => {
    if (id === scope.current) return;
    await switchDocument(async () => {
      const current = library.active.current;
      if (moving && current) await moveLibraryDocument(current.key, id);
      const key = moving ? current?.key : localStorage.getItem(recentDocumentKey(id));
      let row = key ? await readLibrary(key) : undefined;
      if (!row || (row.workspace || defaultWorkspace) !== id) {
        const first = (await listLibrary(1, '', id)).rows[0];
        row = first ? await readLibrary(first.key) : undefined;
      }
      activate(id); setSelectedTask(''); setIntent(undefined);
      if (row) await restore(row);
      else {
        accept({ ...emptyDraft, mode: 'preview' });
        library.clear();
      }
      if (!desktop) rememberTaskWorkspace(id);
    });
  };
  const ensureDocument = async () => {
    const session = library.active.current ?? library.begin();
    await library.write(currentSnapshot());
    if (session !== library.active.current) throw new Error('当前文档已切换，请重新选择');
    return session.key;
  };
  const openTask = async (id: string, destination?: string, promote = false, documentKey?: string) => {
    const task = id ? await readTask(id) : undefined;
    if (id && !task) throw new Error('当前资料库找不到这项待办，请在创建它的设备和应用中打开');
    const target = task?.workspace || destination || scope.current;
    if (target !== scope.current) await switchWorkspace(target);
    if (scope.current !== target) return;
    if (!library.active.current && !dirty) {
      const recent = localStorage.getItem(recentDocumentKey(target));
      const previous = recent ? await readLibrary(recent) : undefined;
      if (scope.current !== target) return;
      if (previous && !library.active.current && (previous.workspace || defaultWorkspace) === target) await restore(previous);
    }
    setSelectedTask(id);
    if (!desktop) rememberTaskLocation(id, target);
    setIntent(promote ? { taskId: id, nonce: Date.now(), documentKey } : undefined);
    selectSurface('tasks');
  };
  taskArrival.current = openTask;
  const followTask = useCallback((id: string) => { void taskArrival.current(id).catch(explain); }, []);
  const browse = () => { if (desktop) void open(); else picker.current?.click(); };
  const newWindow = () => {
    if (surface === 'tasks') {
      void openTaskWindow(selectedTask, workspace).catch(explain);
      return;
    }
    const session = library.active.current ?? library.begin();
    const draft = { ...currentSnapshot(), libraryKey: session.key };
    const ready = library.write(draft);
    const next = desktop ? ready.then(() => desktop.newWindow({ name: meta.name, content, id: meta.id || undefined, dirty, libraryKey: session.key })) : openDraftWindow(draft, ready);
    void next.catch(explain);
  };
  const commands = { new: newDoc, open: browse, path: showPath, save: () => surface === 'document' && void save(), 'save-as': () => surface === 'document' && void save(true), 'new-window': newWindow };
  const fileCommands = useRef(commands);
  fileCommands.current = commands;
  useEffect(() => {
    if (!desktop) return;
    let live = true;
    let stop: (() => void) | undefined;
    void desktop.onFileCommand((command) => {
      if (live && !nativePickerOpen.current && !document.querySelector('dialog[open]')) fileCommands.current[command]();
    }).then((dispose) => { if (live) stop = dispose; else dispose(); }).catch(explain);
    return () => { live = false; stop?.(); };
  }, [desktop]);
  const toggleFullscreen = async () => {
    try {
      if (desktop) setFullscreen(await desktop.toggleFullscreen());
      else if (document.fullscreenElement) await document.exitFullscreen();
      else await panel.current?.requestFullscreen();
    } catch (error) { explain(error); }
  };
  const capture = (from?: number, to?: number, focusImage = false) => {
    const current = state.current;
    const { id, version } = current;
    const selection = focusImage && from === undefined ? document.getSelection() : null;
    const host = preview.current?.querySelector<HTMLElement>('[data-md-prose]');
    const range = selection?.rangeCount && host ? previewRange(host, current.text, selection.getRangeAt(0)) : undefined;
    const start = from ?? range?.first.offset ?? current.start;
    const end = to ?? range?.last.offset ?? current.end;
    return (text: string) => {
      const s = state.current;
      if (s.id !== id || s.version !== version) { message.warning('文档已更改，请重新选择插入位置'); return false; }
      if (focusImage) pastedImage.current = { id, version: version + 1, end: start + text.length };
      change(s.text.slice(0, start) + text + s.text.slice(end));
      select(start + text.length, start + text.length);
      return true;
    };
  };
  useLayoutEffect(() => {
    const pending = pastedImage.current;
    const root = preview.current;
    if (!pending || !root) return;
    if (state.current.id !== pending.id || state.current.version !== pending.version) { pastedImage.current = undefined; return; }
    const focus = () => {
      const image = root.querySelector<HTMLElement>('[data-md-image-end="' + pending.end + '"]');
      if (!image) return false;
      pastedImage.current = undefined;
      if (document.activeElement === document.body || root.contains(document.activeElement)) focusAfterPreviewImage(image);
      return true;
    };
    if (focus()) return;
    const observer = new MutationObserver(() => { if (focus()) observer.disconnect(); });
    observer.observe(root, { childList: true, subtree: true });
    return () => observer.disconnect();
  }, [content, state]);
  const withSourceEditor = (act: (instance: SourceEditor) => void) => {
    if (editor.current && mode !== 'preview') act(editor.current);
    else { pendingEditorAction.current = act; setMode('split'); }
  };
  const find = (replace = false) => withSourceEditor(instance => instance.find(replace));
  const goToHeading = (heading: MarkdownHeading) => {
    outline.jump(heading);
    select(heading.offset, heading.offset);
    setCursorLine(heading.line);
    if (mode !== 'preview') withSourceEditor(instance => instance.goToLine(heading.line));
  };
  const keyboard = useRef<(event: KeyboardEvent) => void>(() => {});
  keyboard.current = (event) => {
    if (event.defaultPrevented || event.isComposing) return;
    if (event.key === 'Escape' && compact && railOpen && !document.querySelector('dialog[open]')) {
      closeDrawer();
      return;
    }
    if (nativePickerOpen.current || event.ctrlKey === event.metaKey || event.altKey || document.querySelector('dialog[open]')) return;
    const key = event.key.toLowerCase();
    if (event.shiftKey && !['s', 'o', 'n', 'z'].includes(key)) return;
    if (surface === 'tasks' && !['o', 'n', 'k'].includes(key)) return;
    const target = event.target as Element | null;
    if (target?.closest('.find-widget') && !['s', 'f', 'h'].includes(key)) return;
    if (['z','y','f','h','b','i'].includes(key) && target?.closest('input,textarea,select') && !target.closest('.monaco-editor,[data-source-start]')) return;
    switch (key) {
      case 's': void save(event.shiftKey); break;
      case 'k': showPath(); break;
      case 'o': if (event.shiftKey) showPath(); else browse(); break;
      case 'n': if (event.shiftKey) newWindow(); else newDoc(); break;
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
  const nativeAsset = useCallback((src: string) => desktop!.asset(meta.id, src), [desktop, meta.id]);
  const project = useMemo(sourceProjector, []);
  const sourceView = useMemo(() => project(content), [project, content]);
  const lineCount = useMemo(() => content.split(/\r\n?|\n/).length, [content]);
  useEffect(() => {
    if (content || mode !== 'preview' || surface !== 'document') return;
    const frame = requestAnimationFrame(() => {
      if (document.activeElement === document.body || document.activeElement === preview.current) {
        preview.current?.querySelector<HTMLElement>('[data-md-prose]')?.focus({ preventScroll: true });
      }
    });
    return () => cancelAnimationFrame(frame);
  }, [content, mode, surface]);
  const name = meta.name || emptyDraft.fileName;
  const parent = meta.path.split(/[\\/]/).slice(0, -1).filter(Boolean).slice(-2).join(' / ');
  const status = diskIssue ? '磁盘文件待处理' : saving ? '正在保存' : dirty && !library.durable ? '正在保存草稿'
    : dirty && meta.id ? '等待写入文件' : meta.id ? '文件已保存' : library.durable ? '已存文档库' : '草稿';
  const selectedSource = content.slice(selection.start, selection.end);
  const selectedText = /data:image\/[^;]+;base64,/i.test(selectedSource) ? '' : selectedSource;
  const token = /(?:^|\s)@([^\s@[\]()]{0,48})$/u.exec(content.slice(Math.max(0, selection.end - 51), selection.end));
  const mention = token && (selection.start === selection.end || selectedText === '@' + token[1])
    ? { query: token[1], start: selection.end - token[1].length - 1, end: selection.end } : undefined;
  const { Frame } = layout;
  const sidebarToggle = <SidebarToggle open={railOpen} toggle={() => setRailChoice(!railOpen)} />;
  const appNavigation = layout.appearance === 'app' && <>{sidebarToggle}{!railOpen && <MarkdownSurfaceSwitch compact value={surface} select={selectSurface} />}</>;
  return <section ref={panel} className={[styles.panel, layout.className].filter(Boolean).join(' ')} aria-label="Markdown 编辑器" data-rail={railOpen || undefined}
    data-compact={compact || undefined} data-desktop={desktop ? 'true' : undefined}>
    <Frame railOpen={railOpen} compact={compact} closeDrawer={closeDrawer} drawerClose={drawerClose} sidebarToggle={sidebarToggle}
      workspace={<MarkdownWorkspacePicker active={workspace} disabled={switching || saving} documentName={surface === 'document' && library.key ? meta.name : undefined}
        select={switchWorkspace} move={id => switchWorkspace(id, true)} />}
      surfaces={<MarkdownSurfaceSwitch value={surface} select={selectSurface} />}
      library={<>
        <MarkdownDocumentLibrary key={workspace} workspace={workspace} active={library.key} activePath={meta.path} create={() => void newDoc()} open={browse}
          select={selectDocument} openPath={(path) => void openHistoryPath(path)} remove={removeDocument} busy={switching || saving} />
        {surface === 'document' && <MarkdownExamples create={newDoc} />}
        {releaseControl && <div className={styles.about}>{releaseControl}</div>}
      </>}>
        {surface === 'tasks' && <div className={styles.view}>
          <header className={styles.taskBar} data-tauri-drag-region="">
            {appNavigation}
            <span className={styles.taskCrumb}><CheckSquareOutlined />工作区待办</span>
            <div className={styles.fileActions}>
              <IconButton label="新窗口打开待办" onClick={newWindow}><ExportOutlined /></IconButton>
              <IconButton label={fullscreen ? '退出全屏' : '全屏待办'} onClick={() => void toggleFullscreen()}>
                {fullscreen ? <FullscreenExitOutlined /> : <FullscreenOutlined />}</IconButton>
            </div>
          </header>
          <MarkdownTaskList workspace={workspace} selectedTaskId={selectedTask} onSelectTask={id => { setSelectedTask(id); setIntent(undefined); if (!desktop) rememberTaskLocation(id, workspace); }}
            onOpenDocument={selectDocument} sync={taskSync} requirementIntent={intent} />
        </div>}
        <div className={styles.view} hidden={surface !== 'document'}>
        <header className={styles.appBar} data-tauri-drag-region="">
          {appNavigation}
          <span className={styles.fileGlyph} aria-hidden="true"><FileMarkdownOutlined /></span>
          <div className={styles.fileInfo}>
            <label className={styles.fileTitle}>
              <input aria-label="文件名" title={meta.path || name} readOnly={switching || pathLoading || !!(desktop && meta.id)} value={meta.name}
                onChange={(event) => setMeta({ ...meta, name: event.target.value })} />
            </label>
            <span className={styles.location} title={meta.path || undefined}>
              <span className={styles.locationPath}><FolderOutlined />{parent || (desktop ? '本机文档' : '浏览器草稿')}</span>
              <SmartTime value={meta.createdAt} label="创建" />
            </span>
          </div>
          <div className={styles.fileActions}>
            {!railOpen && <IconButton label="打开 Markdown 文件" onClick={browse}><FolderOpenOutlined /></IconButton>}
            <button type="button" className={styles.save} disabled={saving || switching || !canSave} aria-label={desktop ? '保存文件' : '保存草稿'} title={'保存 (' + commandKey + ' S)'}
              onClick={() => void save()}>{saving ? <LoadingOutlined /> : <SaveOutlined />}<span>保存</span></button>
            {desktop && <IconButton label="另存为" onClick={() => void save(true)}><CopyOutlined /></IconButton>}
            <span className={styles.rule} />
            <MarkdownExport name={name} source={content} id={meta.id} path={meta.path} desktop={desktop} />
            <IconButton label="新窗口打开" onClick={newWindow}><ExportOutlined /></IconButton>
            <IconButton label={fullscreen ? '退出全屏' : '全屏编辑'} onClick={() => void toggleFullscreen()}>
              {fullscreen ? <FullscreenExitOutlined /> : <FullscreenOutlined />}</IconButton>
          </div>
        </header>
        <div className={styles.editBar} data-md-editbar="">
          <FormattingBar insert={(prefix, placeholder, suffix) => capture()(prefix + (content.slice(selection.start, selection.end) || placeholder) + suffix)}
            undo={() => step(false)} redo={() => step(true)} canUndo={!!state.current.past.length} canRedo={!!state.current.future.length} findOpen={findOpen} find={() => findOpen ? editor.current?.closeFind() : find()} />
          <MarkdownTaskReferences documentKey={library.key} workspace={workspace} tasks={taskSync.tasks} selectedText={selectedText}
            ensureDocument={ensureDocument} capture={capture} onOpenTask={(id, promote, key) => void openTask(id, undefined, promote, key).catch(explain)} />
          <ModeSwitch mode={mode} setMode={setMode} />
        </div>
        {surface === 'document' && <MarkdownTools region={panel} documentPath={meta.path} selectedText={selectedText} mention={mention} capture={capture}
          sourceAt={(x, y) => editor.current?.offsetAt(x, y)}
          services={services} launcher={launcher} readPath={desktop?.clipboardPath}
          openPath={path => { setPathInput(path); setPathOpen(true); void open(path); }} />}
        <div className={styles.documentBody}>
          <div className={styles.workspace} data-md-workspace="" data-mode={mode} style={{
            '--md-source-share': share + 'fr', '--md-preview-share': (100 - share) + 'fr',
          } as CSSProperties}>
            {mode !== 'preview' && <div className={styles.sourcePane}
              onWheelCapture={() => outline.beginScroll('source')} onTouchMoveCapture={() => outline.beginScroll('source')}
              onPointerDownCapture={e => { if ((e.target as Element).closest('.scrollbar')) outline.beginScroll('source'); }}>
              <div className={styles.paneHeading}><span><CodeOutlined />Markdown 源码</span></div>
              <div className={styles.editorFrame}><Suspense fallback={<span className={styles.editorLoading}>正在打开源码…</span>}><MarkdownSourceEditor hud={layout.appearance === 'hud'} findVisibility={setFindOpen} content={content} project={project} change={change} select={select} cursor={line => { setCursorLine(line); pointOutline('line', line); }} scroll={outline.sourceScroll} selection={() => state.current} undo={redo => { step(redo); return state.current.text; }} ready={(instance) => {
                editor.current = instance;
                if (!instance) return;
                if (pendingEditorAction.current) { pendingEditorAction.current(instance); pendingEditorAction.current = null; }
                else instance.restore();
              }} /></Suspense></div>
            </div>}
            {mode !== 'preview' && <SplitHandle share={share} resize={setShare} />}
            <div className={styles.previewPane}>
              {mode !== 'preview' && <div className={styles.paneHeading}>
                <span><EditOutlined />{mode === 'editor' ? '局部渲染' : '实时预览'}</span><small>点击正文编辑</small>
              </div>}
              <div ref={preview} className={styles.previewSurface} tabIndex={-1}
                onWheelCapture={() => outline.beginScroll('preview')} onTouchMoveCapture={() => outline.beginScroll('preview')}
                onPointerDownCapture={e => {
                  const field = (e.target as Element).closest<HTMLElement>('[data-source-start], [data-md-block-start]');
                  if (field) pointOutline('offset', Number(field.dataset.sourceStart ?? field.dataset.mdBlockStart));
                  else if (e.target === e.currentTarget) outline.beginScroll('preview');
                }}
                onClick={e => {
                  if (!content && !(e.target as Element).closest('button,a,input,textarea,[contenteditable]')) {
                    preview.current?.querySelector<HTMLElement>('[data-md-prose]')?.focus();
                  }
                }}>
                <OpenTaskContext.Provider value={followTask}><InlineTasksContext.Provider value={taskSync.tasksById}><EditableMarkdown key={state.current.id} source={content} onChange={change} onHistory={step} cursorLine={mode === 'editor' ? cursorLine : undefined}
                  onSelectRange={selectPreview} onOutline={setHeadings} documentPath={meta.path}
                  resolveImage={desktop && meta.id ? nativeImage : undefined}
                  resolveAsset={desktop && meta.id ? nativeAsset : undefined} /></InlineTasksContext.Provider></OpenTaskContext.Provider>
                {layout.appearance === 'hud' && surface === 'document' && mode === 'preview' && !content.trim() && (
                  <MarkdownStudioWelcome
                    busy={switching || saving}
                    onPickTemplate={newDoc}
                    onBrowse={browse}
                    onOpenSplit={() => setMode('split')}
                  />
                )}
              </div>
            </div>
          </div>
          {outline.current && <MarkdownOutlineAnchor key={state.current.id} headings={headings} current={outline.current} go={goToHeading} />}
        </div>
        <footer className={styles.statusBar} data-md-statusbar="">
          <span className={styles.status} data-dirty={dirty && (!!meta.id || !library.durable) || undefined} title={diskIssue || (meta.savedAt ? new Date(meta.savedAt).toLocaleString() : undefined)}>
            {dirty ? <i /> : <CheckCircleOutlined />}{status}</span>
          <SmartTime value={meta.modifiedAt ?? (meta.savedAt ? Date.parse(meta.savedAt) : undefined)} label="修改" />
          {diskIssue && <small role="status">{diskIssue}</small>}
          {taskSync.notice && <span role="status" className={styles.syncNotice} title={taskSync.notice}>{taskSync.notice}</span>}
          <span className={styles.statusType}><FileMarkdownOutlined />Markdown</span>
          <span className={styles.metrics}><MenuOutlined /><AnimatedValue>{lineCount}</AnimatedValue> 行<span className={styles.dot}>·</span><AnimatedValue>{(sourceView.text.length - sourceView.images.length).toLocaleString()}</AnimatedValue> 字符
            {(sourceView.text.length - sourceView.images.length) > 0 && <><span className={styles.dot}>·</span>~{Math.max(1, Math.ceil((sourceView.text.length - sourceView.images.length) / 360))} 分钟阅读</>}
            {sourceView.images.length > 0 && <><span className={styles.dot}>·</span>{sourceView.images.length} 张内嵌图</>}</span>
        </footer>
        </div>
    </Frame>
    {asDialog && <MarkdownSaveAsDialog close={() => setAsDialog(false)} choose={(choice) => { setAsDialog(false); void save(true, choice); }} />}
    {pathOpen && <PathDialog readClipboard={desktop?.clipboardPath || browserClipboardPath} value={pathInput} onChange={(value) => { setPathInput(value); setPathError(null); }}
      loading={pathLoading} error={pathError} close={() => {
        if (!desktop) { loading.current++; setPathLoading(false); }
        setPathOpen(false);
      }} open={(scope) => void open(markdownClipboardPath(pathInput) || pathInput.trim(), undefined, scope)} />}
    <input ref={picker} type="file" accept=".md,.markdown,.mdown,.mkd,text/markdown,text/plain" hidden aria-label="选择 Markdown 文件" onChange={(event) => {
      const file = event.target.files?.[0]; event.target.value = ''; if (file) void open(undefined, file);
    }} />
  </section>;
}
