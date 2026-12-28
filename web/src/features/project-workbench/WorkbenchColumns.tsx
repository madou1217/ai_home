import { useCallback, useEffect, useRef, useState } from 'react';
import type { ReactNode } from 'react';
import Empty from 'antd/es/empty';
import {
  BranchesOutlined,
  CloseOutlined,
  LeftOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  ReloadOutlined,
  RightOutlined,
} from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import FilePreviewPane from '@/components/chat/FilePreviewPane';
import { resolveOrderedDirection, useSurfaceSwitch } from '@/hooks/use-surface-switch';
import { gitReviewAPI } from '@/services/api';
import type { GitSummary, GitWorktree } from '@/services/api';
import type { Session } from '@/types';
import BrowserPanel from './browser/BrowserPanel';
import FilesPanel, { type ExternalFilePreview } from './files/FilesPanel';
import ReviewPanel from './review/ReviewPanel';
import SessionsPanel from './sessions/SessionsPanel';
import type { ColumnCollapsed, ColumnWidths } from './workbench-layout';
import { clampColumnWidths, columnGridTemplate, DIVIDER_WIDTH, resolveColumnVisibility } from './workbench-layout';
import { loadColumnLayout, saveColumnLayout } from './workbench-layout-persistence';
import { useWorkbenchDividerDrag } from './use-workbench-divider-drag';
import { PANEL_LABELS } from './workbench-types';
import type { WorkbenchWorkspaceDescriptor } from './workbench-types';
import styles from './project-workbench.module.css';

interface Props {
  chromeActive?: boolean;
  projectPath?: string;
  workspace?: WorkbenchWorkspaceDescriptor;
  chat: ReactNode;
  sessions?: readonly Session[];
  selectedSession?: Session | null;
  runningSessionKeys?: Set<string>;
  onSelectSession?: (session: Session) => void;
}

type LeftPane = 'files' | 'sessions';
type RightPane = 'review' | 'browser';

const LEFT_PANES: readonly LeftPane[] = ['files', 'sessions'];
const RIGHT_PANES: readonly RightPane[] = ['review', 'browser'];
const PANE_LABELS: Record<LeftPane | RightPane, string> = { ...PANEL_LABELS, sessions: 'Sessions' };

function ColumnToolbar<K extends string>({ panes, active, onSelect, ariaLabel, actions }: {
  panes: readonly K[];
  active: K;
  onSelect: (pane: K) => void;
  ariaLabel: string;
  actions?: ReactNode;
}) {
  return (
    <div className={styles.columnToolbar}>
      <div className={styles.columnTabs} role="tablist" aria-label={ariaLabel}>
        {panes.map((pane) => (
          <button
            key={pane}
            type="button"
            role="tab"
            aria-selected={pane === active}
            className={`${styles.columnTab} ${pane === active ? styles.columnTabActive : ''}`}
            onClick={() => onSelect(pane)}
          >
            {PANE_LABELS[pane as LeftPane | RightPane]}
          </button>
        ))}
      </div>
      {actions ? <div className={styles.columnToolbarActions}>{actions}</div> : null}
    </div>
  );
}

