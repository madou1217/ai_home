import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Empty, Input, message, Tooltip, Tree } from 'antd';
import HudSkeleton from '@/components/ui/HudSkeleton';
import type { TreeDataNode } from 'antd';
import {
  BranchesOutlined,
  CopyOutlined,
  EyeInvisibleOutlined,
  EyeOutlined,
  FolderOpenOutlined,
  FolderOutlined,
  LeftOutlined,
  MinusSquareOutlined,
  ReloadOutlined,
  SearchOutlined,
} from '@ant-design/icons';
import FilePreviewPane from '@/components/chat/FilePreviewPane';
import FileTypeIcon from '@/components/chat/FileTypeIcon';
import {
  buildFileMediaUrl,
  getFilePreviewKind,
  getPreviewLanguageLabel,
} from '@/components/chat/file-preview-utils';
import { fsAPI, parseFileRequestError } from '@/services/api';
import type { FileRequestError, FileTreeEntry, GitChangedFile, GitWorktree } from '@/services/api';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import { writeClipboardText } from '@/utils/clipboard';
import styles from '../project-workbench.module.css';

export interface ExternalFilePreview {
  path: string;
  relPath: string;
  loading: boolean;
  content?: string;
  error?: FileRequestError;
  mediaUrl?: string;
}

interface Props {
  projectPath: string;
  worktreePath?: string;
  worktrees?: GitWorktree[];
  onSelectWorktree?: (worktreePath: string) => void;
  gitFiles?: GitChangedFile[];
  previewRequest?: { path: string; seq: number } | null;
  mobile?: boolean;
  registerRefresh?: (refresh: () => void) => void;
  externalPreview?: boolean;
  onExternalPreviewChange?: (snapshot: ExternalFilePreview | null) => void;
  registerPreviewCloser?: (close: () => void) => void;
}

interface FilePreviewState {
  path: string;
  relPath: string;
  loading: boolean;
  content?: string;
  error?: FileRequestError;
}

function statusBadgeTone(status: string, untracked: boolean): 'warn' | 'ok' | 'err' | 'info' | 'violet' {
  if (untracked || status.includes('?')) return 'info';
  if (status.includes('D')) return 'err';
  if (status.includes('A')) return 'ok';
  if (status.includes('R') || status.includes('C')) return 'violet';
  return 'warn';
}

function statusShortLabel(file: GitChangedFile): string {
  if (file.untracked) return '??';
  const trimmed = file.status.trim();
  return trimmed || 'M';
}

function entryToTreeNode(entry: FileTreeEntry, parentPath: string): TreeDataNode {
  const key = parentPath ? `${parentPath}/${entry.name}` : entry.name;
  return {
    key,
    title: entry.name,
    isLeaf: entry.type === 'file',
    icon: entry.type === 'directory' ? undefined : <FileTypeIcon filePath={entry.name} size="small" />,
  };
}

function filterTreeNodes(nodes: TreeDataNode[], query: string): TreeDataNode[] {
  const needle = query.trim().toLowerCase();
  if (!needle) return nodes;
  const result: TreeDataNode[] = [];
  for (const node of nodes) {
    const titleText = typeof node.title === 'string' ? node.title : String(node.key);
    const keyText = String(node.key).toLowerCase();
    const childMatches = node.children ? filterTreeNodes(node.children, needle) : [];
    if (titleText.toLowerCase().includes(needle) || keyText.includes(needle) || childMatches.length > 0) {
      result.push(childMatches.length > 0 ? { ...node, children: childMatches } : node);
    }
  }
  return result;
}

function updateTreeChildren(nodes: TreeDataNode[], parentKey: string, children: TreeDataNode[]): TreeDataNode[] {
  return nodes.map((node) => {
    if (String(node.key) === parentKey) return { ...node, children };
    if (node.children) return { ...node, children: updateTreeChildren(node.children, parentKey, children) };
    return node;
  });
}

export default function FilesPanel(props: Props) {
  return <ProjectFiles key={`${props.projectPath}::${props.worktreePath || ''}`} {...props} />;
}

