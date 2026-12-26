import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Empty, Select, Switch, Tag, Tooltip } from 'antd';
import HudSkeleton from '@/components/ui/HudSkeleton';
import { BranchesOutlined, EyeOutlined, ReloadOutlined } from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import FileTypeIcon from '@/components/chat/FileTypeIcon';
import UnifiedDiffViewer from '@/components/code/UnifiedDiffViewer';
import HudStateView from '@/components/hud/HudStateView';
import InlineNote from '@/components/ui/InlineNote';
import { gitReviewAPI } from '@/services/api';
import type { GitChangedFile, GitSummary, GitWorktree } from '@/services/api';
import styles from '../project-workbench.module.css';
import CheckpointList from './CheckpointList';

interface Props {
  projectPath: string;
  worktreePath?: string;
  worktrees?: GitWorktree[];
  onSelectWorktree?: (worktreePath: string) => void;
  onOpenFile?: (relPath: string) => void;
  mobile?: boolean;
  registerRefresh?: (refresh: () => void) => void;
  onSummaryChange?: (summary: GitSummary | null) => void;
  sessionId?: string;
}

function splitFilePath(fullPath: string): { name: string; dir: string } {
  const slash = fullPath.lastIndexOf('/');
  if (slash < 0) return { name: fullPath, dir: '' };
  return { name: fullPath.slice(slash + 1), dir: fullPath.slice(0, slash) };
}

function statusTone(file: GitChangedFile): 'warn' | 'ok' | 'err' | 'info' | 'violet' {
  if (file.untracked || file.status.includes('?')) return 'info';
  if (file.status.includes('D')) return 'err';
  if (file.status.includes('A')) return 'ok';
  if (file.status.includes('R') || file.status.includes('C')) return 'violet';
  return 'warn';
}

function worktreeLabel(wt: GitWorktree): string {
  const branch = wt.detached ? `detached@${(wt.head || '').slice(0, 7)}` : (wt.branch || 'HEAD');
  const tag = wt.main ? '主' : 'WT';
  const dir = wt.path.split(/[\\/]/).pop() || wt.path;
  return `${branch} (${tag} · ${dir})`;
}

export default function ReviewPanel(props: Props) {
  return <ProjectReview key={`${props.projectPath}::${props.worktreePath || ''}`} {...props} />;
}

