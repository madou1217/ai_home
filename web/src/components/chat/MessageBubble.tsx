import { memo, useMemo, useRef, useState, useCallback, Fragment, type ReactNode } from 'react';
import { Avatar, message as toast } from 'antd';
import {
  WarningOutlined, StopOutlined,
  FileOutlined, EditOutlined, CodeOutlined, SearchOutlined,
  FolderOpenOutlined, GlobalOutlined, BranchesOutlined, ToolOutlined
} from '@ant-design/icons';
import type { ChatMessage, Provider, Session } from '@/types';
import { parseMessageBlocks } from './message-structure';
import {
  getRenderablePendingBlocks,
  hasRenderablePendingBlocks,
  normalizePendingTextBlock
} from './pending-message-presentation.js';
import { normalizePendingStatusText } from './provider-pending-policy.js';
import ProviderIcon from './ProviderIcon';
import FileDrawer, { type FileDrawerTab } from './FileDrawer';
import AuthorizedMarkdownImage from './AuthorizedMarkdownImage';
import MemoryCitationBlock from './MemoryCitationBlock';
import UserInputRequestBlock from './UserInputRequestBlock';
import GoalBlock from './GoalBlock';
import PlanBlock from './PlanBlock';
import CandidatePlanBlock from './CandidatePlanBlock';
import TaskNotificationBlock from './TaskNotificationBlock';
import { BackgroundResultBlock, SystemNoticeBlock } from './RuntimeTagBlock';
import StructuredJsonBlock from './StructuredJsonBlock';
import { parseStructuredJsonPayload } from './structured-json';
import SubagentThreadBlock from './SubagentThreadBlock';
import { getSubagentResultStatusPresentation } from './subagent-thread-state';
import ThinkingBlock from './ThinkingBlock';
import EventBlock from './EventBlock';
import evt from './EventBlock.module.css';
import FileReferenceButton from './FileReferenceButton';
import UserAnswersBlock from './UserAnswersBlock';
import MessageMetadata from './MessageMetadata';
import { toProviderBlocks, isStructuredUserTag, type ProviderBlock } from './provider-blocks';
import { basenameLike, getFileTabKey } from './file-reference-utils';
import { buildFileBackedImageUrl, buildMarkdownImageSource, getFilePreviewKind } from './file-preview-utils';
import ImageReferenceContent, { ImageGallery } from './MessageImages';
import { UserDocumentAttachments, splitUserDocumentBlocks } from './user-document-attachments';
import {
  buildPathScopedImageFallbackMap,
  buildSingleImageReferenceSourceList,
  getReferencedImageIndexes,
  shouldPreserveMissingImageMarker,
  stripImageReferenceMarkup,
  type PathScopedImageFallbackMap,
  type PathScopedImageFallbackTarget
} from './image-reference-utils';
import bubbleStyles from './message-bubble.module.css';
import filePreviewStyles from './file-preview.module.css';
import { isExternalHttpUrl, openExternalUrl } from '@/services/open-external-url';
import { useNewMessageEntrance } from '@/hooks/use-new-message-entrance';

// toolBody/toolGroupItemInteractive 与 fileTypeIcon 共选择器，归入 file-preview 域；类名无交集，合并后引用行为不变
const styles = { ...bubbleStyles, ...filePreviewStyles };

interface Props {
  message: ChatMessage;
  provider: Provider;
  showProviderMetadata?: boolean;
  session?: Pick<Session, 'projectPath' | 'projectDirName'> | null;
  sessionImageMap?: Readonly<Record<number, string>>;
  mobile?: boolean;
  isFollowup?: boolean;
  onRetry?: () => void;
  onFork?: () => void;
  progress?: ReactNode;
  /** 正在流式生成本条 assistant 消息时开启动效头像与闪烁光标 */
  streaming?: boolean;
  /** 稳定锚点（canonical 时间线传 item.id）；缺省回落到 `<role>-<timestamp>`，兼容旧调用方。 */
  anchorId?: string;
}

function detectReadLabelFromCommand(command: string) {
  const text = String(command || '');
  const pathMatch = text.match(/["']([^"']+\.[a-zA-Z0-9_-]+)["']/);
  if (pathMatch?.[1] && /(?:^|\s)(cat|sed|nl|head|tail|less|more|bat|rg)\b/.test(text)) {
    return `读取 ${basenameLike(pathMatch[1])}`;
  }
  return '';
}

function getToolItemLabel(name: string, body: string, result?: string) {
  const path = extractPathFromBody(body);
  const pathLabel = path ? basenameLike(path) : basenameLike(body);
  if (name === 'Read' || name === 'ReadFile' || name === 'read_file' || name === 'ViewFile' || name === 'view_file' || name === 'View') return `读取 ${pathLabel}`;
  if (name === 'Write' || name === 'WriteFile' || name === 'write_file' || name === 'create_file') return `写入 ${pathLabel}`;
  if (name === 'Edit' || name === 'EditFile' || name === 'edit_file' || name === 'str_replace_editor' || name === 'str_replace_based_edit_tool') return `编辑 ${pathLabel}`;
  if (name === 'Terminal') {
    const readLabel = detectReadLabelFromCommand(body);
    if (readLabel) return readLabel;
    const cmdLine = String(body || '').split('\n')[0].trim();
    if (/npm\s+run\s+([^\s]+)/.test(cmdLine)) return `执行 npm run ${cmdLine.match(/npm\s+run\s+([^\s]+)/)?.[1] || ''}`.trim();
    if (/node\s+--test\b/.test(cmdLine)) return '运行测试';
    if (/git\s+diff\b/.test(cmdLine)) return '检查代码差异';
    const firstOutput = String(result || '').split('\n').map((line) => line.trim()).find(Boolean);
    if (firstOutput) return firstOutput.length > 64 ? firstOutput.slice(0, 64) + '...' : firstOutput;
    return cmdLine.length > 64 ? cmdLine.slice(0, 64) + '...' : (cmdLine || '已运行命令');
  }
  return name;
}

function getToolItemKind(item: { name: string; body: string; result?: string }) {
  const n = item.name;
  if (n === 'Read' || n === 'ReadFile' || n === 'read_file' || n === 'ViewFile' || n === 'view_file' || n === 'View') return 'read';
  if (n === 'Write' || n === 'Edit' || n === 'WriteFile' || n === 'EditFile' || n === 'write_file' || n === 'edit_file' || n === 'create_file' || n === 'str_replace_editor' || n === 'str_replace_based_edit_tool') return 'edit';
  if ((n === 'Terminal' || n === 'Bash') && detectReadLabelFromCommand(item.body)) return 'read';
  return 'command';
}

