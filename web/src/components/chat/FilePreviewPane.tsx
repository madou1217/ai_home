import { memo, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { message, Radio, Switch, Tooltip } from 'antd';
import HudSkeleton from '@/components/ui/HudSkeleton';
import { CheckOutlined, CopyOutlined, ReloadOutlined } from '@ant-design/icons';
import { useAuthorizedMediaUrl } from '@/hooks/useAuthorizedMediaUrl';
import { useContentMorph } from '@/hooks/use-content-morph';
import { useSpringPop } from '@/hooks/use-spring-pop';
import type {
  FileRequestError,
  FileTrustCandidate,
  FileTrustScope
} from '@/services/api';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import LiquidSegmented from '@/components/ui/LiquidSegmented';
import CodeSourceViewer from '@/components/code/CodeSourceViewer';
import UnifiedDiffViewer from '@/components/code/UnifiedDiffViewer';
import { writeClipboardText } from '@/utils/clipboard';
import AuthorizedMarkdownImage from './AuthorizedMarkdownImage';
import MessageMarkdown from './MessageMarkdown';
import {
  buildMarkdownImageSource,
  getFileParentPath,
  getDefaultPreviewMode,
  getFilePreviewKind,
  getPreviewLanguage,
  getPreviewLanguageLabel,
  getPreviewModeOptions,
  normalizeHtmlPreviewDocument,
  type FilePreviewMode
} from './file-preview-utils';
import {
  openHtmlPreviewWindow,
  type HtmlPreviewDevice
} from './html-preview-window';
import filePreviewStyles from './file-preview.module.css';
import bubbleStyles from './message-bubble.module.css';

// filePreviewInlineImage 与 markdownCarouselSlide 共选择器，归入 message-bubble 域；类名无交集，合并后引用行为不变
const styles = { ...filePreviewStyles, ...bubbleStyles };

interface Props {
  path: string;
  content?: string;
  mediaUrl?: string;
  loading?: boolean;
  error?: FileRequestError;
  trusting?: boolean;
  trustError?: string;
  projectPath?: string;
  worktreePath?: string;
  source?: string;
  mdPath?: string;
  hideLanguage?: boolean;
  onReload?: () => void;
  onTrust?: (scope: FileTrustScope) => void;
}

function getTextLineCount(content: string) {
  if (!content) return 0;
  return content.split(/\r\n|\r|\n/).length;
}

function formatTextBytes(content: string) {
  const bytes = new TextEncoder().encode(content).length;
  if (bytes < 1024) return `${bytes} B`;

  const kilobytes = bytes / 1024;
  if (kilobytes < 1024) return `${kilobytes.toFixed(kilobytes >= 10 ? 0 : 1)} KB`;

  const megabytes = kilobytes / 1024;
  return `${megabytes.toFixed(megabytes >= 10 ? 0 : 1)} MB`;
}

function getContentMeta(content: string | undefined, languageLabel: string, hideLanguage = false) {
  if (typeof content !== 'string') return hideLanguage ? '' : languageLabel;
  const stats = `${getTextLineCount(content)} 行 · ${formatTextBytes(content)}`;
  return hideLanguage ? stats : `${languageLabel} · ${stats}`;
}

function RenderedMarkdownPreview({ content, softWrap, mdPath, projectPath, worktreePath, source }: {
  content: string;
  softWrap: boolean;
  mdPath: string;
  projectPath?: string;
  worktreePath?: string;
  source?: string;
}) {
  const wrapClassName = softWrap ? styles.filePreviewCodeSoftWrap : styles.filePreviewCodeNoWrap;
  const components = useMemo(() => ({
    img({ _node, src, ...props }: any) {
      const finalSrc = buildMarkdownImageSource(String(src || ''), {
        baseDirectory: getFileParentPath(mdPath),
        projectPath,
        worktreePath,
        source
      });
      return (
        <AuthorizedMarkdownImage
          {...props}
          source={String(finalSrc || '')}
          className={styles.filePreviewInlineImage}
          alt={props.alt || ''}
        />
      );
    }
  }), [mdPath, projectPath, worktreePath, source]);

  return (
    <MessageMarkdown
      value={content}
      forceMarkdown
      components={components}
      className={`${styles.filePreviewMarkdown} ${wrapClassName}`}
    />
  );
}

function HtmlPreviewLauncher({ content, path }: { content: string; path: string }) {
  const previewDocument = useMemo(() => normalizeHtmlPreviewDocument(content), [content]);
  const title = path.split(/[\\/]/).pop() || 'HTML 预览';
  const openPreview = (device: HtmlPreviewDevice) => {
    openHtmlPreviewWindow(previewDocument, { device, title });
  };

  return (
    <section className={styles.filePreviewHtml} aria-label="HTML 独立预览">
      <header className={styles.filePreviewHtmlStatus}>
        <span className={`hud-led hud-led--ok ${styles.filePreviewHtmlStatusDot}`} aria-hidden />
        <strong>独立安全预览</strong>
        <span>脚本和网络资源可用；预览无法访问 AI Home 数据</span>
      </header>
      <div className={styles.filePreviewHtmlLauncher}>
        <div className={styles.filePreviewHtmlLauncherCopy}>
          <strong>选择预览设备</strong>
          <span>HTML 将在新标签页打开，可在页面内继续切换 PC 和手机视口。</span>
        </div>
        <div className={styles.filePreviewHtmlLauncherActions}>
          <Button type="primary" onClick={() => openPreview('desktop')}>PC 预览</Button>
          <Button onClick={() => openPreview('mobile')}>手机预览</Button>
        </div>
      </div>
    </section>
  );
}

function ImagePreview({ mediaUrl }: { mediaUrl: string }) {
  const [loadError, setLoadError] = useState(false);
  const media = useAuthorizedMediaUrl(mediaUrl);

  useEffect(() => setLoadError(false), [mediaUrl]);

  if (loadError || media.error) {
    return (
      <div className={styles.filePreviewState}>
        <InlineNote tone="error" description="请确认文件仍在当前项目目录内。">图片加载失败</InlineNote>
      </div>
    );
  }

  if (media.loading || !media.url) {
    return (
      <div className={styles.filePreviewState}>
        <HudSkeleton variant="code" count={8} compact label="正在读取图片" />
      </div>
    );
  }

  return (
    <div className={styles.filePreviewImageViewport}>
      <img
        src={media.url}
        alt=""
        className={styles.filePreviewImage}
        onError={() => setLoadError(true)}
      />
    </div>
  );
}

function RawMediaPreview({ mediaUrl }: { mediaUrl: string }) {
  const media = useAuthorizedMediaUrl(mediaUrl);
  return (
    <div className={styles.filePreviewRawMedia}>
      <div className={`hud-label ${styles.filePreviewRawMediaTitle}`}>原始图片文件</div>
      <div className={styles.filePreviewRawMediaText}>
        二进制内容不进入源码视图，直接打开原文件更可靠。
      </div>
      <Button size="small" href={media.url || undefined} disabled={!media.url} target="_blank" rel="noreferrer">
        打开原图
      </Button>
    </div>
  );
}

function ModeSelector({
  mode,
  modeOptions,
  onModeChange
}: {
  mode: FilePreviewMode;
  modeOptions: Array<{ label: string; value: FilePreviewMode }>;
  onModeChange: (mode: FilePreviewMode) => void;
}) {
  if (modeOptions.length > 1) {
    return (
      <LiquidSegmented
        size="xs"
        ariaLabel="文件预览模式"
        value={mode}
        onChange={(value) => onModeChange(value)}
        options={modeOptions}
      />
    );
  }

  const [singleOption] = modeOptions;
  if (!singleOption) return null;

  return (
    <span className={styles.filePreviewModePill} aria-label={`当前预览模式：${singleOption.label}`}>
      {singleOption.label}
    </span>
  );
}

function PreviewToolbar({
  content,
  languageLabel,
  hideLanguage,
  mode,
  modeOptions,
  softWrap,
  showWrap,
  onReload,
  onModeChange,
  onSoftWrapChange
}: {
  content?: string;
  languageLabel: string;
  hideLanguage?: boolean;
  mode: FilePreviewMode;
  modeOptions: Array<{ label: string; value: FilePreviewMode }>;
  softWrap: boolean;
  showWrap: boolean;
  onReload?: () => void;
  onModeChange: (mode: FilePreviewMode) => void;
  onSoftWrapChange: (softWrap: boolean) => void;
}) {
  const [copied, setCopied] = useState(false);
  const copyWrapRef = useRef<HTMLSpanElement>(null);
  useSpringPop(copyWrapRef, copied);
  const contentMeta = getContentMeta(content, languageLabel, hideLanguage);
  const canCopy = typeof content === 'string' && content.length > 0;

  const handleCopy = useCallback(() => {
    if (!canCopy || copied) return;
    writeClipboardText(content).then(() => {
      setCopied(true);
      message.success('内容已复制', 1);
      window.setTimeout(() => setCopied(false), 1800);
    }).catch(() => {
      message.error('复制失败');
    });
  }, [canCopy, content, copied]);

  return (
    <div className={styles.filePreviewToolbar}>
      <div className={styles.filePreviewMeta} title={contentMeta}>{contentMeta}</div>
      <div className={styles.filePreviewControls}>
        {canCopy ? (
          <Tooltip title={copied ? '已复制' : '复制全文'}>
            <span ref={copyWrapRef} style={{ display: 'inline-flex' }}>
              <Button
                size="small"
                type="text"
                aria-label="复制全文"
                icon={copied ? <CheckOutlined /> : <CopyOutlined />}
                onClick={handleCopy}
              />
            </span>
          </Tooltip>
        ) : null}
        {onReload ? (
          <Tooltip title="重新读取">
            <Button size="small" type="text" aria-label="刷新文件" icon={<ReloadOutlined />} onClick={onReload} />
          </Tooltip>
        ) : null}
        <ModeSelector
          mode={mode}
          modeOptions={modeOptions}
          onModeChange={onModeChange}
        />
        {showWrap ? (
          <Switch
            size="small"
            checked={softWrap}
            checkedChildren="换行"
            unCheckedChildren="不换"
            onChange={onSoftWrapChange}
          />
        ) : null}
      </div>
    </div>
  );
}

function FileTrustPrompt({
  filePath,
  candidates,
  trusting,
  trustError,
  onTrust
}: {
  filePath: string;
  candidates: FileTrustCandidate[];
  trusting: boolean;
  trustError: string;
  onTrust?: (scope: FileTrustScope) => void;
}) {
  const [selectedScope, setSelectedScope] = useState<FileTrustScope | undefined>(candidates[0]?.scope);
  const selectedCandidate = candidates.find((candidate) => candidate.scope === selectedScope);

  useEffect(() => {
    if (!candidates.some((candidate) => candidate.scope === selectedScope)) {
      setSelectedScope(candidates[0]?.scope);
    }
  }, [candidates, selectedScope]);

  if (candidates.length === 0) {
    return (
      <InlineNote tone="warning" description="文件位于用户主目录或系统根级范围。请将文件移动到更具体的文件夹后再预览。">
        此位置不能直接授权
      </InlineNote>
    );
  }

  return (
    <section className={`hud-panel ${styles.fileTrustCard}`} aria-label="文件夹信任授权">
      <div className={styles.fileTrustHeader}>
        <div className={styles.fileTrustTitle}>需要信任此文件位置</div>
        <div className={styles.fileTrustDescription}>
          该文件不在当前项目内。请选择允许 AI Home 只读预览的目录范围。
        </div>
      </div>
      <div className={styles.fileTrustTarget}>
        <span className="hud-label">目标文件</span>
        <code title={filePath}>{filePath}</code>
      </div>
      <Radio.Group
        className={styles.fileTrustOptions}
        value={selectedScope}
        onChange={(event) => setSelectedScope(event.target.value as FileTrustScope)}
      >
        {candidates.map((candidate) => (
          <Radio key={candidate.scope} value={candidate.scope} className={styles.fileTrustOption}>
            <span className={styles.fileTrustOptionContent}>
              <strong>{candidate.label}</strong>
              <code title={candidate.path}>{candidate.path}</code>
              <span>{candidate.description}</span>
            </span>
          </Radio>
        ))}
      </Radio.Group>
      {trustError ? <InlineNote tone="error" description={trustError}>授权失败</InlineNote> : null}
      <div className={styles.fileTrustFooter}>
        <span>确认后会保存到当前 Server 的文件预览白名单。</span>
        <Button
          type="primary"
          loading={trusting}
          disabled={!selectedCandidate}
          onClick={() => selectedCandidate && onTrust?.(selectedCandidate.scope)}
        >
          信任并预览
        </Button>
      </div>
    </section>
  );
}

function FilePreviewPane({
  path,
  content,
  mediaUrl,
  loading = false,
  error,
  trusting = false,
  trustError = '',
  projectPath,
  worktreePath,
  source,
  mdPath,
  hideLanguage = false,
  onReload,
  onTrust
}: Props) {
  const kind = getFilePreviewKind(path);
  const defaultMode = getDefaultPreviewMode(kind);
  const [mode, setMode] = useState<FilePreviewMode>(defaultMode);
  const [softWrap, setSoftWrap] = useState(kind === 'markdown');
  const contentBodyRef = useRef<HTMLDivElement>(null);
  const markdown = kind === 'markdown';
  const html = kind === 'html';
  const language = getPreviewLanguage(path);
  const languageLabel = getPreviewLanguageLabel(path);
  const isDiffFile = language === 'diff';
  const modeOptions = getPreviewModeOptions(kind);
  const previewMode = markdown || html ? mode : 'source';
  useContentMorph(contentBodyRef, `${kind}:${previewMode}`);
  const waitingForContent = loading || (kind === 'image'
    ? (!mediaUrl && !error)
    : (typeof content !== 'string' && !error));

  useEffect(() => {
    setMode(defaultMode);
    setSoftWrap(kind === 'markdown');
  }, [defaultMode, kind, path]);

  if (waitingForContent) {
    return (
      <div className={styles.filePreviewPane}>
        <PreviewToolbar
          languageLabel={languageLabel}
          hideLanguage={hideLanguage}
          mode={mode}
          modeOptions={modeOptions}
          softWrap={softWrap}
          showWrap={false}
          onReload={onReload}
          onModeChange={setMode}
          onSoftWrapChange={setSoftWrap}
        />
        <div style={{ padding: '12px 14px', flex: 1, overflow: 'hidden' }}>
          <HudSkeleton variant="code" count={12} compact label="正在读取文件内容" />
        </div>
      </div>
    );
  }

  if (error) {
    const authorization = error.authorization;
    return (
      <div className={styles.filePreviewPane}>
        <PreviewToolbar
          languageLabel={languageLabel}
          hideLanguage={hideLanguage}
          mode={mode}
          modeOptions={modeOptions}
          softWrap={softWrap}
          showWrap={false}
          onReload={onReload}
          onModeChange={setMode}
          onSoftWrapChange={setSoftWrap}
        />
        <div className={styles.filePreviewState}>
          {authorization?.required ? (
            <FileTrustPrompt
              filePath={authorization.filePath || path}
              candidates={authorization.candidates || []}
              trusting={trusting}
              trustError={trustError}
              onTrust={onTrust}
            />
          ) : (
            <InlineNote tone="error" description={error.message}>文件读取失败</InlineNote>
          )}
        </div>
      </div>
    );
  }

  if (kind === 'image') {
    return (
      <div className={styles.filePreviewPane}>
        <PreviewToolbar
          languageLabel={languageLabel}
          hideLanguage={hideLanguage}
          mode={mode}
          modeOptions={modeOptions}
          softWrap={softWrap}
          showWrap={false}
          onReload={onReload}
          onModeChange={setMode}
          onSoftWrapChange={setSoftWrap}
        />
        {mediaUrl ? (
          mode === 'image' ? <ImagePreview mediaUrl={mediaUrl} /> : (
            <div className={`${styles.filePreviewViewport} aih-fade-in`}>
              <RawMediaPreview mediaUrl={mediaUrl} />
            </div>
          )
        ) : (
          <div className={styles.filePreviewState}>
            <InlineNote tone="error">图片预览地址缺失</InlineNote>
          </div>
        )}
      </div>
    );
  }

  const fileContent = content || '';

  return (
    <div className={styles.filePreviewPane}>
      <PreviewToolbar
        content={fileContent}
        languageLabel={languageLabel}
        hideLanguage={hideLanguage}
        mode={mode}
        modeOptions={modeOptions}
        softWrap={softWrap}
        showWrap={!html || mode === 'source'}
        onReload={onReload}
        onModeChange={setMode}
        onSoftWrapChange={setSoftWrap}
      />
      <div ref={contentBodyRef} style={{ display: 'flex', flexDirection: 'column', flex: 1, minHeight: 0, overflow: 'hidden' }}>
        {html && previewMode === 'rendered' ? (
          <HtmlPreviewLauncher content={fileContent} path={path} />
        ) : previewMode === 'rendered' ? (
          <div key="rendered" className={`${styles.filePreviewViewport} aih-fade-in`}>
            <RenderedMarkdownPreview
              content={fileContent}
              softWrap={softWrap}
              mdPath={mdPath || path}
              projectPath={projectPath}
              worktreePath={worktreePath}
              source={source}
            />
          </div>
        ) : isDiffFile ? (
          <div key="diff" className={`${styles.filePreviewCodeFlush} aih-fade-in`}>
            <UnifiedDiffViewer diff={fileContent} filePath={path} softWrap={softWrap} skin="hud" />
          </div>
        ) : (
          <div key="source" className={`${styles.filePreviewCodeFlush} aih-fade-in`}>
            <CodeSourceViewer content={fileContent} language={language} softWrap={softWrap} skin="hud" />
          </div>
        )}
      </div>
    </div>
  );
}

export default memo(FilePreviewPane);