function ProjectReview({
  projectPath,
  worktreePath,
  worktrees = [],
  onSelectWorktree,
  onOpenFile,
  mobile,
  registerRefresh,
  onSummaryChange,
  sessionId,
}: Props) {
  const isLinkedWorktree = Boolean(worktreePath && worktreePath !== projectPath);
  const [summary, setSummary] = useState<GitSummary | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState('');
  const [notRepo, setNotRepo] = useState(false);
  const [selected, setSelected] = useState<{ file: GitChangedFile; staged: boolean } | null>(null);
  const [diff, setDiff] = useState('');
  const [diffLoading, setDiffLoading] = useState(false);
  const [softWrap, setSoftWrap] = useState(false);
  const [truncated, setTruncated] = useState(false);

  const summarySeq = useRef(0);
  const diffSeq = useRef(0);
  const hasLoadedRef = useRef(false);
  const [revision, setRevision] = useState(0);

  const refresh = useCallback(async () => {
    const seq = ++summarySeq.current;
    if (!hasLoadedRef.current) setLoading(true);
    else setRefreshing(true);
    setError('');
    try {
      const next = await gitReviewAPI.summary(projectPath, isLinkedWorktree ? worktreePath : undefined);
      if (seq !== summarySeq.current) return;
      hasLoadedRef.current = true;
      setSummary(next);
      setNotRepo(false);
    } catch (err) {
      if (seq !== summarySeq.current) return;
      const payload = (err as { response?: { data?: { error?: string; message?: string } } } | null)?.response?.data;
      const message = String(payload?.message || (err as Error)?.message || err);
      const isNotRepo = payload?.error === 'not_a_git_repository' || /not a git repository/i.test(message);
      setNotRepo(isNotRepo);
      if (isNotRepo) setSummary(null);
      setError(isNotRepo ? '' : message);
    } finally {
      if (seq === summarySeq.current) {
        setLoading(false);
        setRefreshing(false);
      }
    }
  }, [projectPath, isLinkedWorktree, worktreePath]);

  useEffect(() => {
    void refresh();
  }, [refresh]);

  const refreshAll = useCallback(() => {
    setRevision((value) => value + 1);
    void refresh();
  }, [refresh]);

  useEffect(() => {
    registerRefresh?.(refreshAll);
  }, [registerRefresh, refreshAll]);

  useEffect(() => {
    onSummaryChange?.(summary);
  }, [onSummaryChange, summary]);

  const groups = useMemo(() => {
    const files = summary?.files || [];
    return [
      { key: 'staged', title: '已暂存', files: files.filter((f) => f.staged && !f.untracked), staged: true },
      { key: 'unstaged', title: '未暂存', files: files.filter((f) => f.unstaged && !f.untracked), staged: false },
      { key: 'untracked', title: '未跟踪', files: files.filter((f) => f.untracked), staged: false },
    ].filter((g) => g.files.length > 0);
  }, [summary]);

  const selectFile = useCallback(async (file: GitChangedFile, staged: boolean) => {
    const seq = ++diffSeq.current;
    setSelected({ file, staged });
    setDiffLoading(true);
    setDiff('');
    try {
      const result = await gitReviewAPI.diff(
        projectPath,
        file.path,
        staged,
        isLinkedWorktree ? worktreePath : undefined
      );
      if (seq !== diffSeq.current) return;
      setDiff(result.content);
      setTruncated(result.truncated);
    } catch (err) {
      if (seq !== diffSeq.current) return;
      setDiff(`无法加载 diff: ${String((err as Error)?.message || err)}`);
      setTruncated(false);
    } finally {
      if (seq === diffSeq.current) setDiffLoading(false);
    }
  }, [projectPath, isLinkedWorktree, worktreePath]);

  const activeWorktreeValue = useMemo(() => {
    if (isLinkedWorktree && worktreePath) return worktreePath;
    const match = worktrees.find((wt) => wt.path === projectPath) || worktrees.find((wt) => wt.main) || worktrees[0];
    return match?.path || '';
  }, [isLinkedWorktree, worktreePath, worktrees, projectPath]);

  const showWorktreeSwitcher = worktrees.length > 1 && Boolean(onSelectWorktree);

  const diffView = (
    <section className={`${styles.diffPane} ${selected ? '' : styles.diffPaneEmpty}`}>
      {!selected ? (
        <HudStateView
          compact
          code="REVIEW // DIFF"
          title="选择变更文件查看 Diff"
          description="支持双栏行号、增删高亮与语法着色。"
        />
      ) : diffLoading ? (
        <div className={styles.filesSkeletonPad}>
          <HudSkeleton variant="code" count={10} compact label="正在读取 Diff" />
        </div>
      ) : (
        <div key={selected.file.path} className={styles.diffContentEnter}>
          <div className={styles.diffHeader}>
            {mobile ? <Button size="small" onClick={() => setSelected(null)}>返回</Button> : null}
            <span className={styles.diffHeaderPath} title={selected.file.path}>{selected.file.path}</span>
            <div className={styles.diffHeaderActions}>
              {truncated ? <Tag color="orange">已截断</Tag> : null}
              {onOpenFile && !selected.file.status.includes('D') ? (
                <Tooltip title="在文件面板中预览全文">
                  <Button
                    type="text"
                    size="small"
                    icon={<EyeOutlined />}
                    aria-label="预览全文"
                    onClick={() => onOpenFile(selected.file.path)}
                  />
                </Tooltip>
              ) : null}
              <Switch
                size="small"
                checked={softWrap}
                checkedChildren="换行"
                unCheckedChildren="不换"
                onChange={setSoftWrap}
              />
            </div>
          </div>
          {selected.file.untracked ? (
            <div className={styles.diffUntrackedBox}>
              <InlineNote
                tone="info"
                action={onOpenFile ? (
                  <Button size="small" type="link" onClick={() => onOpenFile(selected.file.path)}>
                    打开预览
                  </Button>
                ) : undefined}
              >
                未跟踪文件尚无 Git diff，可直接预览全文内容。
              </InlineNote>
            </div>
          ) : (
            <UnifiedDiffViewer
              diff={diff}
              filePath={selected.file.path}
              softWrap={softWrap}
              skin="hud"
            />
          )}
        </div>
      )}
    </section>
  );

  if (mobile && selected) return <div className={styles.reviewMobileDiff}>{diffView}</div>;

  return (
    <div className={styles.reviewPanel}>
      <aside
        className={`${styles.reviewSidebar} aih-refresh-surface`}
        data-refreshing={refreshing ? 'true' : undefined}
      >
        {!onSummaryChange ? (
          <div className={styles.reviewHeader}>
            <div className={styles.reviewBranch}>
              <BranchesOutlined />
              <strong>{summary?.branch || 'Git'}</strong>
            </div>
            <Button type="text" size="small" icon={<ReloadOutlined />} onClick={refreshAll} />
          </div>
        ) : null}

        {showWorktreeSwitcher ? (
          <div className={styles.worktreeSwitcherRow}>
            <BranchesOutlined className={styles.worktreeSwitcherIcon} />
            <Select
              size="small"
              className={styles.worktreeSelect}
              value={activeWorktreeValue || undefined}
              onChange={(nextPath) => {
                setSelected(null);
                setDiff('');
                const isMain = nextPath === projectPath;
                onSelectWorktree?.(isMain ? '' : nextPath);
              }}
              options={worktrees
                .filter((wt) => !wt.bare && !wt.prunable)
                .map((wt) => ({
                  value: wt.path,
                  label: worktreeLabel(wt),
                  title: `${wt.branch || 'HEAD'} · ${wt.path}`,
                }))}
              aria-label="切换 Git Worktree 预览"
            />
          </div>
        ) : null}

        {summary?.upstream ? (
          <div className={styles.reviewUpstream}>
            <span>{summary.upstream}</span>
            <span className={styles.reviewUpstreamCounts}>↑{summary.ahead} ↓{summary.behind}</span>
          </div>
        ) : null}

        {loading && !summary ? (
          <div className={styles.filesSkeletonPad}>
            <HudSkeleton variant="list" count={6} compact label="正在读取 Git 变更" />
          </div>
        ) : null}
        {error ? <InlineNote tone="error" description={error}>无法读取 Git 状态</InlineNote> : null}
        {!loading && !error && notRepo ? (
          <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="当前目录不是 Git 仓库" />
        ) : null}
        {!loading && !error && !notRepo && groups.length === 0 ? (
          <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="工作区无变更" />
        ) : null}

        <div className={styles.reviewGroups}>
          {groups.map((group) => (
            <section key={group.key}>
              <div className={styles.reviewGroupTitle}>
                <span>{group.title}</span>
                <span className={styles.reviewGroupCount}>{group.files.length}</span>
              </div>
              {group.files.map((file) => {
                const { name, dir } = splitFilePath(file.path);
                const tone = statusTone(file);
                const active = selected?.file.path === file.path && selected.staged === group.staged;
                return (
                  <div
                    key={`${group.key}:${file.path}`}
                    className={`${styles.reviewFileRow} ${active ? styles.reviewFileActive : ''}`}
                  >
                    <button
                      type="button"
                      className={styles.reviewFile}
                      onClick={() => {
                        void selectFile(file, group.staged);
                      }}
                      title={file.path}
                    >
                      <FileTypeIcon filePath={file.path} size="small" />
                      <span className={styles.reviewFileText}>
                        <span className={styles.reviewFileName}>{name}</span>
                        {dir ? <span className={styles.reviewFileDir}>{dir}</span> : null}
                      </span>
                      <span className={styles.gitStatusMicro} data-tone={tone}>
                        {file.untracked ? '??' : (file.status.trim() || 'M')}
                      </span>
                    </button>
                    {onOpenFile && !file.status.includes('D') ? (
                      <Tooltip title="预览全文">
                        <button
                          type="button"
                          className={styles.reviewFileQuickOpen}
                          aria-label={`预览 ${file.path}`}
                          onClick={(event) => {
                            event.stopPropagation();
                            onOpenFile(file.path);
                          }}
                        >
                          <EyeOutlined />
                        </button>
                      </Tooltip>
                    ) : null}
                  </div>
                );
              })}
            </section>
          ))}
        </div>

        <CheckpointList
          key={`${sessionId || ''}:${effectiveKey(projectPath, worktreePath)}`}
          sessionId={isLinkedWorktree ? undefined : sessionId}
          revision={revision}
          onRestored={refreshAll}
        />
      </aside>
      {diffView}
    </div>
  );
}

function effectiveKey(projectPath: string, worktreePath?: string) {
  return worktreePath && worktreePath !== projectPath ? worktreePath : projectPath;
}