// 所有 provider 里"文件操作"的工具名映射 —— 统一提取路径以显示文件图标。
// Codex/Claude Code: Read/Write/Edit；Gemini/AGY 变体：ReadFile/view_file 等；
// 通用兜底：str_replace_editor 类。
const FILE_OP_TOOL_NAMES = new Set([
  'Read', 'Write', 'Edit', 'View',
  'ReadFile', 'WriteFile', 'EditFile', 'ViewFile',
  'read_file', 'write_file', 'edit_file', 'view_file', 'create_file',
  'str_replace_editor', 'str_replace_based_edit_tool',
  // 看图工具:参数含 {path}，走 extractPathFromBody 解析→图片预览，而非把 JSON 当代码块展示
  'view_image', 'ViewImage', 'view_img',
]);

function isSafeRelativeFileCandidate(value: string): boolean {
  const trimmed = String(value || '').trim();
  if (!trimmed || /[\r\n]/.test(trimmed)) return false;
  if (trimmed.startsWith('-') || /^[a-z][a-z0-9+.-]*:\/\//i.test(trimmed)) return false;
  if (trimmed.startsWith('/') || trimmed.startsWith('~') || /^[a-z]:[\\/]/i.test(trimmed)) return true;
  if (/\s/.test(trimmed) && !trimmed.includes('/') && !trimmed.includes('\\')) return false;
  return trimmed.includes('/') || trimmed.includes('\\') || /\.[a-z0-9]{1,8}$/i.test(trimmed);
}

function extractPathFromBody(body: string): string {
  const text = String(body || '').trim();
  if (!text) return '';
  // 直接路径（第一行是绝对路径或安全相对路径）
  const firstLine = text.split('\n').map((l) => l.trim()).find(Boolean) || '';
  if (firstLine.startsWith('/') || firstLine.startsWith('~') || /^[a-z]:[\\/]/i.test(firstLine)) return firstLine;
  // JSON body（部分 provider 把工具参数序列化为 JSON）
  try {
    const parsed = JSON.parse(text);
    const candidate = parsed?.image_path
      ?? parsed?.imagePath
      ?? parsed?.path
      ?? parsed?.file_path
      ?? parsed?.filePath
      ?? parsed?.filename
      ?? parsed?.filepath
      ?? parsed?.target_file
      ?? parsed?.AbsolutePath;
    if (typeof candidate === 'string' && isSafeRelativeFileCandidate(candidate)) {
      return candidate.trim();
    }
  } catch {
    // not JSON
  }
  if (!firstLine.startsWith('{') && !firstLine.startsWith('[') && isSafeRelativeFileCandidate(firstLine)) {
    return firstLine;
  }
  return '';
}

function getToolPreviewPath(name: string, body: string) {
  if (FILE_OP_TOOL_NAMES.has(name)) return extractPathFromBody(body);
  return '';
}

function getToolGroupSummary(items: Array<{ name: string; body: string; result?: string }>) {
  let readCount = 0;
  let editCount = 0;
  let commandCount = 0;

  items.forEach((item) => {
    // 分组摘要按工具类别计数，不依赖展示文案，避免中英文文案变更影响逻辑。
    const kind = getToolItemKind(item);
    if (kind === 'read') {
      readCount += 1;
      return;
    }
    if (kind === 'edit') {
      editCount += 1;
      return;
    }
    commandCount += 1;
  });

  const parts: string[] = [];
  if (readCount > 0) parts.push(`读取 ${readCount} 个文件`);
  if (editCount > 0) parts.push(`编辑 ${editCount} 个文件`);
  if (commandCount > 0) parts.push(`执行 ${commandCount} 个命令`);
  return parts.length > 0 ? parts.join('，') : `${items.length} 个操作`;
}

function splitFileActionLabel(label: string) {
  const match = String(label || '').match(/^(读取|写入|编辑)\s+(.+)$/);
  if (!match) return null;
  return {
    verb: match[1],
    target: match[2]
  };
}

const FileActionLink = ({
  label,
  path,
  onOpenFile
}: {
  label: string;
  path: string;
  onOpenFile: (path: string) => void;
}) => {
  // 文件工具项以弱链接承载“可打开”语义，避免每行额外按钮造成视觉噪声。
  const actionLabel = splitFileActionLabel(label);
  const verb = actionLabel?.verb || '打开';
  const target = actionLabel?.target || basenameLike(path);

  return (
    <FileReferenceButton
      path={path}
      verb={verb}
      label={target}
      variant="tool"
      onOpenFile={onOpenFile}
    />
  );
};

function cleanTerminalResultText(text: string) {
  const raw = String(text || '').replace(/\r\n?/g, '\n');
  if (!raw.trim()) return '';

  const lines = raw.split('\n');
  const cleaned: string[] = [];
  let index = 0;

  while (index < lines.length) {
    const line = lines[index];
    if (/^Chunk ID:\s*/.test(line)) {
      index += 1;
      while (
        index < lines.length
        && !/^Output:\s*(.*)$/.test(lines[index])
        && !/^Chunk ID:\s*/.test(lines[index])
      ) {
        index += 1;
      }
      if (index < lines.length && /^Output:\s*(.*)$/.test(lines[index])) {
        const outputMatch = lines[index].match(/^Output:\s*(.*)$/);
        if (outputMatch?.[1]) cleaned.push(outputMatch[1]);
        index += 1;
        while (index < lines.length && !/^Chunk ID:\s*/.test(lines[index])) {
          cleaned.push(lines[index]);
          index += 1;
        }
      }
      continue;
    }

    const plainOutputMatch = line.match(/^Output:\s*(.*)$/);
    if (plainOutputMatch) {
      if (plainOutputMatch[1]) cleaned.push(plainOutputMatch[1]);
      index += 1;
      continue;
    }

    if (
      /^Wall time:\s*/.test(line)
      || /^Process (?:running|exited) with session ID\s*/.test(line)
      || /^Original token count:\s*/.test(line)
    ) {
      index += 1;
      continue;
    }

    cleaned.push(line);
    index += 1;
  }

  return cleaned.join('\n').trim();
}

function extractShellDurationLabel(rawResult: string) {
  const text = String(rawResult || '');
  const wallMatch = text.match(/Wall time:\s*([0-9.]+)\s*seconds?/i);
  if (!wallMatch || !wallMatch[1]) return '';
  const seconds = Number(wallMatch[1]);
  if (!Number.isFinite(seconds) || seconds < 0) return '';
  if (seconds < 1) return '<1s';
  if (seconds < 60) return `${Math.round(seconds)}s`;
  const minutes = Math.floor(seconds / 60);
  const remain = Math.round(seconds % 60);
  if (remain <= 0) return `${minutes}m`;
  return `${minutes}m ${remain}s`;
}

/** 判断是否为错误消息 */
function isErrorMessage(c: string): boolean {
  const t = c.trim();
  if (t.startsWith('API Error:') || t.startsWith('Error:')) return true;
  if (t.startsWith('{') && t.endsWith('}') && t.includes('"error"')) {
    try {
      const parsed = JSON.parse(t);
      if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
        const record = parsed as Record<string, unknown>;
        const hasReportShape = typeof record.verdict === 'string' || typeof record.summary === 'string';
        return Boolean(record.error) && !hasReportShape;
      }
    } catch {
      return false;
    }
  }
  return false;
}

