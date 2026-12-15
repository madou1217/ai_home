import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Empty, Spin, Tag } from 'antd';
import { BranchesOutlined, ReloadOutlined } from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import FileTypeIcon from '@/components/chat/FileTypeIcon';
import { gitReviewAPI } from '@/services/api';
import type { GitChangedFile, GitSummary } from '@/services/api';
import styles from '../project-workbench.module.css';
import InlineNote from '@/components/ui/InlineNote';
import CheckpointList from './CheckpointList';

interface Props {
  projectPath: string;
  mobile?: boolean;
  // 三栏栏工具行集成：刷新动作与分支 chip 上移到栏头，传入后即隐藏面板内标题栏。
  registerRefresh?: (refresh: () => void) => void;
  onSummaryChange?: (summary: GitSummary | null) => void;
  /** 当前会话的 canonical id：有则显示每轮检查点与撤销。 */
  sessionId?: string;
}

export default function ReviewPanel(props: Props) {
  return <ProjectReview key={props.projectPath} {...props} />;
}

function ProjectReview({ projectPath, mobile, registerRefresh, onSummaryChange, sessionId }: Props) {
  const [summary, setSummary] = useState<GitSummary | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  // 非 Git 项目是正常状态：单独标记，渲染空态而不是错误提示。
  const [notRepo, setNotRepo] = useState(false);
  const [selected, setSelected] = useState<{ file: GitChangedFile; staged: boolean } | null>(null);
  const [diff, setDiff] = useState('');
  const [diffLoading, setDiffLoading] = useState(false);
  const [truncated, setTruncated] = useState(false);

  const summarySeq = useRef(0);
  const diffSeq = useRef(0);
  const [revision, setRevision] = useState(0);
  const refresh = useCallback(async () => {
    const seq = ++summarySeq.current;
    setLoading(true);
    setError('');
    try {
      const next = await gitReviewAPI.summary(projectPath);
      if (seq !== summarySeq.current) return;
      setSummary(next);
      setNotRepo(false);
    } catch (err) {
      if (seq !== summarySeq.current) return;
      setSummary(null);
      const payload = (err as { response?: { data?: { error?: string; message?: string } } } | null)?.response?.data;
      const message = String(payload?.message || (err as Error)?.message || err);
      const isNotRepo = payload?.error === 'not_a_git_repository' || /not a git repository/i.test(message);
      setNotRepo(isNotRepo);
      setError(isNotRepo ? '' : message);
    }
    setLoading(false);
  }, [projectPath]);

  useEffect(() => { void refresh(); }, [refresh]);
  const refreshAll = useCallback(() => {
    ++diffSeq.current;
    setSelected(null);
    setRevision((value) => value + 1);
    void refresh();
  }, [refresh]);

  // 向栏工具行暴露刷新动作与分支信息（仅三栏宿主传入）。
  useEffect(() => {
    registerRefresh?.(refreshAll);
  }, [registerRefresh, refreshAll]);
  useEffect(() => { onSummaryChange?.(summary); }, [onSummaryChange, summary]);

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
      const result = await gitReviewAPI.diff(projectPath, file.path, staged);
      if (seq !== diffSeq.current) return;
      setDiff(result.content);
      setTruncated(result.truncated);
    } catch (err) {
      if (seq !== diffSeq.current) return;
      setDiff(`无法加载 diff: ${String((err as Error)?.message || err)}`);
      setTruncated(false);
    }
    setDiffLoading(false);
  }, [projectPath]);

  const diffView = (
    // 未选中文件时是空态：用常规表面色，避免整 pane 黑底吞掉 Empty 语义。
    <section className={`${styles.diffPane} ${selected ? '' : styles.diffPaneEmpty}`}>
      {!selected ? <Empty description="选择变更文件查看 Diff" /> : diffLoading ? <Spin /> : (
        <>
          <div className={styles.diffHeader}>
            {mobile ? <Button size="small" onClick={() => setSelected(null)}>返回</Button> : null}
            <span>{selected.file.path}</span>
            {truncated ? <Tag color="orange">已截断</Tag> : null}
          </div>
          <pre className={styles.diffContent}>{diff || (selected.file.untracked ? '未跟踪文件尚无 Git diff' : '无差异内容')}</pre>
        </>
      )}
    </section>
  );
  if (mobile && selected) return <div className={styles.reviewMobileDiff}>{diffView}</div>;

  return (
    <div className={styles.reviewPanel}>
      <aside className={styles.reviewSidebar}>
        {/* 标签页/移动端宿主没有栏工具行，保留面板内标题栏；三栏宿主下由栏头 chip 表达分支。 */}
        {!onSummaryChange ? (
          <div className={styles.reviewHeader}>
            <div className={styles.reviewBranch}><BranchesOutlined /><strong>{summary?.branch || 'Git'}</strong></div>
            <Button type="text" size="small" icon={<ReloadOutlined />} onClick={refreshAll} />
          </div>
        ) : null}
        {summary?.upstream ? (
          <div className={styles.reviewUpstream}>{summary.upstream} · ↑{summary.ahead} ↓{summary.behind}</div>
        ) : null}
        {loading ? <div className={styles.filesCentered}><Spin size="small" /></div> : null}
        {error ? <InlineNote tone="error" description={error}>无法读取 Git 状态</InlineNote> : null}
        {!loading && !error && notRepo ? <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="当前目录不是 Git 仓库" /> : null}
        {!loading && !error && !notRepo && groups.length === 0 ? <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="工作区无变更" /> : null}
        <div className={styles.reviewGroups}>
          {groups.map((group) => (
            <section key={group.key}>
              <div className={styles.reviewGroupTitle}>{group.title}<span>{group.files.length}</span></div>
              {group.files.map((file) => (
                <button
                  key={`${group.key}:${file.path}`}
                  type="button"
                  className={`${styles.reviewFile} ${selected?.file.path === file.path && selected.staged === group.staged ? styles.reviewFileActive : ''}`}
                  onClick={() => { void selectFile(file, group.staged); }}
                >
                  <FileTypeIcon filePath={file.path} size="small" />
                  <span title={file.path}>{file.path}</span>
                  <Tag bordered={false}>{file.status.trim() || '?'}</Tag>
                </button>
              ))}
            </section>
          ))}
        </div>
        <CheckpointList key={sessionId} sessionId={sessionId} revision={revision} onRestored={refreshAll} />
      </aside>
      {diffView}
    </div>
  );
}