function ProjectFiles({
  projectPath,
  worktreePath,
  worktrees = [],
  onSelectWorktree,
  gitFiles = [],
  previewRequest,
  mobile,
  registerRefresh,
  externalPreview = false,
  onExternalPreviewChange,
  registerPreviewCloser,
}: Props) {
  const effectiveRoot = worktreePath || projectPath;
  const isLinkedWorktree = Boolean(worktreePath && worktreePath !== projectPath);
  const activeWorktree = useMemo(
    () => worktrees.find((wt) => wt.path === effectiveRoot) || null,
    [worktrees, effectiveRoot]
  );

  const [treeData, setTreeData] = useState<TreeDataNode[]>([]);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [showHidden, setShowHidden] = useState(false);
  const [filterText, setFilterText] = useState('');
  const [expandedKeys, setExpandedKeys] = useState<React.Key[]>([]);
  const [preview, setPreview] = useState<FilePreviewState | null>(null);
  const [selectedKeys, setSelectedKeys] = useState<string[]>([]);
  const requestSeq = useRef(0);
  const treeSeq = useRef(0);
  const hasLoadedRef = useRef(false);
  const lastPreviewSeqRef = useRef(0);
  const [treeError, setTreeError] = useState('');

  const gitStatusByPath = useMemo(() => {
    const map = new Map<string, GitChangedFile>();
    for (const file of gitFiles) {
      map.set(file.path, file);
    }
    return map;
  }, [gitFiles]);

  const loadDir = useCallback(async (dirPath: string): Promise<TreeDataNode[]> => {
    const result = await fsAPI.tree(projectPath, dirPath, {
      showHidden,
      worktreePath: isLinkedWorktree ? worktreePath : undefined,
    });
    return result.entries.map((entry) => entryToTreeNode(entry, dirPath));
  }, [projectPath, showHidden, isLinkedWorktree, worktreePath]);

  const loadRoot = useCallback(async (options?: { silent?: boolean }) => {
    const seq = ++treeSeq.current;
    if (!hasLoadedRef.current) setLoading(true);
    else if (!options?.silent) setRefreshing(true);
    setTreeError('');
    try {
      const nodes = await loadDir('');
      if (seq !== treeSeq.current) return;
      hasLoadedRef.current = true;
      setTreeData(nodes);
    } catch (error) {
      if (seq === treeSeq.current) setTreeError(parseFileRequestError(error).message);
    } finally {
      if (seq === treeSeq.current) {
        setLoading(false);
        setRefreshing(false);
      }
    }
  }, [loadDir]);

  useEffect(() => {
    void loadRoot();
  }, [loadRoot]);

  useEffect(() => {
    registerRefresh?.(() => {
      void loadRoot();
    });
  }, [registerRefresh, loadRoot]);

  const onLoadData = useCallback(async (node: TreeDataNode) => {
    if (node.children?.length) return;
    const seq = treeSeq.current;
    try {
      const children = await loadDir(String(node.key));
      if (seq === treeSeq.current) {
        setTreeData((prev) => updateTreeChildren(prev, String(node.key), children));
      }
    } catch (error) {
      if (seq === treeSeq.current) setTreeError(parseFileRequestError(error).message);
    }
  }, [loadDir]);

  const openFilePreview = useCallback(async (relPath: string) => {
    const normalizedRel = relPath.replace(/^\/+/, '');
    const absolutePath = `${effectiveRoot}/${normalizedRel}`;
    setSelectedKeys([normalizedRel]);
    const seq = ++requestSeq.current;
    setPreview({ path: absolutePath, relPath: normalizedRel, loading: true });
    try {
      if (getFilePreviewKind(normalizedRel) === 'image') {
        await fsAPI.checkAccess(absolutePath, projectPath, undefined, isLinkedWorktree ? worktreePath : undefined);
        if (requestSeq.current !== seq) return;
        setPreview({ path: absolutePath, relPath: normalizedRel, loading: false });
        return;
      }
      const result = await fsAPI.read(absolutePath, projectPath, undefined, isLinkedWorktree ? worktreePath : undefined);
      if (requestSeq.current !== seq) return;
      setPreview({ path: absolutePath, relPath: normalizedRel, loading: false, content: result.content });
    } catch (error) {
      if (requestSeq.current !== seq) return;
      setPreview({ path: absolutePath, relPath: normalizedRel, loading: false, error: parseFileRequestError(error) });
    }
  }, [effectiveRoot, projectPath, isLinkedWorktree, worktreePath]);

  useEffect(() => {
    if (!previewRequest || previewRequest.seq === lastPreviewSeqRef.current) return;
    lastPreviewSeqRef.current = previewRequest.seq;
    void openFilePreview(previewRequest.path);
  }, [previewRequest, openFilePreview]);

  const onSelect = useCallback((_: unknown, info: { node: TreeDataNode }) => {
    const node = info.node;
    if (!node.isLeaf) return;
    void openFilePreview(String(node.key));
  }, [openFilePreview]);

  const visibleTreeData = useMemo(
    () => filterTreeNodes(treeData, filterText),
    [treeData, filterText]
  );

  const renderTitle = useCallback((node: TreeDataNode) => {
    const relPath = String(node.key);
    const label = typeof node.title === 'string' ? node.title : relPath.split('/').pop() || relPath;
    const change = node.isLeaf ? gitStatusByPath.get(relPath) : undefined;
    if (!change) {
      return <span className={styles.filesTreeNodeTitle} title={relPath}>{label}</span>;
    }
    const tone = statusBadgeTone(change.status, change.untracked);
    return (
      <span className={styles.filesTreeNodeTitle} title={`${relPath} (${statusShortLabel(change)})`}>
        <span className={styles.filesTreeNodeName} data-tone={tone}>{label}</span>
        <span className={styles.gitStatusMicro} data-tone={tone}>{statusShortLabel(change)}</span>
      </span>
    );
  }, [gitStatusByPath]);

  const mediaUrlForPreview = preview && getFilePreviewKind(preview.path) === 'image'
    ? buildFileMediaUrl(preview.path, projectPath, undefined, isLinkedWorktree ? worktreePath : undefined)
    : undefined;

  useEffect(() => {
    registerPreviewCloser?.(() => {
      requestSeq.current += 1;
      setPreview(null);
      setSelectedKeys([]);
    });
  }, [registerPreviewCloser]);

  useEffect(() => {
    if (!externalPreview || !onExternalPreviewChange) return;
    if (!preview) {
      onExternalPreviewChange(null);
      return;
    }
    onExternalPreviewChange({
      path: preview.path,
      relPath: preview.relPath,
      loading: preview.loading,
      content: preview.content,
      error: preview.error,
      mediaUrl: mediaUrlForPreview,
    });
  }, [externalPreview, mediaUrlForPreview, onExternalPreviewChange, preview]);

  if (mobile && preview) {
    return (
      <div className={styles.filesMobilePreview}>
        <div className={styles.filesMobilePreviewHeader}>
          <Button size="small" icon={<LeftOutlined />} onClick={() => setPreview(null)}>返回</Button>
          <span className={styles.filesMobilePreviewTitle}>{preview.relPath}</span>
        </div>
        <FilePreviewPane
          path={preview.path}
          content={preview.content}
          mediaUrl={mediaUrlForPreview}
          loading={preview.loading}
          error={preview.error}
          projectPath={projectPath}
          worktreePath={isLinkedWorktree ? worktreePath : undefined}
          onReload={() => void openFilePreview(preview.relPath)}
        />
      </div>
    );
  }

  return (
    <div className={styles.filesPanel}>
      <div
        className={`${styles.filesTree} aih-refresh-surface`}
        data-refreshing={refreshing ? 'true' : undefined}
      >
        {!registerRefresh ? (
          <div className={styles.filesTreeHeader}>
            <strong>文件</strong>
            <Button type="text" size="small" icon={<ReloadOutlined />} onClick={() => void loadRoot()} />
          </div>
        ) : null}

        {isLinkedWorktree ? (
          <div className={styles.worktreeActiveBar}>
            <span className={styles.worktreeActiveText} title={effectiveRoot}>
              <BranchesOutlined />
              <span>WT · {activeWorktree?.branch || 'HEAD'}</span>
            </span>
            {onSelectWorktree ? (
              <Button
                type="link"
                size="small"
                className={styles.worktreeResetBtn}
                onClick={() => onSelectWorktree('')}
              >
                回主目录
              </Button>
            ) : null}
          </div>
        ) : null}

        <div className={styles.filesControls}>
          <Input
            allowClear
            size="small"
            prefix={<SearchOutlined />}
            placeholder="筛选已加载文件…"
            value={filterText}
            onChange={(event) => setFilterText(event.target.value)}
            className={styles.filesFilterInput}
            aria-label="筛选文件"
          />
          <Tooltip title={showHidden ? '隐藏点文件' : '显示点文件 (.env / .github)'}>
            <Button
              type="text"
              size="small"
              aria-label={showHidden ? '隐藏点文件' : '显示点文件'}
              icon={showHidden ? <EyeOutlined /> : <EyeInvisibleOutlined />}
              className={showHidden ? styles.filesControlActive : undefined}
              onClick={() => setShowHidden((prev) => !prev)}
            />
          </Tooltip>
          <Tooltip title="全部折叠">
            <Button
              type="text"
              size="small"
              aria-label="折叠全部目录"
              disabled={expandedKeys.length === 0}
              icon={<MinusSquareOutlined />}
              onClick={() => setExpandedKeys([])}
            />
          </Tooltip>
        </div>

        {loading && treeData.length === 0 ? (
          <div className={styles.filesSkeletonPad}>
            <HudSkeleton variant="list" count={10} compact label="正在读取文件树" />
          </div>
        ) : treeError ? (
          <InlineNote
            tone="error"
            description={treeError}
            action={<Button type="link" size="small" onClick={() => void loadRoot()}>重试</Button>}
          >
            无法读取文件树
          </InlineNote>
        ) : treeData.length === 0 ? (
          <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="空项目" />
        ) : visibleTreeData.length === 0 ? (
          <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="无匹配文件" />
        ) : (
          <Tree.DirectoryTree
            treeData={visibleTreeData}
            loadData={onLoadData}
            selectedKeys={selectedKeys}
            expandedKeys={expandedKeys}
            onExpand={(keys) => setExpandedKeys(keys)}
            onSelect={onSelect}
            titleRender={renderTitle}
            icon={(nodeProps: { expanded?: boolean }) => (
              nodeProps.expanded ? <FolderOpenOutlined /> : <FolderOutlined />
            )}
            showLine={false}
            blockNode
            className={styles.filesTreeBody}
          />
        )}
      </div>

      {!externalPreview && preview ? (
        <div className={styles.filesPreviewOverlay}>
          <div className={styles.filesPreviewBar}>
            <Button type="text" size="small" icon={<LeftOutlined />} onClick={() => setPreview(null)}>
              返回
            </Button>
            <span className={styles.filesPreviewName} title={preview.path}>
              {preview.relPath}
            </span>
            <span className={styles.filesPreviewLang}>{getPreviewLanguageLabel(preview.path)}</span>
            <Tooltip title="复制相对路径">
              <Button
                type="text"
                size="small"
                aria-label="复制文件路径"
                icon={<CopyOutlined />}
                onClick={() => {
                  void writeClipboardText(preview.relPath)
                    .then(() => message.success('路径已复制', 1))
                    .catch(() => message.error('复制失败'));
                }}
              />
            </Tooltip>
          </div>
          <FilePreviewPane
            path={preview.path}
            content={preview.content}
            mediaUrl={mediaUrlForPreview}
            loading={preview.loading}
            error={preview.error}
            projectPath={projectPath}
            worktreePath={isLinkedWorktree ? worktreePath : undefined}
            hideLanguage
            onReload={() => void openFilePreview(preview.relPath)}
          />
        </div>
      ) : null}
    </div>
  );
}