// 用户主动中断(Ctrl+C / ESC)会向会话注入形如 [Request interrupted by user] 的标记(claude 还有
// 「…for tool use」变体)。它是 role=user 消息,若当普通气泡渲染会像是用户输入了这句话——改成
// 居中的中断提示条。
function getInterruptMarkerText(content: string): string | null {
  const t = String(content || '').trim();
  if (/^\[request interrupted by user[^\]]*\]$/i.test(t)) return '用户已中断';
  return null;
}

function parseAttachedImageBlock(content: string) {
  const text = String(content || '');
  const imagePaths: string[] = [];
  let remainingText = text;

  // 兼容历史的本地附件提示块
  const lines = text.split('\n');
  if (lines.length >= 3 && lines[0].trim() === 'Attached image files:') {
    let index = 1;
    while (index < lines.length && lines[index].trim().startsWith('- ')) {
      imagePaths.push(lines[index].trim().slice(2).trim());
      index += 1;
    }
    if (index < lines.length && lines[index].trim() === 'Please inspect these local image files directly when answering.') {
      index += 1;
    }
    while (index < lines.length && lines[index].trim() === '') index += 1;
    remainingText = lines.slice(index).join('\n').trim();
  }

  // 兼容 Claude/Codex 的图片标记
  const regex = /\[Image:(?:\s*source:)?\s*(.*?)\]/g;
  let match;
  while ((match = regex.exec(text)) !== null) {
    imagePaths.push(match[1].trim());
  }

  if (imagePaths.length > 0) {
    remainingText = remainingText.replace(regex, '').trim();
  }

  // 清理图片标签，避免作为普通文本显示
  remainingText = stripImageReferenceTags(remainingText);

  return {
    text: remainingText,
    imagePaths
  };
}

function stripImageReferenceTags(content: string) {
  return stripImageReferenceMarkup(content);
}

function toServedImageUrl(filePath: string, projectPath?: string) {
  const params = new URLSearchParams();
  params.set('path', filePath);
  if (projectPath) params.set('projectPath', projectPath);
  return `/v0/webui/chat/attachments?${params.toString()}`;
}

function isInsideProjectPath(filePath: string, projectPath?: string) {
  if (!projectPath || !filePath) return false;
  const normFile = filePath.replace(/\\/g, '/').replace(/\/+$/, '');
  const normProj = projectPath.replace(/\\/g, '/').replace(/\/+$/, '');
  return normFile === normProj || normFile.startsWith(`${normProj}/`);
}

function isAbsoluteOrHomePath(value: string) {
  return value.startsWith('/') || value.startsWith('~') || /^[a-z]:[\\/]/i.test(value) || value.startsWith('\\\\');
}

function unwrapImageSourceValue(source: unknown): string {
  if (typeof source === 'string') return source.trim();
  if (source && typeof source === 'object') {
    const obj = source as Record<string, unknown>;
    const candidate = obj.dataUrl ?? obj.url ?? obj.path ?? obj.blob_path;
    return typeof candidate === 'string' ? candidate.trim() : '';
  }
  return '';
}

function toRenderableImageUrl(source: unknown, projectPath?: string) {
  const value = unwrapImageSourceValue(source);
  if (!value) return '';
  if (/^(data:image\/|blob:|https?:\/\/)/i.test(value)) return value;
  if (value.startsWith('/v0/webui/chat/attachments') || value.startsWith('/v0/webui/fs/media')) return value;
  let resolvedPath = value;
  if (value.startsWith('file://')) {
    try {
      resolvedPath = decodeURIComponent(new URL(value).pathname);
      if (/^\/[a-z]:\//i.test(resolvedPath)) resolvedPath = resolvedPath.slice(1);
    } catch (_error) {
      return '';
    }
  }
  if (!isAbsoluteOrHomePath(resolvedPath)) {
    return projectPath ? buildFileBackedImageUrl(resolvedPath, projectPath) : toServedImageUrl(resolvedPath);
  }
  const slashed = resolvedPath.replace(/\\/g, '/');
  if (isInsideProjectPath(resolvedPath, projectPath) && !slashed.includes('/.aih/chat-images/')) {
    return buildFileBackedImageUrl(resolvedPath, projectPath);
  }
  return toServedImageUrl(resolvedPath, projectPath);
}

function normalizeRenderableImages(images: unknown[], projectPath?: string) {
  const seen = new Set<string>();
  return (Array.isArray(images) ? images : [])
    .map((item) => toRenderableImageUrl(item, projectPath))
    .filter((item) => {
      if (!item || seen.has(item)) return false;
      seen.add(item);
      return true;
    });
}

function extractBlobRefToolImages(rawResult: string, projectPath?: string): { urls: string[]; displayText: string } {
  const text = String(rawResult || '');
  if (!text.includes('image_blob_ref')) return { urls: [], displayText: text };
  const matches: string[] = [];
  const pathPattern = /"blob_path"\s*:\s*"([^"]+)"/g;
  let match: RegExpExecArray | null;
  while ((match = pathPattern.exec(text)) !== null) {
    const rawPath = match[1].replace(/\\\\/g, '\\').trim();
    if (rawPath) {
      const url = toRenderableImageUrl(rawPath, projectPath);
      if (url && !matches.includes(url)) matches.push(url);
    }
  }
  if (matches.length === 0) return { urls: [], displayText: text };
  const markers = matches.map((_u, idx) => `[Image #${idx + 1}]`).join(' ');
  return { urls: matches, displayText: markers };
}

