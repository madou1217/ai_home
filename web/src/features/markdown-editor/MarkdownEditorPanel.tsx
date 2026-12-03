import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import Editor, { loader, type OnMount } from '@monaco-editor/react';
import * as monaco from 'monaco-editor/editor/editor.api';
import {
  DownloadOutlined,
  ExportOutlined,
  FileAddOutlined,
  FolderOpenOutlined,
  FullscreenExitOutlined,
  FullscreenOutlined,
  SaveOutlined
} from '@ant-design/icons';
import { Button, Segmented, Space, message } from 'antd';
import MessageMarkdown from '@/components/chat/MessageMarkdown';
import MermaidBlock from '@/components/chat/MermaidBlock';
import PageHeaderActions from '@/components/ui/PageHeaderActions';
import { fsAPI, parseFileRequestError } from '@/services/api';
import type { FileRequestError, FileTrustScope } from '@/services/api';
import styles from './MarkdownEditorPanel.module.css';

loader.config({ monaco });

type EditorMode = 'preview' | 'split' | 'editor';

interface MarkdownBlock {
  start: number;
  end: number;
  text: string;
  fenced: boolean;
  language?: string;
}

interface LocalPreviewSlice {
  content: string;
  startLine: number;
  endLine: number;
}

interface DraftRecord {
  content: string;
  fileName: string;
  savedAt: string;
}

const STORAGE_KEY = 'aih.markdown-editor.draft.v1';
const DEFAULT_FILE_NAME = 'untitled.md';

function fileNameFromPath(filePath: string): string {
  return filePath.trim().split(/[\\/]/).pop() || DEFAULT_FILE_NAME;
}