// PC 三栏布局：左=文件/Sessions，中=会话，右=变更/浏览器（消除两侧重复的「变更」标签，并统一共享 Worktree 上下文）。
export default function WorkbenchColumns({
  chromeActive = true,
  projectPath,
  workspace,
  chat,
  sessions = [],
  selectedSession = null,
  runningSessionKeys,
  onSelectSession,
}: Props) {
  const [initialLayout] = useState(loadColumnLayout);
  const [desired, setDesired] = useState<ColumnWidths>(initialLayout.widths);
  const [collapsed, setCollapsed] = useState<ColumnCollapsed>(initialLayout.collapsed);
  const [leftPane, setLeftPane] = useState<LeftPane>('files');
  const [rightPane, setRightPane] = useState<RightPane>('review');
  const { surfaceRef: leftBodyRef, switchSurface: switchLeftBody } = useSurfaceSwitch<HTMLDivElement>();
  const { surfaceRef: rightBodyRef, switchSurface: switchRightBody } = useSurfaceSwitch<HTMLDivElement>();
  const [containerWidth, setContainerWidth] = useState(0);
  const [columnOverlay, setColumnOverlay] = useState<'left' | 'right' | null>(null);
  const [browserMounted, setBrowserMounted] = useState(false);

  const [worktrees, setWorktrees] = useState<GitWorktree[]>([]);
  const [activeWorktreePath, setActiveWorktreePath] = useState('');
  const [previewRequest, setPreviewRequest] = useState<{ path: string; seq: number } | null>(null);
  const previewSeqRef = useRef(0);
  const [centerPreview, setCenterPreview] = useState<ExternalFilePreview | null>(null);
  const closeFilePreviewRef = useRef<(() => void) | null>(null);
  const registerPreviewCloser = useCallback((close: () => void) => {
    closeFilePreviewRef.current = close;
  }, []);
  const closeCenterPreview = useCallback(() => {
    closeFilePreviewRef.current?.();
  }, []);

  const filesRefreshRef = useRef<(() => void) | null>(null);
  const rightReviewRefreshRef = useRef<(() => void) | null>(null);
  const [rightReviewSummary, setRightReviewSummary] = useState<GitSummary | null>(null);
  const registerFilesRefresh = useCallback((refresh: () => void) => { filesRefreshRef.current = refresh; }, []);
  const registerRightReviewRefresh = useCallback((refresh: () => void) => { rightReviewRefreshRef.current = refresh; }, []);

  const loadWorktrees = useCallback(async (targetProject: string) => {
    try {
      const response = await gitReviewAPI.worktrees(targetProject);
      setWorktrees(response.isRepo ? response.worktrees : []);
    } catch {
      setWorktrees([]);
    }
  }, []);

  useEffect(() => {
    setActiveWorktreePath('');
    setCenterPreview(null);
    setWorktrees([]);
    setRightReviewSummary(null);
    if (projectPath) {
      void loadWorktrees(projectPath);
    }
  }, [projectPath, loadWorktrees]);

  const containerRef = useRef<HTMLDivElement | null>(null);
  const visibility = resolveColumnVisibility(containerWidth);
  const shown = { left: visibility.left && !collapsed.left, right: visibility.right && !collapsed.right };
  const available = containerWidth
    - DIVIDER_WIDTH * ((shown.left ? 1 : 0) + (shown.right ? 1 : 0));
  const widths = clampColumnWidths(desired, available, shown);
  const widthsRef = useRef(widths);
  widthsRef.current = widths;
  const desiredRef = useRef(desired);
  desiredRef.current = desired;
  const collapsedRef = useRef(collapsed);
  collapsedRef.current = collapsed;
  const shownRef = useRef(shown);
  shownRef.current = shown;
  const visibilityRef = useRef(visibility);
  visibilityRef.current = visibility;
  const gridTemplate = columnGridTemplate(widths, visibility, collapsed);
  const templateRef = useRef(gridTemplate);
  templateRef.current = gridTemplate;
  const onDividerDown = useWorkbenchDividerDrag({
    containerRef, widthsRef, desiredRef, collapsedRef, visibilityRef, shownRef, templateRef, setDesired,
  });

  useEffect(() => {
    if (!chromeActive) return undefined;
    const el = containerRef.current;
    if (!el) return undefined;
    const syncWidth = () => setContainerWidth(el.clientWidth);
    syncWidth();
    if (typeof ResizeObserver === 'undefined') {
      window.addEventListener('resize', syncWidth);
      return () => window.removeEventListener('resize', syncWidth);
    }
    const observer = new ResizeObserver(syncWidth);
    observer.observe(el);
    return () => observer.disconnect();
  }, [chromeActive]);

  const leftOverlayActive = chromeActive && !visibility.left && columnOverlay === 'left';
  const rightOverlayActive = chromeActive && !visibility.right && columnOverlay === 'right';

  useEffect(() => {
    if (!chromeActive) {
      setColumnOverlay(null);
      return;
    }
    setColumnOverlay((prev) => {
      if (prev === 'left' && visibility.left) return null;
      if (prev === 'right' && visibility.right) return null;
      return prev;
    });
  }, [chromeActive, visibility.left, visibility.right]);

  // 用户切到某个聊天会话时关闭中央文件预览，避免遮住会话内容。
  useEffect(() => {
    setCenterPreview(null);
  }, [selectedSession?.runtimeSessionId]);

  const selectLeftPane = useCallback((pane: LeftPane) => {
    switchLeftBody(() => {
      setLeftPane(pane);
    }, {
      current: leftPane,
      next: pane,
      direction: resolveOrderedDirection(LEFT_PANES, leftPane, pane),
    });
  }, [leftPane, switchLeftBody]);

  const selectRightPane = useCallback((pane: RightPane) => {
    switchRightBody(() => {
      setRightPane(pane);
      if (pane === 'browser') setBrowserMounted(true);
    }, {
      current: rightPane,
      next: pane,
      direction: resolveOrderedDirection(RIGHT_PANES, rightPane, pane),
    });
  }, [rightPane, switchRightBody]);

  const toggleCollapse = useCallback((side: 'left' | 'right') => {
    setCollapsed((prev) => {
      const next = { ...prev, [side]: !prev[side] };
      saveColumnLayout({ widths: desiredRef.current, collapsed: next });
      return next;
    });
    setColumnOverlay((prev) => (prev === side ? null : prev));
  }, []);

  const handleOpenFileFromReview = useCallback((relPath: string) => {
    if (collapsedRef.current.left) {
      setCollapsed((prev) => {
        const next = { ...prev, left: false };
        saveColumnLayout({ widths: desiredRef.current, collapsed: next });
        return next;
      });
    } else if (!visibilityRef.current.left) {
      setColumnOverlay('left');
    }
    setLeftPane('files');
    setPreviewRequest({ path: relPath, seq: ++previewSeqRef.current });
  }, []);

  const paneProps = (active: boolean) => ({
    className: `${styles.columnPane} ${active ? styles.columnPaneActive : ''}`,
    'aria-hidden': !active,
    ...(!active ? { inert: '' } : {}),
  });

  const activeWorktreeLabel = rightReviewSummary?.branch
    || worktrees.find((wt) => wt.path === (activeWorktreePath || projectPath))?.branch
    || 'Git';

  const leftToolbarActions = leftPane === 'files' ? (
    <Button
      type="text"
      size="small"
      icon={<ReloadOutlined />}
      aria-label="刷新文件树"
      onClick={() => filesRefreshRef.current?.()}
    />
  ) : null;

  const rightToolbarActions = rightPane === 'review' ? (
    <>
      <span
        className={`${styles.columnToolbarChip} ${activeWorktreePath ? styles.columnToolbarChipWt : ''}`}
        title={activeWorktreePath ? `Worktree: ${activeWorktreePath}` : activeWorktreeLabel}
      >
        <BranchesOutlined />
        <span className={styles.columnToolbarChipLabel}>{activeWorktreeLabel}</span>
      </span>
      <Button
        type="text"
        size="small"
        icon={<ReloadOutlined />}
        aria-label="刷新变更"
        onClick={() => {
          rightReviewRefreshRef.current?.();
          if (projectPath) void loadWorktrees(projectPath);
        }}
      />
    </>
  ) : null;

  const overlayClose = (
    <Button
      type="text"
      size="small"
      icon={<CloseOutlined />}
      aria-label="收起面板"
      disableDebounce
      onClick={() => setColumnOverlay(null)}
    />
  );

  const collapseSide = (side: 'left' | 'right') => (
    <Button
      type="text"
      size="small"
      icon={side === 'left' ? <LeftOutlined /> : <RightOutlined />}
      aria-label={side === 'left' ? '折叠资源栏' : '折叠工具栏'}
      disableDebounce
      onClick={() => toggleCollapse(side)}
    />
  );

  const leftActions = <>{leftToolbarActions}{collapseSide('left')}{leftOverlayActive ? overlayClose : null}</>;
  const rightActions = <>{rightToolbarActions}{rightOverlayActive ? overlayClose : null}{collapseSide('right')}</>;

  const sideClass = (side: 'left' | 'right') => {
    if (collapsed[side]) {
      return `${styles.columnSide} ${styles.columnCollapsed} ${side === 'left' ? styles.columnCollapsedLeft : styles.columnCollapsedRight}`;
    }
    if (visibility[side]) return styles.columnSide;
    const overlayed = columnOverlay === side;
    return `${styles.columnSide} ${overlayed
      ? `${styles.columnOverlay} ${side === 'left' ? styles.columnOverlayLeft : styles.columnOverlayRight}`
      : styles.columnHidden}`;
  };
  const sideStyle = (side: 'left' | 'right') => (
    !collapsed[side] && !visibility[side] && columnOverlay === side ? { width: widths[side] } : undefined
  );

  return (
    <div
      ref={containerRef}
      className={styles.columnsLayout}
      data-chrome={chromeActive ? 'true' : 'false'}
      style={{ gridTemplateColumns: chromeActive ? gridTemplate : 'minmax(0, 1fr)' }}
    >
      {chromeActive ? (
        <aside className={sideClass('left')} style={sideStyle('left')}>
          {collapsed.left ? (
            <div className={styles.columnRail}>
              <button
                type="button"
                className={styles.columnRailButton}
                aria-label="展开资源栏"
                onClick={() => toggleCollapse('left')}
              >
                <RightOutlined />
              </button>
              <span className={styles.columnRailLabel}>{PANE_LABELS[leftPane]}</span>
            </div>
          ) : null}
          <ColumnToolbar panes={LEFT_PANES} active={leftPane} onSelect={selectLeftPane} ariaLabel="资源栏" actions={leftActions} />
          <div ref={leftBodyRef} className={styles.columnBody}>
            {projectPath ? (
              <>
                <div {...paneProps(leftPane === 'files')}>
                  <FilesPanel
                    projectPath={projectPath}
                    worktreePath={activeWorktreePath}
                    worktrees={worktrees}
                    onSelectWorktree={setActiveWorktreePath}
                    gitFiles={rightReviewSummary?.files}
                    previewRequest={previewRequest}
                    registerRefresh={registerFilesRefresh}
                    externalPreview
                    onExternalPreviewChange={setCenterPreview}
                    registerPreviewCloser={registerPreviewCloser}
                  />
                </div>
                <div {...paneProps(leftPane === 'sessions')}>
                  <SessionsPanel
                    sessions={sessions}
                    selectedSession={selectedSession}
                    runningSessionKeys={runningSessionKeys}
                    onSelectSession={(session) => onSelectSession?.(session)}
                  />
                </div>
              </>
            ) : (
              <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="请先选择项目" />
            )}
          </div>
        </aside>
      ) : null}
      {chromeActive && shown.left ? (
        <div
          className={styles.columnDivider}
          role="separator"
          aria-orientation="vertical"
          aria-label="调整左栏宽度"
          onPointerDown={onDividerDown('left')}
        />
      ) : null}
      <section className={styles.columnCenter} data-chat-center-stage="true">
        {chat}
        {chromeActive && centerPreview ? (
          <div className={styles.centerFilePreview} aria-label="中央文件预览">
            <div className={styles.centerFilePreviewBar}>
              <Button type="text" size="small" icon={<LeftOutlined />} onClick={closeCenterPreview}>
                返回会话
              </Button>
              <span className={styles.centerFilePreviewTitle} title={centerPreview.path}>
                {centerPreview.relPath}
              </span>
              <Button
                type="text"
                size="small"
                icon={<CloseOutlined />}
                aria-label="关闭文件预览"
                onClick={closeCenterPreview}
              />
            </div>
            <div className={styles.centerFilePreviewBody}>
              <FilePreviewPane
                path={centerPreview.path}
                content={centerPreview.content}
                mediaUrl={centerPreview.mediaUrl}
                loading={centerPreview.loading}
                error={centerPreview.error}
                projectPath={projectPath}
                worktreePath={activeWorktreePath && activeWorktreePath !== projectPath ? activeWorktreePath : undefined}
                onReload={() => {
                  setPreviewRequest({ path: centerPreview.relPath, seq: ++previewSeqRef.current });
                }}
              />
            </div>
          </div>
        ) : null}
      </section>
      {chromeActive && shown.right ? (
        <div
          className={styles.columnDivider}
          role="separator"
          aria-orientation="vertical"
          aria-label="调整右栏宽度"
          onPointerDown={onDividerDown('right')}
        />
      ) : null}
      {chromeActive ? (
        <aside className={sideClass('right')} style={sideStyle('right')}>
          {collapsed.right ? (
            <div className={styles.columnRail}>
              <button
                type="button"
                className={styles.columnRailButton}
                aria-label="展开工具栏"
                onClick={() => toggleCollapse('right')}
              >
                <LeftOutlined />
              </button>
              <span className={styles.columnRailLabel}>{PANE_LABELS[rightPane]}</span>
            </div>
          ) : null}
          <ColumnToolbar panes={RIGHT_PANES} active={rightPane} onSelect={selectRightPane} ariaLabel="工具栏" actions={rightActions} />
          <div ref={rightBodyRef} className={styles.columnBody}>
            <div {...paneProps(rightPane === 'review')}>
              {projectPath ? (
                <ReviewPanel
                  projectPath={projectPath}
                  worktreePath={activeWorktreePath}
                  worktrees={worktrees}
                  onSelectWorktree={setActiveWorktreePath}
                  onOpenFile={handleOpenFileFromReview}
                  registerRefresh={registerRightReviewRefresh}
                  sessionId={selectedSession?.runtimeSessionId}
                  onSummaryChange={setRightReviewSummary}
                />
              ) : (
                <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="请先选择项目" />
              )}
            </div>
            {browserMounted ? (
              <div {...paneProps(rightPane === 'browser')}>
                <BrowserPanel
                  requiredServerId={workspace?.serverId}
                  embedded
                  active={rightPane === 'browser'}
                />
              </div>
            ) : null}
          </div>
        </aside>
      ) : null}
      {chromeActive && !visibility.left && !collapsed.left && !leftOverlayActive ? (
        <button
          type="button"
          className={`${styles.columnExpand} ${styles.columnExpandLeft}`}
          aria-label="展开资源栏"
          onClick={() => setColumnOverlay('left')}
        >
          <MenuUnfoldOutlined />
        </button>
      ) : null}
      {chromeActive && !visibility.right && !collapsed.right && !rightOverlayActive ? (
        <button
          type="button"
          className={`${styles.columnExpand} ${styles.columnExpandRight}`}
          aria-label="展开工具栏"
          onClick={() => setColumnOverlay('right')}
        >
          <MenuFoldOutlined />
        </button>
      ) : null}
    </div>
  );
}