function isImagePreviewPath(filePath: string) {
  return Boolean(filePath) && getFilePreviewKind(filePath) === 'image';
}

type ToolImageFallbackMap = PathScopedImageFallbackMap;

function getToolImageFallbackTargets(blocks: ReturnType<typeof parseMessageBlocks>) {
  const targets: PathScopedImageFallbackTarget[] = [];

  const collectToolItem = (item: { name: string; body: string }) => {
    const previewPath = getToolPreviewPath(item.name, item.body);
    if (!previewPath) return;
    targets.push({
      path: previewPath,
      isImage: isImagePreviewPath(previewPath)
    });
  };

  blocks.forEach((block) => {
    if (block.type === 'tool_use') {
      collectToolItem(block);
      return;
    }
    if (block.type === 'tool_group') {
      block.items.forEach(collectToolItem);
    }
  });

  return targets;
}

function buildToolImageFallbackMap(blocks: ReturnType<typeof parseMessageBlocks>, fallbackImages: string[]) {
  return buildPathScopedImageFallbackMap(getToolImageFallbackTargets(blocks), fallbackImages);
}

function getToolResultImages(
  item: { name: string; body: string; result?: string },
  fallbackImages: string[],
  options: { projectPath?: string; fallbackImageByPath?: ToolImageFallbackMap } = {}
) {
  const previewPath = getToolPreviewPath(item.name, item.body);
  const blobExtracted = extractBlobRefToolImages(item.result || '', options.projectPath);
  if (!isImagePreviewPath(previewPath)) {
    return {
      resultText: blobExtracted.displayText,
      resultImages: blobExtracted.urls.length > 0 ? blobExtracted.urls : fallbackImages,
      hasImageToolOutput: blobExtracted.urls.length > 0
    };
  }

  // Read/ViewImage 图片结果必须和右侧抽屉共用同一条媒体路由，避免气泡缩略图和抽屉预览读到不同来源。
  const imageSource = buildFileBackedImageUrl(previewPath, options.projectPath);
  const fallbackSource = options.fallbackImageByPath?.[previewPath] || blobExtracted.urls[0] || '';
  if (!imageSource && blobExtracted.urls.length === 0) {
    return { resultText: blobExtracted.displayText, resultImages: fallbackImages, hasImageToolOutput: true };
  }
  const hasMarker = /\[Image\s*#\d+\]/i.test(blobExtracted.displayText);
  const resultText = hasMarker
    ? blobExtracted.displayText
    : (blobExtracted.displayText ? `${blobExtracted.displayText}\n[Image #1]` : '[Image #1]');
  const primary = imageSource || blobExtracted.urls[0] || '';

  return {
    resultText,
    resultImages: buildSingleImageReferenceSourceList(
      resultText,
      primary,
      fallbackImages,
      {
        fallbackSource: primary === fallbackSource ? '' : fallbackSource,
        allowIndexedFallback: false
      }
    ),
    hasImageToolOutput: true
  };
}

/** 通用标签渲染块 */
/** 工具语义图标（ant-design，统一在事件语义色下渲染） */
function getToolIcon(name: string) {
  const n = String(name || '');
  if (n === 'Bash' || n === 'Terminal' || n === 'Shell') return <CodeOutlined />;
  if (n === 'Git') return <BranchesOutlined />;
  if (/^(Read|ReadFile|read_file|View|ViewFile|view_file|Cat)$/.test(n)) return <FileOutlined />;
  if (/^(Write|WriteFile|write_file|create_file)$/.test(n)) return <FileOutlined />;
  if (/^(Edit|EditFile|edit_file|str_replace_editor|str_replace_based_edit_tool|apply_patch)$/.test(n)) return <EditOutlined />;
  if (/^(Grep|Search|grep_search|GrepSearch)$/.test(n)) return <SearchOutlined />;
  if (/^(Glob|LS|List|list_directory|ListDirectory)$/.test(n)) return <FolderOpenOutlined />;
  if (/^(WebFetch|WebSearch|fetch)$/.test(n)) return <GlobalOutlined />;
  return <ToolOutlined />;
}

/** Tool 块渲染（含 result） */
const ToolBlock = ({ name, body, result, images = [], projectPath, toolImageFallbackMap = {}, sessionImageMap, mobile = false, mdComponents, onOpenFile }: { name: string; body: string; result?: string; images?: string[]; projectPath?: string; toolImageFallbackMap?: ToolImageFallbackMap; sessionImageMap?: Readonly<Record<number, string>>; mobile?: boolean; mdComponents?: any; onOpenFile?: (path: string, options?: { source?: string }) => void }) => {
  // 专有工具（checklist / goal / plan / question / answers / shell）已在 provider-blocks
  // 归一阶段分流，这里只负责【通用工具】的渲染（文件预览 / 代码体 / 结果）。
  const cleanedResult = name === 'Terminal' ? cleanTerminalResultText(result || '') : (result || '');
  const previewPath = getToolPreviewPath(name, body);
  const { resultText, resultImages, hasImageToolOutput } = getToolResultImages({ name, body, result: cleanedResult }, images, { projectPath, fallbackImageByPath: toolImageFallbackMap });

  // 通用渲染
  return (
    <EventBlock tone="tool" icon={getToolIcon(name)} collapsible={false} barePadding title={name} aria-label={`工具 ${name}`}>
      {body && (
        <div className={styles.toolBody}>
          {previewPath && onOpenFile ? (
            <FileActionLink label={getToolItemLabel(name, body, cleanedResult)} path={previewPath} onOpenFile={onOpenFile} />
          ) : (
            <code style={{ fontSize: mobile ? 13 : 12, wordBreak: 'break-all' }}>{body}</code>
          )}
        </div>
      )}
      {resultText && (
        <div className={`${styles.toolBody} ${styles.toolResultBody}`}>
          <ImageReferenceContent
            value={resultText}
            images={resultImages}
            mobile={mobile}
            markdown
            markdownComponents={mdComponents}
            presentation={previewPath && isImagePreviewPath(previewPath) ? 'media' : 'inline'}
            missingPolicy={hasImageToolOutput ? 'badge' : 'preserve-text'}
            sessionImageMap={hasImageToolOutput ? sessionImageMap : undefined}
          />
        </div>
      )}
    </EventBlock>
  );
};

const ShellToolBlock = ({
  name,
  body,
  rawResult,
  cleanedResult
}: {
  name: string;
  body: string;
  rawResult: string;
  cleanedResult: string;
}) => {
  const shellCommand = String(body || '').split('\n').find((line) => !line.startsWith('# cwd:')) || String(body || '').split('\n')[0] || '';
  const durationLabel = extractShellDurationLabel(rawResult);
  const shellHeader = `已运行命令${durationLabel ? ` (${durationLabel})` : ''}`;

  return (
    <EventBlock tone="tool" icon={getToolIcon(name)} title={shellHeader} preview={shellCommand} barePadding aria-label="终端命令">
      <div className={styles.shellCommandBlock}>
        <pre className={styles.shellCommandCode}>{`$ ${shellCommand}`}</pre>
      </div>
      {cleanedResult && (
        <div className={styles.shellOutputBlock}>
          <pre className={styles.shellOutputCode}>{cleanedResult}</pre>
          <div className={styles.shellStatus}>✓ 成功</div>
        </div>
      )}
    </EventBlock>
  );
};

const ToolGroupBlock = ({ items, images = [], projectPath, toolImageFallbackMap = {}, sessionImageMap, mobile = false, mdComponents, onOpenFile }: { items: Array<{ name: string; body: string; result?: string }>; images?: string[]; projectPath?: string; toolImageFallbackMap?: ToolImageFallbackMap; sessionImageMap?: Readonly<Record<number, string>>; mobile?: boolean; mdComponents?: any; onOpenFile?: (path: string, options?: { source?: string }) => void }) => {
  const summary = getToolGroupSummary(items);

  return (
    <EventBlock tone="tool" icon={<ToolOutlined />} title={summary} barePadding aria-label="工具调用组">
        <div className={styles.toolGroupList}>
          {items.map((item, index) => {
            const label = getToolItemLabel(item.name, item.body, item.result);
            const previewPath = getToolPreviewPath(item.name, item.body);
            const canPreview = Boolean(previewPath && onOpenFile);
            const { resultText, resultImages, hasImageToolOutput } = getToolResultImages(item, images, { projectPath, fallbackImageByPath: toolImageFallbackMap });
            return (
              <div
                key={`${item.name}-${index}`}
                className={`${styles.toolGroupItem} ${canPreview ? styles.toolGroupItemInteractive : ''}`}
                onClick={() => {
                  if (canPreview) onOpenFile?.(previewPath);
                }}
              >
                {canPreview ? (
                  <FileActionLink label={label} path={previewPath} onOpenFile={(filePath) => onOpenFile?.(filePath)} />
                ) : (
                  <div className={styles.toolGroupItemLabel}>{label}</div>
                )}
                {resultText ? (
                  <div className={styles.toolGroupItemResult}>
                    <ImageReferenceContent
                      value={resultText}
                      images={resultImages}
                      mobile={mobile}
                      markdown
                      markdownComponents={mdComponents}
                      presentation={previewPath && isImagePreviewPath(previewPath) ? 'media' : 'inline'}
                      missingPolicy={hasImageToolOutput ? 'badge' : 'preserve-text'}
                      sessionImageMap={hasImageToolOutput ? sessionImageMap : undefined}
                    />
                  </div>
                ) : null}
              </div>
            );
          })}
        </div>
    </EventBlock>
  );
};

const PendingStatusLine = ({ text }: { text: string }) => {
  const chars = Array.from(text || '');
  return (
    <div className={styles.pendingInlineStatus} aria-live="polite" aria-label={text}>
      <span className={styles.pendingEqualizer} aria-hidden="true">
        <i />
        <i />
        <i />
      </span>
      {chars.map((char, index) => (
        <span
          key={`${char}-${index}`}
          className={styles.pendingInlineChar}
          style={{ animationDelay: `${index * 0.08}s` }}
          aria-hidden="true"
        >
          {char === ' ' ? '\u00A0' : char}
        </span>
      ))}
    </div>
  );
};

const MessageBubble = ({ message, provider, showProviderMetadata = true, session, sessionImageMap, mobile = false, isFollowup = false, onRetry, onFork, progress, streaming = false, anchorId }: Props) => {
  const isUser = message.role === 'user';
  const bubbleRootRef = useRef<HTMLDivElement | null>(null);
  useNewMessageEntrance(
    bubbleRootRef,
    `${session?.projectDirName || session?.projectPath || ''}::${anchorId || `${message.role}-${message.timestamp || ''}`}`,
    message.timestamp,
    message.role !== 'system'
  );
  const showAssistantAvatar = !mobile && !isFollowup;
  const [metaVisible, setMetaVisible] = useState(false);
  const parsedAttachmentBlock = useMemo(() => parseAttachedImageBlock(message.content), [message.content]);
  const initialProjectPath = session?.projectPath;
  const blockPreviewSource = useMemo(() => {
    const raw = message.content || '';
    const m = raw.match(/<cwd>([^<]+)<\/cwd>/);
    return m?.[1]?.trim() || initialProjectPath;
  }, [initialProjectPath, message.content]);
  const inlineImages = useMemo(() => normalizeRenderableImages(message.images || [], blockPreviewSource), [blockPreviewSource, message.images]);
  const persistedImages = useMemo(
    () => normalizeRenderableImages(parsedAttachmentBlock.imagePaths, blockPreviewSource),
    [blockPreviewSource, parsedAttachmentBlock.imagePaths]
  );
  const renderedImages = inlineImages.length > 0 ? inlineImages : persistedImages;
  const rawMessageText = renderedImages.length > 0
    ? parsedAttachmentBlock.text
    : message.content;
  // 用户消息里的文档附件信封（长文本粘贴、文本文件）折叠成卡片，不把全文铺进气泡。
  const userDocuments = useMemo(
    () => (isUser ? splitUserDocumentBlocks(rawMessageText) : { text: rawMessageText, documents: [] }),
    [isUser, rawMessageText]
  );
  const messageText = userDocuments.text;
  const blockSource = renderedImages.length > 0 || userDocuments.documents.length > 0
    ? messageText : (messageText || message.content);
  const blocks = useMemo(() => parseMessageBlocks(blockSource), [blockSource]);
  const toolImageFallbackMap = useMemo(
    () => buildToolImageFallbackMap(blocks, renderedImages),
    [blocks, renderedImages]
  );
  const galleryImages = useMemo(() => {
    const referencedIndexes = getReferencedImageIndexes(blockSource, renderedImages.length);
    return renderedImages.filter((_, index) => !referencedIndexes.has(index));
  }, [blockSource, renderedImages]);
  const hasStructuredUserBlocks = isUser && blocks.some((block) =>
    block.type === 'tag' && isStructuredUserTag(block.name, block.value)
  );
  const resolvedProjectPath = useMemo(() => {
    let cwd = session?.projectPath;
    for (const block of blocks) {
      if (block.type === 'tag' && block.name === 'environment_context') {
        const cwdMatch = block.value.match(/<cwd>([^<]+)<\/cwd>/);
        if (cwdMatch && cwdMatch[1]) {
          cwd = cwdMatch[1].trim();
        }
      }
    }
    return cwd;
  }, [blocks, session?.projectPath]);
  const normalizedSessionImageMap = useMemo<Record<number, string> | undefined>(() => {
    if (!sessionImageMap) return undefined;
    const out: Record<number, string> = {};
    Object.entries(sessionImageMap).forEach(([key, rawSrc]) => {
      const url = toRenderableImageUrl(rawSrc, resolvedProjectPath);
      if (url) out[Number(key)] = url;
    });
    return Object.keys(out).length > 0 ? out : undefined;
  }, [resolvedProjectPath, sessionImageMap]);
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [activeTab, setActiveTab] = useState('');
  const [tabs, setTabs] = useState<FileDrawerTab[]>([]);

  const handleOpenFile = useCallback((filePath: string, options: { source?: string } = {}) => {
    setTabs(prev => {
      if (!prev.find(t => t.path === filePath && t.source === options.source)) {
        // Codex 记忆引用由后端按 memories 根目录解析，不能混入当前项目路径。
        const projectPath = options.source === 'codex-memory' ? undefined : resolvedProjectPath;
        return [...prev, { path: filePath, title: basenameLike(filePath), projectPath, source: options.source }];
      }
      return prev;
    });
    setActiveTab(getFileTabKey(filePath, options.source));
    setDrawerOpen(true);
  }, [resolvedProjectPath]);

  const mdComponents = useMemo(() => ({
    a({ _node, href, children, ...props }: any) {
      if (href) {
        let localPath = '';
        try {
          const url = new URL(href, window.location.origin);
          if (url.protocol === 'file:') {
            // provider CLI（agy/claude 等）常以 file:///abs/path 引用生成文件。浏览器禁止
            // 从 http 页面打开 file:// 链接（新窗口分支必然打不开），本地路径一律走右侧预览。
            localPath = decodeURIComponent(url.pathname);
          } else if (url.origin === window.location.origin && url.pathname.startsWith('/')) {
             if (!url.pathname.startsWith('/ui/') && !url.pathname.startsWith('/api/') && !url.pathname.startsWith('/v0/')) {
               localPath = decodeURIComponent(url.pathname);
             }
          }
        } catch (_error) {}

        if (localPath) {
          return (
            <FileReferenceButton
              path={localPath}
              label={children}
              onOpenFile={handleOpenFile}
            />
          );
        }
      }
      return (
        <a
          href={href}
          target="_blank"
          rel="noreferrer"
          onClick={(event) => {
            if (!href || !isExternalHttpUrl(href)) return;
            event.preventDefault();
            void openExternalUrl(href).catch(() => toast.error('无法打开外部链接'));
          }}
          {...props}
        >
          {children}
        </a>
      );
    },
    img({ _node, src, ...props }: any) {
      const imageSource = buildMarkdownImageSource(String(src || ''), {
        baseDirectory: resolvedProjectPath,
        projectPath: resolvedProjectPath
      });
      return (
        <AuthorizedMarkdownImage
          {...props}
          source={imageSource}
          className={styles.filePreviewInlineImage}
          alt={props.alt || ''}
        />
      );
    }
  }), [handleOpenFile, resolvedProjectPath]);

  // 归一渲染：消费 canonical ProviderBlock，按 kind 映射到叶子组件。
  // 渲染器不再认 provider 私有名（分类已在 provider-blocks.toProviderBlocks 完成）。
  const renderCanonicalBlock = useCallback((
    block: ProviderBlock,
    variant: 'assistant' | 'user' | 'pending'
  ): ReactNode => {
    switch (block.kind) {
      case 'text': {
        if (!String(block.value || '').trim()) return null;
        if (variant === 'pending') {
          return <div className={styles.pendingTextBlock}>{normalizePendingTextBlock(block.value)}</div>;
        }
        if (variant === 'user') {
          const policy = shouldPreserveMissingImageMarker(block.value, true, renderedImages.length) ? 'preserve-text' : 'badge';
          return (
            <div className={styles.userStructuredText}>
              <ImageReferenceContent
                value={block.value}
                images={renderedImages}
                mobile={mobile}
                markdownComponents={mdComponents}
                missingPolicy={policy}
                sessionImageMap={normalizedSessionImageMap}
              />
            </div>
          );
        }
        const structuredJson = parseStructuredJsonPayload(block.value);
        if (structuredJson) {
          return <StructuredJsonBlock payload={structuredJson} mdComponents={mdComponents} mobile={mobile} />;
        }
        return (
          <ImageReferenceContent
            value={block.value}
            images={renderedImages}
            mobile={mobile}
            markdown
            markdownComponents={mdComponents}
            missingPolicy={shouldPreserveMissingImageMarker(block.value, false, renderedImages.length) ? 'preserve-text' : 'badge'}
            sessionImageMap={normalizedSessionImageMap}
          />
        );
      }
      case 'reasoning':
        return <ThinkingBlock value={block.value} mobile={mobile} components={mdComponents} running={variant === 'pending' || Boolean(message.pending)} />;
      case 'checklist':
        return <PlanBlock checklist={block.checklist} result={block.checklist.result} mobile={mobile} />;
      case 'plan_text':
        return <CandidatePlanBlock value={block.value} mobile={mobile} mdComponents={mdComponents} />;
      case 'question':
        return <UserInputRequestBlock body={block.body} result={block.result} mobile={mobile} />;
      case 'answers':
        return <UserAnswersBlock value={block.value} mobile={mobile} />;
      case 'goal':
        return <GoalBlock context={block.context} body={block.body} result={block.result} />;
      case 'memory_citation':
        return <MemoryCitationBlock value={block.value} onOpenFile={handleOpenFile} />;
      case 'task_event':
        return <TaskNotificationBlock value={block.value} onOpenFile={handleOpenFile} />;
      case 'background_result':
        return (
          <BackgroundResultBlock
            resultKind={block.resultKind}
            id={block.id}
            state={block.state}
            command={block.command}
            value={block.value}
            mobile={mobile}
            mdComponents={mdComponents}
          />
        );
      case 'system_notice':
        return (
          <SystemNoticeBlock
            variant={block.variant}
            name={block.name}
            value={block.value}
            attrs={block.attrs}
            mobile={mobile}
            mdComponents={mdComponents}
          />
        );
      case 'shell':
        return (
          <ShellToolBlock
            name={block.name}
            body={block.body}
            rawResult={block.result || ''}
            cleanedResult={block.name === 'Terminal' ? cleanTerminalResultText(block.result || '') : (block.result || '')}
          />
        );
      case 'subagent': {
        if (block.childSessionId) {
          const childSession = session
            ? {
                ...session,
                id: block.childSessionId,
                title: block.description,
                provider
              }
            : null;
          return (
            <SubagentThreadBlock
              description={block.description}
              prompt={block.prompt}
              childSessionId={block.childSessionId}
              agentNickname={block.agentNickname}
              taskStatus={block.status}
              updatedAt={block.updatedAt}
              provider={provider}
              projectDirName={session?.projectDirName}
              mobile={mobile}
              renderMessage={(childMessage, index) => (
                <MessageBubble
                  key={`${childMessage.role}-${index}`}
                  message={childMessage}
                  provider={provider}
                  session={childSession}
                  mobile={mobile}
                />
              )}
            />
          );
        }
        // 并行子代理任务卡：标题=任务描述（多个子代理各自成卡、一眼可区分），
        // 折叠体=派发的 prompt + 子代理产出（markdown）。状态取自产出内容。
        const resultText = String(block.result || '').trim();
        const status = getSubagentResultStatusPresentation(resultText);
        return (
          <EventBlock
            tone="plan"
            icon={<BranchesOutlined />}
            title={`子代理 · ${block.description}`}
            status={status}
            collapsible
            defaultOpen={Boolean(resultText)}
            dense={mobile}
            aria-label={`子代理 ${block.description}`}
          >
            {block.prompt ? (
              <div className={evt.metaText} style={{ marginBottom: 'var(--space-5)', whiteSpace: 'pre-wrap' }}>
                {block.prompt.length > 400 ? `${block.prompt.slice(0, 400)}…` : block.prompt}
              </div>
            ) : null}
            {resultText ? (
              <div className={evt.prose}>
                <ImageReferenceContent
                  value={resultText}
                  images={renderedImages}
                  mobile={mobile}
                  markdown
                  markdownComponents={mdComponents}
                  missingPolicy={shouldPreserveMissingImageMarker(resultText, false, renderedImages.length) ? 'preserve-text' : 'badge'}
                  sessionImageMap={normalizedSessionImageMap}
                />
              </div>
            ) : null}
          </EventBlock>
        );
      }
      case 'tool':
        return (
          <ToolBlock
            name={block.name}
            body={block.body}
            result={block.result}
            images={renderedImages}
            projectPath={resolvedProjectPath}
            toolImageFallbackMap={toolImageFallbackMap}
            sessionImageMap={normalizedSessionImageMap}
            mobile={mobile}
            mdComponents={mdComponents}
            onOpenFile={handleOpenFile}
          />
        );
      case 'tool_group':
        return (
          <ToolGroupBlock
            items={block.items}
            images={renderedImages}
            projectPath={resolvedProjectPath}
            toolImageFallbackMap={toolImageFallbackMap}
            sessionImageMap={normalizedSessionImageMap}
            mobile={mobile}
            mdComponents={mdComponents}
            onOpenFile={handleOpenFile}
          />
        );
      case 'generic_tag': {
        if (block.orphanClose) {
          return <EventBlock tone="neutral" title={`/${block.name}`} collapsible={false} dense={mobile} aria-label={`标签 /${block.name}`} />;
        }
        const isMultiline = block.value.includes('\n');
        const preview = block.value.split('\n')[0].slice(0, 60) + (block.value.length > 60 ? '...' : '');
        return (
          <EventBlock tone="neutral" title={block.name} preview={isMultiline ? preview : undefined} collapsible={isMultiline} dense={mobile} flushBody aria-label={`标签 ${block.name}`}>
            {block.value ? <div className={`${evt.prose}${isMultiline ? ` ${evt.scroll}` : ''}`}>{block.value}</div> : null}
          </EventBlock>
        );
      }
    }
  }, [handleOpenFile, mdComponents, mobile, normalizedSessionImageMap, provider, renderedImages, resolvedProjectPath, session, toolImageFallbackMap]);

  const renderBlockList = useCallback((source: ProviderBlock[], variant: 'assistant' | 'user' | 'pending') => (
    source.map((block, index) => {
      const node = renderCanonicalBlock(block, variant);
      return node == null ? null : <Fragment key={`${block.kind}-${index}`}>{node}</Fragment>;
    })
  ), [renderCanonicalBlock]);

  const assistantBlocks = useMemo(() => toProviderBlocks(blocks), [blocks]);

  const handleMessageTap = (e: React.MouseEvent<HTMLDivElement>) => {
    if (!mobile) return;
    const target = e.target as HTMLElement | null;
    if (target?.closest('button, a, input, textarea, select, label, img, video, [role="button"], .ant-image, .ant-image-preview-root')) {
      return;
    }
    setMetaVisible((current) => !current);
  };

  const interruptText = getInterruptMarkerText(message.content);
  if (interruptText) {
    return (
      <div className={styles.interruptRow}>
        <span className={styles.interruptNote}>
          <StopOutlined />
          {interruptText}
        </span>
      </div>
    );
  }

  if (isUser) {
    return (
      <div ref={bubbleRootRef} className={`${styles.messageRow} ${styles.messageRowUser}`} data-chat-anchor-key={anchorId || `user-${message.timestamp || ""}`} data-chat-role="user">
        <div className={`${styles.messageWrapper} ${styles.messageWrapperUser}`} onClick={handleMessageTap}>
          <div className={`${styles.bubbleUser} ${hasStructuredUserBlocks ? styles.bubbleUserStructured : ''}`}>
            <ImageGallery images={galleryImages} />
            <UserDocumentAttachments documents={userDocuments.documents} />
            {hasStructuredUserBlocks ? (
              renderBlockList(assistantBlocks, 'user')
            ) : (
              messageText ? (
                <ImageReferenceContent
                  value={messageText}
                  images={renderedImages}
                  mobile={mobile}
                  markdownComponents={mdComponents}
                  missingPolicy={shouldPreserveMissingImageMarker(messageText, true, renderedImages.length) ? 'preserve-text' : 'badge'}
                  sessionImageMap={normalizedSessionImageMap}
                />
              ) : (
                renderedImages.length > 0 ? '已附加图片' : ''
              )
            )}
          </div>
          <MessageMetadata
            role={message.role}
            timestamp={message.timestamp}
            model={message.model}
            provider={showProviderMetadata ? provider : undefined}
            effort={message.effort}
            source={message.source}
            copyText={message.content}
            actionsVisible={metaVisible}
            onFork={onFork}
          />
        </div>
        {hasStructuredUserBlocks ? (
          <FileDrawer
            open={drawerOpen}
            tabs={tabs}
            activeKey={activeTab}
            onClose={() => setDrawerOpen(false)}
            onChangeTab={setActiveTab}
          />
        ) : null}
      </div>
    );
  }

  if (isErrorMessage(message.content)) {
    return (
      <div ref={bubbleRootRef} className={`${styles.messageRow} ${styles.messageRowAssistant} ${isFollowup ? styles.messageRowAssistantFollowup : ''}`} data-chat-anchor-key={anchorId || `assistant-${message.timestamp || ""}`} data-chat-role="assistant">
        {showAssistantAvatar ? (
          <Avatar size={32} shape="square" className={styles.avatarAi} style={{ background: 'var(--tint-danger)', border: '1px solid var(--bd-danger)' }}>
            <WarningOutlined style={{ color: 'var(--color-danger)', fontSize: 16 }} />
          </Avatar>
        ) : null}
        <div className={`${styles.messageWrapper} ${styles.messageWrapperAssistant}`} onClick={handleMessageTap}>
          <div className={styles.bubbleError}>{message.content}</div>
          <MessageMetadata
            role={message.role}
            timestamp={message.timestamp}
            model={message.model}
            provider={showProviderMetadata ? provider : undefined}
            effort={message.effort}
            source={message.source}
            metrics={message.metrics}
            copyText={message.content}
            actionsVisible={metaVisible}
          />
        </div>
      </div>
    );
  }

  if (message.pending) {
    const pendingStatusText = normalizePendingStatusText(message.statusText || '正在思考中', provider);
    const pendingProviderBlocks = toProviderBlocks(getRenderablePendingBlocks(blocks));
    const hasLiveDetail = hasRenderablePendingBlocks(blocks);

    return (
      <div ref={bubbleRootRef} className={`${styles.messageRow} ${styles.messageRowAssistant} ${isFollowup ? styles.messageRowAssistantFollowup : ''}`} data-chat-anchor-key={anchorId || `assistant-${message.timestamp || ""}`} data-chat-role="assistant">
        {showAssistantAvatar ? (
          <Avatar size={32} shape="square" className={`${styles.avatarAi} ${styles.avatarAiActive}`}>
            <ProviderIcon provider={provider} size={18} />
          </Avatar>
        ) : null}
        <div className={`${styles.messageWrapper} ${styles.messageWrapperAssistant}`} onClick={handleMessageTap}>
          <div className={`${styles.bubbleAssistant} ${styles.bubbleAssistantPending} ${!hasLiveDetail ? styles.bubbleAssistantPendingCompact : ''}`}>
            <div className={styles.pendingInline}>
              <span className={styles.srOnly}>{pendingStatusText}</span>
              <PendingStatusLine text={pendingStatusText} />
            </div>
            {hasLiveDetail ? (
              <div className={styles.pendingDetailBody}>
                {renderBlockList(pendingProviderBlocks, 'pending')}
              </div>
            ) : null}
          </div>
          <MessageMetadata
            role={message.role}
            timestamp={message.timestamp}
            model={message.model}
            provider={showProviderMetadata ? provider : undefined}
            effort={message.effort}
            source={message.source}
            metrics={message.metrics}
            progress={progress}
            copyText={message.content}
            actionsVisible={metaVisible}
          />
        </div>
        <FileDrawer
          open={drawerOpen}
          tabs={tabs}
          activeKey={activeTab}
          onClose={() => setDrawerOpen(false)}
          onChangeTab={setActiveTab}
        />
      </div>
    );
  }

  return (
    <div ref={bubbleRootRef} className={`${styles.messageRow} ${styles.messageRowAssistant} ${isFollowup ? styles.messageRowAssistantFollowup : ''}`} data-chat-anchor-key={anchorId || `assistant-${message.timestamp || ""}`} data-chat-role="assistant">
      {showAssistantAvatar ? (
        <Avatar size={32} shape="square" className={`${styles.avatarAi}${streaming ? ` ${styles.avatarAiActive}` : ''}`}>
          <ProviderIcon provider={provider} size={18} />
        </Avatar>
      ) : null}
      <div className={`${styles.messageWrapper} ${styles.messageWrapperAssistant}`} onClick={handleMessageTap}>
        <div className={styles.bubbleAssistant}>
          <ImageGallery images={galleryImages} />
          {renderBlockList(assistantBlocks, 'assistant')}
          {streaming ? <span className={styles.streamingCaret} aria-hidden="true" /> : null}
        </div>
        <MessageMetadata
          role={message.role}
          timestamp={message.timestamp}
          model={message.model}
          provider={showProviderMetadata ? provider : undefined}
          effort={message.effort}
          source={message.source}
          metrics={message.metrics}
          progress={progress}
          copyText={message.content}
          actionsVisible={metaVisible}
          onRetry={onRetry}
          onFork={onFork}
        />
      </div>
      <FileDrawer
        open={drawerOpen}
        tabs={tabs}
        activeKey={activeTab}
        onClose={() => setDrawerOpen(false)}
        onChangeTab={setActiveTab}
      />
    </div>
  );
};

export default memo(MessageBubble);