function projectPathFromFilePath(filePath: string): string | undefined {
  const normalized = filePath.trim().replace(/\\/g, '/');
  if (!normalized.startsWith('/') && !/^[A-Za-z]:\//.test(normalized)) return undefined;
  const separator = normalized.lastIndexOf('/');
  return separator > 0 ? normalized.slice(0, separator) : undefined;
}

function readDraft(): DraftRecord {
  if (typeof window === 'undefined') {
    return { content: '', fileName: DEFAULT_FILE_NAME, savedAt: '' };
  }
  try {
    const raw = window.localStorage.getItem(STORAGE_KEY);
    if (!raw) return { content: '', fileName: DEFAULT_FILE_NAME, savedAt: '' };
    const parsed = JSON.parse(raw) as Partial<DraftRecord>;
    return {
      content: typeof parsed.content === 'string' ? parsed.content : '',
      fileName: typeof parsed.fileName === 'string' && parsed.fileName.trim() ? parsed.fileName : DEFAULT_FILE_NAME,
      savedAt: typeof parsed.savedAt === 'string' ? parsed.savedAt : ''
    };
  } catch {
    return { content: '', fileName: DEFAULT_FILE_NAME, savedAt: '' };
  }
}

function splitMarkdownBlocks(source: string): MarkdownBlock[] {
  const lines = source.split(/\r?\n/);
  const blocks: MarkdownBlock[] = [];
  let segmentStart = 0;

  const pushText = (start: number, end: number) => {
    while (start < end && lines[start].trim() === '') start += 1;
    while (end > start && lines[end - 1].trim() === '') end -= 1;
    if (start >= end) return;
    blocks.push({ start, end: end - 1, text: lines.slice(start, end).join('\n'), fenced: false });
  };

  let cursor = 0;
  while (cursor < lines.length) {
    const fence = lines[cursor].match(/^\s*(`{3,}|~{3,})(?:\s*([^\s]+)(?:\s+.*)?)?\s*$/);
    if (!fence) {
      cursor += 1;
      continue;
    }

    pushText(segmentStart, cursor);
    const marker = fence[1][0];
    const markerLength = fence[1].length;
    let end = cursor + 1;
    while (end < lines.length && !new RegExp(`^\\s*${marker}{${markerLength},}\\s*$`).test(lines[end])) {
      end += 1;
    }
    if (end < lines.length) end += 1;
    blocks.push({
      start: cursor,
      end: end - 1,
      text: lines.slice(cursor, end).join('\n'),
      fenced: true,
      language: (fence[2] || '').toLowerCase()
    });
    cursor = end;
    segmentStart = cursor;
  }

  pushText(segmentStart, lines.length);
  return blocks;
}

function extractFenceCode(block: MarkdownBlock): string {
  const lines = block.text.split(/\r?\n/);
  if (lines.length < 2) return block.text;
  const lastIndex = lines.length - 1;
  const hasClosingFence = /^\s*(`{3,}|~{3,})\s*$/.test(lines[lastIndex] || '');
  return lines.slice(1, hasClosingFence ? lastIndex : lines.length).join('\n');
}

function findFenceAtLine(lines: string[], target: number): { start: number; end: number } | null {
  let start = -1;
  let marker = '';
  let markerLength = 0;
  for (let index = 0; index < lines.length; index += 1) {
    const line = lines[index];
    if (start < 0) {
      const opening = line.match(/^\s*(`{3,}|~{3,})/);
      if (opening) {
        start = index;
        marker = opening[1][0];
        markerLength = opening[1].length;
      }
      continue;
    }
    if (new RegExp(`^\\s*${marker}{${markerLength},}\\s*$`).test(line)) {
      if (target >= start && target <= index) return { start, end: index };
      start = -1;
      marker = '';
      markerLength = 0;
    }
  }
  return start >= 0 && target >= start ? { start, end: lines.length - 1 } : null;
}

function resolveLocalPreview(source: string, lineNumber: number): LocalPreviewSlice {
  const lines = source.split(/\r?\n/);
  if (lines.length === 0) return { content: '', startLine: 1, endLine: 1 };
  const target = Math.min(Math.max(lineNumber - 1, 0), lines.length - 1);
  const fence = findFenceAtLine(lines, target);
  if (fence) {
    const start = Math.max(0, fence.start - 2);
    const end = Math.min(lines.length, fence.end + 3);
    return { content: lines.slice(start, end).join('\n'), startLine: start + 1, endLine: end };
  }
  const start = Math.max(0, target - 2);
  const end = Math.min(lines.length, target + 3);
  return { content: lines.slice(start, end).join('\n'), startLine: start + 1, endLine: end };
}

function inlineMarkdown(node: Node): string {
  if (node.nodeType === Node.TEXT_NODE) return node.textContent || '';
  if (!(node instanceof HTMLElement)) return '';
  const children = Array.from(node.childNodes).map(inlineMarkdown).join('');
  switch (node.tagName.toLowerCase()) {
    case 'strong':
    case 'b':
      return `**${children}**`;
    case 'em':
    case 'i':
      return `*${children}*`;
    case 'del':
    case 's':
      return `~~${children}~~`;
    case 'code':
      return `\`${children}\``;
    case 'a':
      return `[${children}](${node.getAttribute('href') || ''})`;
    case 'img':
      return `![${node.getAttribute('alt') || ''}](${node.getAttribute('src') || ''})`;
    case 'br':
      return '\n';
    default:
      return children;
  }
}

function blockMarkdown(node: Node): string {
  if (!(node instanceof HTMLElement)) return inlineMarkdown(node);
  const tag = node.tagName.toLowerCase();
  const children = Array.from(node.childNodes);
  if (/^h[1-6]$/.test(tag)) return `${'#'.repeat(Number(tag[1]))} ${inlineMarkdown(node)}`;
  if (tag === 'p') return inlineMarkdown(node);
  if (tag === 'blockquote') {
    return Array.from(node.children).map((child) => `> ${blockMarkdown(child)}`).join('\n');
  }
  if (tag === 'ul' || tag === 'ol') {
    return Array.from(node.children).map((child, index) => {
      const marker = tag === 'ul' ? '-' : `${index + 1}.`;
      return `${marker} ${inlineMarkdown(child)}`;
    }).join('\n');
  }
  if (tag === 'table') {
    const rows = Array.from(node.querySelectorAll('tr')).map((row) => (
      `| ${Array.from(row.children).map((cell) => inlineMarkdown(cell)).join(' | ')} |`
    ));
    if (rows.length > 0) {
      const headerCells = node.querySelector('tr')?.children.length || 1;
      rows.splice(1, 0, `| ${Array.from({ length: headerCells }, () => '---').join(' | ')} |`);
    }
    return rows.join('\n');
  }
  if (tag === 'pre') {
    const code = node.querySelector('code');
    const language = code?.className.match(/language-([^\s]+)/)?.[1] || '';
    const fence = code?.textContent?.includes('```') ? '````' : '```';
    return `${fence}${language}\n${code?.textContent || node.textContent || ''}\n${fence}`;
  }
  if (tag === 'li') return inlineMarkdown(node);
  return children.map(blockMarkdown).filter(Boolean).join('\n\n') || inlineMarkdown(node);
}

function serializePreviewBlock(root: HTMLElement): string {
  return Array.from(root.children).map(blockMarkdown).filter(Boolean).join('\n\n').trim();
}

function updateBlock(source: string, blocks: MarkdownBlock[], index: number, nextBlock: string): string {
  const lines = source.split(/\r?\n/);
  const block = blocks[index];
  if (!block) return source;
  lines.splice(block.start, block.end - block.start + 1, ...(nextBlock ? nextBlock.split('\n') : []));
  return lines.join('\n');
}

function EditablePreviewDocument({
  source,
  onChange
}: {
  source: string;
  onChange: (next: string) => void;
}) {
  const blocks = useMemo(() => splitMarkdownBlocks(source), [source]);
  if (blocks.length === 0) {
    return (
      <div
        className={styles.emptyPreview}
        contentEditable
        suppressContentEditableWarning
        data-placeholder="预览区可直接编辑。点击这里开始输入 Markdown 文本。"
        onInput={(event) => onChange(event.currentTarget.textContent || '')}
        aria-label="可编辑 Markdown 预览"
      />
    );
  }
  return (
    <div className={styles.previewDocument} aria-label="可编辑 Markdown 预览">
      {blocks.map((block, index) => {
        if (block.fenced) {
          const code = extractFenceCode(block);
          if (block.language === 'mermaid') {
            return (
              <section key={`${block.start}-${block.end}`} className={styles.previewBlock}>
                <MermaidBlock code={code} />
                <label className={styles.sourceLabel}>
                  流程图源码
                  <textarea
                    className={styles.fenceEditor}
                    value={block.text}
                    onChange={(event) => onChange(updateBlock(source, blocks, index, event.target.value))}
                    spellCheck={false}
                    aria-label="流程图源码编辑器"
                  />
                </label>
              </section>
            );
          }
          return (
            <section key={`${block.start}-${block.end}`} className={styles.previewBlock}>
              <label className={styles.sourceLabel}>
                {block.language || '代码'}
                <textarea
                  className={styles.fenceEditor}
                  value={block.text}
                  onChange={(event) => onChange(updateBlock(source, blocks, index, event.target.value))}
                  spellCheck={false}
                  aria-label={`${block.language || '代码'}代码块编辑器`}
                />
              </label>
            </section>
          );
        }
        return (
          <section
            key={`${block.start}-${block.end}`}
            className={styles.editablePreviewBlock}
            contentEditable
            suppressContentEditableWarning
            onBlur={(event) => {
              if (event.currentTarget.contains(event.relatedTarget as Node | null)) return;
              const next = serializePreviewBlock(event.currentTarget);
              onChange(updateBlock(source, blocks, index, next));
            }}
            aria-label={`Markdown 文本块，第 ${block.start + 1} 到 ${block.end + 1} 行`}
          >
            <MessageMarkdown value={block.text} forceMarkdown />
          </section>
        );
      })}
    </div>
  );
}

function MarkdownPreview({ source, local = false, cursorLine = 1 }: { source: string; local?: boolean; cursorLine?: number }) {
  const slice = useMemo(() => (local ? resolveLocalPreview(source, cursorLine) : null), [cursorLine, local, source]);
  const value = slice?.content ?? source;
  if (!value.trim()) return <div className={styles.emptyPreview}>渲染结果会显示在这里。</div>;
  return (
    <div className={styles.previewDocument} aria-label={local ? '当前编辑区块的局部渲染预览' : 'Markdown 实时预览'}>
      {local ? (
        <div className={styles.localRange}>局部渲染 · 第 {slice?.startLine}–{slice?.endLine} 行</div>
      ) : null}
      <MessageMarkdown value={value} forceMarkdown />
    </div>
  );
}

function ModeLabel({ mode }: { mode: EditorMode }) {
  if (mode === 'preview') return <span>所见即所得</span>;
  if (mode === 'split') return <span>编辑 + 实时预览</span>;
  return <span>编辑 + 局部渲染</span>;
}

export default function MarkdownEditorPanel() {
  const initialDraft = useMemo(readDraft, []);
  const [content, setContent] = useState(initialDraft.content);
  const [fileName, setFileName] = useState(initialDraft.fileName);
  const [lastSavedAt, setLastSavedAt] = useState(initialDraft.savedAt);
  const [dirty, setDirty] = useState(false);
  const [mode, setMode] = useState<EditorMode>('split');
  const [cursorLine, setCursorLine] = useState(1);
  const [pathInput, setPathInput] = useState('');
  const [pathLoading, setPathLoading] = useState(false);
  const [pathError, setPathError] = useState<FileRequestError | null>(null);
  const [pathTrusting, setPathTrusting] = useState<FileTrustScope | null>(null);
  const [isFullscreen, setIsFullscreen] = useState(false);
  const panelRef = useRef<HTMLElement>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);
  const saveRef = useRef<() => void>(() => {});

  const changeContent = useCallback((next: string) => {
    setContent(next);
    setDirty(true);
  }, []);

  const saveDraft = useCallback(() => {
    const savedAt = new Date().toISOString();
    try {
      window.localStorage.setItem(STORAGE_KEY, JSON.stringify({ content, fileName, savedAt } satisfies DraftRecord));
      setLastSavedAt(savedAt);
      setDirty(false);
      message.success('Markdown 草稿已保存', 1);
    } catch {
      message.error('本地草稿保存失败');
    }
  }, [content, fileName]);

  useEffect(() => {
    saveRef.current = saveDraft;
  }, [saveDraft]);

  useEffect(() => {
    const handleFullscreenChange = () => {
      setIsFullscreen(document.fullscreenElement === panelRef.current);
    };
    document.addEventListener('fullscreenchange', handleFullscreenChange);
    return () => document.removeEventListener('fullscreenchange', handleFullscreenChange);
  }, []);

  const handleMount: OnMount = (editor, monacoInstance) => {
    editor.addCommand(monacoInstance.KeyMod.CtrlCmd | monacoInstance.KeyCode.KeyS, () => saveRef.current());
    editor.onDidChangeCursorPosition((event) => setCursorLine(event.position.lineNumber));
    setCursorLine(editor.getPosition()?.lineNumber || 1);
  };

  const createNew = () => {
    setContent('');
    setFileName(DEFAULT_FILE_NAME);
    setDirty(true);
  };

  const openFile = (file: File) => {
    const reader = new FileReader();
    reader.onload = () => {
      setContent(String(reader.result || ''));
      setFileName(file.name || DEFAULT_FILE_NAME);
      setDirty(true);
      message.success(`已打开 ${file.name}`, 1);
    };
    reader.onerror = () => message.error('文件读取失败');
    reader.readAsText(file);
  };

  const openPath = async () => {
    const target = pathInput.trim();
    if (!target) {
      message.warning('请先粘贴文件绝对路径');
      return;
    }
    setPathLoading(true);
    setPathError(null);
    try {
      const result = await fsAPI.read(target, projectPathFromFilePath(target));
      setContent(result.content);
      setFileName(fileNameFromPath(result.path || target));
      setPathInput(result.path || target);
      setDirty(true);
      message.success(`已打开 ${fileNameFromPath(result.path || target)}`, 1);
    } catch (error) {
      const parsed = parseFileRequestError(error);
      setPathError(parsed);
      if (!parsed.authorization?.required) message.error(parsed.message);
    } finally {
      setPathLoading(false);
    }
  };

  const trustAndOpenPath = async (scope: FileTrustScope) => {
    const target = pathInput.trim();
    if (!target) return;
    setPathTrusting(scope);
    try {
      await fsAPI.trust(target, scope);
      await openPath();
    } catch (error) {
      const parsed = parseFileRequestError(error);
      setPathError(parsed);
      message.error(parsed.message);
    } finally {
      setPathTrusting(null);
    }
  };

  const exportFile = () => {
    const blob = new Blob([content], { type: 'text/markdown;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const anchor = document.createElement('a');
    anchor.href = url;
    anchor.download = fileName.trim() || DEFAULT_FILE_NAME;
    anchor.click();
    URL.revokeObjectURL(url);
  };

  const toggleFullscreen = async () => {
    const panel = panelRef.current;
    if (!panel) return;
    try {
      if (document.fullscreenElement === panel) {
        await document.exitFullscreen();
      } else {
        await panel.requestFullscreen();
      }
    } catch {
      message.warning('当前浏览器不允许全屏编辑');
    }
  };

  const openNewWindow = () => {
    try {
      const savedAt = new Date().toISOString();
      window.localStorage.setItem(STORAGE_KEY, JSON.stringify({ content, fileName, savedAt } satisfies DraftRecord));
      setLastSavedAt(savedAt);
      setDirty(false);
    } catch {
      message.error('无法为新窗口准备当前草稿');
      return;
    }
    const url = new URL(window.location.href);
    url.searchParams.set('panel', 'markdown-editor');
    const opened = window.open(url.toString(), '_blank', 'noopener,noreferrer');
    if (!opened) message.warning('新窗口被浏览器拦截，请允许此页面打开新窗口');
  };

  const headerActions = (
    <PageHeaderActions
      actions={[
        { key: 'new', label: '新建', icon: <FileAddOutlined />, onClick: createNew },
        { key: 'open', label: '打开', icon: <FolderOpenOutlined />, onClick: () => fileInputRef.current?.click() },
        { key: 'save', label: '保存草稿', icon: <SaveOutlined />, primary: true, onClick: saveDraft },
        { key: 'export', label: '导出 Markdown', icon: <DownloadOutlined />, onClick: exportFile },
        {
          key: 'fullscreen',
          label: isFullscreen ? '退出全屏' : '全屏编辑',
          icon: isFullscreen ? <FullscreenExitOutlined /> : <FullscreenOutlined />,
          onClick: () => void toggleFullscreen()
        },
        { key: 'new-window', label: '新窗口打开', icon: <ExportOutlined />, onClick: openNewWindow }
      ]}
    />
  );

  const workspaceClass = [styles.workspace, styles[`workspace${mode[0].toUpperCase()}${mode.slice(1)}`]].join(' ');
  const savedLabel = lastSavedAt ? `上次保存 ${new Date(lastSavedAt).toLocaleTimeString()}` : '尚未保存本地草稿';

  return (
    <section ref={panelRef} className={styles.panel} aria-label="Markdown 编辑器插件">
      <div className={styles.toolbar}>
        <div className={styles.toolbarIdentity}>
          <span className="hud-led hud-led--info" aria-hidden="true" />
          <div>
            <strong>MARKDOWN WORKBENCH</strong>
            <span>可编辑预览 · 局部渲染 · 本地草稿</span>
          </div>
        </div>
        <Space wrap size={8}>
          {headerActions}
          <Segmented
            size="small"
            value={mode}
            onChange={(value) => setMode(value as EditorMode)}
            options={[
              { label: '预览编辑', value: 'preview' },
              { label: '编辑 + 预览', value: 'split' },
              { label: '仅编辑 + 局部', value: 'editor' }
            ]}
          />
        </Space>
      </div>

      <div className={styles.fileBar}>
        <label className={styles.fileNameField}>
          <span className="hud-label">文件</span>
          <input value={fileName} onChange={(event) => { setFileName(event.target.value); setDirty(true); }} />
        </label>
        <span className={styles.statusText} data-dirty={dirty || undefined}>
          {dirty ? '有未保存修改' : savedLabel}
        </span>
        <span className={styles.modeText}><ModeLabel mode={mode} /></span>
      </div>

      <div className={styles.pathBar}>
        <label className={styles.pathField}>
          <span className="hud-label">路径</span>
          <input
            value={pathInput}
            onChange={(event) => { setPathInput(event.target.value); setPathError(null); }}
            onKeyDown={(event) => { if (event.key === 'Enter') void openPath(); }}
            placeholder="粘贴绝对路径，回车打开"
            spellCheck={false}
            aria-label="Markdown 文件绝对路径"
          />
        </label>
        <Button size="small" type="primary" loading={pathLoading} onClick={() => void openPath()}>
          打开路径
        </Button>
      </div>

      {pathError ? (
        <div className={styles.pathError} role="status">
          <span>{pathError.message}</span>
          {pathError.authorization?.candidates.map((candidate) => (
            <Button
              key={candidate.scope}
              size="small"
              loading={pathTrusting === candidate.scope}
              disabled={pathTrusting !== null && pathTrusting !== candidate.scope}
              onClick={() => void trustAndOpenPath(candidate.scope)}
            >
              {candidate.label}
            </Button>
          ))}
        </div>
      ) : null}

      <div className={workspaceClass}>
        {mode === 'preview' ? (
          <div className={`${styles.surface} ${styles.previewSurface}`}>
            <div className={styles.surfaceHeader}><span>所见即所得预览</span><span>点击正文直接编辑</span></div>
            <EditablePreviewDocument source={content} onChange={changeContent} />
          </div>
        ) : (
          <div className={`${styles.surface} ${styles.editorSurface}`}>
            <div className={styles.surfaceHeader}><span>Markdown 源码</span><span>Ctrl/⌘ + S 保存草稿</span></div>
            <div className={styles.editorFrame}>
              <Editor
                height="100%"
                path={`inmemory://aih-markdown-editor/${encodeURIComponent(fileName || DEFAULT_FILE_NAME)}`}
                language="markdown"
                theme="vs-dark"
                value={content}
                onChange={(next) => changeContent(next ?? '')}
                onMount={handleMount}
                options={{
                  ariaLabel: 'Markdown 源码编辑器',
                  automaticLayout: true,
                  folding: true,
                  fontFamily: 'var(--font-mono)',
                  fontSize: 13,
                  lineNumbers: 'on',
                  minimap: { enabled: false },
                  padding: { top: 12, bottom: 12 },
                  scrollBeyondLastLine: false,
                  smoothScrolling: true,
                  wordWrap: 'on'
                }}
              />
            </div>
          </div>
        )}

        {mode === 'split' ? (
          <div className={`${styles.surface} ${styles.previewSurface}`}>
            <div className={styles.surfaceHeader}><span>实时渲染预览</span><span>点击正文直接编辑 · GFM · Mermaid</span></div>
            <EditablePreviewDocument source={content} onChange={changeContent} />
          </div>
        ) : null}

        {mode === 'editor' ? (
          <div className={`${styles.surface} ${styles.previewSurface} ${styles.localSurface}`}>
            <div className={styles.surfaceHeader}><span>局部渲染预览</span><span>光标前后 2 行，代码块自动完整渲染</span></div>
            <MarkdownPreview source={content} local cursorLine={cursorLine} />
          </div>
        ) : null}
      </div>

      <div className={styles.footerNote}>
        <span>可直接粘贴绝对路径打开文件。预览编辑会保留标题、列表、引用、强调、链接和表格结构。</span>
        <span>{content.split(/\r?\n/).length} 行 · {new TextEncoder().encode(content).length} B</span>
      </div>

      <input
        ref={fileInputRef}
        type="file"
        accept=".md,.markdown,text/markdown,text/plain"
        className={styles.hiddenInput}
        onChange={(event) => {
          const file = event.target.files?.[0];
          if (file) openFile(file);
          event.target.value = '';
        }}
      />
    </section>
  );
}
